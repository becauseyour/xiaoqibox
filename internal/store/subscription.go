package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

// Subscription 订阅方案：把一个或多个影视源、直播源打包成一条订阅地址，
// 客户端（TVBox / 影视仓 / OK影视 / 猫影视）填这一个地址即可。
//
// OwnerID 为 0 表示全局方案（管理员建、所有人可见）；非 0 表示某个用户的自建方案，
// 只有本人（和管理员）能取用。
type Subscription struct {
	ID        int64
	Name      string
	Slug      string // 地址里的短标识，如 movie → /sub/movie.json
	Sites     string // 影视源名称，逗号分隔；空 = 全部启用的影视源
	LiveIDs   string // 直播源 ID，逗号分隔；空 = 全部启用的直播源
	Aliases   string // JSON：{"sites":{"原名":"别名"},"lives":{"12":"别名"}}
	HomeSite  string // 固定首页的影视源原名；空 = 用客户端默认（sites 第一个）
	Enabled   bool
	OwnerID   int64
	CreatedAt int64

	// 非数据库字段，列表页展示用
	SiteCount int
	LiveCount int
}

// SubAliases 方案内的改名表：影视源按原名、直播源按 ID。
type SubAliases struct {
	Sites map[string]string `json:"sites,omitempty"`
	Lives map[string]string `json:"lives,omitempty"`
}

const subCols = `id,name,slug,sites,live_ids,aliases,home_site,enabled,owner_id,created_at`

func scanSub(sc interface {
	Scan(dest ...any) error
}) (*Subscription, error) {
	var x Subscription
	var en int
	if err := sc.Scan(&x.ID, &x.Name, &x.Slug, &x.Sites, &x.LiveIDs, &x.Aliases,
		&x.HomeSite, &en, &x.OwnerID, &x.CreatedAt); err != nil {
		return nil, err
	}
	x.Enabled = en == 1
	x.SiteCount = countList(x.Sites)
	x.LiveCount = countList(x.LiveIDs)
	return &x, nil
}

