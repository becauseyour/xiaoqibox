package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/becauseyour/xiaoqibox/internal/store"
	"github.com/becauseyour/xiaoqibox/internal/vod"
)

func (s *Server) handleHome(c *Ctx) {
	sites := s.siteRefs()
	fp := s.siteFingerprint()
	items := s.result.load("home|"+fp, 50*time.Second, func() []vod.Result {
		// 用背景上下文：并发合并请求时不受单个用户断线影响
		ctx, cancel := context.WithTimeout(context.Background(), 13*time.Second)
		defer cancel()
		return s.vods.Home(ctx, sites, 20)
	})

	data := map[string]any{
		"Items":        items,
		"SiteCount":    len(sites),
		"Categories":   vod.Categories,
		"Announcement": s.st.Setting("announcement", ""),
	}
	s.render(c, "home", data)
}

func (s *Server) handleSearch(c *Ctx) {
	wd := c.Query("wd")
	data := map[string]any{"Keyword": wd}
	if strings.TrimSpace(wd) == "" {
		s.render(c, "search", data)
		return
	}
	fp := s.siteFingerprint()
	data["Items"] = s.result.load("search|"+fp+"|"+wd, 25*time.Second, func() []vod.Result {
		ctx, cancel := context.WithTimeout(context.Background(), 14*time.Second)
		defer cancel()
		return s.vods.Search(ctx, s.siteRefs(), wd)
	})
	s.render(c, "search", data)
}

func (s *Server) handleCategory(c *Ctx) {
	cat := c.Query("cat")
	page := 1
	if n, err := strconv.Atoi(c.Query("page")); err == nil && n > 0 && n < 200 {
		page = n
	}
	fp := s.siteFingerprint()
	data := map[string]any{
		"Cat":        cat,
		"Page":       page,
		"Categories": vod.Categories,
	}
	key := fmt.Sprintf("cat|%s|%s|%d", fp, cat, page)
	data["Items"] = s.result.load(key, 45*time.Second, func() []vod.Result {
		ctx, cancel := context.WithTimeout(context.Background(), 16*time.Second)
		defer cancel()
		return s.vods.Category(ctx, s.siteRefs(), cat, page)
	})
	s.render(c, "search", data)
}

func (s *Server) handleDetail(c *Ctx) {
	site := c.Query("site")
	id := c.Query("id")
	ref, err := s.st.SiteByName(site)
	if err != nil {
		s.renderError(c.W, c.R, http.StatusNotFound, "资源站不存在")
		return
	}
	ctx, cancel := context.WithTimeout(c.R.Context(), 30*time.Second)
	defer cancel()
	v, derr := s.vodDetail(ctx, ref, id)
	if derr != nil || v == nil {
		s.renderError(c.W, c.R, http.StatusNotFound, "未找到该影片："+errText(derr))
		return
	}
	r := struct {
		v   *vod.Vod
		err error
	}{v, derr}
	_ = r

	hist, _ := s.st.GetHistory(c.User.ID, site, id)
	data := map[string]any{
		"Vod":        v,
		"Site":       site,
		"Favorite":   s.st.IsFavorite(c.User.ID, site, id),
		"History":    hist,
		"Categories": vod.Categories,
	}
	s.render(c, "detail", data)
}

func errText(err error) string {
	if err == nil {
		return "未知错误"
	}
	return err.Error()
}

