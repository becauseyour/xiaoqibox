package web

import (
	"context"
	"strings"

	"github.com/becauseyour/xiaoqibox/internal/store"
	"github.com/becauseyour/xiaoqibox/internal/vod"
)

// spiderOf 为爬虫类站点构造适配器；非爬虫站点返回 nil。
func (s *Server) spiderOf(x *store.Site) *vod.SpiderSite {
	if x == nil || x.Kind != store.SiteKindSpider || strings.TrimSpace(x.Script) == "" {
		return nil
	}
	return &vod.SpiderSite{
		RT:      s.spiderRT,
		Script:  x.Script,
		Lang:    x.Lang,
		Ext:     x.Ext,
		Name:    x.Name,
		BaseURL: s.PublicBase(),
	}
}

// vodDetail 统一取详情：爬虫站点走脚本，其它走采集接口。
func (s *Server) vodDetail(ctx context.Context, x *store.Site, id string) (*vod.Vod, error) {
	key := x.Name + "|" + id
	return s.detail.load(key, func() (*vod.Vod, error) {
		if sp := s.spiderOf(x); sp != nil {
			return sp.Detail(ctx, id)
		}
		return s.vods.Client.Detail(ctx, x.API, id)
	})
}

// spiderPlayResolve 爬虫的 play 方法可能直接给出直链，也可能给需要再解析的地址。
//
// 解析失败时必须把错误往外传：以前这里吞掉错误并原样返回 playURL，于是
// handleResolve 认为一切正常，回了 {"ok":true,"url":"<一个网页播放页>"}，
// 客户端拿去播放自然是一点就黑屏，日志里也看不出任何异常。
//
// 返回值里的请求头不能丢：站点的解析服务本来就靠 Referer/UA 过 tracker 校验，
// 这里要是吞掉，前端拿着"看起来正确"的直链去请求，结果必然是 403。
func (s *Server) spiderPlayResolve(ctx context.Context, x *store.Site, playURL string) (string, []string, error) {
	if IsDirect(playURL) {
		return playURL, nil, nil
	}
	return s.vods.Client.ResolveForSite(ctx, playURL, sitePlayOf(x))
}

// IsDirect 判断是否可直接播放（导出成小工具，避免 web 层关心 vod 内部细节）。
func IsDirect(u string) bool { return vod.IsDirectMedia(u) }

// setHeader 在 "Key=Value" 列表里设置一项（同名替换，不重复追加）。
func setHeader(list []string, k, v string) []string {
	prefix := k + "="
	for i, item := range list {
		if strings.HasPrefix(item, prefix) {
			list[i] = prefix + v
			return list
		}
	}
	return append(list, prefix+v)
}
