package web

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/becauseyour/xiaoqibox/internal/spider"
	"github.com/becauseyour/xiaoqibox/internal/store"
)

// clipString 截断长文本，供错误提示与 JSON 响应使用。
func clipString(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// handleAdminSpiderUpload 本地上传 JS / Python 脚本（支持多选）。
func (s *Server) handleAdminSpiderUpload(c *Ctx) {
	c.R.Body = http.MaxBytesReader(c.W, c.R.Body, 20<<20)
	if err := c.R.ParseMultipartForm(20 << 20); err != nil {
		http.Redirect(c.W, c.R, "/admin/spiders?err=uploadfail", http.StatusFound)
		return
	}
	files := c.R.MultipartForm.File["files"]
	if len(files) == 0 {
		files = c.R.MultipartForm.File["file"]
	}
	if len(files) == 0 {
		http.Redirect(c.W, c.R, "/admin/spiders?err=nofile", http.StatusFound)
		return
	}

	all, _ := s.st.ListSites(false)
	have := map[string]*store.Site{}
	maxSort := 0
	for i := range all {
		have[strings.ToLower(strings.TrimSpace(all[i].Name))] = &all[i]
		if all[i].Sort > maxSort {
			maxSort = all[i].Sort
		}
	}
	added, skipped := 0, 0
	for _, fh := range files {
		ext := strings.ToLower(path.Ext(fh.Filename))
		if ext != ".js" && ext != ".py" {
			skipped++
			continue
		}
		if fh.Size > 2<<20 {
			skipped++
			continue
		}
		f, err := fh.Open()
		if err != nil {
			skipped++
			continue
		}
		buf, err := io.ReadAll(io.LimitReader(f, 2<<20))
		_ = f.Close()
		content := strings.TrimSpace(string(buf))
		if err != nil || content == "" {
			skipped++
			continue
		}
		lang := "js"
		if ext == ".py" {
			lang = "py"
		}
		name := spider.ScriptName(fh.Filename, content)
		key := strings.ToLower(name)
		if have[key] != nil {
			// 同名覆盖，方便重新上传改过的脚本
			old := have[key]
			old.Script = content
			old.ScriptSHA = spider.ContentSHA(content)
			old.Source = "upload"
			old.SourceURL = fh.Filename
			old.Lang = lang
			old.UpdatedAt = nowUnix()
			if err := s.st.SaveSite(old); err == nil {
				added++
			} else {
				skipped++
			}
			continue
		}
		maxSort++
		x := &store.Site{
			Name: name, Kind: store.SiteKindSpider, Lang: lang, Script: content,
			Enabled: true, Sort: maxSort, Source: "upload", SourceURL: fh.Filename,
			ScriptSHA: spider.ContentSHA(content), UpdatedAt: nowUnix(),
		}
		if err := s.st.SaveSite(x); err == nil {
			have[key] = x
			added++
		} else {
			skipped++
		}
	}
	http.Redirect(c.W, c.R,
		fmt.Sprintf("/admin/spiders?ok=uploaded&added=%d&skipped=%d", added, skipped),
		http.StatusFound)
}

// saveRemoteFiles 把拉取到的远程脚本写入站点库，返回 (新增, 更新)。
// 整目录导入与勾选导入共用同一套逻辑。
func (s *Server) saveRemoteFiles(files []spider.RemoteFile, sourceURL string) (int, int) {
	all, _ := s.st.ListSites(false)
	have := map[string]*store.Site{}
	maxSort := 0
	for i := range all {
		have[strings.ToLower(strings.TrimSpace(all[i].Name))] = &all[i]
		if all[i].Sort > maxSort {
			maxSort = all[i].Sort
		}
	}
	added, updated := 0, 0
	for _, f := range files {
		key := strings.ToLower(f.Name)
		if old := have[key]; old != nil {
			old.Script = f.Content
			old.ScriptSHA = f.SHA
			old.Source = "github"
			old.SourceURL = sourceURL
			old.SourcePath = f.Path
			old.Lang = f.Lang
			old.UpdatedAt = nowUnix()
			if s.st.SaveSite(old) == nil {
				updated++
			}
			continue
		}
		maxSort++
		x := &store.Site{
			Name: f.Name, Kind: store.SiteKindSpider, Lang: f.Lang, Script: f.Content,
			Enabled: true, Sort: maxSort, Source: "github", SourceURL: sourceURL,
			SourcePath: f.Path, SourceRef: "", ScriptSHA: f.SHA, UpdatedAt: nowUnix(),
		}
		if s.st.SaveSite(x) == nil {
			have[key] = x
			added++
		}
	}
	return added, updated
}

// handleAdminSpiderGithubImport 从 GitHub 仓库/目录/单文件批量导入（整目录一键导入）。
func (s *Server) handleAdminSpiderGithubImport(c *Ctx) {
	raw := strings.TrimSpace(c.Form("repo"))
	if raw == "" {
		http.Redirect(c.W, c.R, "/admin/spiders?err=emptyrepo", http.StatusFound)
		return
	}
	ctx, cancel := context.WithTimeout(c.R.Context(), 70*time.Second)
	defer cancel()
	files, err := spider.FetchRepo(ctx, raw, 100)
	if err != nil {
		http.Redirect(c.W, c.R, "/admin/spiders?err=github&msg="+
			url.QueryEscape(clipString(err.Error(), 120)), http.StatusFound)
		return
	}
	added, updated := s.saveRemoteFiles(files, raw)
	http.Redirect(c.W, c.R,
		fmt.Sprintf("/admin/spiders?ok=github&added=%d&updated=%d", added, updated),
		http.StatusFound)
}

// handleAdminSpiderGithubBrowse 浏览 GitHub 仓库目录（分层，只列当前层）。
func (s *Server) handleAdminSpiderGithubBrowse(c *Ctx) {
	raw := strings.TrimSpace(c.Query("repo"))
	dir := strings.TrimSpace(c.Query("path"))
	if raw == "" {
		writeJSON(c, 400, map[string]any{"ok": false, "msg": "请输入 GitHub 地址"})
		return
	}
	ctx, cancel := context.WithTimeout(c.R.Context(), 30*time.Second)
	defer cancel()
	res, err := spider.Browse(ctx, raw, dir)
	if err != nil {
		writeJSON(c, 502, map[string]any{"ok": false, "msg": clipString(err.Error(), 160)})
		return
	}
	writeJSON(c, 200, map[string]any{"ok": true, "result": res})
}

// handleAdminSpiderGithubImportSelected 导入用户在浏览结果里勾选的文件。
func (s *Server) handleAdminSpiderGithubImportSelected(c *Ctx) {
	raw := strings.TrimSpace(c.Form("repo"))
	paths := c.R.Form["paths"]
	if raw == "" || len(paths) == 0 {
		writeJSON(c, 400, map[string]any{"ok": false, "msg": "请先浏览并勾选要导入的脚本"})
		return
	}
	ctx, cancel := context.WithTimeout(c.R.Context(), 70*time.Second)
	defer cancel()
	files, err := spider.FetchFiles(ctx, raw, paths, 100)
	if err != nil {
		writeJSON(c, 502, map[string]any{"ok": false, "msg": clipString(err.Error(), 160)})
		return
	}
	added, updated := s.saveRemoteFiles(files, raw)
	writeJSON(c, 200, map[string]any{"ok": true, "added": added, "updated": updated})
}

type spiderUpdateItem struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Path    string `json:"path"`
	Changed bool   `json:"changed"`
	Size    string `json:"size"`
	Error   string `json:"error"`
}

