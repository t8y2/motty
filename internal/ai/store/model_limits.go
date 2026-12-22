package store

import (
	"database/sql"
	"encoding/json"
	"motty/internal/ai/modelcatalog"
)

// Keep overrides independent of replaceable discovery rows.
func (s *Store) SaveOverrides(id, name string, v modelcatalog.Overrides) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = s.db.Exec("INSERT INTO model_overrides VALUES(?,?,?) ON CONFLICT(provider_id,model_name) DO UPDATE SET data=excluded.data", id, name, string(b))
	return err
}
func (s *Store) Overrides(id, name string) (v modelcatalog.Overrides, err error) {
	var b []byte
	err = s.db.QueryRow("SELECT data FROM model_overrides WHERE provider_id=? AND model_name=?", id, name).Scan(&b)
	if err == sql.ErrNoRows {
		return v, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &v)
	}
	return
}
