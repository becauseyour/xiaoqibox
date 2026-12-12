package web

import (
	"compress/gzip"
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// handleEPG 输出节目单：
//
//	/epg/all.xml   把配了 EPG 的直播源合并成一份
//	/epg/{id}.xml  代理单个源的节目单
func (s *Server) handleEPG(c *Ctx) {
	u := s.subUser(c)
	if u == nil {
		c.W.Header().Set("Content-Type", "text/plain; charset=utf-8")
		c.W.WriteHeader(http.StatusUnauthorized)
		c.W.Write([]byte("unauthorized: 缺少或无效的 token\n"))
		return
	}
	rest := strings.TrimPrefix(c.R.URL.Path, "/epg/")
	rest = strings.TrimSuffix(rest, "/")

	ctx, cancel := context.WithTimeout(c.R.Context(), 45*time.Second)
	defer cancel()

	if rest == "all.xml" || rest == "all" {
		list, _ := s.st.ListLiveSources(true)
		urls := make([]string, 0, len(list))
		for _, x := range list {
			if strings.TrimSpace(x.EPG) != "" {
				urls = append(urls, x.EPG)
			}
		}
		if len(urls) == 0 {
			c.W.Header().Set("Content-Type", "text/plain; charset=utf-8")
			c.W.WriteHeader(http.StatusNotFound)
			c.W.Write([]byte("没有配置节目单（在后台「直播源」里填 EPG 地址）\n"))
			return
		}
		body, _, err := s.epgCli.Merge(ctx, urls)
		if err != nil {
			c.W.Header().Set("Content-Type", "text/plain; charset=utf-8")
			c.W.WriteHeader(http.StatusBadGateway)
			c.W.Write([]byte("节目单拉取失败：" + err.Error() + "\n"))
			return
		}
		s.writeXML(c.W, c.R, body)
		return
	}

	id := parseID(strings.TrimSuffix(strings.TrimSuffix(rest, ".xml"), ".xml.gz"))
	if id <= 0 {
		http.NotFound(c.W, c.R)
		return
	}
	src, err := s.st.LiveSourceByID(id)
	if err != nil || strings.TrimSpace(src.EPG) == "" {
		c.W.Header().Set("Content-Type", "text/plain; charset=utf-8")
		c.W.WriteHeader(http.StatusNotFound)
		c.W.Write([]byte("这个直播源没有配置节目单\n"))
		return
	}
	body, err := s.epgCli.Get(ctx, src.EPG)
	if err != nil {
		c.W.Header().Set("Content-Type", "text/plain; charset=utf-8")
		c.W.WriteHeader(http.StatusBadGateway)
		c.W.Write([]byte("节目单拉取失败：" + err.Error() + "\n"))
		return
	}
	s.writeXML(c.W, c.R, body)
}

// writeXML 输出 XML，大于 4KB 且客户端支持时压缩（节目单往往几十 MB）。
func (s *Server) writeXML(w http.ResponseWriter, r *http.Request, body []byte) {
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=600")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	if len(body) > 4096 && strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		w.Header().Set("Content-Encoding", "gzip")
		gz := gzip.NewWriter(w)
		_, _ = gz.Write(body)
		_ = gz.Close()
		return
	}
	_, _ = w.Write(body)
}

// handleAdminEPGTest 后台测节目单：?id=3 用该源配置的地址，?url= 直接测一个地址。
func (s *Server) handleAdminEPGTest(c *Ctx) {
	raw := strings.TrimSpace(c.Query("url"))
	if id := parseID(c.Query("id")); id > 0 {
		if src, err := s.st.LiveSourceByID(id); err == nil && strings.TrimSpace(src.EPG) != "" {
			raw = src.EPG
		}
	}
	if raw == "" {
		writeJSON(c, 200, map[string]any{"ok": false, "err": "还没有填 EPG 地址", "hint": "在下面输入框填一个 XMLTV 地址再测"})
		return
	}
	ctx, cancel := context.WithTimeout(c.R.Context(), 40*time.Second)
	defer cancel()
	p := s.epgCli.ProbeURL(ctx, raw)
	writeJSON(c, 200, p)
}

// handleAdminLiveEPG 保存某个直播源的 EPG 地址。
func (s *Server) handleAdminLiveEPG(c *Ctx) {
	id := parseID(c.Form("id"))
	if id <= 0 {
		http.Redirect(c.W, c.R, "/admin/live?err=id", http.StatusFound)
		return
	}
	_ = s.st.SetLiveSourceEPG(id, c.Form("epg"))
	http.Redirect(c.W, c.R, "/admin/live?ok=epg", http.StatusFound)
}

// epgHost 给后台列表用的简短展示：只显示域名，避免表格被长地址撑破。
func epgHost(epg string) string {
	epg = strings.TrimSpace(epg)
	if epg == "" {
		return ""
	}
	if u, err := url.Parse(epg); err == nil && u.Host != "" {
		return u.Host
	}
	if r := []rune(epg); len(r) > 36 {
		return string(r[:36]) + "…"
	}
	return epg
}
