package config

import "testing"

func TestValidateAcceptsGoodConfig(t *testing.T) {
	c := &Config{
		Port:         "7812",
		PublicPort:   "8888",
		PublicBase:   "https://tv.example.com",
		LiveInterval: 24,
		LogLevel:     "info",
	}
	if warns := c.Validate(); len(warns) != 0 {
		t.Fatalf("合法配置不应告警，得到 %v", warns)
	}
}

func TestValidateFixesBadPort(t *testing.T) {
	for _, bad := range []string{"", "0", "70000", "abc", "-1"} {
		c := &Config{Port: bad, LiveInterval: 24, LogLevel: "info"}
		warns := c.Validate()
		if c.Port != "7812" {
			t.Fatalf("端口 %q 应回落为 7812，得到 %q", bad, c.Port)
		}
		if len(warns) == 0 {
			t.Fatalf("端口 %q 非法时应有告警", bad)
		}
	}
}

func TestValidateFixesBadPublicPort(t *testing.T) {
	c := &Config{Port: "7812", PublicPort: "99999", LiveInterval: 24, LogLevel: "info"}
	warns := c.Validate()
	if c.PublicPort != "" {
		t.Fatalf("非法对外端口应被清空，得到 %q", c.PublicPort)
	}
	if len(warns) != 1 {
		t.Fatalf("应有 1 条告警，得到 %d 条：%v", len(warns), warns)
	}
}

func TestValidateClampsLiveInterval(t *testing.T) {
	c := &Config{Port: "7812", LiveInterval: 0, LogLevel: "info"}
	c.Validate()
	if c.LiveInterval != MinLiveInterval {
		t.Fatalf("过小间隔应夹到 %d，得到 %d", MinLiveInterval, c.LiveInterval)
	}

	c = &Config{Port: "7812", LiveInterval: 100000, LogLevel: "info"}
	c.Validate()
	if c.LiveInterval != MaxLiveInterval {
		t.Fatalf("过大间隔应夹到 %d，得到 %d", MaxLiveInterval, c.LiveInterval)
	}
}

func TestValidateRejectsBadBaseURL(t *testing.T) {
	for _, bad := range []string{"example.com", "ftp://x", "http://", "://x"} {
		c := &Config{Port: "7812", PublicBase: bad, LiveInterval: 24, LogLevel: "info"}
		warns := c.Validate()
		if c.PublicBase != "" {
			t.Fatalf("非法基址 %q 应被清空，得到 %q", bad, c.PublicBase)
		}
		if len(warns) == 0 {
			t.Fatalf("基址 %q 非法时应有告警", bad)
		}
	}
}

func TestValidateAcceptsBaseURLVariants(t *testing.T) {
	for _, good := range []string{
		"http://1.2.3.4:7812",
		"https://tv.example.com",
		"http://nas.local:8080",
		"https://tv.example.com/sub",
	} {
		c := &Config{Port: "7812", PublicBase: good, LiveInterval: 24, LogLevel: "info"}
		if warns := c.Validate(); len(warns) != 0 {
			t.Fatalf("合法基址 %q 不应告警，得到 %v", good, warns)
		}
		if c.PublicBase != good {
			t.Fatalf("合法基址 %q 不应被改动，得到 %q", good, c.PublicBase)
		}
	}
}

func TestValidateFixesBadLogLevel(t *testing.T) {
	c := &Config{Port: "7812", LiveInterval: 24, LogLevel: "verbose"}
	warns := c.Validate()
	if c.LogLevel != "info" {
		t.Fatalf("无法识别的级别应回落为 info，得到 %q", c.LogLevel)
	}
	if len(warns) != 1 {
		t.Fatalf("应有 1 条告警，得到 %v", warns)
	}
}

func TestValidateKeepsRecognizedLogLevels(t *testing.T) {
	for _, lv := range []string{"debug", "info", "warn", "warning", "error", "DEBUG"} {
		c := &Config{Port: "7812", LiveInterval: 24, LogLevel: lv}
		if warns := c.Validate(); len(warns) != 0 {
			t.Fatalf("级别 %q 不应告警，得到 %v", lv, warns)
		}
	}
}

func TestBaseURLPrefersExplicit(t *testing.T) {
	c := &Config{PublicBase: "https://a.example.com", Port: "7812"}
	if got := c.BaseURL("1.2.3.4"); got != "https://a.example.com" {
		t.Fatalf("应优先使用显式基址，得到 %q", got)
	}
}

func TestBaseURLFallsBackToPort(t *testing.T) {
	c := &Config{Port: "7812"}
	if got := c.BaseURL("1.2.3.4"); got != "http://1.2.3.4:7812" {
		t.Fatalf("应按探测 IP 加监听端口拼装，得到 %q", got)
	}
}

func TestBaseURLUsesPublicPort(t *testing.T) {
	c := &Config{Port: "7812", PublicPort: "8888"}
	if got := c.BaseURL("1.2.3.4"); got != "http://1.2.3.4:8888" {
		t.Fatalf("应使用对外端口，得到 %q", got)
	}
}

func TestBaseURLWithoutIP(t *testing.T) {
	c := &Config{Port: "7812"}
	if got := c.BaseURL(""); got != "http://127.0.0.1:7812" {
		t.Fatalf("探测不到 IP 时应回落 127.0.0.1，得到 %q", got)
	}
}
