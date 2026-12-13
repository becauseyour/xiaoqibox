package live

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/becauseyour/xiaoqibox/internal/store"
)

// Stats 同步状态。
type Stats struct {
	Channels  int            `json:"channels"`    // 线路总数
	Unique    int            `json:"unique"`      // 去重后频道数
	Groups    int            `json:"groups"`      // 分组数
	LastSync  time.Time      `json:"last_sync"`   // 上次同步时间
	LastMode  string         `json:"last_mode"`   // 在线更新 / 缓存降级
	LastError string         `json:"last_error"`  // 最近一次错误
	Succeeded int            `json:"succeeded"`   // 成功源数
	SourceRes []SourceResult `json:"source_res"`  // 各源明细
	SpeedTest bool           `json:"speedtest"`   // 是否开启了测速
	Testing   bool           `json:"testing"`     // 是否正在测速
	TestedOK  int            `json:"tested_ok"`   // 测速通过的线路数
	KeepPerCh int            `json:"keep_per_ch"` // 每频道保留线路数
}

// Manager 直播同步管理器。
type Manager struct {
	st        *store.Store
	dataDir   string
	interval  time.Duration
	speedtest bool
	keep      int

	mu        sync.RWMutex
	channels  []Channel
	bySource  map[string][]Channel // 按直播源分组（订阅方案按源输出用）
	fetchedAt map[string]int64     // 每个源上次成功拉取的 Unix 秒
	groups    []Group
	stats     Stats
	playlist  string
	syncing   bool
}

type cacheFile struct {
	SavedAt   time.Time            `json:"saved_at"`
	Channels  []Channel            `json:"channels"`
	BySource  map[string][]Channel `json:"by_source,omitempty"`
	FetchedAt map[string]int64     `json:"fetched_at,omitempty"`
}

// NewManager 创建管理器。
func NewManager(st *store.Store, dataDir string, interval time.Duration, speedtest bool, keep int) *Manager {
	if interval <= 0 {
		interval = 24 * time.Hour
	}
	if keep <= 0 {
		keep = 2
	}
	return &Manager{
		st:        st,
		dataDir:   filepath.Join(dataDir, "live"),
		interval:  interval,
		speedtest: speedtest,
		keep:      keep,
		fetchedAt: map[string]int64{},
		stats:     Stats{SpeedTest: speedtest, KeepPerCh: keep},
	}
}

func (m *Manager) logf(format string, args ...any) {
	log.Printf("[直播] "+format, args...)
}

func (m *Manager) cachePath() string    { return filepath.Join(m.dataDir, "channels.json") }
func (m *Manager) playlistPath() string { return filepath.Join(m.dataDir, "xiaoqi.m3u") }

func (m *Manager) loadCache() []Channel {
	b, err := os.ReadFile(m.cachePath())
	if err != nil {
		return nil
	}
	var cf cacheFile
	if err := json.Unmarshal(b, &cf); err != nil {
		return nil
	}
	// 老缓存没有 by_source，按需重建
	if len(cf.BySource) == 0 && len(cf.Channels) > 0 {
		cf.BySource = groupBySource(cf.Channels)
	}
	if cf.FetchedAt == nil {
		cf.FetchedAt = map[string]int64{}
	}
	m.mu.Lock()
	m.bySource = cf.BySource
	m.fetchedAt = cf.FetchedAt
	m.mu.Unlock()
	return cf.Channels
}

func (m *Manager) saveCache(chs []Channel) {
	if err := os.MkdirAll(m.dataDir, 0o755); err != nil {
		return
	}
	m.mu.RLock()
	fetched := make(map[string]int64, len(m.fetchedAt))
	for k, v := range m.fetchedAt {
		fetched[k] = v
	}
	m.mu.RUnlock()
	b, err := json.MarshalIndent(cacheFile{
		SavedAt:   time.Now(),
		Channels:  chs,
		BySource:  groupBySource(chs),
		FetchedAt: fetched,
	}, "", "  ")
	if err != nil {
		return
	}
	tmp := m.cachePath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return
	}
	_ = os.Rename(tmp, m.cachePath())
}

