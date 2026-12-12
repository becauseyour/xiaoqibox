package store

import (
	"database/sql"
	"errors"
	"strings"
)

// 站点形态。
const (
	SiteKindCollect = "collect" // 苹果CMS 采集接口（默认）
	SiteKindTVBox   = "tvbox"   // TVBox 风格：采集接口 + 解析服务
	SiteKindCatVod  = "catvod"  // CatVod 爬虫口令（csp_xxx）
	SiteKindSpider  = "spider"  // JS/Python 爬虫脚本（OmniBox 协议）
)

// Site 影视采集站。
type Site struct {
	ID        int64
	Name      string
	API       string
	Enabled   bool
	Sort      int
	CreatedAt int64

	Kind      string // 见 SiteKind*
	ParseAPI  string // 解析服务地址（TVBox 形态）
	ParseType int    // 0 直连 / 1 嗅探 / 2 解析服务 / 3 聚合
	ParseExt  string // 解析服务额外参数（对应 ext）
	ParseSign string // 签名方式：none/access/md5/token
	ParseKey  string // 签名密钥或 token
	Ext       string // 爬虫 extras（JSON），csp_xxx 与 JS 爬虫用
	Script    string // 爬虫脚本内容（Kind=spider 时）
	Lang      string // 脚本语言：js / py

	// 爬虫来源与更新追踪（本地上传 / GitHub 导入）
	Source     string // manual / upload / github
	SourceURL  string // GitHub 仓库地址或上传文件名
	SourcePath string // 仓库内的相对路径
	SourceRef  string // 分支名
	ScriptSHA  string // 脚本内容 SHA256，用于检测更新
	UpdatedAt  int64  // 最近一次同步/更新时间
}

// Key 站点的稳定标识（用于播放参数，避免暴露数据库 ID）。
func (s *Site) Key() string { return s.Name }

// SiteCols 站点查询字段（顺序与 siteArgs 对应）。
const SiteCols = `id,name,api,enabled,sort,created_at,
	kind,parse_api,parse_type,parse_ext,parse_sign,parse_key,ext,script,lang,
	source,source_url,source_path,source_ref,script_sha,updated_at`

// siteArgs 组装 Scan 目标。
func siteArgs(x *Site, en *int) []any {
	return []any{&x.ID, &x.Name, &x.API, en, &x.Sort, &x.CreatedAt,
		&x.Kind, &x.ParseAPI, &x.ParseType, &x.ParseExt, &x.ParseSign, &x.ParseKey, &x.Ext,
		&x.Script, &x.Lang, &x.Source, &x.SourceURL, &x.SourcePath, &x.SourceRef,
		&x.ScriptSHA, &x.UpdatedAt}
}

// ListSites 列出资源站；enabledOnly 为 true 时只返回启用的。
func (s *Store) ListSites(enabledOnly bool) ([]Site, error) {
	q := `SELECT ` + SiteCols + ` FROM sites`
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
		if err := rows.Scan(siteArgs(&x, &en)...); err != nil {
			return nil, err
		}
		x.Enabled = en == 1
		x.Kind = normalizeKind(x.Kind)
		out = append(out, x)
	}
	return out, rows.Err()
}

// migrateSites 为旧库补上爬虫相关字段。
func (s *Store) migrateSites() error {
	return s.addColumns("sites", []struct{ name, def string }{
		{"kind", "TEXT NOT NULL DEFAULT 'collect'"},
		{"parse_api", "TEXT NOT NULL DEFAULT ''"},
		{"parse_type", "INTEGER NOT NULL DEFAULT 0"},
		{"parse_ext", "TEXT NOT NULL DEFAULT ''"},
		{"parse_sign", "TEXT NOT NULL DEFAULT 'none'"},
		{"parse_key", "TEXT NOT NULL DEFAULT ''"},
		{"ext", "TEXT NOT NULL DEFAULT ''"},
		{"script", "TEXT NOT NULL DEFAULT ''"},
		{"lang", "TEXT NOT NULL DEFAULT 'js'"},
		{"source", "TEXT NOT NULL DEFAULT ''"},
		{"source_url", "TEXT NOT NULL DEFAULT ''"},
		{"source_path", "TEXT NOT NULL DEFAULT ''"},
		{"source_ref", "TEXT NOT NULL DEFAULT ''"},
		{"script_sha", "TEXT NOT NULL DEFAULT ''"},
		{"updated_at", "INTEGER NOT NULL DEFAULT 0"},
	})
}

// SiteByName 按名称查。

func (s *Store) SiteByName(name string) (*Site, error) {
	var x Site
	var en int
	err := s.db.QueryRow(
		`SELECT `+SiteCols+` FROM sites WHERE name=?`, name).Scan(siteArgs(&x, &en)...)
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
		`SELECT `+SiteCols+` FROM sites WHERE id=?`, id).Scan(siteArgs(&x, &en)...)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	x.Enabled = en == 1
	return &x, nil
}

// normalizeLang 脚本语言，空值默认 js。
func normalizeLang(l string) string {
	switch strings.TrimSpace(strings.ToLower(l)) {
	case "py", "python":
		return "py"
	default:
		return "js"
	}
}

// normalizeKind 空值按采集站处理。
func normalizeKind(k string) string {
	switch strings.TrimSpace(k) {
	case SiteKindTVBox, SiteKindCatVod, SiteKindSpider:
		return strings.TrimSpace(k)
	default:
		return SiteKindCollect
	}
}

// CreateSite 新增站点。
func (s *Store) CreateSite(name, api string, enabled bool, sort int) error {
	return s.SaveSite(&Site{Name: name, API: api, Enabled: enabled, Sort: sort})
}

// SaveSite 新增或更新站点（ID 为 0 时新增）。
func (s *Store) SaveSite(x *Site) error {
	en := 0
	if x.Enabled {
		en = 1
	}
	kind := normalizeKind(x.Kind)
	if x.ID > 0 {
		_, err := s.db.Exec(
			`UPDATE sites SET name=?, api=?, enabled=?, sort=?, kind=?, parse_api=?,
			 parse_type=?, parse_ext=?, parse_sign=?, parse_key=?, ext=?, script=?, lang=?,
			 source=?, source_url=?, source_path=?, source_ref=?, script_sha=?, updated_at=?
			 WHERE id=?`,
			strings.TrimSpace(x.Name), strings.TrimSpace(x.API), en, x.Sort, kind,
			strings.TrimSpace(x.ParseAPI), x.ParseType, strings.TrimSpace(x.ParseExt),
			strings.TrimSpace(x.ParseSign), strings.TrimSpace(x.ParseKey),
			strings.TrimSpace(x.Ext), x.Script, normalizeLang(x.Lang),
			x.Source, x.SourceURL, x.SourcePath, x.SourceRef, x.ScriptSHA, x.UpdatedAt, x.ID)
		return err
	}
	_, err := s.db.Exec(
		`INSERT INTO sites(name,api,enabled,sort,created_at,kind,parse_api,parse_type,
		 parse_ext,parse_sign,parse_key,ext,script,lang,source,source_url,source_path,source_ref,script_sha,updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		strings.TrimSpace(x.Name), strings.TrimSpace(x.API), en, x.Sort, now(), kind,
		strings.TrimSpace(x.ParseAPI), x.ParseType, strings.TrimSpace(x.ParseExt),
		strings.TrimSpace(x.ParseSign), strings.TrimSpace(x.ParseKey),
		strings.TrimSpace(x.Ext), x.Script, normalizeLang(x.Lang),
		x.Source, x.SourceURL, x.SourcePath, x.SourceRef, x.ScriptSHA, x.UpdatedAt)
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
