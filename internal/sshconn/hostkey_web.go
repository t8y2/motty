//go:build js && wasm

package sshconn

import (
	"bytes"
	"errors"
	"net"
	"slices"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// hostKeys is the known-hosts store of a browser profile. The relay that serves
// the page keeps the records, so a reload keeps the servers the user trusted,
// and every connection of one page shares the same records.
type hostKeys struct {
	path     string
	callback ssh.HostKeyCallback
	// loaded says the relay's records were read: a store that could not read
	// them knows nothing of any host, so it never trusts one unasked.
	loaded bool

	mu    sync.Mutex
	lines []string
}

// webKnownHosts holds the stores by path and the page's persistence hooks:
// load seeds a store, save is told after a trust decision.
var webKnownHosts struct {
	mu     sync.Mutex
	byPath map[string]*hostKeys
	// lines holds updates for a path with no store yet: the management page can
	// rewrite the file before the first connection opens.
	lines map[string][]string
	load  func() ([]string, error)
	save  func([]string) error
}

// SetWebKnownHostLines replaces the page's records for path with the lines the
// management page just wrote, so the next connection checks against the file
// as it is now, not as it was loaded.
func SetWebKnownHostLines(path string, lines []string) {
	webKnownHosts.mu.Lock()
	keys := webKnownHosts.byPath[path]
	if keys == nil {
		if webKnownHosts.lines == nil {
			webKnownHosts.lines = map[string][]string{}
		}
		webKnownHosts.lines[path] = slices.Clone(lines)
		webKnownHosts.mu.Unlock()
		return
	}
	webKnownHosts.mu.Unlock()
	keys.mu.Lock()
	keys.lines = slices.Clone(lines)
	keys.mu.Unlock()
}

// SetWebKnownHosts installs where the browser's known-hosts records come from
// and where they go. save writes the relay's file synchronously and reports
// whether the trust decision is durable. The page calls it before any
// connection is opened.
func SetWebKnownHosts(load func() ([]string, error), save func([]string) error) {
	webKnownHosts.mu.Lock()
	webKnownHosts.load, webKnownHosts.save = load, save
	webKnownHosts.mu.Unlock()
}

func newHostKeys(path string) (*hostKeys, error) {
	if path == "" {
		return nil, errors.New("sshconn: no known-hosts store configured")
	}
	webKnownHosts.mu.Lock()
	if keys, ok := webKnownHosts.byPath[path]; ok {
		webKnownHosts.mu.Unlock()
		return keys, nil
	}
	load := webKnownHosts.load
	pending := webKnownHosts.lines[path]
	webKnownHosts.mu.Unlock()
	keys := &hostKeys{path: path}
	if pending != nil {
		keys.lines, keys.loaded = slices.Clone(pending), true
	} else if load != nil {
		// A relay that cannot be reached leaves the store empty, and the
		// connection asks about its host as a first connection.
		if lines, err := load(); err == nil {
			keys.lines, keys.loaded = lines, true
		}
	} else {
		keys.loaded = true
	}
	keys.callback = func(hostname string, _ net.Addr, key ssh.PublicKey) error {
		return keys.check(hostname, key)
	}
	webKnownHosts.mu.Lock()
	defer webKnownHosts.mu.Unlock()
	if existing, ok := webKnownHosts.byPath[path]; ok {
		return existing, nil
	}
	if webKnownHosts.byPath == nil {
		webKnownHosts.byPath = map[string]*hostKeys{}
	}
	webKnownHosts.byPath[path] = keys
	return keys, nil
}

// persist writes the records to the relay before the trust decision counts.
func (keys *hostKeys) persist(lines []string) error {
	webKnownHosts.mu.Lock()
	save := webKnownHosts.save
	webKnownHosts.mu.Unlock()
	if save != nil {
		return save(lines)
	}
	return nil
}

func (keys *hostKeys) check(hostname string, key ssh.PublicKey) error {
	want := knownhosts.Normalize(hostname)
	keys.mu.Lock()
	defer keys.mu.Unlock()
	var known []knownhosts.KnownKey
	for index, line := range keys.lines {
		marker, hosts, stored, _, _, err := ssh.ParseKnownHosts([]byte(line))
		if err != nil || marker != "" {
			continue
		}
		if !hostPatternMatches(hosts, want) || stored.Type() != key.Type() {
			continue
		}
		if bytes.Equal(stored.Marshal(), key.Marshal()) {
			return nil
		}
		known = append(known, knownhosts.KnownKey{Key: stored, Filename: keys.path, Line: index + 1})
	}
	return &knownhosts.KeyError{Want: known}
}

// OpenSSHKnownHostsFiles: a page has no OpenSSH known_hosts of its own.
func OpenSSHKnownHostsFiles() []string { return nil }

// newToOpenSSH: a page has no OpenSSH known_hosts of its own.
func newToOpenSSH([]string, string, net.Addr, ssh.PublicKey) bool { return true }

// openSSHAlgorithms: a page has no OpenSSH known_hosts of its own.
func openSSHAlgorithms([]string, string) []string { return nil }

// sameTypeKeys returns the keys of key's type on record for hostname that
// are not key.
func (keys *hostKeys) sameTypeKeys(hostname string, _ net.Addr, key ssh.PublicKey) []knownhosts.KnownKey {
	var mismatch *knownhosts.KeyError
	if errors.As(keys.check(hostname, key), &mismatch) {
		return mismatch.Want
	}
	return nil
}

// hostPatternsWild reports whether any pattern is a wildcard or a negation.
func hostPatternsWild(patterns []string) bool {
	for _, pattern := range patterns {
		if strings.ContainsAny(pattern, "*?!") {
			return true
		}
	}
	return false
}

func hostPatternMatches(patterns []string, host string) bool {
	for _, pattern := range patterns {
		if pattern == host || hashedHostMatches(pattern, host) {
			return true
		}
	}
	return false
}

// remember appends key as trusted for hostname.
func (keys *hostKeys) remember(hostname string, key ssh.PublicKey) error {
	keys.mu.Lock()
	previous := slices.Clone(keys.lines)
	keys.lines = append(keys.lines, knownhosts.Line([]string{knownhosts.Normalize(hostname)}, key))
	lines := slices.Clone(keys.lines)
	keys.mu.Unlock()
	if err := keys.persist(lines); err != nil {
		keys.rollbackRemember(previous)
		return err
	}
	return nil
}

// rememberNew appends key for hostname if no record holds a key of any type
// for it, and reports whether key is trusted: it was added, or is on record.
// The store matches only exact and hashed names, so a record with a wildcard
// or negated pattern, which might cover the host, and a revoked key leave the
// decision to the user.
func (keys *hostKeys) rememberNew(hostname string, _ net.Addr, key ssh.PublicKey) (bool, error) {
	want := knownhosts.Normalize(hostname)
	keys.mu.Lock()
	if !keys.loaded {
		keys.mu.Unlock()
		return false, nil
	}
	for _, line := range keys.lines {
		marker, hosts, stored, _, _, err := ssh.ParseKnownHosts([]byte(line))
		if err != nil {
			continue
		}
		if marker == "revoked" && bytes.Equal(stored.Marshal(), key.Marshal()) || marker == "" && hostPatternsWild(hosts) {
			keys.mu.Unlock()
			return false, nil
		}
		if marker != "" || !hostPatternMatches(hosts, want) {
			continue
		}
		keys.mu.Unlock()
		return bytes.Equal(stored.Marshal(), key.Marshal()), nil
	}
	previous := slices.Clone(keys.lines)
	keys.lines = append(keys.lines, knownhosts.Line([]string{want}, key))
	lines := slices.Clone(keys.lines)
	keys.mu.Unlock()
	if err := keys.persist(lines); err != nil {
		keys.rollbackRemember(previous)
		return false, err
	}
	return true, nil
}

// rollbackRemember restores the records when the relay refused to save them.
func (keys *hostKeys) rollbackRemember(previous []string) {
	keys.mu.Lock()
	keys.lines = previous
	keys.mu.Unlock()
}

// rememberReplacing replaces the plain records of key's type for hostname.
func (keys *hostKeys) rememberReplacing(hostname string, key ssh.PublicKey) error {
	keys.mu.Lock()
	previous := slices.Clone(keys.lines)
	host := knownhosts.Normalize(hostname)
	kept := keys.lines[:0]
	for _, line := range keys.lines {
		line = removeHostFromRecord(line, host, key.Type())
		if line == "" {
			continue
		}
		kept = append(kept, line)
	}
	keys.lines = append(kept, knownhosts.Line([]string{host}, key))
	lines := slices.Clone(keys.lines)
	keys.mu.Unlock()
	if err := keys.persist(lines); err != nil {
		keys.rollbackRemember(previous)
		return err
	}
	return nil
}

// algorithms lists the key types already trusted for hostname.
func (keys *hostKeys) algorithms(hostname string) []string {
	want := knownhosts.Normalize(hostname)
	keys.mu.Lock()
	defer keys.mu.Unlock()
	var algorithms []string
	for _, line := range keys.lines {
		marker, hosts, key, _, _, err := ssh.ParseKnownHosts([]byte(line))
		if err != nil || marker != "" || !hostPatternMatches(hosts, want) {
			continue
		}
		for _, algorithm := range algorithmsFor(key.Type()) {
			if !slices.Contains(algorithms, algorithm) {
				algorithms = append(algorithms, algorithm)
			}
		}
	}
	return algorithms
}

// TrustedHostRecords returns nothing on the browser target: the records live in
// memory, and there is no OpenSSH client in the page to hand them to.
func TrustedHostRecords(string, string) []string { return nil }
