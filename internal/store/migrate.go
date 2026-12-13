package store

import "fmt"

// addColumns 给旧库补列。SQLite 的 ALTER TABLE ADD COLUMN 很便宜，
// 先查 pragma_table_info 再决定是否执行，重复启动也不会报错。
func (s *Store) addColumns(table string, cols []struct{ name, def string }) error {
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

// Migrate 执行表结构增量升级。
func (s *Store) Migrate() error {
	if err := s.migrateSites(); err != nil {
		return err
	}
	if err := s.addColumns("users", []struct{ name, def string }{
		{"default_pwd", "INTEGER NOT NULL DEFAULT 0"},
		{"last_login_location", "TEXT NOT NULL DEFAULT ''"},
	}); err != nil {
		return err
	}
	if err := s.addColumns("login_logs", []struct{ name, def string }{
		{"location", "TEXT NOT NULL DEFAULT ''"},
	}); err != nil {
		return err
	}
	if err := s.addColumns("subscriptions", []struct{ name, def string }{
		{"aliases", "TEXT NOT NULL DEFAULT ''"},
		{"owner_id", "INTEGER NOT NULL DEFAULT 0"},
		{"home_site", "TEXT NOT NULL DEFAULT ''"},
	}); err != nil {
		return err
	}
	if err := s.addColumns("live_sources", []struct{ name, def string }{
		{"epg", "TEXT NOT NULL DEFAULT ''"},
		{"interval_minutes", "INTEGER NOT NULL DEFAULT 0"},
		{"url_changed_at", "INTEGER NOT NULL DEFAULT 0"},
	}); err != nil {
		return err
	}
	return nil
}
