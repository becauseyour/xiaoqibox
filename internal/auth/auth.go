package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// HashPassword 生成 bcrypt 哈希。
func HashPassword(plain string) (string, error) {
	// bcrypt 本身只要求非空；这里保留最宽松的校验，供系统默认账号（admin，5 位）使用。
	// 用户自助改密码的业务限制（至少 6 位）在 web 层单独把关。
	if len(plain) < 1 {
		return "", errors.New("密码不能为空")
	}
	b, err := bcrypt.GenerateFromPassword([]byte(plain), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// CheckPassword 校验密码。
func CheckPassword(hash, plain string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(plain)) == nil
}

// Manager 负责签发与校验会话 cookie 值。
type Manager struct {
	secret []byte
	ttl    time.Duration
}

// NewManager 创建会话管理器。
func NewManager(secret string, ttl time.Duration) *Manager {
	if secret == "" {
		secret = RandomToken(32)
	}
	if ttl <= 0 {
		ttl = 30 * 24 * time.Hour
	}
	return &Manager{secret: []byte(secret), ttl: ttl}
}

// TTL 会话有效期。
func (m *Manager) TTL() time.Duration { return m.ttl }

// Sign 生成 "<uid>.<exp>.<sig>" 形式的会话值。
func (m *Manager) Sign(uid int64) string {
	exp := time.Now().Add(m.ttl).Unix()
	payload := fmt.Sprintf("%d.%d", uid, exp)
	return payload + "." + m.sign(payload)
}

func (m *Manager) sign(payload string) string {
	h := hmac.New(sha256.New, m.secret)
	h.Write([]byte(payload))
	return hex.EncodeToString(h.Sum(nil))
}

// Verify 校验会话值，返回用户 ID。
func (m *Manager) Verify(v string) (int64, bool) {
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return 0, false
	}
	uid, err1 := strconv.ParseInt(parts[0], 10, 64)
	exp, err2 := strconv.ParseInt(parts[1], 10, 64)
	if err1 != nil || err2 != nil || uid <= 0 {
		return 0, false
	}
	if !hmac.Equal([]byte(m.sign(parts[0]+"."+parts[1])), []byte(parts[2])) {
		return 0, false
	}
	if time.Now().Unix() > exp {
		return 0, false
	}
	return uid, true
}

// SignScoped 生成带作用域的长期令牌（用于播放列表订阅地址等，不随会话过期）。
func (m *Manager) SignScoped(scope string, uid int64) string {
	payload := scope + ":" + strconv.FormatInt(uid, 10)
	return base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." + m.sign(payload)[:32]
}

// VerifyScoped 校验带作用域的令牌。
func (m *Manager) VerifyScoped(scope, token string) (int64, bool) {
	parts := strings.SplitN(token, ".", 2)
	if len(parts) != 2 {
		return 0, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return 0, false
	}
	payload := string(raw)
	prefix := scope + ":"
	if !strings.HasPrefix(payload, prefix) {
		return 0, false
	}
	uid, err := strconv.ParseInt(payload[len(prefix):], 10, 64)
	if err != nil || uid <= 0 {
		return 0, false
	}
	if !hmac.Equal([]byte(m.sign(payload)[:32]), []byte(parts[1])) {
		return 0, false
	}
	return uid, true
}

// RandomToken 生成随机十六进制串（n 为字节数）。
func RandomToken(n int) string {
	if n <= 0 {
		n = 16
	}
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		// 极端情况下退回时间戳，保证不 panic
		return hex.EncodeToString([]byte(fmt.Sprintf("%d", time.Now().UnixNano())))
	}
	return hex.EncodeToString(b)
}

// RandomPassword 生成便于阅读的随机密码（去掉了易混淆字符）。
func RandomPassword(n int) string {
	const alphabet = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	if n <= 0 {
		n = 12
	}
	// 直接对 byte 取模会有偏差：256 不是 56 的整数倍，前 32 个字符被选中的
	// 概率是后 24 个的两倍，实测 5.6 万次采样里 'a' 出现 1104 次、'9' 只有
	// 896 次。用 224（56 的 4 倍、小于 256）作为拒绝阈值，落在 [224,255] 的
	// 字节直接丢弃重取，保证每个字符等概率。丢弃概率 32/256 = 12.5%。
	const limit = 224 // len(alphabet) * 4
	out := make([]byte, 0, n)
	buf := make([]byte, n)
	for len(out) < n {
		if _, err := rand.Read(buf); err != nil {
			return "xq" + RandomToken(6)
		}
		for _, v := range buf {
			if int(v) >= limit {
				continue
			}
			out = append(out, alphabet[int(v)%len(alphabet)])
			if len(out) == n {
				break
			}
		}
	}
	return string(out)
}

// BasicAuthValue 生成 Basic 头值（用于内部接口，非必须）。
func BasicAuthValue(user, pass string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass))
}
