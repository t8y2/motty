//go:build js && wasm

package configstore

import (
	"encoding/json"
	"errors"
	"sync"
	"syscall/js"
	"time"
)

// webLocalsKey names the device-local values in the browser's storage. The
// values belong to this browser profile, as the desktop store's "local" table
// belongs to this computer, and are never sent to the relay.
const webLocalsKey = "motty-web-locals-v1"

type webLocalsFile struct {
	Version int               `json:"version"`
	Values  map[string][]byte `json:"values"`
}

// loadWebLocals reads the device-local values saved by an earlier page. A
// browser that refuses storage (private mode, a quota) starts with none.
func loadWebLocals() (values map[string][]byte) {
	defer func() { _ = recover() }()
	storage := js.Global().Get("localStorage")
	if storage.IsUndefined() || storage.IsNull() {
		return nil
	}
	raw := storage.Call("getItem", webLocalsKey)
	if raw.Type() != js.TypeString {
		return nil
	}
	var file webLocalsFile
	if err := json.Unmarshal([]byte(raw.String()), &file); err != nil || file.Version != 1 {
		return nil
	}
	return file.Values
}

// saveWebLocals writes the device-local values after a commit that changed
// them. A browser that refuses storage keeps the values for this page only.
func saveWebLocals(store *Store) {
	defer func() { _ = recover() }()
	store.mem.mu.Lock()
	values := make(map[string][]byte, len(store.mem.locals))
	for key, value := range store.mem.locals {
		values[key] = append([]byte(nil), value...)
	}
	store.mem.mu.Unlock()
	encoded, err := json.Marshal(webLocalsFile{Version: 1, Values: values})
	if err != nil {
		return
	}
	storage := js.Global().Get("localStorage")
	if storage.IsUndefined() || storage.IsNull() {
		return
	}
	storage.Call("setItem", webLocalsKey, string(encoded))
}

// A page has no SQLite driver, so configstore keeps a read-through cache of
// the relay's records in memory. Every shared-record change is committed on the
// relay before the call returns (see commitMemory); the stores are shared by
// path, as the SQLite stores are, so every window of the page sees the same
// configuration.
var webStores struct {
	mu     sync.Mutex
	byPath map[string]*Store
}

// SetWebSync installs where a browser store's records come from and where its
// changes are committed. The page calls it before the workbench opens the
// store. A nil seed starts empty. commit sends the shared-record part of a
// change to the relay and returns the records after the commit.
func SetWebSync(seed func() ([]Record, error), commit func(ChangeDocument) (int, []Record, error)) {
	webStores.mu.Lock()
	memorySeed, memoryCommit = seed, commit
	webStores.mu.Unlock()
}

func init() {
	memoryLocalsChanged = saveWebLocals
	openMemoryStore = func(path string, format int) (*Store, error) {
		if path == "" {
			return nil, errors.New("config store: bad database path")
		}
		webStores.mu.Lock()
		if store, ok := webStores.byPath[path]; ok {
			if store.format != format {
				webStores.mu.Unlock()
				return nil, errors.New("config store: opened with another format")
			}
			webStores.mu.Unlock()
			return store, nil
		}
		seed := memorySeed
		webStores.mu.Unlock()
		mem, err := newMemoryStore(format)
		if err != nil {
			return nil, err
		}
		// Device-local values are this browser's own; they come back from its
		// storage, not from the relay.
		if values := loadWebLocals(); len(values) > 0 {
			for key, value := range values {
				mem.locals[key] = append([]byte(nil), value...)
			}
		}
		store := &Store{mem: mem, format: format, now: time.Now}
		if seed != nil {
			// The first open of a page's store happens before the workbench
			// reads anything, so this is where the saved configuration rejoins
			// the new page. A relay that cannot be reached leaves an empty
			// cache rather than failing to start.
			if records, err := seed(); err == nil {
				mem.replaceRecords(records)
			}
		}
		webStores.mu.Lock()
		defer webStores.mu.Unlock()
		if existing, ok := webStores.byPath[path]; ok {
			return existing, nil
		}
		if webStores.byPath == nil {
			webStores.byPath = map[string]*Store{}
		}
		webStores.byPath[path] = store
		return store, nil
	}
	readOnlyMemory = func(path string, format int) ([]Entry, map[string][]byte, error) {
		webStores.mu.Lock()
		store := webStores.byPath[path]
		webStores.mu.Unlock()
		if store == nil {
			return nil, nil, nil
		}
		return store.mem.load()
	}
	readLocalMemory = func(path string, format int, key string) ([]byte, error) {
		webStores.mu.Lock()
		store := webStores.byPath[path]
		webStores.mu.Unlock()
		if store == nil {
			return nil, nil
		}
		store.mem.mu.Lock()
		defer store.mem.mu.Unlock()
		value := store.mem.locals[key]
		if value == nil {
			return nil, nil
		}
		return append([]byte(nil), value...), nil
	}
}
