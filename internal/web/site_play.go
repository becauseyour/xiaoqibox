package web

import (
	"strconv"
	"strings"

	"github.com/becauseyour/xiaoqibox/internal/store"
	"github.com/becauseyour/xiaoqibox/internal/vod"
)

// sitePlayOf 把存储层的站点配置转成解析策略。
func sitePlayOf(x *store.Site) *vod.SitePlay {
	if x == nil {
		return nil
	}
	return &vod.SitePlay{
		Kind:     x.Kind,
		ParseAPI: x.ParseAPI,
		ParseTyp: x.ParseType,
		ParseExt: x.ParseExt,
		Ext:      x.Ext,
		Sign:     signConfigOf(x),
	}
}

// signConfigOf 解析站点里配置的签名方式。
func signConfigOf(x *store.Site) vod.SignConfig {
	mode := vod.SignMode(strings.TrimSpace(x.ParseSign))
	switch mode {
	case vod.SignAccess, vod.SignMD5, vod.SignToken:
	case vod.SignNone:
		return vod.SignConfig{}
	default:
		return vod.SignConfig{}
	}
	cfg := vod.SignConfig{Mode: mode, Key: strings.TrimSpace(x.ParseKey), KeyLast: true}
	// 约定：密钥以 * 结尾表示放在前面，以 ! 结尾表示带时间戳，允许组合
	for {
		switch {
		case strings.HasSuffix(cfg.Key, "*"):
			cfg.KeyLast = false
			cfg.Key = strings.TrimSuffix(cfg.Key, "*")
		case strings.HasSuffix(cfg.Key, "!"):
			cfg.Timestamp = true
			cfg.Key = strings.TrimSuffix(cfg.Key, "!")
		default:
			return cfg
		}
	}
}

// atoiSafe 宽松转整数。
func atoiSafe(s string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(s))
	return n
}
