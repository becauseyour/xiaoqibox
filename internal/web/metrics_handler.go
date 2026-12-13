package web

import (
	"bytes"
	"fmt"
	"net/http"

	"github.com/becauseyour/xiaoqibox/internal/metrics"
)

// handleMetrics 输出 Prometheus 文本格式指标。
//
// 端点刻意保持匿名可访问：抓取方通常是同一内网里的 Prometheus 或
// Grafana Agent，配一个 token 反而要在两处维护。指标里只有计数、耗时和
// 进程内读数，不含用户名、地址或任何请求内容。如果部署在公网，建议在
// 反向代理层把 /metrics 限制到内网网段。
func (s *Server) handleMetrics(c *Ctx) {
	var buf bytes.Buffer
	if err := metrics.WriteTo(&buf, s.cacheMetricLines()); err != nil {
		http.Error(c.W, "指标渲染失败", http.StatusInternalServerError)
		return
	}
	c.W.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	c.W.Header().Set("Cache-Control", "no-store")
	_, _ = c.W.Write(buf.Bytes())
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
