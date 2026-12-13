package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/becauseyour/xiaoqibox/internal/vod"
)

// resultCache 缓存首页 / 搜索 / 分类的聚合结果。
// 聚合本身是并发的，但每次刷新都重打所有站点仍很慢；缓存让绝大多数访问秒开。
type resultCache struct {
	mu       sync.Mutex
	items    map[string]cacheItem
	inFlight map[string]*cacheCall

	// 命中统计，供 /metrics 观察缓存是否真的生效。
	hits   atomic.Int64
	misses atomic.Int64
}

type cacheItem struct {
	val []vod.Result
	exp time.Time
}

type cacheCall struct {
	done chan struct{}
	val  []vod.Result
}

func newResultCache() *resultCache {
	return &resultCache{
		items:    map[string]cacheItem{},
		inFlight: map[string]*cacheCall{},
	}
}

func (c *resultCache) get(key string) ([]vod.Result, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	it, ok := c.items[key]
	if !ok || time.Now().After(it.exp) {
		delete(c.items, key)
		return nil, false
	}
	return it.val, true
}

func (c *resultCache) set(key string, val []vod.Result, ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.items) > 500 {
		now := time.Now()
		for k, v := range c.items {
			if now.After(v.exp) {
				delete(c.items, k)
			}
		}
	}
	c.items[key] = cacheItem{val: val, exp: time.Now().Add(ttl)}
}

// load 命中缓存直接返回；未命中时同一 key 只让一个请求去聚合，其余等待复用结果。
func (c *resultCache) load(key string, ttl time.Duration, fn func() []vod.Result) []vod.Result {
	if v, ok := c.get(key); ok {
		c.hits.Add(1)
		return v
	}
	c.misses.Add(1)
	c.mu.Lock()
	if call, ok := c.inFlight[key]; ok {
		c.mu.Unlock()
		<-call.done
		return call.val
	}
	call := &cacheCall{done: make(chan struct{})}
	c.inFlight[key] = call
	c.mu.Unlock()

	// 用 defer 收尾：fn 里万一把 panic 抛出来，等待同一个 key 的请求
	// 不能永久挂在 <-call.done 上（那等于整批请求一起卡死）。
	var (
		val []vod.Result
		ok  bool
	)
	defer func() {
		if ok {
			c.set(key, val, ttl)
		}
		c.mu.Lock()
		call.val = val
		delete(c.inFlight, key)
		close(call.done)
		c.mu.Unlock()
	}()

	val = fn()
	ok = true
	return val
}

// siteFingerprint 用启用站点的标识生成指纹；站点增删改后缓存 key 自动变化，无需手动失效。
func (s *Server) siteFingerprint() string {
	list, err := s.st.ListSites(true)
	if err != nil {
		return "unknown"
	}
	h := sha256.New()
	for _, x := range list {
		fmt.Fprintf(h, "%d:%s:%s:%s;", x.ID, x.API, x.Kind, x.Lang)
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// StartCacheWarmer 启动后台预热：定时用"完整模式"拉取全部站点，提前填好缓存。
// 用户访问时基本都能命中，几乎感觉不到站点的网络延迟。
func (s *Server) StartCacheWarmer(ctx context.Context) {
	go func() {
		s.warmOnce(ctx)
		ticker := time.NewTicker(50 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.warmOnce(ctx)
			}
		}
	}()
}

func (s *Server) warmOnce(ctx context.Context) {
	fp := s.siteFingerprint()
	sites := s.siteRefs()
	if len(sites) == 0 {
		return
	}
	// 首页
	{
		c, cancel := context.WithTimeout(ctx, 35*time.Second)
		items := s.vods.HomeFull(c, sites, 20)
		cancel()
		s.result.set("home|"+fp, items, 100*time.Second)
	}
	// 分类并发预热，避免逐个等待
	var wg sync.WaitGroup
	for _, cat := range vod.Categories {
		wg.Add(1)
		go func(key string) {
			defer wg.Done()
			c, cancel := context.WithTimeout(ctx, 35*time.Second)
			defer cancel()
			items := s.vods.CategoryFull(c, sites, key, 1)
			s.result.set("cat|"+fp+"|"+key+"|1", items, 100*time.Second)
		}(cat.Key)
	}
	wg.Wait()
}
