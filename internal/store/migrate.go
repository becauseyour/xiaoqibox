package store

import (
	"fmt"

	"github.com/becauseyour/xiaoqibox/internal/logx"
)

// 迁移版本表。
//
// 之前只有 addColumns 这种「查漏补缺」式的升级：加列没问题，但 SQLite
// 改字段类型、删表、回填数据都得走「建新表 → 拷数据 → 改名」，中途崩掉
// 就会留下一个结构介于新旧之间的库，而且重启后无法判断该从哪一步接着做。
//
// 现在每次结构性变更是一个带版本号的步骤，执行完立刻记账。已完成的跳过，
// 失败的停在那一步并把版本号告诉运维，重跑时从断点继续。
const schemaTable = `CREATE TABLE IF NOT EXISTS schema_migrations (
  version    INTEGER PRIMARY KEY,
  applied_at INTEGER NOT NULL
)`

// migration 一次结构性变更。
//
// 约定：fn 内部要幂等。这不是洁癖——记账和变更不在同一个事务里（SQLite 的
// DDL 与事务配合有限），极端情况下变更做完了但记账没落盘，重启后这一步会
// 再跑一次。addColumns 天然幂等，后续写新迁移时请照此标准。
type migration struct {
	version int
	desc    string
	fn      func(*Store) error
}

// migrations 按 version 升序执行，只增不改。
//
// 加新条目时版本号必须比现有最大的大，且不要修改已发布的条目内容——
// 已经跑过的库不会重新执行它。
var migrations = []migration{
	{1, "补齐历史版本累积的字段（sites / users / login_logs / subscriptions / live_sources）", migrateV1},
}

// Migrate 执行表结构增量升级。
func (s *Store) Migrate() error {
	if _, err := s.db.Exec(schemaTable); err != nil {
		return fmt.Errorf("创建迁移版本表失败: %w", err)
	}
	cur, err := s.schemaVersion()
	if err != nil {
		return err
	}
	for _, m := range migrations {
		if m.version <= cur {
			continue
		}
		if err := m.fn(s); err != nil {
			return fmt.Errorf("迁移 v%d（%s）失败，当前库停留在 v%d，"+
				"修复后重启会从这一步继续: %w", m.version, m.desc, cur, err)
		}
		if _, err := s.db.Exec(
			`INSERT OR REPLACE INTO schema_migrations(version, applied_at) VALUES(?, ?)`,
			m.version, now()); err != nil {
			return fmt.Errorf("迁移 v%d 已完成但记账失败: %w", m.version, err)
		}
		logx.Infof("数据库结构已升级", logx.Fields{"version": m.version, "desc": m.desc})
	}
	return nil
}

// schemaVersion 返回当前库版本；全新库或是加版本表之前的老库都返回 0。
func (s *Store) schemaVersion() (int, error) {
	var v int
	// 老库没有这张表时 MAX 返回 NULL，用 COALESCE 兜成 0。
	if err := s.db.QueryRow(
		`SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&v); err != nil {
		return 0, fmt.Errorf("读取数据库版本失败: %w", err)
	}
	return v, nil
}

// SchemaVersion 供外部（自检页、诊断命令）查看当前版本。
func (s *Store) SchemaVersion() (int, error) { return s.schemaVersion() }

// column 一列的列名与定义。
type column struct{ name, def string }

// addColumns 给旧库补列。SQLite 的 ALTER TABLE ADD COLUMN 很便宜，
// 先查 pragma_table_info 再决定是否执行，重复启动也不会报错。
//
// 列名和定义都是代码里的常量，不来自用户输入，拼 SQL 是安全的。
func (s *Store) addColumns(table string, cols []column) error {
	for _, c := range cols {
		var n int
		if err := s.db.QueryRow(
			`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name=?`, table, c.name).Scan(&n); err != nil {
			return fmt.Errorf("检查 %s.%s 失败: %w", table, c.name, err)
		}
		if n > 0 {
			continue
		}
		if _, err := s.db.Exec(`ALTER TABLE ` + table + ` ADD COLUMN ` + c.name + ` ` + c.def); err != nil {
			return fmt.Errorf("给 %s 加列 %s 失败: %w", table, c.name, err)
		}
	}
	return nil
}

// migrateV1 把版本表出现之前靠 addColumns 做的所有补列，收拢成第一个版本。
func migrateV1(s *Store) error {
	if err := s.addColumns("sites", []column{
		{"kind", "TEXT NOT NULL DEFAULT 'collect'"},
		{"parse_api", "TEXT NOT NULL DEFAULT ''"},
		{"parse_type", "INTEGER NOT NULL DEFAULT 0"},
		{"parse_ext", "TEXT NOT NULL DEFAULT ''"},
		{"parse_sign", "TEXT NOT NULL DEFAULT 'none'"},
		{"parse_key", "TEXT NOT NULL DEFAULT ''"},
		{"ext", "TEXT NOT NULL DEFAULT ''"},
		{"script", "TEXT NOT NULL DEFAULT ''"},
		{"lang", "TEXT NOT NULL DEFAULT 'js'"},
		{"source", "TEXT NOT NULL DEFAULT ''"},
		{"source_url", "TEXT NOT NULL DEFAULT ''"},
		{"source_path", "TEXT NOT NULL DEFAULT ''"},
		{"source_ref", "TEXT NOT NULL DEFAULT ''"},
		{"script_sha", "TEXT NOT NULL DEFAULT ''"},
		{"updated_at", "INTEGER NOT NULL DEFAULT 0"},
	}); err != nil {
		return err
	}
	if err := s.addColumns("users", []column{
		{"default_pwd", "INTEGER NOT NULL DEFAULT 0"},
		{"last_login_location", "TEXT NOT NULL DEFAULT ''"},
	}); err != nil {
		return err
	}
	if err := s.addColumns("login_logs", []column{
		{"location", "TEXT NOT NULL DEFAULT ''"},
	}); err != nil {
		return err
	}
	if err := s.addColumns("subscriptions", []column{
		{"aliases", "TEXT NOT NULL DEFAULT ''"},
		{"owner_id", "INTEGER NOT NULL DEFAULT 0"},
		{"home_site", "TEXT NOT NULL DEFAULT ''"},
	}); err != nil {
		return err
	}
	return s.addColumns("live_sources", []column{
		{"epg", "TEXT NOT NULL DEFAULT ''"},
		{"interval_minutes", "INTEGER NOT NULL DEFAULT 0"},
		{"url_changed_at", "INTEGER NOT NULL DEFAULT 0"},
	})
}
