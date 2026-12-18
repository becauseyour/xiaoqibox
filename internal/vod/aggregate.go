package vod

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"
)

// SiteRef 采集站引用（与存储层解耦）。
type SiteRef struct {
	Name string
	API  string

	// 爬虫站点（Kind=spider）时下面三个字段有值
	Spider *SpiderSite
}

// Result 带来源的影片。
type Result struct {
	Site string `json:"site"`
	Vod  Vod    `json:"vod"`
}

// Aggregator 多站并发聚合。
type Aggregator struct {
	Client *Client

	// 站点健康度计数。见 health.go。
	hmu    sync.Mutex
	health map[string]*siteHealth
}

// NewAggregator 创建聚合器。
func NewAggregator() *Aggregator { return &Aggregator{Client: NewClient()} }

// perSiteTimeout 单个站点的最长等待时间。慢站不能拖累整体。
const perSiteTimeout = 6 * time.Second

// softWait 首个站点返回后，再给其他站点的最多等待时间。
// 这是"用户端提速"的关键：不再傻等最慢的站点，首个结果到达后短暂汇聚即可出页。
const softWait = 1400 * time.Millisecond

type siteItem struct {
	idx  int
	res  []Result
	name string // 站点名，用于记健康度
	err  error  // 出错时有值，供健康度统计留证据
}

// collect 收集各站结果。
// soft>0：拿到首份结果后只再等 soft 时长，随后用已到结果立即返回（用户请求模式）。
// soft==0：等到全部站点返回或 ctx 结束（后台预热模式，结果最全）。
func collect(ctx context.Context, ch <-chan siteItem, n int, soft time.Duration) [][]Result {
	return collectWith(ctx, ch, n, soft, nil)
}

// collectWith 与 collect 相同，但把每个站点的成功/失败记到 onResult。
//
// 健康度统计放在这里而不是各分支自己做：失败分支有 7 处，分散着写迟早
// 漏掉一处，而结果最终都要经过 collect 汇合，这里是最不容易漏的位置。
func collectWith(ctx context.Context, ch <-chan siteItem, n int, soft time.Duration, onResult func(siteItem)) [][]Result {
	buckets := make([][]Result, n)
	if n == 0 {
		return buckets
	}
	got := 0
	// 记一次结果：成功即 err==nil 且没有「中途放弃」的标记。
	report := func(it siteItem) {
		if onResult != nil {
			onResult(it)
		}
	}
	// 先等第一份结果（或一个都没有但上下文结束）
	select {
	case it, ok := <-ch:
		// channel 已关闭说明各站 goroutine 都结束了，没结果就是没结果
		if !ok {
			return buckets
		}
		buckets[it.idx] = it.res
		report(it)
		got++
	case <-ctx.Done():
		return buckets
	}
	// 完整模式：等满
	if soft <= 0 {
		for got < n {
			select {
			case it, ok := <-ch:
				if !ok {
					return buckets
				}
				buckets[it.idx] = it.res
				report(it)
				got++
			case <-ctx.Done():
				return buckets
			}
		}
		return buckets
	}
	// 快速模式：软超时后把已经到达的一并收走，立刻返回
	timer := time.NewTimer(soft)
	defer timer.Stop()
	for got < n {
		select {
		case it, ok := <-ch:
			if !ok {
				return buckets
			}
			buckets[it.idx] = it.res
			report(it)
			got++
		case <-timer.C:
			// 收尾时必须判断 channel 是否已关闭：关闭后的 channel 永远可读
			// （返回零值），裸 for+select 会把零值当成新结果，覆盖已到达的
			// 真实数据，甚至在无结果时空转。
			for got < n {
				select {
				case it, ok := <-ch:
					if !ok {
						return buckets
					}
					buckets[it.idx] = it.res
					report(it)
					got++
				default:
					return buckets
				}
			}
			return buckets
		case <-ctx.Done():
			return buckets
		}
	}
	return buckets
}

// merge 按站点顺序合并去重（先到先得：站点顺序靠前的优先）。
func merge(buckets [][]Result) []Result {
	seen := map[string]bool{}
	var out []Result
	for _, b := range buckets {
		for _, r := range b {
			key := dedupKey(r.Vod)
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, r)
		}
	}
	return out
}

