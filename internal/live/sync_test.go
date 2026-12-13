package live

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/becauseyour/xiaoqibox/internal/store"
)

func TestIsDue(t *testing.T) {
	now := time.Now().Unix()
	m := &Manager{
		fetchedAt: map[string]int64{},
		bySource:  map[string][]Channel{},
	}
	info := srcInfo{Name: "自建源", Interval: time.Hour}

	// 新源：没有拉取时间、没有缓存 -> 到期
	if !m.isDue(info, now, false) {
		t.Fatal("新源应立即到期")
	}

	// 有拉取时间但缓存被清空（停用后重新启用）-> 仍应到期
	m.fetchedAt[info.Name] = now
	if !m.isDue(info, now, false) {
		t.Fatal("无缓存数据的源应强制到期")
	}

	// 有拉取时间且有缓存、未到间隔 -> 不到期
	m.bySource[info.Name] = []Channel{{Name: "测试频道", Source: info.Name}}
	if m.isDue(info, now, false) {
		t.Fatal("未到间隔不该重复拉取")
	}

	// 到间隔 -> 到期
	if !m.isDue(info, now+3600, false) {
		t.Fatal("到达间隔应到期")
	}

	// 手动强制 -> 一定到期
	if !m.isDue(info, now, true) {
		t.Fatal("force 应无条件到期")
	}
}

func TestCacheKeepsRawGroupAndFetchedAt(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	dir := t.TempDir()
	m := NewManager(st, dir, time.Hour, false, 2)

	chs := []Channel{{
		Name:     "游戏频道",
		Group:    "游戏天地",
		RawGroup: "游戏天地",
		Source:   "自建源",
		URL:      "http://example.com/g.m3u8",
	}}
	m.fetchedAt["自建源"] = 1234567
	m.saveCache(chs)

	// 换一个 Manager 实例模拟进程重启
	m2 := NewManager(st, dir, time.Hour, false, 2)
	got := m2.loadCache()
	if len(got) != 1 || got[0].RawGroup != "游戏天地" {
		t.Fatalf("缓存丢失原始分组: %+v", got)
	}
	if m2.fetchedAt["自建源"] != 1234567 {
		t.Fatalf("缓存丢失拉取时间: %d", m2.fetchedAt["自建源"])
	}
}

func TestApplyGroupStrategyIdempotent(t *testing.T) {
	custom := map[string]bool{"自建源": true}
	builtin := map[string]bool{"内置源": true}
	chs := []Channel{
		{Name: "a", Group: "其他", RawGroup: "游戏天地", Source: "自建源"},
		{Name: "b", Group: "少儿", RawGroup: "动漫新番", Source: "自建源"},
		{Name: "c", Group: "央视", RawGroup: "央视", Source: "内置源"},
	}
	once := ApplyGroupStrategy(chs, custom, builtin)
	twice := ApplyGroupStrategy(once, custom, builtin)
	for i := range once {
		if once[i].Group != twice[i].Group {
			t.Fatalf("分组策略不幂等: #%d %q -> %q", i, once[i].Group, twice[i].Group)
		}
	}
	if once[0].Group != "游戏天地" || once[1].Group != "动漫新番" {
		t.Fatalf("原始分组未生效: %+v", once)
	}
}

func TestSourceInfosInterval(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	// 内置源跟随全局 24h，自建源单独 30 分钟
	if err := st.SeedLiveSources(); err != nil {
		t.Fatal(err)
	}
	if err := st.AddLiveSource("快速源", "http://x/l.m3u", "", true, 30); err != nil {
		t.Fatal(err)
	}
	m := NewManager(st, t.TempDir(), 24*time.Hour, false, 2)
	infos := m.sourceInfos()
	if len(infos) != 4 {
		t.Fatalf("启用源数量不对: %d", len(infos))
	}
	for _, s := range infos {
		if s.Name == "快速源" && s.Interval != 30*time.Minute {
			t.Fatalf("独立间隔未生效: %v", s.Interval)
		}
		if s.Name == "内置源-1" && s.Interval != 24*time.Hour {
			t.Fatalf("内置源应跟随全局: %v", s.Interval)
		}
	}
}

func TestCacheDirUsesDataDir(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	dir := t.TempDir()
	m := NewManager(st, dir, time.Hour, false, 2)
	if m.cachePath() != filepath.Join(dir, "live", "channels.json") {
		t.Fatalf("缓存路径不对: %s", m.cachePath())
	}
}

// TestSyncBusyIsDistinguishable 「另一轮同步在跑」必须能和真正的失败区分开，
// 否则调用方（改完地址立刻重拉、同步按钮后接测速）无法决定该不该重试。
func TestSyncBusyIsDistinguishable(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	m := NewManager(st, t.TempDir(), time.Hour, false, 2)

	// 模拟定时同步正在跑
	if !m.tryLockSync() {
		t.Fatal("首次抢锁应该成功")
	}
	err = m.Sync(context.Background())
	if !errors.Is(err, ErrSyncBusy) {
		t.Fatalf("应返回 ErrSyncBusy，实际: %v", err)
	}

	// 释放后必须能重新抢到，不能把锁丢掉
	m.unlockSync()
	if !m.tryLockSync() {
		t.Fatal("释放后应能重新抢到锁")
	}
	m.unlockSync()
	if !m.tryLockSync() {
		t.Fatal("锁释放不彻底，之后所有同步都会被拒绝")
	}
	m.unlockSync()
}

// TestSwitchedSources 地址改过之后，旧缓存必须作废，否则「数量骤减」保护
// 会把新地址当成源站异常，导致改了地址却没生效。
func TestSwitchedSources(t *testing.T) {
	infos := []srcInfo{
		{Name: "甲", URL: "https://a/new.m3u", URLChangedAt: 100}, // 改完还没成功拉过
		{Name: "乙", URL: "https://b/same.m3u", URLChangedAt: 0},  // 从没改过（含老库）
		{Name: "丙", URL: "https://c/ok.m3u", URLChangedAt: 100},  // 改过，之后已成功拉过一次
		{Name: "丁", URL: "https://d/broken.m3u", URLChangedAt: 300},
	}
	fetchedAt := map[string]int64{
		"甲": 50,  // 拉取早于改地址 -> 缓存是旧地址的
		"乙": 200, //
		"丙": 200, // 拉取晚于改地址 -> 已经是最新数据
		"丁": 50,
	}
	results := []SourceResult{
		{Name: "甲", Err: nil},
		{Name: "乙", Err: nil},
		{Name: "丙", Err: nil},
		{Name: "丁", Err: errors.New("timeout")}, // 新地址拉不到，先留着旧数据
	}
	got := switchedSources(infos, fetchedAt, results)
	if len(got) != 1 || got[0] != "甲" {
		t.Fatalf("应只作废「甲」，实际: %v", got)
	}

	// 没有拉取记录（新库/首次启动）时，改过地址的源也算变更
	if n := switchedSources(infos[:1], map[string]int64{}, results); len(n) != 1 {
		t.Fatalf("无拉取记录时应作废: %v", n)
	}

	// 全部拉取失败时也不作废，保留旧数据
	allFail := []SourceResult{
		{Name: "甲", Err: errors.New("x")},
		{Name: "乙", Err: errors.New("x")},
		{Name: "丙", Err: errors.New("x")},
		{Name: "丁", Err: errors.New("x")},
	}
	if n := switchedSources(infos, fetchedAt, allFail); len(n) != 0 {
		t.Fatalf("拉取失败不该作废: %v", n)
	}
}
