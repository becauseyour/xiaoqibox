package spider

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// TestManualOrphanCheck 手工验证：脚本超时被杀后，它 fork 出来的孙进程不能残留。
// 默认跳过，设 XQ_ORPHAN_CHECK=1 运行（需要本机有 node）。
func TestManualOrphanCheck(t *testing.T) {
	if os.Getenv("XQ_ORPHAN_CHECK") == "" {
		t.Skip("设置 XQ_ORPHAN_CHECK=1 运行")
	}
	dir := t.TempDir()
	r := NewRuntime(Config{Dir: dir, Timeout: 2 * time.Second})
	script := `
const {spawn} = require("child_process");
spawn("sleep", ["20"], {stdio: "ignore"});
setTimeout(() => {}, 20000);
`
	_, err := r.Run(context.Background(), "js", script, "home", nil, nil)
	t.Logf("run err: %v", err)
	time.Sleep(300 * time.Millisecond)
	// 只认真正的 sleep 进程，避免匹配到测试命令自身
	out, _ := exec.Command("pgrep", "-a", "-x", "sleep").Output()
	var leaked []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		// 只关心脚本 fork 出来的 "sleep 20"
		if strings.Contains(line, " sleep 20") {
			leaked = append(leaked, line)
		}
	}
	if len(leaked) > 0 {
		t.Fatalf("孙进程残留:\n%s", strings.Join(leaked, "\n"))
	}
}
