package live

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

var (
	reAttrName  = regexp.MustCompile(`(?i)tvg-name="([^"]*)"`)
	reAttrLogo  = regexp.MustCompile(`(?i)tvg-logo="([^"]*)"`)
	reAttrGroup = regexp.MustCompile(`(?i)group-title="([^"]*)"`)
	reCommaTail = regexp.MustCompile(`,\s*([^,]*)$`)
)

// httpClient 直播拉取专用客户端。
var httpClient = &http.Client{
	Timeout: 20 * time.Second,
	Transport: &http.Transport{
		MaxIdleConns:        32,
		MaxIdleConnsPerHost: 8,
		IdleConnTimeout:     60 * time.Second,
	},
}

const ua = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/122.0 Safari/537.36"

// Fetch 拉取一个源的文本内容。
func Fetch(ctx context.Context, url string) (string, error) {
	text, _, err := fetchWithMirror(ctx, url)
	return text, err
}

// githubRawMirrors 为 GitHub Raw 地址生成国内可达的镜像候选。
// 国内服务器直连 raw.githubusercontent.com 常被 reset，失败时依次换镜像。
// 非 GitHub Raw 地址原样返回，不影响用户自建源。
func githubRawMirrors(u string) []string {
	const prefix = "https://raw.githubusercontent.com/"
	if !strings.HasPrefix(u, prefix) {
		return []string{u}
	}
	rest := strings.TrimPrefix(u, prefix)
	parts := strings.SplitN(rest, "/", 4)
	if len(parts) < 4 {
		return []string{u}
	}
	owner, repo, branch, path := parts[0], parts[1], parts[2], parts[3]
	js := "https://cdn.jsdelivr.net/gh/" + owner + "/" + repo + "@" + branch + "/" + path
	gh := "https://gh-proxy.com/" + u
	fastly := "https://fastly.jsdelivr.net/gh/" + owner + "/" + repo + "@" + branch + "/" + path
	return []string{u, js, gh, fastly}
}

