package vod

import (
	"context"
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

// ResolveForSite 按站点配置解析播放地址。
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
	headers := []string{}
	if IsDirectMedia(raw) {
		// 直链直接交给浏览器（带签名参数的 m3u8 也能播）
		return raw, headers, nil
	}

	// 1) 站点自带解析服务
	if sp != nil && strings.TrimSpace(sp.ParseAPI) != "" {
		parser := NewTVBoxParser()
		if res, err := parser.Parse(ctx, sp.ParseAPI, raw, sp.Sign); err == nil && res.URL != "" {
			for k, v := range res.Header {
				headers = append(headers, k+"="+v)
			}
			return res.URL, headers, nil
		}
	}

	// 2) 内置分享页解析
	u, err := c.ResolvePlayWithContext(ctx, raw)
	if err != nil {
		return "", nil, err
	}
	return u, headers, nil
}
