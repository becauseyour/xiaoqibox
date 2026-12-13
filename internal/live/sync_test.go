package live

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/becauseyour/xiaoqibox/internal/store"
)

func TestIsDue(t *testing.T) {
	now := time.Now().Unix()
	m := &Manager{
		fetchedAt: map[int64]int64{},
		bySource:  map[string][]Channel{},
	}
	info := srcInfo{ID: 1, Name: "自建源", Interval: time.Hour}

	// 新源：没有拉取时间、没有缓存 -> 到期
	if !m.isDue(info, now, false) {
		t.Fatal("新源应立即到期")
	}

	// 有拉取时间但缓存被清空（停用后重新启用）-> 仍应到期
	m.fetchedAt[info.ID] = now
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

	// 地址改过但还没成功拉过 -> 不论间隔都要到期
	changed := srcInfo{ID: 1, Name: "自建源", Interval: time.Hour, URLChangedAt: now + 10}
	if !m.isDue(changed, now+20, false) {
		t.Fatal("改过地址的源应立即到期，否则要等一整个间隔")
	}
	// 改完之后已成功拉过 -> 回到正常间隔判断
	m.fetchedAt[changed.ID] = now + 30
	if m.isDue(changed, now+40, false) {
		t.Fatal("新地址已拉过，不该每分钟重拉")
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
	m.fetchedAt[7] = 1234567
	m.saveCache(chs, nil)

	// 换一个 Manager 实例模拟进程重启
	m2 := NewManager(st, dir, time.Hour, false, 2)
	got, _ := m2.loadCache()
	if len(got) != 1 || got[0].RawGroup != "游戏天地" {
		t.Fatalf("缓存丢失原始分组: %+v", got)
	}
	if m2.fetchedAt[7] != 1234567 {
		t.Fatalf("缓存丢失拉取时间: %d", m2.fetchedAt[7])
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
		{ID: 1, Name: "甲", URL: "https://a/new.m3u", URLChangedAt: 100}, // 改完还没成功拉过
		{ID: 2, Name: "乙", URL: "https://b/same.m3u", URLChangedAt: 0},  // 从没改过（含老库）
		{ID: 3, Name: "丙", URL: "https://c/ok.m3u", URLChangedAt: 100},  // 改过，之后已成功拉过一次
		{ID: 4, Name: "丁", URL: "https://d/broken.m3u", URLChangedAt: 300},
	}
	fetchedAt := map[int64]int64{
		1: 50, // 拉取早于改地址 -> 缓存是旧地址的
		2: 200,
		3: 200, // 拉取晚于改地址 -> 已经是最新数据
		4: 50,
	}
	results := []SourceResult{
		{Name: "甲", Err: nil},
		{Name: "乙", Err: nil},
		{Name: "丙", Err: nil},
		{Name: "丁", Err: errors.New("timeout")}, // 新地址拉不到，先留着旧数据
	}
	got := switchedSources(infos, fetchedAt, results)
	if len(got) != 1 || got[0].Name != "甲" {
		t.Fatalf("应只作废「甲」，实际: %v", got)
	}

	// 没有拉取记录（新库/首次启动）时，改过地址的源也算变更
	if n := switchedSources(infos[:1], map[int64]int64{}, results); len(n) != 1 {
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

// TestApplyProbeResultsKeepsPerSource 测速精简后，单源订阅仍要拿到该源自己的线路。
// 全局精简是「每频道在所有源里留最快 keep 条」，慢的源可能一条不剩；
// 按源精简是「这个源自己每频道留 keep 条」，两者不能混用。
func TestApplyProbeResultsKeepsPerSource(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	dir := t.TempDir()
	m := NewManager(st, dir, time.Hour, true, 1)
	chs := []Channel{
		{Name: "CCTV1", URL: "http://a/1.ts", Source: "源A"},
		{Name: "CCTV1", URL: "http://b/1.ts", Source: "源B"},
		{Name: "CCTV2", URL: "http://a/2.ts", Source: "源A"},
		{Name: "CCTV2", URL: "http://b/2.ts", Source: "源B"},
	}
	// 只有源 B 可播，全局精简后源 A 会被全部挤掉
	latency := map[string]int{"http://b/1.ts": 10, "http://b/2.ts": 10}
	m.applyProbeResults(chs, latency)

	all := m.Playlist()
	if strings.Contains(all, "http://a/") {
		t.Fatalf("全量列表应只保留最快线路:\n%s", all)
	}
	a := m.PlaylistOf([]string{"源A"})
	if got := strings.Count(a, "http://a/"); got != 2 {
		t.Fatalf("单源订阅丢了源 A 的线路（%d/2）:\n%s", got, a)
	}
	if strings.Contains(a, "http://b/") {
		t.Fatalf("单源订阅混进了别的源:\n%s", a)
	}

	// 重启后从缓存恢复，也不能退化成全局精简结果
	m2 := NewManager(st, dir, time.Hour, true, 1)
	m2.Restore()
	a2 := m2.PlaylistOf([]string{"源A"})
	if got := strings.Count(a2, "http://a/"); got != 2 {
		t.Fatalf("重启后单源订阅丢了源 A 的线路（%d/2）:\n%s", got, a2)
	}
}

// TestPickSourceData 逐源判断新数据能否采纳：
// 一个源缩水或失败，不能连带拖住其它正常源的更新。
func TestPickSourceData(t *testing.T) {
	mk := func(n int, src string) []Channel {
		out := make([]Channel, n)
		for i := range out {
			out[i] = Channel{Name: "频道", URL: "http://x", Source: src}
		}
		return out
	}
	due := []srcInfo{{Name: "正常"}, {Name: "缩水"}, {Name: "失败"}, {Name: "新源"}}
	cached := map[string][]Channel{
		"正常": mk(100, "正常"),
		"缩水": mk(100, "缩水"),
		"失败": mk(100, "失败"),
	}
	fresh := map[string][]Channel{
		"正常": mk(98, "正常"),
		"缩水": mk(30, "缩水"), // 只剩三成，判定为源站异常
		"新源": mk(8, "新源"),  // 首次拉取，没有旧数据可比
	}
	results := []SourceResult{
		{Name: "正常"}, {Name: "缩水"}, {Name: "新源"},
		{Name: "失败", Err: errors.New("timeout")},
	}

	accepted, degraded := pickSourceData(due, cached, fresh, results)
	if strings.Join(accepted, ",") != "正常,新源" {
		t.Fatalf("应采纳的源不对: %v", accepted)
	}
	if strings.Join(degraded, ",") != "缩水,失败" {
		t.Fatalf("应降级的源不对: %v", degraded)
	}
}

// TestFetchStateFollowsRename 拉取状态按源主键记。
// 按名称记时，管理端改个名字就会被当成新源立刻重拉一遍，旧名字的记录还会一直留着。
func TestFetchStateFollowsRename(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.AddLiveSource("老名字", "http://x/a.m3u", "", true, 0); err != nil {
		t.Fatal(err)
	}
	list, _ := st.ListLiveSources(true)
	id := list[0].ID

	m := NewManager(st, t.TempDir(), time.Hour, false, 2)
	m.loadCache() // 没有缓存文件时也要能把 fetchedAt 用起来
	now := time.Now().Unix()
	m.mu.Lock()
	m.fetchedAt[id] = now
	m.bySource = map[string][]Channel{
		"老名字": {{Name: "频道", Source: "老名字", URL: "http://x/1.ts"}},
	}
	m.mu.Unlock()

	if err := st.UpdateLiveSource(id, "新名字", "http://x/a.m3u"); err != nil {
		t.Fatal(err)
	}
	info := m.sourceInfos()[0]
	if info.Name != "新名字" {
		t.Fatalf("改名没生效: %s", info.Name)
	}
	// 只改了名字：不该被判成到期（否则每改一次名就白拉一遍）
	m.mu.Lock()
	m.bySource["新名字"] = m.bySource["老名字"]
	delete(m.bySource, "老名字")
	m.mu.Unlock()
	if m.isDue(info, now+60, false) {
		t.Fatal("只改名字不该触发重拉")
	}
}

// TestLoadLegacyCacheByName 老版本缓存里 fetched_at 的键是源名（字符串），
// 解到 map[int64]int64 会失败。以前整份缓存被丢弃，升级后第一轮同步
// 把所有源当成从没拉过而整批重拉。现在剥离该字段单独兼容。
func TestLoadLegacyCacheByName(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.AddLiveSource("甲源", "http://x/a.m3u", "", true, 0); err != nil {
		t.Fatal(err)
	}
	list, _ := st.ListLiveSources(true)
	id := list[0].ID

	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "live"), 0o755); err != nil {
		t.Fatal(err)
	}
	legacy := `{"saved_at":"2024-01-01T00:00:00Z",
 "channels":[{"name":"CCTV1","url":"http://x/1.ts","source":"甲源"}],
 "fetched_at":{"甲源":1700000000,"已删除的源":1600000000}}`
	if err := os.WriteFile(filepath.Join(dir, "live", "channels.json"), []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}

	m := NewManager(st, dir, time.Hour, false, 2)
	chs, _ := m.loadCache()
	if len(chs) != 1 {
		t.Fatalf("老缓存应能被读出: %+v", chs)
	}
	if got := m.fetchedAt[id]; got != 1700000000 {
		t.Fatalf("老缓存的拉取时间应换算到主键 %d 上，实际: %v", id, m.fetchedAt)
	}
	if len(m.fetchedAt) != 1 {
		t.Fatalf("对不上的源名应被丢弃，实际: %v", m.fetchedAt)
	}
}

// TestReconcileDropsDisabledSource 停用一个源之后，它的频道必须立刻从
// /live/{id}.m3u 里消失。以前残留会一直留着，源没有数据时 PlaylistOf
// 还会退回全量，客户端看到的是别的源的列表。
func TestReconcileDropsDisabledSource(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.AddLiveSource("甲源", "http://x/a.m3u", "", true, 0); err != nil {
		t.Fatal(err)
	}
	if err := st.AddLiveSource("乙源", "http://x/b.m3u", "", true, 0); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	m := NewManager(st, dir, time.Hour, false, 2)
	m.publishWith([]Channel{
		{Name: "CCTV1", URL: "http://a/1.ts", Source: "甲源"},
		{Name: "CCTV1", URL: "http://b/1.ts", Source: "乙源"},
	}, map[string][]Channel{
		"甲源": {{Name: "CCTV1", URL: "http://a/1.ts", Source: "甲源"}},
		"乙源": {{Name: "CCTV1", URL: "http://b/1.ts", Source: "乙源"}},
	})

	list, _ := st.ListLiveSources(true)
	if err := st.SetLiveSourceEnabled(list[0].ID, false); err != nil {
		t.Fatal(err)
	}
	m.Reconcile()

	jia := m.PlaylistOf([]string{"甲源"})
	if strings.Contains(jia, "http://a/1.ts") {
		t.Fatalf("停用的源仍能被订阅到:\n%s", jia)
	}
	if strings.Contains(jia, "http://b/1.ts") {
		t.Fatalf("停用的源退回成了全量（混进别的源）:\n%s", jia)
	}
	yi := m.PlaylistOf([]string{"乙源"})
	if !strings.Contains(yi, "http://b/1.ts") {
		t.Fatalf("正常源被误删:\n%s", yi)
	}
	// 重启后缓存里也不能再有停用源
	m2 := NewManager(st, dir, time.Hour, false, 2)
	_, bySrc := m2.loadCache()
	if _, ok := bySrc["甲源"]; ok {
		t.Fatalf("缓存里仍留着停用源: %v", bySrc)
	}
}

// TestApplyProbeResultsPerSourceThreshold 可播率保护要按源判断。
// 一个源可达、另一个源整段被墙时，整体通过率仍有 50%，只看整体会把被墙源的
// 线路全剔除；只看整体时单个源整体不可达也会把它的线路全部剔掉。
func TestApplyProbeResultsPerSourceThreshold(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	m := NewManager(st, t.TempDir(), time.Hour, true, 1)

	// 源A 全通，源B 全挂
	var chs []Channel
	latency := map[string]int{}
	for i := 0; i < 10; i++ {
		u1 := fmt.Sprintf("http://a/%d.ts", i)
		chs = append(chs,
			Channel{Name: "C" + string(rune('A'+i)), URL: u1, Source: "源A"},
			Channel{Name: "C" + string(rune('A'+i)), URL: fmt.Sprintf("http://b/%d.ts", i), Source: "源B"},
		)
		latency[u1] = 10
	}
	m.applyProbeResults(chs, latency)
	b := m.PlaylistOf([]string{"源B"})
	if got := strings.Count(b, "http://b/"); got != 10 {
		t.Fatalf("整段被墙的源应原样保留 10 条，实际 %d 条:\n%s", got, b)
	}

	// 单源场景：唯一的源只有 10% 可播，同样要整源保留
	m2 := NewManager(st, t.TempDir(), time.Hour, true, 2)
	var only []Channel
	lat := map[string]int{}
	for i := 0; i < 20; i++ {
		u := fmt.Sprintf("http://s/%d.ts", i)
		only = append(only, Channel{Name: "C" + string(rune('A'+i)), URL: u, Source: "源S"})
		if i < 2 {
			lat[u] = 20
		}
	}
	m2.applyProbeResults(only, lat)
	if got := strings.Count(m2.Playlist(), "http://s/"); got != 20 {
		t.Fatalf("可播率过低的单源应整源保留，实际只剩 %d 条", got)
	}
}

// TestReconcileRenameKeepsData 改名之后立刻 Reconcile，不能把该源的数据整段抹掉。
//
// Reconcile 是纯内存裁剪，不联网。按名字重建时，库里已经是新名字、bySource 里
// 还是旧名字，两边对不上就等于「这个源没数据」。管理端改名后紧跟着的
// SyncOrRetry 若失败或被骤减保护降级，用户订阅里这个源就一直是空的。
func TestReconcileRenameKeepsData(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.AddLiveSource("甲源", "http://x/a.m3u", "", true, 0); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	m := NewManager(st, dir, time.Hour, false, 2)
	pub := []Channel{
		{Name: "CCTV1", URL: "http://a/1.ts", Source: "甲源"},
		{Name: "CCTV2", URL: "http://a/2.ts", Source: "甲源"},
	}
	m.publishWith(pub, map[string][]Channel{"甲源": pub})

	list, _ := st.ListLiveSources(true)
	oldName := list[0].Name
	if err := st.UpdateLiveSource(list[0].ID, "甲源改名", "http://x/a.m3u"); err != nil {
		t.Fatal(err)
	}
	// 与 handleAdminLiveEdit 的调用顺序一致
	m.RenameSource(oldName, "甲源改名")
	m.Reconcile()

	inMem := m.Playlist()
	if !strings.Contains(inMem, "http://a/1.ts") {
		t.Fatalf("改名后内存里的源数据被抹掉:\n%s", inMem)
	}
	// 重启读缓存也不能空
	m2 := NewManager(st, dir, time.Hour, false, 2)
	chans, bySrc := m2.loadCache()
	if len(chans) == 0 {
		t.Fatalf("改名后缓存被写空")
	}
	if len(bySrc["甲源改名"]) == 0 {
		t.Fatalf("缓存里没有新名字的源: %v", bySrc)
	}
}
