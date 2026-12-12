package web

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/becauseyour/xiaoqibox/internal/auth"
	"github.com/becauseyour/xiaoqibox/internal/store"
)

func (s *Server) handleAdminDashboard(c *Ctx) {
	users, _ := s.st.ListUsers()
	invites, _ := s.st.ListInvites()
	sites, _ := s.st.ListSites(false)
	logs, _ := s.st.RecentLogs(8)
	stats := s.live.Stats()

	active, banned, admins := 0, 0, 0
	for _, u := range users {
		if u.IsBanned() {
			banned++
		} else {
			active++
		}
		if u.IsAdmin() {
			admins++
		}
	}
	usableInvites := 0
	for i := range invites {
		if invites[i].Usable() {
			usableInvites++
		}
	}

	data := map[string]any{
		"UserCount":    len(users),
		"ActiveCount":  active,
		"BannedCount":  banned,
		"AdminCount":   admins,
		"InviteCount":  len(invites),
		"UsableInvite": usableInvites,
		"SiteCount":    len(sites),
		"Stats":        stats,
		"Logs":         logs,
		"Base":         s.PublicBase(),
	}
	s.render(c, "admin_dashboard", data)
}

func (s *Server) handleAdminUsers(c *Ctx) {
	users, _ := s.st.ListUsers()
	q := strings.ToLower(c.Query("q"))
	if q != "" {
		filtered := make([]store.User, 0, len(users))
		for _, u := range users {
			if strings.Contains(strings.ToLower(u.Username), q) {
				filtered = append(filtered, u)
			}
		}
		users = filtered
	}
	data := map[string]any{
		"Users": users,
		"Query": q,
		"Total": len(users),
	}
	s.render(c, "admin_users", data)
}

func (s *Server) handleAdminUserStatus(c *Ctx) {
	id := parseID(c.Form("id"))
	status := c.Form("status")
	if status != store.StatusActive && status != store.StatusBanned {
		http.Redirect(c.W, c.R, "/admin/users", http.StatusFound)
		return
	}
	if id == c.User.ID && status == store.StatusBanned {
		http.Redirect(c.W, c.R, "/admin/users?err=self", http.StatusFound)
		return
	}
	_ = s.st.SetUserStatus(id, status)
	http.Redirect(c.W, c.R, "/admin/users", http.StatusFound)
}

func (s *Server) handleAdminUserRole(c *Ctx) {
	id := parseID(c.Form("id"))
	role := c.Form("role")
	if role != store.RoleAdmin && role != store.RoleUser {
		http.Redirect(c.W, c.R, "/admin/users", http.StatusFound)
		return
	}
	// 不允许把自己降级（防止没有管理员）
	if id == c.User.ID && role == store.RoleUser {
		http.Redirect(c.W, c.R, "/admin/users?err=self", http.StatusFound)
		return
	}
	// 不允许把最后一个管理员降级
	if role == store.RoleUser {
		if t, err := s.st.UserByID(id); err == nil && t.IsAdmin() {
			if n, _ := s.st.CountAdmins(); n <= 1 {
				http.Redirect(c.W, c.R, "/admin/users?err=lastadmin", http.StatusFound)
				return
			}
		}
	}
	_ = s.st.SetUserRole(id, role)
	http.Redirect(c.W, c.R, "/admin/users", http.StatusFound)
}

func (s *Server) handleAdminUserDelete(c *Ctx) {
	id := parseID(c.Form("id"))
	if id == c.User.ID {
		http.Redirect(c.W, c.R, "/admin/users?err=self", http.StatusFound)
		return
	}
	if t, err := s.st.UserByID(id); err == nil && t.IsAdmin() {
		if n, _ := s.st.CountAdmins(); n <= 1 {
			http.Redirect(c.W, c.R, "/admin/users?err=lastadmin", http.StatusFound)
			return
		}
	}
	_ = s.st.DeleteUser(id)
	http.Redirect(c.W, c.R, "/admin/users", http.StatusFound)
}

func (s *Server) handleAdminUserPassword(c *Ctx) {
	id := parseID(c.Form("id"))
	pw := c.Form("password")
	if len(pw) < 6 {
		http.Redirect(c.W, c.R, "/admin/users?err=weak", http.StatusFound)
		return
	}
	hash, err := auth.HashPassword(pw)
	if err != nil {
		http.Redirect(c.W, c.R, "/admin/users?err=fail", http.StatusFound)
		return
	}
	_ = s.st.SetUserPassword(id, hash)
	http.Redirect(c.W, c.R, "/admin/users?ok=pwd", http.StatusFound)
}

func (s *Server) handleAdminInvites(c *Ctx) {
	list, _ := s.st.ListInvites()
	// 生成一条待复制的新码（页面显示用）
	data := map[string]any{
		"Invites":    list,
		"NewSnippet": auth.RandomToken(4),
	}
	s.render(c, "admin_invites", data)
}

func (s *Server) handleAdminInviteCreate(c *Ctx) {
	code := strings.TrimSpace(c.Form("code"))
	if code == "" {
		code = strings.ToUpper(auth.RandomToken(4))
	}
	maxUses, _ := strconv.Atoi(c.Form("max_uses"))
	days, _ := strconv.Atoi(c.Form("days"))
	var expires int64
	if days > 0 {
		expires = nowUnix() + int64(days)*86400
	}
	if _, err := s.st.CreateInvite(code, c.User.ID, maxUses, expires); err != nil {
		http.Redirect(c.W, c.R, "/admin/invites?err=exists", http.StatusFound)
		return
	}
	http.Redirect(c.W, c.R, "/admin/invites?ok=created", http.StatusFound)
}

