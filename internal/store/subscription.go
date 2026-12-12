package store

import (
	"database/sql"
	"errors"
	"strings"
)

// Subscription 订阅方案：把一个或多个影视源、直播源打包成一条订阅地址，
// 客户端（TVBox / 影视仓 / OK影视 / 猫影视）填这一个地址即可。
type Subscription struct {
	ID        int64
	Name      string
	Slug      string // 地址里的短标识，如 movie → /sub/movie.json
	Sites     string // 影视源名称，逗号分隔；空 = 全部启用的影视源
	LiveIDs   string // 直播源 ID，逗号分隔；空 = 全部启用的直播源
	Enabled   bool
	CreatedAt int64

	// 非数据库字段，列表页展示用
	SiteCount int
	LiveCount int
}

// Subscriptions 建表语句在 schema 里，这里只做 CRUD。

// ListSubscriptions 列出全部方案。
func (s *Store) ListSubscriptions() ([]Subscription, error) {
	rows, err := s.db.Query(
		`SELECT id,name,slug,sites,live_ids,enabled,created_at
		 FROM subscriptions ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Subscription{}
	for rows.Next() {
		var x Subscription
		var en int
		if err := rows.Scan(&x.ID, &x.Name, &x.Slug, &x.Sites, &x.LiveIDs, &en, &x.CreatedAt); err != nil {
			return nil, err
		}
		x.Enabled = en == 1
		x.SiteCount = countList(x.Sites)
		x.LiveCount = countList(x.LiveIDs)
		out = append(out, x)
	}
	return out, rows.Err()
}

// SubscriptionBySlug 按短标识查。
func (s *Store) SubscriptionBySlug(slug string) (*Subscription, error) {
	var x Subscription
	var en int
	err := s.db.QueryRow(
		`SELECT id,name,slug,sites,live_ids,enabled,created_at
		 FROM subscriptions WHERE slug=?`, slug).
		Scan(&x.ID, &x.Name, &x.Slug, &x.Sites, &x.LiveIDs, &en, &x.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	x.Enabled = en == 1
	x.SiteCount = countList(x.Sites)
	x.LiveCount = countList(x.LiveIDs)
	return &x, nil
}

// SubscriptionByID 按 ID 查。
func (s *Store) SubscriptionByID(id int64) (*Subscription, error) {
	var x Subscription
	var en int
	err := s.db.QueryRow(
		`SELECT id,name,slug,sites,live_ids,enabled,created_at
		 FROM subscriptions WHERE id=?`, id).
		Scan(&x.ID, &x.Name, &x.Slug, &x.Sites, &x.LiveIDs, &en, &x.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	x.Enabled = en == 1
	x.SiteCount = countList(x.Sites)
	x.LiveCount = countList(x.LiveIDs)
	return &x, nil
}

// SaveSubscription 新增或更新方案（ID 为 0 时新增）。
func (s *Store) SaveSubscription(x *Subscription) error {
	en := 0
	if x.Enabled {
		en = 1
	}
	slug := Slugify(x.Slug)
	if slug == "" {
		slug = Slugify(x.Name)
	}
	if slug == "" {
		slug = "sub"
	}
	// slug 必须唯一
	var n int
	if x.ID > 0 {
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM subscriptions WHERE slug=? AND id<>?`, slug, x.ID).Scan(&n)
	} else {
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM subscriptions WHERE slug=?`, slug).Scan(&n)
	}
	if n > 0 {
		for i := 2; i < 100; i++ {
			cand := slug + "-" + itoaInt(i)
			if x.ID > 0 {
				_ = s.db.QueryRow(`SELECT COUNT(*) FROM subscriptions WHERE slug=? AND id<>?`, cand, x.ID).Scan(&n)
			} else {
				_ = s.db.QueryRow(`SELECT COUNT(*) FROM subscriptions WHERE slug=?`, cand).Scan(&n)
			}
			if n == 0 {
				slug = cand
				break
			}
		}
	}

	sites := CleanList(x.Sites)
	lives := CleanList(x.LiveIDs)
	if x.ID > 0 {
		_, err := s.db.Exec(
			`UPDATE subscriptions SET name=?, slug=?, sites=?, live_ids=?, enabled=? WHERE id=?`,
			strings.TrimSpace(x.Name), slug, sites, lives, en, x.ID)
		return err
	}
	_, err := s.db.Exec(
		`INSERT INTO subscriptions(name,slug,sites,live_ids,enabled,created_at)
		 VALUES(?,?,?,?,?,?)`,
		strings.TrimSpace(x.Name), slug, sites, lives, en, now())
	return err
}

// DeleteSubscription 删除方案。
func (s *Store) DeleteSubscription(id int64) error {
	_, err := s.db.Exec(`DELETE FROM subscriptions WHERE id=?`, id)
	return err
}

// SiteNames 解析方案选定的影视源名称；为空表示全部。
func (x *Subscription) SiteNames() []string { return splitList(x.Sites) }

// LiveSourceIDs 解析方案选定的直播源 ID；为空表示全部。
func (x *Subscription) LiveSourceIDs() []int64 {
	parts := splitList(x.LiveIDs)
	out := make([]int64, 0, len(parts))
	for _, p := range parts {
		var n int64
		for _, ch := range p {
			if ch < '0' || ch > '9' {
				n = 0
				break
			}
			n = n*10 + int64(ch-'0')
		}
		if n > 0 {
			out = append(out, n)
		}
	}
	return out
}

// countList 统计逗号分隔项数量（空串算 0，用于展示"全部"）。
func countList(s string) int { return len(splitList(s)) }

func splitList(s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// CleanList 去重、去空、合并成逗号串。
func CleanList(s string) string {
	parts := splitList(s)
	seen := map[string]bool{}
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return strings.Join(out, ",")
}

// Slugify 生成 URL 友好的短标识：保留字母数字与连字符，中文按原样保留（客户端都能处理）。
func Slugify(s string) string {
	s = strings.TrimSpace(strings.ToLower(s))
	var b strings.Builder
	lastDash := false
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			lastDash = false
		case r == '-' || r == '_':
			if !lastDash && b.Len() > 0 {
				b.WriteByte('-')
				lastDash = true
			}
		case r > 127:
			// 中文等非 ASCII 直接保留，避免变成空串
			b.WriteRune(r)
			lastDash = false
		}
	}
	return strings.Trim(b.String(), "-")
}

func itoaInt(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [12]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
