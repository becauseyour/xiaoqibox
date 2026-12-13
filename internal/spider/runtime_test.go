package spider

import (
	"os"
	"path/filepath"
	"testing"
)

// TestEnsureRecoversAfterTransientFailure 首次初始化失败后必须能重试。
//
// 以前 initOnce 在真正初始化之前就置为 true，并把错误一并记住：第一次碰上
// 磁盘满、目录权限不对、数据卷还没挂上这类临时问题，后续所有调用都直接返回
// 同一个错误，只能重启进程才能恢复。
func TestEnsureRecoversAfterTransientFailure(t *testing.T) {
	dir := t.TempDir()
	r := NewRuntime(Config{Dir: dir})

	// 用一个普通文件占住 dir/scripts，让 MkdirAll 失败
	if err := os.WriteFile(filepath.Join(dir, "scripts"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := r.Ensure(); err == nil {
		t.Fatal("首次初始化应失败")
	}
	// 移除障碍后重试，应能自愈
	if err := os.Remove(filepath.Join(dir, "scripts")); err != nil {
		t.Fatal(err)
	}
	if err := r.Ensure(); err != nil {
		t.Fatalf("障碍解除后应能自愈，实际: %v", err)
	}
	// 成功之后就是幂等的，不会重复写盘
	if err := r.Ensure(); err != nil {
		t.Fatalf("成功后再次调用应直接返回 nil，实际: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "sdk", "spider_runner.js")); err != nil {
		t.Fatalf("SDK 文件应已就位: %v", err)
	}
}

// TestEnsureEmptyDir 目录没配置时明确报错，不要静默成功。
func TestEnsureEmptyDir(t *testing.T) {
	r := NewRuntime(Config{Dir: "  "})
	if err := r.Ensure(); err == nil {
		t.Fatal("目录为空时应报错")
	}
}
