package vod

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestRecordTracksSuccessAndFailure(t *testing.T) {
	a := NewAggregator()
	a.resetStats()
	now := time.Now()

	a.record("甲站", true, nil, now)
	a.record("甲站", true, nil, now)
	a.record("甲站", false, errors.New("502 bad gateway"), now)

	snap := a.HealthSnapshot()
	if len(snap) != 1 {
		t.Fatalf("应有 1 个站点，得到 %d", len(snap))
	}
	h := snap[0]
	if h.OK != 2 || h.Fail != 1 {
		t.Fatalf("应 2 成 1 败，得到 ok=%d fail=%d", h.OK, h.Fail)
	}
	if got := h.SuccessRate; got < 66 || got > 67 {
		t.Fatalf("成功率应约 66.7%%，得到 %v", got)
	}
	if h.LastErr != "502 bad gateway" {
		t.Fatalf("应记下错误原文，得到 %q", h.LastErr)
	}
	if !h.Stale {
		t.Fatal("最后一次失败，应标记为 Stale")
	}
}

func TestRecordClearsErrorOnSuccess(t *testing.T) {
	a := NewAggregator()
	a.resetStats()
	now := time.Now()

	a.record("乙站", false, errors.New("连接超时"), now)
	a.record("乙站", true, nil, now.Add(time.Second))

	h := a.HealthSnapshot()[0]
	if h.LastErr != "" {
		t.Fatalf("成功后应清空错误，得到 %q", h.LastErr)
	}
	if h.Stale {
		t.Fatal("最后一次成功，不应标记 Stale")
	}
}

// 从没请求过的站点成功率返回 -1，页面据此显示「暂无数据」而不是 0%。
func TestSuccessRateUnknownIsNegative(t *testing.T) {
	var h siteHealth
	if got := h.SuccessRate(); got != -1 {
		t.Fatalf("无数据时应返回 -1，得到 %v", got)
	}
}

// 快照按成功率升序，最差的排最前面；无数据的排最后。
func TestHealthSnapshotSortsWorstFirst(t *testing.T) {
	a := NewAggregator()
	a.resetStats()
	now := time.Now()

	a.record("好站", true, nil, now)
	a.record("好站", true, nil, now)
	a.record("坏站", false, errors.New("x"), now)
	a.record("坏站", false, errors.New("x"), now)
	a.record("中等站", true, nil, now)
	a.record("中等站", false, errors.New("x"), now)

	snap := a.HealthSnapshot()
	if len(snap) != 3 {
		t.Fatalf("应有 3 个站点，得到 %d", len(snap))
	}
	if snap[0].Name != "坏站" {
		t.Fatalf("最差的应排第一，得到 %s", snap[0].Name)
	}
	if snap[2].Name != "好站" {
		t.Fatalf("最好的应排最后，得到 %s", snap[2].Name)
	}
}

// 错误消息过长要截断，避免把整页 HTML 塞进日志和页面。
func TestRecordTruncatesLongError(t *testing.T) {
	a := NewAggregator()
	a.resetStats()
	long := make([]byte, 500)
	for i := range long {
		long[i] = 'x'
	}
	a.record("丙站", false, errors.New(string(long)), time.Now())
	if got := len(a.HealthSnapshot()[0].LastErr); got > 200 {
		t.Fatalf("错误应截断到 200 字节以内，实际 %d", got)
	}
}

// 并发记录不能丢计数。配合 -race 也能抓数据竞争。
func TestRecordConcurrent(t *testing.T) {
	a := NewAggregator()
	a.resetStats()
	const n = 100
	done := make(chan struct{})
	for i := 0; i < 8; i++ {
		go func() {
			for j := 0; j < n; j++ {
				a.record("并发站", true, nil, time.Now())
			}
			done <- struct{}{}
		}()
	}
	for i := 0; i < 8; i++ {
		<-done
	}
	h := a.HealthSnapshot()[0]
	if h.OK != 8*n {
		t.Fatalf("应记录 %d 次成功，得到 %d", 8*n, h.OK)
	}
}

