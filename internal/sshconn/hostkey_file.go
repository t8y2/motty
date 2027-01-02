//go:build !js

package sshconn

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// knownHostsWriteMu serializes this process's writes to known-hosts files. A
// replacement reads, rewrites and renames the file, so an append that ran
// between its read and its rename would otherwise be lost.
var knownHostsWriteMu sync.Mutex

// hostKeys is the app-owned known-hosts file, in OpenSSH format so the user
// can read or edit it.
type hostKeys struct {
	path     string
	callback ssh.HostKeyCallback
}

func newHostKeys(path string) (*hostKeys, error) {
	if path == "" {
		return nil, errors.New("sshconn: no known-hosts file configured")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("sshconn: known-hosts directory: %w", err)
	}
	// knownhosts.New needs the file to exist.
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("sshconn: known-hosts file: %w", err)
	}
	file.Close()
	callback, err := knownhosts.New(path)
	if err != nil {
		return nil, fmt.Errorf("sshconn: read known hosts: %w", err)
	}
	return &hostKeys{path: path, callback: callback}, nil
}

// remember appends key as trusted for hostname.
func (keys *hostKeys) remember(hostname string, key ssh.PublicKey) error {
	knownHostsWriteMu.Lock()
	defer knownHostsWriteMu.Unlock()
	return keys.rememberLocked(hostname, key)
}

// rememberNew appends key for hostname if the file, read again now, still
// holds no key of any type for it, and reports whether key is trusted: it was
// added, or another connection added the same key meanwhile.
func (keys *hostKeys) rememberNew(hostname string, remote net.Addr, key ssh.PublicKey) (bool, error) {
	knownHostsWriteMu.Lock()
	defer knownHostsWriteMu.Unlock()
	callback, err := knownhosts.NewStrict(keys.path)
	if err != nil {
		return false, err
	}
	err = callback(hostname, knownHostsRemote(remote), key)
	if err == nil {
		return true, nil
	}
	var mismatch *knownhosts.KeyError
	if !errors.As(err, &mismatch) || len(mismatch.Want) > 0 {
		return false, nil
	}
	if err := keys.rememberLocked(hostname, key); err != nil {
		return false, err
	}
	return true, nil
}

// OpenSSHKnownHostsFiles are the known_hosts files OpenSSH reads by default:
// the user's and the system's.
func OpenSSHKnownHostsFiles() []string {
	var paths []string
	if home, err := os.UserHomeDir(); err == nil {
		paths = append(paths, filepath.Join(home, ".ssh", "known_hosts"), filepath.Join(home, ".ssh", "known_hosts2"))
	}
	system := "/etc/ssh"
	if runtime.GOOS == "windows" {
		data := os.Getenv("ProgramData")
		if !filepath.IsAbs(data) {
			return paths
		}
		system = filepath.Join(data, "ssh")
	}
	return append(paths, filepath.Join(system, "ssh_known_hosts"), filepath.Join(system, "ssh_known_hosts2"))
}

// newToOpenSSH reports whether the OpenSSH known_hosts files at paths hold
// nothing against key for hostname: each is absent, has no record for the
// host, or has this very key. A host one knows by another key, a key one
// revokes, or a file that cannot be read, is not new.
func newToOpenSSH(paths []string, hostname string, remote net.Addr, key ssh.PublicKey) bool {
	for _, path := range paths {
		if _, err := os.Stat(path); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return false
		}
		callback, err := knownhosts.NewStrict(path)
		if err != nil {
			return false
		}
		// OpenSSH writes and looks names up in lower case.
		err = callback(strings.ToLower(hostname), knownHostsRemote(remote), key)
		var mismatch *knownhosts.KeyError
		if err != nil && !(errors.As(err, &mismatch) && len(mismatch.Want) == 0) {
			return false
		}
	}
	return true
}

// openSSHAlgorithms lists the host key types OpenSSH's files at paths hold
// for hostname, hashed and pattern entries included: knownhosts lists every
// type it has for a host when shown a key it has not.
func openSSHAlgorithms(paths []string, hostname string) []string {
	var algorithms []string
	for _, path := range paths {
		if _, err := os.Stat(path); err != nil {
			continue
		}
		callback, err := knownhosts.New(path)
		if err != nil {
			continue
		}
		for _, algorithm := range knownHostAlgorithms(callback, strings.ToLower(hostname)) {
			if !slices.Contains(algorithms, algorithm) {
				algorithms = append(algorithms, algorithm)
			}
		}
	}
	return algorithms
}

// hostKeyProbe is a key no file holds, shown to a known_hosts check to learn
// what it does hold. Its empty wire encoding cannot occur in a parsed key.
type hostKeyProbe struct{}

func (hostKeyProbe) Type() string                        { return "sshconn-probe" }
func (hostKeyProbe) Marshal() []byte                     { return nil }
func (hostKeyProbe) Verify([]byte, *ssh.Signature) error { return errors.New("sshconn: probe key") }