// ListSubscriptions 列出全部方案（管理端用）。
func (s *Store) ListSubscriptions() ([]Subscription, error) {
	rows, err := s.db.Query(`SELECT ` + subCols + ` FROM subscriptions ORDER BY owner_id ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Subscription{}
	for rows.Next() {
		x, err := scanSub(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *x)
	}
	return out, rows.Err()
}

// ListSubscriptionsForUser 用户可见的方案：全局方案 + 自己建的。
func (s *Store) ListSubscriptionsForUser(uid int64) ([]Subscription, error) {
	rows, err := s.db.Query(
		`SELECT `+subCols+` FROM subscriptions
		 WHERE owner_id=0 OR owner_id=? ORDER BY owner_id ASC, id ASC`, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Subscription{}
	for rows.Next() {
		x, err := scanSub(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *x)
	}
	return out, rows.Err()
}

// SubscriptionBySlug 按短标识查。
func (s *Store) SubscriptionBySlug(slug string) (*Subscription, error) {
	x, err := scanSub(s.db.QueryRow(`SELECT `+subCols+` FROM subscriptions WHERE slug=?`, slug))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return x, err
}

// SubscriptionByID 按 ID 查。
func (s *Store) SubscriptionByID(id int64) (*Subscription, error) {
	x, err := scanSub(s.db.QueryRow(`SELECT `+subCols+` FROM subscriptions WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return x, err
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
	aliases := normalizeAliases(x.Aliases)
	home := cleanHomeSite(x.HomeSite, sites)
	if x.ID > 0 {
		_, err := s.db.Exec(
			`UPDATE subscriptions SET name=?, slug=?, sites=?, live_ids=?, aliases=?, home_site=?, enabled=? WHERE id=?`,
			strings.TrimSpace(x.Name), slug, sites, lives, aliases, home, en, x.ID)
		return err
	}
	_, err := s.db.Exec(
		`INSERT INTO subscriptions(name,slug,sites,live_ids,aliases,home_site,enabled,owner_id,created_at)
		 VALUES(?,?,?,?,?,?,?,?,?)`,
		strings.TrimSpace(x.Name), slug, sites, lives, aliases, home, en, x.OwnerID, now())
	return err
}

// CountSubscriptionsOwned 统计某个用户自建了多少方案（限流用）。
func (s *Store) CountSubscriptionsOwned(uid int64) int {
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM subscriptions WHERE owner_id=?`, uid).Scan(&n)
	return n
}

// DeleteSubscription 删除方案。
func (s *Store) DeleteSubscription(id int64) error {
	_, err := s.db.Exec(`DELETE FROM subscriptions WHERE id=?`, id)
	return err
}

// DeleteSubscriptionOwned 只允许本人删除自己的方案。
func (s *Store) DeleteSubscriptionOwned(id, uid int64) error {
	_, err := s.db.Exec(`DELETE FROM subscriptions WHERE id=? AND owner_id=?`, id, uid)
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

// AliasMap 解析改名表（坏数据当作空表，不影响订阅）。
func (x *Subscription) AliasMap() SubAliases {
	var a SubAliases
	if x == nil || strings.TrimSpace(x.Aliases) == "" {
		return a
	}
	if err := json.Unmarshal([]byte(x.Aliases), &a); err != nil {
		return SubAliases{}
	}
	return a
}

// SiteAlias 取影视源的别名，没有则空串。
func (x *Subscription) SiteAlias(name string) string {
	if x == nil {
		return ""
	}
	return strings.TrimSpace(x.AliasMap().Sites[name])
}

// LiveAlias 取直播源的别名，没有则空串。
func (x *Subscription) LiveAlias(id int64) string {
	if x == nil {
		return ""
	}
	return strings.TrimSpace(x.AliasMap().Lives[itoaInt64(id)])
}

// BuildAliases 从 map 生成 JSON，空表返回空串（保持库内干净）。
func BuildAliases(sites, lives map[string]string) string {
	a := SubAliases{}
	if len(sites) > 0 {
		a.Sites = map[string]string{}
		for k, v := range sites {
			if v = cleanAlias(v); v != "" {
				a.Sites[k] = v
			}
		}
	}
	if len(lives) > 0 {
		a.Lives = map[string]string{}
		for k, v := range lives {
			if v = cleanAlias(v); v != "" {
				a.Lives[k] = v
			}
		}
	}
	if len(a.Sites) == 0 && len(a.Lives) == 0 {
		return ""
	}
	b, err := json.Marshal(a)
	if err != nil {
		return ""
	}
	return string(b)
}

// cleanHomeSite 校验固定首页源：
//   - 空值表示用客户端默认（不固定）；
//   - 若方案指定了影视源（sites 非空），首页源必须在这批源里，否则设了也不会生效，直接清空；
//   - 只去控制字符，**不截断长度**：这里是源名，截断后就和真实源名对不上，
//     会出现「界面显示已设首页、实际不生效」的静默失败。
func cleanHomeSite(home, sites string) string {
	home = cleanText(home, 0)
	if home == "" {
		return ""
	}
	picked := splitList(sites)
	if len(picked) == 0 {
		return home // 未挑源=全部，任意源都可作首页
	}
	for _, name := range picked {
		if name == home {
			return home
		}
	}
	return ""
}

// normalizeAliases 校验库里的 JSON；坏数据直接清空，避免每次解析都失败。
func normalizeAliases(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	var a SubAliases
	if err := json.Unmarshal([]byte(s), &a); err != nil {
		return ""
	}
	return BuildAliases(a.Sites, a.Lives)
}

// cleanAlias 去掉控制字符并限制长度，防止别名把客户端配置撑坏。
func cleanAlias(s string) string { return cleanText(s, 40) }

// cleanText 去掉控制字符（换行/制表符换成空格，其余控制字符丢弃）。
// max>0 时按字符数截断，0 表示不截断。
//
// 注意：别名可以截断（它只是显示用的），但用来**匹配源名**的值不能截断，
// 一旦截断就和真实源名对不上，表现为「设置了却不生效」。见 cleanHomeSite。
func cleanText(s string, max int) string {
	s = strings.TrimSpace(s)
	var b strings.Builder
	for _, r := range s {
		if r == '\n' || r == '\r' || r == '\t' {
			b.WriteByte(' ')
			continue
		}
		if r < 32 {
			continue
		}
		b.WriteRune(r)
	}
	out := strings.TrimSpace(b.String())
	if max > 0 {
		if rs := []rune(out); len(rs) > max {
			out = string(rs[:max])
		}
	}
	return out
}

func itoaInt64(n int64) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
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
