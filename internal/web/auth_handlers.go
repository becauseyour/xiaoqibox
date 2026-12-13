package web

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/becauseyour/xiaoqibox/internal/auth"
	"github.com/becauseyour/xiaoqibox/internal/store"
)

var reUsername = regexp.MustCompile(`^[a-zA-Z0-9_]{3,20}$`)

// handleHealth 供容器健康检查与外部拨测使用。
//
// 之前无条件返回 ok，进程活着但数据库锁死 / 磁盘满时也照样报健康，
// 编排层不会重启，用户看到的是页面一直转圈。现在真的查一次库。
// 只回 status 与简短的 error 分类，不把内部路径和 SQL 错误细节吐给外部。
func (s *Server) handleHealth(c *Ctx) {
	c.W.Header().Set("Content-Type", "application/json; charset=utf-8")
	c.W.Header().Set("Cache-Control", "no-store")

	ctx, cancel := context.WithTimeout(c.R.Context(), 2*time.Second)
	defer cancel()

	if err := s.st.DB().PingContext(ctx); err != nil {
		c.W.WriteHeader(http.StatusServiceUnavailable)
		_, _ = c.W.Write([]byte(`{"status":"degraded","db":"unreachable"}`))
		return
	}
	// Ping 只证明连接可用；再跑一条最轻的语句，确认库不是只读或锁死状态。
	var one int
	if err := s.st.DB().QueryRowContext(ctx, `SELECT 1`).Scan(&one); err != nil {
		c.W.WriteHeader(http.StatusServiceUnavailable)
		_, _ = c.W.Write([]byte(`{"status":"degraded","db":"unusable"}`))
		return
	}
	_, _ = c.W.Write([]byte(`{"status":"ok","db":"ok"}`))
}

func (s *Server) handleStatic(c *Ctx) {
	s.static.ServeHTTP(c.W, c.R)
}

// safeNextPath 只接受站内绝对路径。
//
// 浏览器会把 Location 里的反斜杠当成斜杠，所以 "/\\evil.com" 实际等价于
// "//evil.com"（协议相对地址），构成开放重定向；顺便挡掉 CR/LF 防头注入。
func safeNextPath(p string) string {
	if p == "" || p[0] != '/' || strings.HasPrefix(p, "//") {
		return "/"
	}
	if strings.ContainsAny(p, "\\\r\n\t") {
		return "/"
	}
	return p
}

func (s *Server) handleLoginPage(c *Ctx) {
	if u := s.userFromRequest(c.R); u != nil && !u.IsBanned() {
		http.Redirect(c.W, c.R, "/", http.StatusFound)
		return
	}
	data := map[string]any{
		"Next": safeNextPath(c.Query("next")),
	}
	switch c.Query("err") {
	case "banned":
		data["Error"] = "该账号已被封禁，请联系管理员"
	case "invalid":
		data["Error"] = "登录已失效，请重新登录"
	}
	if c.Query("ok") == "registered" {
		data["OK"] = "注册成功，请登录"
	}
	s.render(c, "login", data)
}

func (s *Server) handleLoginPost(c *Ctx) {
	ip := c.IP()
	if s.loginGuard.blocked(ip) {
		s.render(c, "login", map[string]any{"Error": "尝试次数过多，请 10 分钟后再试"})
		return
	}
	username := c.Form("username")
	password := c.Form("password")
	next := safeNextPath(c.Form("next"))

	u, err := s.st.UserByName(username)
	if err != nil || !auth.CheckPassword(u.PasswordHash, password) {
		s.loginGuard.fail(ip)
		_ = s.st.AddLoginLog(0, username, ip, c.R.UserAgent(), false)
		s.render(c, "login", map[string]any{
			"Error":    "用户名或密码错误",
			"Username": username,
			"Next":     next,
		})
		return
	}
	if u.IsBanned() {
		_ = s.st.AddLoginLog(u.ID, username, ip, c.R.UserAgent(), false)
		s.render(c, "login", map[string]any{
			"Error":    "该账号已被封禁，请联系管理员",
			"Username": username,
		})
		return
	}
	s.loginGuard.reset(ip)
	_ = s.st.TouchLogin(u.ID, ip)
	_ = s.st.AddLoginLog(u.ID, username, ip, c.R.UserAgent(), true)
	s.setSession(c.W, c.R, u.ID)
	http.Redirect(c.W, c.R, next, http.StatusFound)
}

