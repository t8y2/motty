//go:build js && wasm

package cmdhistory

import (
	"errors"
	"sort"
	"sync"
	"time"
)

// WebOp names one history mutation the relay must apply before the page's
// cache changes. A page never keeps a pending snapshot: every edit is sent to
// the relay synchronously and the memory store mirrors what was committed.
type WebOp int

const (
	WebRecord WebOp = iota
	WebRecordExecution
	WebRemove
	WebForget
	WebClear
)

// SetWebHistory installs the relay snapshot the page starts from and the
// synchronous writer every mutation goes through. The page calls it before
// the workbench opens the history.
func SetWebHistory(entries map[string][]Entry, executions map[string][]Execution, apply func(op WebOp, host, command string, at time.Time, id string) error) {
	webHistory.mu.Lock()
	webHistory.snapshot = entries
	webHistory.executions = executions
	webHistory.apply = apply
	webHistory.mu.Unlock()
}

// webHistory is the page's view of the relay's history: one snapshot and the
// writer it commits through.
var webHistory struct {
	mu         sync.Mutex
	byPath     map[string]*Store
	snapshot   map[string][]Entry
	executions map[string][]Execution
	apply      func(op WebOp, host, command string, at time.Time, id string) error
}

func webHistoryApply(op WebOp, host, command string, at time.Time, id string) error {
	webHistory.mu.Lock()
	apply := webHistory.apply
	webHistory.mu.Unlock()
	if apply == nil {
		return nil
	}
	return apply(op, host, command, at, id)
}

// Store keeps a page's command history in memory: the relay's snapshot plus
// everything committed since. A browser has no SQLite driver, so reads are
// served from this cache and every mutation goes to the relay first.
type Store struct {
	mu         sync.Mutex
	hosts      map[string]map[string]Entry
	executions map[string][]Execution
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
	store := &Store{hosts: map[string]map[string]Entry{}, executions: map[string][]Execution{}}
	for host, entries := range webHistory.snapshot {
		for _, entry := range entries {
			if store.hosts[host] == nil {
				store.hosts[host] = map[string]Entry{}
			}
			store.hosts[host][entry.Command] = entry
		}
	}
	for host, executions := range webHistory.executions {
		store.executions[host] = append([]Execution(nil), executions...)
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

// RecordExecution notes one run of a command and counts it in the command list.
func (s *Store) RecordExecution(execution Execution) error {
	if execution.Host == "" || execution.Command == "" || execution.ID == "" || execution.At.IsZero() {
		return errors.New("command history: host, command, id and time are required")
	}
	record := queuedRecord{host: execution.Host, command: execution.Command, used: execution.At, execution: &execution}
	return s.recordBatch([]queuedRecord{record})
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
	for _, item := range batch {
		if item.execution != nil {
			if err := webHistoryApply(WebRecordExecution, item.host, item.command, item.used, item.execution.ID); err != nil {
				return err
			}
			continue
		}
		if err := webHistoryApply(WebRecord, item.host, item.command, item.used, ""); err != nil {
			return err
		}
	}
	s.mu.Lock()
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
		pruneHost(commands)
		if item.execution != nil {
			executions := s.executions[item.host]
			duplicate := false
			for index := range executions {
				if executions[index].ID == item.execution.ID {
					duplicate = true
					break
				}
			}
			if !duplicate {
				executions = append(executions, Execution{
					ID:      item.execution.ID,
					Host:    item.host,
					Command: item.command,
					At:      item.execution.At,
				})
			}
			s.executions[item.host] = pruneExecutions(executions)
		}
	}
	s.mu.Unlock()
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

// pruneExecutions keeps the newest MaxExecutionsPerHost runs, newest first.
func pruneExecutions(executions []Execution) []Execution {
	sort.Slice(executions, func(i, j int) bool {
		if !executions[i].At.Equal(executions[j].At) {
			return executions[i].At.After(executions[j].At)
		}
		return executions[i].ID > executions[j].ID
	})
	if len(executions) > MaxExecutionsPerHost {
		executions = executions[:MaxExecutionsPerHost]
	}
	return executions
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

// Executions returns the runs of one host, or of every host when host is
// empty, newest first.
func (s *Store) Executions(host string) ([]Execution, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var executions []Execution
	if host == "" {
		for _, runs := range s.executions {
			executions = append(executions, runs...)
		}
	} else {
		executions = append(executions, s.executions[host]...)
	}
	sort.Slice(executions, func(i, j int) bool {
		if !executions[i].At.Equal(executions[j].At) {
			return executions[i].At.After(executions[j].At)
		}
		return executions[i].ID > executions[j].ID
	})
	if len(executions) > maxList {
		executions = executions[:maxList]
	}
	return executions, nil
}

// AllExecutions returns every host's runs, newest first within each host.
func (s *Store) AllExecutions() (map[string][]Execution, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	all := map[string][]Execution{}
	for host, runs := range s.executions {
		all[host] = append([]Execution(nil), runs...)
	}
	return all, nil
}

// Delete forgets a command on one host, or on every host when host is empty.
func (s *Store) Delete(host, command string) error {
	if err := webHistoryApply(WebRemove, host, command, time.Time{}, ""); err != nil {
		return err
	}
	s.mu.Lock()
	if host == "" {
		for _, commands := range s.hosts {
			delete(commands, command)
		}
		for name, runs := range s.executions {
			s.executions[name] = deleteExecutions(runs, "", command)
		}
	} else {
		if commands := s.hosts[host]; commands != nil {
			delete(commands, command)
		}
		s.executions[host] = deleteExecutions(s.executions[host], host, command)
	}
	s.mu.Unlock()
	return nil
}

// deleteExecutions removes runs matching host (when non-empty) and command.
func deleteExecutions(executions []Execution, host, command string) []Execution {
	kept := executions[:0]
	for _, execution := range executions {
		if execution.Command == command && (host == "" || execution.Host == host) {
			continue
		}
		kept = append(kept, execution)
	}
	return kept
}

// Clear forgets everything.
func (s *Store) Clear() error {
	if err := webHistoryApply(WebClear, "", "", time.Time{}, ""); err != nil {
		return err
	}
	s.mu.Lock()
	s.hosts = map[string]map[string]Entry{}
	s.executions = map[string][]Execution{}
	s.mu.Unlock()
	return nil
}

// ForgetHost forgets everything typed on one host.
func (s *Store) ForgetHost(host string) error {
	if err := webHistoryApply(WebForget, host, "", time.Time{}, ""); err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.hosts, host)
	delete(s.executions, host)
	s.mu.Unlock()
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
