package vod

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestResolveForSiteKeepsParserHeaders 解析服务给的请求头必须一路带出去。
//
// 站点的解析服务多数靠 Referer / UA 过 tracker 校验，只返回地址不返回头，
// 前端拿着"看起来正确"的直链去请求，结果必然是 403，用户侧表现为一点就黑屏。
//
// 同时钉住格式：前端 player.js 的 parseHeaders 与 TVBox 的 header 字段都按
// "Key=Value" 消费，这里不能悄悄改成别的分隔符。
func TestResolveForSiteKeepsParserHeaders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":200,"url":"https://cdn.example.com/a.m3u8",` +
			`"header":{"Referer":"https://v.qq.com/","User-Agent":"okhttp/3.15"}}`))
	}))
	defer srv.Close()

	c := NewClient()
	got, hdrs, err := c.ResolveForSite(context.Background(), "https://v.qq.com/x/cover/abc.html",
		&SitePlay{Kind: "tvbox", ParseAPI: srv.URL})
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if got != "https://cdn.example.com/a.m3u8" {
		t.Fatalf("地址不对: %s", got)
	}
	if len(hdrs) != 2 {
		t.Fatalf("解析服务给了 2 个头，实际带出 %d 个: %v", len(hdrs), hdrs)
	}
	// 顺序被排序固定，避免 map 随机顺序让返回结果抖动
	want := []string{"Referer=https://v.qq.com/", "User-Agent=okhttp/3.15"}
	for i := range want {
		if hdrs[i] != want[i] {
			t.Fatalf("请求头不正：期望 %v，实际 %v", want, hdrs)
		}
	}
}

// TestResolveForSiteDirectSkipsParser 直链不该被送去解析。
func TestResolveForSiteDirectSkipsParser(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		_, _ = w.Write([]byte(`{"url":"https://cdn.example.com/b.m3u8"}`))
	}))
	defer srv.Close()

	c := NewClient()
	got, hdrs, err := c.ResolveForSite(context.Background(), "https://cdn.example.com/a.m3u8",
		&SitePlay{Kind: "tvbox", ParseAPI: srv.URL})
	if err != nil {
		t.Fatalf("直链不该报错: %v", err)
	}
	if got != "https://cdn.example.com/a.m3u8" || len(hdrs) != 0 {
		t.Fatalf("直链应原样返回且无头，实际 url=%s hdrs=%v", got, hdrs)
	}
	if hits != 0 {
		t.Fatalf("直链不该去打解析服务，实际打了 %d 次", hits)
	}
}

// TestHeaderListNil 没有头时返回 nil，避免前端渲染出空对象。
func TestHeaderListNil(t *testing.T) {
	if got := HeaderList(nil); got != nil {
		t.Fatalf("nil map 应返回 nil，实际 %v", got)
	}
	if got := HeaderList(map[string]string{}); got != nil {
		t.Fatalf("空 map 应返回 nil，实际 %v", got)
	}
}

// TestResolveForSiteEmptyRaw 空地址要报 ParseError。
func TestResolveForSiteEmptyRaw(t *testing.T) {
	c := NewClient()
	if _, _, err := c.ResolveForSite(context.Background(), "   ", nil); err == nil {
		t.Fatal("空地址应报错")
	}
}
