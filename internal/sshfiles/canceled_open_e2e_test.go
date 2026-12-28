package sshfiles

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"motty/internal/sshconn"
)

// Leaving a folder while its file session is still opening says nothing about
// the connection that session was for. Transfers may be running there, and the
// next file session goes there again.
func TestCanceledOpenKeepsTheFileConnection(t *testing.T) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	config := &ssh.ServerConfig{
		ServerVersion:    "SSH-2.0-OpenSSH_9.6", // Go's own banner reads as a gateway, which gets no second connection
		PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) { return nil, nil },
	}
	config.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	var connections atomic.Int32
	asked := make(chan struct{}, 4)
	go func() {
		for {
			accepted, err := listener.Accept()
			if err != nil {
				return
			}
			forFiles := connections.Add(1) > 1
			go func() {
				_, channels, requests, err := ssh.NewServerConn(accepted, config)
				if err != nil {
					return
				}
				go ssh.DiscardRequests(requests)
				for channel := range channels {
					if forFiles {
						asked <- struct{}{} // and never answer
						continue
					}
					shell, requests, err := channel.Accept()
					if err != nil {
						return
					}
					go func() {
						for request := range requests {
							_ = request.Reply(request.Type != "subsystem", nil)
						}
					}()
					go func() { _, _ = io.Copy(io.Discard, shell) }()
				}
			}()
		}
	}()

	address := listener.Addr().(*net.TCPAddr)
	conn := sshconn.Dial(sshconn.Config{
		Host: address.IP.String(), Port: uint16(address.Port), User: "test",
		KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts"), IdentityFiles: []string{}, PrimaryShell: true,
	})
	defer conn.Close()
	for deadline := time.Now().Add(10 * time.Second); conn.Status().Phase != sshconn.PhaseConnected; time.Sleep(5 * time.Millisecond) {
		switch status := conn.Status(); status.Phase {
		case sshconn.PhaseHostKeyPrompt:
			conn.TrustHostKey(false)
		case sshconn.PhasePasswordPrompt:
			conn.SubmitReusablePassword("secret")
		case sshconn.PhaseFailed:
			t.Fatal(status.Err)
		}
		if time.Now().After(deadline) {
			t.Fatal("not connected in time")
		}
	}
	shell, err := conn.OpenShell(sshconn.ShellConfig{Cols: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	defer shell.Close()
	files, err := conn.FileClient(context.Background())
	if err != nil || files == conn.Client() {
		t.Fatalf("no connection of its own for files: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-asked
		cancel()
	}()
	if _, err := OpenSFTPContext(ctx, conn); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled open = %v", err)
	}
	if again, err := conn.FileClient(context.Background()); err != nil || again != files || !conn.FileClientAlive(files) {
		t.Fatalf("the canceled open cost the file connection (%v)", err)
	}
}
