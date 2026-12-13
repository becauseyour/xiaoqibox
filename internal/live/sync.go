package live

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/becauseyour/xiaoqibox/internal/logx"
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
	fetchedAt map[int64]int64      // 每个源（主键）上次成功拉取的 Unix 秒
	groups    []Group
	stats     Stats
	playlist  string
	syncing   bool
	testing   bool
	// gen 每次发布数据自增。测速要跑几分钟，期间同步可能已经发布了新频道，
	// 这时拿旧快照的精简结果去覆盖，会把刚同步回来的数据打回上一版。
	gen uint64
}

// 注意 FetchedAt 的键是源主键。老版本缓存里是源名，JSON 里是字符串键，
// 解码到 map[int64]int64 会失败，详见 loadCache 里的兼容分支。
type cacheFile struct {
	SavedAt   time.Time            `json:"saved_at"`
	Channels  []Channel            `json:"channels"`
	BySource  map[string][]Channel `json:"by_source,omitempty"`
	FetchedAt map[int64]int64      `json:"fetched_at,omitempty"`
}

// legacyCacheFile 老版本缓存：fetched_at 以源名（字符串）为键。
type legacyCacheFile struct {
	FetchedAt map[string]int64 `json:"fetched_at"`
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
		fetchedAt: map[int64]int64{},
		stats:     Stats{SpeedTest: speedtest, KeepPerCh: keep},
	}
}

// logf 统一走 Info 级，前缀带上「直播」便于 grep。
//
// 这里保留 Printf 风格而不是逐条改成字段：调用点较多且多为叙述性句子
// （「正在拉取 x」「跳过 y」），改成 k=v 反而更难读。关键是走 logx，
// 这样 debug 级别下能被过滤掉，也统一带上时间戳。
func (m *Manager) logf(format string, args ...any) {
	logx.Infof(fmt.Sprintf("[直播] "+format, args...), nil)
}

func (m *Manager) cachePath() string    { return filepath.Join(m.dataDir, "channels.json") }
func (m *Manager) playlistPath() string { return filepath.Join(m.dataDir, "xiaoqi.m3u") }

func (m *Manager) loadCache() ([]Channel, map[string][]Channel) {
	b, err := os.ReadFile(m.cachePath())
	if err != nil {
		m.ensureFetchMap()
		return nil, nil
	}
	var cf cacheFile
	if err := json.Unmarshal(b, &cf); err != nil {
		// 几乎只会发生在「老版本缓存」上：它的 fetched_at 是 {"源名": 时间}，
		// 键不是数字，解到 map[int64]int64 直接报错。以前这里一律返回 nil，
		// 后果是升级后第一轮同步把所有源当成「从没拉过」整批重拉，缓存被覆盖。
		//
		// 注意 encoding/json 报错时可能已经把 channels / by_source 填好了，
		// 所以这里先把 fetched_at 剥掉再解一次，别让一个时间字段毁掉整份缓存。
		var rest map[string]json.RawMessage
		if err := json.Unmarshal(b, &rest); err != nil {
			return nil, nil
		}
		delete(rest, "fetched_at")
		stripped, err := json.Marshal(rest)
		if err != nil {
			return nil, nil
		}
		var cf2 cacheFile
		if err := json.Unmarshal(stripped, &cf2); err != nil {
			return nil, nil
		}
		cf = cf2
		var lc legacyCacheFile
		if err := json.Unmarshal(b, &lc); err == nil {
			cf.FetchedAt = m.remapFetchByName(lc.FetchedAt)
		}
	}
	// 老缓存没有 by_source，按需重建
	if len(cf.BySource) == 0 && len(cf.Channels) > 0 {
		cf.BySource = groupBySource(cf.Channels)
	}
	if cf.FetchedAt == nil {
		cf.FetchedAt = map[int64]int64{}
	}
	m.mu.Lock()
	m.bySource = cf.BySource
	m.fetchedAt = cf.FetchedAt
	m.mu.Unlock()
	return cf.Channels, cf.BySource
}

