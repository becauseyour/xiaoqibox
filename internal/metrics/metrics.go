// Package metrics 汇总并输出 Prometheus 文本格式的运行指标。
//
// 没有引入 prometheus/client_golang：这里只需要「计数器 + 直方图 + 几个
// 即时读数」，自己实现不到两百行，省下一个依赖树，也避免为一个端点把
// 二进制体积翻上去。输出格式严格遵循 exposition format，Prometheus、
// VictoriaMetrics、Grafana Agent 都能直接抓。
package metrics

import (
	"fmt"
	"io"
	"runtime"
	"sort"
	"sync"
	"time"
)

// 延迟直方图的分桶边界（秒）。覆盖从健康检查的亚毫秒到上游超时的十秒级。
var defaultBuckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}

// Registry 收集 HTTP 层指标。
type Registry struct {
	mu       sync.Mutex
	requests map[reqKey]uint64
	duration map[durKey]*hist
	start    time.Time
}

type reqKey struct {
	method string
	path   string
	status int
}

type durKey struct {
	method string
	path   string
}

type hist struct {
	counts []uint64 // 与 defaultBuckets 一一对应，记录 <= 边界的次数
	count  uint64
	sum    float64
}

// New 创建注册表。
func New() *Registry {
	return &Registry{
		requests: make(map[reqKey]uint64, 64),
		duration: make(map[durKey]*hist, 32),
		start:    time.Now(),
	}
}

// 包级默认实例，供各层直接上报，避免到处传引用。
var std = New()

// Observe 记录一次请求的方法、路径模板、状态码与耗时。
//
// path 必须是模板化之后的（如 /live/{id}.m3u），不能是原始路径：
// 订阅地址带各种 slug 与 ID，直接当标签会让时间序列无限膨胀。
func Observe(method, path string, status int, cost time.Duration) {
	std.Observe(method, path, status, cost)
}

// Observe 记录一次请求。
func (r *Registry) Observe(method, path string, status int, cost time.Duration) {
	sec := cost.Seconds()

	r.mu.Lock()
	defer r.mu.Unlock()

	r.requests[reqKey{method, path, status}]++

	k := durKey{method, path}
	h, ok := r.duration[k]
	if !ok {
		h = &hist{counts: make([]uint64, len(defaultBuckets))}
		r.duration[k] = h
	}
	for i, b := range defaultBuckets {
		if sec <= b {
			h.counts[i]++
		}
	}
	h.count++
	h.sum += sec
}

// gauges 是调用方注册的即时读数，渲染时现取。
var (
	gaugeMu sync.Mutex
	gauges  []gaugeEntry
)

type gaugeEntry struct {
	name string
	help string
	fn   func() float64
}

// RegisterGauge 注册一个即时读数。同名指标会被替换，避免重复 New 时越积越多。
func RegisterGauge(name, help string, fn func() float64) {
	gaugeMu.Lock()
	defer gaugeMu.Unlock()
	for i := range gauges {
		if gauges[i].name == name {
			gauges[i] = gaugeEntry{name, help, fn}
			return
		}
	}
	gauges = append(gauges, gaugeEntry{name, help, fn})
}

// WriteTo 输出全部指标。
//
// extra 是调用方追加的原始指标行（例如缓存命中数），直接拼在末尾，
// 这样各业务模块不必都往这个包里塞结构。
func (r *Registry) WriteTo(w io.Writer, extra []string) error {
	r.mu.Lock()
	reqs := make([]struct {
		k reqKey
		v uint64
	}, 0, len(r.requests))
	for k, v := range r.requests {
		reqs = append(reqs, struct {
			k reqKey
			v uint64
		}{k, v})
	}
	durs := make([]struct {
		k durKey
		h hist
	}, 0, len(r.duration))
	for k, h := range r.duration {
		durs = append(durs, struct {
			k durKey
			h hist
		}{k, *h})
	}
	start := r.start
	r.mu.Unlock()

	// 固定排序，保证同一份数据每次输出一致，便于 diff 与测试。
	sort.Slice(reqs, func(i, j int) bool {
		a, b := reqs[i].k, reqs[j].k
		if a.path != b.path {
			return a.path < b.path
		}
		if a.method != b.method {
			return a.method < b.method
		}
		return a.status < b.status
	})
	sort.Slice(durs, func(i, j int) bool {
		a, b := durs[i].k, durs[j].k
		if a.path != b.path {
			return a.path < b.path
		}
		return a.method < b.method
	})

	if err := writeHeader(w, "xq_http_requests_total", "counter", "各接口请求总数"); err != nil {
		return err
	}
	for _, e := range reqs {
		if _, err := fmt.Fprintf(w, "xq_http_requests_total{method=%q,path=%q,status=\"%d\"} %d\n",
			e.k.method, e.k.path, e.k.status, e.v); err != nil {
			return err
		}
	}

	if err := writeHeader(w, "xq_http_request_duration_seconds", "histogram", "请求耗时分布"); err != nil {
		return err
	}
	for _, e := range durs {
		for i, b := range defaultBuckets {
			if _, err := fmt.Fprintf(w,
				"xq_http_request_duration_seconds_bucket{method=%q,path=%q,le=\"%g\"} %d\n",
				e.k.method, e.k.path, b, e.h.counts[i]); err != nil {
				return err
			}
		}
		if _, err := fmt.Fprintf(w,
			"xq_http_request_duration_seconds_bucket{method=%q,path=%q,le=\"+Inf\"} %d\n",
			e.k.method, e.k.path, e.h.count); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w,
			"xq_http_request_duration_seconds_sum{method=%q,path=%q} %g\n",
			e.k.method, e.k.path, e.h.sum); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w,
			"xq_http_request_duration_seconds_count{method=%q,path=%q} %d\n",
			e.k.method, e.k.path, e.h.count); err != nil {
			return err
		}
	}

	// 运行时读数：排查内存与 goroutine 泄漏时最直接的入口。
	if err := writeHeader(w, "go_goroutines", "gauge", "当前 goroutine 数"); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "go_goroutines %d\n", runtime.NumGoroutine()); err != nil {
		return err
	}

	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	for _, g := range []struct {
		name string
		val  uint64
	}{
		{"go_memstats_alloc_bytes", ms.Alloc},
		{"go_memstats_sys_bytes", ms.Sys},
		{"go_memstats_heap_objects", ms.HeapObjects},
	} {
		if err := writeHeader(w, g.name, "gauge", ""); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "%s %d\n", g.name, g.val); err != nil {
			return err
		}
	}

	if err := writeHeader(w, "xq_uptime_seconds", "gauge", "进程已运行秒数"); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "xq_uptime_seconds %g\n", time.Since(start).Seconds()); err != nil {
		return err
	}

	gaugeMu.Lock()
	entries := append([]gaugeEntry(nil), gauges...)
	gaugeMu.Unlock()
	for _, g := range entries {
		if err := writeHeader(w, g.name, "gauge", g.help); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "%s %g\n", g.name, g.fn()); err != nil {
			return err
		}
	}

	for _, line := range extra {
		if _, err := io.WriteString(w, line+"\n"); err != nil {
			return err
		}
	}
	return nil
}

// WriteTo 输出默认实例的指标。
func WriteTo(w io.Writer, extra []string) error { return std.WriteTo(w, extra) }

func writeHeader(w io.Writer, name, typ, help string) error {
	if help != "" {
		if _, err := fmt.Fprintf(w, "# HELP %s %s\n", name, help); err != nil {
			return err
		}
	}
	_, err := fmt.Fprintf(w, "# TYPE %s %s\n", name, typ)
	return err
}
