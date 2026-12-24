package store

// CompareAndSwapSetting conditionally saves a snapshot shared by multiple
// windows. An empty prior value denotes a key that has not been created yet.
func (s *Store) CompareAndSwapSetting(key, old, next string) (bool, error) {
	query := "UPDATE settings SET value=? WHERE key=? AND value=?"
	if old == "" {
		query = "INSERT INTO settings(value,key) VALUES(?,?) ON CONFLICT(key) DO NOTHING"
	}
	args := []any{next, key}
	if old != "" {
		args = append(args, old)
	}
	res, err := s.db.Exec(query, args...)
	if err != nil {
		return false, wrapDB(err)
	}
	n, err := res.RowsAffected()
	return n == 1, wrapDB(err)
}
