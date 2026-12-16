//go:build js && wasm

package cmdhistory

import (
	"errors"
	"sort"
	"sync"
	"time"
)

// SetWebHistory installs the snapshot the relay sent at startup and the hooks
// that send changes back. The page calls it before the workbench opens the
// history.
func SetWebHistory(entries map[string][]Entry, record func(host, command string, used time.Time), remove func(host, command string), forget func(host string), clear func()) {
	webHistory.mu.Lock()
	webHistory.snapshot = entries
	webHistory.record, webHistory.remove, webHistory.forget, webHistory.clear = record, remove, forget, clear
	webHistory.mu.Unlock()
}

// webHistory is the page's view of the relay's history: one snapshot and the
// writers it sends changes through.
var webHistory struct {
	mu       sync.Mutex
	byPath   map[string]*Store
	snapshot map[string][]Entry
	record   func(host, command string, used time.Time)
	remove   func(host, command string)
	forget   func(host string)
	clear    func()
}

func webHistoryHooks() (record func(host, command string, used time.Time), remove func(host, command string), forget func(host string), clear func()) {
	webHistory.mu.Lock()
	defer webHistory.mu.Unlock()
	return webHistory.record, webHistory.remove, webHistory.forget, webHistory.clear
}

// Store keeps a page's command history in memory: the relay's snapshot plus
// everything typed since. A browser has no SQLite driver, so the reads the
// completion uses are served from here and the writes go to the relay.
type Store struct {
	mu    sync.Mutex
	hosts map[string]map[string]Entry
}

// Open builds the store from the snapshot. All windows of a page share one, as
// they share the desktop file.
func Open(path string) (*Store, error) {
	if path == "" {
		return nil, errors.New("command history: bad database path")
	}
	webHistory.mu.Lock()
	defer webHistory.mu.Unlock()
	if webHistory.byPath == nil {
		webHistory.byPath = map[string]*Store{}
	}
	if store, ok := webHistory.byPath[path]; ok {
		return store, nil
	}
	store := &Store{hosts: map[string]map[string]Entry{}}
	for host, entries := range webHistory.snapshot {
		for _, entry := range entries {
			if store.hosts[host] == nil {
				store.hosts[host] = map[string]Entry{}
			}
			store.hosts[host][entry.Command] = entry
		}
	}
	webHistory.byPath[path] = store
	return store, nil
}

// Close releases the store; a page's memory goes with it.
func (s *Store) Close() error { return nil }

// Record notes that a command was used on a host.
func (s *Store) Record(host, command string, now time.Time) error {
	if host == "" || command == "" {
		return errors.New("command history: host and command are required")
	}
	return s.recordBatch([]queuedRecord{{host: host, command: command, used: now}})
}

func (s *Store) recordBatch(batch []queuedRecord) error {
	if len(batch) == 0 {
		return nil
	}
	for _, item := range batch {
		if item.host == "" || item.command == "" {
			return errors.New("command history: host and command are required")
		}
	}
	s.mu.Lock()
	touched := map[string]struct{}{}
	for _, item := range batch {
		commands := s.hosts[item.host]
		if commands == nil {
			commands = map[string]Entry{}
			s.hosts[item.host] = commands
		}
		entry := commands[item.command]
		entry.Command = item.command
		entry.Count++
		entry.Used = item.used
		commands[item.command] = entry
		touched[item.host] = struct{}{}
	}
	for host := range touched {
		pruneHost(s.hosts[host])
	}
	s.mu.Unlock()
	if record, _, _, _ := webHistoryHooks(); record != nil {
		for _, item := range batch {
			record(item.host, item.command, item.used)
		}
	}
	return nil
}

// pruneHost drops the least recently used commands past MaxPerHost.
func pruneHost(commands map[string]Entry) {
	if len(commands) <= MaxPerHost {
		return
	}
	entries := make([]Entry, 0, len(commands))
	for _, entry := range commands {
		entries = append(entries, entry)
	}
	sort.Slice(entries, func(i, j int) bool {
		if !entries[i].Used.Equal(entries[j].Used) {
			return entries[i].Used.After(entries[j].Used)
		}
		return entries[i].Command < entries[j].Command
	})
	for _, entry := range entries[MaxPerHost:] {
		delete(commands, entry.Command)
	}
}

// List returns the commands of one host, or of every host when host is empty
// (a command typed on several hosts is one entry, with their counts added).
// Newest first.
func (s *Store) List(host string) ([]Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var entries []Entry
	if host == "" {
		merged := map[string]Entry{}
		for _, commands := range s.hosts {
			for command, entry := range commands {
				agg := merged[command]
				agg.Command = command
				agg.Count += entry.Count
				if entry.Used.After(agg.Used) {
					agg.Used = entry.Used
				}
				merged[command] = agg
			}
		}
		for _, entry := range merged {
			entries = append(entries, entry)
		}
	} else {
		for _, entry := range s.hosts[host] {
			entries = append(entries, entry)
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		if !entries[i].Used.Equal(entries[j].Used) {
			return entries[i].Used.After(entries[j].Used)
		}
		return entries[i].Command < entries[j].Command
	})
	if len(entries) > maxList {
		entries = entries[:maxList]
	}
	return entries, nil
}

// Delete forgets a command on one host, or on every host when host is empty.
func (s *Store) Delete(host, command string) error {
	s.mu.Lock()
	if host == "" {
		for _, commands := range s.hosts {
			delete(commands, command)
		}
	} else if commands := s.hosts[host]; commands != nil {
		delete(commands, command)
	}
	s.mu.Unlock()
	if _, remove, _, _ := webHistoryHooks(); remove != nil {
		remove(host, command)
	}
	return nil
}

// Clear forgets everything.
func (s *Store) Clear() error {
	s.mu.Lock()
	s.hosts = map[string]map[string]Entry{}
	s.mu.Unlock()
	if _, _, _, clear := webHistoryHooks(); clear != nil {
		clear()
	}
	return nil
}

// ForgetHost forgets everything typed on one host.
func (s *Store) ForgetHost(host string) error {
	s.mu.Lock()
	delete(s.hosts, host)
	s.mu.Unlock()
	if _, _, forget, _ := webHistoryHooks(); forget != nil {
		forget(host)
	}
	return nil
}

// Len is how many commands are kept in all.
func (s *Store) Len() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	count := 0
	for _, commands := range s.hosts {
		count += len(commands)
	}
	return count, nil
}
