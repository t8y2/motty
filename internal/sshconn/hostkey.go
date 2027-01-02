package sshconn

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// removeHostFromRecord removes host from a plain record of keyType, keeping
// other hosts and the line's formatting. If a remaining pattern still matches
// host, host is negated so the old key is no longer trusted for it. An empty
// result drops the record. Hashed host patterns are matched the way OpenSSH
// matches them.
func removeHostFromRecord(line, host, keyType string) string {
	marker, hosts, known, _, _, err := ssh.ParseKnownHosts([]byte(line))
	if err != nil || marker != "" || known.Type() != keyType {
		return line
	}
	lowerHost := strings.ToLower(host)
	matches := func(patterns []string) (asGiven, lower bool) {
		asGiven = hostPatternMatches(patterns, host)
		if len(patterns) > 0 && strings.HasPrefix(patterns[0], "|") {
			if lowerHost != host {
				lower = hostPatternMatches(patterns, lowerHost)
			}
			return asGiven, lower
		}
		lowerPatterns := make([]string, len(patterns))
		for i, pattern := range patterns {
			lowerPatterns[i] = strings.ToLower(pattern)
		}
		lower = hostPatternMatches(lowerPatterns, lowerHost)
		return asGiven, lower
	}
	asGiven, lower := matches(hosts)
	if !asGiven && !lower {
		return line
	}
	if len(hosts) == 1 && strings.HasPrefix(hosts[0], "|") {
		return ""
	}
	wantHost, wantPort, ok := parseTargetHost(host)
	if !ok {
		return line
	}
	patterns := strings.Join(hosts, ",")
	hosts = slices.DeleteFunc(hosts, func(pattern string) bool {
		patHost, patPort, negate, ok := parseHostPattern(pattern)
		return ok && !negate && patPort == wantPort && strings.EqualFold(patHost, wantHost)
	})
	hasPositive := slices.ContainsFunc(hosts, func(pattern string) bool {
		_, _, negate, ok := parseHostPattern(pattern)
		return ok && !negate
	})
	if !hasPositive {
		return ""
	}
	asGiven, lower = matches(hosts)
	// asGiven covers a negation written in another case, which the matcher that
	// reads this file does not apply to host.
	if lower || asGiven && host == lowerHost {
		hosts = append(hosts, "!"+lowerHost)
	}
	if asGiven && host != lowerHost {
		hosts = append(hosts, "!"+host)
	}
	return strings.Replace(line, patterns, strings.Join(hosts, ","), 1)
}

// hostPatternMatches reports whether a known_hosts host list matches host
// using OpenSSH's hashed, wildcard, negation and [host]:port rules.
func hostPatternMatches(patterns []string, host string) bool {
	if len(patterns) == 0 {
		return false
	}
	if strings.HasPrefix(patterns[0], "|") {
		return len(patterns) == 1 && hashedHostMatches(patterns[0], host)
	}
	wantHost, wantPort, ok := parseTargetHost(host)
	if !ok {
		return false
	}
	matched := false
	for _, raw := range patterns {
		if raw == "" {
			continue
		}
		patHost, patPort, negate, ok := parseHostPattern(raw)
		if !ok {
			return false
		}
		if patPort == wantPort && matchWildcard(patHost, wantHost) {
			if negate {
				return false
			}
			matched = true
		}
	}
	return matched
}

func parseHostPattern(pattern string) (host, port string, negate, ok bool) {
	if strings.HasPrefix(pattern, "!") {
		negate = true
		pattern = pattern[1:]
	}
	host, port, ok = parseTargetHost(pattern)
	return host, port, negate, ok
}

func parseTargetHost(host string) (name, port string, ok bool) {
	if host == "" {
		return "", "", false
	}
	if host[0] == '[' {
		h, p, err := net.SplitHostPort(host)
		if err != nil {
			return "", "", false
		}
		return h, p, true
	}
	if h, p, err := net.SplitHostPort(host); err == nil {
		return h, p, true
	}
	return host, "22", true
}

// matchWildcard reports whether pattern matches s using OpenSSH's * and ?
// wildcards, which match across dots.
func matchWildcard(pattern, s string) bool {
	pi, si := 0, 0
	star, retry := -1, 0
	for si < len(s) {
		switch {
		case pi < len(pattern) && (pattern[pi] == '?' || pattern[pi] == s[si]):
			pi++
			si++
		case pi < len(pattern) && pattern[pi] == '*':
			star = pi
			retry = si
			pi++
		case star >= 0:
			pi = star + 1
			retry++
			si = retry
		default:
			return false
		}
	}
	for pi < len(pattern) && pattern[pi] == '*' {
		pi++
	}
	return pi == len(pattern)
}

// hashedHostMatches is whether pattern is |1|salt|hash of host.
func hashedHostMatches(pattern, host string) bool {
	parts := strings.Split(pattern, "|")
	if len(parts) != 4 || parts[0] != "" || parts[1] != "1" {
		return false
	}
	salt, err := base64.StdEncoding.DecodeString(parts[2])
	if err != nil {
		return false
	}
	want, err := base64.StdEncoding.DecodeString(parts[3])
	if err != nil {
		return false
	}
	mac := hmac.New(sha1.New, salt)
	mac.Write([]byte(host))
	return hmac.Equal(mac.Sum(nil), want)
}