// 通过真实聚合路径验证：站点返回错误时报到健康度里。
func TestAggregatorRecordsFailureViaCollect(t *testing.T) {
	a := NewAggregator()
	a.resetStats()

	ch := make(chan siteItem, 2)
	ch <- siteItem{idx: 0, name: "成功站", res: []Result{{Site: "成功站", Vod: Vod{Name: "某片"}}}}
	ch <- siteItem{idx: 1, name: "失败站", err: errors.New("dial tcp: timeout")}
	close(ch)

	collectWith(context.Background(), ch, 2, 0, a.reporter())

	snap := a.HealthSnapshot()
	if len(snap) != 2 {
		t.Fatalf("应记下 2 个站点，得到 %d", len(snap))
	}
	// 失败站成功率 0%，排第一
	if snap[0].Name != "失败站" || snap[0].OK != 0 || snap[0].Fail != 1 {
		t.Fatalf("失败站统计不对: %+v", snap[0])
	}
	if snap[1].Name != "成功站" || snap[1].OK != 1 {
		t.Fatalf("成功站统计不对: %+v", snap[1])
	}
	// 成功站即使没有任何结果内容，也不该被判失败
	if snap[1].Fail != 0 {
		t.Fatalf("有响应但无结果的站点不应记为失败: %+v", snap[1])
	}
}

// 用真实聚合路径验证：成功的站点也要记进健康度。
//
// 这条守住一个具体的 bug：siteItem 的成功分支曾经没带 name，reporter 收到
// 空名字直接跳过，结果只有失败被记录，成功率永远是 0%，页面把所有正常站
// 都显示成「异常」。只测 record() 抓不到，必须走完整的 search() -> collect
// -> reporter 链路。
func TestSearchRecordsSuccessHealth(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":1,"msg":"ok","list":[{"vod_id":1,"vod_name":"测试影片","vod_year":"2024"}]}`))
	}))
	defer srv.Close()

	a := NewAggregator()
	a.resetStats()
	sites := []SiteRef{{Name: "好站", API: srv.URL}}

	got := a.Search(context.Background(), sites, "测试")
	if len(got) != 1 {
		t.Fatalf("应搜到 1 条，得到 %d", len(got))
	}

	snap := a.HealthSnapshot()
	if len(snap) != 1 {
		t.Fatalf("应有 1 个站点的健康记录，得到 %d", len(snap))
	}
	if snap[0].Name != "好站" || snap[0].OK != 1 || snap[0].Fail != 0 {
		t.Fatalf("成功应记到站点名下：%+v", snap[0])
	}
	if snap[0].SuccessRate != 100 {
		t.Fatalf("成功率应为 100%%，得到 %v", snap[0].SuccessRate)
	}
	if snap[0].Stale {
		t.Fatal("成功的站点不应标记为异常")
	}
}

// 一次成功一次失败，成功率应记为 50%，而不是只看到失败。
func TestSearchRecordsMixedHealth(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"code":1,"list":[{"vod_id":1,"vod_name":"片"}]}`))
	}))
	defer ok.Close()
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer bad.Close()

	a := NewAggregator()
	a.resetStats()
	sites := []SiteRef{{Name: "正常站", API: ok.URL}, {Name: "故障站", API: bad.URL}}
	a.Search(context.Background(), sites, "片")

	snap := a.HealthSnapshot()
	if len(snap) != 2 {
		t.Fatalf("应有 2 个站点记录，得到 %d", len(snap))
	}
	// 故障站成功率 0 排最前
	if snap[0].Name != "故障站" || snap[0].OK != 0 || snap[0].Fail != 1 {
		t.Fatalf("故障站统计不对：%+v", snap[0])
	}
	if snap[1].Name != "正常站" || snap[1].OK != 1 || snap[1].Fail != 0 {
		t.Fatalf("正常站统计不对：%+v", snap[1])
	}
}
