//go:build js

package store

import (
	"database/sql"
	"fmt"
)

// Open opens the assistant's database on the relay that serves the page. A
// page has no sqlite file, so the browser build's driver (driver_web.go) sends
// every statement to the relay's copy, which runs this package's real store.
// The path is kept for the caller's bookkeeping and is not used here.
func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", "web:"+path)
	if err != nil {
		return nil, fmt.Errorf("ai store: open: %w", err)
	}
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
