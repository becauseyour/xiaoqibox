package web

import (
	"fmt"
	"net/http"
	"net/url"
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
	name := ""
	for _, x := range list {
		if x.ID == id {
			name = x.Name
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

// buildTVBoxConfig 生成 TVBox / 影视仓 / OK影视 / 猫影视 通用的配置文件。
// sub 为 nil 时输出全部启用的源（默认地址 /tvbox/config.json）。
func (s *Server) buildTVBoxConfig(u *store.User, sub *store.Subscription) map[string]any {
	base := s.PublicBase()
	tok := s.playlistToken(u.ID)

	// 影视源：按方案筛选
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
	// 方案里写了但已经不存在/被停用的源，给个提示（放在 ext 里客户端能看到）
	siteList := make([]map[string]any, 0, len(sites))
	for i, x := range sites {
		siteList = append(siteList, map[string]any{
			"key":         "xq" + itoa(i),
			"name":        x.Name,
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
		liveList = append(liveList, map[string]any{
			"name": x.Name,
			"type": 0, // 0 = 远程 M3U
			"url":  fmt.Sprintf("%s/live/%d.m3u?token=%s", base, x.ID, tok),
		})
	}
	// 合并视图放最前面：一锅端，省得客户端里挨个切
	if len(liveList) > 1 {
		mergedURL := base + "/playlist.m3u?token=" + tok
		if sub != nil {
			mergedURL = fmt.Sprintf("%s/sub/%s.m3u?token=%s",
				base, url.PathEscape(sub.Slug), tok)
		}
		liveList = append([]map[string]any{{
			"name": "小七直播（全部）",
			"type": 0,
			"url":  mergedURL,
		}}, liveList...)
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

// handleAdminSubs 订阅方案管理页。
func (s *Server) handleAdminSubs(c *Ctx) {
	list, _ := s.st.ListSubscriptions()
	sites, _ := s.st.ListSites(false)
	lives, _ := s.st.ListLiveSources(false)

	base := s.PublicBase()
	tok := s.playlistToken(c.User.ID)

	// 给每个方案拼出可直接复制的地址
	type subView struct {
		store.Subscription
		SiteNamesShow string
		LiveNamesShow string
		TVBoxURL      string
		M3UURL        string
	}
	liveName := map[int64]string{}
	for _, x := range lives {
		liveName[x.ID] = x.Name
	}
	views := make([]subView, 0, len(list))
	for _, sub := range list {
		v := subView{Subscription: sub}
		if names := sub.SiteNames(); len(names) > 0 {
			v.SiteNamesShow = strings.Join(names, "、")
		} else {
			v.SiteNamesShow = "全部影视源"
		}
		if ids := sub.LiveSourceIDs(); len(ids) > 0 {
			ns := make([]string, 0, len(ids))
			for _, id := range ids {
				if n, ok := liveName[id]; ok {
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
	if c.Query("err") == "empty" {
		errMsg = "方案名称不能为空"
	}

	data := map[string]any{
		"Subs":       views,
		"Sites":      sites,
		"Lives":      lives,
		"Total":      len(views),
		"DefaultURL": base + "/tvbox/config.json?token=" + tok,
		"M3UURL":     base + "/playlist.m3u?token=" + tok,
		"Notice":     notice,
		"ErrMsg":     errMsg,
		"Edit":       nil,
		"EditSites":  []string{},
		"EditLives":  []int64{},
	}
	// 编辑模式：?id=3
	if id := parseID(c.Query("id")); id > 0 {
		if sub, err := s.st.SubscriptionByID(id); err == nil {
			data["Edit"] = sub
			data["EditSites"] = sub.SiteNames()
			data["EditLives"] = sub.LiveSourceIDs()
		}
	}
	s.render(c, "admin_subs", data)
}

// handleAdminSubSave 保存方案。
func (s *Server) handleAdminSubSave(c *Ctx) {
	id := parseID(c.Form("id"))
	name := c.Form("name")
	if name == "" {
		http.Redirect(c.W, c.R, "/admin/subs?err=empty", http.StatusFound)
		return
	}
	sub := &store.Subscription{
		ID:      id,
		Name:    name,
		Slug:    c.Form("slug"),
		Sites:   strings.Join(c.R.Form["sites"], ","),
		LiveIDs: strings.Join(c.R.Form["lives"], ","),
		Enabled: c.Form("enabled") == "1",
	}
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
