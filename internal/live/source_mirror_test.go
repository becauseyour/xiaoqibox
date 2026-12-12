package live

import (
	"strings"
	"testing"
)

func TestGithubRawMirrors(t *testing.T) {
	raw := "https://raw.githubusercontent.com/vbskycn/iptv/master/tv/iptv4.m3u"
	got := githubRawMirrors(raw)
	if len(got) != 4 {
		t.Fatalf("期望 4 个候选，实际 %d: %v", len(got), got)
	}
	if got[0] != raw {
		t.Fatalf("首个候选应为原地址，实际 %s", got[0])
	}
	if !strings.Contains(got[1], "cdn.jsdelivr.net/gh/vbskycn/iptv@master/tv/iptv4.m3u") {
		t.Fatalf("jsdelivr 镜像不对: %s", got[1])
	}
	if !strings.HasPrefix(got[2], "https://gh-proxy.com/https://raw.githubusercontent.com/") {
		t.Fatalf("gh-proxy 镜像不对: %s", got[2])
	}
	// 非 GitHub 地址不应被改写
	custom := "https://example.com/my.m3u"
	if g := githubRawMirrors(custom); len(g) != 1 || g[0] != custom {
		t.Fatalf("自建源被错误改写: %v", g)
	}
}
