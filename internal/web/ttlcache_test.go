package web

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

// 回归用例：tvboxCache 是进程级全局缓存，handleTVBoxAPI 由多个请求 goroutine
// 并发执行。以前裸 map 直接读写，客户端同时拉几集详情就会触发 runtime 的
// "concurrent map read and map write"（不可 recover，进程直接退出）。
func TestTTLCacheConcurrentAccess(t *testing.T) {
	c := &ttlCache{m: map[string]ttlItem{}}

	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 300; j++ {
				k := fmt.Sprintf("tvbox|site|%d", (i+j)%8)
				c.set(k, "url", time.Minute)
				c.get(k)
			}
		}(i)
	}
	wg.Wait()

	if _, ok := c.get("tvbox|site|0"); !ok {
		t.Fatal("写入的缓存项应当能读到")
	}
}

// 表满时重置仍然要能正常存取，且不丢并发安全。
func TestTTLCacheResetUnderPressure(t *testing.T) {
	c := &ttlCache{m: map[string]ttlItem{}}
	for i := 0; i < 2100; i++ {
		c.set(fmt.Sprintf("k%d", i), "v", time.Minute)
	}
	c.set("after", "ok", time.Minute)
	if v, ok := c.get("after"); !ok || v != "ok" {
		t.Fatalf("重置后写入失败: %q %v", v, ok)
	}
}