func (s *Server) handlePlay(c *Ctx) {
	site := c.Query("site")
	id := c.Query("id")
	lineIdx := 0
	epIdx := 0
	if n, err := strconv.Atoi(c.Query("line")); err == nil && n >= 0 {
		lineIdx = n
	}
	if n, err := strconv.Atoi(c.Query("ep")); err == nil && n >= 0 {
		epIdx = n
	}
	ref, err := s.st.SiteByName(site)
	if err != nil {
		s.renderError(c.W, c.R, http.StatusNotFound, "资源站不存在")
		return
	}
	ctx, cancel := context.WithTimeout(c.R.Context(), 30*time.Second)
	defer cancel()
	v, _ := s.vodDetail(ctx, ref, id)
	if v == nil || len(v.Lines) == 0 {
		s.renderError(c.W, c.R, http.StatusNotFound, "该影片暂无可用播放地址")
		return
	}
	if lineIdx >= len(v.Lines) {
		lineIdx = 0
	}
	line := v.Lines[lineIdx]
	if len(line.Episodes) == 0 {
		s.renderError(c.W, c.R, http.StatusNotFound, "该线路暂无剧集")
		return
	}
	if epIdx >= len(line.Episodes) {
		epIdx = 0
	}

	hist, _ := s.st.GetHistory(c.User.ID, site, id)
	resume := 0.0
	if hist != nil && hist.EpIndex == epIdx {
		resume = hist.Position
	}

	data := map[string]any{
		"Vod":     v,
		"Site":    site,
		"LineIdx": lineIdx,
		"EpIdx":   epIdx,
		"Line":    line,
		"Episode": line.Episodes[epIdx],
		"Resume":  resume,
	}
	s.render(c, "play", data)
}

func (s *Server) handleLive(c *Ctx) {
	groups := s.live.Groups()
	stats := s.live.Stats()
	data := map[string]any{
		"Groups": groups,
		"Stats":  stats,
		"Base":   s.PublicBase(),
	}
	s.render(c, "live", data)
}

