package store

import (
	"database/sql"
	"errors"
	"strings"
)

// Invite 邀请码。
type Invite struct {
	ID        int64
	Code      string
	CreatedBy int64
	MaxUses   int
	UsedCount int
	ExpiresAt int64
	Status    string
	CreatedAt int64
}

// Usable 是否仍可用。
func (i *Invite) Usable() bool {
	if i.Status != "active" {
		return false
	}
	if i.ExpiresAt > 0 && i.ExpiresAt < now() {
		return false
	}
	if i.MaxUses > 0 && i.UsedCount >= i.MaxUses {
		return false
	}
	return true
}

// CreateInvite 新建邀请码。
func (s *Store) CreateInvite(code string, createdBy int64, maxUses int, expiresAt int64) (*Invite, error) {
	code = strings.TrimSpace(code)
	ts := now()
	if _, err := s.db.Exec(
		`INSERT INTO invites(code,created_by,max_uses,used_count,expires_at,status,created_at)
		 VALUES(?,?,?,0,?,'active',?)`, code, createdBy, maxUses, expiresAt, ts); err != nil {
		return nil, err
	}
	return &Invite{Code: code, CreatedBy: createdBy, MaxUses: maxUses,
		ExpiresAt: expiresAt, Status: "active", CreatedAt: ts}, nil
}

// InviteByCode 按码查。
func (s *Store) InviteByCode(code string) (*Invite, error) {
	var i Invite
	err := s.db.QueryRow(
		`SELECT id,code,created_by,max_uses,used_count,expires_at,status,created_at
		 FROM invites WHERE code=?`, strings.TrimSpace(code)).
		Scan(&i.ID, &i.Code, &i.CreatedBy, &i.MaxUses, &i.UsedCount, &i.ExpiresAt, &i.Status, &i.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &i, nil
}

// ListInvites 全部邀请码。
func (s *Store) ListInvites() ([]Invite, error) {
	rows, err := s.db.Query(
		`SELECT id,code,created_by,max_uses,used_count,expires_at,status,created_at
		 FROM invites ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Invite{}
	for rows.Next() {
		var i Invite
		if err := rows.Scan(&i.ID, &i.Code, &i.CreatedBy, &i.MaxUses, &i.UsedCount,
			&i.ExpiresAt, &i.Status, &i.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

// ConsumeInvite 原子校验并消耗一次邀请码。
func (s *Store) ConsumeInvite(code string) error {
	if strings.TrimSpace(code) == "" {
		return errors.New("请输入邀请码")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var inv Invite
	err = tx.QueryRow(
		`SELECT id,max_uses,used_count,expires_at,status FROM invites WHERE code=?`,
		strings.TrimSpace(code)).
		Scan(&inv.ID, &inv.MaxUses, &inv.UsedCount, &inv.ExpiresAt, &inv.Status)
	if errors.Is(err, sql.ErrNoRows) {
		return errors.New("邀请码无效")
	}
	if err != nil {
		return err
	}
	if inv.Status != "active" {
		return errors.New("邀请码已停用")
	}
	if inv.ExpiresAt > 0 && inv.ExpiresAt < now() {
		return errors.New("邀请码已过期")
	}
	if inv.MaxUses > 0 && inv.UsedCount >= inv.MaxUses {
		return errors.New("邀请码使用次数已达上限")
	}
	if _, err := tx.Exec(`UPDATE invites SET used_count=used_count+1 WHERE id=?`, inv.ID); err != nil {
		return err
	}
	return tx.Commit()
}

// SetInviteStatus 启用/停用。
func (s *Store) SetInviteStatus(id int64, status string) error {
	_, err := s.db.Exec(`UPDATE invites SET status=? WHERE id=?`, status, id)
	return err
}

// DeleteInvite 删除。
func (s *Store) DeleteInvite(id int64) error {
	_, err := s.db.Exec(`DELETE FROM invites WHERE id=?`, id)
	return err
}
