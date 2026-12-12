package store

import (
	"database/sql"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

func TestLiveSourceInterval(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if err := st.AddLiveSource("自建源", "https://x/live.m3u", "", true, 30); err != nil {
		t.Fatal(err)
	}
	list, err := st.ListLiveSources(true)
	if err != nil || len(list) != 1 {
		t.Fatalf("列出直播源失败: %v %+v", err, list)
	}
	if list[0].IntervalMin != 30 {
		t.Fatalf("独立间隔未保存: %d", list[0].IntervalMin)
	}

	if err := st.SetLiveSourceInterval(list[0].ID, 0); err != nil {
		t.Fatal(err)
	}
	got, err := st.LiveSourceByID(list[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.IntervalMin != 0 {
		t.Fatalf("间隔未清零: %d", got.IntervalMin)
	}
}

func TestLiveSourceIntervalMigration(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	// 新库 schema 已含 interval_minutes；迁移重复执行应安全
	if err := st.Migrate(); err != nil {
		t.Fatalf("重复迁移失败: %v", err)
	}
	if err := st.SeedLiveSources(); err != nil {
		t.Fatal(err)
	}
	list, _ := st.ListLiveSources(false)
	if len(list) != 3 {
		t.Fatalf("内置源数量不对: %d", len(list))
	}
}

// TestLiveSourceIntervalFromOldDB 模拟老库（没有 interval_minutes 列）升级：
// 建旧表 -> 写入旧数据 -> Open+Migrate -> 列补齐且数据不丢。
func TestLiveSourceIntervalFromOldDB(t *testing.T) {
	dir := t.TempDir()
	old, err := sql.Open("sqlite", filepath.Join(dir, "xiaoqibox.db"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = old.Exec(`CREATE TABLE live_sources (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT NOT NULL UNIQUE,
		url TEXT NOT NULL,
		epg TEXT NOT NULL DEFAULT '',
		enabled INTEGER NOT NULL DEFAULT 1,
		builtin INTEGER NOT NULL DEFAULT 0,
		sort INTEGER NOT NULL DEFAULT 0,
		created_at INTEGER NOT NULL
	)`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = old.Exec(`INSERT INTO live_sources(name,url,enabled,builtin,created_at) VALUES('老源','https://x/l.m3u',1,0,1)`)
	if err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(); err != nil {
		t.Fatalf("老库迁移失败: %v", err)
	}
	list, err := st.ListLiveSources(false)
	if err != nil || len(list) != 1 {
		t.Fatalf("迁移后数据丢失: %v %+v", err, list)
	}
	if list[0].Name != "老源" || list[0].IntervalMin != 0 {
		t.Fatalf("老数据不正确: %+v", list[0])
	}
	if err := st.SetLiveSourceInterval(list[0].ID, 45); err != nil {
		t.Fatal(err)
	}
	got, _ := st.LiveSourceByID(list[0].ID)
	if got.IntervalMin != 45 {
		t.Fatalf("迁移后无法设置间隔: %d", got.IntervalMin)
	}
}
