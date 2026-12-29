package sshfiles

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

type cacheTestReader struct {
	files         map[string][]byte
	identityOpens *atomic.Int64
}

func (r cacheTestReader) Fileread(req *sftp.Request) (io.ReaderAt, error) {
	if isIdentityPath(req.Filepath) {
		r.identityOpens.Add(1)
	}
	data, ok := r.files[req.Filepath]
	if !ok {
		return nil, os.ErrNotExist
	}
	return bytes.NewReader(data), nil
}

func isIdentityPath(p string) bool {
	return strings.HasPrefix(p, "/proc/sys/kernel/random/boot_id") ||
		p == "/etc/machine-id" ||
		p == "/var/lib/dbus/machine-id" ||
		p == "/etc/hostname" ||
		p == "/proc/1/cgroup" ||
		strings.HasPrefix(p, "/etc/ssh/ssh_host_")
}

type cacheTestLister struct {
	files map[string][]byte
}

func (l cacheTestLister) Filelist(req *sftp.Request) (sftp.ListerAt, error) {
	if req.Method == "Stat" {
		data, ok := l.files[req.Filepath]
		if !ok {
			return nil, os.ErrNotExist
		}
		return listerAt{cacheFakeInfo{name: req.Filepath, size: int64(len(data))}}, nil
	}
	return listerAt{}, nil
}

type cacheFakeInfo struct {
	name string
	size int64
}

func (f cacheFakeInfo) Name() string       { return f.name }
func (f cacheFakeInfo) Size() int64        { return f.size }
func (f cacheFakeInfo) Mode() os.FileMode  { return 0o644 }
func (f cacheFakeInfo) ModTime() time.Time { return time.Unix(0, 0) }
func (f cacheFakeInfo) IsDir() bool        { return false }
func (f cacheFakeInfo) Sys() any           { return nil }

type cacheNoopPut struct{}

func (cacheNoopPut) Filewrite(*sftp.Request) (io.WriterAt, error) { return nil, os.ErrPermission }

type cacheNoopCmd struct{}

func (cacheNoopCmd) Filecmd(*sftp.Request) error { return os.ErrPermission }

