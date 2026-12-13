package web

import (
	"sync"
	"testing"
	"time"
)

// fakeClock 让测试可以精确推进时间，不依赖真实 sleep。
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func TestLimiterAllowsBurstThenBlocks(t *testing.T) {
	l := newLimiter(60, 5)
	for i := 0; i < 5; i++ {
		if !l.allow("1.1.1.1") {
			t.Fatalf("第 %d 次请求应放行", i+1)
		}
	}
	if l.allow("1.1.1.1") {
		t.Fatal("超过突发额度后应被限流")
	}
}

func TestLimiterRefillsOverTime(t *testing.T) {
	clock := newFakeClock()
	l := newLimiter(60, 2) // 每秒补 1 个
	l.now = clock.Now

	// 分开写而不是 || 连起来：短路求值会在第一次失败时跳过第二次调用，
	// 后面的「令牌用尽后应拒绝」就测不到真实状态了。
	for i := 0; i < 2; i++ {
		if !l.allow("ip") {
			t.Fatalf("初始第 %d 次应放行", i+1)
		}
	}
	if l.allow("ip") {
		t.Fatal("令牌用尽后应拒绝")
	}

	clock.Advance(1100 * time.Millisecond)
	if !l.allow("ip") {
		t.Fatal("补充 1 秒后应重新放行一次")
	}
	if l.allow("ip") {
		t.Fatal("只补了 1 个令牌，第二次应仍被拒")
	}
}

func TestLimiterIsolatesKeys(t *testing.T) {
	l := newLimiter(60, 1)
	if !l.allow("a") {
		t.Fatal("a 首次应放行")
	}
	if l.allow("a") {
		t.Fatal("a 第二次应被拒")
	}
	if !l.allow("b") {
		t.Fatal("不同 key 互不影响，b 应放行")
	}
}

func TestLimiterCapsRefillAtBurst(t *testing.T) {
	clock := newFakeClock()
	l := newLimiter(60, 3)
	l.now = clock.Now
	_ = l.allow("x")

	// 放置很久，令牌应停在桶容量而不是无限累积。
	clock.Advance(time.Hour)
	for i := 0; i < 3; i++ {
		if !l.allow("x") {
			t.Fatalf("长时间空闲后应补满 3 个令牌，第 %d 次被拒", i+1)
		}
	}
	if l.allow("x") {
		t.Fatal("补满后不应超过桶容量")
	}
}

func TestLimiterEvictsIdleBuckets(t *testing.T) {
	clock := newFakeClock()
	l := newLimiter(60, 1)
	l.now = clock.Now

	l.allow("old")
	if l.len() != 1 {
		t.Fatalf("应有 1 个桶，得到 %d", l.len())
	}

	clock.Advance(11 * time.Minute)
	// 触发一次淘汰：把 map 填到上限需要太多内存，这里直接调用淘汰逻辑验证行为。
	l.mu.Lock()
	l.evictLocked(clock.Now())
	l.mu.Unlock()

	if l.len() != 0 {
		t.Fatalf("空闲超时的桶应被回收，剩余 %d", l.len())
	}
}

func TestLimiterNormalizesBadParams(t *testing.T) {
	l := newLimiter(0, 0)
	if l.rate <= 0 || l.burst <= 0 {
		t.Fatalf("非法参数应被修正，得到 rate=%v burst=%v", l.rate, l.burst)
	}
}

func TestRateLimitForRoutes(t *testing.T) {
	s := &Server{
		rlUpstream: newLimiter(60, 10),
		rlSub:      newLimiter(240, 60),
	}
	cases := []struct {
		path string
		want *limiter
	}{
		{"/search", s.rlUpstream},
		{"/tvbox/api", s.rlUpstream},
		{"/api/resolve", s.rlUpstream},
		{"/detail", s.rlUpstream},
		{"/playlist.m3u", s.rlSub},
		{"/sub/abc.m3u", s.rlSub},
		{"/live/3.m3u", s.rlSub},
		{"/epg/all.xml", s.rlSub},
		{"/health", nil},
		{"/static/app.css", nil},
		{"/", nil},
		{"/live", nil}, // 直播页本身走缓存，不限流
	}
	for _, c := range cases {
		got := s.rateLimitFor(c.path)
		if got != c.want {
			what := "nil"
			if c.want != nil {
				what = "对应限流器"
			}
			t.Fatalf("rateLimitFor(%q) 应返回 %s", c.path, what)
		}
	}
}

func TestRateLimitForDisabledWhenNil(t *testing.T) {
	s := &Server{} // 未配置限流
	if s.rateLimitFor("/search") != nil {
		t.Fatal("未启用限流时应全部返回 nil")
	}
}
