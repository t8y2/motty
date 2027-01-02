package sshconn

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net"
	"slices"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

type refusingFirstKeyAgent struct {
	mu      sync.Mutex
	keys    []*agent.Key
	signers map[string]ssh.Signer
	refuse  map[string]bool
	calls   []string
}

func (a *refusingFirstKeyAgent) List() ([]*agent.Key, error) {
	return a.keys, nil
}

func (a *refusingFirstKeyAgent) Sign(key ssh.PublicKey, data []byte) (*ssh.Signature, error) {
	fp := ssh.FingerprintSHA256(key)
	a.mu.Lock()
	a.calls = append(a.calls, fp)
	refuse := a.refuse[fp]
	signer := a.signers[fp]
	a.mu.Unlock()
	if refuse {
		return nil, errors.New("operation refused")
	}
	return signer.Sign(rand.Reader, data)
}

func (a *refusingFirstKeyAgent) Add(agent.AddedKey) error   { return errors.New("unsupported") }
func (a *refusingFirstKeyAgent) Remove(ssh.PublicKey) error { return errors.New("unsupported") }
func (a *refusingFirstKeyAgent) RemoveAll() error           { return errors.New("unsupported") }
func (a *refusingFirstKeyAgent) Lock([]byte) error          { return errors.New("unsupported") }
func (a *refusingFirstKeyAgent) Unlock([]byte) error        { return errors.New("unsupported") }
func (a *refusingFirstKeyAgent) Signers() ([]ssh.Signer, error) {
	return nil, errors.New("unsupported")
}

func newTestAgentKey(t *testing.T) (ssh.Signer, *agent.Key) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	pub := signer.PublicKey()
	return signer, &agent.Key{Format: pub.Type(), Blob: pub.Marshal()}
}

func TestConnectContinuesWhenAgentRefusesFirstKey(t *testing.T) {
	s1, k1 := newTestAgentKey(t)
	s2, k2 := newTestAgentKey(t)
	s3, k3 := newTestAgentKey(t)
	fp1 := ssh.FingerprintSHA256(s1.PublicKey())
	fp2 := ssh.FingerprintSHA256(s2.PublicKey())

	fakeAgent := &refusingFirstKeyAgent{
		keys: []*agent.Key{k1, k2, k3},
		signers: map[string]ssh.Signer{
			fp1:                                   s1,
			fp2:                                   s2,
			ssh.FingerprintSHA256(s3.PublicKey()): s3,
		},
		refuse: map[string]bool{fp1: true},
	}

	cConn, sConn := net.Pipe()
	agentDone := make(chan struct{})
	go func() {
		defer close(agentDone)
		defer sConn.Close()
		_ = agent.ServeAgent(fakeAgent, sConn)
	}()
	t.Cleanup(func() {
		_ = cConn.Close()
		<-agentDone
	})

	server := startServer(t, func(server *testServer) {
		server.authorized = []ssh.PublicKey{s1.PublicKey(), s2.PublicKey(), s3.PublicKey()}
	})
	harness := dial(t, server, func(config *Config) {
		host, port := server.host()
		config.Authentication = map[Endpoint]Authentication{
			{Host: host, Port: port, User: config.User}: {
				Methods:       AuthPublicKey,
				IdentityFiles: []string{},
				Agent:         true,
			},
		}
	})
	harness.phase(PhaseHostKeyPrompt)
	harness.conn.agentmu.Lock()
	harness.conn.agentClient = agent.NewClient(cConn)
	harness.conn.agentmu.Unlock()
	harness.conn.TrustHostKey(false)

	status := harness.until("authentication result after first agent key refused", func(status Status) bool {
		return status.Phase == PhaseConnected || status.Phase == PhaseFailed
	})
	if status.Phase != PhaseConnected || status.Method != "publickey" {
		t.Fatalf("status = %+v, want connected via publickey", status)
	}
	if status.SecurityKey {
		t.Fatalf("SecurityKey status remained true after connection")
	}
	fakeAgent.mu.Lock()
	gotCalls := append([]string(nil), fakeAgent.calls...)
	fakeAgent.mu.Unlock()
	if want := []string{fp1, fp2}; !slices.Equal(gotCalls, want) {
		t.Fatalf("agent sign order = %v, want %v", gotCalls, want)
	}
}