func (s *Server) handleMe(c *Ctx) {
	hist, _ := s.st.ListHistory(c.User.ID, 60)
	favs, _ := s.st.ListFavorites(c.User.ID, 200)
	okMsg, errMsg := "", ""
	switch c.Query("ok") {
	case "pwd":
		okMsg = "密码已更新"
	case "sub":
		okMsg = "方案已保存"
	case "subdel":
		okMsg = "方案已删除"
	}
	switch c.Query("err") {
	case "old":
		errMsg = "原密码不正确"
	case "weak":
		errMsg = "新密码至少 6 位且两次输入一致"
	case "fail":
		errMsg = "修改失败，请重试"
	case "name":
		errMsg = "方案名称不能为空，且不超过 40 个字"
	case "limit":
		errMsg = "最多只能建 20 个方案，先删掉不用的"
	case "denied":
		errMsg = "这个方案不属于你，不能修改"
	case "save":
		errMsg = "方案保存失败，请重试"
	}

	// 方案编辑：只能编辑自己的（或管理员编辑全局方案）
	var edit *store.Subscription
	if id := parseID(c.Query("sub")); id > 0 {
		if sub, err := s.st.SubscriptionByID(id); err == nil {
			if sub.OwnerID == c.User.ID || (c.User.IsAdmin() && sub.OwnerID == 0) {
				edit = sub
			}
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
		"HomeSite":      homeSite,
		"History":       hist,
		"Favs":          favs,
		"MySubs":        s.mySubViews(c.User),
		"SitePicks":     sp,
		"LivePicks":     lp,
		"EditSub":       edit,
		"EditSites":     editSites,
		"EditLives":     editLives,
		"OK":            okMsg,
		"Error":         errMsg,
		"Base":          s.PublicBase(),
		"PlaylistToken": s.playlistToken(c.User.ID),
	}
	s.render(c, "me", data)
}

func (s *Server) handleFavorite(c *Ctx) {
	site := c.Form("site")
	id := c.Form("id")
	name := c.Form("name")
	pic := c.Form("pic")
	if site == "" || id == "" {
		writeJSON(c, 400, map[string]any{"ok": false, "msg": "参数缺失"})
		return
	}
	if s.st.IsFavorite(c.User.ID, site, id) {
		_ = s.st.RemoveFavorite(c.User.ID, site, id)
		writeJSON(c, 200, map[string]any{"ok": true, "fav": false})
		return
	}
	_ = s.st.AddFavorite(c.User.ID, site, id, name, pic)
	writeJSON(c, 200, map[string]any{"ok": true, "fav": true})
}

func (s *Server) handleSaveHistory(c *Ctx) {
	var body struct {
		Site     string  `json:"site"`
		ID       string  `json:"id"`
		Name     string  `json:"name"`
		Pic      string  `json:"pic"`
		EpName   string  `json:"ep_name"`
		EpIndex  int     `json:"ep_index"`
		Position float64 `json:"position"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(c.W, c.R.Body, 1<<16)).Decode(&body); err != nil {
		writeJSON(c, 400, map[string]any{"ok": false})
		return
	}
	if body.Site == "" || body.ID == "" {
		writeJSON(c, 400, map[string]any{"ok": false})
		return
	}
	if body.Position < 0 {
		body.Position = 0
	}
	_ = s.st.UpsertHistory(c.User.ID, body.Site, body.ID, body.Name, body.Pic,
		body.EpName, body.EpIndex, body.Position)
	writeJSON(c, 200, map[string]any{"ok": true})
}

// handleResolve 把采集站播放地址解析为可直接播放的地址。
func (s *Server) handleResolve(c *Ctx) {
	site := c.Query("site")
	id := c.Query("id")
	lineIdx, _ := strconv.Atoi(c.Query("line"))
	epIdx, _ := strconv.Atoi(c.Query("ep"))

	ref, err := s.st.SiteByName(site)
	if err != nil {
		writeJSON(c, 404, map[string]any{"ok": false, "msg": "资源站不存在"})
		return
	}
	ctx, cancel := context.WithTimeout(c.R.Context(), 40*time.Second)
	defer cancel()
	v, derr := s.vodDetail(ctx, ref, id)
	if derr != nil || v == nil {
		writeJSON(c, 502, map[string]any{"ok": false, "msg": "获取详情失败：" + errText(derr)})
		return
	}
	if lineIdx < 0 || lineIdx >= len(v.Lines) {
		writeJSON(c, 400, map[string]any{"ok": false, "msg": "线路不存在"})
		return
	}
	eps := v.Lines[lineIdx].Episodes
	if epIdx < 0 || epIdx >= len(eps) {
		writeJSON(c, 400, map[string]any{"ok": false, "msg": "剧集不存在"})
		return
	}
	raw := eps[epIdx].URL
	var playURL string
	var hdrs []string
	if sp := s.spiderOf(ref); sp != nil {
		// 爬虫：play 方法可能直接给直链，也可能给需要再解析的地址
		var hdrMap map[string]string
		if pr, perr := sp.Play(ctx, raw, v.Lines[lineIdx].Name); perr == nil && pr != nil {
			if u := pr.ResolveURL(); u != "" {
				raw = u
			}
			hdrMap = pr.Header
		}
		playURL, hdrs, err = s.spiderPlayResolve(ctx, ref, raw)
		if err != nil {
			writeJSON(c, 502, map[string]any{
				"ok": false, "msg": "解析播放地址失败：" + err.Error(), "raw": raw,
			})
			return
		}
		// 爬虫自己声明的请求头优先（服务端解析给的会覆盖同名项，但不丢爬虫的）
		for k, val := range hdrMap {
			hdrs = setHeader(hdrs, k, val)
		}
	} else {
		playURL, hdrs, err = s.vods.Client.ResolveForSite(ctx, raw, sitePlayOf(ref))
	}
	if err != nil {
		writeJSON(c, 502, map[string]any{
			"ok": false, "msg": "解析播放地址失败：" + err.Error(), "raw": raw,
		})
		return
	}
	// 不记录历史，历史由前端在真正开始播放后写入
	resp := map[string]any{
		"ok": true, "url": playURL, "name": eps[epIdx].Name,
	}
	if len(hdrs) > 0 {
		resp["headers"] = hdrs
	}
	writeJSON(c, 200, resp)
}

func (s *Server) handleLiveGroups(c *Ctx) {
	writeJSON(c, 200, map[string]any{"ok": true, "groups": s.live.Groups()})
}

func writeJSON(c *Ctx, code int, v any) {
	c.W.Header().Set("Content-Type", "application/json; charset=utf-8")
	c.W.WriteHeader(code)
	_ = json.NewEncoder(c.W).Encode(v)
}
