package vod

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Vod 影片。
type Vod struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Pic      string `json:"pic"`
	Remarks  string `json:"remarks"`
	Year     string `json:"year"`
	Area     string `json:"area"`
	TypeName string `json:"type_name"`
	Content  string `json:"content"`
	Score    string `json:"score"`
	Lines    []Line `json:"lines"`
}

// Line 播放线路（一条线路含多集）。
type Line struct {
	Name     string    `json:"name"`
	Episodes []Episode `json:"episodes"`
}

// Episode 单集。
type Episode struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// Category 分类。
type Category struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Page 列表页结果。
type Page struct {
	Page      int    `json:"page"`
	PageCount int    `json:"pagecount"`
	Total     int    `json:"total"`
	Limit     string `json:"limit"`
	List      []Vod  `json:"list"`
}

// Client 采集站客户端。
type Client struct {
	http *http.Client
	ua   string

	// 分类列表变动极少，缓存起来可让分类页少一半请求
	catsMu sync.RWMutex
	cats   map[string]catEntry
}

type catEntry struct {
	items []Category
	at    time.Time
}

// NewClient 创建客户端。
func NewClient() *Client {
	return &Client{
		cats: map[string]catEntry{},
		http: &http.Client{
			Timeout: 15 * time.Second,
			Transport: &http.Transport{
				MaxIdleConns:        64,
				MaxIdleConnsPerHost: 16,
				IdleConnTimeout:     60 * time.Second,
			},
		},
		ua: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/122.0 Safari/537.36",
	}
}

// rawResp 采集站原始返回。
type rawResp struct {
	Code      int         `json:"code"`
	Msg       string      `json:"msg"`
	Page      json.Number `json:"page"`
	PageCount json.Number `json:"pagecount"`
	Total     json.Number `json:"total"`
	Limit     json.Number `json:"limit"`
	List      []rawVod    `json:"list"`
	Class     []rawClass  `json:"class"`
}

type rawClass struct {
	TypeID   json.Number `json:"type_id"`
	TypeName string      `json:"type_name"`
}

type rawVod struct {
	VodID       json.Number `json:"vod_id"`
	VodName     string      `json:"vod_name"`
	VodPic      string      `json:"vod_pic"`
	VodRemarks  string      `json:"vod_remarks"`
	VodYear     string      `json:"vod_year"`
	VodArea     string      `json:"vod_area"`
	TypeName    string      `json:"type_name"`
	VodContent  string      `json:"vod_content"`
	VodScore    string      `json:"vod_score"`
	VodPlayFrom string      `json:"vod_play_from"`
	VodPlayURL  string      `json:"vod_play_url"`
}

func numStr(n json.Number) string { return n.String() }

func atoiDefault(s string, def int) int {
	var n int
	if _, err := fmt.Sscanf(strings.TrimSpace(s), "%d", &n); err == nil {
		return n
	}
	return def
}

// get 发起请求并解析 JSON。
func (c *Client) get(ctx context.Context, api string, params url.Values) (*rawResp, error) {
	u := strings.TrimSpace(api)
	if u == "" {
		return nil, fmt.Errorf("接口地址为空")
	}
	if !strings.HasSuffix(u, "/") && !strings.Contains(u, "?") {
		u += "/"
	}
	if len(params) > 0 {
		sep := "?"
		if strings.Contains(u, "?") {
			sep = "&"
		}
		u += sep + params.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", c.ua)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Referer", baseOf(u))

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 24<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	// 部分站点返回前后有空白或 BOM
	body = []byte(strings.TrimSpace(strings.TrimPrefix(string(body), "\ufeff")))
	var out rawResp
	if err := json.Unmarshal(body, &out); err != nil {
		snippet := string(body)
		if len(snippet) > 120 {
			snippet = snippet[:120]
		}
		return nil, fmt.Errorf("返回不是有效 JSON: %s", snippet)
	}
	if out.Code != 1 && len(out.List) == 0 && len(out.Class) == 0 {
		return nil, fmt.Errorf("接口返回异常: code=%d msg=%s", out.Code, out.Msg)
	}
	return &out, nil
}