func (s *Server) handleAdminInviteToggle(c *Ctx) {
	id := parseID(c.Form("id"))
	status := c.Form("status")
	if status != "active" && status != "disabled" {
		http.Redirect(c.W, c.R, "/admin/invites", http.StatusFound)
		return
	}
	_ = s.st.SetInviteStatus(id, status)
	http.Redirect(c.W, c.R, "/admin/invites", http.StatusFound)
}

func (s *Server) handleAdminInviteDelete(c *Ctx) {
	id := parseID(c.Form("id"))
	_ = s.st.DeleteInvite(id)
	http.Redirect(c.W, c.R, "/admin/invites", http.StatusFound)
}

func (s *Server) handleAdminSites(c *Ctx) {
	list, _ := s.st.ListSites(false)
	data := map[string]any{"Sites": list}
	s.render(c, "admin_sites", data)
}

func (s *Server) handleAdminSiteSave(c *Ctx) {
	id := parseID(c.Form("id"))
	name := c.Form("name")
	api := c.Form("api")
	enabled := c.Form("enabled") == "1"
	sortN, _ := strconv.Atoi(c.Form("sort"))

	if name == "" || api == "" {
		http.Redirect(c.W, c.R, "/admin/sites?err=empty", http.StatusFound)
		return
	}
	if id > 0 {
		_ = s.st.UpdateSite(id, name, api, enabled, sortN)
	} else {
		_ = s.st.CreateSite(name, api, enabled, sortN)
	}
	http.Redirect(c.W, c.R, "/admin/sites?ok=saved", http.StatusFound)
}

func (s *Server) handleAdminSiteDelete(c *Ctx) {
	id := parseID(c.Form("id"))
	_ = s.st.DeleteSite(id)
	http.Redirect(c.W, c.R, "/admin/sites", http.StatusFound)
}

func (s *Server) handleAdminLive(c *Ctx) {
	list, _ := s.st.ListLiveSources(false)
	data := map[string]any{
		"Sources": list,
		"Stats":   s.live.Stats(),
		"Base":    s.PublicBase(),
	}
	s.render(c, "admin_live", data)
}

func (s *Server) handleAdminLiveAdd(c *Ctx) {
	name := c.Form("name")
	u := c.Form("url")
	if name == "" || u == "" {
		http.Redirect(c.W, c.R, "/admin/live?err=empty", http.StatusFound)
		return
	}
	if err := s.st.AddLiveSource(name, u, true); err != nil {
		http.Redirect(c.W, c.R, "/admin/live?err=exists", http.StatusFound)
		return
	}
	http.Redirect(c.W, c.R, "/admin/live?ok=added", http.StatusFound)
}

func (s *Server) handleAdminLiveToggle(c *Ctx) {
	id := parseID(c.Form("id"))
	on := c.Form("enabled") == "1"
	_ = s.st.SetLiveSourceEnabled(id, on)
	http.Redirect(c.W, c.R, "/admin/live", http.StatusFound)
}

func (s *Server) handleAdminLiveDelete(c *Ctx) {
	id := parseID(c.Form("id"))
	_ = s.st.DeleteLiveSource(id)
	http.Redirect(c.W, c.R, "/admin/live", http.StatusFound)
}

func (s *Server) handleAdminLiveSync(c *Ctx) {
	go func() {
		ctx := contextBackground()
		if err := s.live.Sync(ctx); err == nil {
			s.live.Speedtest(ctx)
		}
	}()
	http.Redirect(c.W, c.R, "/admin/live?ok=syncing", http.StatusFound)
}

func (s *Server) handleAdminLogs(c *Ctx) {
	logs, _ := s.st.RecentLogs(200)
	data := map[string]any{"Logs": logs}
	s.render(c, "admin_logs", data)
}

func (s *Server) handleAdminSettings(c *Ctx) {
	okMsg := ""
	if c.Query("ok") == "saved" {
		okMsg = "已保存"
	}
	data := map[string]any{
		"SiteName":     s.st.Setting("site_name", s.cfg.SiteName),
		"Announcement": s.st.Setting("announcement", ""),
		"AllowReg":     s.st.Setting("allow_register", "1") == "1",
		"Base":         s.PublicBase(),
		"PublicToken":  s.playlistToken(c.User.ID),
		"AdminUser":    c.User.Username,
		"OK":           okMsg,
	}
	s.render(c, "admin_settings", data)
}

func (s *Server) handleAdminSettingsSave(c *Ctx) {
	siteName := c.Form("site_name")
	if siteName == "" {
		siteName = s.cfg.SiteName
	}
	_ = s.st.SetSetting("site_name", siteName)
	_ = s.st.SetSetting("announcement", c.Form("announcement"))
	allow := "0"
	if c.Form("allow_register") == "1" {
		allow = "1"
	}
	_ = s.st.SetSetting("allow_register", allow)
	http.Redirect(c.W, c.R, "/admin/settings?ok=saved", http.StatusFound)
}

// playlistToken 生成用户专属的订阅令牌。
func (s *Server) playlistToken(uid int64) string {
	return s.auth.SignScoped("pl", uid)
}

// userByPlaylistToken 用订阅令牌换用户。
func (s *Server) userByPlaylistToken(tok string) *store.User {
	uid, ok := s.auth.VerifyScoped("pl", tok)
	if !ok {
		return nil
	}
	u, err := s.st.UserByID(uid)
	if err != nil || u.IsBanned() {
		return nil
	}
	return u
}
