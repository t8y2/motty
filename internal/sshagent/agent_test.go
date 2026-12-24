package sshagent

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net"
	"sync/atomic"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

func TestBrokerListsPublicIdentitiesWithoutPrivateMaterial(t *testing.T) {
	public, private, signer := testSigner(t)
	broker := NewBroker(func(context.Context) ([]Identity, error) {
		return []Identity{{PublicKey: signer.PublicKey(), Comment: "vault key"}}, nil
	}, nil)
	identities, err := serveBroker(t, broker).List()
	if err != nil || len(identities) != 1 {
		t.Fatalf("List() = %#v, %v", identities, err)
	}
	if !bytes.Equal(identities[0].Blob, signer.PublicKey().Marshal()) || bytes.Contains(identities[0].Blob, private) {
		t.Fatal("agent did not return only the public identity")
	}
	if !bytes.Equal(public, signer.PublicKey().(ssh.CryptoPublicKey).CryptoPublicKey().(ed25519.PublicKey)) {
		t.Fatal("listed public key differs from vault identity")
	}
}

func TestBrokerListsCertificateInsteadOfBarePublicKey(t *testing.T) {
	_, _, signer := testSigner(t)
	_, _, authority := testSigner(t)
	certificate := &ssh.Certificate{
		Key:             signer.PublicKey(),
		Serial:          7,
		CertType:        ssh.UserCert,
		KeyId:           "deploy@example",
		ValidPrincipals: []string{"deploy"},
		ValidAfter:      1,
		ValidBefore:     100,
	}
	if err := certificate.SignCert(rand.Reader, authority); err != nil {
		t.Fatal(err)
	}
	broker := NewBroker(func(context.Context) ([]Identity, error) {
		return []Identity{{PublicKey: signer.PublicKey(), Certificate: certificate, Comment: certificate.KeyId}}, nil
	}, nil)
	keys, err := broker.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 1 {
		t.Fatalf("got %d identities, want 1", len(keys))
	}
	parsed, err := ssh.ParsePublicKey(keys[0].Blob)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := parsed.(*ssh.Certificate); !ok {
		t.Fatalf("agent listed %T, want a certificate", parsed)
	}
	if keys[0].Comment != certificate.KeyId {
		t.Fatalf("certificate comment = %q", keys[0].Comment)
	}
}

func TestBrokerListsNoIdentitiesWhenVaultHasNoUsableKeys(t *testing.T) {
	identities, err := serveBroker(t, NewBroker(func(context.Context) ([]Identity, error) { return nil, nil }, nil)).List()
	if err != nil || len(identities) != 0 {
		t.Fatalf("List() = %#v, %v; want empty", identities, err)
	}
}

func TestBrokerRequiresApprovalForEverySignature(t *testing.T) {
	_, _, signer := testSigner(t)
	var approvals atomic.Int32
	broker := NewBroker(func(context.Context) ([]Identity, error) {
		return []Identity{{PublicKey: signer.PublicKey(), Comment: "deploy"}}, nil
	}, func(_ context.Context, identity Identity, data []byte, flags agent.SignatureFlags) (*ssh.Signature, error) {
		if identity.Comment != "deploy" || flags != 0 {
			t.Errorf("sign callback identity=%+v flags=%d", identity, flags)
		}
		approvals.Add(1)
		return signer.Sign(rand.Reader, data)
	})
	client := serveBroker(t, broker)
	identities, err := client.List()
	if err != nil {
		t.Fatal(err)
	}
	for _, data := range [][]byte{[]byte("first"), []byte("second")} {
		signature, err := client.Sign(identities[0], data)
		if err != nil || signer.PublicKey().Verify(data, signature) != nil {
			t.Fatalf("signature failed verification: %v", err)
		}
	}
	if approvals.Load() != 2 {
		t.Fatalf("got %d approval callbacks, want one per sign request", approvals.Load())
	}
}

func TestBrokerRejectsUnknownIdentityAndAbsentSigner(t *testing.T) {
	_, _, signer := testSigner(t)
	broker := NewBroker(func(context.Context) ([]Identity, error) {
		return []Identity{{PublicKey: signer.PublicKey()}}, nil
	}, nil)
	if _, err := broker.Sign(signer.PublicKey(), []byte("data")); err == nil {
		t.Fatal("signed with a missing signer")
	}
	unknown, _, other := testSigner(t)
	_ = unknown
	if _, err := broker.Sign(other.PublicKey(), []byte("data")); err == nil {
		t.Fatal("signed with an unknown identity")
	}
}

