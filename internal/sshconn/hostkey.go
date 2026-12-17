package sshconn

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"strings"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// plainRecordFor is whether line is a trusted record, with no marker, for host
// and a key of keyType. A hashed host pattern is matched the way OpenSSH
// matches it, so an imported hashed record is replaced instead of duplicated.
func plainRecordFor(line, host, keyType string) bool {
	marker, hosts, known, _, _, err := ssh.ParseKnownHosts([]byte(line))
	if err != nil || marker != "" || known.Type() != keyType {
		return false
	}
	for _, pattern := range hosts {
		if pattern == host || hashedHostMatches(pattern, host) {
			return true
		}
	}
	return false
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
// connection, as OpenSSH treats it, not a rotation alarm.
func (conn *Conn) verifyHostKey(keys *hostKeys, hostname string, remote net.Addr, key ssh.PublicKey) error {
	err := keys.callback(hostname, knownHostsRemote(remote), key)
	if err == nil {
		return nil
	}
	var mismatch *knownhosts.KeyError
	if !errors.As(err, &mismatch) {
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
