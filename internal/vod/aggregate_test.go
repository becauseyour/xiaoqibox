package vod

import (
	"context"
	"testing"
	"time"
)

func TestCollectQuickReturnsOnSoftTimeout(t *testing.T) {
	ch := make(chan siteItem, 3)
	// 一个站很快返回，其余两个故意不发
	go func() {
		ch <- siteItem{idx: 0, res: []Result{{Site: "fast", Vod: Vod{Name: "A"}}}}
	}()
	start := time.Now()
	buckets := collect(context.Background(), ch, 3, 120*time.Millisecond)
	elapsed := time.Since(start)
	if elapsed > 600*time.Millisecond {
		t.Fatalf("软超时未生效，耗时 %v", elapsed)
	}
	if len(buckets) != 3 || len(buckets[0]) != 1 || buckets[0][0].Site != "fast" {
		t.Fatalf("结果不正确: %+v", buckets)
	}
}

func TestCollectFullWaitsAll(t *testing.T) {
	ch := make(chan siteItem, 2)
	go func() {
		ch <- siteItem{idx: 0, res: []Result{{Site: "a"}}}
		time.Sleep(60 * time.Millisecond)
		ch <- siteItem{idx: 1, res: []Result{{Site: "b"}}}
	}()
	buckets := collect(context.Background(), ch, 2, 0)
	if len(buckets[0]) != 1 || len(buckets[1]) != 1 {
		t.Fatalf("完整模式应收齐全部站点: %+v", buckets)
	}
}

func TestMergeDedup(t *testing.T) {
	buckets := [][]Result{
		{{Site: "s1", Vod: Vod{Name: "同名", Year: "2024"}}},
		{{Site: "s2", Vod: Vod{Name: "同名", Year: "2024"}}, {Site: "s2", Vod: Vod{Name: "另一部", Year: "2023"}}},
	}
	out := merge(buckets)
	if len(out) != 2 {
		t.Fatalf("去重后应为 2 条，实际 %d: %+v", len(out), out)
	}
	if out[0].Site != "s1" || out[1].Vod.Name != "另一部" {
		t.Fatalf("去重顺序不正确: %+v", out)
	}
}
