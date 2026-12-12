package store

import (
	"database/sql"
	"errors"
	"strings"
)

// Site 影视采集站。
type Site struct {
	ID        int64
	Name      string
	API       string
	Enabled   bool
	Sort      int
	CreatedAt int64
}

// Key 站点的稳定标识（用于播放参数，避免暴露数据库 ID）。
func (s *Site) Key() string { return s.Name }

// ListSites 列出资源站；enabledOnly 为 true 时只返回启用的。
func (s *Store) ListSites(enabledOnly bool) ([]Site, error) {
	q := `SELECT id,name,api,enabled,sort,created_at FROM sites`
	if enabledOnly {
		q += ` WHERE enabled=1`
	}
	q += ` ORDER BY sort ASC, id ASC`
	rows, err := s.db.Query(q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Site{}
	for rows.Next() {
		var x Site
		var en int
		if err := rows.Scan(&x.ID, &x.Name, &x.API, &en, &x.Sort, &x.CreatedAt); err != nil {
			return nil, err
		}
		x.Enabled = en == 1
		out = append(out, x)
	}
	return out, rows.Err()
}

// SiteByName 按名称查。
func (s *Store) SiteByName(name string) (*Site, error) {
	var x Site
	var en int
	err := s.db.QueryRow(
		`SELECT id,name,api,enabled,sort,created_at FROM sites WHERE name=?`, name).
		Scan(&x.ID, &x.Name, &x.API, &en, &x.Sort, &x.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	x.Enabled = en == 1
	return &x, nil
}

// SiteByID 按 ID 查。
func (s *Store) SiteByID(id int64) (*Site, error) {
	var x Site
	var en int
	err := s.db.QueryRow(
		`SELECT id,name,api,enabled,sort,created_at FROM sites WHERE id=?`, id).
		Scan(&x.ID, &x.Name, &x.API, &en, &x.Sort, &x.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	x.Enabled = en == 1
	return &x, nil
}

// CreateSite 新增站点。
func (s *Store) CreateSite(name, api string, enabled bool, sort int) error {
	en := 0
	if enabled {
		en = 1
	}
	_, err := s.db.Exec(
		`INSERT INTO sites(name,api,enabled,sort,created_at) VALUES(?,?,?,?,?)`,
		strings.TrimSpace(name), strings.TrimSpace(api), en, sort, now())
	return err
}

// UpdateSite 修改站点。
func (s *Store) UpdateSite(id int64, name, api string, enabled bool, sort int) error {
	en := 0
	if enabled {
		en = 1
	}
	_, err := s.db.Exec(
		`UPDATE sites SET name=?, api=?, enabled=?, sort=? WHERE id=?`,
		strings.TrimSpace(name), strings.TrimSpace(api), en, sort, id)
	return err
}

// DeleteSite 删除站点。
func (s *Store) DeleteSite(id int64) error {
	_, err := s.db.Exec(`DELETE FROM sites WHERE id=?`, id)
	return err
}

// DefaultSites 内置的公开采集站（可在管理端增删改）。
var DefaultSites = []struct {
	Name string
	API  string
}{
	{"非凡资源", "https://api.ffzyapi.com/api.php/provide/vod/"},
	{"量子资源", "https://cj.lziapi.com/api.php/provide/vod/"},
	{"暴风资源", "https://bfzyapi.com/api.php/provide/vod/"},
	{"索尼资源", "https://suoniapi.com/api.php/provide/vod/"},
	{"无尽资源", "https://api.wujinapi.me/api.php/provide/vod/"},
	{"电影天堂", "https://caiji.dyttzyapi.com/api.php/provide/vod/"},
}

// SeedSites 首次启动写入默认站点（仅当表为空）。
func (s *Store) SeedSites() error {
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM sites`).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	for i, d := range DefaultSites {
		if err := s.CreateSite(d.Name, d.API, true, i); err != nil {
			return err
		}
	}
	return nil
}

// Setting 读取配置项。
func (s *Store) Setting(key, def string) string {
	var v string
	err := s.db.QueryRow(`SELECT v FROM settings WHERE k=?`, key).Scan(&v)
	if err != nil {
		return def
	}
	if v == "" {
		return def
	}
	return v
}

// SetSetting 写入配置项。
func (s *Store) SetSetting(key, value string) error {
	_, err := s.db.Exec(
		`INSERT INTO settings(k,v) VALUES(?,?)
		 ON CONFLICT(k) DO UPDATE SET v=excluded.v`, key, value)
	return err
}
