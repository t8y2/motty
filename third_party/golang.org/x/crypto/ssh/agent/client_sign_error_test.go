package agent

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"testing"

	"golang.org/x/crypto/ssh"
)

type refusingAgent struct {
	key *Key
}

func (a *refusingAgent) List() ([]*Key, error) { return []*Key{a.key}, nil }
func (a *refusingAgent) Sign(ssh.PublicKey, []byte) (*ssh.Signature, error) {
	return nil, errors.New("refused by user")
}
func (a *refusingAgent) Add(AddedKey) error             { return errors.New("unsupported") }
func (a *refusingAgent) Remove(ssh.PublicKey) error     { return errors.New("unsupported") }
func (a *refusingAgent) RemoveAll() error               { return errors.New("unsupported") }
func (a *refusingAgent) Lock([]byte) error              { return errors.New("unsupported") }
func (a *refusingAgent) Unlock([]byte) error            { return errors.New("unsupported") }
func (a *refusingAgent) Signers() ([]ssh.Signer, error) { return nil, errors.New("unsupported") }

func TestClientSignMarksAgentFailureOnly(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	key := &Key{Format: sshPub.Type(), Blob: sshPub.Marshal(), Comment: "key1"}

	cConn, sConn := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer sConn.Close()
		_ = ServeAgent(&refusingAgent{key: key}, sConn)
	}()

	client := NewClient(cConn)
	_, err = client.Sign(sshPub, []byte("challenge"))
	_ = cConn.Close()
	<-done

	if err == nil || err.Error() != "agent: failed to sign challenge" {
		t.Fatalf("Sign err = %v, want agent: failed to sign challenge", err)
	}
	var failure interface{ SignFailure() bool }
	if !errors.As(err, &failure) || !failure.SignFailure() {
		t.Fatalf("Sign err (%T) does not mark SignFailure()=true", err)
	}

	// Transport EOF must not be marked as a per-key signing refusal.
	cConn2, sConn2 := net.Pipe()
	_ = sConn2.Close()
	client2 := NewClient(cConn2)
	_, err = client2.Sign(sshPub, []byte("challenge"))
	_ = cConn2.Close()
	if err == nil {
		t.Fatal("expected EOF error on closed agent")
	}
	var eofFailure interface{ SignFailure() bool }
	if errors.As(err, &eofFailure) && eofFailure.SignFailure() {
		t.Fatalf("transport error (%T: %v) was marked as SignFailure", err, err)
	}

	// Unexpected agent message type must not be marked as a per-key refusal.
	cConn3, sConn3 := net.Pipe()
	done3 := make(chan struct{})
	go func() {
		defer close(done3)
		defer sConn3.Close()
		var lenBuf [4]byte
		if _, err := io.ReadFull(sConn3, lenBuf[:]); err != nil {
			return
		}
		body := make([]byte, binary.BigEndian.Uint32(lenBuf[:]))
		if _, err := io.ReadFull(sConn3, body); err != nil {
			return
		}
		// Reply with SSH_AGENT_SUCCESS (6), invalid for a sign request.
		var reply [5]byte
		binary.BigEndian.PutUint32(reply[:4], 1)
		reply[4] = agentSuccess
		_, _ = sConn3.Write(reply[:])
	}()
	client3 := NewClient(cConn3)
	_, err = client3.Sign(sshPub, []byte("challenge"))
	_ = cConn3.Close()
	<-done3
	if err == nil {
		t.Fatal("expected error for unexpected agent reply")
	}
	var protoFailure interface{ SignFailure() bool }
	if errors.As(err, &protoFailure) && protoFailure.SignFailure() {
		t.Fatalf("unexpected reply error (%T: %v) was marked as SignFailure", err, err)
	}
}