func baseOf(rawurl string) string {
	u, err := url.Parse(rawurl)
	if err != nil {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// Categories 拉取分类列表（按接口缓存，分类很少变动，避免分类页每站多打一次接口）。
func (c *Client) Categories(ctx context.Context, api string) ([]Category, error) {
	c.catsMu.RLock()
	if e, ok := c.cats[api]; ok && time.Since(e.at) < 30*time.Minute && len(e.items) > 0 {
		out := append([]Category(nil), e.items...)
		c.catsMu.RUnlock()
		return out, nil
	}
	c.catsMu.RUnlock()

	r, err := c.get(ctx, api, url.Values{"ac": {"list"}})
	if err != nil {
		return nil, err
	}
	out := make([]Category, 0, len(r.Class))
	for _, x := range r.Class {
		out = append(out, Category{ID: numStr(x.TypeID), Name: x.TypeName})
	}
	if len(out) > 0 {
		c.catsMu.Lock()
		c.cats[api] = catEntry{items: append([]Category(nil), out...), at: time.Now()}
		c.catsMu.Unlock()
	}
	return out, nil
}

// List 拉取列表（分页）。
func (c *Client) List(ctx context.Context, api, typeID string, page int) (*Page, error) {
	if page < 1 {
		page = 1
	}
	p := url.Values{
		"ac": {"detail"},
		"pg": {fmt.Sprintf("%d", page)},
	}
	if typeID != "" && typeID != "0" {
		p.Set("t", typeID)
	}
	r, err := c.get(ctx, api, p)
	if err != nil {
		return nil, err
	}
	pg := &Page{
		Page:      atoiDefault(numStr(r.Page), page),
		PageCount: atoiDefault(numStr(r.PageCount), 1),
		Total:     atoiDefault(numStr(r.Total), 0),
		Limit:     numStr(r.Limit),
	}
	for _, x := range r.List {
		pg.List = append(pg.List, convert(x))
	}
	// 列表接口通常不含播放串，避免把大半页无用字段塞给前端
	for i := range pg.List {
		pg.List[i].Lines = nil
	}
	return pg, nil
}

// Search 搜索。
func (c *Client) Search(ctx context.Context, api, wd string) ([]Vod, error) {
	wd = strings.TrimSpace(wd)
	if wd == "" {
		return nil, fmt.Errorf("关键词为空")
	}
	r, err := c.get(ctx, api, url.Values{"ac": {"detail"}, "wd": {wd}})
	if err != nil {
		return nil, err
	}
	out := make([]Vod, 0, len(r.List))
	for _, x := range r.List {
		v := convert(x)
		v.Lines = nil
		out = append(out, v)
	}
	return out, nil
}

// Detail 取详情（含播放地址）。
func (c *Client) Detail(ctx context.Context, api, id string) (*Vod, error) {
	r, err := c.get(ctx, api, url.Values{"ac": {"detail"}, "ids": {id}})
	if err != nil {
		return nil, err
	}
	if len(r.List) == 0 {
		return nil, fmt.Errorf("未找到该影片")
	}
	v := convert(r.List[0])
	return &v, nil
}

func convert(x rawVod) Vod {
	score := strings.TrimSpace(x.VodScore)
	// 采集站没评分时返回 0.0，显示出来很别扭，直接当没有
	if score == "0.0" || score == "0" || score == "0.00" {
		score = ""
	}
	v := Vod{
		ID:       numStr(x.VodID),
		Name:     strings.TrimSpace(x.VodName),
		Pic:      x.VodPic,
		Remarks:  x.VodRemarks,
		Year:     x.VodYear,
		Area:     x.VodArea,
		TypeName: x.TypeName,
		Content:  CleanHTML(x.VodContent),
		Score:    score,
	}
	v.Lines = ParsePlay(x.VodPlayFrom, x.VodPlayURL)
	return v
}
