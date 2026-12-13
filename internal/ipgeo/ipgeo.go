// Package ipgeo 把客户端 IP 翻译成可读的归属地。
//
// 设计目标：零外部依赖、绝不拖慢登录。
//   - 内网 / 回环 / 链路本地：直接本地判断，立即返回。
//   - 公网 IP：走可配置的 HTTP 接口查询（默认 ip-api.com，中文），
//     结果按 IP 缓存；失败缓存 10 分钟，避免反复超时。
//   - 同时最多 8 个查询在跑，名额满了直接放弃，不排队。
//   - 任何异常都返回占位文本，不影响登录主流程。
package ipgeo

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	defaultAPI  = "https://ip-api.com/json/{ip}?lang=zh-CN&fields=status,country,regionName,city,isp"
	unknownText = "未知"
)

var (
	mu    sync.Mutex
	cache = map[string]entry{}
	cli   = &http.Client{Timeout: 2 * time.Second}

	// sem 限制同时进行的归属地查询。
	//
	// 归属地只是登录日志里的附加信息，绝不能反过来拖垮登录：外部接口一旦
	// 变慢或不可达，每个查询都要占满 2 秒超时。没有上限的话，一波并发登录
	// 就能堆出成百上千个挂在超时上的连接，既拖慢响应又可能被接口方封禁。
	// 拿不到名额就直接放弃，等下次登录再补。
	sem = make(chan struct{}, 8)
)

type entry struct {
	value string
	exp   time.Time
	solid bool // true 表示查到真实结果，可缓存更久
}

// LookupLocal 返回不联网就能确定的地址；无法确定时返回空串。
func LookupLocal(ip string) string {
	s := strings.TrimSpace(ip)
	if s == "" {
		return ""
	}
	parsed := net.ParseIP(s)
	if parsed == nil {
		return ""
	}
	switch {
	case parsed.IsLoopback():
		return "本机"
	case parsed.IsMulticast(), parsed.IsUnspecified():
		return "保留地址"
	case parsed.IsPrivate():
		return "内网"
	case parsed.IsLinkLocalUnicast(), parsed.IsLinkLocalMulticast():
		return "内网"
	}
	return ""
}

// Lookup 查询 IP 归属地。传 context.Background() 即可，函数内部自带超时。
func Lookup(ctx context.Context, ip string) string {
	if v := LookupLocal(ip); v != "" {
		return v
	}
	s := strings.TrimSpace(ip)
	if s == "" {
		return unknownText
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var cancel context.CancelFunc
	ctx, cancel = context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	mu.Lock()
	e, ok := cache[s]
	mu.Unlock()
	if ok && time.Now().Before(e.exp) {
		return e.value
	}

	value, solid := unknownText, false
	defer func() {
		mu.Lock()
		ttl := 10 * time.Minute
		if solid {
			ttl = 24 * time.Hour
		}
		if len(cache) > 4000 {
			now := time.Now()
			for k, v := range cache {
				if now.After(v.exp) {
					delete(cache, k)
				}
			}
		}
		cache[s] = entry{value: value, exp: time.Now().Add(ttl), solid: solid}
		mu.Unlock()
	}()

	// 名额满了就不再发起外部查询，本轮先返回占位文本（上面 defer 会缓存
	// 一段时间，避免每次登录都重试）。
	select {
	case sem <- struct{}{}:
		defer func() { <-sem }()
	default:
		return value
	}

	tmpl := strings.TrimSpace(os.Getenv("XQ_IPGEO_URL"))
	if tmpl == "" {
		tmpl = defaultAPI
	}
	if !strings.Contains(tmpl, "{ip}") {
		return value
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		strings.ReplaceAll(tmpl, "{ip}", s), nil)
	if err != nil {
		return value
	}
	req.Header.Set("User-Agent", "xiaoqibox-ipgeo/1.0")
	resp, err := cli.Do(req)
	if err != nil {
		return value
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return value
	}
	var out struct {
		Status  string `json:"status"`
		Country string `json:"country"`
		Region  string `json:"regionName"`
		City    string `json:"city"`
		ISP     string `json:"isp"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&out); err != nil {
		return value
	}
	if out.Status != "success" {
		return value
	}
	parts := make([]string, 0, 3)
	if out.Country != "" {
		parts = append(parts, out.Country)
	}
	if out.Region != "" && out.Region != out.City {
		parts = append(parts, out.Region)
	}
	if out.City != "" {
		parts = append(parts, out.City)
	}
	if len(parts) == 0 {
		return value
	}
	value = strings.Join(parts, " ")
	solid = true
	return value
}
