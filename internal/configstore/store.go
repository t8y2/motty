// Package configstore keeps the application's configuration in one SQLite file
// as records that can be merged between devices.
//
// A record is a kind and an id naming one thing (a host, a snippet, one
// setting), a payload the application owns, and a Stamp saying when this
// version of it was written. A record that was deleted stays as a tombstone for
// a while, so the deletion can reach the other devices. Two devices that hold
// different versions of a record agree on the one with the later stamp, which
// makes merging order-independent: any devices that exchange all their records
// end up with the same ones.
//
// The store knows nothing about what the payloads mean. It also keeps a small
// table of values that belong to this device and are never merged.
//
// Like the other SQLite files of the application it is private to the user (0600
// inside a 0700 directory), uses the rollback journal instead of WAL so no side
// files appear, and overwrites deleted rows.
package configstore

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"motty/internal/sqlitefile"
)

var (
	// ErrCorrupt means the file is not a usable database of this store.
	ErrCorrupt = errors.New("config store: database is corrupt or not a config database")
	// ErrBusy means another process holds the store; a later read may succeed.
	ErrBusy = errors.New("database is busy")
	// ErrTooNew means the file was written by a newer build. The error returned
	// is a *TooNewError, which says which versions.
	ErrTooNew = errors.New("config store: database is newer than this build")
)

// TooNewError is what Open returns for a file written by a newer build.
type TooNewError struct {
	// Found is the version in the file and Supported the one this build reads,
	// as text.
	Found, Supported string
}

func (err *TooNewError) Error() string {
	return fmt.Sprintf("%s (file %s, this build reads %s)", ErrTooNew.Error(), err.Found, err.Supported)
}

func (err *TooNewError) Is(target error) bool { return target == ErrTooNew }

// MaxPayload bounds one record's payload, written or received.
const MaxPayload = 1 << 20

const schemaVersion = 1

var migrations = [schemaVersion]string{
	`CREATE TABLE records (
		kind    TEXT NOT NULL,
		id      TEXT NOT NULL,
		stamp   TEXT NOT NULL,
		deleted INTEGER NOT NULL DEFAULT 0,
		payload BLOB,
		PRIMARY KEY (kind, id)
	) WITHOUT ROWID;
	CREATE TABLE local (
		key   TEXT PRIMARY KEY,
		value BLOB NOT NULL
	) WITHOUT ROWID;
	CREATE TABLE meta (
		key   TEXT PRIMARY KEY,
		value TEXT NOT NULL
	) WITHOUT ROWID;`,
}

// Key names one record.
type Key struct{ Kind, ID string }

// Entry is the live version of a record.
type Entry struct {
	Kind, ID string
	Payload  []byte
}