// Search 并发搜索全部站点，按影片名去重。
func (a *Aggregator) Search(ctx context.Context, sites []SiteRef, wd string) []Result {
	return a.search(ctx, sites, wd, softWait)
}

// SearchFull 完整模式搜索（等所有站点），供后台预热缓存使用。
func (a *Aggregator) SearchFull(ctx context.Context, sites []SiteRef, wd string) []Result {
	return a.search(ctx, sites, wd, 0)
}

func (a *Aggregator) search(ctx context.Context, sites []SiteRef, wd string, soft time.Duration) []Result {
	ch := make(chan siteItem, len(sites))
	var wg sync.WaitGroup
	for i, s := range sites {
		wg.Add(1)
		go func(i int, s SiteRef) {
			defer wg.Done()
			ctx2, cancel := context.WithTimeout(ctx, perSiteTimeout)
			defer cancel()
			var list []Vod
			var err error
			if s.Spider != nil {
				// 脚本要起进程，给更宽的时间
				ctx2, cancel2 := context.WithTimeout(ctx, perSiteTimeout+14*time.Second)
				defer cancel2()
				list, err = s.Spider.Search(ctx2, wd, 1)
			} else {
				list, err = a.Client.Search(ctx2, s.API, wd)
			}
			if err != nil {
				ch <- siteItem{idx: i, name: s.Name, err: err}
				return
			}
			out := make([]Result, 0, len(list))
			for _, v := range list {
				out = append(out, Result{Site: s.Name, Vod: v})
			}
			ch <- siteItem{idx: i, name: s.Name, res: out}
		}(i, s)
	}
	go func() { wg.Wait(); close(ch) }()
	return merge(collectWith(ctx, ch, len(sites), soft, a.reporter()))
}

// Home 并发拉取各站首页第一页。
func (a *Aggregator) Home(ctx context.Context, sites []SiteRef, perSite int) []Result {
	return a.home(ctx, sites, perSite, softWait)
}

// HomeFull 完整模式拉取首页（等所有站点），供后台预热缓存使用。
func (a *Aggregator) HomeFull(ctx context.Context, sites []SiteRef, perSite int) []Result {
	return a.home(ctx, sites, perSite, 0)
}

func (a *Aggregator) home(ctx context.Context, sites []SiteRef, perSite int, soft time.Duration) []Result {
	if perSite <= 0 || perSite > 30 {
		perSite = 18
	}
	ch := make(chan siteItem, len(sites))
	var wg sync.WaitGroup
	for i, s := range sites {
		wg.Add(1)
		go func(i int, s SiteRef) {
			defer wg.Done()
			ctx2, cancel := context.WithTimeout(ctx, perSiteTimeout)
			defer cancel()
			var items []Vod
			if s.Spider != nil {
				ctx2, cancel2 := context.WithTimeout(ctx, perSiteTimeout+14*time.Second)
				defer cancel2()
				_, list, err := s.Spider.Home(ctx2, 1)
				if err != nil {
					ch <- siteItem{idx: i, name: s.Name, err: err}
					return
				}
				items = list
			} else {
				pg, err := a.Client.List(ctx2, s.API, "", 1)
				if err != nil || pg == nil {
					if err == nil {
						err = errNilPage
					}
					ch <- siteItem{idx: i, name: s.Name, err: err}
					return
				}
				items = pg.List
			}
			out := make([]Result, 0, perSite)
			for j, v := range items {
				if j >= perSite {
					break
				}
				out = append(out, Result{Site: s.Name, Vod: v})
			}
			ch <- siteItem{idx: i, name: s.Name, res: out}
		}(i, s)
	}
	go func() { wg.Wait(); close(ch) }()
	return merge(collectWith(ctx, ch, len(sites), soft, a.reporter()))
}

// Category 拉取各站某分类的列表。
func (a *Aggregator) Category(ctx context.Context, sites []SiteRef, cat string, page int) []Result {
	return a.category(ctx, sites, cat, page, softWait)
}