func TestBrokerRejectsMutatingAgentOperations(t *testing.T) {
	broker := NewBroker(func(context.Context) ([]Identity, error) { return nil, nil }, nil)
	client := serveBroker(t, broker)
	if err := client.Add(agent.AddedKey{PrivateKey: ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))}); err == nil {
		t.Fatal("agent accepted a client-supplied private key")
	}
	if err := client.RemoveAll(); err == nil {
		t.Fatal("agent accepted remove-all")
	}
	if err := client.Lock([]byte("password")); err == nil {
		t.Fatal("agent accepted a client lock operation")
	}
}

func TestBrokerForwardsFlagsAndDoesNotExposeMutatedRequestData(t *testing.T) {
	_, _, signer := testSigner(t)
	data := []byte("challenge")
	broker := NewBroker(func(context.Context) ([]Identity, error) {
		return []Identity{{PublicKey: signer.PublicKey()}}, nil
	}, func(_ context.Context, _ Identity, request []byte, flags agent.SignatureFlags) (*ssh.Signature, error) {
		if flags != agent.SignatureFlagRsaSha256 {
			t.Errorf("flags = %d", flags)
		}
		request[0] = 'X'
		return signer.Sign(rand.Reader, request)
	})
	_, err := broker.SignWithFlags(signer.PublicKey(), data, agent.SignatureFlagRsaSha256)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "challenge" {
		t.Fatalf("callback mutated caller data: %q", data)
	}
}

func TestBrokerCloseCancelsPendingApprovalAndRejectsLaterRequests(t *testing.T) {
	_, _, signer := testSigner(t)
	started := make(chan struct{})
	broker := NewBroker(func(context.Context) ([]Identity, error) {
		return []Identity{{PublicKey: signer.PublicKey()}}, nil
	}, func(ctx context.Context, _ Identity, _ []byte, _ agent.SignatureFlags) (*ssh.Signature, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	done := make(chan error, 1)
	go func() { _, err := broker.Sign(signer.PublicKey(), []byte("data")); done <- err }()
	<-started
	broker.Close()
	if err := <-done; err == nil {
		t.Fatal("pending sign succeeded after broker close")
	}
	if _, err := broker.Sign(signer.PublicKey(), []byte("data")); err == nil {
		t.Fatal("sign succeeded after broker close")
	}
}

func TestBrokerDoesNotReturnSignatureIfClosedDuringSigning(t *testing.T) {
	_, _, signer := testSigner(t)
	started := make(chan struct{})
	finish := make(chan struct{})
	broker := NewBroker(func(context.Context) ([]Identity, error) {
		return []Identity{{PublicKey: signer.PublicKey()}}, nil
	}, func(context.Context, Identity, []byte, agent.SignatureFlags) (*ssh.Signature, error) {
		close(started)
		<-finish
		return signer.Sign(rand.Reader, []byte("data"))
	})
	done := make(chan error, 1)
	go func() {
		_, err := broker.Sign(signer.PublicKey(), []byte("data"))
		done <- err
	}()
	<-started
	broker.Close()
	close(finish)
	if err := <-done; err == nil {
		t.Fatal("sign returned a signature after broker close")
	}
}

func TestBrokerPropagatesVaultErrors(t *testing.T) {
	wantErr := errors.New("vault unavailable")
	broker := NewBroker(func(context.Context) ([]Identity, error) { return nil, wantErr }, nil)
	if _, err := broker.List(); !errors.Is(err, wantErr) {
		t.Fatalf("List() error = %v", err)
	}
}

func testSigner(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey, ssh.Signer) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	return public, private, signer
}

func serveBroker(t *testing.T, broker *Broker) agent.ExtendedAgent {
	t.Helper()
	server, client := net.Pipe()
	t.Cleanup(func() {
		_ = client.Close()
		_ = server.Close()
	})
	go func() { _ = agent.ServeAgent(broker, server) }()
	return agent.NewClient(client)
}