func knownHostAlgorithms(callback ssh.HostKeyCallback, hostname string) []string {
	if _, _, err := net.SplitHostPort(hostname); err != nil {
		hostname = net.JoinHostPort(strings.Trim(hostname, "[]"), "22")
	}
	var mismatch *knownhosts.KeyError
	if !errors.As(callback(hostname, &net.TCPAddr{IP: net.IPv4zero}, hostKeyProbe{}), &mismatch) {
		return nil
	}
	var algorithms []string
	for _, known := range mismatch.Want {
		for _, algorithm := range algorithmsFor(known.Key.Type()) {
			if !slices.Contains(algorithms, algorithm) {
				algorithms = append(algorithms, algorithm)
			}
		}
	}
	return algorithms
}

// sameTypeKeys reads the file again and returns the keys of key's type on file
// for hostname that are not key.
func (keys *hostKeys) sameTypeKeys(hostname string, remote net.Addr, key ssh.PublicKey) []knownhosts.KnownKey {
	callback, err := knownhosts.New(keys.path)
	if err != nil {
		return nil
	}
	var mismatch *knownhosts.KeyError
	if !errors.As(callback(hostname, knownHostsRemote(remote), key), &mismatch) {
		return nil
	}
	var same []knownhosts.KnownKey
	for _, known := range mismatch.Want {
		if known.Key.Type() == key.Type() {
			same = append(same, known)
		}
	}
	return same
}

// rememberLocked appends key; the caller holds knownHostsWriteMu.
func (keys *hostKeys) rememberLocked(hostname string, key ssh.PublicKey) error {
	file, err := os.OpenFile(keys.path, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	line := knownhosts.Line([]string{knownhosts.Normalize(hostname)}, key)
	if _, err := fmt.Fprintln(file, line); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}

// rememberReplacing removes the plain records for hostname that hold a key of
// key's type, then appends key. Records for other hosts, other key types and
// the @cert-authority and @revoked markers stay. The file is replaced
// atomically, so a reader never sees half a rewrite.
func (keys *hostKeys) rememberReplacing(hostname string, key ssh.PublicKey) error {
	knownHostsWriteMu.Lock()
	defer knownHostsWriteMu.Unlock()

	data, err := os.ReadFile(keys.path)
	if err != nil {
		return err
	}
	host := knownhosts.Normalize(hostname)
	kept := make([]byte, 0, len(data)+128)
	for _, line := range strings.SplitAfter(string(data), "\n") {
		if line == "" {
			continue
		}
		body := strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		marker, hosts, known, _, _, err := ssh.ParseKnownHosts([]byte(body))
		if err == nil && marker == "" && known.Type() == key.Type() {
			patterns := strings.Join(hosts, ",")
			hosts = slices.DeleteFunc(hosts, func(pattern string) bool {
				return pattern == host || hashedHostMatches(pattern, host)
			})
			if len(hosts) == 0 {
				continue
			}
			line = strings.Replace(line, patterns, strings.Join(hosts, ","), 1)
		}
		kept = append(kept, line...)
	}
	if len(kept) > 0 && kept[len(kept)-1] != '\n' {
		kept = append(kept, '\n')
	}
	kept = append(kept, knownhosts.Line([]string{host}, key)...)
	kept = append(kept, '\n')
	return writeFileAtomic(keys.path, kept)
}

// algorithms lists the host-key algorithms to offer for hostname: the types
// already on file, so a server that also has other key types is checked
// against the one the user trusted instead of looking changed. Nil means the
// host is new and any algorithm is fine.
func (keys *hostKeys) algorithms(hostname string) []string {
	callback, err := knownhosts.New(keys.path)
	if err != nil {
		return nil
	}
	return knownHostAlgorithms(callback, hostname)
}

// writeFileAtomic writes data to a temporary file beside path and renames it
// over path, keeping the file's 0600 mode.
func writeFileAtomic(path string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".known_hosts-*")
	if err != nil {
		return err
	}
	name := file.Name()
	fail := func(err error) error {
		file.Close()
		os.Remove(name)
		return err
	}
	if err := file.Chmod(0o600); err != nil {
		return fail(err)
	}
	if _, err := file.Write(data); err != nil {
		return fail(err)
	}
	if err := file.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}

// TrustedHostRecords returns the lines of the known-hosts file at path that
// record a verdict for address (a dial address, "host" or "host:port"): the
// trusted keys and the @revoked ones. A caller hands these records to an
// OpenSSH client elsewhere, and OpenSSH refuses a key that has a revoked
// record even while a plain record for it remains, so the revocations must
// travel with the trust. @cert-authority lines are not returned: trusting a
// certificate stores the certificate itself as the known key for the address,
// and comments stay out because a copy needs no annotation.
func TrustedHostRecords(path, address string) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	want := knownhosts.Normalize(address)
	var records []string
	for _, line := range strings.Split(string(data), "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		marker, hosts, _, _, _, err := ssh.ParseKnownHosts([]byte(line))
		// The parser reports the marker without its '@' sigil; accept both.
		if err != nil || (marker != "" && strings.TrimPrefix(marker, "@") != "revoked") {
			continue
		}
		for _, pattern := range hosts {
			if pattern == want || hashedHostMatches(pattern, want) {
				records = append(records, strings.TrimRight(line, "\r"))
				break
			}
		}
	}
	return records
}
