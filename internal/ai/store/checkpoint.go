package store

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"motty/internal/ai/contextmgr"
)

var ErrStaleCheckpoint = errors.New("conversation changed during compaction")

func digest(tx *sql.Tx, id int64, count int) ([]byte, error) {
	rows, e := tx.Query("SELECT id,role,text,reasoning,tool_json FROM messages WHERE conversation_id=? ORDER BY id LIMIT ?", id, count)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	h := sha256.New()
	enc := json.NewEncoder(h)
	for rows.Next() {
		var m StoredMessage
		if e = rows.Scan(&m.ID, &m.Role, &m.Text, &m.Reasoning, &m.ToolJSON); e != nil {
			return nil, e
		}
		if e = enc.Encode(m); e != nil {
			return nil, e
		}
		count--
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	if count != 0 {
		return nil, ErrStaleCheckpoint
	}
	return h.Sum(nil), nil
}

// Revision pins both the original tail and the covered content before a slow request.
type Revision struct {
	tail   int64
	digest []byte
}

func (s *Store) CheckpointRevision(id int64, total, count int) (rev Revision, err error) {
	err = s.tx(func(tx *sql.Tx) error {
		var n int
		if e := tx.QueryRow("SELECT COUNT(*),COALESCE(MAX(id),0) FROM messages WHERE conversation_id=?", id).Scan(&n, &rev.tail); e != nil {
			return e
		}
		if n != total || count <= 0 || count > n {
			return ErrStaleCheckpoint
		}
		var e error
		rev.digest, e = digest(tx, id, count)
		return e
	})
	return
}
func (s *Store) CommitCheckpoint(id int64, rev Revision, cp contextmgr.Checkpoint) error {
	return s.tx(func(tx *sql.Tx) error {
		var tail int64
		if e := tx.QueryRow("SELECT COALESCE(MAX(id),0) FROM messages WHERE conversation_id=?", id).Scan(&tail); e != nil {
			return e
		}
		if tail != rev.tail || cp.Count <= 0 || cp.Summary == "" {
			return ErrStaleCheckpoint
		}
		d, e := digest(tx, id, cp.Count)
		if e != nil {
			return e
		}
		if !bytes.Equal(d, rev.digest) {
			return ErrStaleCheckpoint
		}
		b, e := json.Marshal(cp)
		if e != nil {
			return e
		}
		_, e = tx.Exec("INSERT OR REPLACE INTO context_checkpoints VALUES(?,?,?,unixepoch())", id, string(b), d)
		return e
	})
}
func (s *Store) Checkpoint(id int64) (cp contextmgr.Checkpoint, err error) {
	err = s.tx(func(tx *sql.Tx) error {
		var raw, want []byte
		e := tx.QueryRow("SELECT data,digest FROM context_checkpoints WHERE conversation_id=?", id).Scan(&raw, &want)
		if e == sql.ErrNoRows {
			return nil
		}
		if e != nil {
			return e
		}
		var v contextmgr.Checkpoint
		if e = json.Unmarshal(raw, &v); e != nil {
			return e
		}
		d, e := digest(tx, id, v.Count)
		if e != nil {
			return e
		}
		if bytes.Equal(d, want) {
			cp = v
		}
		return nil
	})
	return
}
