package vod

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/becauseyour/xiaoqibox/internal/spider"
)

// SpiderSite JS/Python 爬虫站点的适配器：把 OmniBox 协议的 handler 结果
// 转换成项目内部统一的 Vod/Page/Line 结构，这样网页、TVBox 接口、订阅都能复用。
type SpiderSite struct {
	RT      *spider.Runtime
	Script  string
	Lang    string
	Ext     string // extras，原样放进 context.extras / params.ext
	Name    string
	BaseURL string
}

func (s *SpiderSite) call(ctx context.Context, method string, params map[string]any) (*spider.Result, error) {
	if s.RT == nil {
		return nil, fmt.Errorf("爬虫运行时未初始化")
	}
	rctx := map[string]any{
		"sourceId": s.Name,
		"from":     "web",
		"baseURL":  s.BaseURL,
	}
	if strings.TrimSpace(s.Ext) != "" {
		var ext any
		if json.Unmarshal([]byte(s.Ext), &ext) == nil {
			rctx["ext"] = ext
			if params != nil {
				params["ext"] = ext
			}
		}
	}
	res, err := s.RT.Run(ctx, s.Lang, s.Script, method, params, rctx)
	if err != nil {
		return nil, err
	}
	if !res.Success {
		msg := res.Error
		if msg == "" {
			msg = "爬虫执行失败"
		}
		return res, fmt.Errorf("%s", msg)
	}
	return res, nil
}

// Raw 直接执行脚本方法并返回原始结果（管理端测试台用）。
func (s *SpiderSite) Raw(ctx context.Context, method string, params map[string]any) (*spider.Result, error) {
	return s.call(ctx, method, params)
}

// Home 首页：返回分类与推荐列表。
func (s *SpiderSite) Home(ctx context.Context, page int) ([]Category, []Vod, error) {
	res, err := s.call(ctx, "home", map[string]any{"page": page})
	if err != nil {
		return nil, nil, err
	}
	var out struct {
		Class []struct {
			TypeID   any    `json:"type_id"`
			TypeName string `json:"type_name"`
		} `json:"class"`
		List []spiderVod `json:"list"`
	}
	if err := json.Unmarshal(res.Data, &out); err != nil {
		return nil, nil, fmt.Errorf("爬虫返回格式不对: %w", err)
	}
	cats := make([]Category, 0, len(out.Class))
	for _, c := range out.Class {
		cats = append(cats, Category{ID: anyToStr(c.TypeID), Name: c.TypeName})
	}
	list := make([]Vod, 0, len(out.List))
	for _, v := range out.List {
		list = append(list, v.toVod())
	}
	return cats, list, nil
}

// Category 分类列表。
func (s *SpiderSite) Category(ctx context.Context, categoryID string, page int) (*Page, error) {
	res, err := s.call(ctx, "category", map[string]any{"categoryId": categoryID, "page": page})
	if err != nil {
		return nil, err
	}
	var out struct {
		Page      int         `json:"page"`
		PageCount int         `json:"pagecount"`
		Total     int         `json:"total"`
		List      []spiderVod `json:"list"`
	}
	if err := json.Unmarshal(res.Data, &out); err != nil {
		return nil, fmt.Errorf("爬虫返回格式不对: %w", err)
	}
	pg := &Page{Page: out.Page, PageCount: out.PageCount, Total: out.Total}
	if pg.Page == 0 {
		pg.Page = page
	}
	for _, v := range out.List {
		pg.List = append(pg.List, v.toVod())
	}
	return pg, nil
}

// Search 搜索。
func (s *SpiderSite) Search(ctx context.Context, keyword string, page int) ([]Vod, error) {
	res, err := s.call(ctx, "search", map[string]any{"keyword": keyword, "wd": keyword, "page": page})
	if err != nil {
		return nil, err
	}
	var out struct {
		List []spiderVod `json:"list"`
	}
	if err := json.Unmarshal(res.Data, &out); err != nil {
		return nil, fmt.Errorf("爬虫返回格式不对: %w", err)
	}
	list := make([]Vod, 0, len(out.List))
	for _, v := range out.List {
		list = append(list, v.toVod())
	}
	return list, nil
}

// Detail 详情（含播放线路）。
func (s *SpiderSite) Detail(ctx context.Context, videoID string) (*Vod, error) {
	res, err := s.call(ctx, "detail", map[string]any{"videoId": videoID, "id": videoID})
	if err != nil {
		return nil, err
	}
	var out struct {
		List []spiderVod `json:"list"`
	}
	if err := json.Unmarshal(res.Data, &out); err != nil {
		return nil, fmt.Errorf("爬虫返回格式不对: %w", err)
	}
	if len(out.List) == 0 {
		return nil, fmt.Errorf("未找到该影片")
	}
	v := out.List[0].toVod()
	return &v, nil
}

