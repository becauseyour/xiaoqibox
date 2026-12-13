package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/becauseyour/xiaoqibox/internal/store"
	"github.com/becauseyour/xiaoqibox/internal/vod"
)

// serveSpiderAsCMS 把 JS/Python 爬虫包装成苹果CMS JSON 接口，
// 这样 TVBox / 影视仓 / OK影视 / 猫影视 这些客户端不用装运行时也能用自建爬虫。
func (s *Server) serveSpiderAsCMS(c *Ctx, ref store.Site, params url.Values) {
	sp := s.spiderOf(&ref)
	if sp == nil {
		writeJSON(c, http.StatusServiceUnavailable, map[string]any{"code": 0, "msg": "爬虫未就绪"})
		return
	}
	// 爬虫要起进程，给足时间；客户端一般等 20~30s
	ctx, cancel := context.WithTimeout(c.R.Context(), 40*time.Second)
	defer cancel()

	ac := params.Get("ac")
	wd := params.Get("wd")
	ids := params.Get("ids")
	pg := params.Get("pg")

	switch {
	case wd != "":
		s.cmsSearch(ctx, c, sp, wd)
	case ac == "detail" && ids != "":
		s.cmsDetail(ctx, c, sp, ids)
	case ac == "detail" || ac == "videolist" || ac == "list":
		if t := params.Get("t"); t != "" && t != "0" {
			s.cmsCategory(ctx, c, sp, t, pg)
			return
		}
		s.cmsHome(ctx, c, sp)
	default:
		s.cmsHome(ctx, c, sp)
	}
}

// cmsHome 首页/分类总览：返回分类 + 一批推荐。
func (s *Server) cmsHome(ctx context.Context, c *Ctx, sp *vod.SpiderSite) {
	cats, list, err := sp.Home(ctx, 1)
	if err != nil {
		writeJSON(c, http.StatusBadGateway, map[string]any{"code": 0, "msg": errText(err)})
		return
	}
	writeJSON(c, http.StatusOK, map[string]any{
		"code":      1,
		"msg":       "数据列表",
		"page":      1,
		"pagecount": 1,
		"limit":     "20",
		"total":     len(list),
		"class":     cmsClasses(cats),
		"list":      cmsList(list),
	})
}

// cmsCategory 分类列表。
func (s *Server) cmsCategory(ctx context.Context, c *Ctx, sp *vod.SpiderSite, typeID, pg string) {
	page := 1
	if n := atoiSafe(pg); n > 0 {
		page = n
	}
	res, err := sp.Category(ctx, typeID, page)
	if err != nil || res == nil {
		// 分类拉不到就退回首页列表，至少不让客户端空屏
		_, list, err2 := sp.Home(ctx, 1)
		if err2 != nil {
			writeJSON(c, http.StatusBadGateway, map[string]any{"code": 0, "msg": errText(err)})
			return
		}
		writeJSON(c, http.StatusOK, map[string]any{
			"code": 1, "msg": "数据列表", "page": 1, "pagecount": 1,
			"limit": "20", "total": len(list), "list": cmsList(list),
		})
		return
	}
	writeJSON(c, http.StatusOK, map[string]any{
		"code":      1,
		"msg":       "数据列表",
		"page":      res.Page,
		"pagecount": res.PageCount,
		"limit":     "20",
		"total":     res.Total,
		"list":      cmsList(res.List),
	})
}

// cmsSearch 搜索。
func (s *Server) cmsSearch(ctx context.Context, c *Ctx, sp *vod.SpiderSite, wd string) {
	list, err := sp.Search(ctx, wd, 1)
	if err != nil {
		writeJSON(c, http.StatusBadGateway, map[string]any{"code": 0, "msg": errText(err)})
		return
	}
	writeJSON(c, http.StatusOK, map[string]any{
		"code": 1, "msg": "数据列表", "page": 1, "pagecount": 1,
		"limit": "20", "total": len(list), "list": cmsList(list),
	})
}