// algorithmsFor maps a stored key type to the signature algorithms a server
// uses for it. RSA keys sign with the SHA-2 variants nowadays, but a server that
// predates RFC 8332 can only sign the same key as ssh-rsa; the library offers
// that last for a new host, so the host stays reachable once its key is saved.
func algorithmsFor(keyType string) []string {
	if keyType == ssh.KeyAlgoRSA {
		return []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSA}
	}
	return []string{keyType}
}

// knownHostsRemote returns remote in a form the knownhosts check can parse.
// The check always parses remote.String(), even when it already has the dial
// hostname, and net.SplitHostPort reads the first ']' as the end of the
// address. Windows reports an IPv6 link-local zone as the network adapter's
// friendly name, and names such as "Example VPN Adapter [0123456789abcdef]"
// contain brackets, so that parse fails and the handshake ends before the
// known-hosts lookup. The check discards the parsed remote when the hostname
// is present, so dropping the zone here does not change what is matched.
func knownHostsRemote(remote net.Addr) net.Addr {
	if _, _, err := net.SplitHostPort(remote.String()); err == nil {
		return remote
	}
	tcp, ok := remote.(*net.TCPAddr)
	if !ok || tcp.Zone == "" {
		return remote
	}
	withoutZone := *tcp
	withoutZone.Zone = ""
	return &withoutZone
}

// verifyHostKey is the ssh.HostKeyCallback: known keys pass, and a new or
// changed key waits for the user. A changed key is one whose address has a
// trusted key of the same type; a key of a type never stored is a first
// connection, as OpenSSH treats it, not a rotation alarm. With acceptNew a
// first connection's key is saved without asking, as OpenSSH's
// StrictHostKeyChecking accept-new does; a changed key still asks.
// knownAlgorithms are the host key types to offer address first: those on
// file for it, or, for a host Motty has no key for whose first key would be
// saved unasked, those OpenSSH's files hold for it.
func (conn *Conn) knownAlgorithms(known *hostKeys, address string, endpoint Endpoint) []string {
	algorithms := known.algorithms(address)
	if len(algorithms) == 0 && conn.acceptNewHostKeyFor(endpoint) {
		algorithms = openSSHAlgorithms(conn.config.OpenSSHKnownHosts, address)
	}
	return algorithms
}

func (conn *Conn) verifyHostKey(keys *hostKeys, hostname string, remote net.Addr, key ssh.PublicKey, acceptNew bool) error {
	err := keys.callback(hostname, knownHostsRemote(remote), key)
	if err == nil {
		return nil
	}
	var mismatch *knownhosts.KeyError
	unknown := errors.As(err, &mismatch) && len(mismatch.Want) == 0
	if mismatch == nil {
		// A host certificate with no matching certificate authority on file is
		// an unknown key, as OpenSSH treats it: prompt with the certificate's
		// own fingerprint instead of failing the handshake. Trusting it saves
		// the certificate itself as the known key for the address.
		if !strings.HasSuffix(key.Type(), "-cert-v01@openssh.com") {
			return err
		}
		mismatch = &knownhosts.KeyError{}
	}
	info := HostKeyInfo{
		Address:     hostname,
		Type:        key.Type(),
		Fingerprint: ssh.FingerprintSHA256(key),
		File:        keys.path,
	}
	for _, known := range mismatch.Want {
		if known.Key.Type() != key.Type() {
			continue
		}
		info.Changed = true
		info.Known = append(info.Known, ssh.FingerprintSHA256(known.Key))
	}

	// accept-new trusts only a host with no key on file at all, here or in the
	// user's OpenSSH known_hosts, checked again as the key is written so two
	// connections cannot both add one. A host certificate the file has no
	// authority for, or one it rejected, asks, and so does a key that cannot
	// be saved: the user may still take it for this connection.
	if acceptNew && unknown && !strings.HasSuffix(key.Type(), "-cert-v01@openssh.com") &&
		newToOpenSSH(conn.config.OpenSSHKnownHosts, hostname, remote, key) {
		added, err := keys.rememberNew(hostname, remote, key)
		if err == nil && added {
			info.AutoTrusted = true
			conn.update(func(status *Status) {
				status.Phase = PhaseAuthenticating
				status.HostKey = info
			})
			return nil
		}
		// Another connection may have saved a key meanwhile: the prompt says
		// what is on file now.
		if err == nil {
			info.Changed, info.Known = false, nil
			for _, known := range keys.sameTypeKeys(hostname, remote, key) {
				info.Changed = true
				info.Known = append(info.Known, ssh.FingerprintSHA256(known.Key))
			}
		}
	}

	// A one-shot bastion tunnel is trusted here: its random loopback endpoint
	// has no stable identity to verify, and this launch is the user's consent.
	if conn.config.TrustTunnelHostKey {
		if info.Changed {
			err = keys.rememberReplacing(hostname, key)
		} else {
			err = keys.remember(hostname, key)
		}
		if err != nil {
			return fmt.Errorf("sshconn: remember host key: %w", err)
		}
		conn.update(func(status *Status) { status.Phase = PhaseAuthenticating })
		return nil
	}

	response, err := conn.ask(PhaseHostKeyPrompt, func(status *Status) { status.HostKey = info })
	if err != nil {
		return err
	}
	if !response.accept {
		return ErrHostKeyRejected
	}
	if response.save {
		if info.Changed {
			err = keys.rememberReplacing(hostname, key)
		} else {
			err = keys.remember(hostname, key)
		}
		if err != nil {
			return fmt.Errorf("sshconn: remember host key: %w", err)
		}
	}
	conn.update(func(status *Status) { status.Phase = PhaseAuthenticating })
	return nil
}
