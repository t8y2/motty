package sftpclient

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

func TestSFTPStartupCancellationKeepsSSHConnected(t *testing.T) {
	for _, stall := range []string{"channel-open", "subsystem-reply", "sftp-version"} {
		t.Run(stall, func(t *testing.T) {
			client, waiting, release, closed := startupTestServer(t, stall)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			result := make(chan error, 1)
			go func() {
				remote, err := OpenContext(ctx, client)
				if remote != nil {
					_ = remote.Close()
				}
				result <- err
			}()
			select {
			case <-waiting:
			case <-time.After(2 * time.Second):
				t.Fatal("server never reached the requested handshake stage")
			}
			cancel()
			select {
			case err := <-result:
				if !errors.Is(err, ctx.Err()) {
					t.Fatalf("startup returned %v, want context cancellation", err)
				}
			case <-time.After(time.Second):
				t.Fatal("canceled startup is still blocked")
			}
			close(release)
			select {
			case <-closed:
			case <-time.After(time.Second):
				t.Fatal("cancellation did not close the SFTP channel")
			}
			if ok, _, err := client.SendRequest("still-connected", true, nil); err != nil || !ok {
				t.Fatalf("shared SSH transport unavailable: %v, %v", ok, err)
			}
		})
	}
}

func TestOpenContextPerformsSFTP(t *testing.T) {
	client, _, _, _ := startupTestServer(t, "")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	remote, err := OpenContext(ctx, client)
	if err != nil {
		t.Fatal(err)
	}
	defer remote.Close()
	file, err := remote.Open("config.yaml")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	data, err := io.ReadAll(file)
	if err != nil || string(data) != "before\n" {
		t.Fatalf("remote file = %q, %v", data, err)
	}
}

func TestOpenContextCancellationEndsOnlyItsSubsystem(t *testing.T) {
	client, _, _, _ := startupTestServer(t, "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	remote, err := OpenContext(ctx, client)
	if err != nil {
		t.Fatal(err)
	}
	defer remote.Close()
	cancel()
	done := make(chan struct{})
	go func() {
		_ = remote.(interface{ Wait() error }).Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("the canceled subsystem did not close")
	}
	if file, err := remote.Open("config.yaml"); err == nil {
		_ = file.Close()
		t.Fatal("the canceled subsystem still serves file requests")
	}
	next, err := OpenContext(context.Background(), client)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	file, err := next.Open("config.yaml")
	if err != nil {
		t.Fatalf("shared SSH connection is no longer usable: %v", err)
	}
	_ = file.Close()
}

func startupTestServer(t *testing.T, stall string) (*ssh.Client, <-chan struct{}, chan struct{}, <-chan struct{}) {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	cfg := &ssh.ServerConfig{NoClientAuth: true}
	cfg.AddHostKey(signer)
	waiting, release, closed, shutdown := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(shutdown) })
	var root string
	if stall == "" {
		root = t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte("before\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	go func() {
		socket, err := listener.Accept()
		if err != nil {
			return
		}
		defer socket.Close()
		_, channels, globals, err := ssh.NewServerConn(socket, cfg)
		if err != nil {
			return
		}
		go func() {
			for r := range globals {
				_ = r.Reply(r.Type == "still-connected", nil)
			}
		}()
		if stall == "" {
			for incoming := range channels {
				if incoming.ChannelType() != "session" {
					_ = incoming.Reject(ssh.UnknownChannelType, "session required")
					continue
				}
				channel, requests, err := incoming.Accept()
				if err != nil {
					return
				}
				go serveStartupTestSFTP(channel, requests, root)
			}
			return
		}
		select {
		case incoming := <-channels:
			if incoming == nil {
				return
			}
			if stall == "channel-open" {
				close(waiting)
				select {
				case <-release:
				case <-shutdown:
					return
				}
			}
			ch, reqs, err := incoming.Accept()
			if err != nil {
				return
			}
			defer ch.Close()
			for r := range reqs {
				if stall == "subsystem-reply" {
					close(waiting)
					continue
				}
				_ = r.Reply(true, nil)
				if stall == "sftp-version" {
					// Receive the complete INIT packet, but never send VERSION.
					var init [9]byte
					if _, err := io.ReadFull(ch, init[:]); err != nil {
						return
					}
					close(waiting)
				}
			}
			close(closed)
			<-shutdown
		case <-shutdown:
		}
	}()
	client, err := ssh.Dial("tcp", listener.Addr().String(), &ssh.ClientConfig{User: "test",
		HostKeyCallback: ssh.FixedHostKey(signer.PublicKey()), Timeout: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client, waiting, release, closed
}

func serveStartupTestSFTP(channel ssh.Channel, requests <-chan *ssh.Request, root string) {
	defer channel.Close()
	for request := range requests {
		var subsystem struct{ Name string }
		if request.Type != "subsystem" || ssh.Unmarshal(request.Payload, &subsystem) != nil || subsystem.Name != "sftp" {
			_ = request.Reply(false, nil)
			continue
		}
		_ = request.Reply(true, nil)
		server, err := sftp.NewServer(channel, sftp.WithServerWorkingDirectory(root), sftp.ReadOnly())
		if err == nil {
			defer server.Close()
			_ = server.Serve()
		}
		return
	}
}
