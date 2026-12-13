package live

import "testing"

// TestIsPrivateURLCovers 内网/保留地址必须被拦住，公网地址不能被误伤。
//
// 原实现只用一条 IPv4 点分十进制的正则，下面这些全是同一批地址的合法写法，
// 却都被当成公网放行：
//
//	http://2130706433/      十进制整数形式的 127.0.0.1
//	http://0x7f000001/      十六进制形式的 127.0.0.1
//	http://127.1/           省略段的 127.0.0.1
//	http://[::1]/           IPv6 回环
//	http://[fe80::1]/       IPv6 链路本地
//	http://[fd00::1]/       IPv6 ULA（唯一本地地址）
//
// 后果是测速时要么必然超时、白占一个并发名额，要么真的探到了内网机器。
func TestIsPrivateURLCovers(t *testing.T) {
	blocked := []string{
		// IPv4 点分十进制
		"http://127.0.0.1/x.m3u8",
		"http://10.0.0.1/x.m3u8",
		"http://172.16.0.1/x.m3u8",
		"http://172.31.255.254/x.m3u8",
		"http://192.168.1.1/x.m3u8",
		"http://169.254.1.1/x.m3u8",
		"http://0.0.0.0/x.m3u8",
		"http://100.64.0.1/x.m3u8",    // CGNAT 段
		"http://100.127.255.1/x.m3u8", // CGNAT 上界
		"http://255.255.255.255/x.m3u8",
		"http://224.0.0.1/x.m3u8", // 组播

		// 同一个地址的非标准写法
		"http://2130706433/x.m3u8",
		"http://0x7f000001/x.m3u8",
		"http://017700000001/x.m3u8",
		"http://127.1/x.m3u8",
		"http://127.0.1/x.m3u8",

		// IPv6
		"http://[::1]/x.m3u8",
		"http://[::]/x.m3u8",
		"http://[fe80::1]/x.m3u8",
		"http://[fd00::1]/x.m3u8",
		"http://[fc00::1]/x.m3u8",

		// 容器/内网短名
		"http://localhost/x.m3u8",
		"http://app.localhost/x.m3u8",
		"http://host.docker.internal/x.m3u8",
		"http://printer.local/x.m3u8",
		"http://svc.cluster.local/x.m3u8",
	}
	for _, u := range blocked {
		if !isPrivateURL(u) {
			t.Errorf("应判为内网但被放行: %s", u)
		}
	}

	allowed := []string{
		"http://8.8.8.8/x.m3u8",
		"https://cdn.example.com/live/1.m3u8",
		"https://1.1.1.1/x.m3u8",
		"http://[2400:3200::1]/x.m3u8",  // 公网 IPv6
		"http://172.32.0.1/x.m3u8",      // 紧邻 172.16/12 之外
		"http://100.63.255.1/x.m3u8",    // 紧邻 CGNAT 之外
		"http://239.255.255.250/x.m3u8", // 239/8 是组播，仍应拦
	}
	for _, u := range allowed[:6] {
		if isPrivateURL(u) {
			t.Errorf("公网地址被误判为内网: %s", u)
		}
	}
	if !isPrivateURL(allowed[6]) {
		t.Errorf("组播地址应被拦截: %s", allowed[6])
	}
}

// TestParseObfuscatedIPv4 各种整数写法都要还原成正确的 IPv4。
func TestParseObfuscatedIPv4(t *testing.T) {
	cases := map[string]string{
		"2130706433":   "127.0.0.1",
		"0x7f000001":   "127.0.0.1",
		"017700000001": "127.0.0.1",
		"127.1":        "127.0.0.1",
		"127.0.1":      "127.0.0.1",
		"3232235777":   "192.168.1.1",
		"16909060":     "1.2.3.4",
	}
	for in, want := range cases {
		ip := parseObfuscatedIPv4(in)
		if ip == nil {
			t.Errorf("%s 应能还原，实际 nil", in)
			continue
		}
		if ip.String() != want {
			t.Errorf("%s 还原成 %s，期望 %s", in, ip.String(), want)
		}
	}
	// 超范围应返回 nil，不能 panic
	for _, bad := range []string{"", "999.1.1.1", "1.2.3.4.5", "a.b.c.d", "0xGG"} {
		if ip := parseObfuscatedIPv4(bad); ip != nil {
			t.Errorf("%q 不该被还原，实际 %s", bad, ip)
		}
	}
}
