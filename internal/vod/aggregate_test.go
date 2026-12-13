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

// ctx 取消（用户断开）时应立刻返回，不能等到各站超时。
func TestCollectReturnsOnContextCancel(t *testing.T) {
	ch := make(chan siteItem) // 永远不写入，模拟所有站点卡住
	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan struct{})
	go func() {
		collect(ctx, ch, 3, 0)
		close(done)
	}()

	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("ctx 取消后 collect 应立刻返回")
	}
}

// 空站点列表不应 panic，且返回可用的空桶。
func TestCollectZeroSites(t *testing.T) {
	ch := make(chan siteItem)
	got := collect(context.Background(), ch, 0, 0)
	if got == nil {
		t.Fatal("空输入应返回非 nil 切片")
	}
	if len(got) != 0 {
		t.Fatalf("空输入应返回长度 0，得到 %d", len(got))
	}
}

// 无名的条目要被丢弃，否则列表里会出现点不开的空行。
func TestMergeDropsEmptyName(t *testing.T) {
	out := merge([][]Result{
		{{Site: "a", Vod: Vod{Name: ""}}, {Site: "a", Vod: Vod{Name: "有名字"}}},
	})
	if len(out) != 1 {
		t.Fatalf("无名条目应被丢弃，得到 %d 条：%+v", len(out), out)
	}
	if out[0].Vod.Name != "有名字" {
		t.Fatalf("保留的应是有名字那条，得到 %q", out[0].Vod.Name)
	}
}

func TestMergeNilAndEmpty(t *testing.T) {
	if out := merge(nil); len(out) != 0 {
		t.Fatalf("nil 输入应返回空，得到 %d", len(out))
	}
	if out := merge([][]Result{{}, {}}); len(out) != 0 {
		t.Fatalf("全空桶应返回空，得到 %d", len(out))
	}
}

// 并发跑多轮，配合 -race 抓 collect 的数据竞争。
func TestCollectConcurrentRounds(t *testing.T) {
	for round := 0; round < 20; round++ {
		ch := make(chan siteItem, 4)
		for i := 0; i < 4; i++ {
			go func(i int) {
				ch <- siteItem{idx: i, res: []Result{{Site: "s"}}}
			}(i)
		}
		got := collect(context.Background(), ch, 4, 5*time.Millisecond)
		close(ch)
		if len(got) != 4 {
			t.Fatalf("第 %d 轮桶数量应为 4，得到 %d", round, len(got))
		}
	}
}