func (s *Server) handleRegisterPage(c *Ctx) {
	data := map[string]any{
		"InviteCode": c.Query("code"),
	}
	s.render(c, "register", data)
}

func (s *Server) handleRegisterPost(c *Ctx) {
	username := c.Form("username")
	password := c.Form("password")
	password2 := c.Form("password2")
	code := c.Form("invite")

	fail := func(msg string) {
		s.render(c, "register", map[string]any{
			"Error":      msg,
			"Username":   username,
			"InviteCode": code,
		})
	}

	if !reUsername.MatchString(username) {
		fail("用户名需为 3-20 位字母、数字或下划线")
		return
	}
	if len(password) < 6 {
		fail("密码至少 6 位")
		return
	}
	if password != password2 {
		fail("两次输入的密码不一致")
		return
	}
	if strings.TrimSpace(code) == "" {
		fail("请输入邀请码")
		return
	}
	if s.st.Setting("allow_register", "1") != "1" {
		fail("当前未开放注册，请联系管理员")
		return
	}

	// 邀请码是否可用（预先校验，给出准确提示）
	inv, err := s.st.InviteByCode(code)
	if err != nil {
		fail("邀请码无效")
		return
	}
	if !inv.Usable() {
		fail("邀请码已停用、已过期或已达使用上限")
		return
	}

	if _, err := s.st.UserByName(username); err == nil {
		fail("该用户名已被占用")
		return
	} else if !errors.Is(err, store.ErrNotFound) {
		fail("数据库繁忙，请稍后重试")
		return
	}

	// 先把密码哈希算好，再进事务。哈希失败时邀请码一次都还没扣。
	hash, err := auth.HashPassword(password)
	if err != nil {
		fail("密码处理失败")
		return
	}
	// 扣邀请码次数与建用户在同一个事务里，建用户失败会整体回滚。
	u, err := s.st.RegisterWithInvite(username, hash, code)
	if err != nil {
		switch {
		case store.IsInviteErr(err):
			// 邀请码无效/停用/过期/超限，原文可以直接展示
			msg := err.Error()
			if i := strings.Index(msg, ": "); i >= 0 {
				msg = msg[i+2:]
			}
			fail(msg)
		case store.IsUsernameTaken(err):
			fail("该用户名已被占用")
		default:
			fail("注册失败，请稍后重试")
		}
		return
	}
	_ = s.st.AddLoginLog(u.ID, username, c.IP(), c.R.UserAgent(), true)
	s.setSession(c.W, c.R, u.ID)
	http.Redirect(c.W, c.R, "/", http.StatusFound)
}

func (s *Server) handleLogout(c *Ctx) {
	s.clearSession(c.W, c.R)
	http.Redirect(c.W, c.R, "/login", http.StatusFound)
}

// handleChangePassword 用户自己改密码。
func (s *Server) handleChangePassword(c *Ctx) {
	old := c.Form("old")
	np := c.Form("new")
	np2 := c.Form("new2")
	if !auth.CheckPassword(c.User.PasswordHash, old) {
		http.Redirect(c.W, c.R, "/me?err=old", http.StatusFound)
		return
	}
	if len(np) < 6 || np != np2 {
		http.Redirect(c.W, c.R, "/me?err=weak", http.StatusFound)
		return
	}
	hash, err := auth.HashPassword(np)
	if err != nil {
		http.Redirect(c.W, c.R, "/me?err=fail", http.StatusFound)
		return
	}
	if err := s.st.SetUserPassword(c.User.ID, hash); err != nil {
		http.Redirect(c.W, c.R, "/me?err=fail", http.StatusFound)
		return
	}
	http.Redirect(c.W, c.R, "/me?ok=pwd", http.StatusFound)
}