func TestOpenSFTPCachesVerifiedEndpointUntilShellInput(t *testing.T) {
	_, hostPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(hostPriv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{
		ServerVersion: "SSH-2.0-OpenSSH_9.6p1",
		NoClientAuth:  true,
	}
	cfg.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var identityOpens atomic.Int64
	files := map[string][]byte{
		"/proc/sys/kernel/random/boot_id":   []byte("boot-1\n"),
		"/etc/machine-id":                   []byte("machine-1\n"),
		"/etc/hostname":                     []byte("cache-host\n"),
		"/proc/1/cgroup":                    []byte("0::/\n"),
		"/etc/ssh/ssh_host_ed25519_key.pub": []byte("ssh-ed25519 AAAATest\n"),
		"/etc/ssh/ssh_host_ecdsa_key.pub":   []byte("ecdsa-sha2-nistp256 AAAATest\n"),
		"/etc/ssh/ssh_host_rsa_key.pub":     []byte("ssh-rsa AAAATest\n"),
		"/root/ftp-ps.txt":                  bytes.Repeat([]byte("a"), 49),
	}
	handlers := sftp.Handlers{
		FileGet:  cacheTestReader{files: files, identityOpens: &identityOpens},
		FileList: cacheTestLister{files: files},
		FilePut:  cacheNoopPut{},
		FileCmd:  cacheNoopCmd{},
	}

	go func() {
		for {
			raw, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				sc, chans, reqs, err := ssh.NewServerConn(c, cfg)
				if err != nil {
					return
				}
				defer sc.Close()
				go ssh.DiscardRequests(reqs)
				for nc := range chans {
					if nc.ChannelType() != "session" {
						_ = nc.Reject(ssh.UnknownChannelType, "only session")
						continue
					}
					ch, sreqs, err := nc.Accept()
					if err != nil {
						continue
					}
					go func() {
						defer ch.Close()
						for req := range sreqs {
							switch req.Type {
							case "pty-req", "shell":
								if req.WantReply {
									_ = req.Reply(true, nil)
								}
							case "exec":
								if req.WantReply {
									_ = req.Reply(true, nil)
								}
								_, _ = ch.SendRequest("exit-status", false, []byte{0, 0, 0, 0})
								return
							case "subsystem":
								if len(req.Payload) >= 4 && string(req.Payload[4:]) == "sftp" {
									if req.WantReply {
										_ = req.Reply(true, nil)
									}
									srv := sftp.NewRequestServer(ch, handlers)
									_ = srv.Serve()
									_ = srv.Close()
									return
								}
								if req.WantReply {
									_ = req.Reply(false, nil)
								}
							default:
								if req.WantReply {
									_ = req.Reply(false, nil)
								}
							}
						}
					}()
				}
			}(raw)
		}
	}()

	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	var port uint16
	for _, c := range portStr {
		port = port*10 + uint16(c-'0')
	}
	conn := sshconn.Dial(sshconn.Config{
		Host:           host,
		Port:           port,
		User:           "tester",
		KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts"),
		IdentityFiles:  []string{},
		PrimaryShell:   true,
	})
	defer conn.Close()

	deadline := time.Now().Add(5 * time.Second)
	passwordSent := false
	for {
		st := conn.Status()
		if st.Phase == sshconn.PhaseConnected {
			break
		}
		if st.Phase == sshconn.PhaseHostKeyPrompt {
			conn.TrustHostKey(false)
		}
		if st.Phase == sshconn.PhasePasswordPrompt && !passwordSent {
			passwordSent = true
			conn.SubmitReusablePassword("pw")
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

	// 1. First cold open verifies and caches the endpoint identity.
	identityOpens.Store(0)
	first, err := OpenSFTP(conn)
	if err != nil {
		t.Fatalf("first OpenSFTP failed: %v", err)
	}
	firstID := first.(sftpclient.EndpointVerifier).EndpointIdentity()
	_ = first.Close()
	if firstID == "" {
		t.Fatal("expected non-empty EndpointIdentity on first OpenSFTP")
	}
	if got := identityOpens.Load(); got == 0 {
		t.Fatal("expected first OpenSFTP to probe identity files")
	}

	// 2. Second cold open reuses the verified endpoint with only 1 live boot_id read.
	identityOpens.Store(0)
	second, err := OpenSFTP(conn)
	if err != nil {
		t.Fatalf("second OpenSFTP failed: %v", err)
	}
	secondID := second.(sftpclient.EndpointVerifier).EndpointIdentity()
	_ = second.Close()
	if secondID != firstID {
		t.Fatalf("cached EndpointIdentity mismatch: got %q, want %q", secondID, firstID)
	}
	if got := identityOpens.Load(); got != 1 {
		t.Fatalf("second cold OpenSFTP should confirm with exactly 1 live boot_id read, got %d opens", got)
	}

	// 3. Uncached open (e.g. OpenSudoSFTP / OpenSCP) bypasses the cache.
	identityOpens.Store(0)
	uncached, err := openFileRemote(conn, context.Background(), false, sftpclient.OpenWithin)
	if err != nil {
		t.Fatalf("uncached openFileRemote failed: %v", err)
	}
	_ = uncached.Close()
	if got := identityOpens.Load(); got == 0 {
		t.Fatal("expected uncached openFileRemote to probe identity files")
	}

	// 4. Submitting interactive shell input forces re-verification on next OpenSFTP.
	if !shell.Write([]byte("ls\r")) {
		t.Fatal("shell.Write failed")
	}
	identityOpens.Store(0)
	third, err := OpenSFTP(conn)
	if err != nil {
		t.Fatalf("third OpenSFTP failed: %v", err)
	}
	_ = third.Close()
	if got := identityOpens.Load(); got == 0 {
		t.Fatal("expected OpenSFTP to re-probe identity files after shell submit")
	}
}

func TestOpenSFTPCachesDedicatedTransportEndpoint(t *testing.T) {
	_, hostPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(hostPriv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{
		ServerVersion: "SSH-2.0-OpenSSH_9.6p1",
		PasswordCallback: func(_ ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if string(pass) == "pw" {
				return &ssh.Permissions{}, nil
			}
			return nil, errors.New("bad password")
		},
	}
	cfg.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var identityOpens, sftpOpens, sshConns atomic.Int64
	files := map[string][]byte{
		"/proc/sys/kernel/random/boot_id":   []byte("boot-ded\n"),
		"/etc/machine-id":                   []byte("machine-ded\n"),
		"/etc/hostname":                     []byte("ded-host\n"),
		"/proc/1/cgroup":                    []byte("0::/\n"),
		"/etc/ssh/ssh_host_ed25519_key.pub": []byte("ssh-ed25519 AAAATest\n"),
		"/etc/ssh/ssh_host_ecdsa_key.pub":   []byte("ecdsa-sha2-nistp256 AAAATest\n"),
		"/etc/ssh/ssh_host_rsa_key.pub":     []byte("ssh-rsa AAAATest\n"),
	}
	handlers := sftp.Handlers{
		FileGet:  cacheTestReader{files: files, identityOpens: &identityOpens},
		FileList: cacheTestLister{files: files},
		FilePut:  cacheNoopPut{},
		FileCmd:  cacheNoopCmd{},
	}

	go func() {
		for {
			raw, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				sc, chans, reqs, err := ssh.NewServerConn(c, cfg)
				if err != nil {
					t.Logf("server ssh handshake err: %v", err)
					return
				}
				sshConns.Add(1)
				defer sc.Close()
				go ssh.DiscardRequests(reqs)
				for nc := range chans {
					if nc.ChannelType() != "session" {
						_ = nc.Reject(ssh.UnknownChannelType, "only session")
						continue
					}
					ch, sreqs, err := nc.Accept()
					if err != nil {
						continue
					}
					go func() {
						defer ch.Close()
						for req := range sreqs {
							switch req.Type {
							case "pty-req", "shell":
								if req.WantReply {
									_ = req.Reply(true, nil)
								}
							case "exec":
								if req.WantReply {
									_ = req.Reply(true, nil)
								}
								_, _ = ch.SendRequest("exit-status", false, []byte{0, 0, 0, 0})
								return
							case "subsystem":
								if len(req.Payload) >= 4 && string(req.Payload[4:]) == "sftp" {
									sftpOpens.Add(1)
									if req.WantReply {
										_ = req.Reply(true, nil)
									}
									srv := sftp.NewRequestServer(ch, handlers)
									_ = srv.Serve()
									_ = srv.Close()
									return
								}
								if req.WantReply {
									_ = req.Reply(false, nil)
								}
							default:
								if req.WantReply {
									_ = req.Reply(false, nil)
								}
							}
						}
					}()
				}
			}(raw)
		}
	}()

	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	var port uint16
	for _, c := range portStr {
		port = port*10 + uint16(c-'0')
	}
	conn := sshconn.Dial(sshconn.Config{
		Host:           host,
		Port:           port,
		User:           "tester",
		KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts"),
		IdentityFiles:  []string{},
		PrimaryShell:   true,
	})
	defer conn.Close()

	deadline := time.Now().Add(5 * time.Second)
	passwordSent := false
	for {
		st := conn.Status()
		if st.Phase == sshconn.PhaseConnected {
			break
		}
		if st.Phase == sshconn.PhaseHostKeyPrompt {
			conn.TrustHostKey(false)
		}
		if st.Phase == sshconn.PhasePasswordPrompt && !passwordSent {
			passwordSent = true
			conn.SubmitReusablePassword("pw")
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

	// 1. First cold open uses the dedicated transport, probes primary + dedicated, and caches.
	identityOpens.Store(0)
	sftpOpens.Store(0)
	first, err := OpenSFTP(conn)
	if err != nil {
		t.Fatalf("first OpenSFTP failed: %v", err)
	}
	firstID := first.(sftpclient.EndpointVerifier).EndpointIdentity()
	_ = first.Close()
	if !conn.DedicatedFileActive() {
		t.Fatalf("expected dedicated file transport to be active (firstID=%q sftpOpens=%d idOpens=%d sshConns=%d)", firstID, sftpOpens.Load(), identityOpens.Load(), sshConns.Load())
	}
	if firstID == "" {
		t.Fatal("expected non-empty EndpointIdentity")
	}
	if got := identityOpens.Load(); got == 0 {
		t.Fatal("expected first dedicated OpenSFTP to probe identity files")
	}
	if got := sftpOpens.Load(); got < 2 {
		t.Fatalf("expected first dedicated OpenSFTP to open both dedicated and primary probes, got %d", got)
	}

	// 2. Second cold open hits the cache: 1 SFTP open, 1 live boot_id confirmation read.
	identityOpens.Store(0)
	sftpOpens.Store(0)
	second, err := OpenSFTP(conn)
	if err != nil {
		t.Fatalf("second OpenSFTP failed: %v", err)
	}
	secondID := second.(sftpclient.EndpointVerifier).EndpointIdentity()
	_ = second.Close()
	if secondID != firstID {
		t.Fatalf("cached EndpointIdentity mismatch: got %q, want %q", secondID, firstID)
	}
	if got := identityOpens.Load(); got != 1 {
		p, _ := conn.SessionClient(context.Background())
		d, _ := conn.FileClient(context.Background())
		cid, cboot, up, cok := conn.CachedFileEndpoint(p, d, conn.ShellInputGen(), conn.ShellWriteGen())
		t.Fatalf("second dedicated cold OpenSFTP should confirm with 1 live boot_id read, got %d opens (sftpOpens=%d same=%v cached=%q boot=%q usedPrimary=%v ok=%v)", got, sftpOpens.Load(), p == d, cid, cboot, up, cok)
	}
	if got := sftpOpens.Load(); got != 1 {
		t.Fatalf("second dedicated cold OpenSFTP should open exactly 1 subsystem, got %d", got)
	}

	// 3. A failed cached open on dedicated must go straight to the primary deadline
	// fallback without retrying the dedicated open a second time.
	primaryClient, err := conn.SessionClient(context.Background())
	if err != nil {
		t.Fatalf("SessionClient failed: %v", err)
	}
	dedicatedClient, err := conn.FileClient(context.Background())
	if err != nil {
		t.Fatalf("FileClient failed: %v", err)
	}
	if primaryClient == dedicatedClient {
		t.Fatal("expected dedicated client to differ from primary")
	}
	var dedicatedCalls, primaryCalls atomic.Int64
	_, err = openFileRemote(conn, context.Background(), true, func(_ context.Context, client *ssh.Client) (sftpclient.Remote, error) {
		switch client {
		case dedicatedClient:
			dedicatedCalls.Add(1)
		case primaryClient:
			primaryCalls.Add(1)
		}
		return nil, context.DeadlineExceeded
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}
	if got := dedicatedCalls.Load(); got != 1 {
		t.Fatalf("expected failed cached dedicated open to be tried once, got %d", got)
	}
	if got := primaryCalls.Load(); got != 1 {
		t.Fatalf("expected deadline fallback to try primary once, got %d", got)
	}
}

// TestOpenSFTPRevalidatesAfterSingleKeyBastionSelection verifies that a
// newly opened SFTP subsystem never reuses a stale EndpointIdentity after a
// shell selection, both for a single-key shortcut without Enter and for an
// Enter-terminated control — even when the server banner looks like OpenSSH.
func TestOpenSFTPRevalidatesAfterSingleKeyBastionSelection(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input string
	}{
		{name: "no_enter_shortcut", input: "2"},
		{name: "enter_control", input: "2\r"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, hostPriv, err := ed25519.GenerateKey(rand.Reader)
			if err != nil {
				t.Fatal(err)
			}
			signer, err := ssh.NewSignerFromKey(hostPriv)
			if err != nil {
				t.Fatal(err)
			}
			cfg := &ssh.ServerConfig{
				ServerVersion: "SSH-2.0-OpenSSH_9.6p1",
				NoClientAuth:  true,
			}
			cfg.AddHostKey(signer)

			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()

			var selectedAsset atomic.Int32
			selectedAsset.Store(1)
			assetSwitched := make(chan struct{}, 1)
			assetFiles := func() map[string][]byte {
				if selectedAsset.Load() == 2 {
					return map[string][]byte{
						"/proc/sys/kernel/random/boot_id": []byte("boot-asset-2\n"),
						"/etc/machine-id":                 []byte("machine-asset-2\n"),
						"/notes.txt":                      []byte("from-asset-2"),
					}
				}
				return map[string][]byte{
					"/proc/sys/kernel/random/boot_id": []byte("boot-asset-1\n"),
					"/etc/machine-id":                 []byte("machine-asset-1\n"),
					"/notes.txt":                      []byte("from-asset-1"),
				}
			}

			var identityOpens atomic.Int64
			handlers := sftp.Handlers{
				FileGet:  dynamicCacheReader{files: assetFiles, identityOpens: &identityOpens},
				FileList: dynamicCacheLister{files: assetFiles},
				FilePut:  cacheNoopPut{},
				FileCmd:  cacheNoopCmd{},
			}

			go func() {
				for {
					raw, err := ln.Accept()
					if err != nil {
						return
					}
					go func(c net.Conn) {
						defer c.Close()
						sc, chans, reqs, err := ssh.NewServerConn(c, cfg)
						if err != nil {
							return
						}
						defer sc.Close()
						go ssh.DiscardRequests(reqs)
						for nc := range chans {
							if nc.ChannelType() != "session" {
								_ = nc.Reject(ssh.UnknownChannelType, "only session")
								continue
							}
							ch, sreqs, err := nc.Accept()
							if err != nil {
								continue
							}
							go func() {
								defer ch.Close()
								for req := range sreqs {
									switch req.Type {
									case "pty-req":
										if req.WantReply {
											_ = req.Reply(true, nil)
										}
									case "shell":
										if req.WantReply {
											_ = req.Reply(true, nil)
										}
										go func() {
											buf := make([]byte, 32)
											for {
												n, err := ch.Read(buf)
												if n > 0 && bytes.ContainsRune(buf[:n], '2') {
													selectedAsset.Store(2)
													select {
													case assetSwitched <- struct{}{}:
													default:
													}
												}
												if err != nil {
													return
												}
											}
										}()
									case "exec":
										if req.WantReply {
											_ = req.Reply(true, nil)
										}
										_, _ = ch.SendRequest("exit-status", false, []byte{0, 0, 0, 0})
										return
									case "subsystem":
										if len(req.Payload) >= 4 && string(req.Payload[4:]) == "sftp" {
											if req.WantReply {
												_ = req.Reply(true, nil)
											}
											srv := sftp.NewRequestServer(ch, handlers)
											_ = srv.Serve()
											_ = srv.Close()
											return
										}
										if req.WantReply {
											_ = req.Reply(false, nil)
										}
									default:
										if req.WantReply {
											_ = req.Reply(false, nil)
										}
									}
								}
							}()
						}
					}(raw)
				}
			}()

			host, portStr, _ := net.SplitHostPort(ln.Addr().String())
			var port uint16
			for _, c := range portStr {
				port = port*10 + uint16(c-'0')
			}
			conn := sshconn.Dial(sshconn.Config{
				Host:           host,
				Port:           port,
				User:           "tester",
				KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts"),
				IdentityFiles:  []string{},
				PrimaryShell:   true,
			})
			defer conn.Close()

			deadline := time.Now().Add(5 * time.Second)
			for {
				st := conn.Status()
				if st.Phase == sshconn.PhaseConnected {
					break
				}
				if st.Phase == sshconn.PhaseHostKeyPrompt {
					conn.TrustHostKey(false)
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

			// Open on asset 1 and cache its identity.
			first, err := OpenSFTP(conn)
			if err != nil {
				t.Fatalf("first OpenSFTP failed: %v", err)
			}
			id1 := first.(sftpclient.EndpointVerifier).EndpointIdentity()
			f1, err := first.Open("/notes.txt")
			if err != nil {
				t.Fatalf("open asset 1 notes: %v", err)
			}
			b1, _ := io.ReadAll(f1)
			_ = f1.Close()
			_ = first.Close()
			if id1 == "" || string(b1) != "from-asset-1" {
				t.Fatalf("unexpected asset 1 result: id=%q content=%q", id1, string(b1))
			}

			// Switch asset via shell selection (without or with Enter).
			if !shell.Write([]byte(tc.input)) {
				t.Fatalf("shell.Write(%q) failed", tc.input)
			}
			select {
			case <-assetSwitched:
			case <-time.After(3 * time.Second):
				t.Fatal("timed out waiting for bastion to switch asset")
			}

			// Opening a new subsystem must revalidate and report asset 2's identity.
			identityOpens.Store(0)
			second, err := OpenSFTP(conn)
			if err != nil {
				t.Fatalf("second OpenSFTP failed: %v", err)
			}
			id2 := second.(sftpclient.EndpointVerifier).EndpointIdentity()
			f2, err := second.Open("/notes.txt")
			if err != nil {
				t.Fatalf("open asset 2 notes: %v", err)
			}
			b2, _ := io.ReadAll(f2)
			_ = f2.Close()
			_ = second.Close()

			if string(b2) != "from-asset-2" {
				t.Fatalf("expected asset 2 content, got %q", string(b2))
			}
			if identityOpens.Load() == 0 {
				t.Fatalf("expected revalidation after %q selection", tc.input)
			}
			if id2 == "" || id2 == id1 {
				t.Fatalf("stale EndpointIdentity after %q selection: id1=%q id2=%q", tc.input, id1, id2)
			}
		})
	}
}

type dynamicCacheReader struct {
	files         func() map[string][]byte
	identityOpens *atomic.Int64
}

func (r dynamicCacheReader) Fileread(req *sftp.Request) (io.ReaderAt, error) {
	if isIdentityPath(req.Filepath) {
		r.identityOpens.Add(1)
	}
	data, ok := r.files()[req.Filepath]
	if !ok {
		return nil, os.ErrNotExist
	}
	return bytes.NewReader(data), nil
}

type dynamicCacheLister struct {
	files func() map[string][]byte
}

func (l dynamicCacheLister) Filelist(req *sftp.Request) (sftp.ListerAt, error) {
	if req.Method == "Stat" {
		data, ok := l.files()[req.Filepath]
		if !ok {
			return nil, os.ErrNotExist
		}
		return listerAt{cacheFakeInfo{name: req.Filepath, size: int64(len(data))}}, nil
	}
	return listerAt{}, nil
}

// TestOpenSFTPRevalidatesWhenSelectionChangesDuringOpen pauses the second
// cached subsystem open, switches the shell selection without Enter, resumes
// the open, and verifies the returned EndpointIdentity matches the new asset's
// file contents rather than reusing the stale cached identity — on both the
// primary-only and dedicated-transport paths.
func TestOpenSFTPRevalidatesWhenSelectionChangesDuringOpen(t *testing.T) {
	for _, dedicated := range []bool{false, true} {
		name := "primary_only"
		if dedicated {
			name = "dedicated_transport"
		}
		t.Run(name, func(t *testing.T) {
			_, hostPriv, err := ed25519.GenerateKey(rand.Reader)
			if err != nil {
				t.Fatal(err)
			}
			signer, err := ssh.NewSignerFromKey(hostPriv)
			if err != nil {
				t.Fatal(err)
			}
			cfg := &ssh.ServerConfig{
				ServerVersion: "SSH-2.0-OpenSSH_9.6p1",
				NoClientAuth:  !dedicated,
			}
			if dedicated {
				cfg.PasswordCallback = func(_ ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
					if string(pass) == "pw" {
						return &ssh.Permissions{}, nil
					}
					return nil, errors.New("bad password")
				}
			}
			cfg.AddHostKey(signer)

			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()

			var selectedAsset atomic.Int32
			selectedAsset.Store(1)
			assetSwitched := make(chan struct{}, 1)
			assetFiles := func() map[string][]byte {
				if selectedAsset.Load() == 2 {
					return map[string][]byte{
						"/proc/sys/kernel/random/boot_id": []byte("boot-asset-2\n"),
						"/etc/machine-id":                 []byte("machine-asset-2\n"),
						"/notes.txt":                      []byte("from-asset-2"),
					}
				}
				return map[string][]byte{
					"/proc/sys/kernel/random/boot_id": []byte("boot-asset-1\n"),
					"/etc/machine-id":                 []byte("machine-asset-1\n"),
					"/notes.txt":                      []byte("from-asset-1"),
				}
			}

			var identityOpens, sftpOpens atomic.Int64
			handlers := sftp.Handlers{
				FileGet:  dynamicCacheReader{files: assetFiles, identityOpens: &identityOpens},
				FileList: dynamicCacheLister{files: assetFiles},
				FilePut:  cacheNoopPut{},
				FileCmd:  cacheNoopCmd{},
			}

			go func() {
				for {
					raw, err := ln.Accept()
					if err != nil {
						return
					}
					go func(c net.Conn) {
						defer c.Close()
						sc, chans, reqs, err := ssh.NewServerConn(c, cfg)
						if err != nil {
							return
						}
						defer sc.Close()
						go ssh.DiscardRequests(reqs)
						for nc := range chans {
							if nc.ChannelType() != "session" {
								_ = nc.Reject(ssh.UnknownChannelType, "only session")
								continue
							}
							ch, sreqs, err := nc.Accept()
							if err != nil {
								continue
							}
							go func() {
								defer ch.Close()
								for req := range sreqs {
									switch req.Type {
									case "pty-req":
										if req.WantReply {
											_ = req.Reply(true, nil)
										}
									case "shell":
										if req.WantReply {
											_ = req.Reply(true, nil)
										}
										go func() {
											buf := make([]byte, 32)
											for {
												n, err := ch.Read(buf)
												if n > 0 && bytes.ContainsRune(buf[:n], '2') {
													selectedAsset.Store(2)
													select {
													case assetSwitched <- struct{}{}:
													default:
													}
												}
												if err != nil {
													return
												}
											}
										}()
									case "exec":
										if req.WantReply {
											_ = req.Reply(true, nil)
										}
										_, _ = ch.SendRequest("exit-status", false, []byte{0, 0, 0, 0})
										return
									case "subsystem":
										if len(req.Payload) >= 4 && string(req.Payload[4:]) == "sftp" {
											sftpOpens.Add(1)
											if req.WantReply {
												_ = req.Reply(true, nil)
											}
											srv := sftp.NewRequestServer(ch, handlers)
											_ = srv.Serve()
											_ = srv.Close()
											return
										}
										if req.WantReply {
											_ = req.Reply(false, nil)
										}
									default:
										if req.WantReply {
											_ = req.Reply(false, nil)
										}
									}
								}
							}()
						}
					}(raw)
				}
			}()

			host, portStr, _ := net.SplitHostPort(ln.Addr().String())
			var port uint16
			for _, c := range portStr {
				port = port*10 + uint16(c-'0')
			}
			conn := sshconn.Dial(sshconn.Config{
				Host:           host,
				Port:           port,
				User:           "tester",
				KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts"),
				IdentityFiles:  []string{},
				PrimaryShell:   true,
			})
			defer conn.Close()

			deadline := time.Now().Add(5 * time.Second)
			passwordSent := false
			for {
				st := conn.Status()
				if st.Phase == sshconn.PhaseConnected {
					break
				}
				if st.Phase == sshconn.PhaseHostKeyPrompt {
					conn.TrustHostKey(false)
				}
				if st.Phase == sshconn.PhasePasswordPrompt && !passwordSent {
					passwordSent = true
					conn.SubmitReusablePassword("pw")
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

			// 1. Open on asset 1 and populate the endpoint cache.
			first, err := OpenSFTP(conn)
			if err != nil {
				t.Fatalf("first OpenSFTP failed: %v", err)
			}
			id1 := first.(sftpclient.EndpointVerifier).EndpointIdentity()
			_ = first.Close()
			if dedicated && !conn.DedicatedFileActive() {
				t.Fatal("expected dedicated file transport to be active")
			}
			if id1 == "" {
				t.Fatal("expected non-empty EndpointIdentity for asset 1")
			}

			// 2. Start a second open that hits the cache, pause inside the first
			// blocking open call, switch the shell selection without Enter, then
			// resume the open.
			var firstOpen atomic.Bool
			openEntered := make(chan struct{})
			resumeOpen := make(chan struct{})
			identityOpens.Store(0)
			sftpOpens.Store(0)
			type openRes struct {
				remote sftpclient.Remote
				err    error
			}
			done := make(chan openRes, 1)
			go func() {
				r, err := openFileRemote(conn, context.Background(), true, func(ctx context.Context, client *ssh.Client) (sftpclient.Remote, error) {
					if firstOpen.CompareAndSwap(false, true) {
						close(openEntered)
						<-resumeOpen
					}
					return sftpclient.OpenWithin(ctx, client)
				})
				done <- openRes{remote: r, err: err}
			}()

			select {
			case <-openEntered:
			case <-time.After(3 * time.Second):
				t.Fatal("timed out waiting for second open to enter")
			}
			if !shell.Write([]byte("2")) {
				t.Fatal("shell.Write(\"2\") failed")
			}
			select {
			case <-assetSwitched:
			case <-time.After(3 * time.Second):
				t.Fatal("timed out waiting for bastion to switch asset during open")
			}
			close(resumeOpen)

			res := <-done
			if res.err != nil {
				t.Fatalf("second openFileRemote failed: %v", res.err)
			}
			defer res.remote.Close()

			id2 := res.remote.(sftpclient.EndpointVerifier).EndpointIdentity()
			f2, err := res.remote.Open("/notes.txt")
			if err != nil {
				t.Fatalf("open asset 2 notes: %v", err)
			}
			b2, _ := io.ReadAll(f2)
			_ = f2.Close()

			if string(b2) != "from-asset-2" {
				t.Fatalf("expected asset 2 content, got %q", string(b2))
			}
			if identityOpens.Load() == 0 {
				t.Fatal("expected revalidation when shell selection changed while open was pending")
			}
			if dedicated && sftpOpens.Load() < 2 {
				t.Fatalf("expected dedicated fall-through to open primary verification probe, got %d sftp opens", sftpOpens.Load())
			}
			if id2 == "" || id2 == id1 {
				t.Fatalf("stale EndpointIdentity after in-flight no-Enter switch: id1=%q id2=%q", id1, id2)
			}
		})
	}
}

// TestOpenSFTPDiscardsPreSwitchChannelBoundAtOpen models a bastion that binds
// each SFTP channel to the active asset at channel-open time. When the shell
// selection changes after OpenWithin returns on asset 1 (before post-open cache
// recheck), the pre-switch subsystem must be discarded and reopened so asset 1's
// identity is never cached under the new generation.
func TestOpenSFTPDiscardsPreSwitchChannelBoundAtOpen(t *testing.T) {
	_, hostPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(hostPriv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{
		ServerVersion: "SSH-2.0-OpenSSH_9.6p1",
		NoClientAuth:  true,
	}
	cfg.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var selectedAsset atomic.Int32
	selectedAsset.Store(1)
	assetSwitched := make(chan struct{}, 1)
	filesFor := func(asset int32) map[string][]byte {
		if asset == 2 {
			return map[string][]byte{
				"/proc/sys/kernel/random/boot_id": []byte("boot-asset-2\n"),
				"/etc/machine-id":                 []byte("machine-asset-2\n"),
				"/notes.txt":                      []byte("from-asset-2"),
			}
		}
		return map[string][]byte{
			"/proc/sys/kernel/random/boot_id": []byte("boot-asset-1\n"),
			"/etc/machine-id":                 []byte("machine-asset-1\n"),
			"/notes.txt":                      []byte("from-asset-1"),
		}
	}

	var identityOpens atomic.Int64
	go func() {
		for {
			raw, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				sc, chans, reqs, err := ssh.NewServerConn(c, cfg)
				if err != nil {
					return
				}
				defer sc.Close()
				go ssh.DiscardRequests(reqs)
				for nc := range chans {
					if nc.ChannelType() != "session" {
						_ = nc.Reject(ssh.UnknownChannelType, "only session")
						continue
					}
					ch, sreqs, err := nc.Accept()
					if err != nil {
						continue
					}
					go func() {
						defer ch.Close()
						for req := range sreqs {
							switch req.Type {
							case "pty-req":
								if req.WantReply {
									_ = req.Reply(true, nil)
								}
							case "shell":
								if req.WantReply {
									_ = req.Reply(true, nil)
								}
								go func() {
									buf := make([]byte, 32)
									for {
										n, err := ch.Read(buf)
										if n > 0 && bytes.ContainsRune(buf[:n], '2') {
											selectedAsset.Store(2)
											select {
											case assetSwitched <- struct{}{}:
											default:
											}
										}
										if err != nil {
											return
										}
									}
								}()
							case "subsystem":
								if len(req.Payload) >= 4 && string(req.Payload[4:]) == "sftp" {
									// Bind this channel permanently to the asset selected at open time.
									bound := filesFor(selectedAsset.Load())
									handlers := sftp.Handlers{
										FileGet:  cacheTestReader{files: bound, identityOpens: &identityOpens},
										FileList: cacheTestLister{files: bound},
										FilePut:  cacheNoopPut{},
										FileCmd:  cacheNoopCmd{},
									}
									if req.WantReply {
										_ = req.Reply(true, nil)
									}
									srv := sftp.NewRequestServer(ch, handlers)
									_ = srv.Serve()
									_ = srv.Close()
									return
								}
								if req.WantReply {
									_ = req.Reply(false, nil)
								}
							default:
								if req.WantReply {
									_ = req.Reply(false, nil)
								}
							}
						}
					}()
				}
			}(raw)
		}
	}()

	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	var port uint16
	for _, c := range portStr {
		port = port*10 + uint16(c-'0')
	}
	conn := sshconn.Dial(sshconn.Config{
		Host:           host,
		Port:           port,
		User:           "tester",
		KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts"),
		IdentityFiles:  []string{},
		PrimaryShell:   true,
	})
	defer conn.Close()

	deadline := time.Now().Add(5 * time.Second)
	for {
		st := conn.Status()
		if st.Phase == sshconn.PhaseConnected {
			break
		}
		if st.Phase == sshconn.PhaseHostKeyPrompt {
			conn.TrustHostKey(false)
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

	// 1. Open on asset 1 and cache asset 1's identity.
	first, err := OpenSFTP(conn)
	if err != nil {
		t.Fatalf("first OpenSFTP failed: %v", err)
	}
	id1 := first.(sftpclient.EndpointVerifier).EndpointIdentity()
	_ = first.Close()
	if id1 == "" {
		t.Fatal("expected non-empty EndpointIdentity for asset 1")
	}

	// 2. Open a second subsystem that binds to asset 1 at channel-open time,
	// pause after OpenWithin returns, switch the shell to asset 2 without Enter,
	// then let openFileRemote continue.
	var firstOpen atomic.Bool
	openBound := make(chan struct{})
	resumeOpen := make(chan struct{})
	type openRes struct {
		remote sftpclient.Remote
		err    error
	}
	done := make(chan openRes, 1)
	go func() {
		r, err := openFileRemote(conn, context.Background(), true, func(ctx context.Context, client *ssh.Client) (sftpclient.Remote, error) {
			opened, err := sftpclient.OpenWithin(ctx, client)
			if err != nil {
				return nil, err
			}
			if firstOpen.CompareAndSwap(false, true) {
				close(openBound)
				<-resumeOpen
			}
			return opened, nil
		})
		done <- openRes{remote: r, err: err}
	}()

	select {
	case <-openBound:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for pre-switch channel open")
	}
	if !shell.Write([]byte("2")) {
		t.Fatal("shell.Write(\"2\") failed")
	}
	select {
	case <-assetSwitched:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for bastion to switch asset")
	}
	close(resumeOpen)

	res := <-done
	if res.err != nil {
		t.Fatalf("second openFileRemote failed: %v", res.err)
	}
	id2 := res.remote.(sftpclient.EndpointVerifier).EndpointIdentity()
	f2, err := res.remote.Open("/notes.txt")
	if err != nil {
		t.Fatalf("open asset 2 notes on second open: %v", err)
	}
	b2, _ := io.ReadAll(f2)
	_ = f2.Close()
	_ = res.remote.Close()
	if string(b2) != "from-asset-2" || id2 == "" || id2 == id1 {
		t.Fatalf("expected discarded pre-switch channel and asset 2 result, got id1=%q id2=%q content=%q", id1, id2, string(b2))
	}

	// 3. A third open (which may hit the cache written by open #2) must still
	// report asset 2's identity matching asset 2's content.
	third, err := OpenSFTP(conn)
	if err != nil {
		t.Fatalf("third OpenSFTP failed: %v", err)
	}
	defer third.Close()
	id3 := third.(sftpclient.EndpointVerifier).EndpointIdentity()
	f3, err := third.Open("/notes.txt")
	if err != nil {
		t.Fatalf("open asset 2 notes on third open: %v", err)
	}
	b3, _ := io.ReadAll(f3)
	_ = f3.Close()
	if string(b3) != "from-asset-2" || id3 != id2 {
		t.Fatalf("third open reused stale identity: id2=%q id3=%q content=%q", id2, id3, string(b3))
	}
}

// TestOpenSFTPLiveBootIDDetectsServerSideSwitch verifies that even without any
// shell input (so both inputGen and writeGen stay unchanged), a cache hit is
// confirmed with a live boot_id read and falls back to the full probe when the
// server silently switches assets.
func TestOpenSFTPLiveBootIDDetectsServerSideSwitch(t *testing.T) {
	_, hostPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(hostPriv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{
		ServerVersion: "SSH-2.0-OpenSSH_9.6p1",
		NoClientAuth:  true,
	}
	cfg.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var selectedAsset atomic.Int32
	selectedAsset.Store(1)
	assetFiles := func() map[string][]byte {
		if selectedAsset.Load() == 2 {
			return map[string][]byte{
				"/proc/sys/kernel/random/boot_id": []byte("boot-silent-2\n"),
				"/etc/machine-id":                 []byte("machine-silent-2\n"),
				"/notes.txt":                      []byte("silent-asset-2"),
			}
		}
		return map[string][]byte{
			"/proc/sys/kernel/random/boot_id": []byte("boot-silent-1\n"),
			"/etc/machine-id":                 []byte("machine-silent-1\n"),
			"/notes.txt":                      []byte("silent-asset-1"),
		}
	}

	var identityOpens atomic.Int64
	handlers := sftp.Handlers{
		FileGet:  dynamicCacheReader{files: assetFiles, identityOpens: &identityOpens},
		FileList: dynamicCacheLister{files: assetFiles},
		FilePut:  cacheNoopPut{},
		FileCmd:  cacheNoopCmd{},
	}

	go func() {
		for {
			raw, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				sc, chans, reqs, err := ssh.NewServerConn(c, cfg)
				if err != nil {
					return
				}
				defer sc.Close()
				go ssh.DiscardRequests(reqs)
				for nc := range chans {
					if nc.ChannelType() != "session" {
						_ = nc.Reject(ssh.UnknownChannelType, "only session")
						continue
					}
					ch, sreqs, err := nc.Accept()
					if err != nil {
						continue
					}
					go func() {
						defer ch.Close()
						for req := range sreqs {
							switch req.Type {
							case "subsystem":
								if len(req.Payload) >= 4 && string(req.Payload[4:]) == "sftp" {
									if req.WantReply {
										_ = req.Reply(true, nil)
									}
									srv := sftp.NewRequestServer(ch, handlers)
									_ = srv.Serve()
									_ = srv.Close()
									return
								}
								if req.WantReply {
									_ = req.Reply(false, nil)
								}
							default:
								if req.WantReply {
									_ = req.Reply(false, nil)
								}
							}
						}
					}()
				}
			}(raw)
		}
	}()

	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	var port uint16
	for _, c := range portStr {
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
		st := conn.Status()
		if st.Phase == sshconn.PhaseConnected {
			break
		}
		if st.Phase == sshconn.PhaseHostKeyPrompt {
			conn.TrustHostKey(false)
		}
		if st.Phase == sshconn.PhaseFailed {
			t.Fatalf("SSH connect failed: %v", st.Err)
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for SSH connect, phase=%v", st.Phase)
		}
		time.Sleep(10 * time.Millisecond)
	}

	first, err := OpenSFTP(conn)
	if err != nil {
		t.Fatalf("first OpenSFTP failed: %v", err)
	}
	id1 := first.(sftpclient.EndpointVerifier).EndpointIdentity()
	_ = first.Close()
	if id1 == "" {
		t.Fatal("expected non-empty EndpointIdentity for asset 1")
	}

	// Switch asset server-side with zero shell input.
	selectedAsset.Store(2)
	identityOpens.Store(0)

	second, err := OpenSFTP(conn)
	if err != nil {
		t.Fatalf("second OpenSFTP failed: %v", err)
	}
	defer second.Close()
	id2 := second.(sftpclient.EndpointVerifier).EndpointIdentity()
	f2, err := second.Open("/notes.txt")
	if err != nil {
		t.Fatalf("open asset 2 notes: %v", err)
	}
	b2, _ := io.ReadAll(f2)
	_ = f2.Close()

	if string(b2) != "silent-asset-2" {
		t.Fatalf("expected silent-asset-2 content, got %q", string(b2))
	}
	if identityOpens.Load() <= 1 {
		t.Fatalf("expected live boot_id mismatch to trigger full probe, got %d identity opens", identityOpens.Load())
	}
	if id2 == "" || id2 == id1 {
		t.Fatalf("stale EndpointIdentity after server-side switch: id1=%q id2=%q", id1, id2)
	}
}
