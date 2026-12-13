package web

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/becauseyour/xiaoqibox/internal/vod"
)

// detailCache 详情页 / 播放页的上游响应短缓存。
//
// 详情页是典型热点：一部热剧开播时大量用户几乎同时点进来，而苹果CMS
// 资源站普遍对单 IP 有 QPS 限制。逐个透传等于把用户量直接放大成上游
// 请求量，轻则整页变慢，重则被源站限流、封 IP，所有人都打不开。
//
// 缓存 60 秒，且同一个 key 只放一个请求出去（其余等待复用结果），
// 足以吃掉这种脉冲。资源站的详情在分钟级内基本不会变，TTL 足够安全。
const detailTTL = 60 * time.Second

// detailCacheMax 限制条目数，避免长期运行时无限增长。
const detailCacheMax = 800

type detailCache struct {
	mu    sync.Mutex
	items map[string]detailItem
	calls map[string]*detailCall

	// 命中统计，供 /metrics 判断缓存是否真的挡住上游脉冲。
	hits   atomic.Int64
	misses atomic.Int64
}

type detailItem struct {
	v  *vod.Vod
	at time.Time
}

type detailCall struct {
	done chan struct{}
	v    *vod.Vod
	err  error
}

func newDetailCache() *detailCache {
	return &detailCache{
		items: map[string]detailItem{},
		calls: map[string]*detailCall{},
	}
}

// load 命中缓存直接返回；未命中时同 key 只让一个请求打到上游。
func (c *detailCache) load(key string, fn func() (*vod.Vod, error)) (*vod.Vod, error) {
	c.mu.Lock()
	if it, ok := c.items[key]; ok && time.Since(it.at) < detailTTL {
		v := it.v
		c.mu.Unlock()
		c.hits.Add(1)
		return cloneVod(v), nil
	}
	c.misses.Add(1)
	if call, ok := c.calls[key]; ok {
		c.mu.Unlock()
		<-call.done
		if call.err != nil {
			return nil, call.err
		}
		return cloneVod(call.v), nil
	}
	call := &detailCall{done: make(chan struct{})}
	c.calls[key] = call
	c.mu.Unlock()

	var (
		v   *vod.Vod
		err error
	)
	// 用 defer 收尾：即使 fn 里 panic，等待者也不会永久挂在 <-call.done 上。
	defer func() {
		c.mu.Lock()
		if err == nil && v != nil {
			if len(c.items) >= detailCacheMax {
				now := time.Now()
				for k, it := range c.items {
					if now.Sub(it.at) >= detailTTL {
						delete(c.items, k)
					}
				}
				// 全是新条目时仍然超限，直接清空重来，保证内存有上界。
				if len(c.items) >= detailCacheMax {
					c.items = map[string]detailItem{}
				}
			}
			c.items[key] = detailItem{v: v, at: time.Now()}
		}
		call.v, call.err = v, err
		delete(c.calls, key)
		close(call.done)
		c.mu.Unlock()
	}()

	v, err = fn()
	if err != nil {
		return nil, err
	}
	return cloneVod(v), nil
}

// cloneVod 深拷贝一份再交给调用方。
// 缓存里的同一份数据会被多个请求共享，调用方万一改了线路/剧集就会串数据。
func cloneVod(v *vod.Vod) *vod.Vod {
	if v == nil {
		return nil
	}
	out := *v
	if len(v.Lines) > 0 {
		out.Lines = make([]vod.Line, len(v.Lines))
		for i, l := range v.Lines {
			out.Lines[i] = vod.Line{Name: l.Name}
			if len(l.Episodes) > 0 {
				eps := make([]vod.Episode, len(l.Episodes))
				copy(eps, l.Episodes)
				out.Lines[i].Episodes = eps
			}
		}
	}
	return &out
}
