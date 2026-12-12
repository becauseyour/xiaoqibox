package live

import (
	"context"
	"encoding/json"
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

	mu       sync.RWMutex
	channels []Channel
	bySource map[string][]Channel // 按直播源分组（订阅方案按源输出用）
	groups   []Group
	stats    Stats
	playlist string
	syncing  bool
}

type cacheFile struct {
	SavedAt  time.Time            `json:"saved_at"`
	Channels []Channel            `json:"channels"`
	BySource map[string][]Channel `json:"by_source,omitempty"`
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
	m.mu.Lock()
	m.bySource = cf.BySource
	m.mu.Unlock()
	return cf.Channels
}

func (m *Manager) saveCache(chs []Channel) {
	if err := os.MkdirAll(m.dataDir, 0o755); err != nil {
		return
	}
	b, err := json.MarshalIndent(cacheFile{
		SavedAt:  time.Now(),
		Channels: chs,
		BySource: groupBySource(chs),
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

// sources 取出启用的源，保持入库顺序。
func (m *Manager) sources() (map[string]string, []string) {
	list, err := m.st.ListLiveSources(true)
	if err != nil {
		return nil, nil
	}
	mp := make(map[string]string, len(list))
	order := make([]string, 0, len(list))
	for _, s := range list {
		mp[s.Name] = s.URL
		order = append(order, s.Name)
	}
	return mp, order
}

// Sync 执行一次完整同步（拉源 -> 分组 -> 发布），不阻塞测速。
func (m *Manager) Sync(ctx context.Context) error {
	m.mu.Lock()
	if m.syncing {
		m.mu.Unlock()
		return fmt.Errorf("同步正在进行中")
	}
	m.syncing = true
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.syncing = false
		m.mu.Unlock()
	}()

	start := time.Now()
	m.logf("开始同步直播源")

	src, order := m.sources()
	if len(order) == 0 {
		m.logf("没有启用的直播源，跳过")
		return fmt.Errorf("没有启用的直播源")
	}

	channels, results := FetchAll(ctx, src, order)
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

	cached := m.loadCache()
	mode := "在线更新"

	// 全部源失败 -> 用缓存
	if len(channels) == 0 {
		if len(cached) > 0 {
			m.logf("所有源均失败，降级使用缓存（%d 条）", len(cached))
			channels = cached
			mode = "缓存降级"
		} else {
			m.mu.Lock()
			m.stats.LastError = "所有源均失败且无缓存"
			m.stats.LastSync = time.Now()
			m.mu.Unlock()
			return fmt.Errorf("所有源均失败且无可用缓存")
		}
	} else if len(cached) > 0 && okCount < len(order) && len(channels) < len(cached)*6/10 {
		// 部分源失败 + 数量骤减 -> 认为源异常，保留缓存，避免频道忽然变少
		m.logf("仅 %d/%d 个源成功且数量骤减（%d -> %d），保留缓存",
			okCount, len(order), len(cached), len(channels))
		channels = cached
		mode = "缓存降级"
	} else {
		m.saveCache(channels)
	}

	lines, uniq := CountChannels(channels)
	m.publish(channels)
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
	return nil
}

// groupBySource 按直播源名称分桶。
func groupBySource(channels []Channel) map[string][]Channel {
	out := map[string][]Channel{}
	for _, c := range channels {
		out[c.Source] = append(out[c.Source], c)
	}
	return out
}

// publish 生成分组与播放列表（内存 + 落盘）。
func (m *Manager) publish(channels []Channel) {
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
	Name   string `json:"name"`
	Lines  int    `json:"lines"`  // 该源当前贡献的线路数
	Unique int    `json:"unique"` // 该源去重后的频道数
	OK     bool   `json:"ok"`     // 上次同步是否成功
	Err    string `json:"err"`    // 失败原因
	Millis int64  `json:"ms"`     // 拉取耗时
}

// SourceStats 汇总每个源当前的结果：成功与否、贡献多少频道。
func (m *Manager) SourceStats() []SourceStat {
	list, _ := m.st.ListLiveSources(false)

	m.mu.RLock()
	bySrc := m.bySource
	res := append([]SourceResult(nil), m.stats.SourceRes...)
	m.mu.RUnlock()

	out := make([]SourceStat, 0, len(list))
	for _, src := range list {
		st := SourceStat{Name: src.Name, OK: true}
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
	return BuildGroups(merged)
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
	bySrc := map[string][]Channel{}
	for name, list := range groupBySource(channels) {
		bySrc[name] = KeepFastest(list, latency, m.keep)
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

// Run 启动同步循环：先立即同步一次，随后按间隔更新。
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
		t := time.NewTicker(m.interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				m.logf("定时更新开始（间隔 %s）", m.interval)
				if err := m.Sync(ctx); err != nil {
					m.logf("定时更新失败：%v", err)
					continue
				}
				m.Speedtest(ctx)
			}
		}
	}()
}

// SetSpeedtestEnabled 运行时切换测速开关（管理端用）。
func (m *Manager) SetSpeedtestEnabled(on bool) {
	m.mu.Lock()
	m.speedtest = on
	m.stats.SpeedTest = on
	m.mu.Unlock()
}
