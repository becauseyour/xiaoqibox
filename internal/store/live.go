package store

import (
	"errors"
	"strings"
)

// ErrNameExists 直播源名称重复（name 上有 UNIQUE 约束）。
// 单独区分出来，管理端才能提示「名字已被占用」，而不是含糊的「保存失败」。
var ErrNameExists = errors.New("同名直播源已存在")

// LiveSource 直播源（一条 M3U 地址）。
type LiveSource struct {
	ID           int64
	Name         string
	URL          string
	EPG          string // XMLTV 节目单地址，可留空
	Enabled      bool
	Builtin      bool
	Sort         int
	IntervalMin  int   // 独自的更新间隔（分钟），0 表示跟随全局
	URLChangedAt int64 // 地址最后一次被修改的时间（Unix 秒），0 = 从未改过
	CreatedAt    int64
}

const liveCols = `id,name,url,epg,enabled,builtin,sort,interval_minutes,url_changed_at,created_at`

func scanLive(sc interface {
	Scan(dest ...any) error
}) (*LiveSource, error) {
	var x LiveSource
	var en, bi int
	if err := sc.Scan(&x.ID, &x.Name, &x.URL, &x.EPG, &en, &bi,
		&x.Sort, &x.IntervalMin, &x.URLChangedAt, &x.CreatedAt); err != nil {
		return nil, err
	}
	x.Enabled, x.Builtin = en == 1, bi == 1
	return &x, nil
}

// DefaultLiveSources 内置直播源（新建库时的默认值）。
var DefaultLiveSources = []string{
	"https://raw.githubusercontent.com/Guovin/iptv-api/gd/output/result.m3u",
	"https://www.iyouhun.com/tv/zb",
	"https://sub.ottiptv.cc/douyuyqk.m3u",
}

// legacyDefaultLiveSources 旧版内置直播源。
// 升级时只替换「地址仍是这些旧默认值」的内置源——管理员手动改过的地址一律不动，
// 避免升级把用户自己的配置覆盖掉。
var legacyDefaultLiveSources = []string{
	"https://raw.githubusercontent.com/vbskycn/iptv/master/tv/iptv4.m3u",
	"https://raw.githubusercontent.com/akiralereal/iptv/main/IPTV.m3u",
	"https://raw.githubusercontent.com/akiralereal/iptv/main/IPTV-overseas.m3u",
}

// liveSeededKey 标记内置源已初始化过。用它而不是「builtin=1 的数量」判断，
// 这样管理员删除内置源后重启不会被重新播种回来。
const liveSeededKey = "live_seeded"