// handleAdminSpiderCheckUpdates 并发检测所有 GitHub 来源爬虫是否有新版。
func (s *Server) handleAdminSpiderCheckUpdates(c *Ctx) {
	all, _ := s.st.ListSites(false)
	targets := make([]store.Site, 0)
	for _, x := range all {
		if x.Kind == store.SiteKindSpider && x.Source == "github" && x.SourceURL != "" {
			targets = append(targets, x)
		}
	}
	ctx, cancel := context.WithTimeout(c.R.Context(), 55*time.Second)
	defer cancel()

	items := make([]spiderUpdateItem, 0, len(targets))
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 6)
	for _, x := range targets {
		wg.Add(1)
		go func(site store.Site) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			changed, content, _, err := spider.UpdateCheck(ctx, site.SourceURL, site.SourcePath, site.ScriptSHA)
			mu.Lock()
			defer mu.Unlock()
			it := spiderUpdateItem{ID: site.ID, Name: site.Name, Path: site.SourcePath}
			if err != nil {
				it.Error = clipString(err.Error(), 100)
			} else if changed {
				it.Changed = true
				it.Size = fmt.Sprintf("%s → %s", spider.FormatSize(len(site.Script)), spider.FormatSize(len(content)))
			}
			items = append(items, it)
		}(x)
	}
	wg.Wait()
	writeJSON(c, 200, map[string]any{
		"ok": true, "checked": len(targets), "items": items,
	})
}

// handleAdminSpiderApplyUpdate 拉取远程最新内容覆盖本地脚本。
func (s *Server) handleAdminSpiderApplyUpdate(c *Ctx) {
	id := parseID(c.Form("id"))
	x, err := s.st.SiteByID(id)
	if err != nil || x.Kind != store.SiteKindSpider || x.Source != "github" || x.SourceURL == "" {
		writeJSON(c, 400, map[string]any{"ok": false, "msg": "爬虫不存在或不是 GitHub 来源"})
		return
	}
	ctx, cancel := context.WithTimeout(c.R.Context(), 25*time.Second)
	defer cancel()
	_, content, sha, err := spider.UpdateCheck(ctx, x.SourceURL, x.SourcePath, "")
	if err != nil || strings.TrimSpace(content) == "" {
		msg := "拉取失败"
		if err != nil {
			msg = clipString(err.Error(), 120)
		}
		writeJSON(c, 502, map[string]any{"ok": false, "msg": msg})
		return
	}
	if err := s.st.UpdateSpiderContent(id, content, sha); err != nil {
		writeJSON(c, 500, map[string]any{"ok": false, "msg": "写入失败，请重试"})
		return
	}
	writeJSON(c, 200, map[string]any{"ok": true, "msg": "已更新到最新版本", "sha": sha})
}
