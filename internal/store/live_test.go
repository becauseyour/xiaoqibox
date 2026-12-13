package store

import (
	"database/sql"
	"errors"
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

// TestBuiltinLiveSourceDeletable 内置源可被删除，且删除后重新初始化不会复活。
func TestBuiltinLiveSourceDeletable(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if err := st.SeedLiveSources(); err != nil {
		t.Fatal(err)
	}
	list, _ := st.ListLiveSources(false)
	if len(list) != 3 {
		t.Fatalf("初始内置源数量不对: %d", len(list))
	}
	for _, x := range list {
		if !x.Builtin {
			t.Fatalf("初始源应都是内置: %+v", x)
		}
		if err := st.DeleteLiveSource(x.ID); err != nil {
			t.Fatal(err)
		}
	}
	left, _ := st.ListLiveSources(false)
	if len(left) != 0 {
		t.Fatalf("内置源未能删除: %d", len(left))
	}

	// 模拟进程重启：再次调用初始化，已删除的内置源不应回来
	if err := st.SeedLiveSources(); err != nil {
		t.Fatal(err)
	}
	again, _ := st.ListLiveSources(false)
	if len(again) != 0 {
		t.Fatalf("删除的内置源被重新播种: %d", len(again))
	}
}

// TestSeedKeepsExistingBuiltin 老库已有内置源时只补标记，不重复插入。
func TestSeedKeepsExistingBuiltin(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// 模拟老库：已有一个内置源，但没有 live_seeded 标记
	_, err = st.db.Exec(
		`INSERT INTO live_sources(name,url,enabled,builtin,sort,created_at) VALUES('老内置源','https://x/l.m3u',1,1,0,1)`)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SeedLiveSources(); err != nil {
		t.Fatal(err)
	}
	list, _ := st.ListLiveSources(false)
	if len(list) != 1 || list[0].Name != "老内置源" {
		t.Fatalf("老库被重复播种: %+v", list)
	}
}

// TestUpdateLiveSource 管理端改名称与地址（内置源也能改）。
func TestUpdateLiveSource(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if err := st.AddLiveSource("老名字", "https://x/old.m3u", "", true, 0); err != nil {
		t.Fatal(err)
	}
	list, _ := st.ListLiveSources(false)
	id := list[0].ID

	if err := st.UpdateLiveSource(id, "  新名字  ", "https://x/new.m3u"); err != nil {
		t.Fatalf("改名失败: %v", err)
	}
	got, err := st.LiveSourceByID(id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "新名字" || got.URL != "https://x/new.m3u" {
		t.Fatalf("改名/改地址未生效: %+v", got)
	}
	if got.URLChangedAt <= 0 {
		t.Fatal("改地址应记录 url_changed_at，否则新地址会被骤减保护拦住")
	}
	changedAt := got.URLChangedAt

	// 只改名不动地址：url_changed_at 不能变，否则会误判成换了源
	if err := st.UpdateLiveSource(id, "再改个名", "https://x/new.m3u"); err != nil {
		t.Fatal(err)
	}
	got, _ = st.LiveSourceByID(id)
	if got.Name != "再改个名" {
		t.Fatalf("改名未生效: %+v", got)
	}
	if got.URLChangedAt != changedAt {
		t.Fatalf("只改名不该动 url_changed_at: %d -> %d", changedAt, got.URLChangedAt)
	}

	// 其它属性不该被这次修改动到
	if !got.Enabled || got.Builtin || got.IntervalMin != 0 {
		t.Fatalf("改名称/地址影响了其它字段: %+v", got)
	}

	// 空值必须拒绝，否则会留下一条不可用的源
	if err := st.UpdateLiveSource(id, "  ", "https://x/new.m3u"); err == nil {
		t.Fatal("空名称应被拒绝")
	}
	if err := st.UpdateLiveSource(id, "名字", ""); err == nil {
		t.Fatal("空地址应被拒绝")
	}
	// 不存在的 ID
	if err := st.UpdateLiveSource(99999, "名字", "https://x/a.m3u"); err == nil {
		t.Fatal("不存在的源应报错")
	}
}

// TestUpdateLiveSourceSameURLLeavesCacheAlone 库里地址带空格时（老数据/手输），
// 打开编辑弹层什么都不改直接保存，不能被当成换源：否则会白作废一份缓存。
func TestUpdateLiveSourceSameURLLeavesCacheAlone(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	const raw = "  https://x/same.m3u  "
	if err := st.AddLiveSource("带空格的源", raw, "", true, 0); err != nil {
		t.Fatal(err)
	}
	list, _ := st.ListLiveSources(false)
	id := list[0].ID
	// 新增走的是 AddLiveSource（会 TrimSpace），这里直接写库模拟「历史上存过带空格的值」。
	if _, err := st.db.Exec(`UPDATE live_sources SET url=? WHERE id=?`, raw, id); err != nil {
		t.Fatal(err)
	}
	if cur, _ := st.LiveSourceByID(id); cur.URL != raw {
		t.Fatalf("准备数据失败: %q", cur.URL)
	}

	// 弹层里回填的就是原值，用户直接点保存
	if err := st.UpdateLiveSource(id, "带空格的源", raw); err != nil {
		t.Fatal(err)
	}
	got, _ := st.LiveSourceByID(id)
	if got.URLChangedAt != 0 {
		t.Fatalf("地址没变却记了 url_changed_at=%d，会把好缓存作废", got.URLChangedAt)
	}
	if got.URL != raw {
		t.Fatalf("地址被改写了: %q", got.URL)
	}
}

// TestUpgradeDefaultLiveSources 老库升级内置源：
//   - 仍是旧默认地址的，换成新默认地址；
//   - 手动改过的地址不动；
//   - 删掉的内置源不会复活。
func TestUpgradeDefaultLiveSources(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SeedLiveSources(); err != nil {
		t.Fatal(err)
	}

	list, _ := st.ListLiveSources(false)
	if len(list) != len(DefaultLiveSources) {
		t.Fatalf("内置源数量不对: %d", len(list))
	}
	if list[0].URL != DefaultLiveSources[0] {
		t.Fatalf("新库未播种新默认地址: %s", list[0].URL)
	}

	// 模拟老库：地址退回旧默认值，其中第 2 条被管理员手动改成了自建地址
	old := []string{
		legacyDefaultLiveSources[0],
		"https://my-own/live.m3u",
		legacyDefaultLiveSources[2],
	}
	for i, u := range old {
		if _, err := st.db.Exec(`UPDATE live_sources SET url=? WHERE id=?`, u, list[i].ID); err != nil {
			t.Fatal(err)
		}
	}

	// 再跑一次（进程重启）
	if err := st.SeedLiveSources(); err != nil {
		t.Fatal(err)
	}
	got, _ := st.ListLiveSources(false)
	if len(got) != 3 {
		t.Fatalf("升级后数量变了: %d", len(got))
	}
	if got[0].URL != DefaultLiveSources[0] {
		t.Errorf("第 1 条未升级: %s", got[0].URL)
	}
	if got[0].URLChangedAt <= 0 || got[2].URLChangedAt <= 0 {
		t.Errorf("升级内置源地址应记录变更时间，否则新源会沿用旧缓存: %+v", got)
	}
	if got[1].URL != "https://my-own/live.m3u" {
		t.Errorf("手动改过的地址被覆盖: %s", got[1].URL)
	}
	if got[2].URL != DefaultLiveSources[2] {
		t.Errorf("第 3 条未升级: %s", got[2].URL)
	}

	// 前两条仍指向旧地址时，删掉第 3 条，重启后不应复活
	if _, err := st.db.Exec(`UPDATE live_sources SET url=? WHERE id=?`, legacyDefaultLiveSources[0], got[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteLiveSource(got[2].ID); err != nil {
		t.Fatal(err)
	}
	if err := st.SeedLiveSources(); err != nil {
		t.Fatal(err)
	}
	after, _ := st.ListLiveSources(false)
	if len(after) != 2 {
		t.Fatalf("删除的内置源被复活了: %d 条", len(after))
	}

	// 幂等：连续跑多次结果不变
	if err := st.SeedLiveSources(); err != nil {
		t.Fatal(err)
	}
	again, _ := st.ListLiveSources(false)
	if len(again) != 2 {
		t.Fatalf("重复升级改变了数量: %d", len(again))
	}
}

// TestUpdateLiveSourceNameConflict 改成已存在的名字要报 ErrNameExists，
// 管理端才能提示「名字被占用」而不是「源可能已被删除」。
func TestUpdateLiveSourceNameConflict(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if err := st.AddLiveSource("甲", "https://x/a.m3u", "", true, 0); err != nil {
		t.Fatal(err)
	}
	if err := st.AddLiveSource("乙", "https://x/b.m3u", "", true, 0); err != nil {
		t.Fatal(err)
	}
	list, _ := st.ListLiveSources(false)
	a, b := list[0], list[1]

	// 改名撞车：不管地址改没改，都要能识别成重名
	if err := st.UpdateLiveSource(b.ID, "甲", "https://x/b.m3u"); !errors.Is(err, ErrNameExists) {
		t.Fatalf("只改名撞车未识别: %v", err)
	}
	if err := st.UpdateLiveSource(b.ID, "甲", "https://x/new.m3u"); !errors.Is(err, ErrNameExists) {
		t.Fatalf("改名同时改地址撞车未识别: %v", err)
	}
	// 撞车失败不能把数据写坏
	got, _ := st.LiveSourceByID(b.ID)
	if got.Name != "乙" || got.URL != "https://x/b.m3u" || got.URLChangedAt != 0 {
		t.Fatalf("失败的重命名改动了数据: %+v", got)
	}
	// 自己保持原名保存不算撞车
	if err := st.UpdateLiveSource(a.ID, "甲", "https://x/a.m3u"); err != nil {
		t.Fatalf("原名保存被误判为重名: %v", err)
	}
	// 新增同名也要能识别
	if err := st.AddLiveSource("甲", "https://x/c.m3u", "", true, 0); !errors.Is(err, ErrNameExists) {
		t.Fatalf("新增同名未识别: %v", err)
	}
}
