package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/becauseyour/xiaoqibox/internal/store"
)

func nowUnix() int64 { return time.Now().Unix() }

func contextBackground() context.Context { return context.Background() }

// cacheTTL 结果缓存（简单内存缓存，避免重复解析）。
//
// 必须加锁：这是进程级全局缓存，而 handleTVBoxAPI 由 net/http 在多个
// goroutine 里并发执行。客户端播一集剧往往会同时拉详情，裸 map 并发读写
// 会直接触发 runtime 的 "concurrent map read and map write"，属于不可
// recover 的 fatal error，整个进程都会退出。
type ttlCache struct {
	mu sync.RWMutex
	m  map[string]ttlItem
}

type ttlItem struct {
	v   string
	exp time.Time
}

var tvboxCache = &ttlCache{m: map[string]ttlItem{}}

func (c *ttlCache) get(k string) (string, bool) {
	c.mu.RLock()
	it, ok := c.m[k]
	c.mu.RUnlock()
	if !ok || time.Now().After(it.exp) {
		return "", false
	}
	return it.v, true
}

func (c *ttlCache) set(k, v string, d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.m) > 2000 {
		c.m = map[string]ttlItem{}
	}
	c.m[k] = ttlItem{v: v, exp: time.Now().Add(d)}
}

// handlePlaylist 输出 M3U 播放列表，供 OK影视/TiviMate 等订阅。
func (s *Server) handlePlaylist(c *Ctx) {
	u := s.subUser(c)
	if u == nil {
		c.W.Header().Set("Content-Type", "text/plain; charset=utf-8")
		c.W.WriteHeader(http.StatusUnauthorized)
		c.W.Write([]byte("unauthorized: 缺少或无效的 token\n"))
		return
	}
	body := s.live.Playlist()
	body = s.withEPG(body, s.playlistToken(u.ID), nil)
	c.W.Header().Set("Content-Type", "audio/x-mpegurl; charset=utf-8")
	c.W.Header().Set("Content-Disposition", `inline; filename="xiaoqi.m3u"`)
	c.W.Header().Set("Cache-Control", "no-cache")
	c.W.Write([]byte(body))
}

// authorizePlaylist 校验播放列表访问权限：token 参数优先，其次登录 cookie。
func (s *Server) authorizePlaylist(c *Ctx) bool {
	if tok := c.Query("token"); tok != "" {
		return s.userByPlaylistToken(tok) != nil
	}
	u := s.userFromRequest(c.R)
	return u != nil && !u.IsBanned()
}

