package sshagent

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

func TestServiceServesAgentProtocolAndStops(t *testing.T) {
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	broker := NewBroker(func(context.Context) ([]Identity, error) {
		return []Identity{{PublicKey: signer.PublicKey(), Comment: "test"}}, nil
	}, func(_ context.Context, _ Identity, data []byte, _ agent.SignatureFlags) (*ssh.Signature, error) {
		return signer.Sign(rand.Reader, data)
	})
	service, err := Start(broker)
	if err != nil {
		t.Fatal(err)
	}
	address := service.Address()
	if address == "" {
		t.Fatal("service returned an empty address")
	}
	connection, err := dial(address)
	if err != nil {
		t.Fatal(err)
	}
	client := agent.NewClient(connection)
	identities, err := client.List()
	_ = connection.Close()
	if err != nil {
		t.Fatal(err)
	}
	if len(identities) != 1 || identities[0].Comment != "test" {
		t.Fatalf("unexpected identities: %#v", identities)
	}
	if err := service.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := dial(address); err == nil {
		t.Fatal("service accepted a connection after close")
	}
	if runtime.GOOS != "windows" {
		if _, err := os.Stat(address); !os.IsNotExist(err) {
			t.Fatalf("socket remains after close: %v", err)
		}
		if _, err := os.Stat(filepath.Dir(address)); !os.IsNotExist(err) {
			t.Fatalf("socket directory remains after close: %v", err)
		}
	}
}

func TestServiceCloseInterruptsConnectedClients(t *testing.T) {
	service, err := Start(NewBroker(func(context.Context) ([]Identity, error) { return nil, nil }, nil))
	if err != nil {
		t.Fatal(err)
	}
	connection, err := dial(service.Address())
	if err != nil {
		t.Fatal(err)
	}
	if err := service.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := connection.Write([]byte{0, 0, 0, 1, 11}); err == nil {
		t.Fatal("client connection remained writable after service close")
	}
	_ = connection.Close()
}

func TestServiceUnixSocketPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix socket permissions do not apply to named pipes")
	}
	service, err := Start(NewBroker(func(context.Context) ([]Identity, error) { return nil, nil }, nil))
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	for path, want := range map[string]os.FileMode{
		filepath.Dir(service.Address()): 0o700,
		service.Address():               0o600,
	} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("permissions for %s = %#o, want %#o", path, got, want)
		}
	}
}

func TestServiceConcurrentCloseIsSafe(t *testing.T) {
	service, err := Start(NewBroker(func(context.Context) ([]Identity, error) { return nil, nil }, nil))
	if err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	errors := make(chan error, 8)
	for range 8 {
		group.Add(1)
		go func() {
			defer group.Done()
			errors <- service.Close()
		}()
	}
	group.Wait()
	close(errors)
	for err := range errors {
		if err != nil {
			t.Errorf("Close returned error: %v", err)
		}
	}
}
