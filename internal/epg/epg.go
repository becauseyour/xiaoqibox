// Package epg 抓取并合并 XMLTV 节目单。
//
// 直播源自带 EPG 的情况很少，多数是「一个 XMLTV 地址对应一堆频道」。
// 这里做三件事：抓（带缓存与过期兜底）、合并成一份、给后台做体检。
package epg

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	maxSingle = 32 << 20 // 单个节目单最多读 32MB
	maxMerged = 64 << 20 // 合并结果上限，防止把内存吃干净
	ttl       = 20 * time.Minute
	staleTTL  = 12 * time.Hour // 拉取失败时允许使用的旧数据
)

// Client 带缓存的 XMLTV 客户端。
type Client struct {
	hc *http.Client

	mu    sync.Mutex
	cache map[string]*cacheItem
	locks map[string]*sync.Mutex
}

type cacheItem struct {
	body    []byte
	ct      string
	fetched time.Time
}

// New 创建客户端。
func New() *Client {
	return &Client{
		hc:    &http.Client{Timeout: 25 * time.Second},
		cache: map[string]*cacheItem{},
		locks: map[string]*sync.Mutex{},
	}
}

// Get 取节目单内容（命中缓存直接返回；网络失败时回退旧数据）。
func (c *Client) Get(ctx context.Context, rawURL string) ([]byte, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return nil, errors.New("节目单地址为空")
	}
	if b, ok := c.cached(rawURL); ok {
		return b, nil
	}

	// 同一个地址并发只抓一次
	mu := c.keyLock(rawURL)
	mu.Lock()
	defer mu.Unlock()
	if b, ok := c.cached(rawURL); ok {
		return b, nil
	}

	body, ct, err := c.fetch(ctx, rawURL)
	if err != nil {
		if old := c.stale(rawURL); old != nil {
			return old, nil
		}
		return nil, err
	}
	c.store(rawURL, body, ct)
	return body, nil
}

func (c *Client) fetch(ctx context.Context, rawURL string) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, "", fmt.Errorf("地址不合法：%w", err)
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/122.0 Safari/537.36")
	req.Header.Set("Accept", "application/xml,text/xml,*/*")

	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, "", friendly(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("节目单返回 HTTP %d", resp.StatusCode)
	}

	var r io.Reader = io.LimitReader(resp.Body, maxSingle)
	// 部分站点不按 Accept-Encoding 协商，直接给 .gz
	if strings.HasSuffix(strings.ToLower(rawURL), ".gz") || resp.Header.Get("Content-Encoding") == "gzip" {
		zr, zerr := gzip.NewReader(r)
		if zerr == nil {
			defer zr.Close()
			r = io.LimitReader(zr, maxSingle)
		}
	}
	body, err := io.ReadAll(r)
	if err != nil {
		return nil, "", friendly(err)
	}
	if len(body) == 0 {
		return nil, "", errors.New("节目单是空的")
	}
	return body, resp.Header.Get("Content-Type"), nil
}

func friendly(err error) error {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "context deadline exceeded"), strings.Contains(msg, "Client.Timeout"):
		return errors.New("连接超时（对方太慢或地址不通）")
	case strings.Contains(msg, "no such host"):
		return errors.New("域名解析失败，检查地址是否写错")
	case strings.Contains(msg, "connection refused"):
		return errors.New("连接被拒绝，对方端口没开")
	case strings.Contains(msg, "certificate"):
		return errors.New("HTTPS 证书有问题")
	}
	return err
}

func (c *Client) keyLock(k string) *sync.Mutex {
	c.mu.Lock()
	defer c.mu.Unlock()
	if m, ok := c.locks[k]; ok {
		return m
	}
	m := &sync.Mutex{}
	if len(c.locks) > 64 {
		c.locks = map[string]*sync.Mutex{}
	}
	c.locks[k] = m
	return m
}

func (c *Client) cached(k string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	it, ok := c.cache[k]
	if !ok || time.Since(it.fetched) > ttl {
		return nil, false
	}
	return it.body, true
}

func (c *Client) stale(k string) []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	it, ok := c.cache[k]
	if !ok || time.Since(it.fetched) > staleTTL {
		return nil
	}
	return it.body
}

func (c *Client) store(k string, body []byte, ct string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.cache) > 32 {
		c.cache = map[string]*cacheItem{}
	}
	c.cache[k] = &cacheItem{body: body, ct: ct, fetched: time.Now()}
}

