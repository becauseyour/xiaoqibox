package metrics

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestObserveCountsRequests(t *testing.T) {
	r := New()
	r.Observe("GET", "/health", 200, 500*time.Microsecond)
	r.Observe("GET", "/health", 200, 600*time.Microsecond)
	r.Observe("POST", "/login", 302, 20*time.Millisecond)

	var buf bytes.Buffer
	if err := r.WriteTo(&buf, nil); err != nil {
		t.Fatalf("渲染失败: %v", err)
	}
	out := buf.String()

	if !strings.Contains(out, `xq_http_requests_total{method="GET",path="/health",status="200"} 2`) {
		t.Fatalf("GET /health 计数不正确:\n%s", out)
	}
	if !strings.Contains(out, `xq_http_requests_total{method="POST",path="/login",status="302"} 1`) {
		t.Fatalf("POST /login 计数不正确:\n%s", out)
	}
}

func TestObserveHistogramBuckets(t *testing.T) {
	r := New()
	r.Observe("GET", "/x", 200, 3*time.Millisecond)   // <= 0.005
	r.Observe("GET", "/x", 200, 200*time.Millisecond) // <= 0.25

	var buf bytes.Buffer
	if err := r.WriteTo(&buf, nil); err != nil {
		t.Fatalf("渲染失败: %v", err)
	}
	out := buf.String()

	// 3ms 与 200ms 都应落在 le=0.25 桶内，共 2 次。
	if !strings.Contains(out, `xq_http_request_duration_seconds_bucket{method="GET",path="/x",le="0.25"} 2`) {
		t.Fatalf("0.25 桶计数不正确:\n%s", out)
	}
	// 只有 3ms 那次落在 le=0.005。
	if !strings.Contains(out, `xq_http_request_duration_seconds_bucket{method="GET",path="/x",le="0.005"} 1`) {
		t.Fatalf("0.005 桶计数不正确:\n%s", out)
	}
	if !strings.Contains(out, `xq_http_request_duration_seconds_count{method="GET",path="/x"} 2`) {
		t.Fatalf("总计数不正确:\n%s", out)
	}
	if !strings.Contains(out, `le="+Inf"} 2`) {
		t.Fatalf("+Inf 桶应为 2:\n%s", out)
	}
}

func TestWriteToIsDeterministic(t *testing.T) {
	r := New()
	r.Observe("GET", "/b", 200, time.Millisecond)
	r.Observe("GET", "/a", 200, time.Millisecond)
	r.Observe("POST", "/a", 500, time.Millisecond)

	// 运行时指标（uptime、goroutine 数）每次都在变，只比对请求计数部分。
	pick := func() []string {
		var buf bytes.Buffer
		_ = r.WriteTo(&buf, nil)
		var out []string
		for _, line := range strings.Split(buf.String(), "\n") {
			if strings.HasPrefix(line, "xq_http_requests_total{") {
				out = append(out, line)
			}
		}
		return out
	}
	first, second := pick(), pick()
	if len(first) != 3 {
		t.Fatalf("应有 3 条请求计数，得到 %d：%v", len(first), first)
	}
	for i := range first {
		if first[i] != second[i] {
			t.Fatalf("第 %d 行两次渲染不一致：%q vs %q", i, first[i], second[i])
		}
	}
	// /a 应排在 /b 之前
	if !strings.Contains(first[0], `path="/a"`) {
		t.Fatalf("路径应按字典序输出，首行为 %q", first[0])
	}
}

func TestWriteToIncludesRuntimeMetrics(t *testing.T) {
	r := New()
	var buf bytes.Buffer
	if err := r.WriteTo(&buf, nil); err != nil {
		t.Fatalf("渲染失败: %v", err)
	}
	out := buf.String()
	for _, want := range []string{
		"go_goroutines ",
		"go_memstats_alloc_bytes ",
		"xq_uptime_seconds ",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("缺少运行时指标 %q:\n%s", want, out)
		}
	}
}

func TestRegisterGaugeReplacesSameName(t *testing.T) {
	RegisterGauge("test_gauge_dup", "第一次", func() float64 { return 1 })
	RegisterGauge("test_gauge_dup", "第二次", func() float64 { return 2 })

	var buf bytes.Buffer
	_ = std.WriteTo(&buf, nil)
	out := buf.String()
	if strings.Count(out, "# TYPE test_gauge_dup gauge") != 1 {
		t.Fatalf("同名 gauge 应只出现一次:\n%s", out)
	}
	if !strings.Contains(out, "test_gauge_dup 2") {
		t.Fatalf("后注册的 gauge 应覆盖前者:\n%s", out)
	}
}

func TestWriteToAppendsExtra(t *testing.T) {
	r := New()
	var buf bytes.Buffer
	if err := r.WriteTo(&buf, []string{"my_custom_metric 42"}); err != nil {
		t.Fatalf("渲染失败: %v", err)
	}
	if !strings.Contains(buf.String(), "my_custom_metric 42") {
		t.Fatalf("额外指标行未输出:\n%s", buf.String())
	}
}

func TestObserveConcurrent(t *testing.T) {
	r := New()
	done := make(chan struct{})
	for i := 0; i < 8; i++ {
		go func() {
			for j := 0; j < 100; j++ {
				r.Observe("GET", "/c", 200, time.Millisecond)
			}
			done <- struct{}{}
		}()
	}
	for i := 0; i < 8; i++ {
		<-done
	}

	var buf bytes.Buffer
	_ = r.WriteTo(&buf, nil)
	if !strings.Contains(buf.String(), `le="+Inf"} 800`) {
		t.Fatal("并发计数应累计到 800")
	}
}
