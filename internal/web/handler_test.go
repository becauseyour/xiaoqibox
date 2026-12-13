package web

import (
	"encoding/json"
	"html/template"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/becauseyour/xiaoqibox/internal/auth"
	"github.com/becauseyour/xiaoqibox/internal/config"
	"github.com/becauseyour/xiaoqibox/internal/logx"
	"github.com/becauseyour/xiaoqibox/internal/store"
)

// TestMain 把日志压到 Error，避免每个用例的访问日志把测试输出淹掉。
func TestMain(m *testing.M) {
	logx.SetLevel(logx.Error)
	os.Exit(m.Run())
}

// testEnv 是一个最小可用的服务实例：真实 SQLite、真实鉴权，模板留空。
//
// 这里刻意不走 New()：New 需要 embed 的模板资源，而本包的测试只需要验证
// 路由、鉴权、限流、安全头这些不依赖模板渲染的行为。模板缺失时 renderError
// 会退化成 http.Error，状态码依然准确。
type testEnv struct {
	srv *Server
	st  *store.Store
	am  *auth.Manager
}

func newTestEnv(t *testing.T, tweak func(*config.Config)) *testEnv {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	// 生产环境启动时一定会跑 Migrate，测试环境也要跑，否则表结构永远停在
	// 初始版本：后续版本补上的列（sites.kind 等）在测试里不存在，凡是写
	// 站点的用例都会因为「no column named kind」挂掉，而线上却正常。
	if err := st.Migrate(); err != nil {
		t.Fatalf("数据库迁移失败: %v", err)
	}

	cfg := &config.Config{
		Port:      "7812",
		DataDir:   dir,
		SiteName:  "测试站",
		RateLimit: 0, // 默认关，单项测试自行开启
	}
	if tweak != nil {
		tweak(cfg)
	}

	am := auth.NewManager("test-secret-please-change-0123456789", time.Hour)
	s := &Server{
		cfg:        cfg,
		st:         st,
		auth:       am,
		pages:      map[string]*template.Template{},
		loginGuard: &guard{fails: map[string]*failInfo{}},
		result:     newResultCache(),
		detail:     newDetailCache(),
	}
	if cfg.RateLimit > 0 {
		s.rlUpstream = newLimiter(cfg.RateLimit, cfg.RateLimit/4)
		s.rlSub = newLimiter(cfg.RateLimit*4, cfg.RateLimit)
	}
	return &testEnv{srv: s, st: st, am: am}
}

// createUser 建一个指定角色的用户并返回 ID。
func (e *testEnv) createUser(t *testing.T, name, role string) int64 {
	t.Helper()
	hash, err := auth.HashPassword("pass123456")
	if err != nil {
		t.Fatalf("生成密码失败: %v", err)
	}
	u, err := e.st.CreateUser(name, hash, role, "")
	if err != nil {
		t.Fatalf("建用户失败: %v", err)
	}
	return u.ID
}

// get 发一个带会话的 GET 请求。
func (e *testEnv) get(t *testing.T, path string, uid int64) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, path, nil)
	r.Host = "tv.example.com"
	// 默认当作本机来源：/metrics 只对内网开放，用默认的公网测试地址会 404。
	r.RemoteAddr = "127.0.0.1:54321"
	if uid > 0 {
		r.AddCookie(&http.Cookie{Name: cookieName, Value: e.am.Sign(uid)})
	}
	w := httptest.NewRecorder()
	e.srv.Handler().ServeHTTP(w, r)
	return w
}

func TestUnauthenticatedRedirectsToLogin(t *testing.T) {
	env := newTestEnv(t, nil)
	w := env.get(t, "/me", 0)

	if w.Code != http.StatusFound {
		t.Fatalf("未登录应 302，得到 %d", w.Code)
	}
	if loc := w.Header().Get("Location"); !strings.HasPrefix(loc, "/login") {
		t.Fatalf("应跳登录页，得到 %q", loc)
	}
}

func TestBannedUserIsRejected(t *testing.T) {
	env := newTestEnv(t, nil)
	uid := env.createUser(t, "bad", store.RoleUser)
	if err := env.st.SetUserStatus(uid, store.StatusBanned); err != nil {
		t.Fatalf("封禁失败: %v", err)
	}

	w := env.get(t, "/me", uid)
	if w.Code != http.StatusFound {
		t.Fatalf("被封用户应被重定向，得到 %d", w.Code)
	}
	if loc := w.Header().Get("Location"); !strings.Contains(loc, "err=banned") {
		t.Fatalf("应提示封禁，得到 %q", loc)
	}
	// 会话应被清除。
	found := false
	for _, c := range w.Result().Cookies() {
		if c.Name == cookieName && c.MaxAge < 0 {
			found = true
		}
	}
	if !found {
		t.Fatal("应下发清除会话的 Cookie")
	}
}

