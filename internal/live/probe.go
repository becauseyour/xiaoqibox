package live

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// 内网/保留地址：公网客户端无法访问，直接判为不可用，避免被误判成“快”。
var privateHostRe = regexp.MustCompile(`^(?:` +
	`10\.\d+\.\d+\.\d+|` +
	`127\.\d+\.\d+\.\d+|` +
	`192\.168\.\d+\.\d+|` +
	`169\.254\.\d+\.\d+|` +
	`172\.(?:1[6-9]|2\d|3[01])\.\d+\.\d+|` +
	`100\.(?:6[4-9]|[7-9]\d|1[01]\d|12[0-7])\.\d+\.\d+|` +
	`0\.0\.0\.0` +
	`)$`)

// isPrivateURL 判断地址是否指向内网/保留地址。
func isPrivateURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := u.Hostname()
	if host == "" {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return privateHostRe.MatchString(host)
	}
	return false
}

// probeClient 测速客户端：不跟随重定向，避免被跳到错误页。
var probeClient = &http.Client{
	Timeout: 8 * time.Second,
	Transport: &http.Transport{
		MaxIdleConns:        256,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     30 * time.Second,
		DisableKeepAlives:   false,
	},
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 3 {
			return http.ErrUseLastResponse
		}
		return nil
	},
}

// Probe 探测单条线路，返回首包耗时（毫秒）；不可用返回 ok=false。
//
// 判定标准比“能连上”严格：必须真的返回媒体内容或 m3u8 清单，
// 否则返回的 404/错误页会被当成可用，导致点开转圈。
func Probe(ctx context.Context, raw string, timeout time.Duration) (int, bool) {
	if isPrivateURL(raw) {
		return 0, false
	}
	if timeout <= 0 {
		timeout = 6 * time.Second
	}
	ctx2, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	start := time.Now()
	req, err := http.NewRequestWithContext(ctx2, http.MethodGet, raw, nil)
	if err != nil {
		return 0, false
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Range", "bytes=0-8191")

	resp, err := probeClient.Do(req)
	if err != nil {
		return 0, false
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return 0, false
	}
	buf := make([]byte, 1024)
	n, _ := io.ReadFull(resp.Body, buf)
	if n <= 0 {
		return 0, false
	}
	head := strings.TrimLeft(string(buf[:n]), " \t\r\n")
	if !looksPlayable(head, buf[:n], resp.Header.Get("Content-Type")) {
		return 0, false
	}
	ms := int(time.Since(start).Milliseconds())
	if ms < 1 {
		ms = 1
	}
	return ms, true
}

// looksPlayable 判断响应体是否像可播放内容。
func looksPlayable(textHead string, raw []byte, contentType string) bool {
	ct := strings.ToLower(contentType)
	switch {
	case strings.Contains(ct, "mpegurl"), strings.Contains(ct, "m3u"):
		return strings.HasPrefix(strings.ToUpper(textHead), "#EXTM3U")
	case strings.Contains(ct, "mp2t"), strings.Contains(ct, "video"), strings.Contains(ct, "octet-stream"):
		return true
	case strings.Contains(ct, "text/html"):
		// HTML 基本是错误页/播放页，不能当直链用
		return false
	}
	up := strings.ToUpper(textHead)
	if strings.HasPrefix(up, "#EXTM3U") {
		return true
	}
	// MPEG-TS 同步字节 0x47
	if len(raw) > 0 && raw[0] == 0x47 {
		return true
	}
	// FLV
	if len(raw) > 3 && raw[0] == 'F' && raw[1] == 'L' && raw[2] == 'V' {
		return true
	}
	// MP4 的 ftyp box
	if len(raw) > 12 && string(raw[4:8]) == "ftyp" {
		return true
	}
	return false
}

// ProbeAll 并发探测，返回 url -> 延迟（不可用的不出现在结果里）。
func ProbeAll(ctx context.Context, urls []string, workers int, timeout time.Duration) map[string]int {
	if workers <= 0 {
		workers = 24
	}
	if workers > 64 {
		workers = 64
	}
	out := make(map[string]int, len(urls))
	var mu sync.Mutex
	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup
	for _, u := range urls {
		wg.Add(1)
		go func(u string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if ms, ok := Probe(ctx, u, timeout); ok {
				mu.Lock()
				out[u] = ms
				mu.Unlock()
			}
		}(u)
	}
	wg.Wait()
	return out
}

// KeepFastest 按频道归并，每频道保留最快 keep 条线路。
// 测速失败的线路排在最后作为兜底——即使全部失败也不会让频道消失。
func KeepFastest(channels []Channel, latency map[string]int, keep int) []Channel {
	if keep <= 0 {
		keep = 2
	}
	// 按 归一化名字 分组
	order := []string{}
	grouped := map[string][]Channel{}
	for _, c := range channels {
		k := Normalize(c.Name)
		if _, ok := grouped[k]; !ok {
			order = append(order, k)
		}
		if ms, ok := latency[c.URL]; ok {
			c.Latency = ms
		}
		grouped[k] = append(grouped[k], c)
	}

	out := make([]Channel, 0, len(channels))
	for _, k := range order {
		list := grouped[k]
		if len(list) <= keep {
			out = append(out, list...)
			continue
		}
		// 有延迟的优先，延迟小的在前；测速失败的排后面
		okList := make([]Channel, 0, len(list))
		failList := make([]Channel, 0, len(list))
		for _, c := range list {
			if _, ok := latency[c.URL]; ok {
				okList = append(okList, c)
			} else {
				failList = append(failList, c)
			}
		}
		// 按测速耗时升序；耗时相同按源名稳定排序，避免每次刷新顺序乱跳
		sort.SliceStable(okList, func(i, j int) bool {
			if okList[i].Latency != okList[j].Latency {
				return okList[i].Latency < okList[j].Latency
			}
			return okList[i].Source < okList[j].Source
		})
		picked := okList
		if len(picked) > keep {
			picked = picked[:keep]
		}
		// 可用线路不足时，用失败线路补齐，保证频道不消失
		if len(picked) < keep && len(failList) > 0 {
			need := keep - len(picked)
			if need > len(failList) {
				need = len(failList)
			}
			picked = append(picked, failList[:need]...)
		}
		out = append(out, picked...)
	}
	return out
}