// Merge 把多个节目单合成一份；urls 的顺序即合并顺序。
func (c *Client) Merge(ctx context.Context, urls []string) ([]byte, int, error) {
	clean := make([]string, 0, len(urls))
	for _, u := range urls {
		if u = strings.TrimSpace(u); u != "" {
			clean = append(clean, u)
		}
	}
	if len(clean) == 0 {
		return nil, 0, errors.New("没有配置节目单")
	}
	key := "merge|" + strings.Join(clean, "|")
	if b, ok := c.cached(key); ok {
		return b, len(clean), nil
	}

	var buf bytes.Buffer
	buf.Grow(1 << 20)
	buf.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	buf.WriteString(`<tv generator-info-name="xiaoqibox">` + "\n")
	okCount := 0
	var lastErr error
	for _, u := range clean {
		body, err := c.Get(ctx, u)
		if err != nil {
			lastErr = err
			continue
		}
		inner := innerTV(body)
		if len(inner) == 0 {
			lastErr = fmt.Errorf("%s 不是 XMLTV 格式", u)
			continue
		}
		if buf.Len()+len(inner) > maxMerged {
			break
		}
		buf.Write(inner)
		buf.WriteByte('\n')
		okCount++
	}
	if okCount == 0 {
		return nil, 0, fmt.Errorf("节目单都拉不下来：%v", lastErr)
	}
	buf.WriteString("</tv>\n")
	out := buf.Bytes()
	c.store(key, out, "application/xml")
	return out, okCount, nil
}

// innerTV 取出 <tv> 内部内容（保留 channel / programme 节点）。
func innerTV(b []byte) []byte {
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	i := bytes.Index(b, []byte("<tv"))
	if i < 0 {
		return nil
	}
	j := bytes.IndexByte(b[i:], '>')
	if j < 0 {
		return nil
	}
	start := i + j + 1
	k := bytes.LastIndex(b, []byte("</tv>"))
	if k <= start {
		return nil
	}
	return b[start:k]
}

// Probe 结果：给后台「测试」按钮用。
type Probe struct {
	OK        bool     `json:"ok"`
	Bytes     int      `json:"bytes"`
	Channels  int      `json:"channels"`
	Programs  int      `json:"programs"`
	Sample    []string `json:"sample"`
	Millis    int64    `json:"ms"`
	Err       string   `json:"err"`
	ContentTy string   `json:"content_type"`
	Hint      string   `json:"hint"`
}

// ProbeURL 抓一次并统计频道 / 节目数量；不走缓存，避免误判。
func (c *Client) ProbeURL(ctx context.Context, rawURL string) Probe {
	start := time.Now()
	body, ct, err := c.fetch(ctx, rawURL)
	p := Probe{Bytes: len(body), ContentTy: ct}
	p.Millis = time.Since(start).Milliseconds()
	if err != nil {
		p.Err = err.Error()
		p.Hint = "地址打不开，检查是否可直连（部分节目单需要代理）"
		return p
	}
	p.Channels = bytes.Count(body, []byte("<channel"))
	p.Programs = bytes.Count(body, []byte("<programme"))
	p.Sample = sampleChannels(body, 5)
	p.OK = p.Channels > 0
	switch {
	case p.Channels == 0:
		p.Hint = "能下载，但里面没有 <channel> 节点，不是 XMLTV 格式"
	case p.Programs == 0:
		p.Hint = "有频道但没有节目，多半是只给了频道表"
	default:
		p.Hint = "格式正常，可直接用于客户端节目单"
	}
	return p
}

func sampleChannels(b []byte, n int) []string {
	out := make([]string, 0, n)
	rest := b
	for len(out) < n {
		i := bytes.Index(rest, []byte("<channel"))
		if i < 0 {
			break
		}
		rest = rest[i:]
		j := bytes.Index(rest, []byte("</channel>"))
		if j < 0 {
			break
		}
		blk := rest[:j]
		rest = rest[j:]
		name := ""
		if a := bytes.Index(blk, []byte("<display-name")); a >= 0 {
			if b2 := bytes.IndexByte(blk[a:], '>'); b2 >= 0 {
				seg := blk[a+b2+1:]
				if e := bytes.Index(seg, []byte("</display-name>")); e > 0 {
					name = strings.TrimSpace(string(seg[:e]))
				}
			}
		}
		if name == "" {
			if a := bytes.Index(blk, []byte(`id="`)); a >= 0 {
				seg := blk[a+4:]
				if e := bytes.IndexByte(seg, '"'); e > 0 {
					name = string(seg[:e])
				}
			}
		}
		if name != "" {
			out = append(out, name)
		}
	}
	return out
}
