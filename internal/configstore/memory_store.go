package configstore

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"
)

// memoryStore is the browser target's store: a page has no SQLite driver and no
// writable filesystem, so it keeps the records and device-local values in
// memory for the life of the page. It implements the same contract as the
// SQLite store; its state is lost when the page reloads.
type memoryStore struct {
	mu      sync.Mutex
	format  int
	now     func() time.Time
	device  string
	clock   clock
	records map[Key]Record
	locals  map[string][]byte
	version int64
	// localsDirty reports that a commit touched the device-local values, which
	// the browser build persists separately from the shared records.
	localsDirty bool
}

// WebSync is the relay that owns a browser store's database. The page keeps
// only a read-through cache: reads that must see the authority and every change
// to records, their clock or tombstones go through the relay, which assigns the
// stamps. The browser build installs it with SetWebSync.
type WebSync interface {
	// Load returns every record, tombstones included.
	Load() ([]Record, WebGrants, error)
	// Commit applies the shared-record part of a change and returns the records
	// after it.
	Commit(change ChangeDocument) (written int, records []Record, err error)
	// Restore is a commit guarded by a recovery copy on the relay.
	Restore(change ChangeDocument) (written int, records []Record, err error)
	// Merge takes records received from another device and returns the result
	// and the records after the merge.
	Merge(received []Record) (result MergeResult, records []Record, err error)
	// Observe moves the relay's clock past stamps received from another device.
	Observe(stamps []Stamp) error
	// Prune forgets tombstones older than keep.
	Prune(keep time.Duration) (pruned int, err error)
	// NextStamp issues a stamp later than every one the relay issued or saw.
	NextStamp() (Stamp, error)
}

// openMemoryStore, readOnlyMemory and readLocalMemory are set by the browser
// build, which has no SQLite driver. They are nil elsewhere. memoryRelay is the
// relay behind a browser store's shared records and clock; memoryLocalsChanged
// persists the device-local values, which belong to this browser and are never
// sent to the relay.
var (
	openMemoryStore     func(path string, format int) (*Store, error)
	readOnlyMemory      func(path string, format int) ([]Entry, map[string][]byte, error)
	readLocalMemory     func(path string, format int, key string) ([]byte, error)
	memoryRelay         WebSync
	memoryLocalsChanged func(*Store)
)

// takeLocalsDirty reports and clears whether the last commit touched the
// device-local values.
func (m *memoryStore) takeLocalsDirty() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	dirty := m.localsDirty
	m.localsDirty = false
	return dirty
}

func newMemoryStore(format int) (*memoryStore, error) {
	raw := make([]byte, deviceDigits/2)
	if _, err := rand.Read(raw); err != nil {
		return nil, fmt.Errorf("config store: %w", err)
	}
	return &memoryStore{
		format:  format,
		now:     time.Now,
		device:  hex.EncodeToString(raw),
		clock:   clock{device: hex.EncodeToString(raw)},
		records: map[Key]Record{},
		locals:  map[string][]byte{},
	}, nil
}

// stamp issues the next stamp, later than every one this store issued or saw.
func (m *memoryStore) stamp() Stamp {
	m.clock.device = m.device
	return m.clock.next(m.now())
}

func (m *memoryStore) snapshotJSON() ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	records := m.sortedRecordsLocked()
	local := make(map[string][]byte, len(m.locals))
	for key, value := range m.locals {
		local[key] = append([]byte(nil), value...)
	}
	return json.Marshal(struct {
		Format  int               `json:"format"`
		Records []Record          `json:"records"`
		Local   map[string][]byte `json:"local"`
	}{Format: m.format, Records: records, Local: local})
}

func (m *memoryStore) sortedRecordsLocked() []Record {
	records := make([]Record, 0, len(m.records))
	for _, record := range m.records {
		record.Payload = append(json.RawMessage(nil), record.Payload...)
		records = append(records, record)
	}
	sort.Slice(records, func(i, j int) bool {
		if records[i].Kind != records[j].Kind {
			return records[i].Kind < records[j].Kind
		}
		return records[i].ID < records[j].ID
	})
	return records
}

