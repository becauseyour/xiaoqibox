package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/becauseyour/xiaoqibox/internal/auth"
	"github.com/becauseyour/xiaoqibox/internal/store"
	"github.com/becauseyour/xiaoqibox/internal/vod"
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

	schemaVer, _ := s.st.SchemaVersion()
	// 站点健康度：按成功率升序，最差的排前面。管理员看这列就知道
	// 「用户说搜不到东西」是哪个源出的问题。
	health := s.vods.HealthSnapshot()
	unhealthy := 0
	for _, h := range health {
		if h.Stale {
			unhealthy++
		}
	}
	data := map[string]any{
		"UserCount":     len(users),
		"ActiveCount":   active,
		"BannedCount":   banned,
		"AdminCount":    admins,
		"InviteCount":   len(invites),
		"UsableInvite":  usableInvites,
		"SiteCount":     len(sites),
		"Stats":         stats,
		"Logs":          logs,
		"Base":          s.PublicBase(),
		"SchemaVersion": schemaVer,
		"SiteHealth":    health,
		"Unhealthy":     unhealthy,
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
	enabled := 0
	for _, x := range list {
		if x.Enabled {
			enabled++
		}
	}
	notice := ""
	switch c.Query("ok") {
	case "imported":
		notice = fmt.Sprintf("导入完成：实测 %s 个站点，新增 %s 个可用站点",
			c.Query("tested"), c.Query("added"))
		if v := c.Query("failed"); v != "" && v != "0" {
			notice += "（" + v + " 个不可用已跳过）"
		}
	case "saved":
		notice = "已保存"
	}
	errMsg := ""
	switch c.Query("err") {
	case "empty":
		errMsg = "名称和接口地址不能为空"
	case "dup":
		errMsg = "该接口已经存在，不要重复添加"
	}
	data := map[string]any{
		"Sites":          list,
		"Total":          len(list),
		"Enabled":        enabled,
		"Presets":        s.presets(),
		"ParseSignModes": vod.ParseSignModes,
		"Notice":         notice,
		"ErrMsg":         errMsg,
	}
	s.render(c, "admin_sites", data)
}

func (s *Server) handleAdminSiteSave(c *Ctx) {
	id := parseID(c.Form("id"))
	name := strings.TrimSpace(c.Form("name"))
	api := vod.NormalizeAPI(c.Form("api"))
	enabled := c.Form("enabled") == "1"
	sortN, _ := strconv.Atoi(c.Form("sort"))

	// 同接口不允许重复添加
	if cur, err := s.st.ListSites(false); err == nil {
		for _, x := range cur {
			if x.API == api && x.ID != id {
				http.Redirect(c.W, c.R, "/admin/sites?err=dup", http.StatusFound)
				return
			}
		}
	}

	if name == "" || api == "" {
		http.Redirect(c.W, c.R, "/admin/sites?err=empty", http.StatusFound)
		return
	}
	site := &store.Site{
		ID:        id,
		Name:      name,
		API:       api,
		Enabled:   enabled,
		Sort:      sortN,
		Kind:      c.Form("kind"),
		ParseAPI:  c.Form("parse_api"),
		ParseType: atoiSafe(c.Form("parse_type")),
		ParseExt:  c.Form("parse_ext"),
		ParseSign: c.Form("parse_sign"),
		ParseKey:  c.Form("parse_key"),
		Ext:       c.Form("ext"),
	}
	if err := s.st.SaveSite(site); err != nil {
		http.Redirect(c.W, c.R, "/admin/sites?err=save", http.StatusFound)
		return
	}
	http.Redirect(c.W, c.R, "/admin/sites?ok=saved", http.StatusFound)
}

func (s *Server) handleAdminSiteDelete(c *Ctx) {
	id := parseID(c.Form("id"))
	_ = s.st.DeleteSite(id)
	http.Redirect(c.W, c.R, "/admin/sites", http.StatusFound)
}

// handleAdminSiteToggle 列表页快速启用/停用。
func (s *Server) handleAdminSiteToggle(c *Ctx) {
	id := parseID(c.Form("id"))
	on := c.Form("enabled") == "1"
	if t, err := s.st.SiteByID(id); err == nil {
		_ = s.st.UpdateSite(t.ID, t.Name, t.API, on, t.Sort)
	}
	http.Redirect(c.W, c.R, "/admin/sites", http.StatusFound)
}

