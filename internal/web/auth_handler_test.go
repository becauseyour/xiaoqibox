package web

import "testing"

func TestSafeNextPath(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", "/"},
		{"/", "/"},
		{"/me", "/me"},
		{"/search?wd=x", "/search?wd=x"},
		{"/admin/live?ok=1", "/admin/live?ok=1"},
		// 协议相对地址与站外地址
		{"//evil.com", "/"},
		{"//evil.com/x", "/"},
		{"https://evil.com", "/"},
		{"http://evil.com", "/"},
		{"evil.com", "/"},
		// 浏览器把反斜杠归一化成斜杠：/\evil.com 等价 //evil.com
		{`/\evil.com`, "/"},
		{`/\\evil.com`, "/"},
		{"/a\\b", "/"},
		// 头注入
		{"/a\r\nSet-Cookie: x=1", "/"},
		{"/a\nb", "/"},
		{"/a\tb", "/"},
	}
	for _, c := range cases {
		if got := safeNextPath(c.in); got != c.want {
			t.Errorf("safeNextPath(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
