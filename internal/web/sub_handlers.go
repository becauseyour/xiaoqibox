package web

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/becauseyour/xiaoqibox/internal/store"
)

// ---------- 订阅地址（客户端用） ----------

// handleSubEntry 处理 /sub/{slug}.json 与 /sub/{slug}.m3u。
// 一条地址就是一套「选定影视源 + 选定直播源」的订阅。
func (s *Server) handleSubEntry(c *Ctx) {
	rest := strings.TrimPrefix(c.R.URL.Path, "/sub/")
	rest = strings.TrimPrefix(rest, "/")
	if rest == "" {
		http.NotFound(c.W, c.R)
		return
	}

	// 取后缀决定输出格式；没写后缀默认给 TVBox 配置
	format := "json"
	slug := rest
	switch {
	case strings.HasSuffix(rest, ".json"):
		slug = strings.TrimSuffix(rest, ".json")
	case strings.HasSuffix(rest, ".m3u"):
		slug, format = strings.TrimSuffix(rest, ".m3u"), "m3u"
	case strings.HasSuffix(rest, ".m3u8"):
		slug, format = strings.TrimSuffix(rest, ".m3u8"), "m3u"
	}

	u := s.subUser(c)
	if u == nil {
		if format == "m3u" {
			c.W.Header().Set("Content-Type", "text/plain; charset=utf-8")
			c.W.WriteHeader(http.StatusUnauthorized)
			c.W.Write([]byte("unauthorized: 缺少或无效的 token\n"))
			return
		}
		writeJSON(c, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
		return
	}

	sub, err := s.st.SubscriptionBySlug(slug)
	if err != nil || sub == nil {
		if format == "m3u" {
			c.W.Header().Set("Content-Type", "text/plain; charset=utf-8")
			c.W.WriteHeader(http.StatusNotFound)
			c.W.Write([]byte("#EXTM3U\n# 订阅方案不存在\n"))
			return
		}
		writeJSON(c, http.StatusNotFound, map[string]any{"error": "subscription not found"})
		return
	}
	// 别人的私有方案不给看（管理员除外）
	if sub.OwnerID != 0 && sub.OwnerID != u.ID && !u.IsAdmin() {
		if format == "m3u" {
			c.W.Header().Set("Content-Type", "text/plain; charset=utf-8")
			c.W.WriteHeader(http.StatusForbidden)
			c.W.Write([]byte("#EXTM3U\n# 这是别人的订阅方案\n"))
			return
		}
		writeJSON(c, http.StatusForbidden, map[string]any{"error": "forbidden"})
		return
	}
	if !sub.Enabled {
		if format == "m3u" {
			c.W.Header().Set("Content-Type", "text/plain; charset=utf-8")
			c.W.WriteHeader(http.StatusForbidden)
			c.W.Write([]byte("#EXTM3U\n# 该订阅方案已停用\n"))
			return
		}
		writeJSON(c, http.StatusForbidden, map[string]any{"error": "subscription disabled"})
		return
	}

	if format == "m3u" {
		body := s.live.PlaylistOf(s.liveSourceNames(sub))
		body = s.withEPG(body, s.playlistToken(u.ID), sub)
		c.W.Header().Set("Content-Type", "audio/x-mpegurl; charset=utf-8")
		c.W.Header().Set("Content-Disposition",
			fmt.Sprintf(`inline; filename="%s.m3u"`, sub.Slug))
		c.W.Header().Set("Cache-Control", "no-cache")
		c.W.Write([]byte(body))
		return
	}

	writeJSON(c, http.StatusOK, s.buildTVBoxConfig(u, sub))
}

// handleLiveSourceM3U 处理 /live/{id}.m3u：单独订阅某一个直播源。
func (s *Server) handleLiveSourceM3U(c *Ctx) {
	u := s.subUser(c)
	if u == nil {
		c.W.Header().Set("Content-Type", "text/plain; charset=utf-8")
		c.W.WriteHeader(http.StatusUnauthorized)
		c.W.Write([]byte("unauthorized: 缺少或无效的 token\n"))
		return
	}
	rest := strings.TrimPrefix(c.R.URL.Path, "/live/")
	rest = strings.TrimSuffix(rest, "/")
	rest = strings.TrimSuffix(strings.TrimSuffix(rest, ".m3u"), ".m3u8")
	id := parseID(rest)
	if id <= 0 {
		http.NotFound(c.W, c.R)
		return
	}
	// 找这个源，用它的名字去频道里筛
	list, _ := s.st.ListLiveSources(false)
	name, epgURL := "", ""
	for _, x := range list {
		if x.ID == id {
			name, epgURL = x.Name, x.EPG
			break
		}
	}
	if name == "" {
		c.W.Header().Set("Content-Type", "text/plain; charset=utf-8")
		c.W.WriteHeader(http.StatusNotFound)
		c.W.Write([]byte("#EXTM3U\n# 直播源不存在\n"))
		return
	}
	body := s.live.PlaylistOf([]string{name})
	body = withTvgURL(body, s.epgURL(epgURL, s.playlistToken(u.ID)))
	c.W.Header().Set("Content-Type", "audio/x-mpegurl; charset=utf-8")
	c.W.Header().Set("Content-Disposition",
		fmt.Sprintf(`inline; filename="live-%d.m3u"`, id))
	c.W.Header().Set("Cache-Control", "no-cache")
	c.W.Write([]byte(body))
}

// subUser 订阅类地址的用户识别：token 参数优先，其次登录 cookie。
func (s *Server) subUser(c *Ctx) *store.User {
	if tok := c.Query("token"); tok != "" {
		if u := s.userByPlaylistToken(tok); u != nil && !u.IsBanned() {
			return u
		}
		return nil
	}
	u := s.userFromRequest(c.R)
	if u == nil || u.IsBanned() {
		return nil
	}
	return u
}

// liveSourceNames 把方案里选的直播源 ID 换成源名（频道按源名归档）。
// 方案没选任何人 -> 返回空，表示"全部"。
func (s *Server) liveSourceNames(sub *store.Subscription) []string {
	if sub == nil {
		return nil
	}
	ids := sub.LiveSourceIDs()
	if len(ids) == 0 {
		return nil
	}
	list, _ := s.st.ListLiveSources(false)
	want := map[int64]bool{}
	for _, id := range ids {
		want[id] = true
	}
	names := make([]string, 0, len(ids))
	for _, x := range list {
		if want[x.ID] {
			names = append(names, x.Name)
		}
	}
	return names
}

// putHomeFirst 把名为 home 的影视源提到列表首位，保持其余顺序不变。
// 找不到（源已删除或不在本方案内）时原样返回，避免客户端首页落到错误的源。
func putHomeFirst(sites []store.Site, home string) []store.Site {
	if home == "" || len(sites) < 2 {
		return sites
	}
	for i, x := range sites {
		if x.Name == home {
			if i == 0 {
				return sites
			}
			out := make([]store.Site, 0, len(sites))
			out = append(out, sites[i])
			out = append(out, sites[:i]...)
			out = append(out, sites[i+1:]...)
			return out
		}
	}
	return sites
}

// buildTVBoxConfig 生成 TVBox / 影视仓 / OK影视 / 猫影视 通用的配置文件。
// sub 为 nil 时输出全部启用的源（默认地址 /tvbox/config.json）。
func (s *Server) buildTVBoxConfig(u *store.User, sub *store.Subscription) map[string]any {
	base := s.PublicBase()
	tok := s.playlistToken(u.ID)

	// 影视源：按方案筛选，别名只改显示名，接口地址仍用原名
	want := map[string]bool{}
	if sub != nil {
		for _, n := range sub.SiteNames() {
			want[n] = true
		}
	}
	all, _ := s.st.ListSites(true)
	sites := make([]store.Site, 0, len(all))
	for _, x := range all {
		if len(want) > 0 && !want[x.Name] {
			continue
		}
		sites = append(sites, x)
	}
	// 固定首页：把设为首页的源提到首位。TVBox / 影视仓 / OK影视 / 猫影视
	// 加载配置后默认展示 sites[0]，因此排第一即可让客户端首页显示它。
	home := ""
	if sub != nil {
		home = strings.TrimSpace(sub.HomeSite)
	}
	sites = putHomeFirst(sites, home)
	siteList := make([]map[string]any, 0, len(sites))
	for i, x := range sites {
		show := x.Name
		if a := sub.SiteAlias(x.Name); a != "" {
			show = a
		}
		siteList = append(siteList, map[string]any{
			"key":         "xq" + itoa(i),
			"name":        show,
			"type":        1, // 1 = 苹果CMS JSON 采集接口（爬虫站点也翻译成这个格式）
			"api":         base + "/tvbox/api?site=" + url.QueryEscape(x.Name) + "&token=" + tok,
			"searchable":  1,
			"quickSearch": 1,
			"filterable":  0,
		})
	}

	// 直播源：每个启用的源单独一条，客户端里可直接切换
	liveAll, _ := s.st.ListLiveSources(true)
	pick := map[int64]bool{}
	if sub != nil {
		for _, id := range sub.LiveSourceIDs() {
			pick[id] = true
		}
	}
	liveList := make([]map[string]any, 0, len(liveAll)+1)
	for _, x := range liveAll {
		if len(pick) > 0 && !pick[x.ID] {
			continue
		}
		show := x.Name
		if a := sub.LiveAlias(x.ID); a != "" {
			show = a
		}
		item := map[string]any{
			"name": show,
			"type": 0, // 0 = 远程 M3U
			"url":  fmt.Sprintf("%s/live/%d.m3u?token=%s", base, x.ID, tok),
		}
		if x.EPG != "" {
			item["epg"] = s.epgURL(x.EPG, tok)
		}
		liveList = append(liveList, item)
	}
	// 合并视图放最前面：一锅端，省得客户端里挨个切
	if len(liveList) > 1 {
		mergedURL := base + "/playlist.m3u?token=" + tok
		if sub != nil {
			mergedURL = fmt.Sprintf("%s/sub/%s.m3u?token=%s",
				base, url.PathEscape(sub.Slug), tok)
		}
		merged := map[string]any{
			"name": "小七直播（全部）",
			"type": 0,
			"url":  mergedURL,
		}
		if s.hasEPG() {
			merged["epg"] = s.epgURL("all", tok)
		}
		liveList = append([]map[string]any{merged}, liveList...)
	}

	cfg := map[string]any{
		"sites": siteList,
		"lives": liveList,
		"flags": []string{
			"youku", "qq", "iqiyi", "qiyi", "letv", "sohu", "tudou",
			"pptv", "mgtv", "wasu", "bilibili",
		},
		"wallpaper": "",
	}
	if sub != nil {
		cfg["name"] = sub.Name
	}
	return cfg
}

// ---------- 管理端 ----------

// sitePick / livePick 是方案编辑表单里的一行：勾选项 + 可选别名。
type sitePick struct {
	Name    string
	Kind    string
	Alias   string
	Enabled bool
}

type livePick struct {
	ID      int64
	Name    string
	Alias   string
	Builtin bool
	Enabled bool
}

// pickLists 生成方案编辑表单用到的两组勾选项。
func (s *Server) pickLists(sub *store.Subscription) ([]sitePick, []livePick) {
	sites, _ := s.st.ListSites(false)
	lives, _ := s.st.ListLiveSources(false)
	sp := make([]sitePick, 0, len(sites))
	for _, x := range sites {
		sp = append(sp, sitePick{
			Name: x.Name, Kind: x.Kind, Alias: sub.SiteAlias(x.Name), Enabled: x.Enabled,
		})
	}
	lp := make([]livePick, 0, len(lives))
	for _, x := range lives {
		lp = append(lp, livePick{
			ID: x.ID, Name: x.Name, Alias: sub.LiveAlias(x.ID),
			Builtin: x.Builtin, Enabled: x.Enabled,
		})
	}
	return sp, lp
}

// aliasInputs 从表单读别名：字段名形如 sa:源名 / la:直播源ID。
func aliasInputs(r *http.Request) (map[string]string, map[string]string) {
	sites := map[string]string{}
	lives := map[string]string{}
	if err := r.ParseForm(); err != nil {
		return sites, lives
	}
	for k, vs := range r.Form {
		if len(vs) == 0 {
			continue
		}
		switch {
		case strings.HasPrefix(k, "sa:"):
			sites[strings.TrimPrefix(k, "sa:")] = vs[0]
		case strings.HasPrefix(k, "la:"):
			lives[strings.TrimPrefix(k, "la:")] = vs[0]
		}
	}
	return sites, lives
}

// handleAdminSubs 订阅方案管理页。
func (s *Server) handleAdminSubs(c *Ctx) {
	list, _ := s.st.ListSubscriptions()
	lives, _ := s.st.ListLiveSources(false)

	base := s.PublicBase()
	tok := s.playlistToken(c.User.ID)

	// 给每个方案拼出可直接复制的地址
	type subView struct {
		store.Subscription
		SiteNamesShow string
		LiveNamesShow string
		HomeShow      string
		OwnerName     string
		TVBoxURL      string
		M3UURL        string
	}
	liveName := map[int64]string{}
	for _, x := range lives {
		liveName[x.ID] = x.Name
	}
	ownerName := map[int64]string{}
	views := make([]subView, 0, len(list))
	for _, sub := range list {
		v := subView{Subscription: sub}
		if names := sub.SiteNames(); len(names) > 0 {
			al := sub.AliasMap().Sites
			ns := make([]string, 0, len(names))
			for _, n := range names {
				if a := strings.TrimSpace(al[n]); a != "" {
					ns = append(ns, n+"→"+a)
				} else {
					ns = append(ns, n)
				}
			}
			v.SiteNamesShow = strings.Join(ns, "、")
		} else {
			v.SiteNamesShow = "全部影视源"
		}
		if home := strings.TrimSpace(sub.HomeSite); home != "" {
			if a := strings.TrimSpace(sub.AliasMap().Sites[home]); a != "" {
				v.HomeShow = a
			} else {
				v.HomeShow = home
			}
		}
		if ids := sub.LiveSourceIDs(); len(ids) > 0 {
			al := sub.AliasMap().Lives
			ns := make([]string, 0, len(ids))
			for _, id := range ids {
				n, ok := liveName[id]
				if !ok {
					continue
				}
				if a := strings.TrimSpace(al[itoa64(id)]); a != "" {
					ns = append(ns, n+"→"+a)
				} else {
					ns = append(ns, n)
				}
			}
			if len(ns) == 0 {
				ns = []string{"（所选源已删除）"}
			}
			v.LiveNamesShow = strings.Join(ns, "、")
		} else {
			v.LiveNamesShow = "全部直播源"
		}
		if sub.OwnerID == 0 {
			v.OwnerName = "全局"
		} else {
			n, ok := ownerName[sub.OwnerID]
			if !ok {
				if u, err := s.st.UserByID(sub.OwnerID); err == nil {
					n = u.Username
				} else {
					n = "已删除用户"
				}
				ownerName[sub.OwnerID] = n
			}
			v.OwnerName = n
		}
		v.TVBoxURL = fmt.Sprintf("%s/sub/%s.json?token=%s", base, url.PathEscape(sub.Slug), tok)
		v.M3UURL = fmt.Sprintf("%s/sub/%s.m3u?token=%s", base, url.PathEscape(sub.Slug), tok)
		views = append(views, v)
	}

	notice := ""
	switch c.Query("ok") {
	case "saved":
		notice = "已保存"
	case "deleted":
		notice = "已删除"
	}
	errMsg := ""
	switch c.Query("err") {
	case "empty":
		errMsg = "方案名称不能为空"
	case "save":
		errMsg = "保存失败，请重试"
	}

	var edit *store.Subscription
	if id := parseID(c.Query("id")); id > 0 {
		if sub, err := s.st.SubscriptionByID(id); err == nil {
			edit = sub
		}
	}
	sp, lp := s.pickLists(edit)
	editSites, editLives := []string{}, []int64{}
	homeSite := ""
	if edit != nil {
		editSites, editLives = edit.SiteNames(), edit.LiveSourceIDs()
		homeSite = strings.TrimSpace(edit.HomeSite)
	}

	data := map[string]any{
		"HomeSite":   homeSite,
		"Subs":       views,
		"Total":      len(views),
		"DefaultURL": base + "/tvbox/config.json?token=" + tok,
		"M3UURL":     base + "/playlist.m3u?token=" + tok,
		"Notice":     notice,
		"ErrMsg":     errMsg,
		"Edit":       edit,
		"EditSites":  editSites,
		"EditLives":  editLives,
		"SitePicks":  sp,
		"LivePicks":  lp,
		"HasEPG":     s.hasEPG(),
		"EPGURL":     base + "/epg/all.xml?token=" + tok,
	}
	s.render(c, "admin_subs", data)
}

// handleAdminSubSave 保存方案（管理端新建的都属于「全局」）。
func (s *Server) handleAdminSubSave(c *Ctx) {
	id := parseID(c.Form("id"))
	name := c.Form("name")
	if name == "" || len([]rune(name)) > 40 {
		http.Redirect(c.W, c.R, "/admin/subs?err=empty", http.StatusFound)
		return
	}
	sub := &store.Subscription{
		ID:       id,
		Name:     name,
		Slug:     c.Form("slug"),
		Sites:    strings.Join(c.R.Form["sites"], ","),
		LiveIDs:  strings.Join(c.R.Form["lives"], ","),
		HomeSite: c.Form("home_site"),
		Enabled:  c.Form("enabled") == "1",
	}
	// 编辑时保留原有归属，避免把用户方案改成全局
	if id > 0 {
		if old, err := s.st.SubscriptionByID(id); err == nil {
			sub.OwnerID = old.OwnerID
		}
	}
	sa, la := aliasInputs(c.R)
	sub.Aliases = store.BuildAliases(sa, la)
	if err := s.st.SaveSubscription(sub); err != nil {
		http.Redirect(c.W, c.R, "/admin/subs?err=save", http.StatusFound)
		return
	}
	http.Redirect(c.W, c.R, "/admin/subs?ok=saved", http.StatusFound)
}

// handleAdminSubDelete 删除方案。
func (s *Server) handleAdminSubDelete(c *Ctx) {
	_ = s.st.DeleteSubscription(parseID(c.Form("id")))
	http.Redirect(c.W, c.R, "/admin/subs?ok=deleted", http.StatusFound)
}

// ---------- 个人方案（/me 页） ----------

// maxUserSubs 每个普通用户最多建多少个方案，防止被拿来刷库。
const maxUserSubs = 20

// handleMeSubSave 用户保存自己的方案。
func (s *Server) handleMeSubSave(c *Ctx) {
	name := c.Form("name")
	if name == "" {
		http.Redirect(c.W, c.R, "/me?err=name", http.StatusFound)
		return
	}
	if len([]rune(name)) > 40 {
		http.Redirect(c.W, c.R, "/me?err=name", http.StatusFound)
		return
	}
	id := parseID(c.Form("id"))
	if id == 0 && !c.User.IsAdmin() && s.st.CountSubscriptionsOwned(c.User.ID) >= maxUserSubs {
		http.Redirect(c.W, c.R, "/me?err=limit", http.StatusFound)
		return
	}
	if id > 0 {
		old, err := s.st.SubscriptionByID(id)
		if err != nil {
			http.Redirect(c.W, c.R, "/me?err=denied", http.StatusFound)
			return
		}
		if old.OwnerID != c.User.ID && !c.User.IsAdmin() {
			http.Redirect(c.W, c.R, "/me?err=denied", http.StatusFound)
			return
		}
		if old.OwnerID == 0 && !c.User.IsAdmin() {
			// 全局方案不能被普通用户改掉
			http.Redirect(c.W, c.R, "/me?err=denied", http.StatusFound)
			return
		}
	}
	sub := &store.Subscription{
		ID:       id,
		Name:     name,
		Slug:     c.Form("slug"),
		Sites:    strings.Join(c.R.Form["sites"], ","),
		LiveIDs:  strings.Join(c.R.Form["lives"], ","),
		HomeSite: c.Form("home_site"),
		Enabled:  true,
		OwnerID:  c.User.ID,
	}
	if id > 0 {
		// 编辑已有方案时保留原归属：管理员改全局方案不能把它变成自己的私有方案
		if old, err := s.st.SubscriptionByID(id); err == nil {
			sub.OwnerID = old.OwnerID
		}
	}
	sa, la := aliasInputs(c.R)
	sub.Aliases = store.BuildAliases(sa, la)
	if err := s.st.SaveSubscription(sub); err != nil {
		http.Redirect(c.W, c.R, "/me?err=save", http.StatusFound)
		return
	}
	http.Redirect(c.W, c.R, "/me?ok=sub", http.StatusFound)
}

// handleMeSubDelete 用户删除自己的方案。
func (s *Server) handleMeSubDelete(c *Ctx) {
	id := parseID(c.Form("id"))
	sub, err := s.st.SubscriptionByID(id)
	if err != nil {
		http.Redirect(c.W, c.R, "/me?ok=subdel", http.StatusFound)
		return
	}
	switch {
	case sub.OwnerID == c.User.ID:
		_ = s.st.DeleteSubscriptionOwned(id, c.User.ID)
	case c.User.IsAdmin():
		// 管理员可以删全局方案，但别把别人的私有方案一起清掉
		if sub.OwnerID == 0 {
			_ = s.st.DeleteSubscription(id)
		}
	default:
		http.Redirect(c.W, c.R, "/me?err=denied", http.StatusFound)
		return
	}
	http.Redirect(c.W, c.R, "/me?ok=subdel", http.StatusFound)
}

// meSubView 我的方案列表项。
type meSubView struct {
	ID        int64
	Name      string
	Slug      string
	Owner     bool // 是否自己建的
	TVBoxURL  string
	M3UURL    string
	SiteCount int
	LiveCount int
	HomeShow  string
}

// mySubViews 组装「我的」页的方案列表：全局的只读，自己的可编辑。
func (s *Server) mySubViews(u *store.User) []meSubView {
	subs, _ := s.st.ListSubscriptionsForUser(u.ID)
	base := s.PublicBase()
	tok := s.playlistToken(u.ID)
	out := make([]meSubView, 0, len(subs))
	for _, x := range subs {
		if !x.Enabled && x.OwnerID != u.ID {
			continue // 全局方案停用后不再出现
		}
		item := meSubView{
			ID: x.ID, Name: x.Name, Slug: x.Slug, Owner: x.OwnerID == u.ID,
			TVBoxURL:  base + "/sub/" + url.PathEscape(x.Slug) + ".json?token=" + tok,
			M3UURL:    base + "/sub/" + url.PathEscape(x.Slug) + ".m3u?token=" + tok,
			SiteCount: x.SiteCount, LiveCount: x.LiveCount,
		}
		if home := strings.TrimSpace(x.HomeSite); home != "" {
			if a := strings.TrimSpace(x.AliasMap().Sites[home]); a != "" {
				item.HomeShow = a
			} else {
				item.HomeShow = home
			}
		}
		out = append(out, item)
	}
	return out
}

// withEPG 给 M3U 头加上 x-tvg-url，播放器就会自动加载节目单。
func (s *Server) withEPG(body, tok string, sub *store.Subscription) string {
	var urls []string
	if sub != nil && len(sub.LiveSourceIDs()) > 0 {
		liveAll, _ := s.st.ListLiveSources(true)
		pick := map[int64]bool{}
		for _, id := range sub.LiveSourceIDs() {
			pick[id] = true
		}
		for _, x := range liveAll {
			if pick[x.ID] && x.EPG != "" {
				urls = append(urls, x.EPG)
			}
		}
	}
	if len(urls) == 0 {
		if !s.hasEPG() {
			return body
		}
		return withTvgURL(body, s.epgURL("all", tok))
	}
	if len(urls) == 1 {
		return withTvgURL(body, s.epgURL(urls[0], tok))
	}
	return withTvgURL(body, s.epgURL("all", tok))
}

// withTvgURL 把 #EXTM3U 换成带 x-tvg-url 的版本。
func withTvgURL(body, epgURL string) string {
	if epgURL == "" {
		return body
	}
	if !strings.HasPrefix(body, "#EXTM3U") {
		return body
	}
	lineEnd := strings.IndexByte(body, '\n')
	head := body
	tail := ""
	if lineEnd >= 0 {
		head, tail = body[:lineEnd], body[lineEnd:]
	}
	if strings.Contains(head, "x-tvg-url") {
		return body
	}
	return "#EXTM3U x-tvg-url=\"" + epgURL + "\"" + strings.TrimPrefix(head, "#EXTM3U") + tail
}

// epgURL 生成节目单地址。raw 为 "all" 时给合并地址。
func (s *Server) epgURL(raw, tok string) string {
	base := s.PublicBase()
	if raw == "" {
		return ""
	}
	if raw == "all" {
		return base + "/epg/all.xml?token=" + tok
	}
	// 单个源：直接代理那条 XMLTV
	list, _ := s.st.ListLiveSources(false)
	for _, x := range list {
		if x.EPG == raw && x.ID > 0 {
			return fmt.Sprintf("%s/epg/%d.xml?token=%s", base, x.ID, tok)
		}
	}
	return base + "/epg/all.xml?token=" + tok
}

// hasEPG 是否有任何启用的源配了节目单。
func (s *Server) hasEPG() bool {
	list, _ := s.st.ListLiveSources(true)
	for _, x := range list {
		if strings.TrimSpace(x.EPG) != "" {
			return true
		}
	}
	return false
}

func itoa64(n int64) string { return strconv.FormatInt(n, 10) }