// handleAdminSiteTest 测试一个接口地址是否可用（返回 JSON，供页面即时显示）。
func (s *Server) handleAdminSiteTest(c *Ctx) {
	api := c.Query("api")
	if api == "" {
		api = c.Form("api")
	}
	res := s.vods.Client.Check(c.R.Context(), api)
	writeJSON(c, 200, map[string]any{
		"ok":         res.OK,
		"msg":        res.Msg,
		"elapsed_ms": res.Elapsed,
		"total":      res.Total,
		"class_num":  res.ClassNum,
		"samples":    res.Samples,
		"api":        res.API,
	})
}

// handleAdminParseTest 测试解析服务：用一个真实播放页试解析，返回是否拿到直链。
func (s *Server) handleAdminParseTest(c *Ctx) {
	api := c.Query("api")
	if api == "" {
		api = c.Form("api")
	}
	sign := c.Query("sign")
	key := c.Query("key")
	sample := c.Query("sample")

	x := &store.Site{ParseAPI: api, ParseSign: sign, ParseKey: key}
	cfg := signConfigOf(x)

	ctx, cancel := context.WithTimeout(c.R.Context(), 18*time.Second)
	defer cancel()
	p := vod.NewTVBoxParser()
	ok, msg := p.CheckParse(ctx, api, cfg, sample)

	reqURL := vod.BuildParseURL(api, sampleOrDefault(sample), cfg)
	writeJSON(c, 200, map[string]any{
		"ok":      ok,
		"msg":     msg,
		"request": shortenURL(reqURL, 200),
	})
}

func sampleOrDefault(s string) string {
	if strings.TrimSpace(s) == "" {
		return "https://www.iqiyi.com/v_19rrooxbfw.html"
	}
	return s
}

func shortenURL(u string, n int) string {
	r := []rune(u)
	if len(r) <= n {
		return u
	}
	return string(r[:n]) + "…"
}

// presetRow 预置站点 + 当前是否已添加。
type presetRow struct {
	Name   string
	API    string
	Note   string
	Exists bool
}

func (s *Server) presets() []presetRow {
	cur, _ := s.st.ListSites(false)
	have := map[string]bool{}
	for _, x := range cur {
		have[strings.TrimSpace(x.API)] = true
	}
	out := make([]presetRow, 0, len(vod.Presets))
	for _, p := range vod.Presets {
		out = append(out, presetRow{
			Name: p.Name, API: p.API, Note: p.Note,
			Exists: have[p.API],
		})
	}
	return out
}

// handleAdminSiteImport 一键导入预置站点：并发实测，只加入真正可用的。
func (s *Server) handleAdminSiteImport(c *Ctx) {
	// 请求可能较慢，先返回页面，由前端异步触发；这里同步执行但限制总时长
	ctx, cancel := context.WithTimeout(c.R.Context(), 25*time.Second)
	defer cancel()

	cur, _ := s.st.ListSites(false)
	have := map[string]bool{}
	maxSort := 0
	for _, x := range cur {
		have[strings.TrimSpace(x.API)] = true
		if x.Sort > maxSort {
			maxSort = x.Sort
		}
	}

	apis := make([]string, 0, len(vod.Presets))
	names := map[string]string{}
	for _, p := range vod.Presets {
		if have[p.API] {
			continue
		}
		apis = append(apis, p.API)
		names[p.API] = p.Name
	}
	if len(apis) == 0 {
		http.Redirect(c.W, c.R, "/admin/sites?ok=imported&added=0", http.StatusFound)
		return
	}
	results := s.vods.Client.CheckMany(ctx, apis)
	added := 0
	for _, r := range results {
		if !r.OK {
			continue
		}
		maxSort++
		_ = s.st.CreateSite(names[r.API], r.API, true, maxSort)
		added++
	}
	// 结果通过查询参数回传页面，管理端直接展示
	skipped := 0
	for _, r := range results {
		if !r.OK {
			skipped++
		}
	}
	_ = s.st.SetSetting("sites_import_at", strconv.FormatInt(nowUnix(), 10))
	http.Redirect(c.W, c.R,
		fmt.Sprintf("/admin/sites?ok=imported&added=%d&tested=%d&failed=%d",
			added, len(results), skipped),
		http.StatusFound)
}

