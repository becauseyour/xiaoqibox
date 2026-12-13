package web

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/becauseyour/xiaoqibox/internal/vod"
)

func sampleVod(name string) *vod.Vod {
	return &vod.Vod{
		ID:   "1",
		Name: name,
		Lines: []vod.Line{
			{Name: "线路1", Episodes: []vod.Episode{{Name: "第1集", URL: "http://a/1.m3u8"}}},
		},
	}
}

func TestDetailCacheHitsOnce(t *testing.T) {
	c := newDetailCache()
	var n int32
	fn := func() (*vod.Vod, error) {
		atomic.AddInt32(&n, 1)
		return sampleVod("x"), nil
	}
	for i := 0; i < 5; i++ {
		v, err := c.load("s|1", fn)
		if err != nil || v == nil || v.Name != "x" {
			t.Fatalf("第 %d 次读取失败: %v %v", i, v, err)
		}
	}
	if got := atomic.LoadInt32(&n); got != 1 {
		t.Fatalf("fn 应只被调用 1 次，实际 %d 次", got)
	}
}

// 并发首次访问只能有一个请求打到上游，其余等待复用。
func TestDetailCacheSingleflight(t *testing.T) {
	c := newDetailCache()
	var n int32
	fn := func() (*vod.Vod, error) {
		atomic.AddInt32(&n, 1)
		time.Sleep(50 * time.Millisecond)
		return sampleVod("hot"), nil
	}
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, err := c.load("s|9", fn)
			if err != nil || v == nil {
				t.Errorf("并发读取失败: %v", err)
			}
		}()
	}
	wg.Wait()
	if got := atomic.LoadInt32(&n); got != 1 {
		t.Fatalf("同一 key 的并发请求应只回源 1 次，实际 %d 次", got)
	}
}

// 返回给调用方的是副本，调用方改动不能污染缓存。
func TestDetailCacheReturnsCopy(t *testing.T) {
	c := newDetailCache()
	fn := func() (*vod.Vod, error) { return sampleVod("orig"), nil }

	v1, _ := c.load("s|2", fn)
	v1.Name = "mutated"
	v1.Lines[0].Name = "hacked"
	v1.Lines[0].Episodes[0].URL = "http://evil/x.m3u8"

	v2, _ := c.load("s|2", fn)
	if v2.Name != "orig" || v2.Lines[0].Name != "线路1" || v2.Lines[0].Episodes[0].URL != "http://a/1.m3u8" {
		t.Fatalf("缓存被调用方改动污染: %+v", v2)
	}
}

// 出错不缓存，下一次仍会重试。
func TestDetailCacheDoesNotCacheError(t *testing.T) {
	c := newDetailCache()
	var n int32
	fn := func() (*vod.Vod, error) {
		if atomic.AddInt32(&n, 1) == 1 {
			return nil, errors.New("上游 502")
		}
		return sampleVod("ok"), nil
	}
	if _, err := c.load("s|3", fn); err == nil {
		t.Fatal("第一次应当返回错误")
	}
	v, err := c.load("s|3", fn)
	if err != nil || v == nil || v.Name != "ok" {
		t.Fatalf("失败结果不应被缓存，第二次应重试成功: %v %v", v, err)
	}
	if got := atomic.LoadInt32(&n); got != 2 {
		t.Fatalf("fn 应调用 2 次，实际 %d", got)
	}
}

// fn panic 时同 key 的等待者不能永久挂住。
func TestDetailCachePanicDoesNotHangWaiters(t *testing.T) {
	c := newDetailCache()

	// 第一个请求进入 fn 后 panic
	go func() {
		defer func() { _ = recover() }()
		_, _ = c.load("s|4", func() (*vod.Vod, error) {
			time.Sleep(50 * time.Millisecond)
			panic("boom")
		})
	}()
	// 等它真正进到 fn 里（此时 calls 里已经有这个 key）
	time.Sleep(10 * time.Millisecond)

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = c.load("s|4", func() (*vod.Vod, error) { return sampleVod("y"), nil })
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("fn panic 后同 key 的等待者被卡死")
	}
	if _, ok := c.calls["s|4"]; ok {
		t.Fatal("panic 后 calls 里的 key 应该被清理")
	}
}
