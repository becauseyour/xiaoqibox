package store

import "strings"

// LiveSource 直播源（一条 M3U 地址）。
type LiveSource struct {
	ID          int64
	Name        string
	URL         string
	EPG         string // XMLTV 节目单地址，可留空
	Enabled     bool
	Builtin     bool
	Sort        int
	IntervalMin int // 独自的更新间隔（分钟），0 表示跟随全局
	CreatedAt   int64
}

// DefaultLiveSources 内置直播源。
var DefaultLiveSources = []string{
	"https://raw.githubusercontent.com/vbskycn/iptv/master/tv/iptv4.m3u",
	"https://raw.githubusercontent.com/akiralereal/iptv/main/IPTV.m3u",
	"https://raw.githubusercontent.com/akiralereal/iptv/main/IPTV-overseas.m3u",
}

// SeedLiveSources 初始化内置直播源：拆成若干条，便于单独开关。
func (s *Store) SeedLiveSources() error {
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM live_sources WHERE builtin=1`).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	names := []string{"内置源-1", "内置源-2", "内置源-3"}
	for i, u := range DefaultLiveSources {
		nm := names[i]
		if i >= len(names) {
			nm = "内置源-" + string(rune('0'+i))
		}
		if _, err := s.db.Exec(
			`INSERT OR IGNORE INTO live_sources(name,url,epg,enabled,builtin,sort,interval_minutes,created_at)
			 VALUES(?,?,?,1,1,?,0,?)`, nm, u, "", i, now()); err != nil {
			return err
		}
	}
	return nil
}

// ListLiveSources 列出直播源。
func (s *Store) ListLiveSources(enabledOnly bool) ([]LiveSource, error) {
	q := `SELECT id,name,url,epg,enabled,builtin,sort,interval_minutes,created_at FROM live_sources`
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
		var x LiveSource
		var en, bi int
		if err := rows.Scan(&x.ID, &x.Name, &x.URL, &x.EPG, &en, &bi, &x.Sort, &x.IntervalMin, &x.CreatedAt); err != nil {
			return nil, err
		}
		x.Enabled, x.Builtin = en == 1, bi == 1
		out = append(out, x)
	}
	return out, rows.Err()
}

// LiveSourceByID 按 ID 查。
func (s *Store) LiveSourceByID(id int64) (*LiveSource, error) {
	var x LiveSource
	var en, bi int
	err := s.db.QueryRow(
		`SELECT id,name,url,epg,enabled,builtin,sort,interval_minutes,created_at FROM live_sources WHERE id=?`, id).
		Scan(&x.ID, &x.Name, &x.URL, &x.EPG, &en, &bi, &x.Sort, &x.IntervalMin, &x.CreatedAt)
	if err != nil {
		return nil, err
	}
	x.Enabled, x.Builtin = en == 1, bi == 1
	return &x, nil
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

// DeleteLiveSource 删除自定义源（内置源不可删除）。
func (s *Store) DeleteLiveSource(id int64) error {
	_, err := s.db.Exec(`DELETE FROM live_sources WHERE id=? AND builtin=0`, id)
	return err
}
