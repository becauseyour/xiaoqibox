package web

import (
	"net/http"
	"net/url"
	"strings"
	"time"
)

// 自我体检：确认生成的订阅地址在外网真的能打开。
//
// 为什么要做：订阅地址里的 IP 是靠「出口公网 IP」探测出来的，一旦服务器在 NAT /
// 反代 / 端口映射后面，探测到的 IP 和实际能访问的 IP 可能不一致——用户拿到的地址
// 在电视上打不开，但在服务器本机用 curl 却是 200，极难排查。这里从服务端自己往外
// 请求一次自己的公网地址，能通才算真的可用。

// SelfCheck 体检结果。
type SelfCheck struct {
	OK       bool   `json:"ok"`
	Base     string `json:"base"`      // 当前使用的基址
	Mode     string `json:"mode"`      // 固定 / 自动探测
	HTTPCode int    `json:"http_code"` // 回环请求自己的状态码
	Millis   int64  `json:"ms"`
	Hint     string `json:"hint"` // 结论与建议
	Compare  string `json:"compare"`
}

// handleAdminSelfCheck 管理端「检查订阅地址」。
func (s *Server) handleAdminSelfCheck(c *Ctx) {
	base := s.PublicBase()
	mode := "自动探测出口 IP"
	if strings.TrimSpace(s.cfg.PublicBase) != "" {
		mode = "固定地址（XQ_PUBLIC_BASE）"
	}

	res := SelfCheck{Base: base, Mode: mode}

	// 1) 服务端请求自己的公网地址，看能不能通
	start := time.Now()
	cl := &http.Client{Timeout: 8 * time.Second}
	req, err := http.NewRequestWithContext(c.R.Context(), http.MethodGet, base+"/health", nil)
	if err == nil {
		req.Header.Set("User-Agent", "xiaoqibox-selfcheck")
		resp, derr := cl.Do(req)
		if derr == nil {
			resp.Body.Close()
			res.HTTPCode = resp.StatusCode
		} else {
			res.Hint = "请求自己的公网地址失败：" + trimErrText(derr.Error())
		}
	}
	res.Millis = time.Since(start).Milliseconds()

	// 2) 对比：客户端实际访问进来用的 Host（浏览器地址栏里的那个）
	if h := c.R.Host; h != "" {
		if u, perr := url.Parse(base); perr == nil && u.Host != "" && u.Host != h {
			res.Compare = "你当前用 " + h + " 访问，但订阅地址生成的是 " + u.Host +
				"。如果两者都能从外网打开就没问题；如果只有前者能开，请设置 XQ_PUBLIC_BASE。"
		}
	}

	// 3) 给结论
	switch {
	case res.HTTPCode == http.StatusOK:
		res.OK = true
		if res.Hint == "" {
			res.Hint = "订阅地址可用（服务端从公网侧访问自己成功）"
		}
		if res.Compare != "" {
			res.Hint += "；" + res.Compare
		}
	case res.HTTPCode != 0:
		res.Hint = "订阅地址能连上但返回 " + http.StatusText(res.HTTPCode) +
			"（" + itoa(res.HTTPCode) + "），检查反向代理是否透传 /health"
	default:
		if res.Hint == "" {
			res.Hint = "服务端访问自己的公网地址失败——多半是端口没在外网放行，" +
				"或服务器在 NAT 后面导致探测到的 IP 不正确。建议设置 XQ_PUBLIC_BASE 为实际的公网地址。"
		}
	}
	writeJSON(c, http.StatusOK, res)
}

// trimErrText 把底层网络错误压成一句人话。
func trimErrText(s string) string {
	switch {
	case strings.Contains(s, "connection refused"):
		return "连接被拒绝（端口没放行，或服务没监听在这个地址上）"
	case strings.Contains(s, "timeout"), strings.Contains(s, "deadline"):
		return "连接超时（端口被防火墙挡住，或 IP 不对）"
	case strings.Contains(s, "no such host"):
		return "域名解析失败（XQ_PUBLIC_BASE 写错了）"
	case strings.Contains(s, "network is unreachable"):
		return "网络不可达（服务器没有外网出口）"
	}
	return s
}
