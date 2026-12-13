package spider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Repo 解析后的 GitHub 仓库引用。
type Repo struct {
	Owner string
	Name  string
	Ref   string // 分支/tag，空表示自动探测 main/master
	Path  string // 仓库内目录或文件路径
}

// RemoteFile 一个可导入的远程脚本。
type RemoteFile struct {
	Path    string
	Name    string
	Lang    string
	Content string
	SHA     string
}

// RepoEntry 浏览目录时的一个条目（文件夹或脚本文件）。
type RepoEntry struct {
	Name  string `json:"name"`  // 显示名
	Path  string `json:"path"`  // 相对仓库根目录的完整路径
	Type  string `json:"type"`  // "dir" 或 "file"
	Size  int64  `json:"size"`  // 文件字节数，文件夹为 0
	Count int    `json:"count"` // 文件夹内脚本数（粗略，用于提示）
}

// BrowseResult 一次目录浏览的结果。
type BrowseResult struct {
	Owner string      `json:"owner"`
	Repo  string      `json:"repo"`
	Ref   string      `json:"ref"`  // 实际使用的分支
	Path  string      `json:"path"` // 当前目录（相对根）
	Base  string      `json:"base"` // 用户输入的仓库基准地址（供导入回传）
	Dirs  []RepoEntry `json:"dirs"`
	Files []RepoEntry `json:"files"`
	Mode  string      `json:"mode"` // "github" 或 "jsdelivr" 数据源
}

var sourceHTTP = &http.Client{
	Timeout: 12 * time.Second,
	Transport: &http.Transport{
		MaxIdleConns:        32,
		MaxIdleConnsPerHost: 8,
		IdleConnTimeout:     60 * time.Second,
	},
}

// ParseRepoURL 解析 GitHub 仓库 / 目录 / 单文件 / raw / jsdelivr 链接。
func ParseRepoURL(raw string) (*Repo, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("地址不能为空")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("地址格式错误: %w", err)
	}
	host := strings.ToLower(u.Host)
	parts := splitPath(u.Path)
	var r Repo
	switch {
	case host == "github.com" || host == "www.github.com":
		if len(parts) < 2 {
			return nil, fmt.Errorf("不是有效的 GitHub 仓库地址")
		}
		r.Owner, r.Name = parts[0], trimGit(parts[1])
		if len(parts) >= 4 && (parts[2] == "tree" || parts[2] == "blob") {
			r.Ref = parts[3]
			if len(parts) > 4 {
				r.Path = strings.Join(parts[4:], "/")
			}
		}
	case host == "raw.githubusercontent.com":
		if len(parts) < 3 {
			return nil, fmt.Errorf("不是有效的 raw 地址")
		}
		r.Owner, r.Name, r.Ref = parts[0], trimGit(parts[1]), parts[2]
		if len(parts) > 3 {
			r.Path = strings.Join(parts[3:], "/")
		}
	case host == "cdn.jsdelivr.net":
		if len(parts) < 3 || parts[0] != "gh" {
			return nil, fmt.Errorf("不是有效的 jsdelivr GitHub 地址")
		}
		r.Owner = parts[1]
		refName := trimGit(parts[2])
		if i := strings.LastIndex(refName, "@"); i > 0 {
			r.Ref = refName[i+1:]
		}
		if len(parts) > 3 {
			r.Path = strings.Join(parts[3:], "/")
		}
	default:
		return nil, fmt.Errorf("仅支持 GitHub / raw.githubusercontent.com / cdn.jsdelivr.net 地址")
	}
	if r.Owner == "" || r.Name == "" {
		return nil, fmt.Errorf("仓库信息不完整")
	}
	return &r, nil
}

