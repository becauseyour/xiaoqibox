package vod

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// ResolvePlay 把采集站给出的播放地址解析成浏览器可直接播放的地址。
//
// 常见的两种形态：
//  1. 直链：https://host/2026/xxx/index.m3u8?sign=...   —— 直接可用
//  2. 分享页：https://host/share/<id>                    —— 页面内 JS 里带真实 m3u8
//
// 分享页里的 sign 有时效，所以解析放在“点播放”时进行，不提前缓存。
func (c *Client) ResolvePlay(raw string) (string, error) {
	return c.ResolvePlayWithContext(context.Background(), raw)
}

// ResolvePlayWithContext 带超时控制的解析。
func (c *Client) ResolvePlayWithContext(ctx context.Context, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("播放地址为空")
	}
	if !strings.HasPrefix(raw, "http://") && !strings.HasPrefix(raw, "https://") {
		return "", fmt.Errorf("不支持的播放地址")
	}
	if IsDirectMedia(raw) {
		return raw, nil
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", c.ua)
	req.Header.Set("Referer", baseOf(raw))
	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("请求播放页失败: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("播放页返回 HTTP %d", resp.StatusCode)
	}
	if got := ExtractM3U8(string(body), baseOf(raw)); got != "" {
		return got, nil
	}
	// 有些站点通过 iframe 二次跳转
	if loc := iframeSrc(string(body)); loc != "" {
		next := AbsURL(baseOf(raw), loc)
		if next != raw {
			if IsDirectMedia(next) {
				return next, nil
			}
			c2 := &Client{http: &http.Client{Timeout: 12 * time.Second}, ua: c.ua}
			return c2.ResolvePlayWithContext(ctx, next)
		}
	}
	return "", fmt.Errorf("未能从播放页解析出视频地址")
}

func iframeSrc(body string) string {
	low := strings.ToLower(body)
	idx := strings.Index(low, "<iframe")
	if idx < 0 {
		return ""
	}
	end := strings.Index(low[idx:], ">")
	if end < 0 {
		return ""
	}
	tag := body[idx : idx+end+1]
	if m := regexpSrc.FindStringSubmatch(tag); len(m) > 1 {
		return m[1]
	}
	return ""
}

var regexpSrc = regexp.MustCompile(`(?i)src\s*=\s*["']([^"']+)["']`)

// JoinQuery 便捷拼接查询参数（内部使用）。
func JoinQuery(base string, kv map[string]string) string {
	u, err := url.Parse(base)
	if err != nil {
		return base
	}
	q := u.Query()
	for k, v := range kv {
		q.Set(k, v)
	}
	u.RawQuery = q.Encode()
	return u.String()
}
