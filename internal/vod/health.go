package vod

import (
	"errors"
	"sort"
	"time"
)

// siteHealth 单个站点的健康度累计。
//
// 只放内存、不落库：这些数字回答的是「刚才这一小时哪个站不行」，
// 不是审计数据。重启后清零可以接受，反而避免了长期累积的陈旧结论。
type siteHealth struct {
	Name string

	OK       int64 // 成功次数
	Fail     int64 // 失败次数
	LastErr  string
	LastFail time.Time
	LastOK   time.Time

	lastWasFail bool
}

// SuccessRate 成功率；从未请求过时返回 -1，避免被当成 0% 显示。
func (h siteHealth) SuccessRate() float64 {
	total := h.OK + h.Fail
	if total == 0 {
		return -1
	}
	return float64(h.OK) / float64(total) * 100
}

// Health 是导出给 Web 层的快照。
type Health struct {
	Name        string
	OK          int64
	Fail        int64
	LastErr     string
	LastFail    time.Time
	LastOK      time.Time
	SuccessRate float64 // -1 表示还没有数据
	// Stale 表示最近一次请求失败了（最后一次是错，或者从未成功过）。
	Stale bool

	// 下面几个给模板用：html/template 里没有 add，浮点比较也啰嗦，
	// 在 Go 侧算好更省事。
	Total   int64
	RatePct int    // 四舍五入的百分比；无数据时为 -1
	Level   string // ok / warn / bad / none，决定标签颜色
}

// HealthSnapshot 当前所有站点的健康度，按成功率升序（最差的排前面，
// 管理员一眼看到的问题站点在最上面）。
func (a *Aggregator) HealthSnapshot() []Health {
	a.hmu.Lock()
	defer a.hmu.Unlock()
	out := make([]Health, 0, len(a.health))
	for _, h := range a.health {
		rate := h.SuccessRate()
		pct := -1
		level := "none"
		if rate >= 0 {
			pct = int(rate + 0.5)
			switch {
			case rate < 50:
				level = "bad"
			case rate < 90:
				level = "warn"
			default:
				level = "ok"
			}
		}
		out = append(out, Health{
			Name:        h.Name,
			OK:          h.OK,
			Fail:        h.Fail,
			LastErr:     h.LastErr,
			LastFail:    h.LastFail,
			LastOK:      h.LastOK,
			SuccessRate: rate,
			Total:       h.OK + h.Fail,
			RatePct:     pct,
			Level:       level,
			// 用「最后一次是失败」判断，不比较时间先后：同一毫秒内的
			// 成功与失败时间戳可能相等，After 会漏判。
			Stale: rate >= 0 && h.Fail > 0 && h.lastWasFail,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		ri, rj := out[i].SuccessRate, out[j].SuccessRate
		if ri < 0 {
			ri = 101
		}
		if rj < 0 {
			rj = 101
		}
		if ri != rj {
			return ri < rj
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// FailedSites 最近一次聚合里失败的站点名，供页面提示「N 个源无响应」。
type FailedSites struct {
	Failed []string
	Total  int
}

// record 记一次结果。ok 为真时清掉 LastErr，避免成功了还挂着旧错误。
func (a *Aggregator) record(name string, ok bool, err error, at time.Time) {
	a.hmu.Lock()
	defer a.hmu.Unlock()
	if a.health == nil {
		a.health = map[string]*siteHealth{}
	}
	h, found := a.health[name]
	if !found {
		h = &siteHealth{Name: name}
		a.health[name] = h
	}
	if ok {
		h.OK++
		h.LastOK = at
		h.LastErr = ""
		h.lastWasFail = false
		return
	}
	h.Fail++
	h.LastFail = at
	h.lastWasFail = true
	if err != nil {
		msg := err.Error()
		if len(msg) > 200 {
			msg = msg[:200]
		}
		h.LastErr = msg
	} else {
		h.LastErr = "无结果"
	}
}

// resetStats 清空统计，仅测试使用。
func (a *Aggregator) resetStats() {
	a.hmu.Lock()
	defer a.hmu.Unlock()
	a.health = nil
}

// 聚合过程中的几种「非网络错误」原因，让健康度面板上的错误列有可读内容是
// 而不是空白。
var (
	errNilPage    = errors.New("站点返回空数据")
	errNoCategory = errors.New("站点没有该分类")
)

// reporter 返回一个把结果记进健康度的回调。
//
// 判定规则：err 为 nil 且拿到了结果算成功；err 非空算失败。注意「站点正常
// 响应但没有匹配内容」也会走成功路径（res 为空切片），这是对的——用户搜
// 一个冷门词，全站都没结果不代表站点挂了。
func (a *Aggregator) reporter() func(siteItem) {
	return func(it siteItem) {
		if it.name == "" {
			return
		}
		a.record(it.name, it.err == nil, it.err, time.Now())
	}
}

// SeedHealthForTest 供其它包的测试注入健康度数据。
//
// 跨包测试没法直接调用未导出的 record，而 web 层要用真实快照渲染模板，
// 用桩数据会漏掉「排序 / 百分比 / 等级」这些小逻辑。只给测试用。
func (a *Aggregator) SeedHealthForTest(name string, ok bool, err error) {
	a.record(name, ok, err, time.Now())
}

// Degraded 返回最近处于失败状态的站点数与总站点数，供页面顶部提示。
//
// 只看「最近一次结果」而不是历史成功率：用户此刻搜不到东西，原因就是
// 刚刚那几个站没响应，历史成功率再高也没用。
func (a *Aggregator) Degraded() (failed, total int) {
	snap := a.HealthSnapshot()
	for _, h := range snap {
		total++
		if h.Stale {
			failed++
		}
	}
	return failed, total
}
