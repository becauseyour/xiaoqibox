package config

import (
	"os"
	"strconv"
	"strings"
)

// Config 保存全部运行时配置，均可用环境变量覆盖。
type Config struct {
	Port          string // 监听端口，默认 7812
	DataDir       string // 数据目录，默认 /app/data
	AdminUser     string // 初始管理员用户名
	AdminPassword string // 初始管理员密码；为空则随机生成并打印
	SiteName      string // 站点名称
	PublicBase    string // 对外访问基址，如 http://1.2.3.4:7812；为空自动探测
	PublicPort    string // 对外端口（NAT 映射不同端口时用）
	LiveInterval  int    // 直播自动更新间隔（小时）
	SessionSecret string // session 签名密钥；为空则用数据目录中的持久化随机值
	Debug         bool
}

func env(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return def
}

func envBool(key string, def bool) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	switch v {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	}
	return def
}

// Load 从环境变量读取配置。
func Load() *Config {
	port := env("SERVER_PORT", env("PORT", "7812"))
	return &Config{
		Port:          port,
		DataDir:       env("XQ_DATA_DIR", "/app/data"),
		AdminUser:     env("XQ_ADMIN_USER", "admin"),
		AdminPassword: strings.TrimSpace(os.Getenv("XQ_ADMIN_PASSWORD")),
		SiteName:      env("XQ_SITE_NAME", "小七影视"),
		PublicBase:    strings.TrimRight(env("XQ_PUBLIC_BASE", ""), "/"),
		PublicPort:    env("XQ_PUBLIC_PORT", ""),
		LiveInterval:  envInt("XQ_LIVE_INTERVAL_HOURS", 24),
		SessionSecret: strings.TrimSpace(os.Getenv("XQ_SESSION_SECRET")),
		Debug:         envBool("XQ_DEBUG", false),
	}
}

// BaseURL 返回供客户端订阅使用的基址；未显式配置时由调用方传入探测结果。
func (c *Config) BaseURL(detected string) string {
	if c.PublicBase != "" {
		return c.PublicBase
	}
	ip := detected
	if ip == "" {
		ip = "127.0.0.1"
	}
	p := c.PublicPort
	if p == "" {
		p = c.Port
	}
	return "http://" + ip + ":" + p
}