// Play 取播放地址。params 里约定带 line（线路名）与 ep（集名）。
func (s *SpiderSite) Play(ctx context.Context, playID, flag string) (*PlayResult, error) {
	res, err := s.call(ctx, "play", map[string]any{"playId": playID, "flag": flag, "id": playID})
	if err != nil {
		return nil, err
	}
	var out PlayResult
	if err := json.Unmarshal(res.Data, &out); err != nil {
		return nil, fmt.Errorf("爬虫播放返回格式不对: %w", err)
	}
	return &out, nil
}

// spiderVod 兼容 OmniBox 爬虫返回的字段名（旧格式 + vod_play_sources）。
type spiderVod struct {
	VodID       any    `json:"vod_id"`
	VodName     string `json:"vod_name"`
	VodPic      string `json:"vod_pic"`
	TypeName    string `json:"type_name"`
	VodYear     string `json:"vod_year"`
	VodArea     string `json:"vod_area"`
	VodRemarks  string `json:"vod_remarks"`
	VodActor    string `json:"vod_actor"`
	VodDirector string `json:"vod_director"`
	VodContent  string `json:"vod_content"`
	VodScore    any    `json:"vod_douban_score"`

	VodPlayFrom    string `json:"vod_play_from"`
	VodPlayURL     string `json:"vod_play_url"`
	VodPlaySources []struct {
		Name     string `json:"name"`
		Episodes []struct {
			Name   string `json:"name"`
			PlayID any    `json:"playId"`
			URL    string `json:"url"`
		} `json:"episodes"`
	} `json:"vod_play_sources"`
}

func (v *spiderVod) toVod() Vod {
	out := Vod{
		ID:       anyToStr(v.VodID),
		Name:     strings.TrimSpace(v.VodName),
		Pic:      v.VodPic,
		Remarks:  v.VodRemarks,
		Year:     v.VodYear,
		Area:     v.VodArea,
		TypeName: v.TypeName,
		Content:  CleanHTML(v.VodContent),
		Score:    anyToStr(v.VodScore),
	}
	if out.Score == "0.0" || out.Score == "0" || out.Score == "0.00" {
		out.Score = ""
	}
	if out.Year == "<nil>" {
		out.Year = ""
	}
	if out.Pic == "<nil>" {
		out.Pic = ""
	}

	// 新格式：vod_play_sources
	if len(v.VodPlaySources) > 0 {
		for _, src := range v.VodPlaySources {
			line := Line{Name: strings.TrimSpace(src.Name)}
			if line.Name == "" {
				line.Name = "线路" + itoa(len(out.Lines)+1)
			}
			for _, ep := range src.Episodes {
				pid := anyToStr(ep.PlayID)
				if pid == "" {
					pid = ep.URL
				}
				if pid == "" {
					continue
				}
				name := strings.TrimSpace(ep.Name)
				if name == "" {
					name = "第" + itoa(len(line.Episodes)+1) + "集"
				}
				line.Episodes = append(line.Episodes, Episode{Name: name, URL: pid})
			}
			if len(line.Episodes) > 0 {
				out.Lines = append(out.Lines, line)
			}
		}
		return out
	}

	// 旧格式：vod_play_from + vod_play_url
	if strings.TrimSpace(v.VodPlayURL) != "" {
		out.Lines = ParsePlay(v.VodPlayFrom, v.VodPlayURL)
	}
	return out
}

// anyToStr 把 JSON 里的数字/字符串统一转成字符串。
func anyToStr(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(t)
	case float64:
		if t == float64(int64(t)) {
			return fmt.Sprintf("%d", int64(t))
		}
		return strings.TrimSpace(fmt.Sprintf("%v", t))
	case json.Number:
		return t.String()
	default:
		return strings.TrimSpace(fmt.Sprintf("%v", t))
	}
}

// PlayResult 爬虫 play 方法的返回（与 OmniBox 一致）。
type PlayResult struct {
	URL    string            `json:"-"`
	Header map[string]string `json:"header"`
	Parse  int               `json:"parse"`
	Flag   string            `json:"flag"`
	URLs   []struct {
		Name string `json:"name"`
		URL  string `json:"url"`
	} `json:"urls"`

	// ParseFlag 原样返回给前端：1 表示还需要 client 端二次解析
	NeedParse bool `json:"-"`
}

// ResolveURL 取最终播放地址：优先 urls[0]，其次 url。
func (p *PlayResult) ResolveURL() string {
	if len(p.URLs) > 0 && strings.TrimSpace(p.URLs[0].URL) != "" {
		return strings.TrimSpace(p.URLs[0].URL)
	}
	return strings.TrimSpace(p.URL)
}
