package store

import (
	"strings"
	"testing"
)

func TestBuildAliases(t *testing.T) {
	js := BuildAliases(
		map[string]string{"非凡资源": " 小非 ", "空的": "  ", "长名字": string(make([]byte, 0))},
		map[string]string{"3": "央视"},
	)
	if js == "" {
		t.Fatal("别名表不该为空")
	}
	sub := &Subscription{Aliases: js}
	if got := sub.SiteAlias("非凡资源"); got != "小非" {
		t.Fatalf("影视源别名不对: %q", got)
	}
	if got := sub.SiteAlias("空的"); got != "" {
		t.Fatal("空白别名不该进库")
	}
	if got := sub.LiveAlias(3); got != "央视" {
		t.Fatalf("直播源别名不对: %q", got)
	}
	if sub.LiveAlias(9) != "" {
		t.Fatal("没配的源不该有别名")
	}
	if BuildAliases(map[string]string{"a": "  "}, nil) != "" {
		t.Fatal("全空时应存空串")
	}
	// 坏 JSON 不能让订阅挂掉
	bad := &Subscription{Aliases: "{not json"}
	if bad.SiteAlias("x") != "" || bad.LiveAlias(1) != "" {
		t.Fatal("坏数据应当作无别名")
	}
}

func TestCleanAlias(t *testing.T) {
	if got := cleanAlias("  a\nb\tc  "); got != "a b c" {
		t.Fatalf("控制字符清理不对: %q", got)
	}
	long := make([]rune, 60)
	for i := range long {
		long[i] = '字'
	}
	if n := len([]rune(cleanAlias(string(long)))); n != 40 {
		t.Fatalf("超长别名应截到 40 字，实际 %d", n)
	}
}

func TestCleanHomeSite(t *testing.T) {
	long := strings.Repeat("超", 50) // 超过别名 40 字上限的源名
	cases := []struct {
		name  string
		home  string
		sites string
		want  string
	}{
		{"不固定", "", "甲,乙", ""},
		{"全部源时可任意首页", "丙", "", "丙"},
		{"在选中源内", "乙", "甲,乙,丙", "乙"},
		{"不在选中源内", "丁", "甲,乙,丙", ""},
		{"去空白", "  乙  ", "甲,乙", "乙"},
		{"带控制字符", "乙\n丙", "", "乙 丙"},
		// 源名不能按别名规则截断，否则长名源设了首页也不生效
		{"超长源名不截断", long, long, long},
		{"超长源名仍在选中列表内", long, "甲," + long + ",乙", long},
	}
	for _, c := range cases {
		if got := cleanHomeSite(c.home, c.sites); got != c.want {
			t.Errorf("%s: cleanHomeSite(%q,%q)=%q, want %q", c.name, c.home, c.sites, got, c.want)
		}
	}
}

// TestCleanAliasStillTruncates 确认别名仍然保留 40 字上限（改 cleanText 后不能被放开）。
func TestCleanAliasStillTruncates(t *testing.T) {
	long := strings.Repeat("超", 50)
	if got := cleanAlias(long); len([]rune(got)) != 40 {
		t.Errorf("别名应截断到 40 字，实际 %d 字", len([]rune(got)))
	}
	if got := cleanAlias("  正常别名\n"); got != "正常别名" {
		t.Errorf("别名清洗错: %q", got)
	}
}