// srcInfo 一个启用源及其有效更新间隔。
type srcInfo struct {
	Name     string
	URL      string
	Interval time.Duration // 有效间隔：源单独设置优先，否则全局
	// URLChangedAt 地址最后一次被修改的时间。晚于缓存拉取时间就说明
	// 缓存数据是旧地址拉回来的，不能再拿来比较。
	URLChangedAt int64
}

// sourceInfos 取出启用的源（保持入库顺序）及各自有效更新间隔。
func (m *Manager) sourceInfos() []srcInfo {
	list, err := m.st.ListLiveSources(true)
	if err != nil {
		return nil
	}
	out := make([]srcInfo, 0, len(list))
	for _, s := range list {
		iv := m.interval
		if s.IntervalMin > 0 {
			iv = time.Duration(s.IntervalMin) * time.Minute
		}
		if iv <= 0 {
			iv = 24 * time.Hour
		}
		out = append(out, srcInfo{Name: s.Name, URL: s.URL, Interval: iv, URLChangedAt: s.URLChangedAt})
	}
	return out
}

// isDue 判断某个源是否到更新点。force=true 时一律到期（手动全量同步）。
// 缓存里没有该源数据时也强制到期：覆盖新增源、停用后重新启用、
// 以及上次拉取失败但时间曾被记录的场景，避免长期拿不到数据。
func (m *Manager) isDue(info srcInfo, now int64, force bool) bool {
	if force {
		return true
	}
	m.mu.RLock()
	last := m.fetchedAt[info.Name]
	hasData := len(m.bySource[info.Name]) > 0
	m.mu.RUnlock()
	return last == 0 || !hasData || now-last >= int64(info.Interval/time.Second)
}

// Sync 强制全量同步所有启用源（手动「立即重新拉取」与首次启动用）。
func (m *Manager) Sync(ctx context.Context) error {
	_, err := m.sync(ctx, true)
	return err
}

// ErrSyncBusy 另一轮同步正在进行。
var ErrSyncBusy = errors.New("同步正在进行中")

// syncRetryWindow 抢不到同步锁时最多等多久。等这么久只是为了让「改完地址」
// 那一轮排在当前这轮后面执行一次，而不是被直接丢掉。
const syncRetryWindow = 3 * time.Minute

