package web

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// TestCMSDetailDeadlineIsGlobal 解析预算必须全局共享，不能每条线路重新计时。
//
// 以前 deadline 写在 `for _, line := range v.Lines` 里面，每条线路都重新给
// 25 秒，而线路之间是串行 wg.Wait()。线路一多就轻松超过外层 40 秒 ctx，
// 之后每条线路的 c2 一创建就已过期：爬虫白起一遍进程、解析必然失败，客户端
// 拿到的全是没解析过的原地址，还拖满了整个请求的时间。
//
// 这条检查直接盯源码结构，因为该行为依赖时序，用集成测试很难稳定复现。
func TestCMSDetailDeadlineIsGlobal(t *testing.T) {
	src, err := os.ReadFile("spider_cms.go")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(src), "\n")

	loopRe := regexp.MustCompile(`for _, line := range v\.Lines`)
	deadlineRe := regexp.MustCompile(`deadline\s*:?=\s*time\.Now\(\)\.Add`)

	loopIdx := -1
	for i, l := range lines {
		if loopRe.MatchString(l) {
			loopIdx = i
			break
		}
	}
	if loopIdx < 0 {
		t.Fatal("没找到线路循环，检查是否改了实现")
	}

	deadlineIdx := -1
	for i, l := range lines {
		if deadlineRe.MatchString(l) {
			deadlineIdx = i
			break
		}
	}
	if deadlineIdx < 0 {
		t.Fatal("没找到 deadline 计算")
	}
	if deadlineIdx > loopIdx {
		t.Fatalf("deadline 必须在线路循环之前只算一次（deadline 在第 %d 行，循环在第 %d 行）",
			deadlineIdx+1, loopIdx+1)
	}

	// 整个文件只能出现一处 deadline 赋值，避免又被人挪回循环里
	if n := len(deadlineRe.FindAllString(string(src), -1)); n != 1 {
		t.Fatalf("deadline 应只赋值一次，实际 %d 次", n)
	}

	// 预算耗尽要有短路，否则线路照样起进程空转
	if !strings.Contains(string(src), "budgetGone") {
		t.Fatal("缺少预算耗尽的短路判断")
	}
}
