package sshconn

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	sshknownhosts "golang.org/x/crypto/ssh/knownhosts"
)

func TestDialContextNeedsAConnectedConn(t *testing.T) {
	conn := &Conn{}
	if stream, err := conn.DialContext(context.Background(), "tcp", "127.0.0.1:80"); err == nil {
		stream.Close()
		t.Fatal("DialContext succeeded without an authenticated client")
	}
}

func TestListenNeedsAConnectedConn(t *testing.T) {
	conn := &Conn{}
	if listener, err := conn.Listen("tcp", "127.0.0.1:8080"); err == nil {
		listener.Close()
		t.Fatal("Listen succeeded without an authenticated client")
	}
}

func TestListenAcceptsRemoteForwardedConnections(t *testing.T) {
	server := startServer(t, func(server *testServer) {
		server.password = "pw"
		server.remote = true
	})
	harness := dial(t, server, nil)
	harness.phase(PhaseHostKeyPrompt)
	harness.conn.TrustHostKey(false)
	harness.phase(PhasePasswordPrompt)
	harness.conn.SubmitPassword("pw")
	harness.phase(PhaseConnected)

	listener, err := harness.conn.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	remote, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	accepted, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(remote, "from remote"); err != nil {
		t.Fatal(err)
	}
	buffer := make([]byte, len("from remote"))
	if _, err := io.ReadFull(accepted, buffer); err != nil || string(buffer) != "from remote" {
		t.Fatalf("accepted read = %q, %v", buffer, err)
	}
	if _, err := io.WriteString(accepted, "from client"); err != nil {
		t.Fatal(err)
	}
	buffer = make([]byte, len("from client"))
	if _, err := io.ReadFull(remote, buffer); err != nil || string(buffer) != "from client" {
		t.Fatalf("remote read = %q, %v", buffer, err)
	}
	_ = accepted.Close()
	_ = remote.Close()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	if connection, err := net.DialTimeout("tcp", listener.Addr().String(), 100*time.Millisecond); err == nil {
		connection.Close()
		t.Fatal("closed remote listener accepted a connection")
	}
}

func TestUnknownHostKeyIsTrustedThenPasswordConnectsAndRemembers(t *testing.T) {
	server := startServer(t, func(s *testServer) { s.password = "s3cret"; s.banner = "Welcome to the test box\n" })
	h := dial(t, server, nil)

	prompt := h.phase(PhaseHostKeyPrompt)
	if prompt.HostKey.Type != "ssh-ed25519" || prompt.HostKey.Fingerprint != ssh.FingerprintSHA256(server.hostKey.PublicKey()) {
		t.Fatalf("host key prompt = %+v", prompt.HostKey)
	}
	if len(prompt.HostKey.Known) != 0 {
		t.Fatalf("a first connection must not list known keys: %+v", prompt.HostKey)
	}
	h.conn.TrustHostKey(true)

	asked := h.phase(PhasePasswordPrompt)
	if asked.Attempt != 1 || len(asked.Questions) != 1 || asked.Questions[0] != (Question{Secret: true}) {
		t.Fatalf("password prompt = attempt %d questions %+v", asked.Attempt, asked.Questions)
	}
	h.conn.SubmitPassword("s3cret")

	connected := h.phase(PhaseConnected)
	if connected.Method != "password" || connected.ServerVersion != "SSH-2.0-GopTest" {
		t.Fatalf("connected status = %+v", connected)
	}
	if !strings.Contains(connected.Banner, "Welcome to the test box") {
		t.Fatalf("banner = %q", connected.Banner)
	}
	if h.conn.Client() == nil {
		t.Fatal("no client once connected")
	}
	if !strings.Contains(h.knownHosts(), "ssh-ed25519") {
		t.Fatalf("trusted key was not remembered: %q", h.knownHosts())
	}
	info, err := os.Stat(h.conn.config.KnownHostsPath)
	if err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("known-hosts file mode = %v, %v; want 0600", info, err)
	}

	again := dial(t, server, func(c *Config) { c.KnownHostsPath = h.conn.config.KnownHostsPath })
	status := again.until("a password prompt without a host-key prompt", func(s Status) bool {
		if s.Phase == PhaseHostKeyPrompt {
			t.Fatal("a remembered host key prompted again")
		}
		return s.Phase == PhasePasswordPrompt
	})
	if status.Attempt != 1 {
		t.Fatalf("attempt = %d", status.Attempt)
	}
}

func TestTrustWithoutSavingLeavesTheFileEmpty(t *testing.T) {
	server := startServer(t, func(s *testServer) { s.password = "pw" })
	h := dial(t, server, nil)
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	h.phase(PhasePasswordPrompt)
	if strings.TrimSpace(h.knownHosts()) != "" {
		t.Fatalf("an unsaved key was written: %q", h.knownHosts())
	}
}

func TestRejectingTheHostKeyFailsWithoutAuthenticating(t *testing.T) {
	server := startServer(t, func(s *testServer) { s.password = "pw" })
	h := dial(t, server, nil)
	h.phase(PhaseHostKeyPrompt)
	h.conn.RejectHostKey()
	failed := h.phase(PhaseFailed)
	if !errors.Is(failed.Err, ErrHostKeyRejected) {
		t.Fatalf("error = %v, want ErrHostKeyRejected", failed.Err)
	}
	if len(server.offered()) != 0 {
		t.Fatalf("credentials were offered to an untrusted server: %v", server.offered())
	}
	if strings.TrimSpace(h.knownHosts()) != "" {
		t.Fatal("a rejected key was remembered")
	}
}

// changedKeyHarness trusts one server key, restarts the server on the same
// port with a different key, and returns the new connection, the trusted file
// and the two public keys.
func changedKeyHarness(t *testing.T) (h *harness, server *testServer, path string, trusted, offered ssh.PublicKey) {
	t.Helper()
	genuine := startServer(t, func(s *testServer) { s.password = "pw" })
	first := dial(t, genuine, nil)
	first.phase(PhaseHostKeyPrompt)
	first.conn.TrustHostKey(true)
	first.phase(PhasePasswordPrompt)
	path = first.conn.config.KnownHostsPath
	first.conn.Close()

	_, port := genuine.host()
	genuine.stop()
	impostor := startServer(t, func(s *testServer) { s.port = port; s.password = "pw" })
	h = dial(t, impostor, func(c *Config) { c.KnownHostsPath = path })
	t.Cleanup(func() {
		h.conn.Close()
		impostor.stop()
	})
	return h, impostor, path, genuine.hostKey.PublicKey(), impostor.hostKey.PublicKey()
}

func TestChangedHostKeyAsksAndUpdateReplacesTheRecord(t *testing.T) {
	h, server, path, trusted, offered := changedKeyHarness(t)
	prompt := h.phase(PhaseHostKeyPrompt)
	if !prompt.HostKey.Changed {
		t.Fatalf("a changed key did not say so: %+v", prompt.HostKey)
	}
	if len(prompt.HostKey.Known) != 1 || prompt.HostKey.Known[0] != ssh.FingerprintSHA256(trusted) ||
		prompt.HostKey.Fingerprint != ssh.FingerprintSHA256(offered) {
		t.Fatalf("fingerprints = %+v", prompt.HostKey)
	}
	if len(server.offered()) != 0 {
		t.Fatal("credentials were offered to a server with a changed key")
	}

	h.conn.TrustHostKey(true)
	h.phase(PhasePasswordPrompt)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	address := net.JoinHostPort(h.conn.config.Host, itoa(h.conn.config.Port))
	oldLine := sshknownhosts.Line([]string{address}, trusted)
	newLine := sshknownhosts.Line([]string{address}, offered)
	if strings.Contains(string(data), oldLine) {
		t.Fatalf("the replaced record stayed: %q", data)
	}
	if !strings.Contains(string(data), newLine) {
		t.Fatalf("the accepted key was not saved: %q", data)
	}
}

func TestChangedHostKeyConnectOnceKeepsTheOldRecord(t *testing.T) {
	h, _, path, _, _ := changedKeyHarness(t)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	h.phase(PhasePasswordPrompt)
	after, _ := os.ReadFile(path)
	if string(after) != string(before) {
		t.Fatal("connecting once modified the known-hosts file")
	}
}

func TestChangedHostKeyRejectedEndsTheConnectionWithoutWriting(t *testing.T) {
	h, _, path, _, _ := changedKeyHarness(t)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	h.phase(PhaseHostKeyPrompt)
	h.conn.RejectHostKey()
	failed := h.phase(PhaseFailed)
	if !errors.Is(failed.Err, ErrHostKeyRejected) {
		t.Fatalf("error = %v, want ErrHostKeyRejected", failed.Err)
	}
	after, _ := os.ReadFile(path)
	if string(after) != string(before) {
		t.Fatal("a rejected changed key modified the known-hosts file")
	}
}