// cmsDetail 详情：把每一集都换成可直接播放的地址。
func (s *Server) cmsDetail(ctx context.Context, c *Ctx, sp *vod.SpiderSite, ids string) {
	v, err := sp.Detail(ctx, ids)
	if err != nil || v == nil {
		writeJSON(c, http.StatusOK, map[string]any{
			"code": 1, "msg": "数据列表", "page": 1, "pagecount": 1,
			"limit": "20", "total": 0, "list": []any{},
		})
		return
	}

	// 逐集解析成直链：爬虫的 play 多数是纯函数，但每次都要起进程，
	// 所以并发做，超时的集保留原地址。
	//
	// deadline 必须放在线路循环外面：以前把它写在循环里，每条线路都重新给
	// 25 秒，而线路之间是串行 wg.Wait()。十来个线路就能轻松超过外层 40 秒的
	// ctx，之后每条线路的 c2 一创建就已过期，爬虫白起一遍进程、解析必然失败，
	// 客户端拿到的全是没解析过的原地址。改成全局一个预算，各线路共享。
	deadline := time.Now().Add(25 * time.Second)
	froms := make([]string, 0, len(v.Lines))
	urls := make([]string, 0, len(v.Lines))
	for _, line := range v.Lines {
		eps := make([]string, len(line.Episodes))
		var wg sync.WaitGroup
		sem := make(chan struct{}, 8)
		// 预算用完就只填原始地址，不再起进程空转
		budgetGone := time.Now().After(deadline)
		for i, ep := range line.Episodes {
			eps[i] = ep.Name + "$" + ep.URL
			raw := ep.URL
			if budgetGone {
				continue
			}
			// 已经是 http 直链、且看着像媒体文件，就不折腾了
			if strings.HasPrefix(raw, "http") && looksLikeMedia(raw) {
				continue
			}
			wg.Add(1)
			go func(i int, epName, raw string) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				c2, cancel := context.WithDeadline(ctx, deadline)
				defer cancel()
				u := raw
				var hdr map[string]string
				if pr, err := sp.Play(c2, raw, line.Name); err == nil && pr != nil {
					if got := pr.ResolveURL(); got != "" {
						u = got
					}
					hdr = pr.Header
				}
				// 爬虫给的可能还是分享页/播放页，再解一次成直链
				if !looksLikeMedia(u) {
					if got, err := s.vods.Client.ResolvePlayWithContext(c2, u); err == nil && got != "" {
						u = got
					}
				}
				if len(hdr) > 0 {
					eps[i] = fmt.Sprintf("%s$%s|%s", epName, u, headerJSON(hdr))
				} else {
					eps[i] = fmt.Sprintf("%s$%s", epName, u)
				}
			}(i, ep.Name, raw)
		}
		wg.Wait()
		froms = append(froms, line.Name)
		urls = append(urls, strings.Join(eps, "#"))
	}

	item := map[string]any{
		"vod_id":           v.ID,
		"vod_name":         v.Name,
		"vod_pic":          v.Pic,
		"vod_remarks":      v.Remarks,
		"vod_year":         v.Year,
		"vod_area":         v.Area,
		"type_name":        v.TypeName,
		"vod_content":      v.Content,
		"vod_play_from":    strings.Join(froms, "$$$"),
		"vod_play_url":     strings.Join(urls, "$$$"),
		"vod_douban_score": v.Score,
	}
	writeJSON(c, http.StatusOK, map[string]any{
		"code": 1, "msg": "数据列表", "page": 1, "pagecount": 1,
		"limit": "20", "total": 1, "list": []any{item},
	})
}

// looksLikeMedia 粗判是否媒体直链。
func looksLikeMedia(u string) bool {
	low := strings.ToLower(u)
	for _, kw := range []string{".m3u8", ".mp4", ".flv", ".ts", ".mkv"} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

// headerJSON 把 header map 转成 TVBox 认的 JSON 串。
func headerJSON(h map[string]string) string {
	b, err := json.Marshal(h)
	if err != nil {
		return ""
	}
	return string(b)
}

// cmsClasses 转苹果CMS 分类结构。
func cmsClasses(cats []vod.Category) []map[string]any {
	out := make([]map[string]any, 0, len(cats))
	for _, x := range cats {
		out = append(out, map[string]any{
			"type_id":   x.ID,
			"type_pid":  "0",
			"type_name": x.Name,
		})
	}
	return out
}

// cmsList 转苹果CMS 列表结构。
func cmsList(list []vod.Vod) []map[string]any {
	out := make([]map[string]any, 0, len(list))
	for _, v := range list {
		out = append(out, map[string]any{
			"vod_id":      v.ID,
			"vod_name":    v.Name,
			"vod_pic":     v.Pic,
			"vod_remarks": v.Remarks,
			"vod_year":    v.Year,
			"vod_area":    v.Area,
			"type_name":   v.TypeName,
			"vod_score":   v.Score,
		})
	}
	return out
}
