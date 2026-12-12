package store

// UpdateSpiderContent 更新爬虫脚本内容与指纹（用于 GitHub 检测更新后一键更新）。
func (s *Store) UpdateSpiderContent(id int64, script, sha string) error {
	_, err := s.db.Exec(
		`UPDATE sites SET script=?, script_sha=?, updated_at=? WHERE id=?`,
		script, sha, now(), id)
	return err
}
