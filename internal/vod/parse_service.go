package vod

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ParseResult 解析服务返回的播放结果。
type ParseResult struct {
	URL    string            `json:"url"`
	Header map[string]string `json:"header"`
	From   string            `json:"from"`
}

// ParseError 表示解析服务明确拒绝了请求（可以据此给出可读的提示）。
type ParseError struct{ Msg string }

func (e *ParseError) Error() string { return e.Msg }

// TVBoxParser TVBox 风格解析服务客户端。
//
// TVBox 生态里「解析」分两层：
//   - spider 爬虫：负责把站点的网页抓成 vod 结构（csp_xxx / jar / js）
//   - parse 解析：把需要二次解析的播放地址（网页播放页）换成直链
//
// 本项目自带采集站，spider 那层已经用苹果CMS 接口替代了；缺的是 parse 这层。
// 这里实现标准 TVBox 解析协议（GET {parseAPI}?url=<播放地址>&<签名>），
// 支持 none / access / md5 / token 四种常见签名，覆盖大部分公开解析服务。
type TVBoxParser struct {
	client *http.Client
}

// NewTVBoxParser 创建解析客户端。
func NewTVBoxParser() *TVBoxParser {
	return &TVBoxParser{client: &http.Client{Timeout: 15 * time.Second}}
}

// BuildParseURL 生成解析请求地址（导出便于管理端「测试」显示真实请求）。
func BuildParseURL(parseAPI, raw string, cfg SignConfig) string {
	base := strings.TrimSpace(parseAPI)
	if base == "" {
		return ""
	}
	if !strings.Contains(base, "://") {
		base = "https://" + base
	}
	q := "url=" + url.QueryEscape(raw)
	if s := cfg.Sign(raw); s != "" {
		q += "&" + s
	}
	sep := "?"
	if strings.Contains(base, "?") {
		sep = "&"
	}
	return base + sep + q
}

// Parse 调用解析服务，返回可直接播放的地址。
func (p *TVBoxParser) Parse(ctx context.Context, parseAPI, raw string, cfg SignConfig) (*ParseResult, error) {
	target := BuildParseURL(parseAPI, raw, cfg)
	if target == "" {
		return nil, &ParseError{Msg: "解析服务地址为空"}
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "okhttp/3.15")
	req.Header.Set("Accept", "application/json, text/plain, */*")

	resp, err := p.client.Do(req)
	if err != nil {
		return nil, &ParseError{Msg: "解析服务无法访问（可能已下线）"}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	text := strings.TrimSpace(string(body))

	if resp.StatusCode != http.StatusOK {
		return nil, &ParseError{Msg: fmt.Sprintf("解析服务返回 HTTP %d", resp.StatusCode)}
	}
	res, err := parseParseResponse(text)
	if err != nil {
		return nil, err
	}
	return res, nil
}

// parseParseResponse 兼容解析服务的几种常见返回格式。
//
//	{"code":200,"url":"https://..."}
//	{"url":"https://...","header":{...}}
//	{"data":{"url":"..."}}
//	http://...            （直接返回地址）
func parseParseResponse(text string) (*ParseResult, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, &ParseError{Msg: "解析服务返回空内容"}
	}
	if strings.HasPrefix(text, "http://") || strings.HasPrefix(text, "https://") {
		return &ParseResult{URL: text}, nil
	}
	// 清理 JSONP 包裹
	if strings.HasPrefix(text, "(") && strings.HasSuffix(text, ")") {
		text = strings.TrimSuffix(strings.TrimPrefix(text, "("), ")")
	}
	var root map[string]any
	if err := json.Unmarshal([]byte(text), &root); err != nil {
		// 不是 JSON，尝试从文本里抠出 m3u8
		if u := ExtractM3U8(text, ""); u != "" {
			return &ParseResult{URL: u}, nil
		}
		return nil, &ParseError{Msg: "解析服务返回的内容无法识别"}
	}
	// data 里再套一层
	if d, ok := root["data"].(map[string]any); ok {
		for k, v := range d {
			if _, exists := root[k]; !exists {
				root[k] = v
			}
		}
	}
	getStr := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := root[k].(string); ok && v != "" {
				return v
			}
		}
		return ""
	}
	u := getStr("url", "playUrl", "play_url", "m3u8", "src", "video")
	if u == "" {
		return nil, &ParseError{Msg: getStr("msg", "message", "info")}
	}
	res := &ParseResult{URL: u, From: getStr("from")}
	if h, ok := root["header"].(map[string]any); ok {
		res.Header = map[string]string{}
		for k, v := range h {
			if s, ok := v.(string); ok {
				res.Header[k] = s
			}
		}
	}
	if strings.HasPrefix(res.URL, "//") {
		res.URL = "https:" + res.URL
	}
	return res, nil
}

// ParseChain 依次尝试多个解析服务，返回第一个成功的。
func (p *TVBoxParser) ParseChain(ctx context.Context, apis []SignParsed, raw string) (*ParseResult, error) {
	if len(apis) == 0 {
		return nil, &ParseError{Msg: "没有可用的解析服务"}
	}
	var lastErr error
	for _, a := range apis {
		res, err := p.Parse(ctx, a.API, raw, a.Sign)
		if err == nil && res != nil && res.URL != "" {
			return res, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = &ParseError{Msg: "所有解析服务均失败"}
	}
	return nil, lastErr
}

// SignParsed 一个带签名的解析服务地址。
type SignParsed struct {
	API  string
	Sign SignConfig
}

// CheckParse 检测解析服务是否可用：用一个公开的播放页地址试解析。
func (p *TVBoxParser) CheckParse(ctx context.Context, parseAPI string, cfg SignConfig, sample string) (bool, string) {
	if sample == "" {
		sample = "https://www.iqiyi.com/v_19rrooxbfw.html"
	}
	res, err := p.Parse(ctx, parseAPI, sample, cfg)
	if err != nil {
		if pe, ok := err.(*ParseError); ok {
			if pe.Msg == "" {
				return false, "解析失败（服务无有效返回）"
			}
			return false, pe.Msg
		}
		return false, err.Error()
	}
	if res.URL == "" {
		return false, "解析服务没有返回播放地址"
	}
	return true, "解析可用：" + shortURL(res.URL)
}

func shortURL(u string) string {
	u = strings.TrimSpace(u)
	if i := strings.Index(u, "?"); i > 0 {
		u = u[:i]
	}
	r := []rune(u)
	if len(r) > 56 {
		return string(r[:56]) + "…"
	}
	return u
}