func splitPath(p string) []string {
	raw := strings.Split(strings.Trim(p, "/"), "/")
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

func trimGit(s string) string { return strings.TrimSuffix(s, ".git") }

// looksLikeFile 依据扩展名判断是不是单个脚本文件。
func looksLikeFile(p string) bool {
	ext := strings.ToLower(path.Ext(p))
	return ext == ".js" || ext == ".py"
}

// FetchRepo 拉取仓库中（或目录下）的全部脚本。单文件地址只拉一个。
func FetchRepo(ctx context.Context, rawURL string, limit int) ([]RemoteFile, error) {
	r, err := ParseRepoURL(rawURL)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	var paths []string
	if looksLikeFile(r.Path) {
		paths = []string{r.Path}
	} else {
		paths, err = listFiles(ctx, *r)
		if err != nil {
			return nil, err
		}
	}
	scripts := make([]RemoteFile, 0, len(paths))
	seen := map[string]bool{}
	for _, p := range paths {
		if len(scripts) >= limit {
			break
		}
		p = strings.TrimPrefix(p, "/")
		if !looksLikeFile(p) || seen[p] || isSDKFile(p) {
			continue
		}
		seen[p] = true
		content, err := FetchContent(ctx, *r, p)
		if err != nil || strings.TrimSpace(content) == "" {
			continue
		}
		lang := "js"
		if strings.EqualFold(path.Ext(p), ".py") {
			lang = "py"
		}
		scripts = append(scripts, RemoteFile{
			Path:    p,
			Name:    ScriptName(p, content),
			Lang:    lang,
			Content: content,
			SHA:     ContentSHA(content),
		})
	}
	if len(scripts) == 0 {
		return nil, fmt.Errorf("没有找到可导入的 JS / Python 脚本（已跳过 SDK 文件）")
	}
	return scripts, nil
}

// FetchContent 拉取单个文件，依次尝试 raw / jsdelivr / gh-proxy。
func FetchContent(ctx context.Context, r Repo, filePath string) (string, error) {
	ref := r.Ref
	if ref == "" {
		ref = "main"
	}
	clean := strings.TrimPrefix(filePath, "/")
	urls := []string{
		fmt.Sprintf("https://raw.githubusercontent.com/%s/%s/%s/%s", r.Owner, r.Name, ref, clean),
		fmt.Sprintf("https://cdn.jsdelivr.net/gh/%s/%s@%s/%s", r.Owner, r.Name, ref, clean),
		fmt.Sprintf("https://ghproxy.net/https://raw.githubusercontent.com/%s/%s/%s/%s", r.Owner, r.Name, ref, clean),
	}
	if r.Ref == "" {
		// 再补一轮 master
		urls = append(urls,
			fmt.Sprintf("https://raw.githubusercontent.com/%s/%s/master/%s", r.Owner, r.Name, clean),
			fmt.Sprintf("https://cdn.jsdelivr.net/gh/%s/%s@master/%s", r.Owner, r.Name, clean))
	}
	var lastErr error
	for _, u := range urls {
		body, err := getLimited(ctx, u, 1<<20)
		if err == nil {
			return string(body), nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("下载失败")
	}
	return "", lastErr
}

// listFiles 列目录，优先 GitHub API，失败退回 jsdelivr。
func listFiles(ctx context.Context, r Repo) ([]string, error) {
	refs := []string{r.Ref}
	if r.Ref == "" {
		refs = []string{"main", "master"}
	}
	var lastErr error
	for _, ref := range refs {
		if files, err := listViaGitHub(ctx, r, ref); err == nil && len(files) > 0 {
			return files, nil
		} else if err != nil {
			lastErr = err
		}
		if files, err := listViaJSDelivr(ctx, r, ref); err == nil && len(files) > 0 {
			return files, nil
		} else if err != nil {
			lastErr = err
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("目录为空")
	}
	return nil, lastErr
}

// escapeRepoPath 逐段转义仓库内路径。
// 关键：不能对整个 path 用 QueryEscape——那会把 "/" 变成 "%2F"，
// GitHub contents API 会把 %2F 当字面量，导致子目录一律 404（导入失败的根因）。
func escapeRepoPath(p string) string {
	segs := strings.Split(strings.Trim(p, "/"), "/")
	for i, s := range segs {
		if s != "" {
			segs[i] = url.PathEscape(s)
		}
	}
	return strings.Join(segs, "/")
}

func listViaGitHub(ctx context.Context, r Repo, ref string) ([]string, error) {
	u := fmt.Sprintf("https://api.github.com/repos/%s/%s/contents/%s?ref=%s",
		r.Owner, r.Name, escapeRepoPath(r.Path), url.QueryEscape(ref))
	body, err := getLimited(ctx, u, 4<<20)
	if err != nil {
		return nil, err
	}
	var entries []struct {
		Name string `json:"name"`
		Path string `json:"path"`
		Type string `json:"type"`
	}
	if err := json.Unmarshal(body, &entries); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.Type == "file" {
			p := e.Path
			if r.Path != "" && !strings.HasPrefix(p, r.Path+"/") {
				p = path.Join(r.Path, e.Name)
			}
			out = append(out, p)
		}
	}
	return out, nil
}

// jsDelivrNode jsdelivr data API 的节点；目录的 files 可能继续嵌套。
type jsDelivrNode struct {
	Name  string         `json:"name"`
	Type  string         `json:"type"`
	Path  string         `json:"path"`
	Size  int64          `json:"size"`
	Files []jsDelivrNode `json:"files"`
}

func fetchJSDelivrTree(ctx context.Context, r Repo, ref string) ([]jsDelivrNode, error) {
	u := fmt.Sprintf("https://data.jsdelivr.com/v1/package/gh/%s/%s@%s",
		r.Owner, r.Name, url.QueryEscape(ref))
	body, err := getLimited(ctx, u, 8<<20)
	if err != nil {
		return nil, err
	}
	var data struct {
		Files []jsDelivrNode `json:"files"`
	}
	if err := json.Unmarshal(body, &data); err != nil {
		return nil, err
	}
	return data.Files, nil
}

// jsdelivr data API 的节点没有 path 字段，必须按层级用 name 拼出仓库内完整路径。
func flattenJSDelivr(nodes []jsDelivrNode, parent string, out *[]jsDelivrNode) {
	for _, n := range nodes {
		p := n.Name
		if parent != "" {
			p = parent + "/" + n.Name
		}
		n.Path = p
		*out = append(*out, n)
		if len(n.Files) > 0 {
			flattenJSDelivr(n.Files, p, out)
		}
	}
}

func listViaJSDelivr(ctx context.Context, r Repo, ref string) ([]string, error) {
	nodes, err := fetchJSDelivrTree(ctx, r, ref)
	if err != nil {
		return nil, err
	}
	var flat []jsDelivrNode
	flattenJSDelivr(nodes, "", &flat)
	prefix := ""
	if r.Path != "" {
		prefix = strings.Trim(r.Path, "/") + "/"
	}
	out := make([]string, 0, len(flat))
	for _, f := range flat {
		if f.Type != "file" {
			continue
		}
		p := strings.Trim(f.Path, "/")
		if prefix != "" && !strings.HasPrefix(p, prefix) {
			continue
		}
		// 保留仓库内完整路径，FetchContent 需要它拼 raw 地址。
		// 旧实现 TrimPrefix 掉前缀，导致子目录文件下载时路径不完整。
		out = append(out, p)
	}
	return out, nil
}

// Browse 列出仓库某个目录的直接子项：文件夹与脚本文件分开返回。
// 不递归，供前端逐级点开浏览、勾选导入。
func Browse(ctx context.Context, rawURL, dir string) (*BrowseResult, error) {
	r, err := ParseRepoURL(rawURL)
	if err != nil {
		return nil, err
	}
	// base 用「owner/repo」+ 用户输入里带的 ref，作为后续导入的基准
	base := fmt.Sprintf("https://github.com/%s/%s", r.Owner, r.Name)
	if r.Ref != "" {
		base += "/tree/" + r.Ref
	}
	// dir 为空时沿用地址里自带的目录（用户直接输入 /tree/main/js 也能进 js）；
	// "__root__" 是前端面包屑「回仓库根」的显式标记。
	dir = strings.Trim(strings.TrimSpace(dir), "/")
	if dir == "__root__" {
		dir = ""
	} else if dir == "" {
		dir = r.Path
	}
	if looksLikeFile(dir) {
		dir = path.Dir(dir)
		if dir == "." {
			dir = ""
		}
	}
	r.Path = dir

	refs := []string{r.Ref}
	if r.Ref == "" {
		refs = []string{"main", "master"}
	}
	var entries []RepoEntry
	var usedRef, mode string
	var lastErr error
	for _, ref := range refs {
		if es, err := browseViaGitHub(ctx, *r, ref); err == nil {
			entries, usedRef, mode, lastErr = es, ref, "github", nil
			break
		}
		if es, err := browseViaJSDelivr(ctx, *r, ref); err == nil {
			entries, usedRef, mode, lastErr = es, ref, "jsdelivr", nil
			break
		} else {
			lastErr = err
		}
	}
	if lastErr != nil && entries == nil {
		return nil, lastErr
	}

	res := &BrowseResult{
		Owner: r.Owner, Repo: r.Name, Ref: usedRef, Path: dir, Base: base,
		Dirs: []RepoEntry{}, Files: []RepoEntry{}, Mode: mode,
	}
	for _, e := range entries {
		if e.Type == "dir" {
			res.Dirs = append(res.Dirs, e)
		} else if e.Type == "file" && looksLikeFile(e.Path) && !isSDKFile(e.Path) {
			res.Files = append(res.Files, e)
		}
	}
	sortEntries(res.Dirs)
	sortEntries(res.Files)
	return res, nil
}

func sortEntries(es []RepoEntry) {
	sort.Slice(es, func(i, j int) bool { return es[i].Name < es[j].Name })
}

// browseViaGitHub 调 GitHub contents API 列单层目录。
func browseViaGitHub(ctx context.Context, r Repo, ref string) ([]RepoEntry, error) {
	u := fmt.Sprintf("https://api.github.com/repos/%s/%s/contents/%s?ref=%s",
		r.Owner, r.Name, escapeRepoPath(r.Path), url.QueryEscape(ref))
	body, err := getLimited(ctx, u, 4<<20)
	if err != nil {
		return nil, err
	}
	var raw []struct {
		Name string `json:"name"`
		Path string `json:"path"`
		Type string `json:"type"`
		Size int64  `json:"size"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, err
	}
	out := make([]RepoEntry, 0, len(raw))
	for _, e := range raw {
		t := e.Type
		if t != "dir" && t != "file" {
			continue
		}
		out = append(out, RepoEntry{Name: e.Name, Path: e.Path, Type: t, Size: e.Size})
	}
	return out, nil
}

// browseViaJSDelivr 从 jsdelivr 全量文件树里筛出指定目录的直接子项。
// 递归展开所有层级，避免多层子目录时列不出来。
func browseViaJSDelivr(ctx context.Context, r Repo, ref string) ([]RepoEntry, error) {
	nodes, err := fetchJSDelivrTree(ctx, r, ref)
	if err != nil {
		return nil, err
	}
	var flat []jsDelivrNode
	flattenJSDelivr(nodes, "", &flat)
	wantDir := strings.Trim(r.Path, "/")
	out := []RepoEntry{}
	seen := map[string]bool{}
	for _, n := range flat {
		p := strings.Trim(n.Path, "/")
		rest := p
		if wantDir != "" {
			if p == wantDir {
				continue // 目录自身，不是子项
			}
			if !strings.HasPrefix(p, wantDir+"/") {
				continue
			}
			rest = strings.TrimPrefix(p, wantDir+"/")
		}
		if rest == "" {
			continue
		}
		segs := strings.Split(rest, "/")
		first := segs[0]
		t := n.Type
		if t == "directory" || len(segs) > 1 {
			t = "dir"
		}
		if t != "dir" && t != "file" {
			continue
		}
		full := first
		if wantDir != "" {
			full = wantDir + "/" + first
		}
		if seen[full] {
			continue
		}
		seen[full] = true
		out = append(out, RepoEntry{Name: first, Path: full, Type: t, Size: n.Size})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("目录为空或不存在: %s", wantDir)
	}
	return out, nil
}

// FetchFiles 按给定路径列表拉取脚本内容，供勾选导入使用。
func FetchFiles(ctx context.Context, rawURL string, paths []string, limit int) ([]RemoteFile, error) {
	r, err := ParseRepoURL(rawURL)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	out := make([]RemoteFile, 0, len(paths))
	seen := map[string]bool{}
	for _, p := range paths {
		if len(out) >= limit {
			break
		}
		p = strings.Trim(strings.TrimSpace(p), "/")
		if !looksLikeFile(p) || seen[p] || isSDKFile(p) {
			continue
		}
		seen[p] = true
		content, err := FetchContent(ctx, *r, p)
		if err != nil || strings.TrimSpace(content) == "" {
			continue
		}
		lang := "js"
		if strings.EqualFold(path.Ext(p), ".py") {
			lang = "py"
		}
		out = append(out, RemoteFile{
			Path: p, Name: ScriptName(p, content), Lang: lang,
			Content: content, SHA: ContentSHA(content),
		})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("选中的文件没有可导入的脚本")
	}
	return out, nil
}

// ContentSHA 返回内容的 SHA256，作为更新比对指纹。
func ContentSHA(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

// UpdateCheck 检测更新时由 web 层调用：拉取指定文件并与已知 SHA 比对。
func UpdateCheck(ctx context.Context, repoURL, filePath, knownSHA string) (changed bool, content, sha string, err error) {
	r, err := ParseRepoURL(repoURL)
	if err != nil {
		return false, "", "", err
	}
	if filePath != "" {
		r.Path = filePath
	}
	content, err = FetchContent(ctx, *r, r.Path)
	if err != nil {
		return false, "", "", err
	}
	sha = ContentSHA(content)
	return sha != knownSHA, content, sha, nil
}

func getLimited(ctx context.Context, u string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "xiaoqibox-spider/1.0")
	req.Header.Set("Accept", "application/json, text/plain, */*")
	resp, err := sourceHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return nil, err
	}
	return body, nil
}

func isSDKFile(p string) bool {
	base := strings.ToLower(path.Base(p))
	for _, kw := range []string{"omnibox_sdk", "spider_runner", "package.json", "readme", "license"} {
		if strings.Contains(base, kw) {
			return true
		}
	}
	return false
}

// ScriptName 优先读脚本头部 @name 注释，否则用文件名。
func ScriptName(filePath, content string) string {
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "//") || strings.HasPrefix(line, "#") {
			line = strings.TrimSpace(strings.TrimLeft(line, "/#"))
			if strings.HasPrefix(strings.ToLower(line), "@name") {
				name := strings.TrimSpace(line[len("@name"):])
				if name != "" && len([]rune(name)) <= 40 {
					return name
				}
			}
		}
		if strings.HasPrefix(line, "const ") || strings.HasPrefix(line, "import ") ||
			strings.HasPrefix(line, "function ") {
			break
		}
	}
	base := path.Base(filePath)
	return strings.TrimSuffix(strings.TrimSuffix(base, path.Ext(base)), ".min")
}

// FormatSize 供页面提示使用。
func FormatSize(n int) string {
	if n < 1024 {
		return strconv.Itoa(n) + "B"
	}
	return fmt.Sprintf("%.1fKB", float64(n)/1024)
}