// remapFetchByName 把老缓存里「源名 -> 拉取时间」换成「源主键 -> 拉取时间」。
// 名字对不上（源已删除或改名）的记录直接丢掉，避免带着无用数据继续增长。
func (m *Manager) remapFetchByName(byName map[string]int64) map[int64]int64 {
	out := make(map[int64]int64, len(byName))
	if len(byName) == 0 || m.st == nil {
		return out
	}
	list, err := m.st.ListLiveSources(false)
	if err != nil {
		return out
	}
	for _, s := range list {
		if t, ok := byName[s.Name]; ok && t > 0 {
			out[s.ID] = t
		}
	}
	return out
}

// ensureFetchMap 保证 fetchedAt 可写。没有缓存文件（全新安装、缓存被删）时
// 它会是 nil，往 nil map 里写会直接 panic。
func (m *Manager) ensureFetchMap() {
	m.mu.Lock()
	if m.fetchedAt == nil {
		m.fetchedAt = map[int64]int64{}
	}
	m.mu.Unlock()
}

// saveCache 落盘。bySource 是「按源」的频道表（订阅方案按源输出用），
// 必须和主列表分开保存：主列表是每频道保留 keep 条的全量精简结果，
// 慢一些的源在全局精简里可能一条不剩，但它的单源订阅仍然要有自己的线路。
func (m *Manager) saveCache(chs []Channel, bySource map[string][]Channel) {
	if err := os.MkdirAll(m.dataDir, 0o755); err != nil {
		return
	}
	m.mu.RLock()
	fetched := make(map[int64]int64, len(m.fetchedAt))
	for k, v := range m.fetchedAt {
		fetched[k] = v
	}
	m.mu.RUnlock()
	if bySource == nil {
		bySource = groupBySource(chs)
	}
	// 拷一份再序列化，避免与并发的发布/同步共用同一个 map
	srcs := make(map[string][]Channel, len(bySource))
	for k, v := range bySource {
		srcs[k] = v
	}
	b, err := json.MarshalIndent(cacheFile{
		SavedAt:   time.Now(),
		Channels:  chs,
		BySource:  srcs,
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
	ID       int64 // 源的主键，用来记「上次拉取时间」，改名也跟着走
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
		out = append(out, srcInfo{ID: s.ID, Name: s.Name, URL: s.URL, Interval: iv, URLChangedAt: s.URLChangedAt})
	}
	return out
}

// 注意：拉取状态（fetchedAt）以源主键为键，不以名称为键——
// 管理端可以给源改名，按名称记录时改完名字就查不到上次拉取时间，
// 会被立刻判成新源重拉一遍，旧名称下的记录也永远清不掉。

// isDue 判断某个源是否到更新点。force=true 时一律到期（手动全量同步）。
// 缓存里没有该源数据时也强制到期：覆盖新增源、停用后重新启用、
// 以及上次拉取失败但时间曾被记录的场景，避免长期拿不到数据。
func (m *Manager) isDue(info srcInfo, now int64, force bool) bool {
	if force {
		return true
	}
	m.mu.RLock()
	last := m.fetchedAt[info.ID]
	hasData := len(m.bySource[info.Name]) > 0
	m.mu.RUnlock()
	// 地址刚改过、还没成功拉过新地址：立即到期。
	// 改完地址那一轮如果因为同步撞车/临时断网没跑成，不能让它干等一整个间隔
	// （默认 24 小时），否则用户看到的就是「地址改了，列表还是旧的」。
	if info.URLChangedAt > 0 && info.URLChangedAt > last {
		return true
	}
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
	cached, _ := m.loadCache()
	m.mu.RLock()
	cachedBySource := make(map[string][]Channel, len(m.bySource))
	for k, v := range m.bySource {
		cachedBySource[k] = append([]Channel(nil), v...)
	}
	fetchedAt := make(map[int64]int64, len(m.fetchedAt))
	for k, v := range m.fetchedAt {
		fetchedAt[k] = v
	}
	m.mu.RUnlock()

	// 地址改过之后拉回来的频道数往往比旧地址少很多，留着旧数据会让下面的
	// 「数量骤减」保护把新地址误判成源站异常，改了不生效。这里先把这些源的
	// 旧数据踢出比较；只用「地址修改时间晚于上次成功拉取时间」判定，重启后
	// 依然有效，老库（url_changed_at=0）也不会被误伤。
	switched := switchedSources(infos, fetchedAt, results)
	var switchedNames []string
	for _, s := range switched {
		delete(cachedBySource, s.Name)
		m.mu.Lock()
		delete(m.fetchedAt, s.ID)
		m.mu.Unlock()
		switchedNames = append(switchedNames, s.Name)
	}
	if len(switchedNames) > 0 {
		m.logf("源地址有变更，旧缓存作废：%s", strings.Join(switchedNames, "、"))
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

	// 逐源判断本次数据能不能用：成功的源只要数量没崩就采纳，
	// 失败或骤减的源保留旧缓存。
	//
	// 以前是整批一起判：任意一个源骤减就把所有源的新数据一起丢掉，
	// 而且所有源都不更新时间，结果每分钟巡检都判定全部到期、整批重拉一次。
	// 一个源长期缩小就会把更新间隔 24 小时变成 1 分钟，白烧带宽。
	bySource := cachedBySource
	freshBySource := groupBySource(fresh)
	accepted, degradedNames := pickSourceData(due, cachedBySource, freshBySource, results)
	for _, name := range accepted {
		bySource[name] = freshBySource[name]
	}
	degraded := len(degradedNames) > 0
	if okCount == 0 {
		m.logf("到期源全部失败，降级使用缓存（%d 条）", len(cached))
		mode = "缓存降级"
	} else if degraded {
		m.logf("部分源本次不可用（失败或数量骤减），保留旧缓存：%s", strings.Join(degradedNames, "、"))
		mode = "缓存降级"
	}
	// 清掉已删除 / 已停用 / 改过名的源留下的残留，否则反复改名会让缓存越滚越大
	enabled := make(map[string]bool, len(infos))
	alive := make(map[int64]bool, len(infos))
	nameToID := make(map[string]int64, len(infos))
	for _, s := range infos {
		enabled[s.Name] = true
		alive[s.ID] = true
		nameToID[s.Name] = s.ID
	}
	for name := range bySource {
		if !enabled[name] {
			delete(bySource, name)
		}
	}
	// 合并所有启用源的频道，顺序稳定
	channels := make([]Channel, 0, 2048)
	for _, s := range infos {
		channels = append(channels, bySource[s.Name]...)
	}

	// 只给真正采纳了新数据的源记时间：降级的源下个周期会再试
	m.mu.Lock()
	for _, name := range accepted {
		if id, ok := nameToID[name]; ok {
			m.fetchedAt[id] = now
		}
	}
	for id := range m.fetchedAt {
		if !alive[id] {
			delete(m.fetchedAt, id)
		}
	}
	m.mu.Unlock()

	lines, uniq := CountChannels(channels)
	m.publishWith(channels, bySource)
	m.saveCache(channels, bySource)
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
func switchedSources(infos []srcInfo, fetchedAt map[int64]int64, results []SourceResult) []srcInfo {
	var out []srcInfo
	for _, s := range infos {
		if s.URLChangedAt <= 0 || s.URLChangedAt <= fetchedAt[s.ID] {
			continue
		}
		for _, r := range results {
			if r.Name == s.Name && r.Err == nil {
				out = append(out, s)
				break
			}
		}
	}
	return out
}

// pickSourceData 决定本次到期的源里，哪些可以采纳新数据、哪些要退回旧缓存。
//
//   - 拉取失败：保留旧数据（宁可先留着，也不要把一个源清空）；
//   - 拉取成功但数量不足上次的 60%：多半是源站异常/返回了半截内容，也保留旧数据；
//   - 其余照常采纳。
//
// 逐个源判断而不是整批判断：一个长期缩水的源不该拖住其它正常源的更新，
// 也不该让它们跟着每分钟重拉一遍。
func pickSourceData(due []srcInfo, cached, fresh map[string][]Channel, results []SourceResult) (accepted, degraded []string) {
	ok := make(map[string]bool, len(results))
	for _, r := range results {
		if r.Err == nil {
			ok[r.Name] = true
		}
	}
	for _, s := range due {
		if !ok[s.Name] {
			degraded = append(degraded, s.Name)
			continue
		}
		if n := len(cached[s.Name]); n > 0 && len(fresh[s.Name]) < n*6/10 {
			degraded = append(degraded, s.Name)
			continue
		}
		accepted = append(accepted, s.Name)
	}
	return accepted, degraded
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

// publishWith 生成分组与播放列表（内存 + 落盘）。bySource 为 nil 时按 channels 自动分组。
//
// 必须能单独传入按源分组：测速精简之后，主列表是「每频道保留最快 keep 条」
// （跨源竞争，慢的源可能一条都不剩），而按源订阅要的是「这个源自己每频道
// 最快的 keep 条」。两者不是同一份数据，不能互相推导。
func (m *Manager) publishWith(channels []Channel, bySource map[string][]Channel) {
	channels = m.applyGroupStrategy(channels)
	groups := BuildGroups(channels)
	text := BuildM3U(groups)
	if bySource == nil {
		bySource = groupBySource(channels)
	}

	m.mu.Lock()
	m.channels = channels
	m.bySource = bySource
	m.groups = groups
	m.playlist = text
	m.gen++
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

// Version 返回数据版本号。每次发布新频道数据时自增，供上层做渲染缓存失效。
func (m *Manager) Version() uint64 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.gen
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
	fetched := make(map[int64]int64, len(m.fetchedAt))
	for k, v := range m.fetchedAt {
		fetched[k] = v
	}
	m.mu.RUnlock()

	out := make([]SourceStat, 0, len(list))
	for _, src := range list {
		st := SourceStat{Name: src.Name, OK: true, LastFetch: fetched[src.ID]}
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
//
// 指定源一个频道都没匹配到（刚启动还没同步、或源已改名）时退回全量，
// 避免客户端拿到空列表。但「源已停用 / 已删除」不能退回全量：
// 那时客户端拿到的是别的源的频道，用户会以为停用没生效。
// 这种源直接给空列表。
func (m *Manager) PlaylistOf(names []string) string {
	if len(names) == 0 {
		return m.Playlist()
	}
	groups := m.GroupsOf(names)
	if len(groups) == 0 {
		if m.allGone(names) {
			return "#EXTM3U\n"
		}
		return m.Playlist()
	}
	return BuildM3U(groups)
}

// allGone 判断给定的源是否都已不在启用列表里。
func (m *Manager) allGone(names []string) bool {
	if m.st == nil {
		return false
	}
	list, err := m.st.ListLiveSources(true)
	if err != nil || len(list) == 0 {
		return false
	}
	alive := make(map[string]bool, len(list))
	for _, s := range list {
		alive[s.Name] = true
	}
	for _, n := range names {
		if alive[n] {
			return false
		}
	}
	return true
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
	chs, bySrc := m.loadCache()
	if len(chs) == 0 {
		return
	}
	lines, uniq := CountChannels(chs)
	// 按源分组沿用缓存里的那份：重启后单源订阅不能用全局精简结果代替
	m.publishWith(chs, bySrc)
	m.mu.Lock()
	m.stats.Channels = lines
	m.stats.Unique = uniq
	m.stats.Groups = len(m.groups)
	m.stats.LastMode = "缓存恢复"
	m.mu.Unlock()
	m.logf("已从缓存恢复 %d 条线路 / %d 个频道", lines, uniq)
}

// speedtestOn 读测速开关。开关可在运行时被管理端改，必须加锁读，否则和写入形成数据竞争。
func (m *Manager) speedtestOn() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.speedtest
}

// tryLockSpeedtest 同一时刻只允许一轮测速。
// 一次全量测速要几分钟，撞上定时任务或连点按钮会重复探测上万条线路，
// 两边还各自发布一份结果，先完成的那份会被后完成的旧结果覆盖。
func (m *Manager) tryLockSpeedtest() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.testing {
		return false
	}
	m.testing = true
	m.stats.Testing = true
	return true
}

func (m *Manager) unlockSpeedtest() {
	m.mu.Lock()
	m.testing = false
	m.stats.Testing = false
	m.mu.Unlock()
}

// Speedtest 对当前频道做可播放检测，剔除不可播线路，每频道保留最快 keep 条。
func (m *Manager) Speedtest(ctx context.Context) {
	if !m.speedtestOn() {
		m.logf("线路测速已关闭（XQ_SPEEDTEST=0）")
		return
	}
	if !m.tryLockSpeedtest() {
		m.logf("已有一轮测速在进行，跳过本次")
		return
	}
	defer m.unlockSpeedtest()

	m.mu.RLock()
	channels := m.channels
	gen := m.gen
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

	start := time.Now()
	m.logf("开始线路测速：%d 条线路（并发 %d）", len(urls), 24)
	latency := ProbeAll(ctx, urls, 24, 6*time.Second)
	m.logf("测速完成：%d/%d 条可播（%.0fs）", len(latency), len(urls), time.Since(start).Seconds())

	// 测速期间若同步已发布新数据，本轮结果对应的是上一版频道，不能拿来覆盖
	m.mu.RLock()
	changed := m.gen != gen
	m.mu.RUnlock()
	if changed {
		m.logf("测速期间频道已更新，丢弃本轮测速结果")
		return
	}

	// 安全阈值：整体可播率低于 15%，多半是本机出口被限速 / 被墙，
	// 此时不剔除，避免把整份列表清空。逐源那道判定在 applyProbeResults 里。
	if len(urls) > 0 && len(latency)*100/len(urls) < 15 {
		m.logf("可播率过低（%d/%d），判定为网络异常，跳过精简，保留全部线路",
			len(latency), len(urls))
		m.mu.Lock()
		m.stats.TestedOK = len(latency)
		m.mu.Unlock()
		return
	}

	m.applyProbeResults(channels, latency)
}

// playableRatio 返回某个源的线路在测速结果里的可播百分比。
// 列表为空时返回 100（没什么可测的，不要当成「全挂」去触发保护）。
func playableRatio(list []Channel, latency map[string]int) int {
	if len(list) == 0 {
		return 100
	}
	// 同一个地址可能在一个源里出现多次，按线路条数统计，和精简时的口径一致
	n := 0
	for _, c := range list {
		if _, ok := latency[c.URL]; ok {
			n++
		}
	}
	return n * 100 / len(list)
}

// 单个源的可播率低于这个比例时，当作「这个源本机连不上」而不是「它的线路都坏了」，
// 整源保留原列表，不参与精简。
const sourcePlayableFloor = 15

// applyProbeResults 按测速结果精简并发布。
func (m *Manager) applyProbeResults(channels []Channel, latency map[string]int) {
	trimmed := KeepFastest(channels, latency, m.keep)
	// 同时按源各自精简一份：订阅方案里只选某个源时，用的是这份，
	// 不会被别的源的线路挤掉。
	bySrc := map[string][]Channel{}
	var keptWhole []string
	for name, list := range groupBySource(channels) {
		// 按源判断可播率。全部测通时整体不会低于 15%，但只看整体会出两个问题：
		//   - 一个源可达、另一个源整段被墙：整体仍有 50%，被墙那个源的线路
		//     全被当成「不可播」，订阅它的人拿到的全是兜底线路；
		//   - 只有单个源且它整体不可达：整体可播率就是它的可播率，
		//     这道判定正好和上面那道理应做的事撞在一起。
		// 逐源判定后，命中阈值的源原样保留，其余源照常精简。
		if playableRatio(list, latency) < sourcePlayableFloor {
			bySrc[name] = list
			keptWhole = append(keptWhole, name)
			continue
		}
		if len(latency) > 0 {
			bySrc[name] = KeepFastest(list, latency, m.keep)
		} else {
			bySrc[name] = list
		}
	}
	if len(keptWhole) > 0 {
		sort.Strings(keptWhole)
		m.logf("以下源可播率过低，判定为本机网络问题，整源保留：%s", strings.Join(keptWhole, "、"))
	}
	// 按源分组必须和主列表一起交给发布：publish 内部会按 channels 重新分组，
	// 只提前写 m.bySource 会被它覆盖掉，单源订阅就变成「全局精简剩下的线路」，
	// 慢的源甚至一条不剩，客户端只能退回全量。
	m.publishWith(trimmed, bySrc)
	m.saveCache(trimmed, bySrc)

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

// Reconcile 按当前启用的源裁剪已发布的数据（停用 / 删除 / 改名之后调用）。
//
// 不同步、不联网：只做内存与缓存的裁剪。停用或删掉的源如果继续留在
// bySource 里，/live/{id}.m3u 还能把它的频道发出去（用户在管理端点「停用」，
// 客户端却照样能看），源名对应的残留也会一直占着缓存。
func (m *Manager) Reconcile() {
	infos := m.sourceInfos()
	if len(infos) == 0 {
		return
	}
	// 先看有没有变化，没变化就不要平白重写一遍播放列表
	enabled := make(map[string]bool, len(infos))
	for _, s := range infos {
		enabled[s.Name] = true
	}
	m.mu.RLock()
	stale := make(map[string]bool)
	for name := range m.bySource {
		if !enabled[name] {
			stale[name] = true
		}
	}
	m.mu.RUnlock()
	if len(stale) == 0 {
		return
	}

	bySource := make(map[string][]Channel, len(infos))
	m.mu.RLock()
	for _, s := range infos {
		if list, ok := m.bySource[s.Name]; ok {
			bySource[s.Name] = list
		}
	}
	m.mu.RUnlock()

	channels := make([]Channel, 0, 2048)
	for _, s := range infos {
		channels = append(channels, bySource[s.Name]...)
	}

	alive := make(map[int64]bool, len(infos))
	for _, s := range infos {
		alive[s.ID] = true
	}
	m.mu.Lock()
	for id := range m.fetchedAt {
		if !alive[id] {
			delete(m.fetchedAt, id)
		}
	}
	m.mu.Unlock()

	m.publishWith(channels, bySource)
	m.saveCache(channels, bySource)

	lines, uniq := CountChannels(channels)
	m.mu.Lock()
	m.stats.Channels = lines
	m.stats.Unique = uniq
	m.stats.Groups = len(m.groups)
	m.mu.Unlock()
	m.logf("已按当前启用的源裁剪数据：%d 条线路 / %d 个频道（移除 %d 个已停用或已删除的源）",
		lines, uniq, len(stale))
}

// Run 启动同步循环：先立即同步一次，随后每分钟检查各源是否到更新点。
// 各源的有效间隔独立判断（源单独设置优先，否则用全局 XQ_LIVE_INTERVAL_HOURS）。
func (m *Manager) Run(ctx context.Context, onFirstDone func()) {
	m.Restore()
	go func() {
		if err := m.Sync(ctx); err != nil {
			m.logf("首次同步失败：%v", err)
		} else if m.speedtestOn() {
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
				if m.speedtestOn() {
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
