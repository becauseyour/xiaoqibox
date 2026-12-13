package web

import (
	"net/http"
	"net/url"
	"strings"
)

// checkSameOrigin 校验非幂等请求是否来自本站页面。
//
// 采用 Origin / Referer 同源校验，而不是给每个表单塞隐藏令牌：站内有 31
// 个 POST 表单，靠模板逐一手加既容易漏，也会把 CSRF 校验和模板耦合死。
// 浏览器对这些请求一定会带 Origin（跨站表单提交、fetch 都带），所以只要
// 校验来源主机就能挡住跨站伪造。
//
// 三个放行条件按优先级：
//  1. 幂等方法（GET/HEAD/OPTIONS）不改变状态，直接放行
//  2. 带 Origin / Referer 时，主机名必须与 Host 一致
//  3. 两者都没有时，看 Sec-Fetch-Site；不是 cross-site 就放行
//
// 第 3 条是有意留的口子：curl、播放器 SDK、TVBox 这类客户端不带来源头，
// 也根本不携带用户 Cookie，CSRF 无从谈起。若一律拒绝，等于把 API 调用
// 一起封死。
func checkSameOrigin(r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		return sameHostName(origin, r.Host)
	}
	if ref := r.Header.Get("Referer"); ref != "" {
		return sameHostName(ref, r.Host)
	}
	if strings.EqualFold(r.Header.Get("Sec-Fetch-Site"), "cross-site") {
		return false
	}
	return true
}

// sameHostName 比较两个 URL 的主机名是否一致。
//
// 只比主机名，不比协议和端口：反代场景下服务端见到的是 http、容器端口，
// 而浏览器看到的 Origin 是 https 加映射端口，严格比较会把所有正常请求
// 都判成跨站。家用部署里「同域名不同端口」的攻击面可以接受。
func sameHostName(raw, host string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	fromURL := u.Hostname()
	if fromURL == "" {
		return false
	}
	want := host
	if i := strings.LastIndexByte(want, ':'); i >= 0 && !strings.HasSuffix(want, "]") {
		// 去掉端口；IPv6 字面量形如 [::1]:8080，靠右方括号判断。
		want = want[:i]
	}
	return strings.EqualFold(fromURL, strings.Trim(want, "[]"))
}