func TestDeletedUserSessionIsInvalidated(t *testing.T) {
	env := newTestEnv(t, nil)
	uid := env.createUser(t, "gone", store.RoleUser)
	// 直接删库里的用户，模拟「登录后被删号」。
	if _, err := env.st.DB().Exec(`DELETE FROM users WHERE id = ?`, uid); err != nil {
		t.Fatalf("删用户失败: %v", err)
	}

	w := env.get(t, "/me", uid)
	if w.Code != http.StatusFound {
		t.Fatalf("用户已不存在时应重定向，得到 %d", w.Code)
	}
	// 用户查不到时 userFromRequest 直接返回 nil，等价于「未登录」，
	// 因此这里拿到的是 next= 而不是 err=invalid，两者都算正确失效。
	if loc := w.Header().Get("Location"); !strings.HasPrefix(loc, "/login") {
		t.Fatalf("应跳登录页，得到 %q", loc)
	}
}

func TestNonAdminCannotAccessAdmin(t *testing.T) {
	env := newTestEnv(t, nil)
	uid := env.createUser(t, "plain", store.RoleUser)

	w := env.get(t, "/admin/users", uid)
	if w.Code != http.StatusForbidden {
		t.Fatalf("普通用户访问管理端应 403，得到 %d", w.Code)
	}
}

func TestAdminPassesAdminGate(t *testing.T) {
	env := newTestEnv(t, nil)
	uid := env.createUser(t, "boss", store.RoleAdmin)

	w := env.get(t, "/admin/users", uid)
	// 模板缺失会 500，但关键是不能是 403——说明鉴权已通过。
	if w.Code == http.StatusForbidden {
		t.Fatal("管理员不应被挡在管理端之外")
	}
}

func TestCrossOriginPostRejected(t *testing.T) {
	env := newTestEnv(t, nil)
	r := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader("username=a&password=b"))
	r.Host = "tv.example.com"
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Origin", "https://evil.example")
	w := httptest.NewRecorder()
	env.srv.Handler().ServeHTTP(w, r)

	if w.Code != http.StatusForbidden {
		t.Fatalf("跨站 POST 应 403，得到 %d", w.Code)
	}
}

func TestSameOriginPostPassesCsrf(t *testing.T) {
	env := newTestEnv(t, nil)
	r := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader("username=a&password=b"))
	r.Host = "tv.example.com"
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Origin", "https://tv.example.com")
	w := httptest.NewRecorder()
	env.srv.Handler().ServeHTTP(w, r)

	if w.Code == http.StatusForbidden {
		t.Fatal("同源 POST 不应被 CSRF 校验拦下")
	}
}

func TestRateLimitReturns429(t *testing.T) {
	// 每分钟 8 次、突发 2 次：前两次放行，第三次应被限流。
	env := newTestEnv(t, func(c *config.Config) { c.RateLimit = 8 })

	var last int
	for i := 0; i < 3; i++ {
		w := env.get(t, "/search?wd=x", 0)
		last = w.Code
		if i < 2 && w.Code == http.StatusTooManyRequests {
			t.Fatalf("第 %d 次不应被限流", i+1)
		}
	}
	if last != http.StatusTooManyRequests {
		t.Fatalf("超过突发额度后应 429，得到 %d", last)
	}
}

func TestRateLimitSendsRetryAfter(t *testing.T) {
	env := newTestEnv(t, func(c *config.Config) { c.RateLimit = 8 })
	for i := 0; i < 3; i++ {
		w := env.get(t, "/search?wd=x", 0)
		if w.Code == http.StatusTooManyRequests {
			if w.Header().Get("Retry-After") == "" {
				t.Fatal("429 响应应带 Retry-After")
			}
			return
		}
	}
	t.Fatal("未触发限流")
}

func TestHealthIsNotRateLimited(t *testing.T) {
	env := newTestEnv(t, func(c *config.Config) { c.RateLimit = 4 })
	for i := 0; i < 10; i++ {
		w := env.get(t, "/health", 0)
		if w.Code != http.StatusOK {
			t.Fatalf("健康检查不应被限流，第 %d 次得到 %d", i+1, w.Code)
		}
	}
}

func TestSecurityHeaders(t *testing.T) {
	env := newTestEnv(t, nil)
	w := env.get(t, "/health", 0)

	want := map[string]string{
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "SAMEORIGIN",
		"Referrer-Policy":        "same-origin",
		"Permissions-Policy":     "geolocation=(), microphone=(), camera=()",
	}
	for k, v := range want {
		if got := w.Header().Get(k); got != v {
			t.Fatalf("%s = %q，期望 %q", k, got, v)
		}
	}
	if w.Header().Get("Content-Security-Policy") == "" {
		t.Fatal("应设置 CSP")
	}
}

