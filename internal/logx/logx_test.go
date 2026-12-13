package logx

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestParseLevel(t *testing.T) {
	cases := []struct {
		in   string
		want Level
		ok   bool
	}{
		{"debug", Debug, true},
		{"DEBUG", Debug, true},
		{" info ", Info, true},
		{"", Info, true},
		{"warn", Warn, true},
		{"warning", Warn, true},
		{"error", Error, true},
		{"verbose", Info, false},
		{"3", Info, false},
	}
	for _, c := range cases {
		got, ok := ParseLevel(c.in, Info)
		if got != c.want || ok != c.ok {
			t.Fatalf("ParseLevel(%q) = (%v, %v)，期望 (%v, %v)", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestEnabledFollowsSetLevel(t *testing.T) {
	defer SetLevel(Info)

	SetLevel(Warn)
	if Enabled(Debug) || Enabled(Info) {
		t.Fatal("设为 Warn 后，Debug/Info 不应启用")
	}
	if !Enabled(Warn) || !Enabled(Error) {
		t.Fatal("设为 Warn 后，Warn/Error 应启用")
	}

	SetLevel(Debug)
	if !Enabled(Debug) {
		t.Fatal("设为 Debug 后，Debug 应启用")
	}
}

func TestFieldsRenderSorted(t *testing.T) {
	f := Fields{"status": 500, "path": "/x", "method": "POST"}
	got := f.render()
	// 按键名排序，保证同一类日志字段顺序稳定。
	want := ` method=POST path=/x status=500`
	if got != want {
		t.Fatalf("render = %q，期望 %q", got, want)
	}
}

func TestFieldsRenderQuotes(t *testing.T) {
	cases := []struct {
		name string
		val  any
		want string
	}{
		{"含空格", "hello world", ` k="hello world"`},
		{"含引号", `say "hi"`, ` k="say 'hi'"`},
		{"空字符串", "", ` k=""`},
		{"普通", "abc", ` k=abc`},
		{"布尔", true, ` k=true`},
		{"错误", errors.New("boom"), ` k=boom`},
		{"时长", 3 * time.Millisecond, ` k=3ms`},
	}
	for _, c := range cases {
		got := Fields{"k": c.val}.render()
		if got != c.want {
			t.Fatalf("%s: render = %q，期望 %q", c.name, got, c.want)
		}
	}
}

func TestFieldsRenderEmpty(t *testing.T) {
	if got := (Fields{}).render(); got != "" {
		t.Fatalf("空字段应渲染为空串，得到 %q", got)
	}
	if got := (Fields(nil)).render(); got != "" {
		t.Fatalf("nil 字段应渲染为空串，得到 %q", got)
	}
}

func TestWriteBelowLevelIsDropped(t *testing.T) {
	// 低于级别的日志不应产生任何输出；这里主要验证不会 panic 且能正常返回。
	defer SetLevel(Info)
	SetLevel(Error)
	Debugf("不该出现", Fields{"a": 1})
	Infof("也不该出现", nil)
	Errorf("应该出现", Fields{"k": "v"})
}

func TestLevelString(t *testing.T) {
	pairs := map[Level]string{
		Debug: "DEBUG", Info: "INFO", Warn: "WARN", Error: "ERROR", Level(99): "INFO",
	}
	for l, want := range pairs {
		if got := l.String(); got != want {
			t.Fatalf("Level(%d).String() = %q，期望 %q", l, got, want)
		}
	}
}

func TestFieldsRenderNilValue(t *testing.T) {
	got := Fields{"k": nil}.render()
	if !strings.Contains(got, `k=""`) {
		t.Fatalf("nil 值应渲染为空引号，得到 %q", got)
	}
}
