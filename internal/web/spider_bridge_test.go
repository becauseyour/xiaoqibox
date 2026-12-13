package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/becauseyour/xiaoqibox/internal/store"
	"github.com/becauseyour/xiaoqibox/internal/vod"
)

// TestSpiderPlayResolvePropagatesError 解析失败必须把错误往外传。
//
// 以前 spiderPlayResolve 吞掉了解析错误、原样返回播放页地址，handleResolve
// 于是回了 {"ok":true,"url":"<网页播放页>"}。客户端拿去播放就是黑屏，而服务端
// 日志里一行异常都没有，排查起来完全无从下手。
func TestSpiderPlayResolvePropagatesError(t *testing.T) {
	s := &Server{vods: vod.NewAggregator()}
	site := &store.Site{Name: "测试源"}
	// 127.0.0.1:1 不可达，保证解析一定失败
	raw := "https://127.0.0.1:1/play/share/abc"

	got, _, err := s.spiderPlayResolve(context.Background(), site, raw)
	if err == nil {
		t.Fatalf("解析失败时应返回错误，实际返回 %q", got)
	}
	if got != "" {
		t.Fatalf("失败时不该给出地址，实际 %q", got)
	}
}

// TestSpiderPlayResolveKeepsDirectLink 已是直链的地址不该被改写，也不报错。
func TestSpiderPlayResolveKeepsDirectLink(t *testing.T) {
	s := &Server{vods: vod.NewAggregator()}
	site := &store.Site{Name: "测试源"}

	for _, raw := range []string{
		"https://cdn.example.com/a/b.m3u8",
		"https://cdn.example.com/a/b.mp4?sign=xyz",
		"http://cdn.example.com/live/1.flv",
	} {
		got, _, err := s.spiderPlayResolve(context.Background(), site, raw)
		if err != nil {
			t.Fatalf("%s 不该报错: %v", raw, err)
		}
		if got != raw {
			t.Fatalf("直链被改写: %q -> %q", raw, got)
		}
	}
}

// TestSpiderPlayResolveKeepsSiteParserHeaders 爬虫站点走解析服务时，请求头不能丢。
//
// 站点配了解析服务后，爬虫播放入口同样会走 ResolveForSite；解析服务返回的
// Referer/UA 一旦被吞掉，前端拿着"看起来正确"的直链去请求，tracker 必然 403。
func TestSpiderPlayResolveKeepsSiteParserHeaders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"url":"https://cdn.example.com/a.m3u8","header":{"Referer":"https://v.qq.com/"}}`))
	}))
	defer srv.Close()

	s := &Server{vods: vod.NewAggregator()}
	site := &store.Site{Name: "测试源", ParseAPI: srv.URL}

	got, hdrs, err := s.spiderPlayResolve(context.Background(), site, "https://v.qq.com/x/cover/abc.html")
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if got != "https://cdn.example.com/a.m3u8" {
		t.Fatalf("地址不对: %s", got)
	}
	if len(hdrs) != 1 || hdrs[0] != "Referer=https://v.qq.com/" {
		t.Fatalf("请求头丢了: %v", hdrs)
	}
}