// Replacing a record touches only the plain records for that host and key
// type; comments, malformed lines, markers, other types and other hosts stay.
func TestRememberReplacingKeepsOtherRecords(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "known_hosts")
	oldPublic, _ := newPrivate(t)
	oldKey, err := ssh.NewPublicKey(oldPublic)
	if err != nil {
		t.Fatal(err)
	}
	newPublic, _ := newPrivate(t)
	newKey, err := ssh.NewPublicKey(newPublic)
	if err != nil {
		t.Fatal(err)
	}
	otherType := newECDSAPublic(t)
	const host, otherHost = "example.com", "other.example.com"
	oldLine := sshknownhosts.Line([]string{host}, oldKey) + " old"
	otherTypeLine := sshknownhosts.Line([]string{host}, otherType) + " ecdsa"
	otherHostLine := sshknownhosts.Line([]string{otherHost}, oldKey)
	revoked := "@revoked " + sshknownhosts.Line([]string{host}, otherType)
	data := strings.Join([]string{oldLine, otherTypeLine, otherHostLine, revoked, "# a comment", "not a record"}, "\n") + "\n"
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	keys, err := newHostKeys(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := keys.rememberReplacing(host, newKey); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(after)
	if strings.Contains(text, oldLine) {
		t.Fatalf("the old record stayed: %q", text)
	}
	for _, want := range []string{sshknownhosts.Line([]string{host}, newKey), otherTypeLine, otherHostLine, revoked, "# a comment", "not a record"} {
		if !strings.Contains(text, want) {
			t.Fatalf("rewriting lost %q: %q", want, text)
		}
	}
}

