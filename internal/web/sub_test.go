package web

import (
	"testing"

	"github.com/becauseyour/xiaoqibox/internal/store"
)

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

func TestPutHomeFirst(t *testing.T) {
	sites := []store.Site{{Name: "甲"}, {Name: "乙"}, {Name: "丙"}}
	names := func(ls []store.Site) []string {
		out := make([]string, 0, len(ls))
		for _, x := range ls {
			out = append(out, x.Name)
		}
		return out
	}

	got := names(putHomeFirst(sites, "乙"))
	want := []string{"乙", "甲", "丙"}
	if len(got) != len(want) {
		t.Fatalf("长度不对: %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("首页排序不对: got %v want %v", got, want)
		}
	}

	// 首页本来就是第一个，不应改变
	if g := names(putHomeFirst(sites, "甲")); g[0] != "甲" || g[1] != "乙" || g[2] != "丙" {
		t.Fatalf("首位无需调整却被改动: %v", g)
	}
	// 找不到的源：原样返回
	if g := names(putHomeFirst(sites, "不存在")); g[0] != "甲" || g[2] != "丙" {
		t.Fatalf("未知首页不该改动列表: %v", g)
	}
	// 空首页 / 单个源：原样返回
	if g := names(putHomeFirst(sites, "")); g[0] != "甲" {
		t.Fatalf("空首页不该改动: %v", g)
	}
	if g := names(putHomeFirst([]store.Site{{Name: "独苗"}}, "独苗")); len(g) != 1 {
		t.Fatalf("单源列表异常: %v", g)
	}
	// 原切片不应被修改
	if sites[0].Name != "甲" {
		t.Fatal("putHomeFirst 修改了原切片")
	}
}
