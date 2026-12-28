package sshfiles

import (
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"motty/internal/sshconn"
)

// TestSlowSFTPOpenSucceeds covers a link whose three opening round trips each
// take over a second: together they exceed the old three-second budget for the
// whole open, while every individual step still answers. The file panel must
// open and list instead of reporting "start subsystem: context deadline
// exceeded".
func TestSlowSFTPOpenSucceeds(t *testing.T) {
	root := t.TempDir()
	mustWriteIdentity := func(rel, body string) {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWriteIdentity("proc/sys/kernel/random/boot_id", "boot-slow\n")
	mustWriteIdentity("etc/machine-id", "machine-slow\n")
	mustWriteIdentity("alpha.txt", "alpha\n")

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{NoClientAuth: true}
	cfg.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	stop := make(chan struct{})
	defer close(stop)
	const phaseDelay = 1100 * time.Millisecond
	go func() {
		tc, err := ln.Accept()
		if err != nil {
			return
		}
		defer tc.Close()
		_, channels, globals, err := ssh.NewServerConn(tc, cfg)
		if err != nil {
			return
		}
		go ssh.DiscardRequests(globals)
		for incoming := range channels {
			if incoming.ChannelType() != "session" {
				_ = incoming.Reject(ssh.UnknownChannelType, "unsupported")
				continue
			}
			if !slowWait(phaseDelay, stop) {
				return
			}
			channel, requests, err := incoming.Accept()
			if err != nil {
				return
			}
			go func() {
				defer channel.Close()
				for request := range requests {
					if request.Type != "subsystem" {
						if request.WantReply {
							_ = request.Reply(false, nil)
						}
						continue
					}
					if !slowWait(phaseDelay, stop) {
						return
					}
					if request.WantReply {
						_ = request.Reply(true, nil)
					}
					if !slowWait(phaseDelay, stop) {
						return
					}
					fs := simFS{root: root}
					server := sftp.NewRequestServer(channel, sftp.Handlers{
						FileGet: fs, FilePut: fs, FileCmd: fs, FileList: fs,
					})
					_ = server.Serve()
					_ = server.Close()
					return
				}
			}()
		}
	}()

	host, portText, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	var port uint16
	for _, c := range portText {
		port = port*10 + uint16(c-'0')
	}
	conn := sshconn.Dial(sshconn.Config{
		Host:           host,
		Port:           port,
		User:           "tester",
		KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts"),
		IdentityFiles:  []string{},
	})
	defer conn.Close()

	deadline := time.Now().Add(5 * time.Second)
	for {
		status := conn.Status()
		if status.Phase == sshconn.PhaseConnected {
			break
		}
		if status.Phase == sshconn.PhaseHostKeyPrompt {
			conn.TrustHostKey(false)
		}
		if status.Phase == sshconn.PhaseFailed {
			t.Fatalf("SSH connect failed: %v", status.Err)
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for SSH connect, phase=%v", status.Phase)
		}
		time.Sleep(10 * time.Millisecond)
	}

	start := time.Now()
	remote, err := OpenSFTP(conn)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("OpenSFTP on a slow but answering link failed after %v: %v", elapsed, err)
	}
	defer remote.Close()
	if elapsed < 3*phaseDelay {
		t.Fatalf("OpenSFTP finished before the staged per-phase delays: %v", elapsed)
	}
	entries, err := remote.ReadDir("/")
	if err != nil {
		t.Fatalf("ReadDir(/) failed: %v", err)
	}
	found := false
	for _, entry := range entries {
		if entry.Name() == "alpha.txt" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected alpha.txt in listing, got %d entries", len(entries))
	}
}

func slowWait(d time.Duration, stop <-chan struct{}) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-stop:
		return false
	}
}
