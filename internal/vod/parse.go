package vod

import (
	"html"
	"regexp"
	"strings"
)

var (
	reTag     = regexp.MustCompile(`(?is)<[^>]+>`)
	reSpace   = regexp.MustCompile(`\s+`)
	reM3U8In  = regexp.MustCompile(`(?i)(https?://[^\s"'<>\\]+?\.m3u8[^\s"'<>\\]*)`)
	reURLVar  = regexp.MustCompile(`(?i)(?:url|src|video|playurl|source)\s*[:=]\s*["']([^"']+)["']`)
	reJSONURL = regexp.MustCompile(`(?i)"url"\s*:\s*"([^"]+)"`)
)

// CleanHTML 去标签、反转义、压缩空白。
func CleanHTML(s string) string {
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "<br>", "\n")
	s = strings.ReplaceAll(s, "<br/>", "\n")
	s = strings.ReplaceAll(s, "<br />", "\n")
	s = reTag.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	s = strings.ReplaceAll(s, "\u00a0", " ")
	s = reSpace.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

// ParsePlay 解析采集站的 vod_play_from / vod_play_url。
// 结构：线路之间用 $$$ 分隔，线路内用 # 分隔剧集，剧集名与地址用 $ 分隔。
func ParsePlay(from, playURL string) []Line {
	playURL = strings.TrimSpace(playURL)
	if playURL == "" {
		return nil
	}
	fromParts := strings.Split(from, "$$$")
	urlParts := strings.Split(playURL, "$$$")

	lines := make([]Line, 0, len(urlParts))
	for i, part := range urlParts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		name := "线路" + itoa(i+1)
		if i < len(fromParts) && strings.TrimSpace(fromParts[i]) != "" {
			name = strings.TrimSpace(fromParts[i])
		}
		eps := make([]Episode, 0, 32)
		for _, item := range strings.Split(part, "#") {
			item = strings.TrimSpace(item)
			if item == "" {
				continue
			}
			epName, epURL := item, item
			if idx := strings.LastIndex(item, "$"); idx > 0 {
				epName = strings.TrimSpace(item[:idx])
				epURL = strings.TrimSpace(item[idx+1:])
			}
			if !strings.HasPrefix(epURL, "http://") && !strings.HasPrefix(epURL, "https://") {
				if strings.HasPrefix(epURL, "//") {
					epURL = "https:" + epURL
				} else {
					continue // 跳过 magnet/ed2k 等下载链接
				}
			}
			if epName == "" {
				epName = "第" + itoa(len(eps)+1) + "集"
			}
			eps = append(eps, Episode{Name: epName, URL: epURL})
		}
		if len(eps) > 0 {
			lines = append(lines, Line{Name: name, Episodes: eps})
		}
	}
	return lines
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

// IsDirectMedia 是否是可直接播放的媒体直链。
func IsDirectMedia(u string) bool {
	low := strings.ToLower(u)
	for _, ext := range []string{".m3u8", ".mp4", ".flv", ".ts", ".mkv"} {
		if strings.Contains(low, ext) {
			return true
		}
	}
	return false
}

// ExtractM3U8 从页面文本中提取 m3u8 地址（相对地址会按 base 补全）。
func ExtractM3U8(body, base string) string {
	for _, re := range []*regexp.Regexp{reURLVar, reJSONURL, reM3U8In} {
		for _, m := range re.FindAllStringSubmatch(body, 6) {
			if len(m) < 2 {
				continue
			}
			cand := strings.TrimSpace(strings.ReplaceAll(m[1], `\/`, `/`))
			if !strings.Contains(strings.ToLower(cand), ".m3u8") {
				continue
			}
			return AbsURL(base, cand)
		}
	}
	return ""
}

// AbsURL 把相对地址补全为绝对地址。
func AbsURL(base, ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	if strings.HasPrefix(ref, "http://") || strings.HasPrefix(ref, "https://") {
		return ref
	}
	if strings.HasPrefix(ref, "//") {
		return "https:" + ref
	}
	if strings.HasPrefix(base, "https://") || strings.HasPrefix(base, "http://") {
		if strings.HasPrefix(ref, "/") {
			return strings.TrimRight(base, "/") + ref
		}
		return strings.TrimRight(base, "/") + "/" + ref
	}
	return ref
}