// fetchWithMirror 依次尝试原地址与镜像，返回内容与最终成功的地址。
func fetchWithMirror(ctx context.Context, url string) (string, string, error) {
	var lastErr error
	for _, u := range githubRawMirrors(url) {
		text, err := fetchOnce(ctx, u)
		if err == nil {
			return text, u, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			break
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("无可用地址")
	}
	return "", "", lastErr
}

func fetchOnce(ctx context.Context, url string) (string, error) {
	c, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(c, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", ua)
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return "", err
	}
	return strings.TrimPrefix(string(b), "\ufeff"), nil
}

// ParseM3U 解析 M3U/TXT 播放列表。
func ParseM3U(text, sourceName string) []Channel {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")

	if strings.Contains(text, "#EXTINF") {
		return parseExtM3U(text, sourceName)
	}
	return parseTXT(text, sourceName)
}

func parseExtM3U(text, sourceName string) []Channel {
	var out []Channel
	var cur *Channel
	sc := bufio.NewScanner(strings.NewReader(text))
	sc.Buffer(make([]byte, 0, 64*1024), 2<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		switch {
		case strings.HasPrefix(strings.ToUpper(line), "#EXTINF"):
			ch := Channel{Source: sourceName}
			if m := reAttrName.FindStringSubmatch(line); len(m) > 1 {
				ch.Name = strings.TrimSpace(m[1])
			}
			if m := reAttrLogo.FindStringSubmatch(line); len(m) > 1 {
				ch.Logo = strings.TrimSpace(m[1])
			}
			if m := reAttrGroup.FindStringSubmatch(line); len(m) > 1 {
				ch.Group = strings.TrimSpace(m[1])
				ch.RawGroup = cleanRawGroup(m[1])
			}
			if ch.Name == "" {
				if m := reCommaTail.FindStringSubmatch(line); len(m) > 1 {
					ch.Name = strings.TrimSpace(m[1])
				}
			}
			cur = &ch
		case strings.HasPrefix(line, "#"):
			// 其他指令忽略
		default:
			if cur != nil && (strings.HasPrefix(line, "http://") || strings.HasPrefix(line, "https://") ||
				strings.HasPrefix(line, "rtmp://") || strings.HasPrefix(line, "rtsp://")) {
				cur.URL = line
				if cur.Name != "" && !isMetaEntry(cur.Name, cur.Group) {
					cur.Group = Classify(cur.Name, cur.Group)
					out = append(out, *cur)
				}
				cur = nil
			}
		}
	}
	return out
}

func parseTXT(text, sourceName string) []Channel {
	var out []Channel
	group := ""
	sc := bufio.NewScanner(strings.NewReader(text))
	sc.Buffer(make([]byte, 0, 64*1024), 2<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.Contains(line, ",#genre#") {
			group = strings.TrimSpace(strings.Split(line, ",")[0])
			continue
		}
		parts := strings.SplitN(line, ",", 2)
		if len(parts) != 2 {
			continue
		}
		name := strings.TrimSpace(parts[0])
		url := strings.TrimSpace(parts[1])
		if name == "" || url == "" || !strings.HasPrefix(url, "http") {
			continue
		}
		if isMetaEntry(name, group) {
			continue
		}
		out = append(out, Channel{
			Name:     name,
			Group:    Classify(name, group),
			RawGroup: cleanRawGroup(group),
			URL:      url,
			Source:   sourceName,
		})
	}
	return out
}

// isMetaEntry 过滤“更新时间”“公告”之类不是频道的条目。
func isMetaEntry(name, group string) bool {
	g := strings.TrimSpace(group)
	if strings.Contains(g, "更新时间") || strings.Contains(g, "公告") {
		return true
	}
	n := strings.TrimSpace(name)
	if n == "" || strings.HasPrefix(n, "更新时间") || strings.HasPrefix(n, "公告") {
		return true
	}
	return false
}

// FetchAll 并发拉取多个源，返回合并后的频道与每源结果。
type SourceResult struct {
	Name     string
	URL      string // 原始地址
	UsedURL  string // 实际成功的地址（镜像兜底时与 URL 不同）
	Count    int
	Err      error
	Duration time.Duration
}

func FetchAll(ctx context.Context, sources map[string]string, order []string) ([]Channel, []SourceResult) {
	type item struct {
		idx int
		res SourceResult
		ch  []Channel
	}
	ch := make(chan item, len(order))
	var wg sync.WaitGroup
	for i, name := range order {
		u, ok := sources[name]
		if !ok {
			continue
		}
		wg.Add(1)
		go func(i int, name, u string) {
			defer wg.Done()
			start := time.Now()
			ctx2, cancel := context.WithTimeout(ctx, 25*time.Second)
			defer cancel()
			text, used, err := fetchWithMirror(ctx2, u)
			r := SourceResult{Name: name, URL: u, UsedURL: used, Duration: time.Since(start), Err: err}
			var list []Channel
			if err == nil {
				list = ParseM3U(text, name)
				r.Count = len(list)
				if len(list) == 0 {
					r.Err = fmt.Errorf("解析后无有效频道")
				}
			}
			ch <- item{idx: i, res: r, ch: list}
		}(i, name, u)
	}
	wg.Wait()
	close(ch)

	results := make([]SourceResult, len(order))
	buckets := make([][]Channel, len(order))
	for it := range ch {
		results[it.idx] = it.res
		buckets[it.idx] = it.ch
	}
	var merged []Channel
	seen := map[string]bool{}
	for _, b := range buckets {
		for _, c := range b {
			// 完全相同的 名字+地址 只留一条
			key := Normalize(c.Name) + "|" + c.URL
			if seen[key] {
				continue
			}
			seen[key] = true
			merged = append(merged, c)
		}
	}
	return merged, results
}

// hostOf 取 URL 的主机名，用于日志里简洁显示镜像来源。
func hostOf(raw string) string {
	if u, err := url.Parse(raw); err == nil {
		return u.Host
	}
	return raw
}
