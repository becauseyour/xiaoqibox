package vod

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"
)

// CheckResult 单个采集站的可达性检测结果（用于管理端「测试」按钮）。
type CheckResult struct {
	API      string   `json:"api"`
	OK       bool     `json:"ok"`
	Msg      string   `json:"msg"`
	Elapsed  int64    `json:"elapsed_ms"`
	Total    int      `json:"total"`
	Samples  []string `json:"samples"`
	ClassNum int      `json:"class_num"`
}

// Check 检测一个接口地址是否是可用苹果CMS 采集站。
// 判定标准：能拉到 JSON、code=1、list 非空，且 vod_play_url 里带 m3u8/mp4 播放地址。
func (c *Client) Check(ctx context.Context, api string) CheckResult {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	start := time.Now()

	api = NormalizeAPI(api)
	res := CheckResult{API: api}
	if api == "" {
		res.Msg = "接口地址为空"
		return res
	}

	r, err := c.get(ctx, api, url.Values{"ac": {"detail"}, "pg": {"1"}})
	res.Elapsed = time.Since(start).Milliseconds()
	if err != nil {
		res.Msg = "无法访问：" + trimErr(err.Error())
		return res
	}
	res.Total = atoiDefault(numStr(r.Total), 0)
	res.ClassNum = len(r.Class)
	if len(r.List) == 0 {
		res.Msg = "接口可访问，但列表为空（可能只支持分类，或需要参数）"
		return res
	}

	// 播放地址形态抽样：至少有一条是可解析的 http 链接
	playable := 0
	for _, v := range r.List {
		name := strings.TrimSpace(v.VodName)
		if name != "" && len(res.Samples) < 3 {
			res.Samples = append(res.Samples, name)
		}
		if strings.Contains(v.VodPlayURL, "http") {
			playable++
		}
	}
	if playable == 0 {
		res.Msg = "能取到片单，但没有播放地址（vod_play_url 为空）"
		return res
	}
	if res.ClassNum == 0 {
		res.Msg = fmt.Sprintf("可用，但未返回分类列表（%d 条数据）", len(r.List))
		res.OK = true
		return res
	}
	res.OK = true
	res.Msg = fmt.Sprintf("可用，返回 %d 条数据 / %d 个分类", len(r.List), res.ClassNum)
	return res
}

// NormalizeAPI 规范化接口地址：去空格、补 /、允许用户只填域名。
func NormalizeAPI(raw string) string {
	u := strings.TrimSpace(raw)
	if u == "" {
		return ""
	}
	if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
		u = "https://" + u
	}
	// 只填了域名，补默认路径
	pu, err := url.Parse(u)
	if err == nil && (pu.Path == "" || pu.Path == "/") && pu.RawQuery == "" {
		u = strings.TrimRight(u, "/") + "/api.php/provide/vod/"
	}
	return u
}

// CheckMany 并发检测多个接口地址（导入时用）。
func (c *Client) CheckMany(ctx context.Context, apis []string) []CheckResult {
	out := make([]CheckResult, len(apis))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for i, a := range apis {
		wg.Add(1)
		go func(i int, a string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			out[i] = c.Check(ctx, a)
		}(i, a)
	}
	wg.Wait()
	return out
}

func trimErr(s string) string {
	s = strings.TrimSpace(s)
	if strings.Contains(s, "deadline exceeded") || strings.Contains(s, "timeout") {
		return "连接超时（站点可能挂了，或当前网络无法直连）"
	}
	if strings.Contains(s, "no such host") {
		return "域名解析失败（地址写错了，或该站已停用）"
	}
	if strings.Contains(s, "connection refused") {
		return "拒绝连接（站点未开放访问）"
	}
	s = strings.ReplaceAll(s, "\n", " ")
	for strings.Contains(s, "  ") {
		s = strings.ReplaceAll(s, "  ", " ")
	}
	r := []rune(s)
	if len(r) > 60 {
		s = string(r[:60]) + "…"
	}
	return s
}