func TestHSTSOnlyOverHTTPS(t *testing.T) {
	env := newTestEnv(t, nil)

	// 纯 HTTP：不应发 HSTS，否则浏览器会强制升级，而服务端并没有 TLS。
	w := env.get(t, "/health", 0)
	if w.Header().Get("Strict-Transport-Security") != "" {
		t.Fatal("HTTP 请求不应返回 HSTS")
	}

	// 反代声明 https：应发 HSTS。
	r := httptest.NewRequest(http.MethodGet, "/health", nil)
	r.Host = "tv.example.com"
	r.Header.Set("X-Forwarded-Proto", "https")
	rec := httptest.NewRecorder()
	env.srv.Handler().ServeHTTP(rec, r)
	if rec.Header().Get("Strict-Transport-Security") == "" {
		t.Fatal("HTTPS 请求应返回 HSTS")
	}
}

func TestRequestIDEchoedToClient(t *testing.T) {
	env := newTestEnv(t, nil)
	w := env.get(t, "/health", 0)
	if w.Header().Get("X-Request-Id") == "" {
		t.Fatal("响应应带回请求 ID")
	}
}

func TestRequestIDIsHonored(t *testing.T) {
	env := newTestEnv(t, nil)
	r := httptest.NewRequest(http.MethodGet, "/health", nil)
	r.Host = "tv.example.com"
	r.Header.Set("X-Request-Id", "trace-abc")
	w := httptest.NewRecorder()
	env.srv.Handler().ServeHTTP(w, r)

	if got := w.Header().Get("X-Request-Id"); got != "trace-abc" {
		t.Fatalf("应沿用客户端请求 ID，得到 %q", got)
	}
}

func TestMetricsEndpointOutputsPrometheusFormat(t *testing.T) {
	env := newTestEnv(t, nil)
	// 先打一次请求，让计数非空。
	env.get(t, "/health", 0)

	w := env.get(t, "/metrics", 0)
	if w.Code != http.StatusOK {
		t.Fatalf("/metrics 应 200，得到 %d", w.Code)
	}
	body := w.Body.String()
	for _, want := range []string{
		"# TYPE xq_http_requests_total counter",
		`xq_http_requests_total{method="GET",path="/health",status="200"}`,
		"# TYPE go_goroutines gauge",
		"xq_cache_hits_total",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("/metrics 缺少 %q，实际输出:\n%s", want, body)
		}
	}
	if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "text/plain") {
		t.Fatalf("/metrics 的 Content-Type 应为 text/plain，得到 %q", ct)
	}
}

func TestNotFoundForLoggedInUser(t *testing.T) {
	env := newTestEnv(t, nil)
	uid := env.createUser(t, "someone", store.RoleUser)

	w := env.get(t, "/no-such-page", uid)
	if w.Code != http.StatusNotFound {
		t.Fatalf("已登录访问未知路径应 404，得到 %d", w.Code)
	}
}

func TestNotFoundRedirectsAnonymousToLogin(t *testing.T) {
	env := newTestEnv(t, nil)
	w := env.get(t, "/no-such-page", 0)
	if w.Code != http.StatusFound {
		t.Fatalf("匿名访问未知路径应跳登录，得到 %d", w.Code)
	}
}

func TestNormalizePath(t *testing.T) {
	cases := map[string]string{
		"/sub/abc.m3u":    "/sub/{slug}",
		"/live/12.m3u":    "/live/{id}.m3u",
		"/epg/3.xml":      "/epg/{name}.xml",
		"/static/app.css": "/static/{file}",
		"/health":         "/health",
		"/":               "/",
	}
	for in, want := range cases {
		if got := normalizePath(in); got != want {
			t.Fatalf("normalizePath(%q) = %q，期望 %q", in, got, want)
		}
	}
}

func TestHealthReportsOKWhenDBUsable(t *testing.T) {
	env := newTestEnv(t, nil)
	w := env.get(t, "/health", 0)

	if w.Code != http.StatusOK {
		t.Fatalf("库可用时应 200，得到 %d", w.Code)
	}
	var body struct {
		Status string `json:"status"`
		DB     string `json:"db"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("响应不是合法 JSON: %v（%s）", err, w.Body.String())
	}
	if body.Status != "ok" || body.DB != "ok" {
		t.Fatalf("期望 status=ok db=ok，得到 %+v", body)
	}
}

func TestHealthReports503WhenDBClosed(t *testing.T) {
	env := newTestEnv(t, nil)
	// 关掉底层连接，模拟数据库不可用（磁盘故障、文件被删等）。
	if err := env.st.Close(); err != nil {
		t.Fatalf("关闭数据库失败: %v", err)
	}

	w := env.get(t, "/health", 0)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("库不可用时应 503，得到 %d", w.Code)
	}
	var body struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("响应不是合法 JSON: %v", err)
	}
	if body.Status == "ok" {
		t.Fatal("库不可用时不应返回 status=ok")
	}
}