// SeedLiveSources 初始化内置直播源：仅在首次建库时播种一次。
// 老库（没有标记但已有内置源）只补标记，不重复插入。
func (s *Store) SeedLiveSources() error {
	if s.Setting(liveSeededKey, "") == "1" {
		// 已播种过的库：把仍指向旧默认地址的内置源换成新默认地址。
		return s.upgradeDefaultLiveSources()
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM live_sources WHERE builtin=1`).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		for i, u := range DefaultLiveSources {
			nm := "内置源-" + itoaInt(i+1)
			if _, err := s.db.Exec(
				`INSERT OR IGNORE INTO live_sources(name,url,epg,enabled,builtin,sort,interval_minutes,created_at)
				 VALUES(?,?,?,1,1,?,0,?)`, nm, u, "", i, now()); err != nil {
				return err
			}
		}
	}
	return s.SetSetting(liveSeededKey, "1")
}

// upgradeDefaultLiveSources 把仍指向旧默认地址的内置源换成新的默认地址。
//
// 只在地址与 legacyDefaultLiveSources 完全一致时才替换，因此：
//   - 管理员手动改过地址的源不会被覆盖；
//   - 管理员删掉的内置源不会被重新插回来（这里只 UPDATE，不 INSERT）；
//   - 可重复执行，替换后地址不再属于旧列表，下次启动自动跳过。
func (s *Store) upgradeDefaultLiveSources() error {
	idx := make(map[string]int, len(legacyDefaultLiveSources))
	for i, u := range legacyDefaultLiveSources {
		idx[u] = i
	}
	rows, err := s.db.Query(`SELECT id,url FROM live_sources WHERE builtin=1`)
	if err != nil {
		return err
	}
	type change struct {
		id  int64
		url string
	}
	var todo []change
	for rows.Next() {
		var id int64
		var cur string
		if err := rows.Scan(&id, &cur); err != nil {
			rows.Close()
			return err
		}
		cur = strings.TrimSpace(cur)
		if i, ok := idx[cur]; ok && i < len(DefaultLiveSources) && DefaultLiveSources[i] != cur {
			todo = append(todo, change{id: id, url: DefaultLiveSources[i]})
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, x := range todo {
		// 同时记下地址变更时间：老库升级后缓存里还是旧源的频道，
		// 不标记的话新默认源会被「数量骤减」保护拦下，用户看到的还是旧源。
		if _, err := s.db.Exec(`UPDATE live_sources SET url=?, url_changed_at=? WHERE id=?`,
			x.url, now(), x.id); err != nil {
			return err
		}
	}
	return nil
}

// ListLiveSources 列出直播源。
func (s *Store) ListLiveSources(enabledOnly bool) ([]LiveSource, error) {
	q := `SELECT ` + liveCols + ` FROM live_sources`
	if enabledOnly {
		q += ` WHERE enabled=1`
	}
	q += ` ORDER BY sort ASC, id ASC`
	rows, err := s.db.Query(q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LiveSource{}
	for rows.Next() {
		x, err := scanLive(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *x)
	}
	return out, rows.Err()
}

// LiveSourceByID 按 ID 查。
func (s *Store) LiveSourceByID(id int64) (*LiveSource, error) {
	return scanLive(s.db.QueryRow(`SELECT `+liveCols+` FROM live_sources WHERE id=?`, id))
}

// AddLiveSource 新增自定义源。intervalMin<=0 表示跟随全局间隔。
func (s *Store) AddLiveSource(name, url, epg string, enabled bool, intervalMin int) error {
	en := 0
	if enabled {
		en = 1
	}
	if intervalMin < 0 {
		intervalMin = 0
	}
	var sort int
	_ = s.db.QueryRow(`SELECT COALESCE(MAX(sort),0)+1 FROM live_sources`).Scan(&sort)
	_, err := s.db.Exec(
		`INSERT INTO live_sources(name,url,epg,enabled,builtin,sort,interval_minutes,created_at) VALUES(?,?,?,?,0,?,?,?)`,
		strings.TrimSpace(name), strings.TrimSpace(url), strings.TrimSpace(epg), en, sort, intervalMin, now())
	return wrapNameErr(err)
}

// UpdateLiveSource 修改直播源的名称与 M3U 地址（内置源自定义后也可改）。
// 名称或地址为空时直接拒绝，避免存进一条不可用的源。
//
// 地址变化会记录 url_changed_at：拉取侧据此判断「缓存是改地址之前拉的」，
// 从而丢掉旧数据，避免新地址被「数量骤减」保护误判为源站异常。只改名字不动它。
func (s *Store) UpdateLiveSource(id int64, name, url string) error {
	name = strings.TrimSpace(name)
	if id <= 0 || name == "" || strings.TrimSpace(url) == "" {
		return ErrNotFound
	}
	cur, err := s.LiveSourceByID(id)
	if err != nil {
		return err
	}
	// 地址必须原样落库、原样比较。以前这里对输入做了 TrimSpace：
	// 库里存的是 " https://a.m3u"（带空格，手输或含空格的复制粘贴常见）
	// 时，用户打开编辑弹层、什么都不改直接保存，也会因为 "https://a.m3u" != 原值
	// 被判定成换源，白白作废一份好缓存并触发一次全量拉取。
	// 真正的空地址由上面的 TrimSpace 判空拦住，这里不再动原文。
	if cur.URL == url {
		_, err = s.db.Exec(`UPDATE live_sources SET name=? WHERE id=?`, name, id)
		return wrapNameErr(err)
	}
	_, err = s.db.Exec(`UPDATE live_sources SET name=?, url=?, url_changed_at=? WHERE id=?`,
		name, url, now(), id)
	return wrapNameErr(err)
}

// wrapNameErr 把 SQLite 的名称唯一约束错误翻成 ErrNameExists。
func wrapNameErr(err error) error {
	if err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed") {
		return ErrNameExists
	}
	return err
}

// SetLiveSourceInterval 设置某个源的更新间隔（分钟，0=跟随全局）。
func (s *Store) SetLiveSourceInterval(id int64, minutes int) error {
	if minutes < 0 {
		minutes = 0
	}
	if minutes > 0 && minutes < 1 {
		minutes = 1
	}
	_, err := s.db.Exec(`UPDATE live_sources SET interval_minutes=? WHERE id=?`, minutes, id)
	return err
}

// SetLiveSourceEPG 设置某个源的节目单地址（空串表示取消）。
func (s *Store) SetLiveSourceEPG(id int64, epg string) error {
	_, err := s.db.Exec(`UPDATE live_sources SET epg=? WHERE id=?`, strings.TrimSpace(epg), id)
	return err
}

// SetLiveSourceEnabled 启用/停用。
func (s *Store) SetLiveSourceEnabled(id int64, enabled bool) error {
	v := 0
	if enabled {
		v = 1
	}
	_, err := s.db.Exec(`UPDATE live_sources SET enabled=? WHERE id=?`, v, id)
	return err
}

// DeleteLiveSource 删除直播源（内置源也可删，删除后不会被重新播种）。
func (s *Store) DeleteLiveSource(id int64) error {
	_, err := s.db.Exec(`DELETE FROM live_sources WHERE id=?`, id)
	return err
}