// SyncOrRetry 等当前这轮同步结束后再跑一轮强制全量同步；等不到就放弃。
//
// 在「源配置刚被改动」的地方用它：改动必须在随后的一轮里生效，直接 Sync 碰巧
// 撞上定时同步会被拒掉，用户看到的就是「改了没反应」。
func (m *Manager) SyncOrRetry(ctx context.Context) error {
	deadline := time.Now().Add(syncRetryWindow)
	for {
		err := m.Sync(ctx)
		if !errors.Is(err, ErrSyncBusy) {
			return err
		}
		if time.Now().After(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
}

// tryLockSync 抢同步锁；已有同步在跑时返回 false。
func (m *Manager) tryLockSync() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.syncing {
		return false
	}
	m.syncing = true
	return true
}

func (m *Manager) unlockSync() {
	m.mu.Lock()
	m.syncing = false
	m.mu.Unlock()
}

// syncAuto 定时检查，只拉取已到更新点的源；返回是否有源实际刷新。
func (m *Manager) syncAuto(ctx context.Context) (bool, error) {
	return m.sync(ctx, false)
}

// sync 执行一次同步：force=true 拉全部源，否则只拉到期的源，
// 未到期的源沿用上一次缓存。返回是否有源实际被拉取。
func (m *Manager) sync(ctx context.Context, force bool) (bool, error) {
	// 「另一轮同步进行中」不是错误，必须单列。以前和真正的失败共用一个 error
	// 返回：管理端改完地址立刻触发的那一轮，碰上定时同步就会被吞掉，而
	// 「同步」按钮拿到 error 还会跳过测速，表现是点了一次什么也没发生。
	if !m.tryLockSync() {
		return false, ErrSyncBusy
	}
	defer m.unlockSync()

	start := time.Now()
	infos := m.sourceInfos()
	if len(infos) == 0 {
		m.logf("没有启用的直播源，跳过")
		return false, fmt.Errorf("没有启用的直播源")
	}

	// 分出本次到期的源
	now := time.Now().Unix()
	due := make([]srcInfo, 0, len(infos))
	for _, s := range infos {
		if m.isDue(s, now, force) {
			due = append(due, s)
		}
	}
	if len(due) == 0 {
		m.logf("检查 %d 个源，均未到更新点，跳过", len(infos))
		return false, nil
	}

	m.logf("开始同步直播源：%d/%d 个源到期", len(due), len(infos))
	src := make(map[string]string, len(due))
	order := make([]string, 0, len(due))
	for _, s := range due {
		src[s.Name] = s.URL
		order = append(order, s.Name)
	}

	fresh, results := FetchAll(ctx, src, order)
	okCount := 0
	for _, r := range results {
		if r.Err == nil {
			okCount++
			mirror := ""
			if r.UsedURL != "" && r.UsedURL != r.URL {
				mirror = "（经镜像 " + hostOf(r.UsedURL) + "）"
			}
			m.logf("源 %s 成功：%d 个频道（%.1fs）%s", r.Name, r.Count, r.Duration.Seconds(), mirror)
		} else {
			m.logf("源 %s 失败：%v", r.Name, r.Err)
		}
	}

	// 以缓存为底，成功拉取的源覆盖为新数据；失败的源保留旧数据
	cached := m.loadCache()
	m.mu.RLock()
	cachedBySource := make(map[string][]Channel, len(m.bySource))
	for k, v := range m.bySource {
		cachedBySource[k] = append([]Channel(nil), v...)
	}
	fetchedAt := make(map[string]int64, len(m.fetchedAt))
	for k, v := range m.fetchedAt {
		fetchedAt[k] = v
	}
	m.mu.RUnlock()

	// 地址改过之后拉回来的频道数往往比旧地址少很多，留着旧数据会让下面的
	// 「数量骤减」保护把新地址误判成源站异常，改了不生效。这里先把这些源的
	// 旧数据踢出比较；只用「地址修改时间晚于上次成功拉取时间」判定，重启后
	// 依然有效，老库（url_changed_at=0）也不会被误伤。
	switched := switchedSources(infos, fetchedAt, results)
	for _, name := range switched {
		delete(cachedBySource, name)
		m.mu.Lock()
		delete(m.fetchedAt, name)
		m.mu.Unlock()
	}
	if len(switched) > 0 {
		m.logf("源地址有变更，旧缓存作废：%s", strings.Join(switched, "、"))
	}

	mode := "在线更新"
	// 到期源全部失败且没有任何缓存 -> 真的没数据
	if okCount == 0 && len(cached) == 0 {
		m.mu.Lock()
		m.stats.LastError = "所有到期源均失败且无缓存"
		m.stats.LastSync = time.Now()
		m.mu.Unlock()
		return true, fmt.Errorf("所有到期源均失败且无可用缓存")
	}

	// 骤减比较只看「本次到期的源」在缓存里的数量，
	// 不能拿局部拉取量跟全量缓存比，否则单源更新永远被误判为骤减。
	cachedDue := 0
	for _, s := range due {
		cachedDue += len(cachedBySource[s.Name])
	}
	degraded := okCount == 0 || (cachedDue > 0 && len(fresh) < cachedDue*6/10)
	if okCount == 0 {
		m.logf("到期源全部失败，降级使用缓存（%d 条）", len(cached))
		mode = "缓存降级"
	} else if degraded {
		m.logf("到期源数量骤减（%d -> %d），保留缓存", cachedDue, len(fresh))
		mode = "缓存降级"
	}

	bySource := cachedBySource
	if !degraded {
		for name, chs := range groupBySource(fresh) {
			bySource[name] = chs
		}
	}
	// 合并所有启用源的频道，顺序稳定
	channels := make([]Channel, 0, 2048)
	for _, s := range infos {
		channels = append(channels, bySource[s.Name]...)
	}

	// 降级的源不更新时间，下个周期会再试
	if !degraded {
		m.mu.Lock()
		for _, r := range results {
			if r.Err == nil {
				m.fetchedAt[r.Name] = now
			}
		}
		m.mu.Unlock()
	}

	lines, uniq := CountChannels(channels)
	m.publish(channels)
	m.saveCache(channels)
	groups := m.Groups()

	m.mu.Lock()
	m.stats.Channels = lines
	m.stats.Unique = uniq
	m.stats.Groups = len(groups)
	m.stats.LastSync = time.Now()
	m.stats.LastMode = mode
	m.stats.Succeeded = okCount
	m.stats.SourceRes = results
	m.stats.LastError = ""
	m.mu.Unlock()

	m.logf("发布完成：%d 条线路 / %d 个频道 / %d 个分组（%s，耗时 %.1fs）",
		lines, uniq, len(groups), mode, time.Since(start).Seconds())
	return true, nil
}

// switchedSources 找出「缓存建立之后地址又被改过」的源，且本次拉取成功。
//
// 判断依据是地址修改时间晚于上次成功拉取时间：这时缓存里的频道是旧地址拉回来
// 的，如果继续拿它参与「数量骤减」比较，新地址（通常频道少很多）会被判成源站
// 异常，整批退回旧缓存——表现为「改了地址却没生效」。时间存在库里，重启后
// 依然有效；老库该字段为 0，永远不满足条件，不会误伤既有缓存。
// 拉取失败时不动旧数据，宁可先留着也不要把一个源清空。
func switchedSources(infos []srcInfo, fetchedAt map[string]int64, results []SourceResult) []string {
	var out []string
	for _, s := range infos {
		if s.URLChangedAt <= 0 || s.URLChangedAt <= fetchedAt[s.Name] {
			continue
		}
		for _, r := range results {
			if r.Name == s.Name && r.Err == nil {
				out = append(out, s.Name)
				break
			}
		}
	}
	return out
}

// groupBySource 按直播源名称分桶。
func groupBySource(channels []Channel) map[string][]Channel {
	out := map[string][]Channel{}
	for _, c := range channels {
		out[c.Source] = append(out[c.Source], c)
	}
	return out
}

// applyGroupStrategy 按启用源的「内置 / 自用」身份决定分组命名策略。
func (m *Manager) applyGroupStrategy(channels []Channel) []Channel {
	list, err := m.st.ListLiveSources(true)
	if err != nil || len(list) == 0 {
		return channels
	}
	custom, builtin := map[string]bool{}, map[string]bool{}
	for _, s := range list {
		if s.Builtin {
			builtin[s.Name] = true
		} else {
			custom[s.Name] = true
		}
	}
	return ApplyGroupStrategy(channels, custom, builtin)
}

// publish 生成分组与播放列表（内存 + 落盘）。
func (m *Manager) publish(channels []Channel) {
	channels = m.applyGroupStrategy(channels)
	groups := BuildGroups(channels)
	text := BuildM3U(groups)

	m.mu.Lock()
	m.channels = channels
	m.bySource = groupBySource(channels)
	m.groups = groups
	m.playlist = text
	m.mu.Unlock()

	if err := os.MkdirAll(m.dataDir, 0o755); err == nil {
		tmp := m.playlistPath() + ".tmp"
		if os.WriteFile(tmp, []byte(text), 0o644) == nil {
			_ = os.Rename(tmp, m.playlistPath())
		}
	}
}

// BuildM3U 生成 M3U 文本。
func BuildM3U(groups []Group) string {
	var b strings.Builder
	b.Grow(1 << 20)
	b.WriteString("#EXTM3U\n")
	for _, g := range groups {
		for _, c := range g.Channels {
			b.WriteString(`#EXTINF:-1 tvg-name="`)
			b.WriteString(escapeAttr(c.Name))
			b.WriteString(`"`)
			if c.Logo != "" {
				b.WriteString(` tvg-logo="`)
				b.WriteString(escapeAttr(c.Logo))
				b.WriteString(`"`)
			}
			b.WriteString(` group-title="`)
			b.WriteString(escapeAttr(g.Name))
			b.WriteString(`",`)
			b.WriteString(c.Name)
			b.WriteString("\n")
			b.WriteString(c.URL)
			b.WriteString("\n")
		}
	}
	return b.String()
}

func escapeAttr(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, `"`, `'`), "\n", " ")
}

