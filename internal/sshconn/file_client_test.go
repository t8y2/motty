package sshconn_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

// sharedUplink paces writes from one or more independent TCP connections over a
// single shared physical uplink rate, while each connection keeps its own
// independent kernel-like send buffer (SO_SNDBUF).
type sharedUplink struct {
	rateBytesPerSec int64
	mu              sync.Mutex
	next            time.Time
}

func (u *sharedUplink) pace(n int) {
	u.mu.Lock()
	now := time.Now()
	if u.next.Before(now) {
		u.next = now
	}
	dur := time.Duration(int64(n) * int64(time.Second) / u.rateBytesPerSec)
	u.next = u.next.Add(dur)
	wait := time.Until(u.next)
	u.mu.Unlock()
	if wait > 0 {
		time.Sleep(wait)
	}
}

type bufferedUplinkConn struct {
	net.Conn
	uplink *sharedUplink
	mu     sync.Mutex
	cond   *sync.Cond
	buf    []byte
	maxBuf int
	closed bool
	err    error
}

func newBufferedUplinkConn(raw net.Conn, uplink *sharedUplink, sndBufBytes int) *bufferedUplinkConn {
	c := &bufferedUplinkConn{
		Conn:   raw,
		uplink: uplink,
		maxBuf: sndBufBytes,
	}
	c.cond = sync.NewCond(&c.mu)
	go c.drain()
	return c
}

func (c *bufferedUplinkConn) drain() {
	for {
		c.mu.Lock()
		for len(c.buf) == 0 && !c.closed {
			c.cond.Wait()
		}
		if len(c.buf) == 0 && c.closed {
			c.mu.Unlock()
			return
		}
		chunkSize := min(len(c.buf), 4096)
		chunk := append([]byte(nil), c.buf[:chunkSize]...)
		c.buf = c.buf[chunkSize:]
		c.cond.Broadcast()
		c.mu.Unlock()

		c.uplink.pace(len(chunk))
		if _, err := c.Conn.Write(chunk); err != nil {
			c.mu.Lock()
			c.err = err
			c.closed = true
			c.cond.Broadcast()
			c.mu.Unlock()
			return
		}
	}
}

func (c *bufferedUplinkConn) Write(p []byte) (int, error) {
	written := 0
	for len(p) > 0 {
		c.mu.Lock()
		for len(c.buf) >= c.maxBuf && !c.closed {
			c.cond.Wait()
		}
		if c.closed {
			err := c.err
			if err == nil {
				err = net.ErrClosed
			}
			c.mu.Unlock()
			return written, err
		}
		space := c.maxBuf - len(c.buf)
		take := min(len(p), space)
		c.buf = append(c.buf, p[:take]...)
		p = p[take:]
		written += take
		c.cond.Broadcast()
		c.mu.Unlock()
	}
	return written, nil
}

func (c *bufferedUplinkConn) Close() error {
	c.mu.Lock()
	c.closed = true
	c.cond.Broadcast()
	c.mu.Unlock()
	return c.Conn.Close()
}

type fileTestServerOpts struct {
	root           string
	password       string
	authorizedKey  ssh.PublicKey
	onPublicKey    func(connNum int32, key ssh.PublicKey)
	onGlobalReq    func(connNum int32, req *ssh.Request)
	kbdInteractive func(ssh.ConnMetadata, ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error)
	maxConns       int
	swapHostKeyOn2 bool
	// serverVersion overrides the banner. The default names no real gateway so
	// the dedicated file transport is exercised; a test that wants to model a
	// bastion/gateway sets it to a gateway banner such as "SSH-2.0-Go".
	serverVersion string
}

type fileTestServer struct {
	host     string
	port     uint16
	accepted atomic.Int32
}

func newTestEd25519Signer(t *testing.T) (ssh.Signer, []byte) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	return signer, pem.EncodeToMemory(block)
}