func (s *Server) handleAdminLive(c *Ctx) {
	list, _ := s.st.ListLiveSources(false)
	base := s.PublicBase()
	tok := s.playlistToken(c.User.ID)

	// 每个源单独一条订阅地址，客户端里可以只订这一个源
	urls := make(map[int64]string, len(list))
	epgHosts := make(map[int64]string, len(list))
	anyEPG := false
	for _, x := range list {
		urls[x.ID] = fmt.Sprintf("%s/live/%d.m3u?token=%s", base, x.ID, tok)
		if h := epgHost(x.EPG); h != "" {
			epgHosts[x.ID] = h
			anyEPG = true
		}
	}
	data := map[string]any{
		"Sources":        list,
		"SrcStats":       s.live.SourceStats(),
		"Stats":          s.live.Stats(),
		"Base":           base,
		"LiveURLs":       urls,
		"EPGHosts":       epgHosts,
		"HasEPG":         anyEPG,
		"AllEPG":         base + "/epg/all.xml?token=" + tok,
		"AllM3U":         base + "/playlist.m3u?token=" + tok,
		"AllTVBox":       base + "/tvbox/config.json?token=" + tok,
		"GlobalInterval": s.live.GlobalIntervalMin(),
		"Notice":         "",
	}
	switch c.Query("ok") {
	case "added":
		data["Notice"] = "已添加，稍后自动同步（也可点「立即重新拉取」）"
	case "syncing":
		data["Notice"] = "已开始后台同步，一分钟后刷新本页查看"
	case "epg":
		data["Notice"] = "节目单地址已保存"
	case "interval":
		data["Notice"] = "更新间隔已保存，下次到点生效"
	case "edited":
		data["Notice"] = "名称和地址已保存，正在后台重新拉取" +
			"（换了地址会接着测速一次），稍后刷新本页查看"
	}
	switch c.Query("err") {
	case "exists":
		data["Notice"] = "同名直播源已存在"
	case "empty":
		data["Notice"] = "名称和地址都不能为空"
	case "save":
		data["Notice"] = "保存失败，直播源可能已被删除"
	}
	s.render(c, "admin_live", data)
}

// parseIntervalMin 解析更新间隔（分钟）。空/非法视为 0（跟随全局），上限 7 天。
func parseIntervalMin(s string) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n <= 0 {
		return 0
	}
	if n > 7*24*60 {
		return 7 * 24 * 60
	}
	return n
}

func (s *Server) handleAdminLiveAdd(c *Ctx) {
	name := c.Form("name")
	u := c.Form("url")
	epg := c.Form("epg")
	if name == "" || u == "" {
		http.Redirect(c.W, c.R, "/admin/live?err=empty", http.StatusFound)
		return
	}
	if err := s.st.AddLiveSource(name, u, epg, true, parseIntervalMin(c.Form("interval"))); err != nil {
		http.Redirect(c.W, c.R, "/admin/live?err=exists", http.StatusFound)
		return
	}
	http.Redirect(c.W, c.R, "/admin/live?ok=added", http.StatusFound)
}

