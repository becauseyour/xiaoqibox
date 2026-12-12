package web

import "testing"

func TestWithTvgURL(t *testing.T) {
	body := "#EXTM3U\n#EXTINF:-1,CCTV1\nhttp://a/b.m3u8\n"
	got := withTvgURL(body, "http://x/epg/all.xml")
	want := "#EXTM3U x-tvg-url=\"http://x/epg/all.xml\"\n#EXTINF:-1,CCTV1\nhttp://a/b.m3u8\n"
	if got != want {
		t.Fatalf("头部注入不对:\n got=%q\nwant=%q", got, want)
	}
	// 已经带过就不再重复
	if again := withTvgURL(got, "http://y/epg.xml"); again != got {
		t.Fatal("重复注入")
	}
	// 没有 EPG 地址就原样返回
	if withTvgURL(body, "") != body {
		t.Fatal("空地址不该改动内容")
	}
	// 非法内容不碰
	if withTvgURL("not m3u", "http://x/e.xml") != "not m3u" {
		t.Fatal("非 M3U 内容不该改动")
	}
	// 只有一行头、没有换行也要能处理
	if out := withTvgURL("#EXTM3U", "http://x/e.xml"); out != `#EXTM3U x-tvg-url="http://x/e.xml"` {
		t.Fatalf("单行头处理不对: %q", out)
	}
}
