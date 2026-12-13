package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/becauseyour/xiaoqibox/internal/auth"
	"github.com/becauseyour/xiaoqibox/internal/store"
)

// loginPOST 发一个合法的同源登录请求。
func loginPOST(env *testEnv, username, password, ip string) *httptest.ResponseRecorder {
	form := url.Values{"username": {username}, "password": {password}}
	r := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
	r.Host = "tv.example.com"
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Origin", "http://tv.example.com")
	if ip != "" {
		r.RemoteAddr = ip + ":12345"
	}
	w := httptest.NewRecorder()
	env.srv.Handler().ServeHTTP(w, r)
	return w
}

func newUser(t *testing.T, env *testEnv, name, pwd, role string) *store.User {
	t.Helper()
	hash, err := auth.HashPassword(pwd)
	if err != nil {
		t.Fatalf("生成密码失败: %v", err)
	}
	if _, err := env.st.CreateUser(name, hash, role, ""); err != nil {
		t.Fatalf("创建用户失败: %v", err)
	}
	u, err := env.st.UserByName(name)
	if err != nil {
		t.Fatalf("查询用户失败: %v", err)
	}
	return u
}

// 注意：测试环境里 s.pages 是空的，render 会退化成 500「模板缺失」。
// 所以这里不断言 200，只断言「有没有走到成功分支」——成功的标志是下发
// 了会话 cookie 且状态是 302 跳转。
func TestLoginSuccessSetsSession(t *testing.T) {
	env := newTestEnv(t, nil)
	newUser(t, env, "alice", "correct-pw", store.RoleUser)

	w := loginPOST(env, "alice", "correct-pw", "8.8.8.8")
	if w.Code != http.StatusFound {
		t.Fatalf("登录成功应 302，得到 %d（body=%s）", w.Code, w.Body.String())
	}
	found := false
	for _, c := range w.Result().Cookies() {
		if c.Name == cookieName && c.Value != "" {
			found = true
		}
	}
	if !found {
		t.Fatal("登录成功应下发会话 cookie")
	}
}

func TestLoginWrongPasswordDoesNotSetSession(t *testing.T) {
	env := newTestEnv(t, nil)
	newUser(t, env, "bob", "correct-pw", store.RoleUser)

	w := loginPOST(env, "bob", "wrong-pw", "8.8.8.9")
	for _, c := range w.Result().Cookies() {
		if c.Name == cookieName && c.Value != "" {
			t.Fatal("密码错误时不应下发会话 cookie")
		}
	}
}

// 用户名不存在与密码错误应走同一分支，不能因为响应差异泄露账号是否存在。
func TestLoginUnknownUserBehavesLikeWrongPassword(t *testing.T) {
	env := newTestEnv(t, nil)
	newUser(t, env, "carol", "correct-pw", store.RoleUser)

	w1 := loginPOST(env, "carol", "wrong-pw", "8.8.4.1")
	w2 := loginPOST(env, "no-such-user", "wrong-pw", "8.8.4.2")

	if w1.Code != w2.Code {
		t.Fatalf("账号不存在与密码错误的状态码应一致：%d vs %d", w1.Code, w2.Code)
	}
}

func TestLoginBannedUserRejected(t *testing.T) {
	env := newTestEnv(t, nil)
	u := newUser(t, env, "dave", "correct-pw", store.RoleUser)
	if err := env.st.SetUserStatus(u.ID, store.StatusBanned); err != nil {
		t.Fatalf("封禁失败: %v", err)
	}

	w := loginPOST(env, "dave", "correct-pw", "8.8.8.10")
	if w.Code == http.StatusFound {
		t.Fatal("被封禁账号即使密码正确也不应登录成功")
	}
	for _, c := range w.Result().Cookies() {
		if c.Name == cookieName && c.Value != "" {
			t.Fatal("被封禁账号不应拿到会话 cookie")
		}
	}
}

