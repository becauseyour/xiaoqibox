package config

import (
	"net/url"
	"os"
	"strconv"
	"strings"
)

// Config 保存全部运行时配置，均可用环境变量覆盖。
type Config struct {
	Port          string // 监听端口，默认 7812
	DataDir       string // 数据目录，默认 /app/data
	AdminUser     string // 初始管理员用户名
	AdminPassword string // 初始管理员密码；未设置时统一用 admin（登录后会提醒修改）
	SiteName      string // 站点名称
	PublicBase    string // 对外访问基址，如 http://1.2.3.4:7812；为空自动探测
	PublicPort    string // 对外端口（NAT 映射不同端口时用）
	LiveInterval  int    // 直播自动更新间隔（小时）
	SessionSecret string // session 签名密钥；为空则用数据目录中的持久化随机值
	Debug         bool
	LogLevel      string // 日志级别：debug/info/warn/error
	TrustProxy    bool   // 是否信任 X-Forwarded-* 头（仅反代场景开启）
	RateLimit     int    // 单 IP 每分钟请求上限，0 表示关闭限流

	// 指标端点访问控制
	MetricsPublic bool   // 完全公开 /metrics
	MetricsToken  string // 非空时可用 Bearer token 访问

	// 爬虫运行时
	SpiderNode   string // node 可执行文件（默认 node）
	SpiderPython string // python 可执行文件（默认 python3）
	SpiderDocker string // 本机没有解释器时，用 docker 借容器执行（如 /usr/bin/docker）
	SpiderImage  string // 借容器执行时使用的镜像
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

// envIntNonNegative 与 envInt 相同，但允许 0。用于「0 表示关闭」这类开关。
func envIntNonNegative(key string, def int) int {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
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
		LogLevel:      env("XQ_LOG_LEVEL", "info"),
		TrustProxy:    envBool("XQ_TRUST_PROXY", false),
		RateLimit:     envIntNonNegative("XQ_RATE_LIMIT", 60),
		MetricsPublic: envBool("XQ_METRICS_PUBLIC", false),
		MetricsToken:  strings.TrimSpace(os.Getenv("XQ_METRICS_TOKEN")),
		SpiderNode:    env("XQ_SPIDER_NODE", "node"),
		SpiderPython:  env("XQ_SPIDER_PYTHON", "python3"),
		SpiderDocker:  strings.TrimSpace(os.Getenv("XQ_SPIDER_DOCKER")),
		SpiderImage:   env("XQ_SPIDER_IMAGE", "node:22-alpine"),
	}
}

// SpiderDir 爬虫脚本与 SDK 目录（放在数据卷内，升级不丢）。
func (c *Config) SpiderDir() string { return c.DataDir + "/spiders" }

// SpiderNodeBin node 可执行文件。
func (c *Config) SpiderNodeBin() string { return c.SpiderNode }

// SpiderPythonBin python 可执行文件。
func (c *Config) SpiderPythonBin() string { return c.SpiderPython }

// SpiderDockerBin 借容器执行时使用的 docker 路径。
func (c *Config) SpiderDockerBin() string { return c.SpiderDocker }

// SpiderImageRef 借容器执行时使用的镜像。
func (c *Config) SpiderImageRef() string { return c.SpiderImage }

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
	if p == "" {
		return "http://" + ip
	}
	return "http://" + ip + ":" + p
}

// 直播更新间隔的合理区间。上限按 30 天算，再长基本等于关掉自动更新。
const (
	MinLiveInterval = 1
	MaxLiveInterval = 720
)

// Validate 校验配置，把明显非法的取值修正为安全默认值。
//
// 返回的告警交给调用方打日志。策略是「能修就修」，不因为一个环境变量写错
// 就让服务起不来——这套东西多半跑在家用 NAS 或小主机上，起不来比带着可
// 知的瑕疵继续运行更难处理，用户也不容易自查。
func (c *Config) Validate() []string {
	var warns []string

	if !validPort(c.Port) {
		warns = append(warns, "SERVER_PORT="+c.Port+" 不是合法端口（1-65535），已回落为 7812")
		c.Port = "7812"
	}
	if c.PublicPort != "" && !validPort(c.PublicPort) {
		warns = append(warns, "XQ_PUBLIC_PORT="+c.PublicPort+" 不是合法端口，已忽略")
		c.PublicPort = ""
	}
	if c.LiveInterval < MinLiveInterval {
		warns = append(warns, "XQ_LIVE_INTERVAL_HOURS 过小，已回落为 1 小时")
		c.LiveInterval = MinLiveInterval
	}
	if c.LiveInterval > MaxLiveInterval {
		warns = append(warns, "XQ_LIVE_INTERVAL_HOURS 过大，已回落为 720 小时")
		c.LiveInterval = MaxLiveInterval
	}
	if c.PublicBase != "" && !validBaseURL(c.PublicBase) {
		warns = append(warns, "XQ_PUBLIC_BASE="+c.PublicBase+" 不是合法 URL（需 http:// 或 https:// 开头且带主机名），已忽略")
		c.PublicBase = ""
	}
	switch strings.ToLower(strings.TrimSpace(c.LogLevel)) {
	case "debug", "info", "warn", "warning", "error", "":
	default:
		warns = append(warns, "XQ_LOG_LEVEL="+c.LogLevel+" 无法识别，已回落为 info")
		c.LogLevel = "info"
	}
	return warns
}

func validPort(s string) bool {
	n, err := strconv.Atoi(s)
	return err == nil && n >= 1 && n <= 65535
}

func validBaseURL(s string) bool {
	u, err := url.Parse(s)
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	return u.Host != ""
}
