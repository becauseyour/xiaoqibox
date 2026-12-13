package web

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/becauseyour/xiaoqibox/internal/config"
)

// metricsGET 从指定来源地址请求 /metrics。
func metricsGET(env *testEnv, remote, authz string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	r.Host = "tv.example.com"
	r.RemoteAddr = remote
	if authz != "" {
		r.Header.Set("Authorization", authz)
	}
	w := httptest.NewRecorder()
	env.srv.Handler().ServeHTTP(w, r)
	return w
}

// 内网来源默认放行。
func TestMetricsAllowsPrivateSource(t *testing.T) {
	env := newTestEnv(t, nil)
	for _, addr := range []string{"127.0.0.1:1", "10.1.2.3:1", "192.168.1.9:1", "172.16.0.5:1", "[::1]:1"} {
		if w := metricsGET(env, addr, ""); w.Code != http.StatusOK {
			t.Fatalf("%s 应放行，得到 %d", addr, w.Code)
		}
	}
}

// 公网来源默认拒绝，且用 404 而不是 401，不暴露端点存在。
func TestMetricsDeniesPublicSource(t *testing.T) {
	env := newTestEnv(t, nil)
	w := metricsGET(env, "203.0.113.9:1", "")
	if w.Code != http.StatusNotFound {
		t.Fatalf("公网来源应 404，得到 %d", w.Code)
	}
}

// 公网来源伪造 X-Forwarded-For 冒充内网，不应放行。
func TestMetricsIgnoresSpoofedForwardedFor(t *testing.T) {
	env := newTestEnv(t, nil)
	r := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	r.Host = "tv.example.com"
	r.RemoteAddr = "203.0.113.9:1"
	r.Header.Set("X-Forwarded-For", "127.0.0.1")
	w := httptest.NewRecorder()
	env.srv.Handler().ServeHTTP(w, r)

	if w.Code != http.StatusNotFound {
		t.Fatalf("伪造 X-Forwarded-For 不应放行，得到 %d", w.Code)
	}
}

// 配了 token 后，公网来源带对 token 可访问。
func TestMetricsTokenGrantsPublicAccess(t *testing.T) {
	env := newTestEnv(t, func(c *config.Config) { c.MetricsToken = "s3cret-token" })

	if w := metricsGET(env, "203.0.113.9:1", "Bearer s3cret-token"); w.Code != http.StatusOK {
		t.Fatalf("正确 token 应放行，得到 %d", w.Code)
	}
	if w := metricsGET(env, "203.0.113.9:1", "Bearer wrong"); w.Code != http.StatusNotFound {
		t.Fatalf("错误 token 应拒绝，得到 %d", w.Code)
	}
	if w := metricsGET(env, "203.0.113.9:1", ""); w.Code != http.StatusNotFound {
		t.Fatalf("不带 token 应拒绝，得到 %d", w.Code)
	}
}

// 配了 token 也不影响内网直接抓取（不必给内网探针发 token）。
func TestMetricsTokenStillAllowsPrivateSource(t *testing.T) {
	env := newTestEnv(t, func(c *config.Config) { c.MetricsToken = "s3cret-token" })
	if w := metricsGET(env, "10.0.0.9:1", ""); w.Code != http.StatusOK {
		t.Fatalf("内网来源即使不带 token 也应放行，得到 %d", w.Code)
	}
}

// 显式公开时任何人可读。
func TestMetricsPublicFlagOpensAccess(t *testing.T) {
	env := newTestEnv(t, func(c *config.Config) { c.MetricsPublic = true })
	if w := metricsGET(env, "203.0.113.9:1", ""); w.Code != http.StatusOK {
		t.Fatalf("显式公开后应放行，得到 %d", w.Code)
	}
}