// Record is a record as it travels between devices: live, or a tombstone.
type Record struct {
	Kind    string          `json:"kind"`
	ID      string          `json:"id"`
	Stamp   Stamp           `json:"stamp"`
	Deleted bool            `json:"deleted,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// Change is what the application wants stored: records that now exist, records
// that no longer do, and values of this device. Only differences are written.
type Change struct {
	// Writer identifies the program making the edit, for diagnosis only.
	Writer string
	// Restamp writes every Put and Delete again even when its content equals
	// what is stored, so a restored snapshot becomes newer than every version
	// seen from other computers.
	Restamp bool
	Put     []Entry
	Delete  []Key
	Patch   []PatchEntry
	// Expected guards replacements and deletions against concurrent edits.
	// A nil payload requires that the record is absent or deleted.
	Expected map[Key][]byte
	// ExpectedKinds guards the complete live membership and payloads of a kind,
	// including records inserted after a caller checked an empty collection.
	ExpectedKinds map[string][]Entry
	// Local sets values of this device; an empty value removes the key.
	Local      map[string][]byte
	LocalPatch map[string]JSONChange
	// ExpectedLocal guards an explicit replacement, such as recovery of a
	// malformed workspace, without disabling protection for other local keys.
	ExpectedLocal map[string][]byte
	// MergeLocal merges a patched local value inside the transaction.
	// Callbacks must not call the Store. An error aborts the commit.
	MergeLocal map[string]func(current, next []byte) ([]byte, error)
}

// Store is the open database. It is safe for concurrent use.
type Store struct {
	db     *sql.DB
	path   string
	mem    *memoryStore
	format int
	now    func() time.Time

	// mu guards the clock, which every write advances.
	mu    sync.Mutex
	clock clock

	// shared is the registry key of a store from OpenShared, with the number of
	// holders; both are guarded by registry.mu.
	shared  string
	holders int
}

// registry holds the stores opened with OpenShared.
var registry struct {
	mu     sync.Mutex
	stores map[string]*Store
}

// OpenShared is Open, but every caller that asks for the same file gets the same
// store. Windows of one process must share it: the clock that orders their edits
// lives in the store, and two clocks over one file would issue the same stamp
// twice. Each caller closes it; the file is closed with the last.
func OpenShared(path string, format int) (*Store, error) {
	key, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("config store: %w", err)
	}
	registry.mu.Lock()
	defer registry.mu.Unlock()
	if store, ok := registry.stores[key]; ok {
		if store.format != format {
			return nil, errors.New("config store: opened with another format")
		}
		store.holders++
		return store, nil
	}
	store, err := Open(path, format)
	if err != nil {
		return nil, err
	}
	store.shared, store.holders = key, 1
	if registry.stores == nil {
		registry.stores = map[string]*Store{}
	}
	registry.stores[key] = store
	return store, nil
}

// Open opens or creates the store at path. Format is the reader/writer
// compatibility epoch; a store requiring a higher epoch is ErrTooNew.
func Open(path string, format int) (*Store, error) {
	if openMemoryStore != nil {
		return openMemoryStore(path, format)
	}
	if path == "" {
		return nil, errors.New("config store: bad database path")
	}
	if err := sqlitefile.Prepare(path); err != nil {
		return nil, fmt.Errorf("config store: prepare database: %w", err)
	}
	db, err := sql.Open("sqlite", dsnPath(path)+"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=secure_delete(1)&_txlock=immediate")
	if err != nil {
		return nil, fmt.Errorf("config store: open: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)

	store := &Store{db: db, path: path, format: format, now: time.Now}
	if err := store.init(); err != nil {
		db.Close()
		return nil, err
	}
	return store, nil
}

// dsnPath is the path as the driver wants it before the options: a plain path
// unless it holds a character the options would be mistaken for, which then goes
// in a file: URI with those characters escaped.
func dsnPath(path string) string {
	if !strings.ContainsAny(path, "?#%") {
		return path
	}
	escaped := strings.NewReplacer("%", "%25", "?", "%3f", "#", "%23").Replace(filepath.ToSlash(path))
	if !strings.HasPrefix(escaped, "/") {
		escaped = "/" + escaped // C:/dir becomes /C:/dir
	}
	return "file://" + escaped
}

// Read the schema via SQLite before changing the journal mode or migrating.
// A direct file read could drop locks held by another connection.
func readSchema(ctx context.Context, db *sql.DB) (int, error) {
	var version int
	if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return 0, openError("read schema", err)
	}
	if uint32(version) > schemaVersion {
		return 0, &TooNewError{Found: fmt.Sprintf("schema %d", uint32(version)), Supported: fmt.Sprintf("schema %d", schemaVersion)}
	}
	return version, nil
}

func openError(op string, err error) error {
	if IsCorrupt(err) {
		return ErrCorrupt
	}
	return storeError(op, err)
}

func (s *Store) init() error {
	ctx := context.Background()
	version, err := readSchema(ctx, s.db)
	if err != nil {
		return err
	}
	var result string
	if err := s.db.QueryRowContext(ctx, `PRAGMA quick_check(1)`).Scan(&result); err != nil {
		return openError("check database", err)
	}
	if result != "ok" {
		return ErrCorrupt
	}
	var journalMode string
	if err := s.db.QueryRowContext(ctx, `PRAGMA journal_mode`).Scan(&journalMode); err != nil {
		return openError("read journal mode", err)
	}
	// Setting journal_mode=DELETE takes a write lock even when the file already
	// uses the rollback journal; skip it so a concurrent reader (mcp-serve)
	// does not block startup with SQLITE_BUSY.
	if !strings.EqualFold(journalMode, "delete") {
		if _, err := s.db.ExecContext(ctx, `PRAGMA journal_mode=DELETE`); err != nil {
			return openError("set journal mode", err)
		}
	}
	for v := version; v < schemaVersion; v++ {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return storeError("migrate", err)
		}
		if _, err := tx.ExecContext(ctx, migrations[v]); err != nil {
			tx.Rollback()
			return storeError(fmt.Sprintf("migrate to v%d", v+1), err)
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", v+1)); err != nil {
			tx.Rollback()
			return storeError(fmt.Sprintf("migrate to v%d", v+1), err)
		}
		if err := tx.Commit(); err != nil {
			return storeError(fmt.Sprintf("migrate to v%d", v+1), err)
		}
	}

	device, stored, last, err := s.readInitMeta(ctx)
	if err != nil {
		return err
	}
	if err := s.checkFormat(stored); err != nil {
		return err
	}
	wantFormat := fmt.Sprint(s.format)
	if device != "" && stored == wantFormat {
		s.clock.device = device
		s.clock.load(last)
		return nil
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return storeError("init", err)
	}
	defer tx.Rollback()
	device, err = metaValue(ctx, tx, "device")
	if err != nil {
		return err
	}
	if device == "" {
		raw := make([]byte, deviceDigits/2)
		if _, err := rand.Read(raw); err != nil {
			return fmt.Errorf("config store: %w", err)
		}
		device = hex.EncodeToString(raw)
		if err := setMeta(ctx, tx, "device", device); err != nil {
			return err
		}
	}
	s.clock.device = device
	stored, err = metaValue(ctx, tx, "format")
	if err != nil {
		return err
	}
	if err := s.checkFormat(stored); err != nil {
		return err
	}
	if stored != wantFormat {
		if err := setMeta(ctx, tx, "format", wantFormat); err != nil {
			return err
		}
	}
	last, err = metaValue(ctx, tx, "clock")
	if err != nil {
		return err
	}
	s.clock.load(last)
	if err := tx.Commit(); err != nil {
		return storeError("init", err)
	}
	return nil
}

// readInitMeta reads device, format, and clock under a deferred read
// transaction so opening an already-initialized store does not upgrade to a
// writer lock while another process holds a shared read lock.
func (s *Store) readInitMeta(ctx context.Context) (device, format, clock string, err error) {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return "", "", "", storeError("init", err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `BEGIN DEFERRED`); err != nil {
		return "", "", "", storeError("init", err)
	}
	defer func() {
		_, _ = conn.ExecContext(ctx, `ROLLBACK`)
	}()
	read := func(key string) (string, error) {
		var value string
		qErr := conn.QueryRowContext(ctx, `SELECT value FROM meta WHERE key=?`, key).Scan(&value)
		if errors.Is(qErr, sql.ErrNoRows) {
			return "", nil
		}
		if qErr != nil {
			return "", storeError("read "+key, qErr)
		}
		return value, nil
	}
	if device, err = read("device"); err != nil {
		return "", "", "", err
	}
	if format, err = read("format"); err != nil {
		return "", "", "", err
	}
	if clock, err = read("clock"); err != nil {
		return "", "", "", err
	}
	return device, format, clock, nil
}

func (s *Store) checkFormat(stored string) error {
	if stored == "" {
		return nil
	}
	var found int
	if _, err := fmt.Sscanf(stored, "%d", &found); err != nil {
		return ErrCorrupt
	}
	if found > s.format {
		return &TooNewError{Found: fmt.Sprintf("format %d", found), Supported: fmt.Sprintf("format %d", s.format)}
	}
	return nil
}

func metaValue(ctx context.Context, tx *sql.Tx, key string) (string, error) {
	var value string
	err := tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key=?`, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", storeError("read "+key, err)
	}
	return value, nil
}

