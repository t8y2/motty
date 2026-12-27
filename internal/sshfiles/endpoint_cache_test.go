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
	cfg := &ssh.ServerConfig{NoClientAuth: true}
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

	// 2. Second cold open reuses the verified endpoint with zero identity reads.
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
	if got := identityOpens.Load(); got != 0 {
		t.Fatalf("second cold OpenSFTP should not re-probe identity files, got %d opens", got)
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

	// 2. Second cold open hits the cache: 1 SFTP open, 0 identity reads.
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
	if got := identityOpens.Load(); got != 0 {
		p, _ := conn.SessionClient(context.Background())
		d, _ := conn.FileClient(context.Background())
		cid, up, cok := conn.CachedFileEndpoint(p, d, conn.ShellInputGen())
		t.Fatalf("second dedicated cold OpenSFTP should not re-probe identity files, got %d opens (sftpOpens=%d same=%v cached=%q usedPrimary=%v ok=%v)", got, sftpOpens.Load(), p == d, cid, up, cok)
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
