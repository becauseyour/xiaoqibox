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

func listViaGitHub(ctx context.Context, r Repo, ref string) ([]string, error) {
	u := fmt.Sprintf("https://api.github.com/repos/%s/%s/contents/%s?ref=%s",
		r.Owner, r.Name, url.QueryEscape(r.Path), url.QueryEscape(ref))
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

func listViaJSDelivr(ctx context.Context, r Repo, ref string) ([]string, error) {
	u := fmt.Sprintf("https://data.jsdelivr.com/v1/package/gh/%s/%s@%s",
		r.Owner, r.Name, url.QueryEscape(ref))
	body, err := getLimited(ctx, u, 4<<20)
	if err != nil {
		return nil, err
	}
	var data struct {
		Files []struct {
			Name string `json:"name"`
			Type string `json:"type"`
			Path string `json:"path"`
		} `json:"files"`
	}
	if err := json.Unmarshal(body, &data); err != nil {
		return nil, err
	}
	prefix := ""
	if r.Path != "" {
		prefix = strings.Trim(r.Path, "/") + "/"
	}
	out := make([]string, 0, len(data.Files))
	for _, f := range data.Files {
		if f.Type != "file" {
			continue
		}
		p := strings.TrimPrefix(f.Path, "/")
		if prefix != "" && !strings.HasPrefix(p, prefix) {
			continue
		}
		out = append(out, strings.TrimPrefix(p, prefix))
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
