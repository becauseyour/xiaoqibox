package web

import (
	"fmt"
	"html/template"
	"math"
	"strings"

	"github.com/becauseyour/xiaoqibox/internal/live"
	"time"
)

func templateFuncs() template.FuncMap {
	return template.FuncMap{
		"fmtTime": func(ts int64) string {
			if ts <= 0 {
				return "-"
			}
			return time.Unix(ts, 0).Format("2006-01-02 15:04")
		},
		"fmtDate": func(ts int64) string {
			if ts <= 0 {
				return "-"
			}
			return time.Unix(ts, 0).Format("2006-01-02")
		},
		"fmtAgo": func(ts int64) string {
			if ts <= 0 {
				return "-"
			}
			d := time.Since(time.Unix(ts, 0))
			switch {
			case d < time.Minute:
				return "刚刚"
			case d < time.Hour:
				return fmt.Sprintf("%d 分钟前", int(d.Minutes()))
			case d < 24*time.Hour:
				return fmt.Sprintf("%d 小时前", int(d.Hours()))
			case d < 30*24*time.Hour:
				return fmt.Sprintf("%d 天前", int(d.Hours()/24))
			default:
				return time.Unix(ts, 0).Format("2006-01-02")
			}
		},
		"truncate": func(s string, n int) string {
			r := []rune(strings.TrimSpace(s))
			if len(r) <= n {
				return string(r)
			}
			return string(r[:n]) + "…"
		},
		"initial": func(s string) string {
			s = strings.TrimSpace(s)
			if s == "" {
				return "?"
			}
			return strings.ToUpper(string([]rune(s)[0]))
		},
		"add": func(a, b int) int { return a + b },
		"sub": func(a, b int) int { return a - b },
		"seq": func(n int) []int {
			if n <= 0 || n > 500 {
				return nil
			}
			out := make([]int, n)
			for i := range out {
				out[i] = i + 1
			}
			return out
		},
		"percent": func(a, b int) int {
			if b <= 0 {
				return 0
			}
			return int(math.Round(float64(a) * 100 / float64(b)))
		},
		"defaultStr": func(s, def string) string {
			if strings.TrimSpace(s) == "" {
				return def
			}
			return s
		},
		"hasPrefix": strings.HasPrefix,
		"srcStat": func(list []live.SourceStat, name string) live.SourceStat {
			for _, x := range list {
				if x.Name == name {
					return x
				}
			}
			return live.SourceStat{Name: name}
		},
		"has": func(list []string, v string) bool {
			for _, x := range list {
				if x == v {
					return true
				}
			}
			return false
		},
		"hasID": func(list []int64, v int64) bool {
			for _, x := range list {
				if x == v {
					return true
				}
			}
			return false
		},
		"lower": strings.ToLower,
		"join":  strings.Join,
		"deref": func(p *string) string {
			if p == nil {
				return ""
			}
			return *p
		},
	}
}
