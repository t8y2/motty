package sshconn

import (
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// A Windows IPv6 link-local zone is the network adapter's friendly name, and
// names may contain brackets. knownhosts' check parses the remote address even
// when the dial hostname is present, so a zone the parser cannot read used to
// fail the handshake before the known-hosts lookup.
func TestVerifyHostKeyAcceptsABracketedIPv6Zone(t *testing.T) {
	public, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(t.TempDir(), "known_hosts")
	line := knownhosts.Line([]string{"host.example"}, key) + "\n"
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	keys, err := newHostKeys(path)
	if err != nil {
		t.Fatal(err)
	}

	remote := &net.TCPAddr{
		IP:   net.ParseIP("fe80::1234:5678:9abc:def0"),
		Port: 22,
		Zone: "Example VPN Adapter [0123456789abcdef]",
	}
	if _, _, err := net.SplitHostPort(remote.String()); err == nil {
		t.Fatal("the test address parses; it does not cover a bracketed zone")
	}

	var conn Conn
	if err := conn.verifyHostKey(keys, "host.example:22", remote, key, false); err != nil {
		t.Fatalf("verifyHostKey = %v", err)
	}
}

// A direct copy hands its records to OpenSSH on another machine. The revocation
// policy must travel with the trust: OpenSSH refuses a revoked key even when a
// plain record for the same key is still on file, so @revoked lines are
// exported too. @cert-authority lines are not.
func TestTrustedHostRecordsCarryRevocations(t *testing.T) {
	public, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	trusted := strings.TrimSuffix(knownhosts.Line([]string{"host.example"}, key), "\n")
	revoked := "@revoked " + trusted
	certified := "@cert-authority " + trusted
	path := filepath.Join(t.TempDir(), "known_hosts")
	data := "# a comment\n" + certified + "\n" + trusted + "\n" + revoked + "\n" +
		knownhosts.Line([]string{"elsewhere.example"}, key) + "\n"
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	got := TrustedHostRecords(path, "host.example:22")
	if len(got) != 2 || got[0] != trusted || got[1] != revoked {
		t.Fatalf("records = %q", got)
	}
	if records := TrustedHostRecords(path, "missing.example:22"); records != nil {
		t.Fatalf("records for an unlisted host = %q", records)
	}
}

// A one-shot bastion tunnel (ADR 0041) accepts and saves the endpoint's key
// without asking: its random loopback port has no stable identity to verify.
func TestTrustTunnelHostKeyAcceptsWithoutPrompting(t *testing.T) {
	public, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "known_hosts")
	keys, err := newHostKeys(path)
	if err != nil {
		t.Fatal(err)
	}
	conn := Conn{config: Config{TrustTunnelHostKey: true}}
	remote := &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 63871}
	if err := conn.verifyHostKey(keys, "127.0.0.1:63871", remote, key, false); err != nil {
		t.Fatalf("verifyHostKey = %v", err)
	}
	if conn.status.Phase != PhaseAuthenticating {
		t.Fatalf("phase = %v, want authenticating (a prompt was published)", conn.status.Phase)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), knownhosts.Line([]string{knownhosts.Normalize("127.0.0.1:63871")}, key)) {
		t.Fatalf("trusted key was not saved: %q", data)
	}
}

// With the tunnel flag, a key that differs from the saved one replaces it, the
// way the prompt's "Update and continue" would, still without asking.
func TestTrustTunnelHostKeyReplacesAChangedKey(t *testing.T) {
	oldPublic, _, _ := ed25519.GenerateKey(rand.Reader)
	oldKey, _ := ssh.NewPublicKey(oldPublic)
	newPublic, _, _ := ed25519.GenerateKey(rand.Reader)
	newKey, _ := ssh.NewPublicKey(newPublic)

	path := filepath.Join(t.TempDir(), "known_hosts")
	line := knownhosts.Line([]string{knownhosts.Normalize("127.0.0.1:63871")}, oldKey) + "\n"
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	keys, err := newHostKeys(path)
	if err != nil {
		t.Fatal(err)
	}
	conn := Conn{config: Config{TrustTunnelHostKey: true}}
	remote := &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 63871}
	if err := conn.verifyHostKey(keys, "127.0.0.1:63871", remote, newKey, false); err != nil {
		t.Fatalf("verifyHostKey = %v", err)
	}
	if conn.status.Phase != PhaseAuthenticating {
		t.Fatalf("phase = %v, want authenticating", conn.status.Phase)
	}
	reloaded, err := newHostKeys(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := reloaded.callback("127.0.0.1:63871", remote, newKey); err != nil {
		t.Fatalf("replacement key not trusted: %v", err)
	}
	if err := reloaded.callback("127.0.0.1:63871", remote, oldKey); err == nil {
		t.Fatal("the old key is still trusted after a replacement")
	}
}

// Replacing one host's key in a shared record keeps the other host's trust.
func TestRememberReplacingKeepsOtherHostsInTheSameRecord(t *testing.T) {
	oldKey, newKey := newTestHostKey(t), newTestHostKey(t)
	path := filepath.Join(t.TempDir(), "known_hosts")
	line := knownhosts.Line([]string{"a.example", "b.example"}, oldKey) + "\n"
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	keys, err := newHostKeys(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := keys.rememberReplacing("a.example:22", newKey); err != nil {
		t.Fatal(err)
	}
	reloaded, err := newHostKeys(path)
	if err != nil {
		t.Fatal(err)
	}
	remote := &net.TCPAddr{IP: net.ParseIP("192.0.2.7"), Port: 22}
	if err := reloaded.callback("b.example:22", remote, oldKey); err != nil {
		t.Fatalf("the other host's key is no longer trusted: %v", err)
	}
	if err := reloaded.callback("a.example:22", remote, newKey); err != nil {
		t.Fatalf("the replacement key is not trusted: %v", err)
	}
	if err := reloaded.callback("a.example:22", remote, oldKey); err == nil {
		t.Fatal("the old key is still trusted after a replacement")
	}
	if err := reloaded.callback("b.example:22", remote, newKey); err == nil {
		t.Fatal("the replacement key is trusted for the other host")
	}
}
