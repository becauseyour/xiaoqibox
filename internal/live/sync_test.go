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
		Source:   "内置源-1",
		URL:      "http://a/1.m3u8",
	}}
	m.fetchedAt["内置源-1"] = 12345
	m.saveCache(chs)

	// 重新加载后，分组原始名与拉取时间都要保住
	m.fetchedAt = map[string]int64{}
	got := m.loadCache()
	if len(got) != 1 || got[0].RawGroup != "游戏天地" {
		t.Fatalf("缓存丢失原始分组: %+v", got)
	}
	if m.fetchedAt["内置源-1"] != 12345 {
		t.Fatalf("缓存丢失拉取时间: %+v", m.fetchedAt)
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
	want := filepath.Join(dir, "live", "channels.json")
	if m.cachePath() != want {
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
		{Name: "戊", URL: "https://e/new.m3u", URLChangedAt: 200}, // 没有拉取记录
	}
	fetchedAt := map[string]int64{
		"乙": 500,
		"丙": 150, // 晚于地址变更时间
		"丁": 100,
	}
	results := []SourceResult{
		{Name: "甲", Err: nil},
		{Name: "乙", Err: nil},
		{Name: "丙", Err: nil},
		{Name: "丁", Err: errors.New("超时")}, // 拉取失败，不能动旧数据
		{Name: "戊", Err: nil},
	}

	got := switchedSources(infos, fetchedAt, results)
	want := map[string]bool{"甲": true, "戊": true}
	if len(got) != len(want) {
		t.Fatalf("作废源不匹配: %v", got)
	}
	for _, n := range got {
		if !want[n] {
			t.Fatalf("不该作废的源被作废了: %s（全部: %v）", n, got)
		}
	}

	// 老库全部为 0 时，一条都不能作废（避免升级误伤既有缓存）
	zero := []srcInfo{
		{Name: "甲", URLChangedAt: 0},
		{Name: "乙", URLChangedAt: 0},
	}
	if out := switchedSources(zero, map[string]int64{"甲": 1}, results); len(out) != 0 {
		t.Fatalf("老库不该作废缓存: %v", out)
	}
}
