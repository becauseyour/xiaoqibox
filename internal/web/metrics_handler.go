package web

import (
	"bytes"
	"crypto/subtle"
	"fmt"
	"net"
	"net/http"
	"strings"

	"github.com/becauseyour/xiaoqibox/internal/metrics"
)

// handleMetrics 输出 Prometheus 文本格式指标。
//
// 访问控制：默认只允许本机与内网来源。指标本身不含用户名或请求内容，但
// 请求量、路径分布、并发与内存读数足以勾勒出站点的规模和流量曲线，公开
// 在公网属于不必要的信息暴露。
//
// 三种放行方式，按优先级：
//  1. XQ_METRICS_PUBLIC=1 完全放开（明确知道自己要公开时）
//  2. XQ_METRICS_TOKEN 非空时，校验 Authorization: Bearer <token>
//  3. 都不配：只放行内网/本机来源
//
// 外部 Prometheus 跨公网抓取时，用 token 或直接走内网/VPN 更稳妥。
func (s *Server) handleMetrics(c *Ctx) {
	if !s.metricsAllowed(c) {
		// 不返回 401 挑明「这里有个端点」，统一按 404 处理。
		c.W.Header().Set("Cache-Control", "no-store")
		http.NotFound(c.W, c.R)
		return
	}

	var buf bytes.Buffer
	if err := metrics.WriteTo(&buf, s.cacheMetricLines()); err != nil {
		http.Error(c.W, "指标渲染失败", http.StatusInternalServerError)
		return
	}
	c.W.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	c.W.Header().Set("Cache-Control", "no-store")
	_, _ = c.W.Write(buf.Bytes())
}

// metricsAllowed 判断本次请求能否读取指标。
func (s *Server) metricsAllowed(c *Ctx) bool {
	if s.cfg.MetricsPublic {
		return true
	}
	if tok := s.cfg.MetricsToken; tok != "" {
		// 用常量时间比较，避免逐字符比较泄露 token 前缀。
		got := strings.TrimPrefix(c.R.Header.Get("Authorization"), "Bearer ")
		if subtle.ConstantTimeCompare([]byte(got), []byte(tok)) == 1 {
			return true
		}
		// 配了 token 但没带对，继续看来源是否内网——内网抓取不必配 token。
	}
	return isLocalOrPrivate(c.R)
}

// isLocalOrPrivate 判断请求来源是不是本机或内网。
//
// 注意这里刻意不看 X-Forwarded-For：那个头任何人都能伪造，用它做访问控制
// 等于没做。反代场景下 TCP 对端是反代自己的地址，若反代在另一个内网网段，
// 需要把那段地址也当作内网（10/8、172.16/12、192.168/16 已覆盖）。
func isLocalOrPrivate(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
}

// cacheMetricLines 汇总各缓存的命中与未命中数。
//
// 命中率是判断缓存是否真的起作用的唯一可靠依据：线上曾经出现过缓存 key
// 里混进每次请求都变的字段，缓存看起来「在跑」，实际命中率恒为 0。
func (s *Server) cacheMetricLines() []string {
	type pair struct {
		name string
		hits int64
		miss int64
	}
	var pairs []pair
	if s.result != nil {
		pairs = append(pairs, pair{"result", s.result.hits.Load(), s.result.misses.Load()})
	}
	if s.detail != nil {
		pairs = append(pairs, pair{"detail", s.detail.hits.Load(), s.detail.misses.Load()})
	}
	// 直播页缓存只有命中计数，未命中等同于「重新渲染」，不必单列。
	pairs = append(pairs, pair{"live_page", s.livePage.hits.Load(), 0})

	lines := []string{
		"# HELP xq_cache_hits_total 缓存命中次数",
		"# TYPE xq_cache_hits_total counter",
	}
	for _, p := range pairs {
		lines = append(lines, fmt.Sprintf("xq_cache_hits_total{cache=%q} %d", p.name, p.hits))
	}
	lines = append(lines,
		"# HELP xq_cache_misses_total 缓存未命中次数",
		"# TYPE xq_cache_misses_total counter",
	)
	for _, p := range pairs {
		if p.name == "live_page" {
			continue
		}
		lines = append(lines, fmt.Sprintf("xq_cache_misses_total{cache=%q} %d", p.name, p.miss))
	}
	return lines
}
