package vod

import (
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"math/rand"
	"net/url"
	"sort"
	"strings"
	"time"
)

// SignMode 解析服务要求的签名方式（TVBox 生态里常见的几种）。
type SignMode string

const (
	SignNone   SignMode = "none"   // 不需要签名
	SignAccess SignMode = "access" // access 参数：有些是已签好的整串，有些是播放地址
	SignMD5    SignMode = "md5"    // md5(参数按字典序拼接 + 密钥)，部分带时间戳
	SignToken  SignMode = "token"  // 固定 token 参数
)

// SignConfig 解析服务的签名配置。
type SignConfig struct {
	Mode      SignMode
	Key       string // md5 的密钥 / token 的 token
	KeyLast   bool   // md5 时密钥放末尾（两种写法都在用）
	Timestamp bool   // md5 时附加 &t=秒级时间戳
	AccessTpl string // access 模板，{url} 替换为播放地址
}

// Sign 返回可直接拼接的查询串（不含前导 &）。
func (cfg SignConfig) Sign(raw string) string {
	switch cfg.Mode {
	case SignAccess:
		if cfg.AccessTpl != "" {
			return "access=" + url.QueryEscape(strings.ReplaceAll(cfg.AccessTpl, "{url}", raw))
		}
		return "access=" + url.QueryEscape(raw)
	case SignToken:
		return "token=" + url.QueryEscape(cfg.Key)
	case SignMD5:
		return md5Sign(raw, cfg)
	}
	return ""
}

// Md5SignOf 计算 md5 签名，供解析服务检测与调用方复用。
func Md5SignOf(raw, key string, keyLast bool) string {
	return md5Sign(raw, SignConfig{Mode: SignMD5, Key: key, KeyLast: keyLast})
}

// SignFor 按配置生成签名串（空配置返回空串）。
func (cfg SignConfig) SignFor(raw string) string { return cfg.Sign(raw) }

func md5Sign(raw string, cfg SignConfig) string {
	params := map[string]string{}
	if i := strings.Index(raw, "?"); i >= 0 {
		if vs, err := url.ParseQuery(raw[i+1:]); err == nil {
			for k, v := range vs {
				if len(v) > 0 {
					params[k] = v[0]
				}
			}
		}
	}
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var sb strings.Builder
	if !cfg.KeyLast {
		sb.WriteString(cfg.Key)
	}
	for _, k := range keys {
		sb.WriteString(k)
		sb.WriteString("=")
		sb.WriteString(params[k])
	}
	if cfg.KeyLast {
		sb.WriteString(cfg.Key)
	}
	sum := md5.Sum([]byte(sb.String()))
	out := "sign=" + hex.EncodeToString(sum[:])
	if cfg.Timestamp {
		out += fmt.Sprintf("&t=%d", time.Now().Unix())
	}
	return out
}

// randomUA 部分站点要求随机 UA，避免被当成脚本拦掉。
func randomUA() string {
	uas := []string{
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/122.0.0.0 Safari/537.36",
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Safari/605.1.15",
		"Mozilla/5.0 (Linux; Android 13) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/121.0.0.0 Mobile Safari/537.36",
	}
	return uas[rand.Intn(len(uas))]
}