// CategoryFull 完整模式拉取分类，供后台预热使用。
func (a *Aggregator) CategoryFull(ctx context.Context, sites []SiteRef, cat string, page int) []Result {
	return a.category(ctx, sites, cat, page, 0)
}

func (a *Aggregator) category(ctx context.Context, sites []SiteRef, cat string, page int, soft time.Duration) []Result {
	ch := make(chan siteItem, len(sites))
	var wg sync.WaitGroup
	for i, s := range sites {
		wg.Add(1)
		go func(i int, s SiteRef) {
			defer wg.Done()
			ctx2, cancel := context.WithTimeout(ctx, perSiteTimeout+3*time.Second)
			defer cancel()
			if s.Spider != nil {
				c2, cancel2 := context.WithTimeout(ctx, perSiteTimeout+14*time.Second)
				defer cancel2()
				classes, list, err := s.Spider.Home(c2, 1)
				if err != nil {
					ch <- siteItem{idx: i, name: s.Name, err: err}
					return
				}
				typeID := pickCategory(classes, cat)
				if typeID != "" {
					if pg, err := s.Spider.Category(c2, typeID, page); err == nil && pg != nil {
						list = pg.List
					}
				}
				out := make([]Result, 0, len(list))
				for _, v := range list {
					out = append(out, Result{Site: s.Name, Vod: v})
				}
				ch <- siteItem{idx: i, name: s.Name, res: out}
				return
			}
			cats, err := a.Client.Categories(ctx2, s.API)
			if err != nil {
				ch <- siteItem{idx: i, name: s.Name, err: err}
				return
			}
			typeID := pickCategory(cats, cat)
			if typeID == "" {
				// 站点正常响应，只是没有这个分类。算成功，但把原因记下来，
				// 免得管理员看到「全部失败」却查不到任何错误。
				ch <- siteItem{idx: i, name: s.Name, err: errNoCategory}
				return
			}
			pg, err := a.Client.List(ctx2, s.API, typeID, page)
			if err != nil || pg == nil {
				if err == nil {
					err = errNilPage
				}
				ch <- siteItem{idx: i, name: s.Name, err: err}
				return
			}
			out := make([]Result, 0, len(pg.List))
			for _, v := range pg.List {
				out = append(out, Result{Site: s.Name, Vod: v})
			}
			ch <- siteItem{idx: i, name: s.Name, res: out}
		}(i, s)
	}
	go func() { wg.Wait(); close(ch) }()
	buckets := collect(ctx, ch, len(sites), soft)
	var out []Result
	for _, b := range buckets {
		out = append(out, b...)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].Vod.Name < out[j].Vod.Name
	})
	return out
}

// CategoryDef 统一大类。
type CategoryDef struct {
	Key   string
	Label string
	KW    []string
}

// Categories 统一分类定义。
var Categories = []CategoryDef{
	{"movie", "电影", []string{"电影", "片"}},
	{"tv", "剧集", []string{"剧"}},
	{"show", "综艺", []string{"综艺", "脱口秀", "真人秀"}},
	{"anime", "动漫", []string{"动漫", "动画", "番"}},
	{"doc", "纪录片", []string{"纪录", "记录"}},
}

// pickCategory 在站点分类里找出最匹配的统一分类 ID。
func pickCategory(cats []Category, key string) string {
	var kws []string
	for _, c := range Categories {
		if c.Key == key {
			kws = c.KW
			break
		}
	}
	if len(kws) == 0 {
		return ""
	}
	best, bestScore := "", 0
	for _, c := range cats {
		nm := c.Name
		score := 0
		for _, kw := range kws {
			if strings.Contains(nm, kw) {
				score += len(kw)
			}
		}
		// 避免“动漫片”被“片”抢到电影分类
		if key == "movie" && strings.Contains(nm, "动漫") {
			score = 0
		}
		if score > bestScore {
			best, bestScore = c.ID, score
		}
	}
	return best
}

func dedupKey(v Vod) string {
	n := strings.TrimSpace(v.Name)
	if n == "" {
		return ""
	}
	n = strings.ReplaceAll(n, " ", "")
	return n + "|" + strings.TrimSpace(v.Year)
}
