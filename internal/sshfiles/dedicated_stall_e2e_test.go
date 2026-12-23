package sshfiles

import (
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"motty/internal/sshconn"
)

func TestDedicatedSubsystemStallFallsBackToPrimary(t *testing.T) {
	assetDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(assetDir, "warpgate-ok.txt"), []byte("ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{
		ServerVersion: "SSH-2.0-russh_0.66.1",
		PasswordCallback: func(_ ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if string(pass) == "secret" {
				return nil, nil
			}
			return nil, os.ErrPermission
		},
	}
	cfg.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var connSeq atomic.Int32
	var dedicatedStalled atomic.Bool
	stopServer := make(chan struct{})
	defer close(stopServer)
	go func() {
		for {
			tc, err := ln.Accept()
			if err != nil {
				return
			}
			cid := connSeq.Add(1)
			go func() {
				defer tc.Close()
				_, chans, reqs, err := ssh.NewServerConn(tc, cfg)
				if err != nil {
					return
				}
				go ssh.DiscardRequests(reqs)
				for nc := range chans {
					if nc.ChannelType() != "session" {
						_ = nc.Reject(ssh.UnknownChannelType, "unsupported")
						continue
					}
					ch, sreqs, err := nc.Accept()
					if err != nil {
						return
					}
					go func() {
						defer ch.Close()
						for req := range sreqs {
							switch req.Type {
							case "pty-req", "shell", "exec":
								if req.WantReply {
									_ = req.Reply(true, nil)
								}
								if req.Type == "exec" {
									_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
									return
								}
							case "subsystem":
								var payload struct{ Name string }
								if err := ssh.Unmarshal(req.Payload, &payload); err != nil || payload.Name != "sftp" {
									if req.WantReply {
										_ = req.Reply(false, nil)
									}
									continue
								}
								if req.WantReply {
									_ = req.Reply(true, nil)
								}
								if cid >= 2 {
									// Mimic Warpgate accepting subsystem sftp on an
									// unbound dedicated connection and never replying.
									dedicatedStalled.Store(true)
									<-stopServer
									return
								}
								srv := sftp.NewRequestServer(ch, sftp.Handlers{
									FileGet:  simFS{root: assetDir},
									FilePut:  simFS{root: assetDir},
									FileCmd:  simFS{root: assetDir},
									FileList: simFS{root: assetDir},
								})
								_ = srv.Serve()
								_ = srv.Close()
								return
							default:
								if req.WantReply {
									_ = req.Reply(false, nil)
								}
							}
						}
					}()
				}
			}()
		}
	}()

	host, portStr, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	var port uint16
	for _, c := range portStr {
		port = port*10 + uint16(c-'0')
	}

	conn := sshconn.Dial(sshconn.Config{
		Host:           host,
		Port:           port,
		User:           "admin",
		KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts"),
		IdentityFiles:  []string{},
		PrimaryShell:   true,
	})
	defer conn.Close()

	deadline := time.Now().Add(5 * time.Second)
	var trusted, sentPass bool
	for {
		st := conn.Status()
		if st.Phase == sshconn.PhaseConnected {
			t.Logf("connected: server=%q", st.ServerVersion)
			break
		}
		if st.Phase == sshconn.PhaseHostKeyPrompt && !trusted {
			trusted = true
			conn.TrustHostKey(false)
		}
		if st.Phase == sshconn.PhasePasswordPrompt && !sentPass {
			sentPass = true
			conn.SubmitReusablePassword("secret")
		}
		if st.Phase == sshconn.PhaseFailed {
			t.Fatalf("SSH connect failed: %v", st.Err)
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for SSH connect, phase=%v", st.Phase)
		}
		time.Sleep(10 * time.Millisecond)
	}

	shell, err := conn.OpenShell(sshconn.ShellConfig{Cols: 80, Rows: 24})
	if err != nil {
		t.Fatalf("OpenShell failed: %v", err)
	}
	defer shell.Close()

	start := time.Now()
	remote, err := OpenSFTP(conn)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("OpenSFTP failed: %v (elapsed %v)", err, elapsed)
	}
	defer remote.Close()

	if !dedicatedStalled.Load() {
		t.Fatalf("expected dedicated transport to be tried and stalled (connSeq=%d, elapsed=%v)", connSeq.Load(), elapsed)
	}
	if elapsed > 10*time.Second {
		t.Fatalf("OpenSFTP took too long to fall back to primary: %v", elapsed)
	}
	entries, err := remote.ReadDir("/")
	if err != nil {
		t.Fatalf("ReadDir(/) failed: %v", err)
	}
	found := false
	for _, entry := range entries {
		if entry.Name() == "warpgate-ok.txt" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected warpgate-ok.txt in primary listing, got %d entries", len(entries))
	}
}
