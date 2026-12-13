package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStatusWriterDefaultsToOK(t *testing.T) {
	rec := httptest.NewRecorder()
	sw := &statusWriter{ResponseWriter: rec}
	if _, err := sw.Write([]byte("hi")); err != nil {
		t.Fatalf("写入失败: %v", err)
	}
	if sw.status != http.StatusOK {
		t.Fatalf("未显式写头时应记为 200，得到 %d", sw.status)
	}
	if sw.bytes != 2 {
		t.Fatalf("字节数应为 2，得到 %d", sw.bytes)
	}
}

func TestStatusWriterKeepsFirstStatusCode(t *testing.T) {
	rec := httptest.NewRecorder()
	sw := &statusWriter{ResponseWriter: rec}
	sw.WriteHeader(http.StatusNotFound)
	sw.WriteHeader(http.StatusInternalServerError)
	if sw.status != http.StatusNotFound {
		t.Fatalf("重复写头应保留首次状态码，得到 %d", sw.status)
	}
}

func TestStatusWriterUnwrap(t *testing.T) {
	rec := httptest.NewRecorder()
	sw := &statusWriter{ResponseWriter: rec}
	if sw.Unwrap() != http.ResponseWriter(rec) {
		t.Fatal("Unwrap 应返回原始 ResponseWriter")
	}
}

func TestStatusWriterAccumulatesBytes(t *testing.T) {
	rec := httptest.NewRecorder()
	sw := &statusWriter{ResponseWriter: rec}
	for i := 0; i < 3; i++ {
		_, _ = sw.Write([]byte("abc"))
	}
	if sw.bytes != 9 {
		t.Fatalf("累计字节数应为 9，得到 %d", sw.bytes)
	}
}

func TestRequestIDReusesValidHeader(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("X-Request-Id", "abc-123")
	if got := requestID(r); got != "abc-123" {
		t.Fatalf("应沿用客户端请求 ID，得到 %q", got)
	}
}

func TestRequestIDIgnoresOverlongHeader(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("X-Request-Id", strings.Repeat("a", 200))
	got := requestID(r)
	if got == strings.Repeat("a", 200) {
		t.Fatal("超长请求 ID 不该被沿用")
	}
	if len(got) != 16 {
		t.Fatalf("生成的请求 ID 应为 16 位十六进制，得到 %q", got)
	}
}

func TestRequestIDGeneratesUnique(t *testing.T) {
	r1 := httptest.NewRequest(http.MethodGet, "/", nil)
	r2 := httptest.NewRequest(http.MethodGet, "/", nil)
	if requestID(r1) == requestID(r2) {
		t.Fatal("两次生成的请求 ID 不应相同")
	}
}

func TestClientIPPriority(t *testing.T) {
	// 开启 XQ_TRUST_PROXY 时才读转发头。
	cases := []struct {
		name string
		set  func(*http.Request)
		want string
	}{
		{
			name: "X-Forwarded-For 取第一个",
			set: func(r *http.Request) {
				r.Header.Set("X-Forwarded-For", "1.1.1.1, 2.2.2.2")
			},
			want: "1.1.1.1",
		},
		{
			name: "X-Real-IP 次之",
			set: func(r *http.Request) {
				r.Header.Set("X-Real-IP", "3.3.3.3")
			},
			want: "3.3.3.3",
		},
		{
			name: "回落到 RemoteAddr",
			set:  func(r *http.Request) { r.RemoteAddr = "4.4.4.4:1234" },
			want: "4.4.4.4",
		},
	}
	for _, c := range cases {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = "9.9.9.9:1"
		c.set(r)
		if got := clientIP(r, true); got != c.want {
			t.Fatalf("%s: clientIP = %q，期望 %q", c.name, got, c.want)
		}
	}
}

func TestClientIPHandlesBareRemoteAddr(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "10.0.0.1"
	if got := clientIP(r, true); got != "10.0.0.1" {
		t.Fatalf("无端口时应原样返回，得到 %q", got)
	}
}

// 默认不信任 X-Forwarded-For：客户端可以随便写这个头，无条件采信等于
// 让每次请求换个假 IP，把限流和登录锁定的 5 次门槛直接绕开。
func TestClientIPIgnoresForwardedHeadersByDefault(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "5.6.7.8:1234"
	r.Header.Set("X-Forwarded-For", "1.1.1.1")
	r.Header.Set("X-Real-IP", "2.2.2.2")

	if got := clientIP(r, false); got != "5.6.7.8" {
		t.Fatalf("未开启信任代理时应使用 TCP 对端地址，得到 %q", got)
	}
	if got := clientIP(r, true); got != "1.1.1.1" {
		t.Fatalf("开启后应使用 X-Forwarded-For 第一个地址，得到 %q", got)
	}
}
