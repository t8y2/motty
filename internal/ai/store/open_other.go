//go:build !js

package store

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"path/filepath"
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
	var journalMode string
	if err := db.QueryRowContext(ctx, `PRAGMA journal_mode`).Scan(&journalMode); err != nil {
		return err
	}
	// Avoid taking a write lock when the store already uses the rollback journal.
	if !strings.EqualFold(journalMode, "delete") {
		if _, err := db.ExecContext(ctx, `PRAGMA journal_mode=DELETE`); err != nil {
			return err
		}
	}
	return nil
}

func open(path string, migrate bool) (*Store, error) {
	if path == "" || strings.ContainsAny(path, "?#") {
		return nil, fmt.Errorf("%w: bad database path", ErrInvalid)
	}
	prepare := sqlitefile.Prepare
	if !migrate {
		prepare = sqlitefile.CheckWritable
	}
	if err := prepare(path); err != nil {
		return nil, fmt.Errorf("ai store: prepare database: %w", err)
	}
	const pragmas = "_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=secure_delete(1)"
	dsn := path + "?" + pragmas
	if !migrate {
		uri := url.URL{Scheme: "file", OmitHost: true, Path: filepath.ToSlash(path), RawQuery: "mode=rw&" + pragmas}
		dsn = uri.String()
	}
	db, err := sql.Open(sqliteDriverName, dsn)
	if err != nil {
		return nil, fmt.Errorf("ai store: open: %w", err)
	}
	// One connection serialises access; sqlite gives no parallel writers
	// anyway and this keeps pragmas per-connection state stable.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)

	s := &Store{db: db}
	if err := s.init(migrate); err != nil {
		db.Close()
		if sqlitefile.IsCorrupt(err) {
			return nil, ErrCorrupt
		}
		return nil, err
	}
	return s, nil
}

// openReadOnly opens an existing store without creating or migrating it.
func openReadOnly(path string) (*Store, error) {
	if path == "" || strings.ContainsAny(path, "?#") {
		return nil, fmt.Errorf("%w: bad database path", ErrInvalid)
	}
	uri := url.URL{Scheme: "file", OmitHost: true, Path: filepath.ToSlash(path), RawQuery: "mode=ro&_pragma=busy_timeout(5000)"}
	db, err := sql.Open(sqliteDriverName, uri.String())
	if err != nil {
		return nil, fmt.Errorf("ai store: open read-only: %w", err)
	}
	db.SetMaxOpenConns(1)
	return &Store{db: db}, nil
}
