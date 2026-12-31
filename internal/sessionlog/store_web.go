//go:build js && wasm

package sessionlog

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// The browser build has no SQLite driver and no writable file, so its Store
// forwards every call to the relay, which runs the real store. Reads happen on
// the goroutines the session-log page already uses, so the window keeps
// painting while the relay answers.

// SetWebTransport installs the browser's way of reaching the relay: operation
// names the call, request is one of the Remote* payloads, and the result is the
// JSON response (nil when the call has none).
func SetWebTransport(post func(operation string, request any) ([]byte, error)) {
	webTransport = post
}

var webTransport func(operation string, request any) ([]byte, error)

// Store is the browser's handle on the relay's journal. The path names the
// desktop file the same call would open; over the wire it identifies nothing.
type Store struct {
	path string
}

func Open(path string) (*Store, error) {
	if path == "" {
		return nil, errors.New("sessionlog: bad database path")
	}
	return &Store{path: path}, nil
}

func OpenWithClock(path string, _ func() time.Time) (*Store, error) { return Open(path) }

func (s *Store) Close() error { return nil }

// call sends one request and decodes its response into response, when it has
// one.
func (s *Store) call(operation string, request any, response any) error {
	if webTransport == nil {
		return ErrUnavailable
	}
	body, err := webTransport(operation, request)
	if err != nil {
		return err
	}
	if response == nil || len(body) == 0 {
		return nil
	}
	if err := json.Unmarshal(body, response); err != nil {
		return fmt.Errorf("sessionlog: %w: %v", ErrUnavailable, err)
	}
	return nil
}

func (s *Store) Start(record Record) error {
	return s.call("start", RemoteStart{Record: record}, nil)
}

func (s *Store) AppendEvent(event Event) error {
	return s.call("event", RemoteEvent{Event: event}, nil)
}

func (s *Store) Finish(id string, status Status, endedAt time.Time, reason Reason) error {
	return s.call("finish", RemoteFinish{ID: id, Status: status, EndedAt: endedAt, Reason: reason}, nil)
}

func (s *Store) Recover(runID string, at time.Time) error {
	return s.call("recover", RemoteRecover{RunID: runID, At: at}, nil)
}

func (s *Store) List(query Query) (Page, error) {
	var page Page
	err := s.call("list", RemoteList{Query: query}, &page)
	return page, err
}

func (s *Store) Events(id string) ([]Event, error) {
	var response RemoteEvents
	err := s.call("events", RemoteEventsRequest{ID: id}, &response)
	return response.Events, err
}

func (s *Store) SetFavorite(id string, on bool) error {
	return s.call("favorite", RemoteFavorite{ID: id, On: on}, nil)
}

func (s *Store) Reconcile(Query, []string) (ReconcileResult, error) {
	return ReconcileResult{}, ErrUnavailable
}

func (s *Store) Delete(id string) error {
	return s.call("delete", RemoteDelete{ID: id}, nil)
}

func (s *Store) Clear(includeFavorites bool) error {
	return s.call("clear", RemoteClear{IncludeFavorites: includeFavorites}, nil)
}

func (s *Store) Stats() (Stats, error) {
	var stats Stats
	err := s.call("stats", struct{}{}, &stats)
	return stats, err
}

func (s *Store) PreviewClear(includeFavorites bool) (ClearSelection, error) {
	var selection ClearSelection
	err := s.call("preview-clear", RemoteClear{IncludeFavorites: includeFavorites}, &selection)
	return selection, err
}

func (s *Store) DeleteSelection(ids []string, includeFavorites bool) error {
	return s.call("delete-selection", RemoteDeleteSelection{IDs: ids, IncludeFavorites: includeFavorites}, nil)
}
