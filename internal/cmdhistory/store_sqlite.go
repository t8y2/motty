//go:build !js

package cmdhistory

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ErrTooNew means the file was written by a newer version of the application.
var ErrTooNew = errors.New("command history: database is newer than this build")

const schemaVersion = 2

// Store keeps the history in a SQLite file of its own, apart from the settings
// and the vault: it is never part of a backup or a sync, and it can be deleted
// without losing anything else. The file is private to the user (0600 inside a
// 0700 directory) and deleted rows are overwritten, not just unlinked.
type Store struct {
	db *sql.DB
}

// Open opens or creates the history at path.
func Open(path string) (*Store, error) {
	if path == "" || strings.ContainsAny(path, "?#") {
		return nil, errors.New("command history: bad database path")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("command history: %w", err)
	}
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("command history: %w", err)
	}
	file.Close()
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(DELETE)&_pragma=secure_delete(1)")
	if err != nil {
		return nil, fmt.Errorf("command history: %w", err)
	}
	db.SetMaxOpenConns(1)
	store := &Store{db: db}
	if err := store.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return store, nil
}

func (s *Store) migrate() error {
	var version int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return fmt.Errorf("command history: %w", err)
	}
	if version > schemaVersion {
		return ErrTooNew
	}
	if version == schemaVersion {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("command history: %w", err)
	}
	defer tx.Rollback()
	if err := tx.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return fmt.Errorf("command history: %w", err)
	}
	if version > schemaVersion {
		return ErrTooNew
	}
	if version == schemaVersion {
		return tx.Commit()
	}
	if version < 1 {
		if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS commands (
			id      INTEGER PRIMARY KEY AUTOINCREMENT,
			host    TEXT NOT NULL,
			command TEXT NOT NULL,
			used    INTEGER NOT NULL,
			count   INTEGER NOT NULL,
			UNIQUE (host, command)
		);
		CREATE INDEX IF NOT EXISTS commands_used ON commands (host, used DESC)`); err != nil {
			return fmt.Errorf("command history: %w", err)
		}
		version = 1
	}
	if version < 2 {
		if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS executions (
			id      TEXT PRIMARY KEY,
			host    TEXT NOT NULL,
			command TEXT NOT NULL,
			at      INTEGER NOT NULL
		);
		CREATE INDEX IF NOT EXISTS executions_host_at ON executions (host, at DESC);
		CREATE INDEX IF NOT EXISTS executions_at ON executions (at DESC)`); err != nil {
			return fmt.Errorf("command history: %w", err)
		}
		// The id comes from the command row, and a command that already has a run
		// from an earlier partial backfill is skipped, so a retry cannot copy it.
		if _, err := tx.Exec(`INSERT OR IGNORE INTO executions (id, host, command, at)
			SELECT 'legacy-' || c.id, c.host, c.command, c.used * 1000000 FROM commands c
			WHERE NOT EXISTS (SELECT 1 FROM executions e WHERE e.host = c.host AND e.command = c.command)`); err != nil {
			return fmt.Errorf("command history: %w", err)
		}
		version = 2
	}
	if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, version)); err != nil {
		return fmt.Errorf("command history: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("command history: %w", err)
	}
	return nil
}

// Close closes the file.
func (s *Store) Close() error { return s.db.Close() }

// Record notes that a command was used on a host.
func (s *Store) Record(host, command string, now time.Time) error {
	if host == "" || command == "" {
		return errors.New("command history: host and command are required")
	}
	return s.recordBatch([]queuedRecord{{host: host, command: command, used: now}})
}

// RecordExecution records one run of a command and counts it in the command
// list as well.
func (s *Store) RecordExecution(execution Execution) error {
	if execution.Host == "" || execution.Command == "" || execution.ID == "" || execution.At.IsZero() {
		return errors.New("command history: host, command, id and time are required")
	}
	record := queuedRecord{host: execution.Host, command: execution.Command, used: execution.At, execution: &execution}
	return s.recordBatch([]queuedRecord{record})
}