// 连续失败 5 次后应被锁，第 6 次即使密码正确也拒绝。
func TestLoginLocksAfterRepeatedFailures(t *testing.T) {
	env := newTestEnv(t, nil)
	newUser(t, env, "erin", "correct-pw", store.RoleUser)

	for i := 0; i < 5; i++ {
		loginPOST(env, "erin", "wrong-pw", "1.2.3.4")
	}
	w := loginPOST(env, "erin", "correct-pw", "1.2.3.4")
	if w.Code == http.StatusFound {
		t.Fatal("失败 5 次后应被锁定，正确密码也不应放行")
	}
	if !env.srv.loginGuard.blocked("1.2.3.4") {
		t.Fatal("该 IP 应处于锁定状态")
	}

	// 换一个 IP 不受影响，避免一个人被锁牵连整个办公室。
	w2 := loginPOST(env, "erin", "correct-pw", "5.6.7.8")
	if w2.Code != http.StatusFound {
		t.Fatalf("其他 IP 应能正常登录，得到 %d", w2.Code)
	}
}

// 登录成功要清掉该 IP 的失败计数，否则之前几次手滑会影响下次。
func TestLoginSuccessResetsFailures(t *testing.T) {
	env := newTestEnv(t, nil)
	newUser(t, env, "frank", "correct-pw", store.RoleUser)

	for i := 0; i < 3; i++ {
		loginPOST(env, "frank", "wrong-pw", "9.9.9.9")
	}
	if env.srv.loginGuard.blocked("9.9.9.9") {
		t.Fatal("3 次失败不应锁定")
	}
	w := loginPOST(env, "frank", "correct-pw", "9.9.9.9")
	if w.Code != http.StatusFound {
		t.Fatalf("第 4 次正确密码应登录成功，得到 %d", w.Code)
	}
	if env.srv.loginGuard.blocked("9.9.9.9") {
		t.Fatal("登录成功后应清空失败计数")
	}
}

// 登录成功应刷新 last_login_ip。
func TestLoginRecordsIP(t *testing.T) {
	env := newTestEnv(t, nil)
	u := newUser(t, env, "grace", "correct-pw", store.RoleUser)

	if w := loginPOST(env, "grace", "correct-pw", "203.0.113.7"); w.Code != http.StatusFound {
		t.Fatalf("登录失败: %d", w.Code)
	}
	got, err := env.st.UserByID(u.ID)
	if err != nil {
		t.Fatalf("查询用户失败: %v", err)
	}
	if got.LastLoginIP != "203.0.113.7" {
		t.Fatalf("应记录登录 IP 203.0.113.7，得到 %q", got.LastLoginIP)
	}
}

// 跨站表单提交必须在进入登录逻辑前被挡掉。
func TestLoginCrossOriginRejected(t *testing.T) {
	env := newTestEnv(t, nil)
	newUser(t, env, "heidi", "correct-pw", store.RoleUser)

	form := url.Values{"username": {"heidi"}, "password": {"correct-pw"}}
	r := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
	r.Host = "tv.example.com"
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Origin", "http://evil.example.com")
	w := httptest.NewRecorder()
	env.srv.Handler().ServeHTTP(w, r)

	if w.Code != http.StatusForbidden {
		t.Fatalf("跨站登录提交应 403，得到 %d", w.Code)
	}
	for _, c := range w.Result().Cookies() {
		if c.Name == cookieName && c.Value != "" {
			t.Fatal("跨站提交不应拿到会话 cookie")
		}
	}
}

// next 参数只接受站内路径，挡掉开放重定向。
func TestLoginRejectsExternalNext(t *testing.T) {
	env := newTestEnv(t, nil)
	newUser(t, env, "ivan", "correct-pw", store.RoleUser)

	form := url.Values{
		"username": {"ivan"},
		"password": {"correct-pw"},
		"next":     {"//evil.example.com/x"},
	}
	r := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
	r.Host = "tv.example.com"
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Origin", "http://tv.example.com")
	w := httptest.NewRecorder()
	env.srv.Handler().ServeHTTP(w, r)

	if w.Code != http.StatusFound {
		t.Fatalf("应登录成功并 302，得到 %d", w.Code)
	}
	loc := w.Header().Get("Location")
	if strings.Contains(loc, "evil.example.com") {
		t.Fatalf("跳转目标不应指向外部站点，得到 %q", loc)
	}
}