// A record imported with a hashed host pattern still answers for the host it
// hides, so an update replaces it instead of leaving the old key behind.
func TestRememberReplacingMatchesAHashedRecord(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "known_hosts")
	oldPublic, _ := newPrivate(t)
	oldKey, err := ssh.NewPublicKey(oldPublic)
	if err != nil {
		t.Fatal(err)
	}
	newPublic, _ := newPrivate(t)
	newKey, err := ssh.NewPublicKey(newPublic)
	if err != nil {
		t.Fatal(err)
	}
	const host = "hidden.example.com"
	fields := strings.Fields(string(ssh.MarshalAuthorizedKey(oldKey)))
	hashedLine := sshknownhosts.HashHostname(host) + " " + fields[0] + " " + fields[1]
	if err := os.WriteFile(path, []byte(hashedLine+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	keys, err := newHostKeys(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := keys.rememberReplacing(host, newKey); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(after)
	if hashed := strings.Split(hashedLine, " ")[0]; strings.Contains(text, hashed) {
		t.Fatalf("the hashed old record stayed: %q", text)
	}
	if !strings.Contains(text, sshknownhosts.Line([]string{host}, newKey)) {
		t.Fatalf("the accepted key was not saved: %q", text)
	}
}

func TestWrongPasswordPromptsAgainThenFailsAfterThreeAttempts(t *testing.T) {
	server := startServer(t, func(s *testServer) { s.password = "right" })
	h := dial(t, server, nil)
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	for attempt := 1; attempt <= 3; attempt++ {
		status := h.until("password prompt", func(s Status) bool { return s.Phase == PhasePasswordPrompt && s.Attempt == attempt })
		if status.Attempt != attempt {
			t.Fatalf("attempt = %d, want %d", status.Attempt, attempt)
		}
		h.conn.SubmitPassword("wrong" + itoa(uint16(attempt)))
	}
	failed := h.phase(PhaseFailed)
	if !errors.Is(failed.Err, ErrAuthFailed) {
		t.Fatalf("error = %v, want ErrAuthFailed", failed.Err)
	}
	if got := server.offered(); len(got) != 3 {
		t.Fatalf("server saw %d passwords %v, want exactly 3", len(got), got)
	}
}

func TestPasswordCorrectedOnSecondAttemptConnects(t *testing.T) {
	server := startServer(t, func(s *testServer) { s.password = "right" })
	h := dial(t, server, nil)
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	h.until("first prompt", func(s Status) bool { return s.Phase == PhasePasswordPrompt && s.Attempt == 1 })
	h.conn.SubmitPassword("nope")
	h.until("second prompt", func(s Status) bool { return s.Phase == PhasePasswordPrompt && s.Attempt == 2 })
	h.conn.SubmitPassword("right")
	if connected := h.phase(PhaseConnected); connected.Method != "password" {
		t.Fatalf("method = %q", connected.Method)
	}
}

func TestIdentityFileAuthenticatesWithoutAPasswordPrompt(t *testing.T) {
	path, signer := writeKey(t, t.TempDir())
	server := startServer(t, func(s *testServer) { s.authorized = []ssh.PublicKey{signer.PublicKey()}; s.password = "unused" })
	h := dial(t, server, func(c *Config) { c.IdentityFiles = []string{path} })
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	status := h.until("connected without a password prompt", func(s Status) bool {
		if s.Phase == PhasePasswordPrompt {
			t.Fatal("asked for a password although the key was accepted")
		}
		return s.Phase == PhaseConnected
	})
	if status.Method != "publickey" {
		t.Fatalf("method = %q", status.Method)
	}
	if len(server.offered()) != 0 {
		t.Fatal("a password was sent despite key authentication")
	}
}

func TestUnavailableImportedIdentityFallsBackToDefaultFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	key, signer := writeKey(t, dir)
	defaultPath := filepath.Join(dir, ".ssh", defaultIdentities[0])
	if err := os.MkdirAll(filepath.Dir(defaultPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(key, defaultPath); err != nil {
		t.Fatal(err)
	}
	server := startServer(t, func(s *testServer) { s.authorized = []ssh.PublicKey{signer.PublicKey()} })
	h := dial(t, server, func(c *Config) {
		c.IdentityFiles = append([]string{filepath.Join(dir, "missing")}, DefaultIdentityFiles()...)
	})
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	if connected := h.phase(PhaseConnected); connected.Method != "publickey" {
		t.Fatalf("method = %q, want publickey", connected.Method)
	}
}

func TestEndpointPasswordPolicyDoesNotOfferAValidIdentity(t *testing.T) {
	path, signer := writeKey(t, t.TempDir())
	server := startServer(t, func(server *testServer) {
		server.authorized = []ssh.PublicKey{signer.PublicKey()}
		server.password = "pw"
	})
	harness := dial(t, server, func(config *Config) {
		endpoint := Endpoint{Host: config.Host, Port: config.Port, User: config.User}
		config.Authentication = map[Endpoint]Authentication{
			endpoint: {Methods: AuthKeyboardInteractive | AuthPassword, IdentityFiles: []string{path}},
		}
	})
	harness.phase(PhaseHostKeyPrompt)
	harness.conn.TrustHostKey(false)
	harness.phase(PhasePasswordPrompt)
	harness.conn.SubmitPassword("pw")
	if connected := harness.phase(PhaseConnected); connected.Method != "password" {
		t.Fatalf("connected = %+v", connected)
	}
}

func TestEndpointKeyPolicyDoesNotFallBackToPassword(t *testing.T) {
	server := startServer(t, func(server *testServer) { server.password = "pw" })
	harness := dial(t, server, func(config *Config) {
		endpoint := Endpoint{Host: config.Host, Port: config.Port, User: config.User}
		config.Authentication = map[Endpoint]Authentication{
			endpoint: {Methods: AuthPublicKey, IdentityFiles: []string{}},
		}
	})
	harness.phase(PhaseHostKeyPrompt)
	harness.conn.TrustHostKey(false)
	failed := harness.phase(PhaseFailed)
	if !errors.Is(failed.Err, ErrAuthFailed) {
		t.Fatalf("failure = %v", failed.Err)
	}
	if offered := server.offered(); len(offered) != 0 {
		t.Fatalf("passwords offered = %v", offered)
	}
}

// Equal is what a caller compares before lending one connection to another
// endpoint. Two policies that differ in any part change how the endpoint logs
// in, so none of them may pass; nil and empty identity lists differ too, since
// one tries the default identities and the other tries none.
func TestAuthenticationEqualitySeparatesPoliciesThatDiffer(t *testing.T) {
	base := Authentication{Methods: AuthPublicKey | AuthKeyboardInteractive, RequirePublicKey: true, Agent: true}
	changed := []struct {
		name   string
		change func(*Authentication)
	}{
		{"methods", func(a *Authentication) { a.Methods = AuthPassword }},
		{"require public key", func(a *Authentication) { a.RequirePublicKey = false }},
		{"agent", func(a *Authentication) { a.Agent = false }},
		{"identities only", func(a *Authentication) { a.IdentitiesOnly = true }},
		{"identity file", func(a *Authentication) { a.IdentityFiles = []string{"key"} }},
		{"no identity files instead of the defaults", func(a *Authentication) { a.IdentityFiles = []string{} }},
		{"additional identity file", func(a *Authentication) { a.AdditionalIdentityFiles = []string{"key"} }},
		{"no additional identity files instead of none at all", func(a *Authentication) { a.AdditionalIdentityFiles = []string{} }},
	}
	for _, test := range changed {
		t.Run(test.name, func(t *testing.T) {
			other := base
			test.change(&other)
			if base.Equal(other) || other.Equal(base) {
				t.Fatalf("%+v equals %+v, want the policies kept apart", base, other)
			}
		})
	}
	same := base
	same.IdentityFiles = []string{"one", "two"}
	also := same
	also.IdentityFiles = []string{"one", "two"}
	if !same.Equal(also) {
		t.Fatal("the same policy was not recognized")
	}
}

func TestUnauthorizedKeyFallsBackToPassword(t *testing.T) {
	path, _ := writeKey(t, t.TempDir())
	other := newSigner(t)
	server := startServer(t, func(s *testServer) { s.authorized = []ssh.PublicKey{other.PublicKey()}; s.password = "pw" })
	h := dial(t, server, func(c *Config) { c.IdentityFiles = []string{path} })
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	h.phase(PhasePasswordPrompt)
	h.conn.SubmitPassword("pw")
	h.phase(PhaseConnected)
}

func TestEncryptedIdentityPromptsAfterHostTrustAndAuthenticates(t *testing.T) {
	_, private := newPrivate(t)
	block, err := ssh.MarshalPrivateKeyWithPassphrase(private, "", []byte("locked"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(path, pemEncode(block), 0o600); err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	server := startServer(t, func(s *testServer) { s.authorized = []ssh.PublicKey{signer.PublicKey()}; s.password = "unused" })
	h := dial(t, server, func(c *Config) { c.IdentityFiles = []string{path} })
	status := h.phase(PhaseHostKeyPrompt)
	if status.IdentityPath != "" {
		t.Fatalf("identity prompted before host trust: %+v", status)
	}
	h.conn.TrustHostKey(false)
	first := h.phase(PhaseKeyPassphrasePrompt)
	if first.IdentityPath != path || first.Attempt != 1 {
		t.Fatalf("first prompt = %+v", first)
	}
	h.conn.SubmitKeyPassphrase("wrong")
	second := h.until("second key-passphrase attempt", func(status Status) bool {
		return status.Phase == PhaseKeyPassphrasePrompt && status.Attempt == 2
	})
	if second.IdentityPath != path {
		t.Fatalf("second prompt = %+v", second)
	}
	h.conn.SubmitKeyPassphrase("locked")
	connected := h.phase(PhaseConnected)
	if connected.Method != "publickey" || len(connected.Skipped) != 0 {
		t.Fatalf("connected = %+v", connected)
	}
	if len(server.offered()) != 0 {
		t.Fatal("password authentication ran despite an accepted encrypted key")
	}
}

// An encrypted identity file must not preempt the ssh-agent: the agent can
// authenticate without unlocking a key the server never asks a signature for.
func TestAgentAuthenticatesWithoutUnlockingAnUnrelatedIdentity(t *testing.T) {
	path := encryptedIdentity(t, "locked")
	agentPath, public := startAgent(t, "manager-key")
	server := startServer(t, func(s *testServer) { s.authorized = []ssh.PublicKey{public} })
	h := dial(t, server, func(c *Config) {
		c.IdentityFiles = []string{path}
		c.Agent = true
		c.AgentAddress = agentPath
	})
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	connected := h.until("the agent to authenticate", func(status Status) bool {
		return status.Phase == PhaseConnected || status.Phase == PhaseFailed
	})
	if connected.Phase != PhaseConnected || connected.Method != "publickey" || len(connected.Skipped) != 0 {
		t.Fatalf("connected = %+v", connected)
	}
}

// A key Motty keeps for itself follows the same rule.
func TestAgentAuthenticatesWithoutUnlockingAStoredIdentity(t *testing.T) {
	_, private := newPrivate(t)
	block, err := ssh.MarshalPrivateKeyWithPassphrase(private, "", []byte("locked"))
	if err != nil {
		t.Fatal(err)
	}
	const ref = StoredKeyPrefix + "work"
	agentPath, public := startAgent(t, "manager-key")
	server := startServer(t, func(s *testServer) { s.authorized = []ssh.PublicKey{public} })
	h := dial(t, server, func(c *Config) {
		c.IdentityFiles = []string{}
		c.AdditionalIdentityFiles = []string{ref}
		c.Agent = true
		c.AgentAddress = agentPath
		c.StoredKey = func(string) ([]byte, error) { return pemEncode(block), nil }
	})
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	connected := h.until("the agent to authenticate", func(status Status) bool {
		return status.Phase == PhaseConnected || status.Phase == PhaseFailed
	})
	if connected.Phase != PhaseConnected || connected.Method != "publickey" || len(connected.Skipped) != 0 {
		t.Fatalf("connected = %+v", connected)
	}
}

// The server decides whether a key is worth a signature before the client asks
// for its passphrase: a key the server does not accept must not be unlocked,
// the way OpenSSH leaves an unrelated encrypted identity alone.
func TestUnauthorizedEncryptedIdentityIsNotUnlocked(t *testing.T) {
	path := encryptedIdentity(t, "locked")
	other := newSigner(t)
	server := startServer(t, func(s *testServer) {
		s.authorized = []ssh.PublicKey{other.PublicKey()}
		s.password = "pw"
	})
	h := dial(t, server, func(c *Config) { c.IdentityFiles = []string{path} })
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	status := h.phase(PhasePasswordPrompt)
	if len(status.Skipped) != 0 {
		t.Fatalf("skipped = %v, want the refused encrypted key left alone", status.Skipped)
	}
	h.conn.SubmitPassword("pw")
	if connected := h.phase(PhaseConnected); connected.Method != "password" {
		t.Fatalf("connected = %+v", connected)
	}
}

func TestSkippingEncryptedIdentityFallsBackToPassword(t *testing.T) {
	path := encryptedIdentity(t, "locked")
	server := startServer(t, func(s *testServer) {
		s.authorized = []ssh.PublicKey{publicOf(t, path)}
		s.password = "pw"
	})
	h := dial(t, server, func(c *Config) { c.IdentityFiles = []string{path} })
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	h.phase(PhaseKeyPassphrasePrompt)
	h.conn.SkipIdentity()
	status := h.phase(PhasePasswordPrompt)
	if len(status.Skipped) != 1 || status.Skipped[0] != path {
		t.Fatalf("skipped = %v", status.Skipped)
	}
	h.conn.SubmitPassword("pw")
	if connected := h.phase(PhaseConnected); connected.Method != "password" {
		t.Fatalf("connected = %+v", connected)
	}
}

// An encrypted RSA identity still offers SHA-2 signatures: which algorithms the
// key can sign with is known from its public half, before it is unlocked.
func TestEncryptedRSAIdentitySignsWithSHA2(t *testing.T) {
	private, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKeyWithPassphrase(private, "", []byte("locked"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "id_rsa")
	if err := os.WriteFile(path, pemEncode(block), 0o600); err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	server := startServer(t, func(s *testServer) {
		s.authorized = []ssh.PublicKey{signer.PublicKey()}
		s.pubKeyAuths = []string{ssh.KeyAlgoRSASHA256}
	})
	h := dial(t, server, func(c *Config) { c.IdentityFiles = []string{path} })
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	h.phase(PhaseKeyPassphrasePrompt)
	h.conn.SubmitKeyPassphrase("locked")
	connected := h.phase(PhaseConnected)
	if connected.Method != "publickey" {
		t.Fatalf("connected = %+v", connected)
	}
}

func TestConnectedStatusDetectsRemoteSystemOnASeparateSession(t *testing.T) {
	server := startServer(t, func(server *testServer) {
		server.password = "pw"
		server.version = "SSH-2.0-OpenSSH_9.6"
		server.exec = func(command string) (string, uint32) {
			if !strings.Contains(command, "/etc/os-release") || !strings.Contains(command, "ID_LIKE") {
				t.Fatalf("system command = %q", command)
			}
			return "kernel=Linux\nID=custom\nID_LIKE=\"ubuntu debian\"\n", 0
		}
	})
	h := dial(t, server, nil)
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	h.phase(PhasePasswordPrompt)
	h.conn.SubmitPassword("pw")
	status := h.until("Ubuntu system", func(status Status) bool {
		return status.Phase == PhaseConnected && status.System == SystemUbuntu
	})
	if status.Method != "password" {
		t.Fatalf("connected status = %+v", status)
	}
}

// fnOS serves Debian's OpenSSH, so its banner names the distribution it was
// built from. That guess is never reported: the host is asked first, and the
// badge does not flip from Debian to fnOS when the answer arrives.
func TestTheBannerGuessIsNotReportedWhileTheHostIsBeingAsked(t *testing.T) {
	release := make(chan struct{})
	server := startServer(t, func(server *testServer) {
		server.password = "pw"
		server.version = "SSH-2.0-OpenSSH_9.2p1 Debian-2+deb12u7"
		server.exec = func(string) (string, uint32) {
			<-release
			return "kernel=Linux\nID=debian\nmarker=/usr/trim\n", 0
		}
	})
	h := dial(t, server, nil)
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	h.phase(PhasePasswordPrompt)
	h.conn.SubmitPassword("pw")
	connected := h.phase(PhaseConnected)
	if connected.System != SystemUnknown {
		t.Fatalf("the banner named the host as %v before it was asked", connected.System)
	}
	close(release)
	status := h.until("the host's own answer", func(status Status) bool {
		return status.System == SystemFnOS
	})
	if status.SystemProvisional {
		t.Fatal("the host's own answer was marked as a guess")
	}
}

// recorderCloser records that it was released.
type recorderCloser struct{ closed bool }

func (closer *recorderCloser) Close() error { closer.closed = true; return nil }

// TestACloserRegisteredAfterTheDrainIsReleasedAtOnce covers the race the probe
// leaves open: a session handed to the connection just as it closes must still
// be released, or "released with the connection" is only luck.
func TestACloserRegisteredAfterTheDrainIsReleasedAtOnce(t *testing.T) {
	conn := &Conn{}
	before := &recorderCloser{}
	conn.addCloser(before)
	conn.closeAuxiliary()
	if !before.closed {
		t.Fatal("a closer registered before the drain was never released")
	}
	after := &recorderCloser{}
	conn.addCloser(after)
	if !after.closed {
		t.Fatal("a closer registered after the drain was never released")
	}
}

func TestKeyboardInteractiveSingleHiddenQuestionUsesThePasswordPrompt(t *testing.T) {
	server := startServer(t, func(s *testServer) { s.question = "Verification code: "; s.password = "123456" })
	h := dial(t, server, nil)
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	status := h.phase(PhasePasswordPrompt)
	if len(status.Questions) != 1 || status.Questions[0] != (Question{Text: "Verification code: ", Secret: true}) {
		t.Fatalf("questions = %+v, want the server's wording", status.Questions)
	}
	h.conn.SubmitPassword("123456")
	if connected := h.phase(PhaseConnected); connected.Method != "keyboard-interactive" {
		t.Fatalf("method = %q", connected.Method)
	}
}

func TestKeyboardInteractiveAsksEveryQuestionOfOneRoundAtOnce(t *testing.T) {
	server := startServer(t, func(s *testServer) {
		s.questions = []string{"Password: ", "Verification code: "}
		s.answers = []string{"secret", "123456"}
	})
	h := dial(t, server, nil)
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	status := h.phase(PhasePasswordPrompt)
	want := []Question{{Text: "Password: ", Secret: true}, {Text: "Verification code: ", Secret: true}}
	if len(status.Questions) != len(want) || status.Questions[0] != want[0] || status.Questions[1] != want[1] {
		t.Fatalf("questions = %+v, want %+v", status.Questions, want)
	}
	h.conn.SubmitAnswers([]string{"secret", "123456"})
	if connected := h.phase(PhaseConnected); connected.Method != "keyboard-interactive" {
		t.Fatalf("method = %q", connected.Method)
	}
}

func TestKeyboardInteractiveMultiRoundPasswordChange(t *testing.T) {
	server := startServer(t, func(s *testServer) {
		s.interactive = func(_ ssh.ConnMetadata, ask ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			ans, err := ask("", "", []string{"Password: "}, []bool{false})
			if err != nil || len(ans) != 1 || ans[0] != "oldpass" {
				return nil, os.ErrPermission
			}

			if _, err := ask("", "You are required to change your password immediately.", nil, nil); err != nil {
				return nil, err
			}
			ans, err = ask("", "Changing password for tester.", []string{"Current password: "}, []bool{false})
			if err != nil || len(ans) != 1 || ans[0] != "oldpass" {
				return nil, os.ErrPermission
			}

			ans, err = ask("", "", []string{"New password: "}, []bool{false})
			if err != nil || len(ans) != 1 {
				return nil, os.ErrPermission
			}
			if ans[0] == "short" {
				if _, err := ask("", "BAD PASSWORD: The password is too short.", nil, nil); err != nil {
					return nil, err
				}
				ans, err = ask("", "", []string{"New password: "}, []bool{false})
				if err != nil || len(ans) != 1 {
					return nil, os.ErrPermission
				}
			}
			newPass := ans[0]
			confirm, err := ask("", "", []string{"Retype new password: "}, []bool{false})
			if err != nil || len(confirm) != 1 || confirm[0] != newPass {
				return nil, os.ErrPermission
			}
			return nil, nil
		}
	})
	h := dial(t, server, nil)
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)

	steps := []struct {
		round       int
		wantText    string
		wantContext string
		answer      string
	}{
		{round: 1, wantText: "Password: ", answer: "oldpass"},
		{round: 2, wantText: "Current password: ", wantContext: "You are required to change your password immediately.\nChanging password for tester.", answer: "oldpass"},
		{round: 3, wantText: "New password: ", answer: "short"},
		{round: 4, wantText: "New password: ", wantContext: "BAD PASSWORD: The password is too short.", answer: "NewStrongPass!9"},
		{round: 5, wantText: "Retype new password: ", answer: "NewStrongPass!9"},
	}
	for _, step := range steps {
		status := h.until("password change round", func(s Status) bool {
			return s.Phase == PhasePasswordPrompt && s.Round == step.round
		})
		if status.Attempt != 1 {
			t.Fatalf("round %d: attempt = %d, want 1", step.round, status.Attempt)
		}
		if len(status.Questions) != 1 || status.Questions[0].Text != step.wantText || status.Questions[0].Context != step.wantContext {
			t.Fatalf("round %d: questions = %+v, want text=%q context=%q", step.round, status.Questions, step.wantText, step.wantContext)
		}
		h.conn.SubmitPassword(step.answer)
	}
	if connected := h.phase(PhaseConnected); connected.Method != "keyboard-interactive" {
		t.Fatalf("method = %q, want keyboard-interactive", connected.Method)
	}
}

func TestKeyboardInteractiveRetryStillCapsAtThreeAttempts(t *testing.T) {
	server := startServer(t, func(s *testServer) {
		s.question = "Password: "
		s.password = "right"
	})
	h := dial(t, server, nil)
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	for attempt := 1; attempt <= 3; attempt++ {
		status := h.until("keyboard-interactive attempt", func(s Status) bool {
			return s.Phase == PhasePasswordPrompt && s.Attempt == attempt
		})
		if status.Round != 1 {
			t.Fatalf("attempt %d: round = %d, want 1", attempt, status.Round)
		}
		h.conn.SubmitPassword("wrong")
	}
	failed := h.phase(PhaseFailed)
	if !errors.Is(failed.Err, ErrAuthFailed) {
		t.Fatalf("error = %v, want ErrAuthFailed", failed.Err)
	}
	if got := server.offered(); len(got) != 3 {
		t.Fatalf("server saw %d passwords %v, want 3", len(got), got)
	}
}

func TestKeyboardInteractiveZeroQuestionFailureFallsBackToPassword(t *testing.T) {
	server := startServer(t, func(s *testServer) {
		s.password = "secret"
		s.interactive = func(_ ssh.ConnMetadata, _ ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			return nil, os.ErrPermission
		}
	})
	h := dial(t, server, nil)
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	status := h.phase(PhasePasswordPrompt)
	if status.Attempt != 1 || status.Round != 1 {
		t.Fatalf("status = attempt %d round %d, want 1/1", status.Attempt, status.Round)
	}
	h.conn.SubmitPassword("secret")
	if connected := h.phase(PhaseConnected); connected.Method != "password" {
		t.Fatalf("method = %q, want password", connected.Method)
	}
}

func TestKeyboardInteractiveBoundsNotificationOnlyRounds(t *testing.T) {
	t.Run("too many consecutive notices", func(t *testing.T) {
		server := startServer(t, func(s *testServer) {
			s.interactive = func(_ ssh.ConnMetadata, ask ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
				for range maxInteractiveNotices + 2 {
					if _, err := ask("", "still waiting...", nil, nil); err != nil {
						return nil, err
					}
				}
				return nil, nil
			}
		})
		h := dial(t, server, nil)
		h.phase(PhaseHostKeyPrompt)
		h.conn.TrustHostKey(false)
		failed := h.phase(PhaseFailed)
		if !errors.Is(failed.Err, ErrAuthFailed) || !strings.Contains(failed.Err.Error(), "too many interactive authentication notices") {
			t.Fatalf("error = %v, want ErrAuthFailed for too many notices", failed.Err)
		}
	})

	t.Run("oversized notice", func(t *testing.T) {
		server := startServer(t, func(s *testServer) {
			s.interactive = func(_ ssh.ConnMetadata, ask ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
				chunk := strings.Repeat("x", maxInteractiveNoticeBytes/2+64)
				for range 3 {
					if _, err := ask("", chunk, nil, nil); err != nil {
						return nil, err
					}
				}
				return nil, nil
			}
		})
		h := dial(t, server, nil)
		h.phase(PhaseHostKeyPrompt)
		h.conn.TrustHostKey(false)
		failed := h.phase(PhaseFailed)
		if !errors.Is(failed.Err, ErrAuthFailed) || !strings.Contains(failed.Err.Error(), "notice is too large") {
			t.Fatalf("error = %v, want ErrAuthFailed for oversized notice", failed.Err)
		}
	})

	t.Run("notices count toward exchange round limit", func(t *testing.T) {
		server := startServer(t, func(s *testServer) {
			s.interactive = func(_ ssh.ConnMetadata, ask ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
				for range maxInteractiveRounds {
					if _, err := ask("", "notice", nil, nil); err != nil {
						return nil, err
					}
					if _, err := ask("", "", []string{"Password: "}, []bool{false}); err != nil {
						return nil, err
					}
				}
				return nil, nil
			}
		})
		h := dial(t, server, nil)
		h.phase(PhaseHostKeyPrompt)
		h.conn.TrustHostKey(false)
		for round := 1; ; round++ {
			status := h.until("prompt or failure", func(s Status) bool {
				return (s.Phase == PhasePasswordPrompt && s.Round == round) || s.Phase == PhaseFailed
			})
			if status.Phase == PhaseFailed {
				if !errors.Is(status.Err, ErrAuthFailed) || !strings.Contains(status.Err.Error(), "too many interactive authentication rounds") {
					t.Fatalf("error = %v, want ErrAuthFailed for too many rounds", status.Err)
				}

				if round-1 > maxInteractiveRounds/2 {
					t.Fatalf("answered %d question rounds, expected cap at %d", round-1, maxInteractiveRounds/2)
				}
				break
			}
			h.conn.SubmitPassword("pw")
		}
	})
}

func TestKeyboardInteractivePreservedAfterPartialSuccessAndOtherFactorFailure(t *testing.T) {
	for _, tc := range []struct {
		name             string
		failFirstAttempt bool
	}{
		{name: "partial success on first try then publickey fails"},
		{name: "retry then partial success then publickey fails", failFirstAttempt: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			keyPath, _ := writeKey(t, t.TempDir())
			var pubKeyAttempts int
			var stage2Called bool

			stage2 := func(_ ssh.ConnMetadata, ask ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
				stage2Called = true
				ans, err := ask("", "", []string{"Second factor: "}, []bool{false})
				if err != nil || len(ans) != 1 || ans[0] != "otp-999" {
					return nil, os.ErrPermission
				}
				return nil, nil
			}
			server := startServer(t, func(s *testServer) {
				s.interactive = func(_ ssh.ConnMetadata, ask ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
					ans, err := ask("", "", []string{"Password: "}, []bool{false})
					if err != nil || len(ans) != 1 || ans[0] != "first-ok" {
						return nil, os.ErrPermission
					}
					return nil, &ssh.PartialSuccessError{
						Next: ssh.ServerAuthCallbacks{
							PublicKeyCallback: func(_ ssh.ConnMetadata, _ ssh.PublicKey) (*ssh.Permissions, error) {
								pubKeyAttempts++
								return nil, os.ErrPermission
							},
							KeyboardInteractiveCallback: stage2,
						},
					}
				}
			})

			host, port := server.host()
			h := dial(t, server, func(c *Config) {
				c.IdentityFiles = []string{keyPath}
				c.Authentication = map[Endpoint]Authentication{
					{Host: host, Port: port, User: "tester"}: {
						Methods:       AuthPublicKey | AuthKeyboardInteractive,
						IdentityFiles: []string{keyPath},
					},
				}
			})
			h.phase(PhaseHostKeyPrompt)
			h.conn.TrustHostKey(false)

			var first Status
			if tc.failFirstAttempt {
				s1 := h.until("first factor attempt 1", func(s Status) bool {
					return s.Phase == PhasePasswordPrompt && s.Attempt == 1 && len(s.Questions) == 1 && s.Questions[0].Text == "Password: "
				})
				if s1.Round != 1 {
					t.Fatalf("attempt 1 round = %d, want 1", s1.Round)
				}
				h.conn.SubmitPassword("wrong")
				s2 := h.until("first factor attempt 2", func(s Status) bool {
					return s.Phase == PhasePasswordPrompt && s.Attempt == 2 && len(s.Questions) == 1 && s.Questions[0].Text == "Password: "
				})
				if s2.Round != 1 {
					t.Fatalf("attempt 2 round = %d, want 1", s2.Round)
				}
				first = s2
				h.conn.SubmitPassword("first-ok")
			} else {
				first = h.until("first factor", func(s Status) bool {
					return s.Phase == PhasePasswordPrompt && s.Attempt == 1 && len(s.Questions) == 1 && s.Questions[0].Text == "Password: "
				})
				h.conn.SubmitPassword("first-ok")
			}

			second := h.until("second factor", func(s Status) bool {
				return s.Phase == PhasePasswordPrompt && len(s.Questions) == 1 && s.Questions[0].Text == "Second factor: "
			})
			if second.Attempt != 1 || second.Round != 1 {
				t.Fatalf("second factor status = attempt %d round %d, want 1/1", second.Attempt, second.Round)
			}

			if first.Prompt == 0 || second.Prompt <= first.Prompt {
				t.Fatalf("prompt numbers = %d then %d, want the second one to be new", first.Prompt, second.Prompt)
			}
			h.conn.SubmitPassword("otp-999")

			connected := h.phase(PhaseConnected)
			if connected.Method != "keyboard-interactive" {
				t.Fatalf("method = %q, want keyboard-interactive", connected.Method)
			}
			if pubKeyAttempts == 0 {
				t.Fatal("expected publickey to be tried and refused before falling back to keyboard-interactive")
			}
			if !stage2Called {
				t.Fatal("expected second keyboard-interactive challenge to run")
			}
		})
	}
}

func TestClosingDuringAPromptCancelsAndReleasesTheGoroutine(t *testing.T) {
	for name, phase := range map[string]Phase{"host key": PhaseHostKeyPrompt, "password": PhasePasswordPrompt} {
		t.Run(name, func(t *testing.T) {
			server := startServer(t, func(s *testServer) { s.password = "pw" })
			h := dial(t, server, nil)
			h.phase(PhaseHostKeyPrompt)
			if phase == PhasePasswordPrompt {
				h.conn.TrustHostKey(false)
				h.phase(PhasePasswordPrompt)
			}
			h.conn.Close()
			select {
			case <-h.conn.Done():
			default:
				t.Fatal("Close returned before the connection goroutine finished")
			}
			if status := h.conn.Status(); status.Phase != PhaseFailed || !errors.Is(status.Err, ErrCanceled) {
				t.Fatalf("status after Close = %+v", status)
			}
		})
	}
}

func TestAnswersOutOfPhaseAreIgnored(t *testing.T) {
	server := startServer(t, func(s *testServer) { s.password = "pw" })
	h := dial(t, server, nil)
	h.phase(PhaseHostKeyPrompt)
	h.conn.SubmitPassword("early")
	time.Sleep(50 * time.Millisecond)
	if h.conn.Status().Phase != PhaseHostKeyPrompt {
		t.Fatal("a password answered the host-key prompt")
	}
	h.conn.TrustHostKey(false)
	h.phase(PhasePasswordPrompt)
	h.conn.TrustHostKey(true)
	if h.conn.Status().Phase != PhasePasswordPrompt {
		t.Fatal("a stale host-key answer advanced the password prompt")
	}
	if len(server.offered()) != 0 {
		t.Fatal("the early password reached the server")
	}
}

func TestUnreachableHostFailsWithTheAddress(t *testing.T) {
	server := startServer(t, nil)
	host, port := server.host()
	server.listener.Close()
	h := dial(t, server, func(c *Config) { c.Host, c.Port = host, port })
	failed := h.phase(PhaseFailed)
	if failed.Err == nil || !strings.Contains(failed.Err.Error(), host+":"+itoa(port)) {
		t.Fatalf("error = %v, want one naming the address", failed.Err)
	}
	if errors.Is(failed.Err, ErrCanceled) {
		t.Fatal("a refused connection reported as canceled")
	}
}

// The user once trusted this address under a different key type, and the
// server no longer has it (a replaced firmware, a regenerated key set). Like
// OpenSSH, the saved type is preferred but not the only one offered, so the
// handshake succeeds and the user is asked about a key never stored for the
// address; it is not a changed key, and no credentials are sent before the
// answer.
func TestKnownKeyOfAnotherTypeAsksInsteadOfFailingTheHandshake(t *testing.T) {
	server := startServer(t, func(s *testServer) { s.password = "pw" })
	host, port := server.host()
	path := filepath.Join(t.TempDir(), "known_hosts")
	line := "[" + host + "]:" + itoa(port) + " " + string(ssh.MarshalAuthorizedKey(newECDSAPublic(t)))
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	h := dial(t, server, func(c *Config) { c.KnownHostsPath = path })
	status := h.until("a verdict", func(s Status) bool { return s.Phase == PhaseFailed || s.Phase == PhaseHostKeyPrompt })
	if status.Phase != PhaseHostKeyPrompt {
		t.Fatalf("the handshake failed instead of asking about the new key: %v", status.Err)
	}
	if status.HostKey.Changed || len(status.HostKey.Known) != 0 {
		t.Fatalf("a different key type was reported as a changed key: %+v", status.HostKey)
	}
	if len(server.offered()) != 0 {
		t.Fatal("credentials reached the server before its key was trusted")
	}
	h.conn.TrustHostKey(true)
	h.phase(PhasePasswordPrompt)
	if !strings.Contains(h.knownHosts(), "ssh-ed25519") || !strings.Contains(h.knownHosts(), "ecdsa-sha2-nistp256") {
		t.Fatalf("both key types should be on file: %q", h.knownHosts())
	}
}

func TestProxyJumpAuthenticatesEachEndpointAndConnectsOnlyThroughTheJump(t *testing.T) {
	target := startServer(t, func(server *testServer) { server.password = "target-secret" })
	targetHost, targetPort := target.host()
	targetAddress := net.JoinHostPort(targetHost, itoa(targetPort))
	jump := startServer(t, func(server *testServer) {
		server.password = "jump-secret"
		server.direct = targetAddress
	})
	jumpHost, jumpPort := jump.host()

	h := dial(t, target, func(config *Config) {
		config.ProxyJumps = []Endpoint{{Host: jumpHost, Port: jumpPort, User: "bastion"}}
	})
	jumpKey := h.phase(PhaseHostKeyPrompt)
	if jumpKey.EndpointRole != EndpointProxyJump || jumpKey.Endpoint != (Endpoint{Host: jumpHost, Port: jumpPort, User: "bastion"}) {
		t.Fatalf("jump host-key endpoint = %+v role=%d", jumpKey.Endpoint, jumpKey.EndpointRole)
	}
	if jumpKey.HostKey.Fingerprint != ssh.FingerprintSHA256(jump.hostKey.PublicKey()) {
		t.Fatalf("jump host key = %+v", jumpKey.HostKey)
	}
	h.conn.TrustHostKey(true)
	jumpPassword := h.phase(PhasePasswordPrompt)
	if jumpPassword.EndpointRole != EndpointProxyJump || jumpPassword.Attempt != 1 {
		t.Fatalf("jump password status = %+v", jumpPassword)
	}
	h.conn.SubmitPassword("jump-secret")

	targetKey := h.phase(PhaseHostKeyPrompt)
	if targetKey.EndpointRole != EndpointTarget || targetKey.Endpoint != (Endpoint{Host: targetHost, Port: targetPort, User: "tester"}) {
		t.Fatalf("target host-key endpoint = %+v role=%d", targetKey.Endpoint, targetKey.EndpointRole)
	}
	if targetKey.HostKey.Fingerprint != ssh.FingerprintSHA256(target.hostKey.PublicKey()) {
		t.Fatalf("target host key = %+v", targetKey.HostKey)
	}
	h.conn.TrustHostKey(true)
	targetPassword := h.phase(PhasePasswordPrompt)
	if targetPassword.EndpointRole != EndpointTarget || targetPassword.Attempt != 1 {
		t.Fatalf("target password status = %+v", targetPassword)
	}
	h.conn.SubmitPassword("target-secret")

	connected := h.phase(PhaseConnected)
	if connected.EndpointRole != EndpointTarget || connected.Method != "password" || h.conn.Client() == nil {
		t.Fatalf("connected status = %+v", connected)
	}
	if offered := jump.offered(); len(offered) != 1 || offered[0] != "jump-secret" {
		t.Fatalf("jump passwords = %v", offered)
	}
	if offered := target.offered(); len(offered) != 1 || offered[0] != "target-secret" {
		t.Fatalf("target passwords = %v", offered)
	}
	known := h.knownHosts()
	if strings.Count(known, "ssh-ed25519") != 2 {
		t.Fatalf("known hosts = %q", known)
	}
}

func TestProxyJumpsAuthenticateEveryEndpointInRouteOrder(t *testing.T) {
	target := startServer(t, func(server *testServer) { server.password = "target-secret" })
	targetHost, targetPort := target.host()
	targetAddress := net.JoinHostPort(targetHost, itoa(targetPort))
	inner := startServer(t, func(server *testServer) {
		server.password = "inner-secret"
		server.direct = targetAddress
	})
	innerHost, innerPort := inner.host()
	innerAddress := net.JoinHostPort(innerHost, itoa(innerPort))
	outer := startServer(t, func(server *testServer) {
		server.password = "outer-secret"
		server.direct = innerAddress
	})
	outerHost, outerPort := outer.host()

	h := dial(t, target, func(config *Config) {
		config.ProxyJumps = []Endpoint{
			{Host: outerHost, Port: outerPort, User: "outer-user"},
			{Host: innerHost, Port: innerPort, User: "inner-user"},
		}
	})
	steps := []struct {
		endpoint Endpoint
		server   *testServer
		password string
		role     EndpointRole
	}{
		{Endpoint{Host: outerHost, Port: outerPort, User: "outer-user"}, outer, "outer-secret", EndpointProxyJump},
		{Endpoint{Host: innerHost, Port: innerPort, User: "inner-user"}, inner, "inner-secret", EndpointProxyJump},
		{Endpoint{Host: targetHost, Port: targetPort, User: "tester"}, target, "target-secret", EndpointTarget},
	}
	for _, step := range steps {
		key := h.phase(PhaseHostKeyPrompt)
		if key.Endpoint != step.endpoint || key.EndpointRole != step.role {
			t.Fatalf("host-key endpoint = %+v role=%d, want %+v role=%d", key.Endpoint, key.EndpointRole, step.endpoint, step.role)
		}
		if key.HostKey.Fingerprint != ssh.FingerprintSHA256(step.server.hostKey.PublicKey()) {
			t.Fatalf("host key for %+v = %+v", step.endpoint, key.HostKey)
		}
		h.conn.TrustHostKey(true)
		password := h.phase(PhasePasswordPrompt)
		if password.Endpoint != step.endpoint || password.EndpointRole != step.role || password.Attempt != 1 {
			t.Fatalf("password endpoint = %+v role=%d attempt=%d", password.Endpoint, password.EndpointRole, password.Attempt)
		}
		h.conn.SubmitPassword(step.password)
	}

	connected := h.phase(PhaseConnected)
	if connected.EndpointRole != EndpointTarget || connected.Method != "password" || h.conn.Client() == nil {
		t.Fatalf("connected status = %+v", connected)
	}
	for _, step := range steps {
		if offered := step.server.offered(); len(offered) != 1 || offered[0] != step.password {
			t.Fatalf("passwords for %+v = %v", step.endpoint, offered)
		}
	}
	if known := h.knownHosts(); strings.Count(known, "ssh-ed25519") != 3 {
		t.Fatalf("known hosts = %q", known)
	}
}

func TestDialProxyJumpContextUsesInnermostAuthenticatedJump(t *testing.T) {
	target := startServer(t, func(server *testServer) { server.password = "target-secret" })
	targetHost, targetPort := target.host()
	targetAddress := net.JoinHostPort(targetHost, itoa(targetPort))
	inner := startServer(t, func(server *testServer) {
		server.password = "inner-secret"
		server.direct = targetAddress
	})
	innerHost, innerPort := inner.host()
	innerAddress := net.JoinHostPort(innerHost, itoa(innerPort))
	outer := startServer(t, func(server *testServer) {
		server.password = "outer-secret"
		server.direct = innerAddress
	})
	outerHost, outerPort := outer.host()
	route := []Endpoint{
		{Host: outerHost, Port: outerPort, User: "outer-user"},
		{Host: innerHost, Port: innerPort, User: "inner-user"},
	}

	h := dial(t, target, func(config *Config) { config.ProxyJumps = route })
	for _, step := range []struct {
		endpoint Endpoint
		password string
	}{
		{route[0], "outer-secret"},
		{route[1], "inner-secret"},
		{Endpoint{Host: targetHost, Port: targetPort, User: "tester"}, "target-secret"},
	} {
		h.phase(PhaseHostKeyPrompt)
		h.conn.TrustHostKey(false)
		h.phase(PhasePasswordPrompt)
		h.conn.SubmitPassword(step.password)
	}
	h.phase(PhaseConnected)

	stream, err := h.conn.DialProxyJumpContext(context.Background(), Endpoint{Host: targetHost, Port: targetPort})
	if err != nil {
		t.Fatal(err)
	}
	client, _, _, err := ssh.NewClientConn(stream, targetAddress, &ssh.ClientConfig{
		User: "tester", Auth: []ssh.AuthMethod{ssh.Password("target-secret")},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
	})
	if err != nil {
		_ = stream.Close()
		t.Fatalf("new target handshake through the authenticated jump: %v", err)
	}
	_ = client.Close()

	if got := len(outer.offered()); got != 1 {
		t.Fatalf("outer jump authentication count = %d, want one", got)
	}
	if got := len(inner.offered()); got != 1 {
		t.Fatalf("inner jump authentication count = %d, want one", got)
	}
	if got := len(target.offered()); got != 2 {
		t.Fatalf("target authentication count = %d, want initial and verification handshakes", got)
	}
}

func TestProxyJumpRefusalDoesNotFallBackToADirectConnection(t *testing.T) {
	target := startServer(t, func(server *testServer) { server.password = "target-secret" })
	jump := startServer(t, func(server *testServer) { server.password = "jump-secret" })
	jumpHost, jumpPort := jump.host()

	h := dial(t, target, func(config *Config) {
		config.ProxyJumps = []Endpoint{{Host: jumpHost, Port: jumpPort, User: "bastion"}}
	})
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	h.phase(PhasePasswordPrompt)
	h.conn.SubmitPassword("jump-secret")
	failed := h.phase(PhaseFailed)
	if failed.Err == nil || !strings.Contains(failed.Err.Error(), "through") {
		t.Fatalf("proxy refusal error = %v", failed.Err)
	}
	if len(target.offered()) != 0 {
		t.Fatalf("target received credentials despite refused forwarding: %v", target.offered())
	}
}

func TestMiddleProxyJumpRefusalDoesNotFallBackToADirectConnection(t *testing.T) {
	target := startServer(t, func(server *testServer) { server.password = "target-secret" })
	inner := startServer(t, func(server *testServer) { server.password = "inner-secret" })
	innerHost, innerPort := inner.host()
	innerAddress := net.JoinHostPort(innerHost, itoa(innerPort))
	outer := startServer(t, func(server *testServer) {
		server.password = "outer-secret"
		server.direct = innerAddress
	})
	outerHost, outerPort := outer.host()

	h := dial(t, target, func(config *Config) {
		config.ProxyJumps = []Endpoint{
			{Host: outerHost, Port: outerPort, User: "outer-user"},
			{Host: innerHost, Port: innerPort, User: "inner-user"},
		}
	})
	for _, password := range []string{"outer-secret", "inner-secret"} {
		h.phase(PhaseHostKeyPrompt)
		h.conn.TrustHostKey(false)
		h.phase(PhasePasswordPrompt)
		h.conn.SubmitPassword(password)
	}
	failed := h.phase(PhaseFailed)
	if failed.Err == nil || !strings.Contains(failed.Err.Error(), "through") {
		t.Fatalf("middle proxy refusal error = %v", failed.Err)
	}
	if len(target.offered()) != 0 {
		t.Fatalf("target received credentials despite refused middle forwarding: %v", target.offered())
	}
}

func TestCancelClosesEveryEstablishedProxyJumpConnection(t *testing.T) {
	target := startServer(t, func(server *testServer) { server.password = "target-secret" })
	targetHost, targetPort := target.host()
	inner := startServer(t, func(server *testServer) {
		server.password = "inner-secret"
		server.direct = net.JoinHostPort(targetHost, itoa(targetPort))
	})
	innerHost, innerPort := inner.host()
	outer := startServer(t, func(server *testServer) {
		server.password = "outer-secret"
		server.direct = net.JoinHostPort(innerHost, itoa(innerPort))
	})
	outerHost, outerPort := outer.host()

	h := dial(t, target, func(config *Config) {
		config.ProxyJumps = []Endpoint{
			{Host: outerHost, Port: outerPort, User: "outer-user"},
			{Host: innerHost, Port: innerPort, User: "inner-user"},
		}
	})
	for _, password := range []string{"outer-secret", "inner-secret", "target-secret"} {
		h.phase(PhaseHostKeyPrompt)
		h.conn.TrustHostKey(false)
		h.phase(PhasePasswordPrompt)
		h.conn.SubmitPassword(password)
	}
	h.phase(PhaseConnected)

	for name, server := range map[string]*testServer{"outer": outer, "inner": inner, "target": target} {
		server := server
		waitFor(t, "the "+name+" connection to be counted", func() bool { return server.activeConnections() == 1 })
	}

	h.conn.Cancel()
	select {
	case <-h.conn.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("connection did not stop after cancel")
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if outer.activeConnections() == 0 && inner.activeConnections() == 0 && target.activeConnections() == 0 {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("active connections after cancel: outer=%d inner=%d target=%d", outer.activeConnections(), inner.activeConnections(), target.activeConnections())
}

// An "ENCRYPTED PRIVATE KEY" file is what OpenSSL 3 writes by default. It used
// to be dropped without a prompt, so the login failed with nothing to unlock.
func TestEncryptedPKCS8IdentityPromptsAndAuthenticates(t *testing.T) {
	path := filepath.Join("..", "keyidentity", "testdata", "pkcs8_ed25519_aes256_sha256.pem")
	publicText, err := os.ReadFile(strings.TrimSuffix(path, ".pem") + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	public, _, _, _, err := ssh.ParseAuthorizedKey(publicText)
	if err != nil {
		t.Fatal(err)
	}
	server := startServer(t, func(s *testServer) { s.authorized = []ssh.PublicKey{public}; s.password = "unused" })
	h := dial(t, server, func(c *Config) { c.IdentityFiles = []string{path} })
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	if prompt := h.phase(PhaseKeyPassphrasePrompt); prompt.IdentityPath != path {
		t.Fatalf("prompt = %+v", prompt)
	}
	h.conn.SubmitKeyPassphrase("correct horse")
	if connected := h.phase(PhaseConnected); connected.Method != "publickey" || len(connected.Skipped) != 0 {
		t.Fatalf("connected = %+v", connected)
	}
}

// A key file that exists but cannot be read must be reported with its reason,
// not left out as if it had never been configured.
func TestUnusableIdentityIsReportedWithItsReason(t *testing.T) {
	path := filepath.Join(t.TempDir(), "id_broken")
	if err := os.WriteFile(path, []byte("-----BEGIN OPENSSH PRIVATE KEY-----\nbm90IGEga2V5\n-----END OPENSSH PRIVATE KEY-----\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(t.TempDir(), "id_absent")
	other := newSigner(t)
	server := startServer(t, func(s *testServer) { s.authorized = []ssh.PublicKey{other.PublicKey()}; s.password = "pw" })
	h := dial(t, server, func(c *Config) { c.IdentityFiles = []string{missing, path} })
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	status := h.phase(PhasePasswordPrompt)
	if len(status.Skipped) != 1 || !strings.HasPrefix(status.Skipped[0], path+" (") {
		t.Fatalf("skipped = %q, want only the unreadable key and its reason", status.Skipped)
	}
}

func TestStoredKeyAuthenticatesAndAsksForItsPassphraseUnderItsName(t *testing.T) {
	_, private := newPrivate(t)
	block, err := ssh.MarshalPrivateKeyWithPassphrase(private, "", []byte("locked"))
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	const ref = StoredKeyPrefix + "work"
	server := startServer(t, func(s *testServer) { s.authorized = []ssh.PublicKey{signer.PublicKey()}; s.password = "unused" })
	var asked []string
	h := dial(t, server, func(c *Config) {
		c.IdentityFiles = []string{}
		c.AdditionalIdentityFiles = []string{ref}
		c.StoredKey = func(name string) ([]byte, error) {
			asked = append(asked, name)
			return pemEncode(block), nil
		}
	})
	if status := h.phase(PhaseHostKeyPrompt); len(asked) != 0 || status.IdentityPath != "" {
		t.Fatalf("a stored key was read before the host was trusted: %v", asked)
	}
	h.conn.TrustHostKey(false)
	if prompt := h.phase(PhaseKeyPassphrasePrompt); prompt.IdentityPath != ref {
		t.Fatalf("prompt names %q, want the stored key's reference", prompt.IdentityPath)
	}
	h.conn.SubmitKeyPassphrase("locked")
	if connected := h.phase(PhaseConnected); connected.Method != "publickey" {
		t.Fatalf("method = %q", connected.Method)
	}
}

func TestMissingStoredKeyIsReportedNotSilentlySkipped(t *testing.T) {
	_, otherSigner := writeKey(t, t.TempDir())
	server := startServer(t, func(s *testServer) { s.authorized = []ssh.PublicKey{otherSigner.PublicKey()}; s.password = "pw" })
	const ref = StoredKeyPrefix + "gone"
	h := dial(t, server, func(c *Config) {
		c.IdentityFiles = []string{}
		c.AdditionalIdentityFiles = []string{ref}
		c.StoredKey = func(string) ([]byte, error) { return nil, errors.New("not saved") }
	})
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	status := h.phase(PhasePasswordPrompt)
	if len(status.Skipped) != 1 || !strings.Contains(status.Skipped[0], ref) || !strings.Contains(status.Skipped[0], "not saved") {
		t.Fatalf("skipped = %v", status.Skipped)
	}
}

// A server may support nothing but diffie-hellman-group-exchange-sha256, a
// secure key exchange the library implements but leaves out of its own default
// offer. A host added without an algorithm choice must still reach it.
func TestADefaultHostReachesAServerThatOnlyOffersGroupExchange(t *testing.T) {
	server := startServer(t, func(s *testServer) {
		s.password = "pw"
		s.algorithms = &ssh.Config{KeyExchanges: []string{ssh.KeyExchangeDHGEXSHA256}}
	})
	h := dial(t, server, nil)
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	h.phase(PhasePasswordPrompt)
	h.conn.SubmitPassword("pw")
	connected := h.phase(PhaseConnected)
	if connected.Negotiated.KeyExchange != ssh.KeyExchangeDHGEXSHA256 {
		t.Fatalf("negotiated %q", connected.Negotiated.KeyExchange)
	}
}

func TestIsRemoteForwardRefused(t *testing.T) {
	if !IsRemoteForwardRefused(errors.New("portforward: listen on 127.0.0.1:8080: ssh: tcpip-forward request denied by peer")) {
		t.Fatal("IsRemoteForwardRefused = false, want true for tcpip-forward denial")
	}
	if IsRemoteForwardRefused(errors.New("connection refused")) {
		t.Fatal("IsRemoteForwardRefused = true, want false for unrelated error")
	}
	if IsRemoteForwardRefused(nil) {
		t.Fatal("IsRemoteForwardRefused(nil) = true, want false")
	}
}

// A command waits for the interactive shell to be accepted, and no longer than
// its context or the connection allows; a connection without a shell does not
// hold it at all.
func TestCommandReadyWaitsForTheShell(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	conn := &Conn{ctx: ctx, cancel: cancel, primary: make(chan struct{})}
	short, stop := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer stop()
	if err := conn.CommandReady(short); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("CommandReady before the shell = %v, want the context's deadline", err)
	}
	ready := make(chan error, 1)
	go func() { ready <- conn.CommandReady(context.Background()) }()
	select {
	case err := <-ready:
		t.Fatalf("CommandReady returned %v before the shell was accepted", err)
	case <-time.After(20 * time.Millisecond):
	}
	conn.releasePrimaryShell()
	select {
	case err := <-ready:
		if err != nil {
			t.Fatalf("CommandReady after the shell = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("CommandReady still waiting after the shell was accepted")
	}

	closing, closeConn := context.WithCancel(context.Background())
	ended := &Conn{ctx: closing, cancel: closeConn, primary: make(chan struct{})}
	closeConn()
	if err := ended.CommandReady(context.Background()); !errors.Is(err, ErrCanceled) {
		t.Fatalf("CommandReady on a closed connection = %v, want ErrCanceled", err)
	}
	if err := (&Conn{}).CommandReady(context.Background()); err != nil {
		t.Fatalf("CommandReady without a shell = %v", err)
	}
}

func encryptedPEMIdentity(t *testing.T, passphrase string) (string, ssh.PublicKey) {
	t.Helper()
	private, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der := x509.MarshalPKCS1PrivateKey(private)
	block, err := x509.EncryptPEMBlock(rand.Reader, "RSA PRIVATE KEY", der, []byte(passphrase), x509.PEMCipherAES128) //nolint:staticcheck
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "id_rsa")
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	return path, signer.PublicKey()
}

func TestDuplicateEncryptedPEMIdentityPromptsOnce(t *testing.T) {
	path, public := encryptedPEMIdentity(t, "secret")
	server := startServer(t, func(s *testServer) {
		s.authorized = []ssh.PublicKey{public}
		s.password = "unused"
	})
	h := dial(t, server, func(c *Config) {
		c.IdentityFiles = []string{path}
		c.AdditionalIdentityFiles = []string{path}
	})
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)

	prompts := 0
	var lastPrompt uint64
	for {
		status := h.until("passphrase prompt or connected", func(s Status) bool {
			return s.Phase == PhaseConnected || s.Phase == PhaseFailed ||
				(s.Phase == PhaseKeyPassphrasePrompt && s.Prompt != lastPrompt)
		})
		if status.Phase == PhaseKeyPassphrasePrompt {
			prompts++
			lastPrompt = status.Prompt
			h.conn.SubmitKeyPassphrase("secret")
			continue
		}
		if status.Phase != PhaseConnected || status.Method != "publickey" {
			t.Fatalf("unexpected final status: %+v", status)
		}
		break
	}
	if prompts != 1 {
		t.Fatalf("passphrase prompts = %d, want 1", prompts)
	}
}

func TestDuplicateEncryptedPEMIdentitySkipPromptsOnce(t *testing.T) {
	path, public := encryptedPEMIdentity(t, "secret")
	server := startServer(t, func(s *testServer) {
		s.authorized = []ssh.PublicKey{public}
		s.password = "pw"
	})
	h := dial(t, server, func(c *Config) {
		c.IdentityFiles = []string{path}
		c.AdditionalIdentityFiles = []string{path}
	})
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)

	prompts := 0
	var lastPrompt uint64
	for {
		status := h.until("passphrase prompt or password prompt", func(s Status) bool {
			return s.Phase == PhasePasswordPrompt || s.Phase == PhaseFailed ||
				(s.Phase == PhaseKeyPassphrasePrompt && s.Prompt != lastPrompt)
		})
		if status.Phase == PhaseKeyPassphrasePrompt {
			prompts++
			lastPrompt = status.Prompt
			h.conn.SkipIdentity()
			continue
		}
		if status.Phase != PhasePasswordPrompt {
			t.Fatalf("unexpected status: %+v", status)
		}
		break
	}
	if prompts != 1 {
		t.Fatalf("passphrase prompts = %d, want 1", prompts)
	}
	h.conn.SubmitPassword("pw")
	if connected := h.phase(PhaseConnected); connected.Method != "password" {
		t.Fatalf("connected = %+v", connected)
	}
}

func TestDuplicateEncryptedIdentityWithPublicKeyDeduplicated(t *testing.T) {
	path := encryptedIdentity(t, "locked")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	copyPath := filepath.Join(t.TempDir(), "id_ed25519_copy")
	if err := os.WriteFile(copyPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	conn := &Conn{}
	signers, skipped, err := conn.loadIdentities(Authentication{
		IdentityFiles:           []string{path},
		AdditionalIdentityFiles: []string{path, copyPath},
	}, nil, false)
	if err != nil {
		t.Fatalf("loadIdentities error = %v", err)
	}
	if len(skipped) != 0 {
		t.Fatalf("skipped = %v", skipped)
	}
	if len(signers) != 1 {
		t.Fatalf("signers = %d, want 1", len(signers))
	}
}

func TestIdentityDedupeKeyNormalizesCaseAndSymlinks(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "id_rsa")
	if err := os.WriteFile(path, []byte("placeholder"), 0o600); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		upper := strings.ToUpper(path)
		if identityDedupeKey(path) != identityDedupeKey(upper) {
			t.Fatalf("dedupe keys differ for Windows casing: %q vs %q", identityDedupeKey(path), identityDedupeKey(upper))
		}
		return
	}
	link := filepath.Join(dir, "id_rsa_link")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if identityDedupeKey(path) != identityDedupeKey(link) {
		t.Fatalf("dedupe keys differ for symlink: %q vs %q", identityDedupeKey(path), identityDedupeKey(link))
	}
}

func TestDuplicateKeyWithCompanionCertificateIsKept(t *testing.T) {
	barePath, bareSigner := writeKey(t, t.TempDir())
	data, err := os.ReadFile(barePath)
	if err != nil {
		t.Fatal(err)
	}
	certDir := t.TempDir()
	certKeyPath := filepath.Join(certDir, "id_ed25519")
	if err := os.WriteFile(certKeyPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	caSigner := newSigner(t)
	cert := &ssh.Certificate{
		Key:             bareSigner.PublicKey(),
		CertType:        ssh.UserCert,
		KeyId:           "test-user",
		ValidPrincipals: []string{"tester"},
	}
	if err := cert.SignCert(rand.Reader, caSigner); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(certKeyPath+"-cert.pub", ssh.MarshalAuthorizedKey(cert), 0o600); err != nil {
		t.Fatal(err)
	}
	conn := &Conn{}
	signers, skipped, err := conn.loadIdentities(Authentication{
		IdentityFiles:           []string{barePath},
		AdditionalIdentityFiles: []string{certKeyPath},
	}, nil, false)
	if err != nil {
		t.Fatalf("loadIdentities error = %v", err)
	}
	if len(skipped) != 0 {
		t.Fatalf("skipped = %v", skipped)
	}
	if len(signers) != 2 {
		t.Fatalf("signers = %d, want 2 (bare key and certified copy)", len(signers))
	}
	if _, ok := signers[1].PublicKey().(*ssh.Certificate); !ok {
		t.Fatalf("second signer public key is %T, want *ssh.Certificate", signers[1].PublicKey())
	}
}

func TestDuplicateEncryptedPEMIdentityAcrossPathsAndStorePromptsOnce(t *testing.T) {
	for _, stored := range []bool{false, true} {
		name := "file copy"
		if stored {
			name = "stored copy"
		}
		t.Run(name, func(t *testing.T) {
			path, public := encryptedPEMIdentity(t, "secret")
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			server := startServer(t, func(s *testServer) {
				s.authorized = []ssh.PublicKey{public}
				s.password = "unused"
			})
			second := filepath.Join(t.TempDir(), "id_rsa_copy")
			if stored {
				second = StoredKeyPrefix + "copy"
			} else if err := os.WriteFile(second, data, 0o600); err != nil {
				t.Fatal(err)
			}
			h := dial(t, server, func(c *Config) {
				c.IdentityFiles = []string{path}
				c.AdditionalIdentityFiles = []string{second}
				if stored {
					c.StoredKey = func(ref string) ([]byte, error) {
						if ref != second {
							return nil, os.ErrNotExist
						}
						return append([]byte(nil), data...), nil
					}
				}
			})
			h.phase(PhaseHostKeyPrompt)
			h.conn.TrustHostKey(false)

			prompts := 0
			var lastPrompt uint64
			for {
				status := h.until("passphrase prompt or connected", func(s Status) bool {
					return s.Phase == PhaseConnected || s.Phase == PhaseFailed ||
						(s.Phase == PhaseKeyPassphrasePrompt && s.Prompt != lastPrompt)
				})
				if status.Phase == PhaseKeyPassphrasePrompt {
					prompts++
					lastPrompt = status.Prompt
					h.conn.SubmitKeyPassphrase("secret")
					continue
				}
				if status.Phase != PhaseConnected || status.Method != "publickey" {
					t.Fatalf("unexpected final status: %+v", status)
				}
				break
			}
			if prompts != 1 {
				t.Fatalf("passphrase prompts = %d, want 1", prompts)
			}
		})
	}
}