func (m *memoryStore) load() ([]Entry, map[string][]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entries := make([]Entry, 0, len(m.records))
	for _, record := range m.records {
		if record.Deleted {
			continue
		}
		entries = append(entries, Entry{Kind: record.Kind, ID: record.ID, Payload: append([]byte(nil), record.Payload...)})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Kind != entries[j].Kind {
			return entries[i].Kind < entries[j].Kind
		}
		return entries[i].ID < entries[j].ID
	})
	local := make(map[string][]byte, len(m.locals))
	for key, value := range m.locals {
		local[key] = append([]byte(nil), value...)
	}
	return entries, local, nil
}

func (m *memoryStore) recordsCopy() []Record {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sortedRecordsLocked()
}

// replaceRecords installs the authoritative records the relay returned after a
// commit, so the page's read-through cache carries the relay's stamps and
// tombstones rather than the page's own guesses.
func (m *memoryStore) replaceRecords(records []Record) {
	m.mu.Lock()
	defer m.mu.Unlock()
	next := make(map[Key]Record, len(records))
	for _, record := range records {
		if record.Deleted {
			record.Payload = nil
		}
		if record.Stamp.valid() {
			m.clock.observe(record.Stamp)
		}
		next[Key{record.Kind, record.ID}] = Record{
			Kind: record.Kind, ID: record.ID, Stamp: record.Stamp, Deleted: record.Deleted,
			Payload: append([]byte(nil), record.Payload...),
		}
	}
	m.records = next
	m.version++
}

// commit applies the device-local part of change in memory. Shared records
// never go through here in the browser build: Store.Commit sends them to the
// relay first (see commitMemory).
func (m *memoryStore) commit(change Change) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, entry := range change.Put {
		if !validName(entry.Kind) || !validName(entry.ID) {
			return 0, errors.New("config store: a record needs a kind and an id")
		}
		if len(entry.Payload) > MaxPayload {
			return 0, fmt.Errorf("config store: %s %s is too large", entry.Kind, entry.ID)
		}
		if !json.Valid(entry.Payload) {
			return 0, fmt.Errorf("config store: %s %s has no JSON payload", entry.Kind, entry.ID)
		}
	}
	for key, expected := range change.Expected {
		record, found := m.records[key]
		var payload []byte
		if found && !record.Deleted {
			payload = record.Payload
		}
		if !sameJSON(payload, expected) {
			return 0, fmt.Errorf("%s %s: %w", key.Kind, key.ID, ErrConflict)
		}
	}
	for kind, expected := range change.ExpectedKinds {
		live := map[string][]byte{}
		for key, record := range m.records {
			if key.Kind == kind && !record.Deleted {
				live[key.ID] = record.Payload
			}
		}
		if len(live) != len(expected) {
			return 0, fmt.Errorf("%s: %w", kind, ErrConflict)
		}
		for _, entry := range expected {
			if entry.Kind != kind || !sameJSON(live[entry.ID], entry.Payload) {
				return 0, fmt.Errorf("%s %s: %w", entry.Kind, entry.ID, ErrConflict)
			}
		}
	}
	for key, expected := range change.ExpectedLocal {
		if !sameJSON(m.locals[key], expected) {
			return 0, fmt.Errorf("%s: %w", key, ErrConflict)
		}
	}

	written := 0
	now := m.now()
	for _, entry := range change.Put {
		key := Key{Kind: entry.Kind, ID: entry.ID}
		if record, found := m.records[key]; found && !record.Deleted && bytes.Equal(record.Payload, entry.Payload) && !change.Restamp {
			continue
		}
		m.records[key] = Record{Kind: entry.Kind, ID: entry.ID, Stamp: m.clock.next(now), Payload: entry.Payload}
		written++
	}
	for _, key := range change.Delete {
		record, found := m.records[key]
		if !found && !change.Restamp || found && record.Deleted && !change.Restamp {
			continue
		}
		m.records[key] = Record{Kind: key.Kind, ID: key.ID, Stamp: m.clock.next(now), Deleted: true}
		written++
	}
	for _, patched := range change.Patch {
		record, found := m.records[patched.Key]
		var current []byte
		if found && !record.Deleted {
			current = record.Payload
		}
		value, err := patched.JSONChange.Apply(current)
		if err != nil {
			return 0, err
		}
		m.records[patched.Key] = Record{Kind: patched.Kind, ID: patched.ID, Stamp: m.clock.next(now), Payload: value}
		written++
	}
	for key, value := range change.Local {
		if !validName(key) {
			return 0, errors.New("config store: a local value needs a name")
		}
		m.localsDirty = true
		if len(value) == 0 {
			delete(m.locals, key)
		} else {
			m.locals[key] = append([]byte(nil), value...)
		}
	}
	for key, patch := range change.LocalPatch {
		if !validName(key) || !json.Valid(patch.Before) || !json.Valid(patch.After) {
			return 0, errors.New("config store: invalid local patch")
		}
		m.localsDirty = true
		current := m.locals[key]
		if current == nil {
			current = []byte("{}")
		}
		value, err := patchJSON(current, patch.Before, patch.After)
		if err != nil {
			return 0, fmt.Errorf("%s: %w", key, err)
		}
		if merge := change.MergeLocal[key]; merge != nil {
			value, err = merge(current, value)
			if err != nil {
				return 0, fmt.Errorf("config store: merge %s: %w", key, err)
			}
		}
		m.locals[key] = value
	}
	if written > 0 {
		m.version++
	}
	return written, nil
}

