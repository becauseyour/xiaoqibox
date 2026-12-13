package web

import (
	"context"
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