// handleTVBoxConfig 返回 TVBox/OK影视 可直接导入的配置（全部启用的源）。
func (s *Server) handleTVBoxConfig(c *Ctx) {
	u := s.subUser(c)
	if u == nil {
		writeJSON(c, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
		return
	}
	writeJSON(c, http.StatusOK, s.buildTVBoxConfig(u, nil))
}

// handleTVBoxAPI 兼容苹果CMS的 JSON 接口，供 TVBox/OK影视 调用。
// 参数原样转发到指定资源站；详情请求会把分享页地址解析成 m3u8 直链。
func (s *Server) handleTVBoxAPI(c *Ctx) {
	if !s.authorizePlaylist(c) {
		writeJSON(c, http.StatusUnauthorized, map[string]any{"code": 0, "msg": "unauthorized"})
		return
	}
	siteName := c.Query("site")
	var ref store.Site
	if siteName != "" {
		x, err := s.st.SiteByName(siteName)
		if err != nil {
			writeJSON(c, http.StatusNotFound, map[string]any{"code": 0, "msg": "site not found"})
			return
		}
		ref = *x
	} else {
		list, _ := s.st.ListSites(true)
		if len(list) == 0 {
			writeJSON(c, http.StatusServiceUnavailable, map[string]any{"code": 0, "msg": "no site"})
			return
		}
		ref = list[0]
	}

	q := c.R.URL.Query()
	params := url.Values{}
	for _, k := range []string{"ac", "t", "pg", "wd", "ids", "h"} {
		if v := q.Get(k); v != "" {
			params.Set(k, v)
		}
	}
	if params.Get("ac") == "" {
		params.Set("ac", "list")
	}

	// 爬虫站点：本地执行脚本并翻译成苹果CMS 格式，客户端无感
	if ref.Kind == store.SiteKindSpider {
		s.serveSpiderAsCMS(c, ref, params)
		return
	}

	target := strings.TrimRight(ref.API, "/") + "/?" + params.Encode()
	req, err := http.NewRequestWithContext(c.R.Context(), http.MethodGet, target, nil)
	if err != nil {
		writeJSON(c, http.StatusBadGateway, map[string]any{"code": 0, "msg": "bad request"})
		return
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36")
	cl := &http.Client{Timeout: 20 * time.Second}
	resp, err := cl.Do(req)
	if err != nil {
		writeJSON(c, http.StatusBadGateway, map[string]any{"code": 0, "msg": "upstream error"})
		return
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 24<<20))
	if err != nil {
		writeJSON(c, http.StatusBadGateway, map[string]any{"code": 0, "msg": "read error"})
		return
	}

	// 详情请求：把分享页播放地址替换为解析后的直链，否则 TVBox 播不了
	if params.Get("ac") == "detail" && params.Get("ids") != "" {
		body = s.rewritePlayURLs(body, ref.Name, params.Get("ids"))
	}

	c.W.Header().Set("Content-Type", "application/json; charset=utf-8")
	c.W.Write(body)
}

// rewritePlayURLs 把返回 JSON 里的 vod_play_url 解析成可播放直链。
func (s *Server) rewritePlayURLs(body []byte, siteName, ids string) []byte {
	var root map[string]json.RawMessage
	if err := json.Unmarshal(body, &root); err != nil {
		return body
	}
	rawList, ok := root["list"]
	if !ok {
		return body
	}
	var list []map[string]any
	if err := json.Unmarshal(rawList, &list); err != nil {
		return body
	}
	changed := false
	for _, item := range list {
		pu, _ := item["vod_play_url"].(string)
		if pu == "" {
			continue
		}
		key := "tvbox|" + siteName + "|" + ids
		if v, ok := tvboxCache.get(key); ok {
			item["vod_play_url"] = v
			changed = true
			continue
		}
		rewritten := s.rewritePlayString(pu)
		item["vod_play_url"] = rewritten
		tvboxCache.set(key, rewritten, 10*time.Minute)
		changed = true
	}
	if !changed {
		return body
	}
	out, err := json.Marshal(root)
	if err != nil {
		return body
	}
	if out2, err := json.Marshal(map[string]any{
		"code": 1, "msg": "数据列表", "page": 1, "pagecount": 1,
		"limit": "20", "total": len(list), "list": list,
	}); err == nil {
		// 尽量保留原始分页字段
		var meta map[string]any
		if json.Unmarshal(body, &meta) == nil {
			meta["list"] = list
			if b, err := json.Marshal(meta); err == nil {
				return b
			}
		}
		return out2
	}
	return out
}

// rewritePlayString 对单条线路串做并发解析。
func (s *Server) rewritePlayString(playURL string) string {
	// 结构：线路1$$$线路2，线路内 # 分隔，集名$地址
	lines := strings.Split(playURL, "$$$")
	for li, line := range lines {
		eps := strings.Split(line, "#")
		type job struct {
			idx int
			raw string
		}
		jobs := make([]job, 0, len(eps))
		for i, ep := range eps {
			idx := strings.LastIndex(ep, "$")
			if idx <= 0 {
				continue
			}
			u := ep[idx+1:]
			if strings.Contains(strings.ToLower(u), ".m3u8") {
				continue
			}
			if strings.HasPrefix(u, "http") {
				jobs = append(jobs, job{i, u})
			}
		}
		if len(jobs) == 0 {
			continue
		}
		type result struct {
			idx int
			url string
		}
		ch := make(chan result, len(jobs))
		sem := make(chan struct{}, 8)
		for _, j := range jobs {
			go func(j job) {
				sem <- struct{}{}
				defer func() { <-sem }()
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				u, err := s.vods.Client.ResolvePlayWithContext(ctx, j.raw)
				if err != nil || u == "" {
					ch <- result{j.idx, ""}
					return
				}
				ch <- result{j.idx, u}
			}(j)
		}
		// 整体最多等 15 秒
		deadline := time.After(15 * time.Second)
		got := 0
		for got < len(jobs) {
			select {
			case r := <-ch:
				got++
				if r.url != "" {
					ep := eps[r.idx]
					i := strings.LastIndex(ep, "$")
					eps[r.idx] = ep[:i+1] + r.url
				}
			case <-deadline:
				got = len(jobs)
			}
		}
		lines[li] = strings.Join(eps, "#")
	}
	return strings.Join(lines, "$$$")
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}
