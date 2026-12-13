package web

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/becauseyour/xiaoqibox/internal/config"
)

var _ = strings.Contains

func newTestServer() *Server { return &Server{cfg: &config.Config{}} }

func TestObserveHostPublicMapping(t *testing.T) {
	s := newTestServer()
	r := httptest.NewRequest("GET", "http://139.224.57.86:65333/me", nil)
	r.Host = "139.224.57.86:65333"
	s.observeHost(r)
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

func TestObserveHostSkipsLocal(t *testing.T) {
	s := newTestServer()
	r := httptest.NewRequest("GET", "http://localhost:7812/me", nil)
	r.Host = "localhost:7812"
	s.observeHost(r)
	if got := s.PublicBase(); strings.Contains(got, "localhost") || strings.Contains(got, "127.0.0.1") {
		t.Fatalf("本机地址不应被采纳: %s", got)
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
	s := newTestServer()
	// 先让一次正常访问把地址校准好
	good := httptest.NewRequest("GET", "http://139.224.57.86:65333/me", nil)
	good.Host = "139.224.57.86:65333"
	s.observeHost(good)

	// 再来一次探活，带一个不带点的内网主机名
	probe := httptest.NewRequest("GET", "http://app:7812/health", nil)
	probe.Host = "app:7812"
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
	}
	for _, h := range bad {
		s := newTestServer()
		good := httptest.NewRequest("GET", "http://139.224.57.86:65333/me", nil)
		good.Host = "139.224.57.86:65333"
		s.observeHost(good)

		r := httptest.NewRequest("GET", "http://"+h+"/me", nil)
		r.Host = h
		s.observeHost(r)
		if got := s.PublicBase(); got != "http://139.224.57.86:65333" {
			t.Errorf("%s 污染了订阅基址: %s", h, got)
		}
	}
}
