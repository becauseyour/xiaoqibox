package vod

import (
	"context"
	"sort"
	"strings"
)

// SitePlay 站点的播放解析策略（由存储层的站点配置转换而来）。
type SitePlay struct {
	Kind     string // collect / tvbox / catvod
	ParseAPI string
	ParseTyp int
	ParseExt string
	Sign     SignConfig
	Ext      string
}

// ResolveForSite 按站点配置解析播放地址，返回地址与播放所需的请求头。
//
// 请求头是 "Key=Value" 形式：前端 player.js 的 parseHeaders 与 TVBox 生态
// 的 header 字段都按这个格式消费，这里统一转换，别让上游自己各写一套。
//
// 顺序：
//  1. 已是直链（.m3u8/.mp4 等）→ 原样返回
//  2. 站点配了解析服务（TVBox 形态）→ 先问解析服务，失败再走内置分享页解析
//  3. 内置分享页解析（从播放页 HTML 里抠 m3u8）
//
// 这样「采集站 + 解析服务」可以混用：同一批采集站里，需要二次解析的地址交给解析服务，
// 不需要的仍然走原来的直链逻辑，不会因为没配解析服务就整体不可用。
func (c *Client) ResolveForSite(ctx context.Context, raw string, sp *SitePlay) (string, []string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil, &ParseError{Msg: "播放地址为空"}
	}
	if IsDirectMedia(raw) {
		// 直链直接交给浏览器（带签名参数的 m3u8 也能播）
		return raw, nil, nil
	}

	// 1) 站点自带解析服务
	if sp != nil && strings.TrimSpace(sp.ParseAPI) != "" {
		parser := NewTVBoxParser()
		if res, err := parser.Parse(ctx, sp.ParseAPI, raw, sp.Sign); err == nil && res.URL != "" {
			return res.URL, HeaderList(res.Header), nil
		}
	}

	// 2) 内置分享页解析
	u, err := c.ResolvePlayWithContext(ctx, raw)
	if err != nil {
		return "", nil, err
	}
	return u, nil, nil
}

// HeaderList 把 header map 转成前端与 TVBox 通用的 "Key=Value" 列表。
//
// 以前这段转换只写在 ResolveForSite 内部，而爬虫站点走的是
// spiderPlayResolve → ResolveForSite，解析服务返回的 Referer/UA 到这里就
// 已经被丢了（tracker 校验 Referer 的源必然 403）。抽出来单独导出，
// 让所有解析入口共用同一份转换。
func HeaderList(h map[string]string) []string {
	if len(h) == 0 {
		return nil
	}
	out := make([]string, 0, len(h))
	for k, v := range h {
		out = append(out, k+"="+v)
	}
	// map 遍历顺序随机，排序保证同一请求每次返回的头顺序一致，方便排查
	sort.Strings(out)
	return out
}
