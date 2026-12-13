package web

import (
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/becauseyour/xiaoqibox/internal/auth"
	"github.com/becauseyour/xiaoqibox/internal/config"
)

// newTestServer 造一个只填了必要字段的 Server，供纯逻辑测试使用。
func newTestServer() *Server {
	return &Server{
		cfg:  &config.Config{},
		auth: auth.NewManager("test-secret-for-unit-tests", 0),
	}
}

func observe(host string) *Server {
	s := newTestServer()
	r := httptest.NewRequest("GET", "http://"+host+"/me", nil)
	r.Host = host
	s.observeHost(r)
	return s
}

func TestObserveHostPublicMapping(t *testing.T) {
	s := observe("139.224.57.86:65333")
	if got := s.PublicBase(); got != "http://139.224.57.86:65333" {
		t.Fatalf("端口映射未校准: %s", got)
	}
}

func TestObserveHostBehindProxy(t *testing.T) {
	s := newTestServer()
	r := httptest.NewRequest("GET", "http://10.0.0.5:7812/me", nil)
	r.Host = "10.0.0.5:7812"
	r.Header.Set("X-Forwarded-Host", "tv.example.com")
	r.Header.Set("X-Forwarded-Proto", "https")
	s.observeHost(r)
	if got := s.PublicBase(); got != "https://tv.example.com" {
		t.Fatalf("反代地址未校准: %s", got)
	}
}

// TestObserveHostSkipsLocal 本地/内网访问不能污染订阅基址。
//
// 这里只看「学到的地址」本身，不去碰 PublicBase 的兜底分支：
// 没学到地址时 PublicBase 会去探测公网 IP，那是网络行为，不该出现在单元测试里。
func TestObserveHostSkipsLocal(t *testing.T) {
	for _, host := range []string{
		"localhost:7812",
		"127.0.0.1:7812",
		"10.0.0.5:7812",
		"192.168.1.10:7812",
		"[::1]:7812",
		"app:7812", // 不带点的主机名
	} {
		s := observe(host)
		if got := s.observedBase; got != "" {
			t.Errorf("%s 不该被采纳，实际学到了 %s", host, got)
		}
	}
}

func TestPublicBaseManualWins(t *testing.T) {
	s := &Server{cfg: &config.Config{PublicBase: "https://fixed.example.com"}}
	r := httptest.NewRequest("GET", "http://139.224.57.86:65333/me", nil)
	r.Host = "139.224.57.86:65333"
	s.observeHost(r)
	if got := s.PublicBase(); got != "https://fixed.example.com" {
		t.Fatalf("手动配置应优先: %s", got)
	}
}

// TestObserveHostIgnoresHealthCheck 健康检查请求不能参与订阅基址校准。
//
// 编排系统、负载均衡、监控探针都拿容器 IP 或 service 名来探 /health，
// 一旦被采纳，PublicBase() 写出去的订阅链接就会指向内网，电视端直接拉不到。
func TestObserveHostIgnoresHealthCheck(t *testing.T) {
	s := observe("139.224.57.86:65333")

	probe := httptest.NewRequest("GET", "http://app.prod:7812/health", nil)
	probe.Host = "app.prod:7812"
	s.observeHost(probe)

	if got := s.PublicBase(); got != "http://139.224.57.86:65333" {
		t.Fatalf("健康检查污染了订阅基址: %s", got)
	}
}

// TestObserveHostIgnoresClusterNames 集群内的主机名不能覆盖已校准的对外地址。
//
// Docker 的 service 名、K8s 的 Pod 名都可能带点（pod-7d9f.app.svc），
// 光看「有没有点」判不出公网还是内网。一旦被采纳，订阅链接会全部指向集群内部，
// 电视端拉订阅直接失败。
func TestObserveHostIgnoresClusterNames(t *testing.T) {
	bad := []string{
		"xiaoqibox.default.svc.cluster.local",
		"pod-7d9f.app.svc",
		"svc.internal:8080",
		"nas.local",
		"box.lan:9000",
		"api.app.localdomain",
	}
	for _, h := range bad {
		s := observe("139.224.57.86:65333")
		r := httptest.NewRequest("GET", "http://"+h+"/me", nil)
		r.Host = h
		s.observeHost(r)
		if got := s.PublicBase(); got != "http://139.224.57.86:65333" {
			t.Errorf("%s 污染了订阅基址: %s", h, got)
		}
	}
}

// TestObserveHostIgnoresSiblingTLD 兄弟域不能因为后缀相同被误伤。
//
// 后缀表用的是 ".local" / ".internal" 这种带点的形式，就是不想把
// "notlocal.example.com" 这类正常域名一起挡掉。
func TestObserveHostIgnoresSiblingTLD(t *testing.T) {
	for _, h := range []string{"notlocal.example.com", "service.example.com"} {
		s := observe(h)
		if s.observedBase == "" {
			t.Errorf("%s 是正常域名，不该被拦", h)
		}
	}
}

// TestObserveHostConcurrent 并发访问不该触发数据竞争（-race 下运行才有效）。
func TestObserveHostConcurrent(t *testing.T) {
	s := newTestServer()
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			host := "139.224.57.86:65333"
			if i%2 == 0 {
				host = "tv.example.com"
			}
			r := httptest.NewRequest("GET", "http://"+host+"/me", nil)
			r.Host = host
			s.observeHost(r)
			_ = s.PublicBase()
		}(i)
	}
	wg.Wait()
}
