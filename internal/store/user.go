package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/becauseyour/xiaoqibox/internal/ipgeo"
)

// 用户角色与状态
const (
	RoleAdmin = "admin"
	RoleUser  = "user"

	StatusActive = "active"
	StatusBanned = "banned"
)

// ErrNotFound 表示记录不存在。
var ErrNotFound = errors.New("记录不存在")

// User 用户。
type User struct {
	ID                int64
	Username          string
	PasswordHash      string
	Role              string
	Status            string
	InviteCode        string
	CreatedAt         int64
	LastLoginAt       int64
	LastLoginIP       string
	LastLoginLocation string // 最后登录 IP 的归属地
	DefaultPwd        bool   // 仍在用默认密码，登录后应提醒修改
}

// IsAdmin 是否管理员。
func (u *User) IsAdmin() bool { return u.Role == RoleAdmin }

// IsBanned 是否被封禁。
func (u *User) IsBanned() bool { return u.Status == StatusBanned }

func now() int64 { return time.Now().Unix() }

// CreateUser 新建用户。
func (s *Store) CreateUser(username, hash, role, invite string) (*User, error) {
	ts := now()
	res, err := s.db.Exec(
		`INSERT INTO users(username,password_hash,role,status,invite_code,created_at)
		 VALUES(?,?,?,?,?,?)`,
		username, hash, role, StatusActive, invite, ts)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return &User{ID: id, Username: username, PasswordHash: hash, Role: role,
		Status: StatusActive, InviteCode: invite, CreatedAt: ts}, nil
}

