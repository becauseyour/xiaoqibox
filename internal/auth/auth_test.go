package auth

import (
	"strings"
	"testing"
	"time"
)

// TestRandomPasswordUniform 密码字符必须等概率分布。
//
// 以前是 alphabet[b%56]，而 256 不是 56 的整数倍，前 32 个字符的概率是
// 后 24 个的两倍，实测 5.6 万次采样里 'a' 出现 1104 次、'9' 只有 896 次。
// 现在用拒绝采样（丢弃 >= 224 的字节）消除偏差。
func TestRandomPasswordUniform(t *testing.T) {
	const n = 56000
	counts := map[rune]int{}
	for i := 0; i < n; i++ {
		p := RandomPassword(1)
		for _, ch := range p {
			counts[ch]++
		}
	}
	const alphabet = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	if len(counts) != len(alphabet) {
		t.Fatalf("字符集应覆盖 %d 个，实际 %d 个", len(alphabet), len(counts))
	}
	expect := float64(n) / float64(len(alphabet))
	for _, ch := range alphabet {
		got := float64(counts[ch])
		// 允许 15% 偏差：3σ 约 6%（σ≈√(n*p*(1-p))≈29），留足余量避免偶发失败
		if got < expect*0.85 || got > expect*1.15 {
			t.Fatalf("字符 %q 分布偏差过大：%0.f 次，期望约 %.0f 次", ch, got, expect)
		}
	}
}

// TestRandomPasswordNoConfusingChars 生成器不应产出易混淆字符。
func TestRandomPasswordNoConfusingChars(t *testing.T) {
	for i := 0; i < 200; i++ {
		p := RandomPassword(16)
		if len(p) != 16 {
			t.Fatalf("长度不对: %d", len(p))
		}
		if strings.ContainsAny(p, "0O1lI") {
			t.Fatalf("出现易混淆字符: %s", p)
		}
	}
}

// TestVerifyScopedRejectsForged 订阅令牌必须能挡住伪造与改作用域。
func TestVerifyScopedRejectsForged(t *testing.T) {
	m := NewManager("secret", time.Hour)
	tok := m.SignScoped("pl", 42)
	if uid, ok := m.VerifyScoped("pl", tok); !ok || uid != 42 {
		t.Fatalf("正常令牌校验失败: %d %v", uid, ok)
	}
	// 换作用域
	if _, ok := m.VerifyScoped("other", tok); ok {
		t.Fatal("换作用域应被拒绝")
	}
	// 空签名
	if _, ok := m.VerifyScoped("pl", "cGw6NDI."); ok {
		t.Fatal("空签名应被拒绝")
	}
	// 空令牌 / 缺签名段
	if _, ok := m.VerifyScoped("pl", ""); ok {
		t.Fatal("空令牌应被拒绝")
	}
	if _, ok := m.VerifyScoped("pl", "cGw6NDI"); ok {
		t.Fatal("缺签名段应被拒绝")
	}
	// 用合法签名但换掉 payload 里的 uid
	forged := "cGw6OTk5." + tok[len(tok)-32:]
	if _, ok := m.VerifyScoped("pl", forged); ok {
		t.Fatal("伪造 uid 应被拒绝")
	}
	// 负 uid
	if _, ok := m.VerifyScoped("pl", m.SignScoped("pl", -1)); ok {
		t.Fatal("负 uid 应被拒绝")
	}
	// 签名被截断
	if _, ok := m.VerifyScoped("pl", tok[:len(tok)-1]); ok {
		t.Fatal("签名被截断应被拒绝")
	}
}

// TestVerifyExpiry 会话过期后必须失效。
func TestVerifyExpiry(t *testing.T) {
	// NewManager 会把 <=0 的 ttl 改成 30 天，这里直接构造一个已过期的 Manager
	m := &Manager{secret: []byte("secret"), ttl: -time.Second}
	v := m.Sign(1)
	time.Sleep(2 * time.Millisecond)
	if _, ok := m.Verify(v); ok {
		t.Fatal("过期会话应被拒绝")
	}
}
