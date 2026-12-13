package store

import (
	"testing"
)

// TestSeedLiveSources 内置源只播种一次，删掉后不复活。
func TestSeedLiveSources(t *testing.T) {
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
	for i, x := range list {
		if x.URL != DefaultLiveSources[i] {
			t.Fatalf("第 %d 个内置源地址不对: %s", i+1, x.URL)
		}
		if !x.Builtin || !x.Enabled {
			t.Fatalf("内置源属性不对: %+v", x)
		}
		if x.URLChangedAt != 0 {
			t.Fatalf("新播种的源不该有地址变更时间: %d", x.URLChangedAt)
		}
	}

	// 重复播种不重复插入
	if err := st.SeedLiveSources(); err != nil {
		t.Fatal(err)
	}
	if again, _ := st.ListLiveSources(false); len(again) != len(list) {
		t.Fatalf("重复播种不应新增: %d -> %d", len(list), len(again))
	}

	// 删掉再播种也不回来
	if err := st.DeleteLiveSource(list[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := st.SeedLiveSources(); err != nil {
		t.Fatal(err)
	}
	after, _ := st.ListLiveSources(false)
	if len(after) != len(list)-1 {
		t.Fatalf("删掉的内置源不应复活: %d", len(after))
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
//   - 已删除的不复活；
//   - 可重复执行。
func TestUpgradeDefaultLiveSources(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// 模拟老库：三个内置源分别是「旧默认」「手动改过」「自定义地址」
	if _, err := st.db.Exec(
		`INSERT INTO live_sources(name,url,epg,enabled,builtin,sort,interval_minutes,created_at)
		 VALUES('内置源-1',?, '',1,1,0,0,?)`, legacyDefaultLiveSources[0], now()); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(
		`INSERT INTO live_sources(name,url,epg,enabled,builtin,sort,interval_minutes,created_at)
		 VALUES('内置源-2',?, '',1,1,1,0,?)`, legacyDefaultLiveSources[1], now()); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(
		`INSERT INTO live_sources(name,url,epg,enabled,builtin,sort,interval_minutes,created_at)
		 VALUES('我的源',?, '',1,0,2,0,?)`, "https://mine/x.m3u", now()); err != nil {
		t.Fatal(err)
	}
	// 管理员手动改过内置源-2 的地址
	if _, err := st.db.Exec(`UPDATE live_sources SET url=? WHERE name='内置源-2'`, "https://mine/edited.m3u"); err != nil {
		t.Fatal(err)
	}

	if err := st.SeedLiveSources(); err != nil {
		t.Fatal(err)
	}
	if err := st.upgradeDefaultLiveSources(); err != nil {
		t.Fatal(err)
	}

	list, _ := st.ListLiveSources(false)
	byName := map[string]LiveSource{}
	for _, x := range list {
		byName[x.Name] = x
	}
	if got := byName["内置源-1"]; got.URL != DefaultLiveSources[0] {
		t.Fatalf("旧默认地址应换成新默认: %s", got.URL)
	}
	if got := byName["内置源-1"]; got.URLChangedAt <= 0 {
		t.Fatal("替换后必须标记地址变更，否则新地址会被骤减保护拦住")
	}
	if got := byName["内置源-2"]; got.URL != "https://mine/edited.m3u" {
		t.Fatalf("手动改过的地址不该被覆盖: %s", got.URL)
	}
	if got := byName["内置源-2"]; got.URLChangedAt != 0 {
		t.Fatalf("没被替换的源不该写地址变更时间: %d", got.URLChangedAt)
	}
	if got := byName["我的源"]; got.URL != "https://mine/x.m3u" {
		t.Fatalf("自定义源被改了: %s", got.URL)
	}

	// 已删除的内置源不复活
	if err := st.DeleteLiveSource(byName["内置源-1"].ID); err != nil {
		t.Fatal(err)
	}
	if err := st.SeedLiveSources(); err != nil {
		t.Fatal(err)
	}
	after, _ := st.ListLiveSources(false)
	for _, x := range after {
		if x.Name == "内置源-1" {
			t.Fatal("删掉的内置源不该被升级流程插回来")
		}
	}

	// 幂等：再跑一次不改动任何东西
	before := len(after)
	if err := st.upgradeDefaultLiveSources(); err != nil {
		t.Fatal(err)
	}
	final, _ := st.ListLiveSources(false)
	if len(final) != before {
		t.Fatalf("重复执行改变数量: %d -> %d", before, len(final))
	}
	for _, x := range final {
		if x.Name == "内置源-2" && x.URL != "https://mine/edited.m3u" {
			t.Fatalf("幂等性被破坏: %s", x.URL)
		}
	}
}