func scanUser(row interface{ Scan(...any) error }) (*User, error) {
	var u User
	var def int
	err := row.Scan(&u.ID, &u.Username, &u.PasswordHash, &u.Role, &u.Status,
		&u.InviteCode, &u.CreatedAt, &u.LastLoginAt, &u.LastLoginIP, &u.LastLoginLocation, &def)
	u.DefaultPwd = def == 1
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

const userCols = `id,username,password_hash,role,status,invite_code,created_at,last_login_at,last_login_ip,last_login_location,default_pwd`

// UserByName 按用户名查。
func (s *Store) UserByName(username string) (*User, error) {
	return scanUser(s.db.QueryRow(`SELECT `+userCols+` FROM users WHERE username=?`, username))
}

// UserByID 按 ID 查。
func (s *Store) UserByID(id int64) (*User, error) {
	return scanUser(s.db.QueryRow(`SELECT `+userCols+` FROM users WHERE id=?`, id))
}

// ListUsers 列出全部用户（新注册在前）。
func (s *Store) ListUsers() ([]User, error) {
	rows, err := s.db.Query(`SELECT ` + userCols + ` FROM users ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []User{}
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *u)
	}
	return out, rows.Err()
}

// SetUserStatus 启用/封禁。
func (s *Store) SetUserStatus(id int64, status string) error {
	_, err := s.db.Exec(`UPDATE users SET status=? WHERE id=?`, status, id)
	return err
}

// SetUserRole 改角色。
func (s *Store) SetUserRole(id int64, role string) error {
	_, err := s.db.Exec(`UPDATE users SET role=? WHERE id=?`, role, id)
	return err
}

// SetUserPassword 改密码；同时清除默认密码标记。
func (s *Store) SetUserPassword(id int64, hash string) error {
	_, err := s.db.Exec(`UPDATE users SET password_hash=?, default_pwd=0 WHERE id=?`, hash, id)
	return err
}

// SetDefaultPwd 标记/清除「仍在用默认密码」。
func (s *Store) SetDefaultPwd(id int64, yes bool) error {
	v := 0
	if yes {
		v = 1
	}
	_, err := s.db.Exec(`UPDATE users SET default_pwd=? WHERE id=?`, v, id)
	return err
}

// DeleteUser 删除用户及其数据。
func (s *Store) DeleteUser(id int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{
		`DELETE FROM history WHERE user_id=?`,
		`DELETE FROM favorites WHERE user_id=?`,
		// 注册时若留下个人订阅方案，一并清掉，否则地址会变成没人能用的孤儿
		`DELETE FROM subscriptions WHERE owner_id=?`,
		`DELETE FROM users WHERE id=?`,
	} {
		if _, err := tx.Exec(q, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// TouchLogin 记录登录成功。
//
// 同上：归属地不能卡在登录请求上。内网地址本地判定后直接写，公网地址先
// 写空，异步查到再补，绝不为了"日志里多个城市"让用户多等两秒。
func (s *Store) TouchLogin(id int64, ip string) error {
	loc := ipgeo.LookupLocal(ip)
	_, err := s.db.Exec(
		`UPDATE users SET last_login_at=?, last_login_ip=?, last_login_location=? WHERE id=?`,
		now(), ip, loc, id)
	if err != nil {
		return err
	}
	if loc == "" && strings.TrimSpace(ip) != "" {
		go func() {
			l := ipgeo.Lookup(context.Background(), ip)
			if l == "" || l == unknownLocation {
				return
			}
			_, _ = s.db.Exec(`UPDATE users SET last_login_location=? WHERE id=? AND last_login_ip=?`, l, id, ip)
		}()
	}
	return nil
}

// CountUsers 用户总数。
func (s *Store) CountUsers() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

// CountAdmins 管理员数量（用于防止删掉最后一个管理员）。
func (s *Store) CountAdmins() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM users WHERE role=?`, RoleAdmin).Scan(&n)
	return n, err
}

// AddLoginLog 记录一条登录尝试。
//
// 归属地查询绝不能卡在登录请求上：外部接口不可达时单次要等满 2 秒超时，
// 首登、换 IP 登录都会被拖成"转圈两秒"。这里先写本地能判定的内网归属，
// 公网地址异步补写——查到了再 UPDATE，查不到也不影响这次登录。
func (s *Store) AddLoginLog(userID int64, username, ip, ua string, ok bool) error {
	v := 0
	if ok {
		v = 1
	}
	loc := ipgeo.LookupLocal(ip)
	res, err := s.db.Exec(
		`INSERT INTO login_logs(user_id,username,ip,location,ua,ok,created_at) VALUES(?,?,?,?,?,?,?)`,
		userID, username, ip, loc, ua, v, now())
	if err != nil {
		return err
	}
	if loc == "" && strings.TrimSpace(ip) != "" {
		if id, e := res.LastInsertId(); e == nil && id > 0 {
			go func() {
				l := ipgeo.Lookup(context.Background(), ip)
				if l == "" || l == unknownLocation {
					return
				}
				_, _ = s.db.Exec(`UPDATE login_logs SET location=? WHERE id=?`, l, id)
			}()
		}
	}
	return nil
}

// unknownLocation 与 ipgeo 的占位文本保持一致，避免把"未知"写回库。
const unknownLocation = "未知"

// LoginLog 登录记录。
type LoginLog struct {
	ID        int64
	Username  string
	IP        string
	Location  string
	UA        string
	OK        bool
	CreatedAt int64
}

// RecentLogs 最近登录记录。
func (s *Store) RecentLogs(limit int) ([]LoginLog, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.Query(
		`SELECT id,username,ip,location,ua,ok,created_at FROM login_logs ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LoginLog{}
	for rows.Next() {
		var l LoginLog
		var ok int
		if err := rows.Scan(&l.ID, &l.Username, &l.IP, &l.Location, &l.UA, &ok, &l.CreatedAt); err != nil {
			return nil, err
		}
		l.OK = ok == 1
		out = append(out, l)
	}
	return out, rows.Err()
}

// EnsureAdmin 确保至少存在一个管理员；不存在则创建。
// 返回 (是否新建, 明文密码, 错误)。
func (s *Store) EnsureAdmin(username, plainPassword, hash string) (bool, error) {
	n, err := s.CountAdmins()
	if err != nil {
		return false, err
	}
	if n > 0 {
		return false, nil
	}
	if _, err := s.UserByName(username); err == nil {
		// 同名用户已存在（比如从旧数据迁移），直接提升为管理员
		if _, err := s.db.Exec(`UPDATE users SET role=? WHERE username=?`, RoleAdmin, username); err != nil {
			return false, fmt.Errorf("提升管理员失败: %w", err)
		}
		return false, nil
	}
	if _, err := s.CreateUser(username, hash, RoleAdmin, ""); err != nil {
		return false, fmt.Errorf("创建管理员失败: %w", err)
	}
	return true, nil
}
