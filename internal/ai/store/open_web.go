//go:build js

package store

import (
	"context"
	"database/sql"
	"fmt"
)

// checkDatabase does nothing in the browser. The page has no database file to
// scan: the relay opened and checked its copy with Open when it started, and
// every statement here is a synchronous request on the page's main thread, so
// a full `PRAGMA quick_check` would freeze the page until the relay finished
// reading the whole file.
func checkDatabase(context.Context, *sql.DB) error { return nil }

// open opens the assistant's database on the relay that serves the page. A
// page has no sqlite file, so the browser build's driver (driver_web.go) sends
// every statement to the relay's copy, which runs this package's real store.
// The path is kept for the caller's bookkeeping and is not used here.
func open(path string, migrate bool) (*Store, error) {
	db, err := sql.Open("sqlite", "web:"+path)
	if err != nil {
		return nil, fmt.Errorf("ai store: open: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)
	s := &Store{db: db}
	if err := s.init(migrate); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// openReadOnly opens a query-only handle through the browser's relay.
func openReadOnly(path string) (*Store, error) {
	db, err := sql.Open("sqlite", "web:"+path)
	if err != nil {
		return nil, fmt.Errorf("ai store: open read-only: %w", err)
	}
	db.SetMaxOpenConns(1)
	return &Store{db: db}, nil
}