// handleAdminLiveEdit 修改直播源的名称与 M3U 地址（内置源也能改，
// 改完就不再跟随默认地址，升级时也不会被覆盖）。
func (s *Server) handleAdminLiveEdit(c *Ctx) {
	id := parseID(c.Form("id"))
	name := c.Form("name")
	// 地址取原文而不是 c.Form：Ctx.Form 会 TrimSpace，库里若存着带空格的旧地址，
	// 用户什么都不改点保存也会被判定成「换了地址」，白白作废一份缓存。
	// 判空仍按去空格后的结果来。
	u := c.R.FormValue("url")
	if id <= 0 || strings.TrimSpace(name) == "" || strings.TrimSpace(u) == "" {
		http.Redirect(c.W, c.R, "/admin/live?err=empty", http.StatusFound)
		return
	}
	// 改名前先记下旧名字：已发布数据都按源名做键，改完不搬键的话，
	// 下面那次 Reconcile 会把这个源当成「已删除」把数据整段裁掉。
	// 顺带记下地址是否真的变了：换地址才需要重新测速，只改名不必白跑几分钟。
	oldName := ""
	urlChanged := false
	if cur, err := s.st.LiveSourceByID(id); err == nil {
		oldName = cur.Name
		urlChanged = cur.URL != u
	}
	if err := s.st.UpdateLiveSource(id, name, u); err != nil {
		// 名称重复和「源被删了」是两回事，提示要分开，否则管理员会去翻已删除的源
		if errors.Is(err, store.ErrNameExists) {
			http.Redirect(c.W, c.R, "/admin/live?err=exists", http.StatusFound)
			return
		}
		http.Redirect(c.W, c.R, "/admin/live?err=save", http.StatusFound)
		return
	}
	// 改完立刻后台拉一次：新地址要马上看到效果，而不是等下一个更新周期。
	// 地址变过这件事记在库里的 url_changed_at，重启后也不会被「数量骤减」
	// 保护误判成源站异常而退回旧数据。
	//
	// 用 SyncOrRetry 而不是裸 Sync：撞上定时同步时直接放弃会让这次修改
	// 白等一个周期。
	//
	// 测速放在同步之后而不是之前：上一轮测速的结果是旧线路的，先测一遍新线路
	// 还不在列表里，测了也是白测；同步成功后列表已经整份换成新地址的数据，
	// 这时测速才有意义，也能让订阅列表尽快回到精简态（否则会一直是全量）。
	go func() {
		// 改过名字时先把已发布数据的键搬到新名字，再重排分组；
		// 顺序反了会把整个源当成已删除裁掉。
		if oldName != "" {
			s.live.RenameSource(oldName, name)
		}
		// 只改了名字时，已发布数据里还挂着旧名字的分组，先原地重排一次；
		// 不做这一步，/live/{id}.m3u 要等到下次同步才有内容。
		s.live.Reconcile()
		ctx := contextBackground()
		if err := s.live.SyncOrRetry(ctx); err != nil {
			return
		}
		// 只有地址真的变了才测速：只改名时拉回来的还是同一批线路，
		// 白跑几分钟还会把列表短暂压成精简态。开关与并发锁由 Speedtest 自己判断。
		if urlChanged {
			s.live.Speedtest(ctx)
		}
	}()
	http.Redirect(c.W, c.R, "/admin/live?ok=edited", http.StatusFound)
}

// handleAdminLiveInterval 设置某个直播源的独立更新间隔。
func (s *Server) handleAdminLiveInterval(c *Ctx) {
	id := parseID(c.Form("id"))
	if id <= 0 {
		http.Redirect(c.W, c.R, "/admin/live", http.StatusFound)
		return
	}
	_ = s.st.SetLiveSourceInterval(id, parseIntervalMin(c.Form("interval")))
	http.Redirect(c.W, c.R, "/admin/live?ok=interval", http.StatusFound)
}

func (s *Server) handleAdminLiveToggle(c *Ctx) {
	id := parseID(c.Form("id"))
	on := c.Form("enabled") == "1"
	_ = s.st.SetLiveSourceEnabled(id, on)
	// 立刻把已发布的数据裁一遍：停用后 /live/{id}.m3u 还能拿到这个源的频道，
	// 而 PlaylistOf 在源没有数据时会退回全量，客户端看到的是别的源的列表。
	go func() {
		s.live.Reconcile()
		// 重新启用时缓存已被裁掉，且这个源上一次的拉取时间还留着，
		// 不主动拉一次就要等一整个更新周期（默认 24 小时）才有内容。
		if on {
			_ = s.live.SyncOrRetry(contextBackground())
		}
	}()
	http.Redirect(c.W, c.R, "/admin/live", http.StatusFound)
}

func (s *Server) handleAdminLiveDelete(c *Ctx) {
	id := parseID(c.Form("id"))
	_ = s.st.DeleteLiveSource(id)
	// 删掉的源必须马上从已发布数据里消失，理由同上面的「停用」
	go s.live.Reconcile()
	http.Redirect(c.W, c.R, "/admin/live", http.StatusFound)
}

func (s *Server) handleAdminLiveSync(c *Ctx) {
	go func() {
		ctx := contextBackground()
		// 已经有同步在跑时等它结束再补一轮，不要直接把这次点击丢掉
		if err := s.live.SyncOrRetry(ctx); err == nil {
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
