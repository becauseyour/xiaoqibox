package ipgeo

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestLookupLocal(t *testing.T) {
	cases := map[string]string{
		"127.0.0.1":   "本机",
		"::1":         "本机",
		"192.168.1.1": "内网",
		"10.0.0.1":    "内网",
		"172.16.0.1":  "内网",
		"169.254.1.1": "内网",
		"224.0.0.1":   "保留地址",
		"not-an-ip":   "",
		"8.8.8.8":     "",
	}
	for ip, want := range cases {
		if got := LookupLocal(ip); got != want {
			t.Errorf("LookupLocal(%q) = %q, want %q", ip, got, want)
		}
	}
}

func TestLookupUsesLocalFirst(t *testing.T) {
	// 本地地址不应触发任何网络请求；即使把查询接口指向必然失败的地址也一样。
	t.Setenv("XQ_IPGEO_URL", "http://127.0.0.1:1/{ip}")
	if got := Lookup(context.Background(), "192.168.0.9"); got != "内网" {
		t.Errorf("内网 IP 归属地 = %q, want 内网", got)
	}
}

func TestLookupUnknownOnFailure(t *testing.T) {
	t.Setenv("XQ_IPGEO_URL", "http://127.0.0.1:1/{ip}")
	// 用公网 IP 走不到本地判断，接口必然失败，应安全降级。
	cache = map[string]entry{}
	if got := Lookup(context.Background(), "1.1.1.1"); got != unknownText {
		t.Errorf("失败时应返回 %q, 实际 %q", unknownText, got)
	}
	_ = os.Getenv("XQ_IPGEO_URL")
}

// 外部接口再慢，也不能让并发查询无限放大：名额满了直接放弃，
// 否则一波登录就能堆出成百上千个挂在超时上的连接。
func TestLookupBoundedConcurrency(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		time.Sleep(300 * time.Millisecond)
		_, _ = w.Write([]byte(`{"status":"success","country":"中国","regionName":"","city":"杭州"}`))
	}))
	defer srv.Close()
	t.Setenv("XQ_IPGEO_URL", srv.URL+"/{ip}")

	mu.Lock()
	cache = map[string]entry{}
	mu.Unlock()

	var wg sync.WaitGroup
	for i := 0; i < 60; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_ = Lookup(context.Background(), fmt.Sprintf("8.8.8.%d", i))
		}(i)
	}
	wg.Wait()

	// 上限 8，允许少量早完成的请求让出名额后被后续请求补上
	if got := atomic.LoadInt32(&hits); got > 16 {
		t.Fatalf("并发上限失效：实际打到外部接口 %d 次", got)
	}
}
