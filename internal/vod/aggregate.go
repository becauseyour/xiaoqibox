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
}

// NewAggregator 创建聚合器。
func NewAggregator() *Aggregator { return &Aggregator{Client: NewClient()} }

// perSiteTimeout 单个站点的最长等待时间。慢站不能拖累整体。
const perSiteTimeout = 6 * time.Second

type siteItem struct {
	idx int
	res []Result
}

// collect 收集所有站点结果；ctx 到期时返回已经拿到的部分，不等慢站。
func collect(ctx context.Context, ch <-chan siteItem, n int) [][]Result {
	buckets := make([][]Result, n)
	got := 0
	for got < n {
		select {
		case it := <-ch:
			buckets[it.idx] = it.res
			got++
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
				ch <- siteItem{idx: i}
				return
			}
			out := make([]Result, 0, len(list))
			for _, v := range list {
				out = append(out, Result{Site: s.Name, Vod: v})
			}
			ch <- siteItem{idx: i, res: out}
		}(i, s)
	}
	go func() { wg.Wait(); close(ch) }()
	return merge(collect(ctx, ch, len(sites)))
}

// Home 并发拉取各站首页第一页。
func (a *Aggregator) Home(ctx context.Context, sites []SiteRef, perSite int) []Result {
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
					ch <- siteItem{idx: i}
					return
				}
				items = list
			} else {
				pg, err := a.Client.List(ctx2, s.API, "", 1)
				if err != nil || pg == nil {
					ch <- siteItem{idx: i}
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
			ch <- siteItem{idx: i, res: out}
		}(i, s)
	}
	go func() { wg.Wait(); close(ch) }()
	return merge(collect(ctx, ch, len(sites)))
}

// Category 拉取各站某分类的列表。
func (a *Aggregator) Category(ctx context.Context, sites []SiteRef, cat string, page int) []Result {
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
					ch <- siteItem{idx: i}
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
				ch <- siteItem{idx: i, res: out}
				return
			}
			cats, err := a.Client.Categories(ctx2, s.API)
			if err != nil {
				ch <- siteItem{idx: i}
				return
			}
			typeID := pickCategory(cats, cat)
			if typeID == "" {
				ch <- siteItem{idx: i}
				return
			}
			pg, err := a.Client.List(ctx2, s.API, typeID, page)
			if err != nil || pg == nil {
				ch <- siteItem{idx: i}
				return
			}
			out := make([]Result, 0, len(pg.List))
			for _, v := range pg.List {
				out = append(out, Result{Site: s.Name, Vod: v})
			}
			ch <- siteItem{idx: i, res: out}
		}(i, s)
	}
	go func() { wg.Wait(); close(ch) }()
	buckets := collect(ctx, ch, len(sites))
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
