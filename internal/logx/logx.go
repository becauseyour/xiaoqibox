// Package logx 提供带级别与结构化字段的轻量日志。
//
// 标准库 log 没有级别概念，出问题时无法按严重程度过滤，也不便机器解析。
// 这里只补两件事：分级、把字段以 key=value 追加到行尾，输出仍保持单行
// 纯文本，docker logs 和常见日志采集器都能直接处理，不需要额外依赖。
package logx

import (
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// Level 日志级别。
type Level int32

// 级别由低到高。低于当前设定级别的日志会被直接丢弃。
const (
	Debug Level = iota
	Info
	Warn
	Error
)

// String 返回级别名。
func (l Level) String() string {
	switch l {
	case Debug:
		return "DEBUG"
	case Warn:
		return "WARN"
	case Error:
		return "ERROR"
	default:
		return "INFO"
	}
}

var (
	cur  atomic.Int32
	base = log.New(os.Stdout, "", 0)
)

func init() { cur.Store(int32(Info)) }

// SetLevel 设置全局最低输出级别。
func SetLevel(l Level) { cur.Store(int32(l)) }

// Enabled 判断某级别当前是否会被输出。
func Enabled(l Level) bool { return l >= Level(cur.Load()) }

// ParseLevel 解析级别名。无法识别时返回 fallback 和 false，调用方据此告警。
func ParseLevel(s string, fallback Level) (Level, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return Debug, true
	case "info", "":
		return Info, true
	case "warn", "warning":
		return Warn, true
	case "error":
		return Error, true
	}
	return fallback, false
}

// Fields 承载结构化字段。输出时按键名排序，保证同一类日志在不同请求间
// 字段顺序稳定，便于用 grep 或脚本比对。
type Fields map[string]any

const timeLayout = "2006-01-02 15:04:05.000"

func (f Fields) render() string {
	if len(f) == 0 {
		return ""
	}
	keys := make([]string, 0, len(f))
	for k := range f {
		keys = append(keys, k)
	}
	// 字段通常只有几个，插入排序足够，也省掉一次 sort 包调用。
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
	var b strings.Builder
	for _, k := range keys {
		b.WriteByte(' ')
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(quote(formatValue(f[k])))
	}
	return b.String()
}

func formatValue(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case error:
		return x.Error()
	case bool:
		if x {
			return "true"
		}
		return "false"
	case int:
		return strconv.Itoa(x)
	case int32:
		return strconv.FormatInt(int64(x), 10)
	case int64:
		return strconv.FormatInt(x, 10)
	case uint64:
		return strconv.FormatUint(x, 10)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case time.Duration:
		return x.String()
	case time.Time:
		return x.Format(time.RFC3339)
	default:
		return fmt.Sprint(x)
	}
}

// quote 在值含空白或引号时加引号，避免日志行被解析歪。
func quote(s string) string {
	if s == "" {
		return `""`
	}
	if strings.ContainsAny(s, " \t\n\r\"=") {
		return `"` + strings.ReplaceAll(s, `"`, `'`) + `"`
	}
	return s
}

func write(l Level, msg string, f Fields) {
	if !Enabled(l) {
		return
	}
	var b strings.Builder
	b.WriteString(time.Now().Format(timeLayout))
	b.WriteByte(' ')
	name := l.String()
	b.WriteString(name)
	for i := len(name); i < 5; i++ {
		b.WriteByte(' ')
	}
	b.WriteByte(' ')
	b.WriteString(msg)
	b.WriteString(f.render())
	base.Println(b.String())
}

// Debugf 输出调试日志。
func Debugf(msg string, f Fields) { write(Debug, msg, f) }

// Infof 输出普通日志。
func Infof(msg string, f Fields) { write(Info, msg, f) }

// Warnf 输出告警日志。
func Warnf(msg string, f Fields) { write(Warn, msg, f) }

// Errorf 输出错误日志。
func Errorf(msg string, f Fields) { write(Error, msg, f) }