// recordBatch records several commands in one transaction and trims each
// touched host once. Queue uses it to merge a burst of Enters.
func (s *Store) recordBatch(batch []queuedRecord) error {
	if len(batch) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	hosts := make(map[string]struct{}, len(batch))
	for _, record := range batch {
		if _, err := tx.Exec(`INSERT INTO commands (host, command, used, count) VALUES (?, ?, ?, 1)
			ON CONFLICT (host, command) DO UPDATE SET used = excluded.used, count = count + 1`,
			record.host, record.command, record.used.UnixMilli()); err != nil {
			return err
		}
		if record.execution != nil {
			if _, err := tx.Exec(`INSERT OR IGNORE INTO executions (id, host, command, at) VALUES (?, ?, ?, ?)`,
				record.execution.ID, record.host, record.command, record.execution.At.UnixNano()); err != nil {
				return err
			}
		}
		hosts[record.host] = struct{}{}
	}
	for host := range hosts {
		if _, err := tx.Exec(`DELETE FROM commands WHERE host = ? AND id IN
			(SELECT id FROM commands WHERE host = ? ORDER BY used DESC, id DESC LIMIT -1 OFFSET ?)`,
			host, host, MaxPerHost); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM executions WHERE host = ? AND id IN
			(SELECT id FROM executions WHERE host = ? ORDER BY at DESC, id DESC LIMIT -1 OFFSET ?)`,
			host, host, MaxExecutionsPerHost); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// List returns the commands of one host, or of every host when host is empty
// (a command typed on several hosts is one entry, with their counts added).
// Newest first.
func (s *Store) List(host string) ([]Entry, error) {
	var rows *sql.Rows
	var err error
	if host == "" {
		rows, err = s.db.Query(`SELECT command, MAX(used), SUM(count) FROM commands GROUP BY command ORDER BY MAX(used) DESC LIMIT ?`, maxList)
	} else {
		rows, err = s.db.Query(`SELECT command, used, count FROM commands WHERE host = ? ORDER BY used DESC, id DESC LIMIT ?`, host, maxList)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var entries []Entry
	for rows.Next() {
		var entry Entry
		var millis int64
		if err := rows.Scan(&entry.Command, &millis, &entry.Count); err != nil {
			return nil, err
		}
		entry.Used = time.UnixMilli(millis)
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}

// Executions returns the individual runs of one host, or of every host when
// host is empty, newest first.
func (s *Store) Executions(host string) ([]Execution, error) {
	var rows *sql.Rows
	var err error
	if host == "" {
		rows, err = s.db.Query(`SELECT id, host, command, at FROM executions ORDER BY at DESC, rowid DESC LIMIT ?`, maxList)
	} else {
		rows, err = s.db.Query(`SELECT id, host, command, at FROM executions WHERE host = ? ORDER BY at DESC, rowid DESC LIMIT ?`, host, maxList)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var executions []Execution
	for rows.Next() {
		var execution Execution
		var nanos int64
		if err := rows.Scan(&execution.ID, &execution.Host, &execution.Command, &nanos); err != nil {
			return nil, err
		}
		execution.At = time.Unix(0, nanos)
		executions = append(executions, execution)
	}
	return executions, rows.Err()
}

// Delete forgets a command on one host, or on every host when host is empty.
func (s *Store) Delete(host, command string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if host == "" {
		if _, err := tx.Exec(`DELETE FROM commands WHERE command = ?`, command); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM executions WHERE command = ?`, command); err != nil {
			return err
		}
	} else {
		if _, err := tx.Exec(`DELETE FROM commands WHERE host = ? AND command = ?`, host, command); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM executions WHERE host = ? AND command = ?`, host, command); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Clear forgets everything, and shrinks the file so the text is gone from it.
func (s *Store) Clear() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM commands; DELETE FROM executions`); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	_, err = s.db.Exec(`VACUUM`)
	return err
}

// ForgetHost forgets everything typed on one host.
func (s *Store) ForgetHost(host string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM commands WHERE host = ?; DELETE FROM executions WHERE host = ?`, host, host); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	_, err = s.db.Exec(`VACUUM`)
	return err
}

// Len is how many commands are kept in all.
func (s *Store) Len() (int, error) {
	var count int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM commands`).Scan(&count)
	return count, err
}

// All returns every host's entries, newest first within each host. The browser
// build's snapshot is taken from it.
func (s *Store) All() (map[string][]Entry, error) {
	rows, err := s.db.Query(`SELECT host, command, used, count FROM (
		SELECT host, command, used, count,
			ROW_NUMBER() OVER (PARTITION BY host ORDER BY used DESC, id DESC) AS rn
		FROM commands
	) WHERE rn <= ? ORDER BY host, used DESC, rn`, maxList)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := map[string][]Entry{}
	for rows.Next() {
		var host string
		var entry Entry
		var millis int64
		if err := rows.Scan(&host, &entry.Command, &millis, &entry.Count); err != nil {
			return nil, err
		}
		entry.Used = time.UnixMilli(millis)
		all[host] = append(all[host], entry)
	}
	return all, rows.Err()
}

// AllExecutions returns every host's runs, newest first within each host.
func (s *Store) AllExecutions() (map[string][]Execution, error) {
	rows, err := s.db.Query(`SELECT id, host, command, at FROM (
		SELECT id, host, command, at,
			ROW_NUMBER() OVER (PARTITION BY host ORDER BY at DESC, rowid DESC) AS rn
		FROM executions
	) WHERE rn <= ? ORDER BY host, at DESC, rn`, maxList)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := map[string][]Execution{}
	for rows.Next() {
		var execution Execution
		var nanos int64
		if err := rows.Scan(&execution.ID, &execution.Host, &execution.Command, &nanos); err != nil {
			return nil, err
		}
		execution.At = time.Unix(0, nanos)
		all[execution.Host] = append(all[execution.Host], execution)
	}
	return all, rows.Err()
}