func setMeta(ctx context.Context, tx *sql.Tx, key, value string) error {
	if _, err := tx.ExecContext(ctx, `INSERT INTO meta(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value); err != nil {
		return storeError("write "+key, err)
	}
	return nil
}

func (s *Store) checkWritable(ctx context.Context, tx *sql.Tx) error {
	var schema int
	if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&schema); err != nil {
		return err
	}
	if schema > schemaVersion {
		return &TooNewError{Found: fmt.Sprintf("schema %d", schema), Supported: fmt.Sprintf("schema %d", schemaVersion)}
	}
	text, err := metaValue(ctx, tx, "format")
	if err != nil {
		return err
	}
	format, err := strconv.Atoi(text)
	if err != nil || format < 0 {
		return ErrCorrupt
	}
	if format > s.format {
		return &TooNewError{Found: fmt.Sprintf("format %d", format), Supported: fmt.Sprintf("format %d", s.format)}
	}
	return nil
}

func (s *Store) prepareWrite(ctx context.Context, tx *sql.Tx) error {
	if err := s.checkWritable(ctx, tx); err != nil {
		return err
	}
	text, err := metaValue(ctx, tx, "clock")
	if err != nil {
		return err
	}
	other := s.clock
	other.load(text)
	if other.wall > s.clock.wall || other.wall == s.clock.wall && other.counter > s.clock.counter {
		s.clock = other
	}
	return nil
}

// Snapshot returns a transactionally consistent SQLite image, including opaque
// records and device values. Copying an open database file directly is unsafe.
func (s *Store) Snapshot() ([]byte, error) {
	if s.mem != nil {
		return s.mem.snapshotJSON()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	name, err := s.snapshotFile("")
	if err != nil {
		return nil, err
	}
	defer os.Remove(name)
	return os.ReadFile(name)
}

// snapshotFile makes a private SQLite image. The caller holds s.mu and owns
// the temporary file on success.
func (s *Store) snapshotFile(dir string) (string, error) {
	file, err := os.CreateTemp(dir, "motty-config-snapshot-*")
	if err != nil {
		return "", err
	}
	name := file.Name()
	if err := file.Close(); err != nil {
		os.Remove(name)
		return "", err
	}
	if _, err := s.db.Exec(`VACUUM main INTO ?`, name); err != nil {
		os.Remove(name)
		return "", fmt.Errorf("config store: snapshot: %w", err)
	}
	return name, nil
}

// keepBeforeRestore runs under the same writer lock as the ensuing change.
// Finish the image before rotating anything. An earlier restore's safety
// copy may be the only remaining copy of the original configuration.
func (s *Store) keepBeforeRestore() error {
	target := s.path + ".before-restore"
	name, err := s.snapshotFile(filepath.Dir(target))
	if err != nil {
		return err
	}
	defer os.Remove(name)
	info, err := os.Lstat(target)
	if errors.Is(err, os.ErrNotExist) {
		return os.Rename(name, target)
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("config store: %s is not a regular file", target)
	}
	// Coarse file timestamps can repeat on two consecutive restores.
	base := target + "." + info.ModTime().UTC().Format("20060102T150405.000000")
	aside := base
	for i := 1; ; i++ {
		if _, err := os.Lstat(aside); errors.Is(err, os.ErrNotExist) {
			break
		} else if err != nil {
			return err
		}
		aside = base + "." + strconv.Itoa(i)
	}
	if err := os.Rename(target, aside); err != nil {
		return err
	}
	if err := os.Rename(name, target); err != nil {
		return errors.Join(err, os.Rename(aside, target))
	}
	return nil
}

// Close releases the database. A store from OpenShared is released when its last
// holder closes it.
func (s *Store) Close() error {
	if s.mem != nil {
		return nil
	}
	if s.shared != "" {
		registry.mu.Lock()
		defer registry.mu.Unlock()
		s.holders--
		if s.holders > 0 {
			return nil
		}
		delete(registry.stores, s.shared)
	}
	return s.db.Close()
}

// DataVersion reports SQLite's data_version: it changes when another
// connection commits, including a connection in another process, and does not
// change for commits by this store's own connection. A second writer (the
// headless note server) is detected with it instead of polling the file.
func (s *Store) DataVersion() (int64, error) {
	if s.mem != nil {
		s.mem.mu.Lock()
		defer s.mem.mu.Unlock()
		return s.mem.version, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var version int64
	if err := s.db.QueryRowContext(context.Background(), `PRAGMA data_version`).Scan(&version); err != nil {
		return 0, fmt.Errorf("config store: data version: %w", err)
	}
	return version, nil
}

// Device is the id this store puts into the stamps it issues.
func (s *Store) Device() string { return s.clock.device }

// Format is the reader/writer compatibility epoch the store was opened with.
func (s *Store) Format() int { return s.format }

// Load returns every live record and this device's own values. A browser store
// reads the relay's database again instead of trusting its cache, so another
// browser's commit or a merge made elsewhere is seen before this page writes.
func (s *Store) Load() (entries []Entry, local map[string][]byte, err error) {
	if s.mem != nil {
		if memoryRelay != nil {
			records, grants, err := memoryRelay.Load()
			if err != nil {
				return nil, nil, err
			}
			if err := s.mem.installGrants(grants); err != nil {
				return nil, nil, err
			}
			s.mem.replaceRecords(records)
		}
		return s.mem.load()
	}
	return load(context.Background(), s.db)
}

// load reads the live records and this device's values from db.
func load(ctx context.Context, db *sql.DB) (entries []Entry, local map[string][]byte, err error) {
	rows, err := db.QueryContext(ctx, `SELECT kind, id, payload FROM records WHERE deleted=0 ORDER BY kind, id`)
	if err != nil {
		return nil, nil, storeError("load", err)
	}
	for rows.Next() {
		var entry Entry
		if err := rows.Scan(&entry.Kind, &entry.ID, &entry.Payload); err != nil {
			rows.Close()
			return nil, nil, storeError("load", err)
		}
		entries = append(entries, entry)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, nil, storeError("load", err)
	}
	rows, err = db.QueryContext(ctx, `SELECT key, value FROM local`)
	if err != nil {
		return nil, nil, storeError("load", err)
	}
	local = map[string][]byte{}
	for rows.Next() {
		var key string
		var value []byte
		if err := rows.Scan(&key, &value); err != nil {
			rows.Close()
			return nil, nil, storeError("load", err)
		}
		local[key] = value
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, nil, storeError("load", err)
	}
	return entries, local, nil
}

// ReadOnly reads the live records and this device's values of the store at path
// without changing anything: it does not create the file, migrate it, register a
// device or advance the clock, and it opens the database read-only. It is for a
// second process that only needs to look at what the application saved. A file
// that is missing is os.ErrNotExist, one that is not a store ErrCorrupt, and one
// written by a newer build (a newer schema, or payloads newer than format) a
// *TooNewError; an older schema is read as it is, and reports an error if it
// lacks a table this build needs.
func ReadOnly(path string, format int) (entries []Entry, local map[string][]byte, err error) {
	return ReadOnlyContext(context.Background(), path, format)
}

// ReadOnlyContext is ReadOnly with caller cancellation so timed-out requests
// stop reading and release SQLite's shared lock promptly.
func ReadOnlyContext(ctx context.Context, path string, format int) (entries []Entry, local map[string][]byte, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if readOnlyMemory != nil {
		return readOnlyMemory(path, format)
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	db, err := openReadOnly(ctx, path, format)
	if err != nil {
		return nil, nil, err
	}
	defer db.Close()
	return load(ctx, db)
}

// ReadLocal reads one device-local value without reading the records: a caller
// that only needs a setting saved on this device does not pay for the whole
// state. Its errors mean what ReadOnly's do.
func ReadLocal(ctx context.Context, path string, format int, key string) (value []byte, err error) {
	if readLocalMemory != nil {
		return readLocalMemory(path, format, key)
	}
	db, err := openReadOnly(ctx, path, format)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	err = db.QueryRowContext(ctx, `SELECT value FROM local WHERE key=?`, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, storeError("local", err)
	}
	return value, nil
}

// openReadOnly opens the store at path without changing it and checks its
// format. The caller closes the database.
func openReadOnly(ctx context.Context, path string, format int) (*sql.DB, error) {
	if path == "" {
		return nil, errors.New("config store: bad database path")
	}
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("config store: %w", err)
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("config store: resolve database path: %w", err)
	}
	slashed := filepath.ToSlash(absolute)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed // C:/dir becomes /C:/dir
	}
	uri := url.URL{Scheme: "file", Path: slashed, RawQuery: "mode=ro&_pragma=busy_timeout(5000)&_pragma=query_only(1)"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, fmt.Errorf("config store: open: %w", err)
	}
	db.SetMaxOpenConns(1)
	if _, err := readSchema(ctx, db); err != nil {
		db.Close()
		return nil, err
	}
	if err := checkReadOnlyFormat(ctx, db, format); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func checkReadOnlyFormat(ctx context.Context, db *sql.DB, format int) error {
	var stored string
	err := db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key='format'`).Scan(&stored)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	case err != nil:
		if isBusyError(err) {
			return fmt.Errorf("config store: %w", errors.Join(ErrBusy, err))
		}
		return ErrCorrupt
	}
	var found int
	if _, err := fmt.Sscanf(stored, "%d", &found); err != nil {
		return ErrCorrupt
	}
	if found > format {
		return &TooNewError{Found: fmt.Sprintf("format %d", found), Supported: fmt.Sprintf("format %d", format)}
	}
	return nil
}

