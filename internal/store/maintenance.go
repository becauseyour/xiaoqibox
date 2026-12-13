package store

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/becauseyour/xiaoqibox/internal/logx"
)

// 数据维护的默认保留期。
const (
	// LoginLogRetention 登录日志保留天数。登录日志主要用来看异常登录，
	// 半年的量已经足够回溯，再久只是白占空间。
	LoginLogRetention = 180 * 24 * time.Hour
	// HistoryRetention 观看记录保留天数。历史记录对用户来说是「继续观看」，
	// 一年前的进度基本没有意义。
	HistoryRetention = 365 * 24 * time.Hour
	// backupKeep 保留最近多少份备份。
	backupKeep = 7
)

// Backup 用 VACUUM INTO 做一次在线备份。
//
// 相比直接复制 .db 文件，VACUUM INTO 走的是 SQLite 的一致读视图：即使
// 此刻有写入正在进行，产出的也是一个完整可用的快照，不会出现「拷到一半
// 的库」。备份文件本身也是紧凑的，不带 WAL 里的历史页。
func (s *Store) Backup(dst string) error {
	// VACUUM INTO 要求目标文件不存在。
	_ = os.Remove(dst)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return fmt.Errorf("创建备份目录失败: %w", err)
	}
	if _, err := s.db.ExecContext(context.Background(), "VACUUM INTO ?", dst); err != nil {
		return fmt.Errorf("备份数据库失败: %w", err)
	}
	return nil
}

// Vacuum 回收已删除数据占用的空间。
//
// VACUUM 会对整个库加写锁并重写一遍，几千条记录的小库也是毫秒级，但为了
// 不给正常请求添堵，调用方应在低峰期执行，且频率不要高。
func (s *Store) Vacuum() error {
	if _, err := s.db.ExecContext(context.Background(), "VACUUM"); err != nil {
		return fmt.Errorf("整理数据库失败: %w", err)
	}
	return nil
}

// PurgeLoginLogs 删除早于 before 的登录日志，返回删除条数。
func (s *Store) PurgeLoginLogs(before time.Time) (int64, error) {
	res, err := s.db.ExecContext(context.Background(),
		`DELETE FROM login_logs WHERE created_at < ?`, before.Unix())
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// PurgeHistory 删除早于 before 的观看记录，返回删除条数。
func (s *Store) PurgeHistory(before time.Time) (int64, error) {
	res, err := s.db.ExecContext(context.Background(),
		`DELETE FROM history WHERE updated_at < ?`, before.Unix())
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// PurgeExpiredInvites 删除已过期且从未使用的邀请码，返回删除条数。
func (s *Store) PurgeExpiredInvites(now time.Time) (int64, error) {
	res, err := s.db.ExecContext(context.Background(),
		`DELETE FROM invites WHERE expires_at > 0 AND expires_at < ? AND used_count = 0`,
		now.Unix())
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// maintain 执行一轮清理 + 整理，返回被清理的条数汇总。
func (s *Store) maintain(now time.Time) (logs, hist, invites int64, err error) {
	logs, err = s.PurgeLoginLogs(now.Add(-LoginLogRetention))
	if err != nil {
		return
	}
	hist, err = s.PurgeHistory(now.Add(-HistoryRetention))
	if err != nil {
		return
	}
	invites, err = s.PurgeExpiredInvites(now)
	if err != nil {
		return
	}
	err = s.Vacuum()
	return
}

// StartMaintenance 启动后台维护任务：定期清理过期数据、整理库文件、轮转备份。
//
// 节奏刻意放得很慢：清理每天一次，备份每天一次。这类操作都会拿写锁，
// 频率高了反而影响正常读写，而收益随频率下降得很快。
func (s *Store) StartMaintenance(ctx context.Context, dataDir string) {
	go func() {
		// 启动后先等一会儿，错开启动时的迁移与预热。
		select {
		case <-ctx.Done():
			return
		case <-time.After(90 * time.Second):
		}

		s.maintainOnce(ctx, dataDir)

		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.maintainOnce(ctx, dataDir)
			}
		}
	}()
}

func (s *Store) maintainOnce(ctx context.Context, dataDir string) {
	if ctx.Err() != nil {
		return
	}
	now := time.Now()
	logs, hist, invites, err := s.maintain(now)
	if err != nil {
		logx.Warnf("数据维护未完成", logx.Fields{"err": err})
		return
	}
	if logs > 0 || hist > 0 || invites > 0 {
		logx.Infof("已清理过期数据", logx.Fields{
			"login_logs": logs,
			"history":    hist,
			"invites":    invites,
		})
	}

	// 备份放在清理之后，这样备份里不含即将被删的数据。
	dir := filepath.Join(dataDir, "backup")
	name := fmt.Sprintf("xiaoqibox-%s.db", now.Format("20060102-150405"))
	if err := s.Backup(filepath.Join(dir, name)); err != nil {
		logx.Warnf("数据库备份失败", logx.Fields{"err": err})
		return
	}
	removed, err := pruneBackups(dir, backupKeep)
	if err != nil {
		logx.Warnf("清理旧备份失败", logx.Fields{"err": err})
	}
	logx.Infof("数据库备份完成", logx.Fields{"file": name, "pruned": removed})
}

// pruneBackups 只保留最近 keep 份备份，返回删除数量。
func pruneBackups(dir string, keep int) (int, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, err
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		n := e.Name()
		if len(n) > 3 && n[len(n)-3:] == ".db" {
			names = append(names, n)
		}
	}
	if len(names) <= keep {
		return 0, nil
	}
	// 文件名里带时间戳，字典序即时间序。
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	removed := 0
	for _, n := range names[keep:] {
		if err := os.Remove(filepath.Join(dir, n)); err == nil {
			removed++
		}
	}
	return removed, nil
}