// Groups 返回当前分组快照（深拷贝，避免调用方误改）。
func (m *Manager) Groups() []Group {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Group, len(m.groups))
	for i, g := range m.groups {
		ch := make([]Channel, len(g.Channels))
		copy(ch, g.Channels)
		out[i] = Group{Name: g.Name, Channels: ch}
	}
	return out
}

// Playlist 返回当前 M3U 文本。
func (m *Manager) Playlist() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.playlist != "" {
		return m.playlist
	}
	// 进程刚启动还没同步时，退回读磁盘
	if b, err := os.ReadFile(m.playlistPath()); err == nil {
		return string(b)
	}
	return "#EXTM3U\n"
}

// SourceStat 单个源的当前状态（管理端展示用）。
type SourceStat struct {
	Name      string `json:"name"`
	Lines     int    `json:"lines"`      // 该源当前贡献的线路数
	Unique    int    `json:"unique"`     // 该源去重后的频道数
	OK        bool   `json:"ok"`         // 上次同步是否成功
	Err       string `json:"err"`        // 失败原因
	Millis    int64  `json:"ms"`         // 拉取耗时
	LastFetch int64  `json:"last_fetch"` // 上次成功拉取的 Unix 秒
}

// SourceStats 汇总每个源当前的结果：成功与否、贡献多少频道。
func (m *Manager) SourceStats() []SourceStat {
	list, _ := m.st.ListLiveSources(false)

	m.mu.RLock()
	bySrc := m.bySource
	res := append([]SourceResult(nil), m.stats.SourceRes...)
	fetched := make(map[string]int64, len(m.fetchedAt))
	for k, v := range m.fetchedAt {
		fetched[k] = v
	}
	m.mu.RUnlock()

	out := make([]SourceStat, 0, len(list))
	for _, src := range list {
		st := SourceStat{Name: src.Name, OK: true, LastFetch: fetched[src.Name]}
		if chs, ok := bySrc[src.Name]; ok {
			st.Lines = len(chs)
			seen := map[string]bool{}
			for _, c := range chs {
				seen[Normalize(c.Name)] = true
			}
			st.Unique = len(seen)
		}
		for _, r := range res {
			if r.Name != src.Name {
				continue
			}
			st.Millis = r.Duration.Milliseconds()
			if r.Err != nil {
				st.OK = false
				st.Err = r.Err.Error()
			}
			break
		}
		if !src.Enabled {
			st.OK = false
			st.Err = "已停用"
		}
		out = append(out, st)
	}
	return out
}

