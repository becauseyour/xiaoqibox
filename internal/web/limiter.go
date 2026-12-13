package web

import (
	"sync"
	"time"
)

// limiter 是一个按 key（这里是客户端 IP）分桶的令牌桶限流器。
//
// 用来挡住单个客户端对上游压力敏感接口的连续猛刷：/search、/tvbox/api、
// /api/resolve 每一次都会打到资源站，苹果CMS 站普遍对单 IP 限流甚至封禁，
// 一个用户写个循环就能把全站拖垮。订阅类接口给更宽的额度，因为播放器
// 会周期性地重新拉取列表。
//
// 选令牌桶而不是固定窗口计数：固定窗口在窗口边界会出现双倍突发，
// 令牌桶的速率是平滑的，客户端体验也更稳定。
type limiter struct {
	mu      sync.Mutex
	buckets map[string]*bucket
	rate    float64 // 每秒补充的令牌数
	burst   float64 // 桶容量，也就是允许的瞬时突发
	now     func() time.Time
}

type bucket struct {
	tokens float64
	last   time.Time
}

// 桶数量上限。超过就清理一轮久未活动的桶，避免被海量伪造源 IP 撑爆内存。
const limiterMaxBuckets = 20000

// bucketIdle 超过这个时长没有访问的桶可以回收。
const bucketIdle = 10 * time.Minute

// newLimiter 按「每分钟允许次数」和「瞬时突发」构造限流器。
func newLimiter(perMinute int, burst int) *limiter {
	if perMinute <= 0 {
		perMinute = 60
	}
	if burst <= 0 {
		burst = perMinute / 4
		if burst < 1 {
			burst = 1
		}
	}
	return &limiter{
		buckets: make(map[string]*bucket),
		rate:    float64(perMinute) / 60.0,
		burst:   float64(burst),
		now:     time.Now,
	}
}

// allow 消耗一个令牌并返回是否放行。
func (l *limiter) allow(key string) bool {
	now := l.now()

	l.mu.Lock()
	defer l.mu.Unlock()

	b, ok := l.buckets[key]
	if !ok {
		if len(l.buckets) >= limiterMaxBuckets {
			l.evictLocked(now)
		}
		// 新客户端给满桶，避免首次访问就被误伤。
		b = &bucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	} else {
		elapsed := now.Sub(b.last).Seconds()
		if elapsed > 0 {
			b.tokens += elapsed * l.rate
			if b.tokens > l.burst {
				b.tokens = l.burst
			}
			b.last = now
		}
	}

	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// evictLocked 回收久未活动的桶。调用方必须已持有锁。
func (l *limiter) evictLocked(now time.Time) {
	for k, b := range l.buckets {
		if now.Sub(b.last) > bucketIdle {
			delete(l.buckets, k)
		}
	}
	// 极端情况下（短时间内涌入大量不同 IP）仍超限，就整体清空重来。
	// 宁可短暂放宽，也不要让内存无上界增长。
	if len(l.buckets) >= limiterMaxBuckets {
		l.buckets = make(map[string]*bucket, 64)
	}
}

// len 返回当前活跃桶数量，仅供测试与自检使用。
func (l *limiter) len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.buckets)
}
