package ipgeo

import (
	"context"
	"os"
	"testing"
)

func TestLookupLocal(t *testing.T) {
	cases := map[string]string{
		"127.0.0.1":   "本机",
		"::1":         "本机",
		"192.168.1.1": "内网",
		"10.0.0.1":    "内网",
		"172.16.0.1":  "内网",
		"169.254.1.1": "内网",
		"224.0.0.1":   "保留地址",
		"not-an-ip":   "",
		"8.8.8.8":     "",
	}
	for ip, want := range cases {
		if got := LookupLocal(ip); got != want {
			t.Errorf("LookupLocal(%q) = %q, want %q", ip, got, want)
		}
	}
}

func TestLookupUsesLocalFirst(t *testing.T) {
	// 本地地址不应触发任何网络请求；即使把查询接口指向必然失败的地址也一样。
	t.Setenv("XQ_IPGEO_URL", "http://127.0.0.1:1/{ip}")
	if got := Lookup(context.Background(), "192.168.0.9"); got != "内网" {
		t.Errorf("内网 IP 归属地 = %q, want 内网", got)
	}
}

func TestLookupUnknownOnFailure(t *testing.T) {
	t.Setenv("XQ_IPGEO_URL", "http://127.0.0.1:1/{ip}")
	// 用公网 IP 走不到本地判断，接口必然失败，应安全降级。
	cache = map[string]entry{}
	if got := Lookup(context.Background(), "1.1.1.1"); got != unknownText {
		t.Errorf("失败时应返回 %q, 实际 %q", unknownText, got)
	}
	_ = os.Getenv("XQ_IPGEO_URL")
}