func (m *memoryStore) newer(received []Record) []Record {
	have := make(map[Key]Stamp, len(received))
	for _, record := range received {
		key := Key{record.Kind, record.ID}
		if have[key] < record.Stamp {
			have[key] = record.Stamp
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var missing []Record
	for key, record := range m.records {
		if have[key] < record.Stamp {
			record.Payload = append(json.RawMessage(nil), record.Payload...)
			missing = append(missing, record)
		}
	}
	return missing
}

func (m *memoryStore) prune(keep time.Duration) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	cutoff := CutoffStamp(m.now().Add(-keep))
	removed := 0
	for key, record := range m.records {
		if record.Deleted && record.Stamp < cutoff {
			delete(m.records, key)
			removed++
		}
	}
	if removed > 0 {
		m.version++
	}
	return removed
}

func (m *memoryStore) observe(stamps ...Stamp) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, stamp := range stamps {
		if stamp.valid() && !stamp.Time().After(m.now().Add(MaxFuture)) {
			m.clock.observe(stamp)
		}
	}
}

// commitMemory commits a change on the browser's store. Shared records go to
// the relay synchronously: the relay's SQLite database is the authority and
// assigns the stamps; the page's memory holds only a read-through cache of
// those records. Device-local values stay on this page.
func (s *Store) commitMemory(change Change, restore bool) (int, error) {
	document, touched := RecordsOnly(change)
	written := 0
	grants, err := s.mem.grantsChange(change)
	if err != nil {
		return 0, err
	}
	document.Grants = grants
	if touched || restore || grants != nil {
		if memoryRelay == nil {
			return 0, errors.New("config store: no relay is connected")
		}
		apply := memoryRelay.Commit
		if restore {
			apply = memoryRelay.Restore
		}
		remoteWritten, records, err := apply(document)
		if err != nil {
			return 0, err
		}
		s.mem.replaceRecords(records)
		written = remoteWritten
	}
	local := Change{
		Writer:        change.Writer,
		Local:         change.Local,
		LocalPatch:    change.LocalPatch,
		ExpectedLocal: change.ExpectedLocal,
		MergeLocal:    change.MergeLocal,
	}
	if len(local.Local) > 0 || len(local.LocalPatch) > 0 || len(local.ExpectedLocal) > 0 {
		if n, err := s.mem.commit(local); err != nil {
			return written, err
		} else {
			written += n
		}
	}
	if memoryLocalsChanged != nil && s.mem.takeLocalsDirty() {
		memoryLocalsChanged(s)
	}
	return written, nil
}
