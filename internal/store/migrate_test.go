package store

import (
	"errors"
	"path/filepath"
	"testing"
)

// openAt 在指定目录开库，不走 t.TempDir 的自动清理，便于测「同一个库文件
// 反复打开」这类场景。
func openAt(t *testing.T, dir string) *Store {
	t.Helper()
	st, err := Open(dir)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	return st
}

func TestMigrateFreshDBLandsOnLatest(t *testing.T) {
	st := openAt(t, t.TempDir())
	defer st.Close()

	if err := st.Migrate(); err != nil {
		t.Fatalf("首次迁移失败: %v", err)
	}
	got, err := st.SchemaVersion()
	if err != nil {
		t.Fatalf("读取版本失败: %v", err)
	}
	want := migrations[len(migrations)-1].version
	if got != want {
		t.Fatalf("全新库迁移后应为 v%d，得到 v%d", want, got)
	}
}

func TestMigrateIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	st := openAt(t, dir)
	if err := st.Migrate(); err != nil {
		t.Fatalf("第一次迁移失败: %v", err)
	}
	v1, _ := st.SchemaVersion()
	if err := st.Migrate(); err != nil {
		t.Fatalf("重复迁移应无错，得到 %v", err)
	}
	v2, _ := st.SchemaVersion()
	if v1 != v2 {
		t.Fatalf("重复迁移不应改变版本：%d -> %d", v1, v2)
	}
	st.Close()

	// 关掉再开一次，模拟容器重启。
	st2 := openAt(t, dir)
	defer st2.Close()
	if err := st2.Migrate(); err != nil {
		t.Fatalf("重开后再迁移失败: %v", err)
	}
	v3, _ := st2.SchemaVersion()
	if v3 != v2 {
		t.Fatalf("重启后版本不应变化：%d -> %d", v2, v3)
	}
}

// 老库（版本表出现之前建的）没有 schema_migrations，version 应视为 0，
// 迁移后补齐到最新。这里手工造一个只有基础表的库来模拟。
func TestMigrateLegacyDBWithoutVersionTable(t *testing.T) {
	dir := t.TempDir()
	st := openAt(t, dir)
	if _, err := st.db.Exec(`DROP TABLE IF EXISTS schema_migrations`); err != nil {
		t.Fatalf("模拟老库失败: %v", err)
	}
	// 老库的 sites 表可能缺 kind 等列，先删掉一列不方便，改用直接查：
	// 只要 Migrate 能跑通且补到最新版本即可。
	if err := st.Migrate(); err != nil {
		t.Fatalf("老库迁移失败: %v", err)
	}
	got, _ := st.SchemaVersion()
	want := migrations[len(migrations)-1].version
	if got != want {
		t.Fatalf("老库应补到 v%d，得到 v%d", want, got)
	}
	st.Close()
}

// 迁移失败时要停在正确的版本上，修复后能继续。
func TestMigrateStopsAtFailedStep(t *testing.T) {
	saved := migrations
	defer func() { migrations = saved }()

	var thirdRan int
	migrations = []migration{
		{1, "正常步骤", func(*Store) error { return nil }},
		{2, "会失败的步骤", func(*Store) error { return errTestFail }},
		{3, "第三步", func(*Store) error {
			thirdRan++
			return nil
		}},
	}

	st := openAt(t, t.TempDir())
	defer st.Close()

	err := st.Migrate()
	if err == nil {
		t.Fatal("应返回错误")
	}
	got, _ := st.SchemaVersion()
	if got != 1 {
		t.Fatalf("失败后应停在 v1，得到 v%d", got)
	}
	if thirdRan != 0 {
		t.Fatalf("前一步失败后不应继续执行后续迁移，第三步被调用了 %d 次", thirdRan)
	}

	// 修好之后重跑，应从 v2 继续到 v3。
	migrations[1].fn = func(*Store) error { return nil }
	if err := st.Migrate(); err != nil {
		t.Fatalf("修复后重跑失败: %v", err)
	}
	got, _ = st.SchemaVersion()
	if got != 3 {
		t.Fatalf("修复后应到 v3，得到 v%d", got)
	}
}

func TestMigrateV1AddsAllColumns(t *testing.T) {
	st := openAt(t, t.TempDir())
	defer st.Close()
	if err := st.Migrate(); err != nil {
		t.Fatalf("迁移失败: %v", err)
	}

	want := map[string][]string{
		"sites":         {"kind", "parse_api", "script", "script_sha", "updated_at"},
		"users":         {"default_pwd", "last_login_location"},
		"login_logs":    {"location"},
		"subscriptions": {"aliases", "owner_id", "home_site"},
		"live_sources":  {"epg", "interval_minutes", "url_changed_at"},
	}
	for table, cols := range want {
		have := map[string]bool{}
		rows, err := st.db.Query(`SELECT name FROM pragma_table_info(?)`, table)
		if err != nil {
			t.Fatalf("读取 %s 列失败: %v", table, err)
		}
		for rows.Next() {
			var n string
			if err := rows.Scan(&n); err != nil {
				t.Fatalf("扫描列名失败: %v", err)
			}
			have[n] = true
		}
		rows.Close()
		for _, c := range cols {
			if !have[c] {
				t.Errorf("%s 缺少列 %s", table, c)
			}
		}
	}
}

// 版本表应真的落盘，而不是只在内存里记着。
func TestSchemaMigrationsRowPersisted(t *testing.T) {
	dir := t.TempDir()
	st := openAt(t, dir)
	if err := st.Migrate(); err != nil {
		t.Fatalf("迁移失败: %v", err)
	}
	st.Close()

	st2 := openAt(t, filepath.Clean(dir))
	defer st2.Close()
	var n int
	if err := st2.db.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&n); err != nil {
		t.Fatalf("查询版本表失败: %v", err)
	}
	if n != len(migrations) {
		t.Fatalf("版本表应有 %d 条记录，得到 %d", len(migrations), n)
	}
}

// errTestFail 用于模拟迁移步骤失败。
var errTestFail = errors.New("故意失败")