// SourceNames 返回当前已收录频道涉及的源名称。
func (m *Manager) SourceNames() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]string, 0, len(m.bySource))
	for k := range m.bySource {
		out = append(out, k)
	}
	return out
}

// PlaylistOf 输出指定源的 M3U；names 为空时返回全量。
// 若指定源一个频道都没匹配到（刚启动还没同步、或源已改名），退回全量，
// 避免客户端拿到空列表。
func (m *Manager) PlaylistOf(names []string) string {
	if len(names) == 0 {
		return m.Playlist()
	}
	groups := m.GroupsOf(names)
	if len(groups) == 0 {
		return m.Playlist()
	}
	return BuildM3U(groups)
}

// GroupsOf 取指定源的分组快照；names 为空时返回全量。
func (m *Manager) GroupsOf(names []string) []Group {
	if len(names) == 0 {
		return m.Groups()
	}
	m.mu.RLock()
	merged := make([]Channel, 0, 1024)
	for _, n := range names {
		merged = append(merged, m.bySource[n]...)
	}
	m.mu.RUnlock()
	return BuildGroups(m.applyGroupStrategy(merged))
}

// Stats 返回状态快照。
func (m *Manager) Stats() Stats {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s := m.stats
	if s.SourceRes != nil {
		res := make([]SourceResult, len(s.SourceRes))
		copy(res, s.SourceRes)
		s.SourceRes = res
	}
	return s
}

// Restore 从磁盘缓存恢复（用于进程启动时立即可用，不等同步完）。
func (m *Manager) Restore() {
	chs := m.loadCache()
	if len(chs) == 0 {
		return
	}
	lines, uniq := CountChannels(chs)
	m.publish(chs)
	m.mu.Lock()
	m.stats.Channels = lines
	m.stats.Unique = uniq
	m.stats.Groups = len(m.groups)
	m.stats.LastMode = "缓存恢复"
	m.mu.Unlock()
	m.logf("已从缓存恢复 %d 条线路 / %d 个频道", lines, uniq)
}

