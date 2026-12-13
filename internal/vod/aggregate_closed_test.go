package vod

import (
	"context"
	"testing"
	"time"
)

// 回归用例：某个站点 goroutine 异常退出、没往 channel 里发结果时，channel
// 会提前关闭。旧实现把关闭后通道返回的零值当成有效结果，`buckets[0] = nil`
// 会直接覆盖掉已经到达的真实结果，页面上表现为「明明有站返回了，列表却是空的」。
func TestCollectKeepsResultsWhenChannelClosesEarly(t *testing.T) {
	ch := make(chan siteItem, 3)
	// 三个站只回了一个，剩下两个「没发消息就退了」
	ch <- siteItem{idx: 0, res: []Result{{Site: "only"}}}
	close(ch)

	done := make(chan [][]Result, 1)
	go func() { done <- collect(context.Background(), ch, 3, 40*time.Millisecond) }()

	select {
	case buckets := <-done:
		if len(buckets) != 3 {
			t.Fatalf("桶数量应为 3，实际 %d", len(buckets))
		}
		if len(buckets[0]) != 1 || buckets[0][0].Site != "only" {
			t.Fatalf("已到达的结果被提前关闭的通道覆盖了: %+v", buckets)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("channel 已关闭时 collect 没有返回")
	}
}

// 完整模式同样不能因通道提前关闭而卡住等 got 追上 n。
func TestCollectFullReturnsWhenChannelClosed(t *testing.T) {
	ch := make(chan siteItem, 2)
	ch <- siteItem{idx: 1, res: []Result{{Site: "b"}}}
	close(ch)

	done := make(chan [][]Result, 1)
	go func() { done <- collect(context.Background(), ch, 2, 0) }()

	select {
	case buckets := <-done:
		if len(buckets) != 2 || len(buckets[1]) != 1 {
			t.Fatalf("结果不正确: %+v", buckets)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("channel 已关闭时完整模式没有返回")
	}
}
