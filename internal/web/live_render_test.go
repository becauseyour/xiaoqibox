package web

import (
	"bytes"
	"compress/gzip"
	"html/template"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/becauseyour/xiaoqibox/internal/config"
	"github.com/becauseyour/xiaoqibox/internal/live"
	"github.com/becauseyour/xiaoqibox/internal/store"
)

func newLiveRenderServer(t *testing.T) *Server {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	s := &Server{
		cfg:   &config.Config{SiteName: "小七影视"},
		st:    st,
		live:  live.NewManager(st, dir, time.Hour, false, 2),
		pages: map[string]*template.Template{},
		fsys:  os.DirFS("../../web"),
	}
	if err := s.loadTemplates(); err != nil {
		t.Fatalf("加载模板失败: %v", err)
	}
	return s
}

func renderLiveAs(t *testing.T, s *Server, username string) string {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/live", nil)
	c := &Ctx{W: rec, R: req, User: &store.User{
		ID: 1, Username: username, Role: store.RoleUser, Status: store.StatusActive,
	}}
	s.renderLive(c)
	if rec.Code != http.StatusOK {
		t.Fatalf("渲染返回 %d", rec.Code)
	}
	return rec.Body.String()
}

// 直播页的 content 片段被缓存，但用户名在 base 布局里。
// 这里守住最要命的一条：缓存不能把 A 的用户名渲染给 B。
func TestRenderLiveDoesNotLeakUserAcrossCache(t *testing.T) {
	s := newLiveRenderServer(t)

	alice := renderLiveAs(t, s, "alice")
	if !strings.Contains(alice, "alice") {
		t.Fatalf("alice 的页面里没有自己的用户名")
	}

	bob := renderLiveAs(t, s, "bob")
	if !strings.Contains(bob, "bob") {
		t.Fatalf("bob 的页面里没有自己的用户名")
	}
	if strings.Contains(bob, "alice") {
		t.Fatalf("缓存串号：bob 的页面里出现了 alice")
	}
}

// 同一用户连续渲染应当一致，且片段确实被缓存复用（不跨 30 秒时间片时）。
func TestRenderLiveReusesCachedFragment(t *testing.T) {
	s := newLiveRenderServer(t)

	a := renderLiveAs(t, s, "u")
	key1, body1 := s.livePage.key, s.livePage.body
	if body1 == "" {
		t.Fatal("首次渲染后应该已缓存片段")
	}
	if !strings.Contains(key1, strconv.FormatUint(s.live.Version(), 10)) {
		t.Fatalf("缓存 key 应包含数据版本号: %s", key1)
	}

	b := renderLiveAs(t, s, "u")
	if s.livePage.key == key1 && s.livePage.body != body1 {
		t.Fatal("同 key 的第二次渲染应复用同一份片段，而不是重新生成")
	}
	if a != b {
		t.Fatal("同一用户两次渲染的输出应完全一致")
	}
}

func TestLivePageCacheGetSet(t *testing.T) {
	var c livePageCache
	if _, ok := c.get("k1"); ok {
		t.Fatal("空缓存不应命中")
	}
	c.set("k1", "<p>x</p>")
	if v, ok := c.get("k1"); !ok || v != "<p>x</p>" {
		t.Fatalf("写入后应命中: %q %v", v, ok)
	}
	if _, ok := c.get("k2"); ok {
		t.Fatal("不同 key 不应命中")
	}
	c.set("k2", "<p>y</p>")
	if _, ok := c.get("k1"); ok {
		t.Fatal("只有一份缓存，换 key 后旧 key 应失效")
	}
	if v, ok := c.get("k2"); !ok || v != "<p>y</p>" {
		t.Fatalf("新 key 应命中: %q %v", v, ok)
	}
}

func TestAcceptsGzip(t *testing.T) {
	cases := []struct {
		ae   string
		want bool
	}{
		{"", false},
		{"identity", false},
		{"gzip", true},
		{"gzip, deflate, br", true},
		{"deflate, GZIP", true},
		{"gzip;q=0", false},
		{"gzip;q=0.0, deflate", false},
	}
	for _, c := range cases {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		if c.ae != "" {
			r.Header.Set("Accept-Encoding", c.ae)
		}
		if got := acceptsGzip(r); got != c.want {
			t.Errorf("acceptsGzip(%q) = %v, want %v", c.ae, got, c.want)
		}
	}
}

func TestWriteTextBodyGzip(t *testing.T) {
	body := []byte(strings.Repeat("#EXTM3U\n#EXTINF:-1,频道\nhttp://a/b.m3u8\n", 200))

	// 支持 gzip：应该压缩，且内容可还原
	r := httptest.NewRequest(http.MethodGet, "/playlist.m3u", nil)
	r.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	writeTextBody(rec, r, "audio/x-mpegurl; charset=utf-8", body)

	if got := rec.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", got)
	}
	zr, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("响应不是合法 gzip: %v", err)
	}
	plain, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("解压失败: %v", err)
	}
	if !bytes.Equal(plain, body) {
		t.Fatalf("解压后内容不一致：%d vs %d 字节", len(plain), len(body))
	}
	if rec.Body.Len() >= len(body) {
		t.Fatalf("压缩后反而更大: %d >= %d", rec.Body.Len(), len(body))
	}

	// 不声明 gzip：原样输出
	r2 := httptest.NewRequest(http.MethodGet, "/playlist.m3u", nil)
	rec2 := httptest.NewRecorder()
	writeTextBody(rec2, r2, "audio/x-mpegurl; charset=utf-8", body)
	if rec2.Header().Get("Content-Encoding") != "" {
		t.Fatalf("未声明 gzip 却压缩了")
	}
	if !bytes.Equal(rec2.Body.Bytes(), body) {
		t.Fatalf("未压缩时内容被改动")
	}

	// 太小的响应不值得压
	small := []byte("#EXTM3U\n")
	r3 := httptest.NewRequest(http.MethodGet, "/x", nil)
	r3.Header.Set("Accept-Encoding", "gzip")
	rec3 := httptest.NewRecorder()
	writeTextBody(rec3, r3, "text/plain", small)
	if rec3.Header().Get("Content-Encoding") != "" {
		t.Fatalf("小响应不应该压缩")
	}
}
