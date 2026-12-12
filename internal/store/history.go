package store

import "database/sql"

// History 观看记录。
type History struct {
	ID        int64
	UserID    int64
	Site      string
	VodID     string
	VodName   string
	Pic       string
	EpName    string
	EpIndex   int
	Position  float64
	UpdatedAt int64
}

// UpsertHistory 写入或更新观看进度。
func (s *Store) UpsertHistory(userID int64, site, vodID, vodName, pic, epName string, epIndex int, position float64) error {
	_, err := s.db.Exec(
		`INSERT INTO history(user_id,site,vod_id,vod_name,pic,ep_name,ep_index,position,updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?)
		 ON CONFLICT(user_id,site,vod_id) DO UPDATE SET
		   vod_name=excluded.vod_name, pic=excluded.pic, ep_name=excluded.ep_name,
		   ep_index=excluded.ep_index, position=excluded.position, updated_at=excluded.updated_at`,
		userID, site, vodID, vodName, pic, epName, epIndex, position, now())
	return err
}

// ListHistory 最近观看。
func (s *Store) ListHistory(userID int64, limit int) ([]History, error) {
	if limit <= 0 || limit > 200 {
		limit = 60
	}
	rows, err := s.db.Query(
		`SELECT id,user_id,site,vod_id,vod_name,pic,ep_name,ep_index,position,updated_at
		 FROM history WHERE user_id=? ORDER BY updated_at DESC LIMIT ?`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []History{}
	for rows.Next() {
		var h History
		if err := rows.Scan(&h.ID, &h.UserID, &h.Site, &h.VodID, &h.VodName, &h.Pic,
			&h.EpName, &h.EpIndex, &h.Position, &h.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// GetHistory 单条观看记录。
func (s *Store) GetHistory(userID int64, site, vodID string) (*History, error) {
	var h History
	err := s.db.QueryRow(
		`SELECT id,user_id,site,vod_id,vod_name,pic,ep_name,ep_index,position,updated_at
		 FROM history WHERE user_id=? AND site=? AND vod_id=?`, userID, site, vodID).
		Scan(&h.ID, &h.UserID, &h.Site, &h.VodID, &h.VodName, &h.Pic,
			&h.EpName, &h.EpIndex, &h.Position, &h.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &h, nil
}

// Favorite 收藏。
type Favorite struct {
	ID        int64
	UserID    int64
	Site      string
	VodID     string
	VodName   string
	Pic       string
	CreatedAt int64
}

// AddFavorite 收藏（幂等）。
func (s *Store) AddFavorite(userID int64, site, vodID, vodName, pic string) error {
	_, err := s.db.Exec(
		`INSERT OR IGNORE INTO favorites(user_id,site,vod_id,vod_name,pic,created_at)
		 VALUES(?,?,?,?,?,?)`, userID, site, vodID, vodName, pic, now())
	return err
}

// RemoveFavorite 取消收藏。
func (s *Store) RemoveFavorite(userID int64, site, vodID string) error {
	_, err := s.db.Exec(
		`DELETE FROM favorites WHERE user_id=? AND site=? AND vod_id=?`, userID, site, vodID)
	return err
}

// IsFavorite 是否已收藏。
func (s *Store) IsFavorite(userID int64, site, vodID string) bool {
	var n int
	_ = s.db.QueryRow(
		`SELECT COUNT(*) FROM favorites WHERE user_id=? AND site=? AND vod_id=?`,
		userID, site, vodID).Scan(&n)
	return n > 0
}

// ListFavorites 收藏列表。
func (s *Store) ListFavorites(userID int64, limit int) ([]Favorite, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	rows, err := s.db.Query(
		`SELECT id,user_id,site,vod_id,vod_name,pic,created_at FROM favorites
		 WHERE user_id=? ORDER BY created_at DESC LIMIT ?`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Favorite{}
	for rows.Next() {
		var f Favorite
		if err := rows.Scan(&f.ID, &f.UserID, &f.Site, &f.VodID, &f.VodName, &f.Pic, &f.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}