// storeError reports a failed query, keeping a busy store distinct so a caller
// can retry instead of treating the whole store as gone.
func storeError(op string, err error) error {
	if isBusyError(err) {
		return fmt.Errorf("config store: %s: %w", op, errors.Join(ErrBusy, err))
	}
	return fmt.Errorf("config store: %s: %w", op, err)
}

// isBusyError reports SQLite's lock contention by result code, so a changed
// driver message cannot turn a passing lock into ErrCorrupt. It maps to ErrBusy
// for callers that must tell a passing lock from a store that is not readable.
// The implementation is per platform: a browser build has no SQLite driver.

// Records returns every record, tombstones included: what a device sends to the
// others.
func (s *Store) Records() ([]Record, error) {
	if s.mem != nil {
		return s.mem.recordsCopy(), nil
	}
	rows, err := s.db.QueryContext(context.Background(), `SELECT kind, id, stamp, deleted, payload FROM records ORDER BY kind, id`)
	if err != nil {
		return nil, fmt.Errorf("config store: records: %w", err)
	}
	var records []Record
	for rows.Next() {
		var record Record
		var deleted int
		var payload []byte
		if err := rows.Scan(&record.Kind, &record.ID, &record.Stamp, &deleted, &payload); err != nil {
			rows.Close()
			return nil, fmt.Errorf("config store: records: %w", err)
		}
		record.Deleted = deleted != 0
		if !record.Deleted {
			record.Payload = payload
		}
		records = append(records, record)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, fmt.Errorf("config store: records: %w", err)
	}
	return records, nil
}

type queryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func existing(ctx context.Context, tx queryer, kind, id string) (stamp Stamp, deleted bool, payload []byte, found bool, err error) {
	var flag int
	err = tx.QueryRowContext(ctx, `SELECT stamp, deleted, payload FROM records WHERE kind=? AND id=?`, kind, id).Scan(&stamp, &flag, &payload)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil, false, nil
	}
	if err != nil {
		return "", false, nil, false, fmt.Errorf("config store: read record: %w", err)
	}
	return stamp, flag != 0, payload, true, nil
}

func writeRecord(ctx context.Context, tx *sql.Tx, record Record) error {
	var payload []byte
	deleted := 0
	if record.Deleted {
		deleted = 1
	} else {
		payload = record.Payload
		if payload == nil {
			payload = []byte{}
		}
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO records(kind,id,stamp,deleted,payload) VALUES(?,?,?,?,?)
		ON CONFLICT(kind,id) DO UPDATE SET stamp=excluded.stamp, deleted=excluded.deleted, payload=excluded.payload`,
		record.Kind, record.ID, string(record.Stamp), deleted, payload)
	if err != nil {
		return fmt.Errorf("config store: write record: %w", err)
	}
	return nil
}

func validName(text string) bool {
	return text != "" && len(text) <= 256 && !strings.ContainsRune(text, 0)
}

// Commit stores a change and returns how many records it wrote. Records that
// already hold the payload given, and tombstones for records that are already
// gone, are left alone, so storing the same state twice writes nothing and a
// record's stamp moves only when its content does.
func (s *Store) Commit(change Change) (int, error) {
	return s.commit(change, false)
}

// Restore applies a replacement only after the database owner has saved a
// recovery copy. A browser sends both operations to the relay together.
func (s *Store) Restore(change Change) (int, error) {
	return s.commit(change, true)
}

func (s *Store) commit(change Change, restore bool) (written int, err error) {
	if s.mem != nil {
		return s.commitMemory(change, restore)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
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
	if restore {
		if err := s.keepBeforeRestore(); err != nil {
			return 0, err
		}
	}
	ctx := context.Background()
	saved := s.clock
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, storeError("commit", err)
	}
	defer func() {
		if err != nil {
			tx.Rollback()
			s.clock = saved
			written = 0
		}
	}()
	if err := s.prepareWrite(ctx, tx); err != nil {
		return 0, err
	}
	for key, expected := range change.Expected {
		_, deleted, payload, found, err := existing(ctx, tx, key.Kind, key.ID)
		if err != nil {
			return 0, err
		}
		if !found || deleted {
			payload = nil
		}
		if !sameJSON(payload, expected) {
			return 0, fmt.Errorf("%s %s: %w", key.Kind, key.ID, ErrConflict)
		}
	}
	for kind, expected := range change.ExpectedKinds {
		rows, e := tx.QueryContext(ctx, `SELECT id,payload FROM records WHERE kind=? AND deleted=0`, kind)
		if e != nil {
			return 0, e
		}
		want := make(map[string][]byte, len(expected))
		for _, entry := range expected {
			if entry.Kind != kind {
				rows.Close()
				return 0, errors.New("expected kind mismatch")
			}
			want[entry.ID] = entry.Payload
		}
		matches := true
		for rows.Next() {
			var id string
			var payload []byte
			if e = rows.Scan(&id, &payload); e != nil {
				rows.Close()
				return 0, e
			}
			v, ok := want[id]
			if !ok || !sameJSON(v, payload) {
				matches = false
			}
			delete(want, id)
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return 0, e
		}
		if !matches || len(want) > 0 {
			return 0, fmt.Errorf("%s collection: %w", kind, ErrConflict)
		}
	}
	now := s.now()
	for key, expected := range change.ExpectedLocal {
		var current []byte
		err := tx.QueryRowContext(ctx, `SELECT value FROM local WHERE key=?`, key).Scan(&current)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return 0, err
		}
		if !bytes.Equal(current, expected) {
			return 0, fmt.Errorf("%s: %w", key, ErrConflict)
		}
	}
	for _, patch := range change.Patch {
		if !validName(patch.Kind) || !validName(patch.ID) || !json.Valid(patch.Before) || !json.Valid(patch.After) {
			return 0, errors.New("config store: invalid record patch")
		}
		_, deleted, current, found, err := existing(ctx, tx, patch.Kind, patch.ID)
		if err != nil {
			return 0, err
		}
		if !found || deleted {
			return 0, fmt.Errorf("%s %s: %w", patch.Kind, patch.ID, ErrConflict)
		}
		payload, err := patchJSON(current, patch.Before, patch.After)
		if err != nil {
			return 0, fmt.Errorf("%s %s: %w", patch.Kind, patch.ID, err)
		}
		if len(payload) > MaxPayload {
			return 0, fmt.Errorf("config store: %s %s is too large", patch.Kind, patch.ID)
		}
		if sameJSON(current, payload) {
			continue
		}
		if err := writeRecord(ctx, tx, Record{Kind: patch.Kind, ID: patch.ID, Stamp: s.clock.next(now), Payload: payload}); err != nil {
			return 0, err
		}
		written++
	}
	for _, entry := range change.Put {
		_, deleted, payload, found, err := existing(ctx, tx, entry.Kind, entry.ID)
		if err != nil {
			return 0, err
		}
		if found && !deleted && bytes.Equal(payload, entry.Payload) && !change.Restamp {
			continue
		}
		record := Record{Kind: entry.Kind, ID: entry.ID, Stamp: s.clock.next(now), Payload: entry.Payload}
		if err := writeRecord(ctx, tx, record); err != nil {
			return 0, err
		}
		written++
	}
	for _, key := range change.Delete {
		_, deleted, _, found, err := existing(ctx, tx, key.Kind, key.ID)
		if err != nil {
			return 0, err
		}
		if !found && !change.Restamp || found && deleted && !change.Restamp {
			continue
		}
		if err := writeRecord(ctx, tx, Record{Kind: key.Kind, ID: key.ID, Stamp: s.clock.next(now), Deleted: true}); err != nil {
			return 0, err
		}
		written++
	}
	for key, value := range change.Local {
		if !validName(key) {
			return 0, errors.New("config store: a local value needs a name")
		}
		if len(value) == 0 {
			_, err = tx.ExecContext(ctx, `DELETE FROM local WHERE key=?`, key)
		} else {
			_, err = tx.ExecContext(ctx, `INSERT INTO local(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
		}
		if err != nil {
			return 0, fmt.Errorf("config store: write %s: %w", key, err)
		}
	}
	for key, patch := range change.LocalPatch {
		if !validName(key) || !json.Valid(patch.Before) || !json.Valid(patch.After) {
			return 0, errors.New("config store: invalid local patch")
		}
		var current []byte
		err := tx.QueryRowContext(ctx, `SELECT value FROM local WHERE key=?`, key).Scan(&current)
		if errors.Is(err, sql.ErrNoRows) {
			current = []byte("{}")
		} else if err != nil {
			return 0, fmt.Errorf("config store: read %s: %w", key, err)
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
		if _, err := tx.ExecContext(ctx, `INSERT INTO local(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value); err != nil {
			return 0, fmt.Errorf("config store: write %s: %w", key, err)
		}
	}
	if written > 0 {
		if err := setMeta(ctx, tx, "clock", s.clock.String()); err != nil {
			return 0, err
		}
	}
	if change.Writer != "" {
		if err := setMeta(ctx, tx, "writer", change.Writer); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, storeError("commit", err)
	}
	return written, nil
}

// MergeResult says what a merge did.
type MergeResult struct {
	// Applied are the received records that replaced or added to what was here,
	// as stored.
	Applied []Record
	// Refused counts received records that were not valid, or carried a stamp
	// further ahead than MaxFuture, and were ignored.
	Refused int
}

// Merge takes records received from another device. For each, the version with
// the later stamp is kept; a received record with the same stamp as the stored
// one is the same version. A browser store sends them to the relay, which owns
// the database and clock, and replaces its cache with the result.
func (s *Store) Merge(received []Record) (result MergeResult, err error) {
	if s.mem != nil {
		if memoryRelay == nil {
			return MergeResult{}, errors.New("config store: no relay is connected")
		}
		var records []Record
		result, records, err = memoryRelay.Merge(received)
		if err != nil {
			return MergeResult{}, err
		}
		s.mem.replaceRecords(records)
		return result, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := context.Background()
	saved := s.clock
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return MergeResult{}, storeError("merge", err)
	}
	defer func() {
		if err != nil {
			tx.Rollback()
			s.clock = saved
			result = MergeResult{}
		}
	}()
	if err := s.prepareWrite(ctx, tx); err != nil {
		return MergeResult{}, err
	}
	limit := s.now().Add(MaxFuture)
	for _, record := range received {
		if !validName(record.Kind) || !validName(record.ID) || !record.Stamp.valid() ||
			record.Stamp.Time().After(limit) || len(record.Payload) > MaxPayload || !record.Deleted && !json.Valid(record.Payload) {
			result.Refused++
			continue
		}
		if record.Deleted {
			record.Payload = nil
		}
		s.clock.observe(record.Stamp)
		stamp, _, _, found, err := existing(ctx, tx, record.Kind, record.ID)
		if err != nil {
			return MergeResult{}, err
		}
		if found && stamp >= record.Stamp {
			continue
		}
		if err := writeRecord(ctx, tx, record); err != nil {
			return MergeResult{}, err
		}
		result.Applied = append(result.Applied, record)
	}
	if err := setMeta(ctx, tx, "clock", s.clock.String()); err != nil {
		return MergeResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return MergeResult{}, storeError("merge", err)
	}
	return result, nil
}

// Newer returns the records here that are not in received at the same stamp or
// later: what the other device is missing.
func (s *Store) Newer(received []Record) ([]Record, error) {
	if s.mem != nil {
		return s.mem.newer(received), nil
	}
	have := make(map[Key]Stamp, len(received))
	for _, record := range received {
		key := Key{record.Kind, record.ID}
		if have[key] < record.Stamp {
			have[key] = record.Stamp
		}
	}
	all, err := s.Records()
	if err != nil {
		return nil, err
	}
	var missing []Record
	for _, record := range all {
		if have[Key{record.Kind, record.ID}] < record.Stamp {
			missing = append(missing, record)
		}
	}
	return missing, nil
}

// Prune forgets tombstones older than keep, once every device has had time to
// hear of the deletion. A device that stays away longer than that may bring a
// deleted record back. A browser store prunes the relay's database and its
// cache together.
func (s *Store) Prune(keep time.Duration) (int, error) {
	if s.mem != nil {
		if memoryRelay != nil {
			count, err := memoryRelay.Prune(keep)
			if err != nil {
				return 0, err
			}
			s.mem.prune(keep)
			return count, nil
		}
		return s.mem.prune(keep), nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := context.Background()
	cutoff := CutoffStamp(s.now().Add(-keep))
	// Check writability and expired tombstones under a read lock first, so
	// startup skips acquiring a writer lock when nothing needs pruning while
	// still rejecting a store upgraded by a newer build.
	if hasStale, err := s.checkPruneCandidate(ctx, cutoff); err != nil {
		return 0, err
	} else if !hasStale {
		return 0, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, storeError("prune", err)
	}
	defer tx.Rollback()
	if err := s.checkWritable(ctx, tx); err != nil {
		return 0, err
	}
	result, err := tx.ExecContext(ctx, `DELETE FROM records WHERE deleted=1 AND stamp < ?`, string(cutoff))
	if err != nil {
		return 0, storeError("prune", err)
	}
	count, _ := result.RowsAffected()
	if err := tx.Commit(); err != nil {
		return 0, storeError("prune", err)
	}
	return int(count), nil
}

func (s *Store) checkPruneCandidate(ctx context.Context, cutoff Stamp) (bool, error) {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return false, storeError("prune", err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `BEGIN DEFERRED`); err != nil {
		return false, storeError("prune", err)
	}
	defer func() {
		_, _ = conn.ExecContext(ctx, `ROLLBACK`)
	}()
	var schema int
	if err := conn.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&schema); err != nil {
		return false, storeError("prune", err)
	}
	if schema > schemaVersion {
		return false, &TooNewError{Found: fmt.Sprintf("schema %d", schema), Supported: fmt.Sprintf("schema %d", schemaVersion)}
	}
	var text string
	err = conn.QueryRowContext(ctx, `SELECT value FROM meta WHERE key='format'`).Scan(&text)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrCorrupt
	}
	if err != nil {
		return false, storeError("prune", err)
	}
	format, err := strconv.Atoi(text)
	if err != nil || format < 0 {
		return false, ErrCorrupt
	}
	if format > s.format {
		return false, &TooNewError{Found: fmt.Sprintf("format %d", format), Supported: fmt.Sprintf("format %d", s.format)}
	}
	var stale int
	err = conn.QueryRowContext(ctx, `SELECT 1 FROM records WHERE deleted=1 AND stamp < ? LIMIT 1`, string(cutoff)).Scan(&stale)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, storeError("prune", err)
	}
	return true, nil
}

// NextStamp issues a stamp later than every one this store has issued or seen,
// for a version that is kept somewhere else (the saved passwords) and compared
// with the records' stamps by the same rule. A browser store asks the relay,
// whose clock also stamps the records and commits.
func (s *Store) NextStamp() (Stamp, error) {
	if s.mem != nil {
		if memoryRelay != nil {
			return memoryRelay.NextStamp()
		}
		s.mem.mu.Lock()
		defer s.mem.mu.Unlock()
		return s.mem.stamp(), nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := context.Background()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", storeError("next stamp", err)
	}
	defer tx.Rollback()
	saved := s.clock
	if err := s.prepareWrite(ctx, tx); err != nil {
		return "", err
	}
	stamp := s.clock.next(s.now())
	if err := setMeta(ctx, tx, "clock", s.clock.String()); err != nil {
		s.clock = saved
		return "", err
	}
	if err := tx.Commit(); err != nil {
		s.clock = saved
		return "", storeError("next stamp", err)
	}
	return stamp, nil
}

// Acceptable reports whether a stamp received from another device is one to
// take: well formed, and not so far ahead of this clock that it would outrank
// every later edit made here.
func (s *Store) Acceptable(stamp Stamp) bool {
	return stamp.valid() && !stamp.Time().After(s.now().Add(MaxFuture))
}

// Observe moves the clock past stamps received from another device, so an edit
// made here afterwards is later than what was received. Stamps that are not
// Acceptable are ignored. A browser store moves the relay's clock, which stamps
// its commits, and its own clock for stamps it issues itself.
func (s *Store) Observe(stamps ...Stamp) error {
	if s.mem != nil {
		if memoryRelay != nil {
			if err := memoryRelay.Observe(stamps); err != nil {
				return err
			}
		}
		s.mem.observe(stamps...)
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	saved := s.clock
	for _, stamp := range stamps {
		if s.Acceptable(stamp) {
			s.clock.observe(stamp)
		}
	}
	if s.clock == saved {
		return nil
	}
	if err := s.saveClock(); err != nil {
		s.clock = saved
		return err
	}
	return nil
}

func (s *Store) saveClock() error {
	tx, err := s.db.BeginTx(context.Background(), nil)
	if err != nil {
		return storeError("save clock", err)
	}
	defer tx.Rollback()
	if err := s.prepareWrite(context.Background(), tx); err != nil {
		return err
	}
	if err := setMeta(context.Background(), tx, "clock", s.clock.String()); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return storeError("save clock", err)
	}
	return nil
}
