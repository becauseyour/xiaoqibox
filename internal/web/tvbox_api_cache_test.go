package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
)

func resetTVBoxCache(t *testing.T) {
	t.Helper()
	tvboxCache.mu.Lock()
	tvboxCache.m = map[string]ttlItem{}
	tvboxCache.mu.Unlock()
	t.Cleanup(func() {
		tvboxCache.mu.Lock()
		tvboxCache.m = map[string]ttlItem{}
		tvboxCache.mu.Unlock()
	})
}

func getTVBoxAPI(t *testing.T, env *testEnv, uid int64, q url.Values) *httptest.ResponseRecorder {
	t.Helper()
	q.Set("token", env.srv.playlistToken(uid))
	req := httptest.NewRequest(http.MethodGet, "/tvbox/api?"+q.Encode(), nil)
	req.RemoteAddr = "127.0.0.1:45678"
	rec := httptest.NewRecorder()
	env.srv.Handler().ServeHTTP(rec, req)
	return rec
}

// OK影视切首页、翻页、搜索时会对 /tvbox/api 发大量重复请求。
// 这些请求必须命中短缓存，不能再一比一打到资源站，否则客户端越多越慢。
func TestTVBoxAPIListUsesShortCache(t *testing.T) {
	resetTVBoxCache(t)
	env := newTestEnv(t, nil)

	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":1,"list":[]}`))
	}))
	defer up.Close()

	if err := env.st.CreateSite("缓存源", up.URL, true, 1); err != nil {
		t.Fatalf("创建站点失败: %v", err)
	}
	alice := env.createUser(t, "alice", "user")
	bob := env.createUser(t, "bob", "user")

	q := url.Values{"site": {"缓存源"}, "ac": {"list"}}
	first := getTVBoxAPI(t, env, alice, q)
	if first.Code != http.StatusOK {
		t.Fatalf("首次请求返回 %d: %s", first.Code, first.Body.String())
	}
	if got := first.Header().Get("X-XQ-Cache"); got == "HIT" {
		t.Fatal("首次请求不应命中缓存")
	}

	second := getTVBoxAPI(t, env, bob, q)
	if second.Code != http.StatusOK {
		t.Fatalf("第二次请求返回 %d: %s", second.Code, second.Body.String())
	}
	if got := second.Header().Get("X-XQ-Cache"); got != "HIT" {
		t.Fatalf("第二次请求应命中缓存，得到 %q", got)
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("上游应只被请求 1 次，实际 %d 次", got)
	}
}

// detail 的播放地址可能带时效签名，不能落进列表短缓存；
// 它仍然走原有的播放地址解析缓存。
func TestTVBoxAPIDetailBypassesListCache(t *testing.T) {
	resetTVBoxCache(t)
	env := newTestEnv(t, nil)

	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":1,"list":[]}`))
	}))
	defer up.Close()

	if err := env.st.CreateSite("详情源", up.URL, true, 1); err != nil {
		t.Fatalf("创建站点失败: %v", err)
	}
	uid := env.createUser(t, "detail-user", "user")

	q := url.Values{"site": {"详情源"}, "ac": {"detail"}, "ids": {"123"}}
	for i := 0; i < 2; i++ {
		rec := getTVBoxAPI(t, env, uid, q)
		if rec.Code != http.StatusOK {
			t.Fatalf("第 %d 次详情请求返回 %d: %s", i+1, rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("X-XQ-Cache"); got == "HIT" {
			t.Fatal("详情请求不应命中列表缓存")
		}
	}
	if got := hits.Load(); got != 2 {
		t.Fatalf("详情请求应每次都读上游，实际 %d 次", got)
	}
}