// Speedtest 对当前频道做可播放检测，剔除不可播线路，每频道保留最快 keep 条。
func (m *Manager) Speedtest(ctx context.Context) {
	if !m.speedtest {
		m.logf("线路测速已关闭（XQ_SPEEDTEST=0）")
		return
	}
	m.mu.RLock()
	channels := m.channels
	m.mu.RUnlock()
	if len(channels) == 0 {
		return
	}

	// 收集需要测的 URL（同 URL 只测一次）
	urls := make([]string, 0, len(channels))
	seen := map[string]bool{}
	for _, c := range channels {
		if !seen[c.URL] {
			seen[c.URL] = true
			urls = append(urls, c.URL)
		}
	}

	m.mu.Lock()
	m.stats.Testing = true
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.stats.Testing = false
		m.mu.Unlock()
	}()

	start := time.Now()
	m.logf("开始线路测速：%d 条线路（并发 %d）", len(urls), 24)
	latency := ProbeAll(ctx, urls, 24, 6*time.Second)
	m.logf("测速完成：%d/%d 条可播（%.0fs）", len(latency), len(urls), time.Since(start).Seconds())

	// 安全阈值：如果通过率低于 15%，多半是服务器出口被限速/被墙，
	// 此时不剔除，避免把整份列表清空。
	if len(urls) > 0 && len(latency)*100/len(urls) < 15 {
		m.logf("可播率过低（%d/%d），判定为网络异常，跳过精简，保留全部线路",
			len(latency), len(urls))
		m.mu.Lock()
		m.stats.TestedOK = len(latency)
		m.mu.Unlock()
		return
	}

	trimmed := KeepFastest(channels, latency, m.keep)
	// 同时按源各自精简一份：订阅方案里只选某个源时，用的是这份，
	// 不会被别的源的线路挤掉。
	//
	// 整轮一条都没测通（并发被占满、临时断网、出口被限速）时，不拿空结果去
	// 覆盖这份数据：否则每个源都会变成空列表，而「数量骤减」保护看不见它，
	// 下一轮同步会把所有源当成从没拉过而全部重拉。这种情况保留精简前的列表。
	bySrc := map[string][]Channel{}
	for name, list := range groupBySource(channels) {
		if len(latency) > 0 {
			bySrc[name] = KeepFastest(list, latency, m.keep)
		} else {
			bySrc[name] = list
		}
	}
	m.mu.Lock()
	m.bySource = bySrc
	m.mu.Unlock()
	m.publish(trimmed)
	m.saveCache(trimmed)

	lines, uniq := CountChannels(trimmed)
	m.mu.Lock()
	m.stats.Channels = lines
	m.stats.Unique = uniq
	m.stats.Groups = len(m.groups)
	m.stats.TestedOK = len(latency)
	m.mu.Unlock()
	m.logf("精简完成：%d -> %d 条线路，%d 个频道，每频道保留最快 %d 条",
		len(channels), lines, uniq, m.keep)
}

// Run 启动同步循环：先立即同步一次，随后每分钟检查各源是否到更新点。
// 各源的有效间隔独立判断（源单独设置优先，否则用全局 XQ_LIVE_INTERVAL_HOURS）。
func (m *Manager) Run(ctx context.Context, onFirstDone func()) {
	m.Restore()
	go func() {
		if err := m.Sync(ctx); err != nil {
			m.logf("首次同步失败：%v", err)
		} else if m.speedtest {
			m.Speedtest(ctx)
		}
		if onFirstDone != nil {
			onFirstDone()
		}
		// 固定每分钟巡检一次，真正的更新频率由每个源的间隔决定
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				refreshed, err := m.syncAuto(ctx)
				if err != nil {
					m.logf("定时更新失败：%v", err)
					continue
				}
				if !refreshed {
					continue
				}
				if m.speedtest {
					m.Speedtest(ctx)
				}
			}
		}
	}()
}

// GlobalIntervalMin 返回全局默认更新间隔（分钟），供管理端展示。
func (m *Manager) GlobalIntervalMin() int {
	return int(m.interval / time.Minute)
}

// SetSpeedtestEnabled 运行时切换测速开关（管理端用）。
func (m *Manager) SetSpeedtestEnabled(on bool) {
	m.mu.Lock()
	m.speedtest = on
	m.stats.SpeedTest = on
	m.mu.Unlock()
}
