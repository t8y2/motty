//go:build !js

package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const sqliteMagic = "SQLite format 3\x00"

// checkDatabase scans the database for corruption before it is used. The local
// store owns its file, so it checks it on every open.
func checkDatabase(ctx context.Context, db *sql.DB) error {
	var result string
	if err := db.QueryRowContext(ctx, `PRAGMA quick_check(1)`).Scan(&result); err != nil || result != "ok" {
		return ErrCorrupt
	}
	return nil
}

// Open opens or creates the store at path, migrating it forward.
func Open(path string) (*Store, error) {
	if path == "" || strings.ContainsAny(path, "?#") {
		return nil, fmt.Errorf("%w: bad database path", ErrInvalid)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("ai store: create directory: %w", err)
	}
	if err := checkHeader(path); err != nil {
		return nil, err
	}
	// Ensure the file exists with 0600 before sqlite creates it.
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("ai store: open file: %w", err)
	}
	f.Close()

	dsn := path + "?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=journal_mode(DELETE)&_pragma=secure_delete(1)"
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
		return nil, err
	}
	return s, nil
}

// checkHeader inspects the raw file header without modifying the file.
func checkHeader(path string) error {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("ai store: open file: %w", err)
	}
	defer f.Close()
	hdr := make([]byte, 100)
	n, err := io.ReadFull(f, hdr)
	if n == 0 {
		return nil // empty file: a fresh database
	}
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return fmt.Errorf("ai store: read header: %w", err)
	}
	if n < len(hdr) || !bytes.HasPrefix(hdr, []byte(sqliteMagic)) {
		return ErrCorrupt
	}
	if v := binary.BigEndian.Uint32(hdr[60:64]); v > schemaVersion {
		return ErrTooNew
	}
	return nil
}
