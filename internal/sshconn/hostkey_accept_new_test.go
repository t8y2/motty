package sshconn

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func newTestHostKey(t *testing.T) ssh.PublicKey {
	t.Helper()
	public, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// accept-new saves a first connection's key without asking.
func TestAcceptNewHostKeySavesAFirstKeyWithoutAsking(t *testing.T) {
	key := newTestHostKey(t)
	path := filepath.Join(t.TempDir(), "known_hosts")
	keys, err := newHostKeys(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // a prompt would fail at once
	conn := Conn{ctx: ctx}
	remote := &net.TCPAddr{IP: net.ParseIP("192.0.2.7"), Port: 22}
	if err := conn.verifyHostKey(keys, "new.example:22", remote, key, true); err != nil {
		t.Fatalf("verifyHostKey = %v", err)
	}
	if conn.status.Phase != PhaseAuthenticating {
		t.Fatalf("phase = %v, want authenticating", conn.status.Phase)
	}
	reloaded, err := newHostKeys(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := reloaded.callback("new.example:22", remote, key); err != nil {
		t.Fatalf("the accepted key was not saved: %v", err)
	}
}

// accept-new never replaces a key on file: a changed key still asks.
func TestAcceptNewHostKeyStillAsksForAChangedKey(t *testing.T) {
	oldKey, newKey := newTestHostKey(t), newTestHostKey(t)
	path := filepath.Join(t.TempDir(), "known_hosts")
	line := knownhosts.Line([]string{knownhosts.Normalize("old.example:22")}, oldKey) + "\n"
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	keys, err := newHostKeys(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	conn := Conn{ctx: ctx}
	remote := &net.TCPAddr{IP: net.ParseIP("192.0.2.8"), Port: 22}
	if err := conn.verifyHostKey(keys, "old.example:22", remote, newKey, true); !errors.Is(err, ErrCanceled) {
		t.Fatalf("verifyHostKey = %v, want the prompt (canceled here)", err)
	}
	if conn.status.Phase != PhaseHostKeyPrompt || !conn.status.HostKey.Changed {
		t.Fatalf("status = %+v, want a changed-key prompt", conn.status)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != line {
		t.Fatalf("known_hosts changed: %q", data)
	}
}

func TestAcceptNewHostKeyIsChosenPerEndpoint(t *testing.T) {
	jump := Endpoint{Host: "jump.example", Port: 22, User: "u"}
	conn := Conn{config: Config{Host: "target.example", Port: 22, User: "u", AcceptNewHostKeys: true,
		EndpointAcceptNewHostKeys: map[Endpoint]bool{jump: false}}}
	if !conn.acceptNewHostKeyFor(Endpoint{Host: "target.example", Port: 22, User: "u"}) {
		t.Error("the target does not accept new keys")
	}
	if conn.acceptNewHostKeyFor(jump) {
		t.Error("the jump accepts new keys against its own entry")
	}
	if conn.acceptNewHostKeyFor(Endpoint{Host: "other.example", Port: 22, User: "u"}) {
		t.Error("an endpoint outside the route accepts new keys")
	}
}

// A host with a key of another type on file is no first connection: a server
// that offers only a new type still asks.
func TestAcceptNewHostKeyAsksWhenAnotherTypeIsOnFile(t *testing.T) {
	known := newTestHostKey(t)
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	offered, err := ssh.NewPublicKey(&private.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "known_hosts")
	line := knownhosts.Line([]string{knownhosts.Normalize("typed.example:22")}, known) + "\n"
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	keys, err := newHostKeys(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	conn := Conn{ctx: ctx}
	remote := &net.TCPAddr{IP: net.ParseIP("192.0.2.9"), Port: 22}
	if err := conn.verifyHostKey(keys, "typed.example:22", remote, offered, true); !errors.Is(err, ErrCanceled) {
		t.Fatalf("verifyHostKey = %v, want the prompt (canceled here)", err)
	}
	if data, _ := os.ReadFile(path); string(data) != line {
		t.Fatalf("known_hosts changed: %q", data)
	}
}

// A host certificate is never trusted unasked, whatever the file says of it.
func TestAcceptNewHostKeyAsksForACertificate(t *testing.T) {
	_, caPrivate, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(caPrivate)
	if err != nil {
		t.Fatal(err)
	}
	cert := &ssh.Certificate{Key: newTestHostKey(t), CertType: ssh.HostCert, ValidPrincipals: []string{"cert.example"}, ValidBefore: ssh.CertTimeInfinity}
	if err := cert.SignCert(rand.Reader, signer); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "known_hosts")
	keys, err := newHostKeys(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	conn := Conn{ctx: ctx}
	remote := &net.TCPAddr{IP: net.ParseIP("192.0.2.10"), Port: 22}
	if err := conn.verifyHostKey(keys, "cert.example:22", remote, cert, true); !errors.Is(err, ErrCanceled) {
		t.Fatalf("verifyHostKey = %v, want the prompt (canceled here)", err)
	}
	if data, _ := os.ReadFile(path); len(data) != 0 {
		t.Fatalf("known_hosts changed: %q", data)
	}
}

// Two connections to one new host race to save their keys: the second sees
// the first's and asks rather than adding its own.
func TestAcceptNewHostKeyRechecksTheFileBeforeSaving(t *testing.T) {
	first, second := newTestHostKey(t), newTestHostKey(t)
	path := filepath.Join(t.TempDir(), "known_hosts")
	keys, err := newHostKeys(path)
	if err != nil {
		t.Fatal(err)
	}
	stale, err := newHostKeys(path) // loaded before the first key was saved
	if err != nil {
		t.Fatal(err)
	}
	remote := &net.TCPAddr{IP: net.ParseIP("192.0.2.11"), Port: 22}
	if added, err := keys.rememberNew("race.example:22", remote, first); !added || err != nil {
		t.Fatalf("first rememberNew = %t, %v", added, err)
	}
	if added, err := stale.rememberNew("race.example:22", remote, second); added || err != nil {
		t.Fatalf("second rememberNew = %t, %v, want refused", added, err)
	}
	if added, err := stale.rememberNew("race.example:22", remote, first); !added || err != nil {
		t.Fatalf("the saved key again = %t, %v, want trusted", added, err)
	}
}

// accept-new does not trust a host the user's OpenSSH knows by another key.
func TestAcceptNewHostKeyAsksWhenOpenSSHKnowsTheHost(t *testing.T) {
	pinned, offered := newTestHostKey(t), newTestHostKey(t)
	dir := t.TempDir()
	openssh := filepath.Join(dir, "openssh_known_hosts")
	line := knownhosts.Line([]string{knownhosts.Normalize("pinned.example:22")}, pinned) + "\n"
	if err := os.WriteFile(openssh, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	remote := &net.TCPAddr{IP: net.ParseIP("192.0.2.12"), Port: 22}
	if newToOpenSSH([]string{openssh}, "pinned.example:22", remote, offered) {
		t.Fatal("a host OpenSSH knows by another key reads as new")
	}
	if !newToOpenSSH([]string{openssh}, "pinned.example:22", remote, pinned) || !newToOpenSSH([]string{openssh}, "other.example:22", remote, offered) ||
		!newToOpenSSH([]string{filepath.Join(dir, "absent")}, "pinned.example:22", remote, offered) {
		t.Fatal("the pinned key, another host or a missing file reads as known")
	}

	path := filepath.Join(dir, "known_hosts")
	keys, err := newHostKeys(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	conn := Conn{ctx: ctx, config: Config{OpenSSHKnownHosts: []string{openssh}}}
	if err := conn.verifyHostKey(keys, "pinned.example:22", remote, offered, true); !errors.Is(err, ErrCanceled) {
		t.Fatalf("verifyHostKey = %v, want the prompt (canceled here)", err)
	}
}

// A key that cannot be saved is offered to the user rather than failing the
// connection.
func TestAcceptNewHostKeyAsksWhenTheKeyCannotBeSaved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "known_hosts")
	keys, err := newHostKeys(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	conn := Conn{ctx: ctx}
	remote := &net.TCPAddr{IP: net.ParseIP("192.0.2.13"), Port: 22}
	if err := conn.verifyHostKey(keys, "unsaved.example:22", remote, newTestHostKey(t), true); !errors.Is(err, ErrCanceled) {
		t.Fatalf("verifyHostKey = %v, want the prompt (canceled here)", err)
	}
}

// OpenSSH's key types for a host Motty has none for are offered first, so a
// server that also has others presents the one OpenSSH trusts.
func TestAcceptNewHostKeyOffersOpenSSHKeyTypesFirst(t *testing.T) {
	dir := t.TempDir()
	openssh := filepath.Join(dir, "openssh_known_hosts")
	line := knownhosts.Line([]string{knownhosts.Normalize("typed.example:22")}, newTestHostKey(t)) + "\n"
	if err := os.WriteFile(openssh, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	keys, err := newHostKeys(filepath.Join(dir, "known_hosts"))
	if err != nil {
		t.Fatal(err)
	}
	endpoint := Endpoint{Host: "typed.example", Port: 22, User: "u"}
	conn := Conn{config: Config{Host: "typed.example", Port: 22, User: "u", OpenSSHKnownHosts: []string{openssh}}}
	if got := conn.knownAlgorithms(keys, "typed.example:22", endpoint); len(got) != 0 {
		t.Fatalf("without accept-new: %v, want none", got)
	}
	conn.config.AcceptNewHostKeys = true
	if got := conn.knownAlgorithms(keys, "typed.example:22", endpoint); len(got) == 0 || got[0] != ssh.KeyAlgoED25519 {
		t.Fatalf("with accept-new: %v, want OpenSSH's ed25519 first", got)
	}
}

// When another connection saved a key first, the prompt warns of a changed key.
func TestAcceptNewHostKeyPromptShowsAKeySavedMeanwhile(t *testing.T) {
	saved, offered := newTestHostKey(t), newTestHostKey(t)
	path := filepath.Join(t.TempDir(), "known_hosts")
	keys, err := newHostKeys(path)
	if err != nil {
		t.Fatal(err)
	}
	other, err := newHostKeys(path)
	if err != nil {
		t.Fatal(err)
	}
	remote := &net.TCPAddr{IP: net.ParseIP("192.0.2.14"), Port: 22}
	if added, err := other.rememberNew("race.example:22", remote, saved); !added || err != nil {
		t.Fatalf("rememberNew = %t, %v", added, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	conn := Conn{ctx: ctx}
	if err := conn.verifyHostKey(keys, "race.example:22", remote, offered, true); !errors.Is(err, ErrCanceled) {
		t.Fatalf("verifyHostKey = %v, want the prompt (canceled here)", err)
	}
	if !conn.status.HostKey.Changed || len(conn.status.HostKey.Known) != 1 || conn.status.HostKey.Known[0] != ssh.FingerprintSHA256(saved) {
		t.Fatalf("prompt = %+v, want a changed key showing the one saved", conn.status.HostKey)
	}
}

// Hashed OpenSSH entries, as Debian and Ubuntu write them, name their types too.
func TestOpenSSHKeyTypesIncludeHashedEntries(t *testing.T) {
	openssh := filepath.Join(t.TempDir(), "openssh_known_hosts")
	line := knownhosts.Line([]string{knownhosts.HashHostname(knownhosts.Normalize("hashed.example:22"))}, newTestHostKey(t)) + "\n"
	if err := os.WriteFile(openssh, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := openSSHAlgorithms([]string{openssh}, "hashed.example:22"); len(got) == 0 || got[0] != ssh.KeyAlgoED25519 {
		t.Fatalf("openSSHAlgorithms = %v, want ed25519", got)
	}
	if got := openSSHAlgorithms([]string{openssh}, "other.example:22"); len(got) != 0 {
		t.Fatalf("other host: %v, want none", got)
	}
}

// OpenSSH keeps names in lower case; a host typed in capitals is the same host.
func TestNewToOpenSSHIgnoresCase(t *testing.T) {
	openssh := filepath.Join(t.TempDir(), "openssh_known_hosts")
	line := knownhosts.Line([]string{knownhosts.Normalize("server.example:22")}, newTestHostKey(t)) + "\n"
	if err := os.WriteFile(openssh, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	remote := &net.TCPAddr{IP: net.ParseIP("192.0.2.15"), Port: 22}
	if newToOpenSSH([]string{openssh}, "Server.Example:22", remote, newTestHostKey(t)) {
		t.Fatal("a host OpenSSH knows by another key, typed in capitals, was taken as new")
	}
	if got := openSSHAlgorithms([]string{openssh}, "Server.Example:22"); len(got) == 0 {
		t.Fatal("no key types for a host typed in capitals")
	}
}
