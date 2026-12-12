package web

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/becauseyour/xiaoqibox/internal/vod"
)

func TestResultCacheHit(t *testing.T) {
	c := newResultCache()
	var calls int32
	fn := func() []vod.Result {
		atomic.AddInt32(&calls, 1)
		return []vod.Result{{Site: "s"}}
	}
	first := c.load("k", time.Minute, fn)
	second := c.load("k", time.Minute, fn)
	if len(first) != 1 || len(second) != 1 {
		t.Fatal("缓存结果不正确")
	}
	if atomic.LoadInt32(&calls) != 1 {
		t.Fatalf("第二次应命中缓存，实际调用 %d 次", calls)
	}
}

func TestResultCacheSingleflight(t *testing.T) {
	c := newResultCache()
	var calls int32
	fn := func() []vod.Result {
		atomic.AddInt32(&calls, 1)
		time.Sleep(80 * time.Millisecond)
		return []vod.Result{{Site: "s"}}
	}
	const n = 8
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.load("same", time.Minute, fn)
		}()
	}
	wg.Wait()
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("并发相同 key 只应聚合一次，实际 %d 次", got)
	}
}

func TestResultCacheExpiry(t *testing.T) {
	c := newResultCache()
	c.set("k", []vod.Result{{Site: "old"}}, 20*time.Millisecond)
	time.Sleep(40 * time.Millisecond)
	if _, ok := c.get("k"); ok {
		t.Fatal("过期缓存应失效")
	}
}
