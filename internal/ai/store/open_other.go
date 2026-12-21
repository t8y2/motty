//go:build !js

package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"motty/internal/sqlitefile"
)

// checkDatabase scans the database for corruption before it is used. The local
// store owns its file, so it checks it on every open.
func checkDatabase(ctx context.Context, db *sql.DB) error {
	var result string
	if err := db.QueryRowContext(ctx, `PRAGMA quick_check(1)`).Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return ErrCorrupt
	}
	_, err := db.ExecContext(ctx, `PRAGMA journal_mode=DELETE`)
	return err
}

// Open opens or creates the store at path, migrating it forward.
func Open(path string) (*Store, error) {
	if path == "" || strings.ContainsAny(path, "?#") {
		return nil, fmt.Errorf("%w: bad database path", ErrInvalid)
	}
	if err := sqlitefile.Prepare(path); err != nil {
		return nil, fmt.Errorf("ai store: prepare database: %w", err)
	}
	dsn := path + "?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=secure_delete(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("ai store: open: %w", err)
	}
	// One connection serialises access; sqlite gives no parallel writers
	// anyway and this keeps pragmas per-connection state stable.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)

	s := &Store{db: db}
	if err := s.init(); err != nil {
		db.Close()
		if sqlitefile.IsCorrupt(err) {
			return nil, ErrCorrupt
		}
		return nil, err
	}
	return s, nil
}
