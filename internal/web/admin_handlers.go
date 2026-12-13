package web

import (
	"context"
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
	live, _ := s.st.ListLiveSources(false)

	// 统计每个源的贡献，仪表盘要能一眼看出哪个源是空的
	hist := s.live.SourceStats()
	perSource := map[string]struct{ Lines, Unique int }{}
	for _, h := range hist {
		perSource[h.Name] = struct{ Lines, Unique int }{h.Lines, h.Unique}
	}

	data := map[string]any{
		"Users":       users,
		"Invites":     invites,
		"Sites":       sites,
		"Logs":        logs,
		"LiveSources": live,
		"PerSource":   perSource,
		"Stats":       s.live.Stats(),
	}
	s.render(c, "admin_dashboard", data)
}

// ---------- 直播源 ----------

func (s *Server) handleAdminLive(c *Ctx) {
	list, _ := s.st.ListLiveSources(false)
	stats := s.live.SourceStats()
	// 名称 -> 统计，模板里按名字取
	byName := map[string]struct{ Lines, Unique int }{}
	for _, x := range stats {
		byName[x.Name] = struct{ Lines, Unique int }{x.Lines, x.Unique}
	}

	okMsg := ""
	switch c.Query("ok") {
	case "added":
		okMsg = "已添加，正在后台拉取"
	case "edited":
		okMsg = "已保存，正在后台按新配置重新拉取"
	case "syncing":
		okMsg = "已开始后台同步"
	case "epg":
		okMsg = "节目单已保存"
	case "interval":
		okMsg = "更新间隔已保存"
	}
	errMsg := ""
	switch c.Query("err") {
	case "empty":
		errMsg = "名称和地址都不能为空"
	case "save":
		errMsg = "保存失败，请重试"
	}

	data := map[string]any{
		"Sources":  list,
		"SrcStats": byName,
		"LiveURLs": s.liveSourceURLs(list),
		"Stats":    s.live.Stats(),
		"OkMsg":    okMsg,
		"ErrMsg":   errMsg,
	}
	s.render(c, "admin_live", data)
}

// liveSourceURLs 每个源单独的订阅地址（给管理员复制用）。
func (s *Server) liveSourceURLs(list []store.LiveSource) map[int64]string {
	out := map[int64]string{}
	for _, x := range list {
		out[x.ID] = s.PublicBase() + "/live/" + strconv.FormatInt(x.ID, 10) + ".m3u"
	}
	return out
}

func (s *Server) handleAdminLiveAdd(c *Ctx) {
	name := c.Form("name")
	u := c.Form("url")
	epg := c.Form("epg")
	if name == "" || u == "" {
		http.Redirect(c.W, c.R, "/admin/live?err=empty", http.StatusFound)
		return
	}
	if err := s.st.AddLiveSource(name, u, epg, true, 0); err != nil {
		http.Redirect(c.W, c.R, "/admin/live?err=save", http.StatusFound)
		return
	}
	go func() { _ = s.live.Sync(contextBackground()) }()
	http.Redirect(c.W, c.R, "/admin/live?ok=added", http.StatusFound)
}

// handleAdminLiveEdit 修改直播源的名称与 M3U 地址（内置源也能改，
// 改完就不再跟随默认地址，升级时也不会被覆盖）。
func (s *Server) handleAdminLiveEdit(c *Ctx) {
	id := parseID(c.Form("id"))
	name := c.Form("name")
	u := c.Form("url")
	if id <= 0 || strings.TrimSpace(name) == "" || strings.TrimSpace(u) == "" {
		http.Redirect(c.W, c.R, "/admin/live?err=empty", http.StatusFound)
		return
	}
	if err := s.st.UpdateLiveSource(id, name, u); err != nil {
		http.Redirect(c.W, c.R, "/admin/live?err=save", http.StatusFound)
		return
	}
	// 改完立刻后台拉一次：新地址要马上看到效果，而不是等下一个更新周期。
	// 地址变过这件事记在库里的 url_changed_at，重启后也不会被「数量骤减」
	// 保护误判成源站异常而退回旧数据。
	//
	// 用 SyncOrRetry 而不是裸 Sync：撞上定时同步时直接放弃会让这次修改
	// 白等一个周期。测速不在这条路径上——只换了地址的源，测速反倒不该跑：
	// 上一轮测速的结果是旧线路的，新线路全被当成不可播剔掉就白换了。
	go func() {
		_ = s.live.SyncOrRetry(contextBackground())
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
		okMsg = "已已保存"
	}