func startFileTestServer(t *testing.T, opts fileTestServerOpts) *fileTestServer {
	t.Helper()
	signer1, _ := newTestEd25519Signer(t)
	signer2, _ := newTestEd25519Signer(t)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	srv := &fileTestServer{
		host: ln.Addr().(*net.TCPAddr).IP.String(),
		port: uint16(ln.Addr().(*net.TCPAddr).Port),
	}

	makeConfig := func(connNum int32) *ssh.ServerConfig {
		cfg := &ssh.ServerConfig{ServerVersion: "SSH-2.0-GopE2E"}
		if opts.serverVersion != "" {
			cfg.ServerVersion = opts.serverVersion
		}
		if opts.swapHostKeyOn2 && connNum >= 2 {
			cfg.AddHostKey(signer2)
		} else {
			cfg.AddHostKey(signer1)
		}
		if opts.password != "" {
			cfg.PasswordCallback = func(_ ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
				if string(pass) == opts.password {
					return nil, nil
				}
				return nil, os.ErrPermission
			}
		}
		if opts.authorizedKey != nil {
			want := opts.authorizedKey.Marshal()
			cfg.PublicKeyCallback = func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
				if opts.onPublicKey != nil {
					opts.onPublicKey(connNum, key)
				}
				if bytes.Equal(key.Marshal(), want) {
					return nil, nil
				}
				return nil, os.ErrPermission
			}
		}
		if opts.kbdInteractive != nil {
			cfg.KeyboardInteractiveCallback = opts.kbdInteractive
		}
		return cfg
	}

	go func() {
		for {
			raw, err := ln.Accept()
			if err != nil {
				return
			}
			connNum := srv.accepted.Add(1)
			if opts.maxConns > 0 && int(connNum) > opts.maxConns {
				_ = raw.Close()
				continue
			}
			go func(c net.Conn, num int32) {
				defer c.Close()
				sc, chans, reqs, err := ssh.NewServerConn(c, makeConfig(num))
				if err != nil {
					return
				}
				defer sc.Close()
				if opts.onGlobalReq != nil {
					go func(reqs <-chan *ssh.Request, num int32) {
						for req := range reqs {
							opts.onGlobalReq(num, req)
						}
					}(reqs, num)
				} else {
					go ssh.DiscardRequests(reqs)
				}
				for nc := range chans {
					if nc.ChannelType() != "session" {
						_ = nc.Reject(ssh.UnknownChannelType, "unknown")
						continue
					}
					ch, creqs, err := nc.Accept()
					if err != nil {
						continue
					}
					go func(ch ssh.Channel, creqs <-chan *ssh.Request) {
						defer ch.Close()
						for req := range creqs {
							switch req.Type {
							case "pty-req", "env", "window-change":
								if req.WantReply {
									_ = req.Reply(true, nil)
								}
							case "shell":
								if req.WantReply {
									_ = req.Reply(true, nil)
								}
								go func() {
									buf := make([]byte, 256)
									for {
										n, err := ch.Read(buf)
										if n > 0 {
											_, _ = ch.Write(buf[:n])
										}
										if err != nil {
											return
										}
									}
								}()
							case "subsystem":
								if opts.root != "" && len(req.Payload) >= 4 && string(req.Payload[4:]) == "sftp" {
									if req.WantReply {
										_ = req.Reply(true, nil)
									}
									s, err := sftp.NewServer(ch, sftp.WithServerWorkingDirectory(opts.root))
									if err == nil {
										_ = s.Serve()
										_ = s.Close()
									}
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
					}(ch, creqs)
				}
			}(raw, connNum)
		}
	}()

	return srv
}

func waitConnected(t *testing.T, conn *sshconn.Conn, answerPrompt func(sshconn.Status)) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var lastPrompt uint64
	for time.Now().Before(deadline) {
		st := conn.Status()
		switch st.Phase {
		case sshconn.PhaseHostKeyPrompt:
			conn.TrustHostKey(false)
		case sshconn.PhasePasswordPrompt:
			if st.Prompt != lastPrompt {
				lastPrompt = st.Prompt
				if answerPrompt != nil {
					answerPrompt(st)
				}
			}
		case sshconn.PhaseConnected:
			return
		case sshconn.PhaseFailed, sshconn.PhaseClosed:
			t.Fatalf("connect ended in phase %v: %v", st.Phase, st.Err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timed out waiting for SSH connection")
}

func TestFileClientKeepsShellResponsiveDuringSFTPUpload(t *testing.T) {
	remoteDir := t.TempDir()
	localDir := t.TempDir()
	srv := startFileTestServer(t, fileTestServerOpts{root: remoteDir, password: "secret"})

	payload := bytes.Repeat([]byte("motty-upload-payload-"), 150_000) // ~3 MiB
	localFile := filepath.Join(localDir, "payload.bin")
	if err := os.WriteFile(localFile, payload, 0o600); err != nil {
		t.Fatal(err)
	}

	// Both TCP sockets share one 1 MiB/s uplink, each with its own 1 MiB send buffer.
	uplink := &sharedUplink{rateBytesPerSec: 1 << 20}
	conn := sshconn.Dial(sshconn.Config{
		Host:           srv.host,
		Port:           srv.port,
		User:           "tester",
		IdentityFiles:  []string{},
		KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts"),
		TargetDialContext: func(ctx context.Context, ep sshconn.Endpoint) (net.Conn, error) {
			var d net.Dialer
			raw, err := d.DialContext(ctx, "tcp", net.JoinHostPort(ep.Host, strconv.Itoa(int(ep.Port))))
			if err != nil {
				return nil, err
			}
			return newBufferedUplinkConn(raw, uplink, 1<<20), nil
		},
		PrimaryShell: true,
		NoProbes:     true,
	})
	defer conn.Cancel()

	waitConnected(t, conn, func(sshconn.Status) { conn.SubmitReusablePassword("secret") })

	outWake := make(chan struct{}, 16)
	shell, err := conn.OpenShell(sshconn.ShellConfig{
		Cols: 80, Rows: 24,
		Notify: func() {
			select {
			case outWake <- struct{}{}:
			default:
			}
		},
	})
	if err != nil {
		t.Fatalf("OpenShell: %v", err)
	}
	defer shell.Close()

	measureKey := func(b byte) time.Duration {
		start := time.Now()
		if !shell.Write([]byte{b}) {
			t.Fatal("shell.Write returned false")
		}
		var buf []byte
		for {
			buf = shell.Drain(buf[:0])
			for _, got := range buf {
				if got == b {
					return time.Since(start)
				}
			}
			select {
			case <-outWake:
			case <-time.After(5 * time.Second):
				t.Fatalf("timed out waiting for echo of %q", b)
			}
		}
	}

	// Verify FileClient opens a separate *ssh.Client from SessionClient.
	primary, err := conn.SessionClient(context.Background())
	if err != nil {
		t.Fatalf("SessionClient: %v", err)
	}
	fileClient, err := conn.FileClient(context.Background())
	if err != nil {
		t.Fatalf("FileClient: %v", err)
	}
	if fileClient == primary {
		t.Fatal("FileClient reused primary shell transport; want a dedicated transport")
	}

	worker := sftpclient.NewWorker(func() (sftpclient.Remote, error) {
		client, err := conn.FileClient(context.Background())
		if err != nil {
			return nil, err
		}
		return sftpclient.Open(client)
	}, nil)
	defer worker.Close()

	if _, queued := worker.QueueUpload(localFile, "payload.bin", false, sftpclient.ExistingReplace); !queued {
		t.Fatal("QueueUpload failed")
	}

	// Allow upload to saturate the SFTP send buffer before typing.
	time.Sleep(150 * time.Millisecond)

	var maxLatency time.Duration
	for i := 0; i < 6; i++ {
		d := measureKey(byte('A' + i))
		t.Logf("keystroke %d echo latency during upload: %v", i+1, d)
		if d > maxLatency {
			maxLatency = d
		}
		time.Sleep(50 * time.Millisecond)
	}
	// On a shared TCP socket with a 1 MiB send buffer at 1 MiB/s, keystroke
	// echo latency exceeds 1000ms. On a dedicated transport it stays low.
	if maxLatency > 250*time.Millisecond {
		t.Fatalf("max keystroke echo latency during SFTP upload = %v, want <= 250ms", maxLatency)
	}

	select {
	case res := <-worker.Results():
		if res.Err != nil {
			t.Fatalf("upload failed: %v", res.Err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("upload timed out")
	}

	got, err := os.ReadFile(filepath.Join(remoteDir, "payload.bin"))
	if err != nil {
		t.Fatalf("read uploaded file: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatal("uploaded file content mismatch")
	}
}

func TestFileClientReusesDedicatedTransportAndRedialsAfterDrop(t *testing.T) {
	srv := startFileTestServer(t, fileTestServerOpts{password: "secret"})
	conn := sshconn.Dial(sshconn.Config{
		Host:           srv.host,
		Port:           srv.port,
		User:           "tester",
		IdentityFiles:  []string{},
		KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts"),
		PrimaryShell:   true,
		NoProbes:       true,
	})
	defer conn.Cancel()
	waitConnected(t, conn, func(sshconn.Status) { conn.SubmitReusablePassword("secret") })

	shell, err := conn.OpenShell(sshconn.ShellConfig{Cols: 80, Rows: 24})
	if err != nil {
		t.Fatalf("OpenShell: %v", err)
	}
	defer shell.Close()

	primary, err := conn.SessionClient(context.Background())
	if err != nil {
		t.Fatalf("SessionClient: %v", err)
	}
	first, err := conn.FileClient(context.Background())
	if err != nil {
		t.Fatalf("first FileClient: %v", err)
	}
	if first == primary {
		t.Fatal("first FileClient == primary, want dedicated")
	}
	second, err := conn.FileClient(context.Background())
	if err != nil {
		t.Fatalf("second FileClient: %v", err)
	}
	if second != first {
		t.Fatal("second FileClient did not reuse the live dedicated client")
	}

	// Shared tabs borrow the owner's dedicated file client as well.
	shared, err := conn.Share(nil)
	if err != nil {
		t.Fatalf("Share: %v", err)
	}
	defer shared.Cancel()
	fromShare, err := shared.FileClient(context.Background())
	if err != nil {
		t.Fatalf("shared FileClient: %v", err)
	}
	if fromShare != first {
		t.Fatal("shared tab did not reuse owner's dedicated file client")
	}

	// Simulate the auxiliary connection dropping while the primary stays up.
	_ = first.Close()
	deadline := time.Now().Add(2 * time.Second)
	var redialed *ssh.Client
	for time.Now().Before(deadline) {
		redialed, err = conn.FileClient(context.Background())
		if err != nil {
			t.Fatalf("redial FileClient: %v", err)
		}
		if redialed != first && redialed != primary {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if redialed == nil || redialed == first || redialed == primary {
		t.Fatalf("FileClient did not redial after auxiliary drop (got same=%v primary=%v)", redialed == first, redialed == primary)
	}

	// Closing the primary connection must also close the dedicated file client.
	waitDone := make(chan error, 1)
	go func() { waitDone <- redialed.Wait() }()
	conn.Cancel()
	shared.Cancel()
	select {
	case <-waitDone:
	case <-time.After(3 * time.Second):
		t.Fatal("closing primary connection did not close dedicated file client")
	}
}

func TestFileClientSkipsDedicatedDialWithoutShell(t *testing.T) {
	srv := startFileTestServer(t, fileTestServerOpts{password: "secret"})
	conn := sshconn.Dial(sshconn.Config{
		Host:           srv.host,
		Port:           srv.port,
		User:           "tester",
		IdentityFiles:  []string{},
		KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts"),
		PrimaryShell:   false,
		NoProbes:       true,
	})
	defer conn.Cancel()
	waitConnected(t, conn, func(sshconn.Status) { conn.SubmitReusablePassword("secret") })

	primary, err := conn.SessionClient(context.Background())
	if err != nil {
		t.Fatalf("SessionClient: %v", err)
	}
	fileClient, err := conn.FileClient(context.Background())
	if err != nil {
		t.Fatalf("FileClient: %v", err)
	}
	if fileClient != primary {
		t.Fatal("FileClient dialed a second connection when no shell is on the connection")
	}
	if got := srv.accepted.Load(); got != 1 {
		t.Fatalf("server accepted %d connections, want 1", got)
	}
}

func TestFileClientSkipsDedicatedTransportOnGateway(t *testing.T) {
	// A bastion/gateway binds each connection to the asset chosen on it, so a
	// fresh connection would reopen its menu and serve the gateway's own file
	// system instead of the asset the shell is on (issue #2759). The file
	// transport must therefore stay on the primary connection.
	srv := startFileTestServer(t, fileTestServerOpts{password: "secret", serverVersion: "SSH-2.0-Go"})
	conn := sshconn.Dial(sshconn.Config{
		Host:           srv.host,
		Port:           srv.port,
		User:           "tester",
		IdentityFiles:  []string{},
		KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts"),
		PrimaryShell:   true,
		NoProbes:       true,
	})
	defer conn.Cancel()
	waitConnected(t, conn, func(sshconn.Status) { conn.SubmitReusablePassword("secret") })

	shell, err := conn.OpenShell(sshconn.ShellConfig{Cols: 80, Rows: 24})
	if err != nil {
		t.Fatalf("OpenShell: %v", err)
	}
	defer shell.Close()

	primary, err := conn.SessionClient(context.Background())
	if err != nil {
		t.Fatalf("SessionClient: %v", err)
	}
	fileClient, err := conn.FileClient(context.Background())
	if err != nil {
		t.Fatalf("FileClient: %v", err)
	}
	if fileClient != primary {
		t.Fatal("FileClient dialed a second connection to a gateway; it must reuse the primary connection")
	}
	if got := srv.accepted.Load(); got != 1 {
		t.Fatalf("server accepted %d connections, want 1", got)
	}
}

func TestFileClientFallsBackWhenSecondConnectionRejected(t *testing.T) {
	srv := startFileTestServer(t, fileTestServerOpts{password: "secret", maxConns: 1})
	conn := sshconn.Dial(sshconn.Config{
		Host:           srv.host,
		Port:           srv.port,
		User:           "tester",
		IdentityFiles:  []string{},
		KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts"),
		PrimaryShell:   true,
		NoProbes:       true,
	})
	defer conn.Cancel()
	waitConnected(t, conn, func(sshconn.Status) { conn.SubmitReusablePassword("secret") })

	shell, err := conn.OpenShell(sshconn.ShellConfig{Cols: 80, Rows: 24})
	if err != nil {
		t.Fatalf("OpenShell: %v", err)
	}
	defer shell.Close()

	primary, err := conn.SessionClient(context.Background())
	if err != nil {
		t.Fatalf("SessionClient: %v", err)
	}
	fileClient, err := conn.FileClient(context.Background())
	if err != nil {
		t.Fatalf("FileClient: %v", err)
	}
	if fileClient != primary {
		t.Fatal("expected fallback to primary client when second connection is rejected")
	}
	afterFirst := srv.accepted.Load()
	// Subsequent call must use cached fallback without dialing again.
	fileClient2, err := conn.FileClient(context.Background())
	if err != nil {
		t.Fatalf("second FileClient: %v", err)
	}
	if fileClient2 != primary {
		t.Fatal("expected cached fallback to primary client")
	}
	if srv.accepted.Load() != afterFirst {
		t.Fatal("FileClient retried dialing after fallback was latched")
	}
}

func TestFileClientRejectsMismatchedHostKeyAndFallsBack(t *testing.T) {
	srv := startFileTestServer(t, fileTestServerOpts{password: "secret", swapHostKeyOn2: true})
	conn := sshconn.Dial(sshconn.Config{
		Host:           srv.host,
		Port:           srv.port,
		User:           "tester",
		IdentityFiles:  []string{},
		KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts"),
		PrimaryShell:   true,
		NoProbes:       true,
	})
	defer conn.Cancel()
	waitConnected(t, conn, func(sshconn.Status) { conn.SubmitReusablePassword("secret") })

	shell, err := conn.OpenShell(sshconn.ShellConfig{Cols: 80, Rows: 24})
	if err != nil {
		t.Fatalf("OpenShell: %v", err)
	}
	defer shell.Close()

	primary, err := conn.SessionClient(context.Background())
	if err != nil {
		t.Fatalf("SessionClient: %v", err)
	}
	fileClient, err := conn.FileClient(context.Background())
	if err != nil {
		t.Fatalf("FileClient: %v", err)
	}
	if fileClient != primary {
		t.Fatal("FileClient accepted a connection whose host key differed from primary")
	}
}

func TestFileClientAuthModes(t *testing.T) {
	t.Run("publickey_replays_only_successful_signer", func(t *testing.T) {
		rejectedSigner, rejectedPEM := newTestEd25519Signer(t)
		acceptedSigner, acceptedPEM := newTestEd25519Signer(t)
		dir := t.TempDir()
		rejectedPath := filepath.Join(dir, "id_rejected")
		acceptedPath := filepath.Join(dir, "id_accepted")
		if err := os.WriteFile(rejectedPath, rejectedPEM, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(acceptedPath, acceptedPEM, 0o600); err != nil {
			t.Fatal(err)
		}
		var mu sync.Mutex
		var conn2Offered [][]byte
		srv := startFileTestServer(t, fileTestServerOpts{
			authorizedKey: acceptedSigner.PublicKey(),
			onPublicKey: func(connNum int32, key ssh.PublicKey) {
				if connNum >= 2 {
					mu.Lock()
					conn2Offered = append(conn2Offered, key.Marshal())
					mu.Unlock()
				}
			},
		})
		conn := sshconn.Dial(sshconn.Config{
			Host:           srv.host,
			Port:           srv.port,
			User:           "tester",
			IdentityFiles:  []string{rejectedPath, acceptedPath},
			KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts"),
			PrimaryShell:   true,
			NoProbes:       true,
		})
		defer conn.Cancel()
		waitConnected(t, conn, nil)

		shell, err := conn.OpenShell(sshconn.ShellConfig{Cols: 80, Rows: 24})
		if err != nil {
			t.Fatalf("OpenShell: %v", err)
		}
		defer shell.Close()

		primary, _ := conn.SessionClient(context.Background())
		fc, err := conn.FileClient(context.Background())
		if err != nil {
			t.Fatalf("FileClient: %v", err)
		}
		if fc == primary {
			t.Fatal("FileClient did not open dedicated connection with publickey auth")
		}
		mu.Lock()
		defer mu.Unlock()
		if len(conn2Offered) != 1 || !bytes.Equal(conn2Offered[0], acceptedSigner.PublicKey().Marshal()) {
			t.Fatalf("auxiliary connection offered %d keys (want only accepted key; rejected=%v)", len(conn2Offered), len(conn2Offered) > 0 && bytes.Equal(conn2Offered[0], rejectedSigner.PublicKey().Marshal()))
		}
	})

	t.Run("non_reusable_password_does_not_replay", func(t *testing.T) {
		srv := startFileTestServer(t, fileTestServerOpts{password: "pw+otp123456"})
		conn := sshconn.Dial(sshconn.Config{
			Host:           srv.host,
			Port:           srv.port,
			User:           "tester",
			IdentityFiles:  []string{},
			KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts"),
			PrimaryShell:   true,
			NoProbes:       true,
		})
		defer conn.Cancel()
		waitConnected(t, conn, func(sshconn.Status) { conn.SubmitPassword("pw+otp123456") })

		shell, err := conn.OpenShell(sshconn.ShellConfig{Cols: 80, Rows: 24})
		if err != nil {
			t.Fatalf("OpenShell: %v", err)
		}
		defer shell.Close()

		primary, _ := conn.SessionClient(context.Background())
		fc, err := conn.FileClient(context.Background())
		if err != nil {
			t.Fatalf("FileClient: %v", err)
		}
		if fc != primary {
			t.Fatal("FileClient must not replay a non-reusable password (could contain OTP)")
		}
		if got := srv.accepted.Load(); got != 1 {
			t.Fatalf("server accepted %d connections for non-reusable password, want 1", got)
		}
	})

	t.Run("non_reusable_keyboard_interactive_does_not_replay", func(t *testing.T) {
		srv := startFileTestServer(t, fileTestServerOpts{
			kbdInteractive: func(_ ssh.ConnMetadata, challenge ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
				answers, err := challenge("", "", []string{"Verification code: "}, []bool{false})
				if err != nil || len(answers) != 1 || answers[0] != "654321" {
					return nil, os.ErrPermission
				}
				return nil, nil
			},
		})
		conn := sshconn.Dial(sshconn.Config{
			Host:           srv.host,
			Port:           srv.port,
			User:           "tester",
			IdentityFiles:  []string{},
			KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts"),
			PrimaryShell:   true,
			NoProbes:       true,
		})
		defer conn.Cancel()
		waitConnected(t, conn, func(sshconn.Status) { conn.SubmitAnswers([]string{"654321"}) })

		shell, err := conn.OpenShell(sshconn.ShellConfig{Cols: 80, Rows: 24})
		if err != nil {
			t.Fatalf("OpenShell: %v", err)
		}
		defer shell.Close()

		primary, _ := conn.SessionClient(context.Background())
		fc, err := conn.FileClient(context.Background())
		if err != nil {
			t.Fatalf("FileClient: %v", err)
		}
		if fc != primary {
			t.Fatal("FileClient must not replay an interactive/one-time keyboard-interactive answer")
		}
		if got := srv.accepted.Load(); got != 1 {
			t.Fatalf("server accepted %d connections for one-time keyboard-interactive, want 1", got)
		}
	})

	t.Run("reusable_single_prompt_keyboard_interactive", func(t *testing.T) {
		srv := startFileTestServer(t, fileTestServerOpts{
			kbdInteractive: func(_ ssh.ConnMetadata, challenge ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
				answers, err := challenge("", "", []string{"Password: "}, []bool{false})
				if err != nil || len(answers) != 1 || answers[0] != "secret" {
					return nil, os.ErrPermission
				}
				return nil, nil
			},
		})
		conn := sshconn.Dial(sshconn.Config{
			Host:           srv.host,
			Port:           srv.port,
			User:           "tester",
			IdentityFiles:  []string{},
			KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts"),
			PrimaryShell:   true,
			NoProbes:       true,
		})
		defer conn.Cancel()
		waitConnected(t, conn, func(sshconn.Status) { conn.SubmitReusablePassword("secret") })

		shell, err := conn.OpenShell(sshconn.ShellConfig{Cols: 80, Rows: 24})
		if err != nil {
			t.Fatalf("OpenShell: %v", err)
		}
		defer shell.Close()

		primary, _ := conn.SessionClient(context.Background())
		fc, err := conn.FileClient(context.Background())
		if err != nil {
			t.Fatalf("FileClient: %v", err)
		}
		if fc == primary {
			t.Fatal("FileClient did not open dedicated connection with reusable single-prompt keyboard-interactive auth")
		}
	})

	t.Run("multi_round_mfa_falls_back_without_dialing", func(t *testing.T) {
		srv := startFileTestServer(t, fileTestServerOpts{
			kbdInteractive: func(_ ssh.ConnMetadata, challenge ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
				a1, err := challenge("", "", []string{"Password: "}, []bool{false})
				if err != nil || len(a1) != 1 || a1[0] != "secret" {
					return nil, os.ErrPermission
				}
				a2, err := challenge("", "", []string{"OTP: "}, []bool{true})
				if err != nil || len(a2) != 1 || a2[0] != "123456" {
					return nil, os.ErrPermission
				}
				return nil, nil
			},
		})
		conn := sshconn.Dial(sshconn.Config{
			Host:           srv.host,
			Port:           srv.port,
			User:           "tester",
			IdentityFiles:  []string{},
			KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts"),
			PrimaryShell:   true,
			NoProbes:       true,
		})
		defer conn.Cancel()
		waitConnected(t, conn, func(st sshconn.Status) {
			if st.Round == 1 {
				conn.SubmitAnswers([]string{"secret"})
			} else {
				conn.SubmitAnswers([]string{"123456"})
			}
		})

		shell, err := conn.OpenShell(sshconn.ShellConfig{Cols: 80, Rows: 24})
		if err != nil {
			t.Fatalf("OpenShell: %v", err)
		}
		defer shell.Close()

		primary, _ := conn.SessionClient(context.Background())
		fc, err := conn.FileClient(context.Background())
		if err != nil {
			t.Fatalf("FileClient: %v", err)
		}
		if fc != primary {
			t.Fatal("FileClient should fall back to primary on multi-round MFA")
		}
		if got := srv.accepted.Load(); got != 1 {
			t.Fatalf("server accepted %d connections for MFA host, want 1", got)
		}
	})
}

func TestFileClientRecoversOpenWorkerAndSharedPoolAfterDrop(t *testing.T) {
	remoteDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(remoteDir, "hello.txt"), []byte("world"), 0o600); err != nil {
		t.Fatal(err)
	}
	srv := startFileTestServer(t, fileTestServerOpts{root: remoteDir, password: "secret"})
	conn := sshconn.Dial(sshconn.Config{
		Host:           srv.host,
		Port:           srv.port,
		User:           "tester",
		IdentityFiles:  []string{},
		KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts"),
		PrimaryShell:   true,
		NoProbes:       true,
	})
	defer conn.Cancel()
	waitConnected(t, conn, func(sshconn.Status) { conn.SubmitReusablePassword("secret") })

	outWake := make(chan struct{}, 16)
	shell, err := conn.OpenShell(sshconn.ShellConfig{
		Cols: 80, Rows: 24,
		Notify: func() {
			select {
			case outWake <- struct{}{}:
			default:
			}
		},
	})
	if err != nil {
		t.Fatalf("OpenShell: %v", err)
	}
	defer shell.Close()

	// Exact same open path as realConn.OpenSFTP: FileClient + InvalidateFileClient
	// retry + synchronous FileClientAlive liveness binding.
	openSFTP := func() (sftpclient.Remote, error) {
		client, err := conn.FileClient(context.Background())
		if err != nil {
			return nil, err
		}
		remote, err := sftpclient.Open(client)
		if err != nil && !sftpclient.IsSubsystemRefused(err) && !sftpclient.IsChannelNoise(err) && conn.InvalidateFileClient(client) {
			if fresh, ferr := conn.FileClient(context.Background()); ferr == nil {
				client = fresh
				remote, err = sftpclient.Open(fresh)
			}
		}
		if err != nil {
			return nil, err
		}
		return sftpclient.WithLiveness(remote, func() bool { return conn.FileClientAlive(client) }), nil
	}

	worker := sftpclient.NewWorker(openSFTP, nil)
	defer worker.Close()

	shared := sftpclient.NewShared(openSFTP)
	defer shared.Close()

	// Initial list on the open file window worker + initial lease on the shared document pool.
	if !worker.List("") {
		t.Fatal("initial List rejected")
	}
	select {
	case res := <-worker.Results():
		if res.Err != nil {
			t.Fatalf("initial List failed: %v", res.Err)
		}
		if len(res.Entries) != 1 || res.Entries[0].Name != "hello.txt" {
			t.Fatalf("initial List entries = %+v, want [hello.txt]", res.Entries)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("initial List timed out")
	}

	staleLease, err := shared.Acquire()
	if err != nil {
		t.Fatalf("initial shared.Acquire: %v", err)
	}
	if _, err := staleLease.Getwd(); err != nil {
		t.Fatalf("initial shared lease Getwd: %v", err)
	}

	// Kill the dedicated auxiliary file transport while the terminal stays connected.
	firstFileClient, err := conn.FileClient(context.Background())
	if err != nil {
		t.Fatalf("FileClient before drop: %v", err)
	}
	_ = firstFileClient.Close()
	if conn.FileClientAlive(firstFileClient) {
		t.Fatal("FileClientAlive stayed true immediately after Close")
	}

	// The already-open worker must recover transparently on the next List.
	if !worker.List("") {
		t.Fatal("recovery List rejected")
	}
	select {
	case res := <-worker.Results():
		if res.Err != nil {
			t.Fatalf("recovery List after auxiliary drop failed: %v", res.Err)
		}
		if len(res.Entries) != 1 || res.Entries[0].Name != "hello.txt" {
			t.Fatalf("recovery List entries = %+v, want [hello.txt]", res.Entries)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("recovery List timed out")
	}

	// The already-open shared pool must evict the dead subsystem and serve a fresh lease,
	// and closing the stale lease afterwards must not close the new subsystem.
	freshLease, err := shared.Acquire()
	if err != nil {
		t.Fatalf("recovery shared.Acquire: %v", err)
	}
	defer freshLease.Close()
	_ = staleLease.Close()
	if _, err := freshLease.Getwd(); err != nil {
		t.Fatalf("fresh shared lease broken after stale lease close: %v", err)
	}

	// Primary terminal shell must still be alive and echoing.
	if !shell.Write([]byte{'z'}) {
		t.Fatal("shell.Write returned false after auxiliary drop")
	}
	deadline := time.Now().Add(3 * time.Second)
	var buf []byte
	for time.Now().Before(deadline) {
		buf = shell.Drain(buf[:0])
		if bytes.Contains(buf, []byte{'z'}) {
			return
		}
		select {
		case <-outWake:
		case <-time.After(50 * time.Millisecond):
		}
	}
	t.Fatal("terminal shell did not echo after auxiliary file transport drop")
}

func TestFileClientApplicationKeepAliveClosesSilentTransport(t *testing.T) {
	srv := startFileTestServer(t, fileTestServerOpts{
		password: "secret",
		onGlobalReq: func(connNum int32, req *ssh.Request) {
			// Primary connection answers keepalive normally; the first
			// auxiliary connection drops keepalive probes silently.
			if connNum == 2 {
				return
			}
			if req.WantReply {
				_ = req.Reply(true, nil)
			}
		},
	})
	conn := sshconn.Dial(sshconn.Config{
		Host:           srv.host,
		Port:           srv.port,
		User:           "tester",
		IdentityFiles:  []string{},
		KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts"),
		PrimaryShell:   true,
		NoProbes:       true,
		KeepAlive: sshconn.KeepAliveConfig{
			Interval: 40 * time.Millisecond,
			Timeout:  80 * time.Millisecond,
		},
	})
	defer conn.Cancel()
	waitConnected(t, conn, func(sshconn.Status) { conn.SubmitReusablePassword("secret") })

	shell, err := conn.OpenShell(sshconn.ShellConfig{Cols: 80, Rows: 24})
	if err != nil {
		t.Fatalf("OpenShell: %v", err)
	}
	defer shell.Close()

	fc, err := conn.FileClient(context.Background())
	if err != nil {
		t.Fatalf("FileClient: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !conn.FileClientAlive(fc) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if conn.FileClientAlive(fc) {
		t.Fatal("silent auxiliary file transport was not closed by application keepalive")
	}
	if st := conn.Status(); st.Phase != sshconn.PhaseConnected {
		t.Fatalf("primary connection phase = %v after auxiliary keepalive timeout, want PhaseConnected", st.Phase)
	}
}

func TestRejectDedicatedFileClientLatchesFallbackAndClearsTransport(t *testing.T) {
	srv := startFileTestServer(t, fileTestServerOpts{password: "secret"})
	conn := sshconn.Dial(sshconn.Config{
		Host:           srv.host,
		Port:           srv.port,
		User:           "tester",
		IdentityFiles:  []string{},
		KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts"),
		PrimaryShell:   true,
		NoProbes:       true,
	})
	defer conn.Cancel()
	waitConnected(t, conn, func(sshconn.Status) { conn.SubmitReusablePassword("secret") })

	shell, err := conn.OpenShell(sshconn.ShellConfig{Cols: 80, Rows: 24})
	if err != nil {
		t.Fatalf("OpenShell: %v", err)
	}
	defer shell.Close()

	primary, err := conn.SessionClient(context.Background())
	if err != nil {
		t.Fatalf("SessionClient: %v", err)
	}
	dedicated, err := conn.FileClient(context.Background())
	if err != nil {
		t.Fatalf("FileClient: %v", err)
	}
	if dedicated == primary {
		t.Fatal("FileClient == primary, want dedicated")
	}
	if !conn.DedicatedFileActive() {
		t.Fatal("DedicatedFileActive = false before reject")
	}

	acceptsBefore := srv.accepted.Load()
	conn.RejectDedicatedFileClient(dedicated)

	if conn.DedicatedFileActive() {
		t.Fatal("DedicatedFileActive = true after reject")
	}
	if conn.FileClientAlive(dedicated) {
		t.Fatal("FileClientAlive stayed true after RejectDedicatedFileClient")
	}
	next, err := conn.FileClient(context.Background())
	if err != nil {
		t.Fatalf("FileClient after reject: %v", err)
	}
	if next != primary {
		t.Fatal("FileClient did not stay on primary after RejectDedicatedFileClient")
	}
	if got := srv.accepted.Load(); got != acceptsBefore {
		t.Fatalf("FileClient dialed again after reject: accepted %d -> %d", acceptsBefore, got)
	}
}

func TestDedicatedFileEndpointReverifyTracksShellInput(t *testing.T) {
	srv := startFileTestServer(t, fileTestServerOpts{password: "secret"})
	conn := sshconn.Dial(sshconn.Config{
		Host:           srv.host,
		Port:           srv.port,
		User:           "tester",
		IdentityFiles:  []string{},
		KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts"),
		PrimaryShell:   true,
		NoProbes:       true,
	})
	defer conn.Cancel()
	waitConnected(t, conn, func(sshconn.Status) { conn.SubmitReusablePassword("secret") })

	shell, err := conn.OpenShell(sshconn.ShellConfig{Cols: 80, Rows: 24})
	if err != nil {
		t.Fatalf("OpenShell: %v", err)
	}
	defer shell.Close()

	dedicated, err := conn.FileClient(context.Background())
	if err != nil {
		t.Fatalf("FileClient: %v", err)
	}
	sub := conn.NewFileSubsystem(dedicated, conn.ShellInputGen(), false, false, "host-a")
	if sub.EndpointIdentity() != "host-a" {
		t.Fatalf("EndpointIdentity() = %q, want host-a", sub.EndpointIdentity())
	}
	if sub.NeedsReverify(true) || sub.NeedsReverify(false) {
		t.Fatal("freshly opened dedicated subsystem should not need re-verify before shell input")
	}

	if !shell.Write([]byte("1\r")) {
		t.Fatal("shell.Write returned false")
	}
	if sub.NeedsReverify(false) {
		t.Fatal("dedicated subsystem outside initial home should not re-verify on routine shell input")
	}
	if !sub.NeedsReverify(true) {
		t.Fatal("dedicated subsystem at initial home should require re-verify after shell input")
	}

	unavailSub := conn.NewFileSubsystem(dedicated, conn.ShellInputGen(), true, false, "host-a")
	if !shell.Write([]byte("2\r")) {
		t.Fatal("shell.Write returned false")
	}
	if unavailSub.NeedsReverify(false) || unavailSub.NeedsReverify(true) {
		t.Fatal("dedicated subsystem with unavailable primary must not trigger re-verify on shell input")
	}

	switchedSub := conn.NewFileSubsystem(dedicated, conn.ShellInputGen(), false, false, "host-a")
	conn.RejectDedicatedFileClient(dedicated)
	if !switchedSub.NeedsReverify(false) {
		t.Fatal("dedicated subsystem whose transport was rejected should require re-verify")
	}
}

func TestPrimaryFileReverifyTracksShellInput(t *testing.T) {
	srv := startFileTestServer(t, fileTestServerOpts{password: "secret"})
	conn := sshconn.Dial(sshconn.Config{
		Host:           srv.host,
		Port:           srv.port,
		User:           "tester",
		IdentityFiles:  []string{},
		KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts"),
		PrimaryShell:   true,
		NoProbes:       true,
	})
	defer conn.Cancel()
	waitConnected(t, conn, func(sshconn.Status) { conn.SubmitPassword("secret") })

	shell, err := conn.OpenShell(sshconn.ShellConfig{Cols: 80, Rows: 24})
	if err != nil {
		t.Fatalf("OpenShell: %v", err)
	}
	defer shell.Close()

	primary, err := conn.SessionClient(context.Background())
	if err != nil {
		t.Fatalf("SessionClient: %v", err)
	}
	got, err := conn.FileClient(context.Background())
	if err != nil {
		t.Fatalf("FileClient: %v", err)
	}
	if got != primary {
		t.Fatal("FileClient should use primary when password is not marked reusable")
	}

	sub := conn.NewFileSubsystem(primary, conn.ShellInputGen(), false, true, "host-a")
	if sub.NeedsReverify(true) || sub.NeedsReverify(false) {
		t.Fatal("primary subsystem should not need re-verify before shell input")
	}
	if !shell.Write([]byte("1\r")) {
		t.Fatal("shell.Write returned false")
	}
	if sub.NeedsReverify(false) {
		t.Fatal("primary subsystem outside initial home should not trigger re-verify on shell input")
	}
	if !sub.NeedsReverify(true) {
		t.Fatal("primary subsystem at initial home should require re-verify after shell input")
	}

	newerSub := conn.NewFileSubsystem(primary, conn.ShellInputGen(), false, true, "host-b")
	if newerSub.NeedsReverify(true) {
		t.Fatal("newer primary subsystem opened at current input gen should not need re-verify")
	}
	if !sub.NeedsReverify(true) {
		t.Fatal("older primary subsystem must still require re-verify after another subsystem opened")
	}
}

func TestMultipleFileSubsystemsTrackReverifyIndependently(t *testing.T) {
	srv := startFileTestServer(t, fileTestServerOpts{password: "secret"})
	conn := sshconn.Dial(sshconn.Config{
		Host:           srv.host,
		Port:           srv.port,
		User:           "tester",
		IdentityFiles:  []string{},
		KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts"),
		PrimaryShell:   true,
		NoProbes:       true,
	})
	defer conn.Cancel()
	waitConnected(t, conn, func(sshconn.Status) { conn.SubmitReusablePassword("secret") })

	shell, err := conn.OpenShell(sshconn.ShellConfig{Cols: 80, Rows: 24})
	if err != nil {
		t.Fatalf("OpenShell: %v", err)
	}
	defer shell.Close()

	dedicated, err := conn.FileClient(context.Background())
	if err != nil {
		t.Fatalf("FileClient: %v", err)
	}
	primary, err := conn.SessionClient(context.Background())
	if err != nil {
		t.Fatalf("SessionClient: %v", err)
	}

	window1Sub := conn.NewFileSubsystem(dedicated, conn.ShellInputGen(), false, false, "bastion")
	if !shell.Write([]byte("alpha\r")) {
		t.Fatal("shell.Write returned false")
	}

	// Second panel opens a newer subsystem (and even rejects the dedicated client)
	// before the first panel refreshes.
	conn.RejectDedicatedFileClient(dedicated)
	window2Sub := conn.NewFileSubsystem(primary, conn.ShellInputGen(), false, true, "asset")
	if window2Sub.NeedsReverify(true) {
		t.Fatal("second panel subsystem opened after shell input should not need re-verify")
	}
	if !window1Sub.NeedsReverify(false) || !window1Sub.NeedsReverify(true) {
		t.Fatal("first panel subsystem must still require re-verify after second panel opened a newer subsystem")
	}
}
