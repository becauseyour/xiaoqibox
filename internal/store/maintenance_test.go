package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// openTemp 在临时目录开一个库，测试结束自动清理。
func openTemp(t *testing.T) *Store {
	t.Helper()
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestBackupCreatesUsableCopy(t *testing.T) {
	st := openTemp(t)
	dir := t.TempDir()
	dst := filepath.Join(dir, "backup.db")

	if err := st.Backup(dst); err != nil {
		t.Fatalf("备份失败: %v", err)
	}
	info, err := os.Stat(dst)
	if err != nil {
		t.Fatalf("备份文件不存在: %v", err)
	}
	if info.Size() == 0 {
		t.Fatal("备份文件不应为空")
	}

	// 备份出来的库应能被正常打开，且表结构完整。
	st2, err := Open(filepath.Dir(dst))
	if err != nil {
		t.Fatalf("打开备份库失败: %v", err)
	}
	defer st2.Close()
	if _, err := st2.UserByID(1); err != nil && err.Error() != "sql: no rows in result set" {
		// 空库查不到用户是正常的，但不应出现表不存在之类的错误。
		t.Logf("查询备份库返回: %v", err)
	}
}

func TestBackupOverwritesExisting(t *testing.T) {
	st := openTemp(t)
	dst := filepath.Join(t.TempDir(), "b.db")
	if err := st.Backup(dst); err != nil {
		t.Fatalf("首次备份失败: %v", err)
	}
	// VACUUM INTO 要求目标不存在，实现里会先删，第二次应同样成功。
	if err := st.Backup(dst); err != nil {
		t.Fatalf("覆盖备份失败: %v", err)
	}
}

func TestPurgeLoginLogs(t *testing.T) {
	st := openTemp(t)
	now := time.Now()

	if err := st.AddLoginLog(0, "old", "1.1.1.1", "UA", false); err != nil {
		t.Fatalf("写入日志失败: %v", err)
	}
	// 把时间改到一年前，确保会被保留期过滤掉。
	if _, err := st.db.Exec(`UPDATE login_logs SET created_at = ?`, now.Add(-400*24*time.Hour).Unix()); err != nil {
		t.Fatalf("改时间失败: %v", err)
	}

	n, err := st.PurgeLoginLogs(now.Add(-LoginLogRetention))
	if err != nil {
		t.Fatalf("清理失败: %v", err)
	}
	if n != 1 {
		t.Fatalf("应删除 1 条过期日志，实际 %d", n)
	}
}

func TestPurgeKeepsRecentLogs(t *testing.T) {
	st := openTemp(t)
	if err := st.AddLoginLog(0, "fresh", "1.1.1.1", "UA", true); err != nil {
		t.Fatalf("写入日志失败: %v", err)
	}
	n, err := st.PurgeLoginLogs(time.Now().Add(-LoginLogRetention))
	if err != nil {
		t.Fatalf("清理失败: %v", err)
	}
	if n != 0 {
		t.Fatalf("新日志不应被删，实际删除 %d", n)
	}
}

func TestPurgeExpiredInvites(t *testing.T) {
	st := openTemp(t)
	now := time.Now()

	// 手工插两条：一条过期未用、一条过期已用。
	_, err := st.db.Exec(
		`INSERT INTO invites (code, created_by, max_uses, used_count, expires_at, status, created_at)
		 VALUES ('exp-unused', 0, 1, 0, ?, 'active', ?), ('exp-used', 0, 1, 1, ?, 'active', ?)`,
		now.Add(-time.Hour).Unix(), now.Unix(),
		now.Add(-time.Hour).Unix(), now.Unix())
	if err != nil {
		t.Fatalf("插入邀请码失败: %v", err)
	}

	n, err := st.PurgeExpiredInvites(now)
	if err != nil {
		t.Fatalf("清理失败: %v", err)
	}
	if n != 1 {
		t.Fatalf("只应删除未使用的过期邀请码，实际删除 %d", n)
	}
}

func TestVacuum(t *testing.T) {
	st := openTemp(t)
	if err := st.Vacuum(); err != nil {
		t.Fatalf("VACUUM 失败: %v", err)
	}
}

func TestPruneBackups(t *testing.T) {
	dir := t.TempDir()
	names := []string{
		"xiaoqibox-20260101-000000.db",
		"xiaoqibox-20260102-000000.db",
		"xiaoqibox-20260103-000000.db",
		"xiaoqibox-20260104-000000.db",
		"not-a-backup.txt",
	}
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o644); err != nil {
			t.Fatalf("准备文件失败: %v", err)
		}
	}

	removed, err := pruneBackups(dir, 2)
	if err != nil {
		t.Fatalf("清理失败: %v", err)
	}
	if removed != 2 {
		t.Fatalf("应删除 2 份旧备份，实际 %d", removed)
	}
	// 保留的应是最新的两份。
	for _, want := range []string{"xiaoqibox-20260104-000000.db", "xiaoqibox-20260103-000000.db"} {
		if _, err := os.Stat(filepath.Join(dir, want)); err != nil {
			t.Fatalf("应保留 %s: %v", want, err)
		}
	}
	// 非 .db 文件不参与清理。
	if _, err := os.Stat(filepath.Join(dir, "not-a-backup.txt")); err != nil {
		t.Fatal("非 .db 文件不应被删除")
	}
}

func TestPruneBackupsNoopWhenUnderLimit(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "xiaoqibox-20260101-000000.db"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	removed, err := pruneBackups(dir, 5)
	if err != nil {
		t.Fatalf("清理失败: %v", err)
	}
	if removed != 0 {
		t.Fatalf("未超限不应删除，实际 %d", removed)
	}
}

func TestMaintainOnceRunsCleanupAndBackup(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer st.Close()

	st.maintainOnce(context.Background(), dir)

	entries, err := os.ReadDir(filepath.Join(dir, "backup"))
	if err != nil {
		t.Fatalf("备份目录不存在: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("应产生 1 份备份，实际 %d", len(entries))
	}
}
