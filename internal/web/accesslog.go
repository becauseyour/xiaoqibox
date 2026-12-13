package web

import (
	"crypto/rand"
	"encoding/hex"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/becauseyour/xiaoqibox/internal/logx"
	"github.com/becauseyour/xiaoqibox/internal/metrics"
)

// statusWriter 记录响应状态码与字节数，供访问日志使用。
//
// 包装后仍透传原始 ResponseWriter：http.ResponseController 依赖 Unwrap
// 找到底层连接，像 writeTextBody 里的 gzip writer 也只关心 Write。
type statusWriter struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (w *statusWriter) WriteHeader(code int) {
	// 只认第一次 WriteHeader：handler 重复调用时以首次为准，
	// 这与 net/http 的实际行为一致，避免日志里的状态码和真实响应不符。
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(b)
	w.bytes += n
	return n, err
}

// Unwrap 供 http.ResponseController 取回原始 ResponseWriter。
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Flush 保留 Flusher 能力，防止将来加流式响应时断言失败。
func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// requestID 取客户端传入的请求 ID，没有就生成一个短随机串。
//
// 反向代理（Nginx、Traefik）通常会带 X-Request-Id，沿用它可以把
// 用户体验到的报错和上游日志对上。长度做上限，避免有人塞超长头。
func requestID(r *http.Request) string {
	if v := r.Header.Get("X-Request-Id"); v != "" && len(v) <= 64 {
		return v
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return ""
	}
	return hex.EncodeToString(b[:])
}

// accessLog 输出一条结构化访问日志。
//
// 只记路径不记查询串：订阅接口的 token、搜索关键字都在 query 里，
// 原样落盘等于把凭据写进日志文件。deny 说明这条请求为何被拒（跨站来源、
// 需要登录、权限不足等），排查时比单看状态码有用得多。
func accessLog(r *http.Request, sw *statusWriter, rid string, start time.Time, uid int64, deny string, trustProxy bool) {
	status := sw.status
	if status == 0 {
		// handler 没写任何内容就返回，net/http 会补 200。
		status = http.StatusOK
	}
	cost := time.Since(start)
	// 指标使用模板化路径，避免 /sub/xxx、/live/123.m3u 这类带参路径
	// 把时间序列撑爆。
	metrics.Observe(r.Method, normalizePath(r.URL.Path), status, cost)
	f := logx.Fields{
		"method": r.Method,
		"path":   r.URL.Path,
		"status": status,
		"bytes":  sw.bytes,
		"cost":   cost,
		"ip":     clientIP(r, trustProxy),
		"rid":    rid,
	}
	if uid > 0 {
		f["uid"] = uid
	}
	if deny != "" {
		f["deny"] = deny
	}
	switch {
	case status >= 500:
		logx.Errorf("请求处理失败", f)
	case status >= 400 && status != http.StatusNotFound:
		// 404 多为扫描器探测，压到 info 以下，避免刷屏。
		logx.Warnf("请求被拒绝", f)
	case cost > 2*time.Second:
		logx.Warnf("请求耗时过长", f)
	default:
		logx.Infof("请求完成", f)
	}
}

// normalizePath 把带参数的路径归一化成固定模板。
//
// /sub/{slug}.m3u、/live/{id}.m3u、/epg/{name}.xml 里的参数对每个用户都
// 不同，直接拿去当指标标签，时间序列会随用户数无限增长，最后把监控
// 存储打满。这里只保留路径骨架。
func normalizePath(p string) string {
	switch {
	case strings.HasPrefix(p, "/sub/"):
		return "/sub/{slug}"
	case strings.HasPrefix(p, "/live/"):
		return "/live/{id}.m3u"
	case strings.HasPrefix(p, "/epg/"):
		return "/epg/{name}.xml"
	case strings.HasPrefix(p, "/static/"):
		return "/static/{file}"
	}
	return p
}

// clientIP 提取客户端 IP，与 Ctx.IP 保持一致的取值顺序。
// clientIP 取客户端地址。
//
// X-Forwarded-For 是客户端可以随便写的头。无条件信任它的后果很直接：
// 每次请求换一个假 IP，就能同时绕过按 IP 的限流和登录失败锁定，把
// 5 次锁 10 分钟的防线变成摆设。所以只有显式开启 XQ_TRUST_PROXY
// （确认前面挂了自己的反向代理）时才读这些头，否则一律用 TCP 对端地址。
func clientIP(r *http.Request, trustProxy bool) string {
	if trustProxy {
		if v := r.Header.Get("X-Forwarded-For"); v != "" {
			if i := strings.IndexByte(v, ','); i >= 0 {
				return strings.TrimSpace(v[:i])
			}
			return strings.TrimSpace(v)
		}
		if v := r.Header.Get("X-Real-IP"); v != "" {
			return strings.TrimSpace(v)
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
