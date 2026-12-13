package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCheckSameOriginAllowsSafeMethods(t *testing.T) {
	for _, m := range []string{http.MethodGet, http.MethodHead, http.MethodOptions} {
		r := httptest.NewRequest(m, "/x", nil)
		r.Header.Set("Origin", "https://evil.example")
		if !checkSameOrigin(r) {
			t.Fatalf("%s 不应受来源校验限制", m)
		}
	}
}

func TestCheckSameOriginRejectsForeignOrigin(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/login", nil)
	r.Host = "tv.example.com"
	r.Header.Set("Origin", "https://evil.example")
	if checkSameOrigin(r) {
		t.Fatal("跨站 POST 应被拒绝")
	}
}

func TestCheckSameOriginAcceptsSameOrigin(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/login", nil)
	r.Host = "tv.example.com"
	r.Header.Set("Origin", "https://tv.example.com")
	if !checkSameOrigin(r) {
		t.Fatal("同源 POST 应放行")
	}
}

func TestCheckSameOriginAcceptsSameOriginBehindProxy(t *testing.T) {
	// 反代场景：容器见 http，Origin 是 https，端口也不一致。
	r := httptest.NewRequest(http.MethodPost, "/admin/settings/save", nil)
	r.Host = "tv.example.com:7812"
	r.Header.Set("Origin", "https://tv.example.com")
	if !checkSameOrigin(r) {
		t.Fatal("反代下同域不同端口/协议应放行")
	}
}

func TestCheckSameOriginFallsBackToReferer(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/x", nil)
	r.Host = "tv.example.com"
	r.Header.Set("Referer", "https://tv.example.com/me")
	if !checkSameOrigin(r) {
		t.Fatal("无 Origin 时应回落到 Referer 校验")
	}
}

func TestCheckSameOriginRejectsForeignReferer(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/x", nil)
	r.Host = "tv.example.com"
	r.Header.Set("Referer", "https://evil.example/attack")
	if checkSameOrigin(r) {
		t.Fatal("外部 Referer 应被拒绝")
	}
}

func TestCheckSameOriginRejectsCrossSiteFetch(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/x", nil)
	r.Host = "tv.example.com"
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	if checkSameOrigin(r) {
		t.Fatal("Sec-Fetch-Site=cross-site 应被拒绝")
	}
}

func TestCheckSameOriginAllowsNonBrowserClients(t *testing.T) {
	// curl / TVBox SDK：不带 Origin、Referer、Sec-Fetch-Site。
	r := httptest.NewRequest(http.MethodPost, "/api/history", nil)
	r.Host = "tv.example.com"
	if !checkSameOrigin(r) {
		t.Fatal("非浏览器客户端应放行")
	}
}

func TestCheckSameOriginAcceptsSameSiteFetch(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/api/favorite", nil)
	r.Host = "tv.example.com"
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	if !checkSameOrigin(r) {
		t.Fatal("same-origin 的 fetch 应放行")
	}
}

func TestSameHostNameIgnoresPortAndScheme(t *testing.T) {
	cases := []struct {
		raw, host string
		want      bool
	}{
		{"https://a.com", "a.com:7812", true},
		{"http://a.com:8080", "a.com", true},
		{"https://a.com", "b.com", false},
		{"https://A.COM", "a.com", true},
		{"https://a.com/path", "a.com", true},
		{"https://[::1]:80", "[::1]:7812", true},
	}
	for _, c := range cases {
		if got := sameHostName(c.raw, c.host); got != c.want {
			t.Fatalf("sameHostName(%q, %q) = %v，期望 %v", c.raw, c.host, got, c.want)
		}
	}
}

func TestSameHostNameRejectsGarbage(t *testing.T) {
	for _, raw := range []string{"", "::", "https://"} {
		if sameHostName(raw, "a.com") {
			t.Fatalf("非法来源 %q 不应通过校验", raw)
		}
	}
}
