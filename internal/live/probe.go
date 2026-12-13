package live

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// cgnatNet 运营商级 NAT 段（100.64.0.0/10）。标准库的 IsPrivate 不含这一段，
// 但它同样不是公网可访问地址，一起当作内网处理。
var cgnatNet = func() *net.IPNet {
	_, n, err := net.ParseCIDR("100.64.0.0/10")
	if err != nil {
		panic(err)
	}
	return n
}()

// badHostSuffix 一组在容器/内网里常见的短名。这类名字解析出来多半指向
// 局域网服务（Docker 的 host.docker.internal、K8s 的 kubernetes.default 等），
// 公网观众访问不到，测速判定为“快”毫无意义。
var badHostSuffix = []string{
	".localhost", ".local", ".internal", ".localdomain", ".lan", ".home.arpa",
}

// isPrivateURL 判断地址是否指向内网/保留地址。
//
// 这里改用 net.IP 的标准判定，而不是自己写正则：
//   - 原实现只认 IPv4 的点分十进制写法，http://2130706433/、http://0x7f000001/、
//     http://127.1/ 这三种写法都是 127.0.0.1 的合法表示，全部被当成公网放行；
//   - IPv6 的回环 ::1、链路本地 fe80::/10、ULA fc00::/7 也完全没覆盖。
//
// 这类地址要么测速必然超时（浪费一轮并发名额），要么真的探到了内网机器。
func isPrivateURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := strings.Trim(strings.ToLower(u.Hostname()), "[]")
	if host == "" {
		return false
	}
	if host == "localhost" {
		return true
	}
	for _, suffix := range badHostSuffix {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}

	// 纯数字或 0x 开头的非标准 IPv4 写法，先交给 ParseIP；
	// ParseIP 不认的话再尝试整数形式还原，避免漏掉 2130706433 这类。
	if ip := net.ParseIP(host); ip != nil {
		return isReservedIP(ip)
	}
	if ip := parseObfuscatedIPv4(host); ip != nil {
		return isReservedIP(ip)
	}
	return false
}

// isReservedIP 判断 IP 是否属于内网/保留段。
func isReservedIP(ip net.IP) bool {
	if ip.IsLoopback() || ip.IsUnspecified() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() {
		return true
	}
	if ip.IsPrivate() { // 10/8、172.16/12、192.168/16、fc00::/7
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		if cgnatNet.Contains(v4) {
			return true
		}
		// 0.0.0.0/8 与 240.0.0.0/4（保留、广播）也不算公网单播地址
		if v4[0] == 0 || v4[0] >= 240 {
			return true
		}
	}
	return false
}

// parseObfuscatedIPv4 还原 inet_aton 支持的几种整数写法：
// 2130706433（十进制）、0x7f000001（十六进制）、017700000001（八进制）、
// 以及 127.1 这种省略段的形式。
func parseObfuscatedIPv4(host string) net.IP {
	if strings.Contains(host, ":") {
		return nil // 交给 IPv6 处理，这里只管 IPv4 各种写法
	}
	parts := strings.Split(host, ".")
	if len(parts) == 0 || len(parts) > 4 {
		return nil
	}
	vals := make([]uint64, len(parts))
	for i, p := range parts {
		if p == "" {
			return nil
		}
		v, err := parseUintAuto(p)
		if err != nil || v > 0xFFFFFFFF {
			return nil
		}
		vals[i] = v
	}
	// 形如 a.b 表示 a 占高 8 位、b 占低 24 位；a.b.c 则是 a.b 占 16 位、c 占 16 位
	var n uint64
	switch len(vals) {
	case 1:
		n = vals[0]
	case 2:
		if vals[0] > 0xFF || vals[1] > 0xFFFFFF {
			return nil
		}
		n = vals[0]<<24 | vals[1]
	case 3:
		if vals[0] > 0xFF || vals[1] > 0xFF || vals[2] > 0xFFFF {
			return nil
		}
		n = vals[0]<<24 | vals[1]<<16 | vals[2]
	default:
		for _, v := range vals {
			if v > 0xFF {
				return nil
			}
		}
		n = vals[0]<<24 | vals[1]<<16 | vals[2]<<8 | vals[3]
	}
	ip := make(net.IP, 4)
	ip[0] = byte(n >> 24)
	ip[1] = byte(n >> 16)
	ip[2] = byte(n >> 8)
	ip[3] = byte(n)
	return ip
}

// parseUintAuto 按 0x 前缀识别十六进制、0 前缀识别八进制，其余按十进制。
func parseUintAuto(s string) (uint64, error) {
	base := 10
	switch {
	case strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X"):
		base, s = 16, s[2:]
	case len(s) > 1 && s[0] == '0':
		base, s = 8, s[1:]
	}
	if s == "" {
		return 0, nil
	}
	return strconv.ParseUint(s, base, 64)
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
	// MP4 的 ftyp box：第 4~7 字节是 "ftyp"，这个 box 固定 12 字节以上。
	// 边界必须是 >= 8（够读 8 个字节）而不是 > 12——标准的 12 字节
	// ftypisom 头刚好等于 12，写成 > 12 会把它漏掉，正常 MP4 线路
	// 被误判成不可用。
	if len(raw) >= 8 && string(raw[4:8]) == "ftyp" {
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
