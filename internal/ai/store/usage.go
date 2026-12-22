package store

import (
	"encoding/json"
	"fmt"
	"motty/internal/ai/llm"
	"motty/internal/ai/usage"
	"strings"
)

func (s *Store) RecordUsage(id int64, r usage.Record) error {
	b, e := json.Marshal(r)
	if e != nil {
		return e
	}
	_, e = s.db.Exec("INSERT INTO usage_records VALUES(?,?,?) ON CONFLICT(request_id) DO NOTHING", r.ID, id, string(b))
	return e
}
func (s *Store) Usage(id int64) ([]usage.Record, error) {
	rows, e := s.db.Query("SELECT data FROM usage_records WHERE conversation_id=? ORDER BY rowid", id)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var records []usage.Record
	for rows.Next() {
		var r usage.Record
		var b []byte
		if e = rows.Scan(&b); e != nil {
			return nil, e
		}
		if e = json.Unmarshal(b, &r); e != nil {
			return nil, e
		}
		records = append(records, r)
	}
	return records, rows.Err()
}

// ConversationUsage includes measured requests and an estimate of saved messages
// that predate the first request record. The estimate omits system prompts,
// repeated context, tool definitions and cache discounts.
type ConversationUsage struct {
	Records   []usage.Record
	Estimated llm.Usage
}

// HistoryUsage reads accounting for a batch of conversations without loading
// message bodies. Older conversations may predate the usage ledger.
func (s *Store) HistoryUsage(ids []int64) (map[int64]ConversationUsage, error) {
	out := make(map[int64]ConversationUsage, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	// Keep the number of SQLite parameters bounded for large histories.
	if len(ids) > 400 {
		for len(ids) > 0 {
			n := min(400, len(ids))
			batch, err := s.HistoryUsage(ids[:n])
			if err != nil {
				return nil, err
			}
			for id, v := range batch {
				out[id] = v
			}
			ids = ids[n:]
		}
		return out, nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
		out[id] = ConversationUsage{}
	}
	marks := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	rows, err := s.db.Query("SELECT conversation_id,data FROM usage_records WHERE conversation_id IN ("+marks+") ORDER BY rowid", args...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		var data []byte
		var r usage.Record
		if err = rows.Scan(&id, &data); err != nil {
			rows.Close()
			return nil, err
		}
		if err = json.Unmarshal(data, &r); err != nil {
			rows.Close()
			return nil, err
		}
		v := out[id]
		v.Records = append(v.Records, r)
		out[id] = v
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}

	// A message is saved after its request completes. Only messages before the
	// first recorded request need an estimate when a thread spans both formats.
	values := make([]string, 0, len(ids))
	args = args[:0]
	for _, id := range ids {
		v := out[id]
		var before int64
		if len(v.Records) > 0 {
			before = -1
			for _, r := range v.Records {
				if !r.Created.IsZero() && (before < 0 || r.Created.UnixNano() < before) {
					before = r.Created.UnixNano()
				}
			}
		}
		values = append(values, "(?,?)")
		args = append(args, id, before)
	}
	query := `WITH selected(id,before) AS (VALUES ` + strings.Join(values, ",") + `)
		SELECT m.conversation_id,m.role,count(*),sum(length(m.text)),sum(length(CAST(m.text AS BLOB))),
		sum(length(m.reasoning)),sum(length(CAST(m.reasoning AS BLOB)))
		FROM messages m JOIN selected s ON s.id=m.conversation_id
		WHERE s.before>=0 AND (s.before=0 OR m.created<s.before) GROUP BY m.conversation_id,m.role`
	rows, err = s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, count, chars, bytes, thoughtChars, thoughtBytes int64
		var role string
		if err = rows.Scan(&id, &role, &count, &chars, &bytes, &thoughtChars, &thoughtBytes); err != nil {
			return nil, err
		}
		v := out[id]
		n := estimatedTextTokens(chars, bytes) + int(count)*4
		if role == string(llm.RoleAssistant) {
			v.Estimated.OutputTokens += n + estimatedTextTokens(thoughtChars, thoughtBytes)
		} else {
			v.Estimated.InputTokens += n
		}
		out[id] = v
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("history usage: %w", err)
	}
	return out, nil
}

// Approximate the same character weighting as contextmgr.Tokens using SQLite
// character and byte counts. Most non-ASCII text uses three UTF-8 bytes.
func estimatedTextTokens(chars, bytes int64) int {
	return int((chars + 2*max(bytes-chars, 0) + 2) / 3)
}
