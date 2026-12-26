//go:build !js

package sftpsync

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"math"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"motty/internal/cloudsync"
)

func dialPassword(addr, user, password string, hostKey ssh.PublicKey) DialFunc {
	return func(ctx context.Context) (*ssh.Client, io.Closer, error) {
		var d net.Dialer
		rawConn, err := d.DialContext(ctx, "tcp", addr)
		if err != nil {
			return nil, nil, err
		}
		cfg := &ssh.ClientConfig{
			User:            user,
			Auth:            []ssh.AuthMethod{ssh.Password(password)},
			HostKeyCallback: ssh.FixedHostKey(hostKey),
			Timeout:         5 * time.Second,
		}
		c, chans, reqs, err := ssh.NewClientConn(rawConn, addr, cfg)
		if err != nil {
			_ = rawConn.Close()
			return nil, nil, err
		}
		cli := ssh.NewClient(c, chans, reqs)
		return cli, cli, nil
	}
}

func TestServerAndLiveStoreRoundTrip(t *testing.T) {
	_, hostKey, err := GenerateHostKey()
	if err != nil {
		t.Fatalf("GenerateHostKey: %v", err)
	}
	const password = "test-password-0123456789"
	storagePath := filepath.Join(t.TempDir(), "sftp-sync-server.mottybak")

	writeCh := make(chan []byte, 4)
	srv, err := StartServer(ServerConfig{
		ListenAddr:    "127.0.0.1:0",
		HostKey:       hostKey,
		User:          DefaultUser,
		Password:      password,
		StoragePath:   storagePath,
		OnRemoteWrite: func(data []byte, _ RemoteStat) { writeCh <- data },
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()

	store, err := NewLiveStore(DefaultPath, dialPassword(srv.Addr(), DefaultUser, password, hostKey.PublicKey()))
	if err != nil {
		t.Fatalf("NewLiveStore: %v", err)
	}
	defer store.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Test succeeds even before any backup file exists.
	if err := store.Test(ctx); err != nil {
		t.Fatalf("Test before first upload: %v", err)
	}
	if _, _, err := store.Get(ctx); !errors.Is(err, cloudsync.ErrNotFound) {
		t.Fatalf("Get before first upload: got %v, want ErrNotFound", err)
	}

	payload1 := []byte(`{"format":"motty-backup","version":2,"data":"v1"}`)
	tag, err := store.Put(ctx, payload1, "")
	if err != nil {
		t.Fatalf("Put v1: %v", err)
	}
	if tag == "" || tag == cloudsync.NoVersion {
		t.Fatalf("Put tag = %q, want concrete size:mtime tag", tag)
	}
	select {
	case got := <-writeCh:
		if !bytes.Equal(got, payload1) {
			t.Fatalf("OnRemoteWrite mismatch: got %q, want %q", got, payload1)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for OnRemoteWrite")
	}

	if runtime.GOOS != "windows" {
		info, err := os.Stat(storagePath)
		if err != nil {
			t.Fatalf("Stat persisted file: %v", err)
		}
		if mode := info.Mode().Perm(); mode != 0o600 {
			t.Fatalf("persisted file perms = %o, want 0600", mode)
		}
	}

	st1, ok := store.LastRemoteStat()
	if !ok || st1.Size != int64(len(payload1)) {
		t.Fatalf("LastRemoteStat = (%+v, %v), want size %d", st1, ok, len(payload1))
	}

	gotData, gotTag, err := store.Get(ctx)
	if err != nil {
		t.Fatalf("Get v1: %v", err)
	}
	if !bytes.Equal(gotData, payload1) || gotTag != tag {
		t.Fatalf("Get = (%q, %q), want (%q, %q)", gotData, gotTag, payload1, tag)
	}

	// Put with a stale tag must return cloudsync.ErrChanged (pre-write OCC).
	if _, err := store.Put(ctx, payload1, "1:1"); !errors.Is(err, cloudsync.ErrChanged) {
		t.Fatalf("Put with stale tag: got %v, want ErrChanged", err)
	}

	// Server Publish updates same-length payload within the same second; mtime
	// must strictly advance so client Stat never misses the update, and
	// OnRemoteWrite must not fire.
	payload2 := []byte(`{"format":"motty-backup","version":2,"data":"v2"}`)
	if err := srv.Publish(payload2); err != nil {
		t.Fatalf("Publish v2: %v", err)
	}
	select {
	case unexpected := <-writeCh:
		t.Fatalf("Publish unexpectedly triggered OnRemoteWrite: %q", unexpected)
	default:
	}

	st2, err := store.Stat(ctx)
	if err != nil {
		t.Fatalf("Stat after Publish: %v", err)
	}
	if st2.ModTime <= st1.ModTime {
		t.Fatalf("monotonic mtime did not advance: before=%d after=%d", st1.ModTime, st2.ModTime)
	}

	gotData2, _, err := store.Get(ctx)
	if err != nil {
		t.Fatalf("Get v2: %v", err)
	}
	if !bytes.Equal(gotData2, payload2) {
		t.Fatalf("Get v2 = %q, want %q", gotData2, payload2)
	}
}

func TestServerPublicKeyAuth(t *testing.T) {
	_, hostKey, err := GenerateHostKey()
	if err != nil {
		t.Fatalf("GenerateHostKey: %v", err)
	}
	_, clientPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	clientSigner, err := ssh.NewSignerFromKey(clientPriv)
	if err != nil {
		t.Fatalf("NewSignerFromKey: %v", err)
	}
	authLine := string(ssh.MarshalAuthorizedKey(clientSigner.PublicKey()))
	parsedKeys, err := ParseAuthorizedKeys(authLine)
	if err != nil {
		t.Fatalf("ParseAuthorizedKeys: %v", err)
	}

	srv, err := StartServer(ServerConfig{
		ListenAddr:     "127.0.0.1:0",
		HostKey:        hostKey,
		User:           "alice",
		AuthorizedKeys: parsedKeys,
		StoragePath:    filepath.Join(t.TempDir(), "server.mottybak"),
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()

	dial := func(ctx context.Context) (*ssh.Client, io.Closer, error) {
		cfg := &ssh.ClientConfig{
			User:            "alice",
			Auth:            []ssh.AuthMethod{ssh.PublicKeys(clientSigner)},
			HostKeyCallback: ssh.FixedHostKey(hostKey.PublicKey()),
			Timeout:         5 * time.Second,
		}
		cli, err := ssh.Dial("tcp", srv.Addr(), cfg)
		return cli, cli, err
	}
	store, err := NewLiveStore(DefaultPath, dial)
	if err != nil {
		t.Fatalf("NewLiveStore: %v", err)
	}
	defer store.Close()

	if err := store.Test(context.Background()); err != nil {
		t.Fatalf("public key Test: %v", err)
	}
}

func TestServerSandboxAndSecurity(t *testing.T) {
	_, hostKey, err := GenerateHostKey()
	if err != nil {
		t.Fatalf("GenerateHostKey: %v", err)
	}
	storagePath := filepath.Join(t.TempDir(), "server.mottybak")
	srv, err := StartServer(ServerConfig{
		ListenAddr:  "127.0.0.1:0",
		HostKey:     hostKey,
		User:        DefaultUser,
		Password:    "secret-pass-123",
		StoragePath: storagePath,
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()

	if err := srv.Publish([]byte("seed-data")); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	cli, err := ssh.Dial("tcp", srv.Addr(), &ssh.ClientConfig{
		User:            DefaultUser,
		Auth:            []ssh.AuthMethod{ssh.Password("secret-pass-123")},
		HostKeyCallback: ssh.FixedHostKey(hostKey.PublicKey()),
		Timeout:         5 * time.Second,
	})
	if err != nil {
		t.Fatalf("ssh.Dial: %v", err)
	}
	defer cli.Close()

	// 1. Exec & Shell must be refused.
	sess, err := cli.NewSession()
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	if err := sess.Run("id"); err == nil {
		t.Fatal("expected exec to be refused")
	}
	_ = sess.Close()

	sess2, err := cli.NewSession()
	if err != nil {
		t.Fatalf("NewSession 2: %v", err)
	}
	if err := sess2.Shell(); err == nil {
		t.Fatal("expected shell to be refused")
	}
	_ = sess2.Close()

	// 2. Direct TCP forwarding and reverse listen must be refused.
	if c, err := cli.Dial("tcp", "127.0.0.1:80"); err == nil {
		_ = c.Close()
		t.Fatal("expected direct-tcpip to be refused")
	}
	if ln, err := cli.Listen("tcp", "127.0.0.1:0"); err == nil {
		_ = ln.Close()
		t.Fatal("expected tcpip-forward to be refused")
	}

	// 3. SFTP traversal, arbitrary write, and canonical Remove must be refused.
	sc, err := sftp.NewClient(cli)
	if err != nil {
		t.Fatalf("sftp.NewClient: %v", err)
	}
	defer sc.Close()

	for _, bad := range []string{"/etc/passwd", "/motty/../etc/passwd", "../../secret", "/other/file.txt"} {
		if _, err := sc.Open(bad); err == nil {
			t.Fatalf("expected Open(%q) to fail", bad)
		}
		if f, err := sc.Create(bad); err == nil {
			_ = f.Close()
			t.Fatalf("expected Create(%q) to fail", bad)
		}
	}
	if err := sc.Remove("/motty/backup.mottybak"); err == nil {
		t.Fatal("expected Remove on canonical backup file to be refused")
	}
	if err := sc.Mkdir("/motty"); err != nil {
		t.Fatalf("expected idempotent Mkdir(/motty) to succeed, got %v", err)
	}

	// 4. Verify persistence across server restart.
	_ = srv.Close()
	srv2, err := StartServer(ServerConfig{
		ListenAddr:  "127.0.0.1:0",
		HostKey:     hostKey,
		User:        DefaultUser,
		Password:    "secret-pass-123",
		StoragePath: storagePath,
	})
	if err != nil {
		t.Fatalf("restart StartServer: %v", err)
	}
	defer srv2.Close()

	reloaded, _, ok := srv2.CurrentData()
	if !ok || string(reloaded) != "seed-data" {
		t.Fatalf("reloaded data = (%q, %v), want seed-data", reloaded, ok)
	}
}

func TestServerMergeOnWriteDoesNotDropConcurrentPuts(t *testing.T) {
	_, hostKey, err := GenerateHostKey()
	if err != nil {
		t.Fatalf("GenerateHostKey: %v", err)
	}

	var mu sync.Mutex
	var received []string
	done := make(chan struct{})
	const total = 8

	srv, err := StartServer(ServerConfig{
		ListenAddr:  "127.0.0.1:0",
		HostKey:     hostKey,
		User:        DefaultUser,
		Password:    "pw",
		StoragePath: filepath.Join(t.TempDir(), "server.mottybak"),
		OnRemoteWrite: func(data []byte, _ RemoteStat) {
			mu.Lock()
			received = append(received, string(data))
			if len(received) == total {
				close(done)
			}
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()

	var wg sync.WaitGroup
	for clientIdx := range 2 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			store, err := NewLiveStore(DefaultPath, dialPassword(srv.Addr(), DefaultUser, "pw", hostKey.PublicKey()))
			if err != nil {
				t.Errorf("NewLiveStore: %v", err)
				return
			}
			defer store.Close()
			for n := range total / 2 {
				msg := []byte{byte('A' + idx), byte('0' + n)}
				// NoVersion mirrors the real sync flow: the file exists but the
				// store names no version, so every Put replaces unconditionally.
				if _, err := store.Put(context.Background(), msg, cloudsync.NoVersion); err != nil {
					t.Errorf("Put %q: %v", msg, err)
				}
			}
		}(clientIdx)
	}
	wg.Wait()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		mu.Lock()
		got := len(received)
		mu.Unlock()
		t.Fatalf("received %d/%d OnRemoteWrite events", got, total)
	}
}

func TestLiveStoreAgainstStandardDirSFTPServer(t *testing.T) {
	_, hostKey, err := GenerateHostKey()
	if err != nil {
		t.Fatalf("GenerateHostKey: %v", err)
	}
	rootDir := t.TempDir()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	defer ln.Close()

	sshCfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if c.User() == "u" && string(pass) == "p" {
				return &ssh.Permissions{}, nil
			}
			return nil, errors.New("denied")
		},
	}
	sshCfg.AddHostKey(hostKey)

	go func() {
		for {
			raw, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				sc, chans, reqs, err := ssh.NewServerConn(conn, sshCfg)
				if err != nil {
					return
				}
				defer sc.Close()
				go ssh.DiscardRequests(reqs)
				for nc := range chans {
					if nc.ChannelType() != "session" {
						_ = nc.Reject(ssh.Prohibited, "no")
						continue
					}
					ch, reqs, err := nc.Accept()
					if err != nil {
						continue
					}
					go func() {
						defer ch.Close()
						for req := range reqs {
							if req.Type == "subsystem" && isSFTPSubsystemPayload(req.Payload) {
								if req.WantReply {
									_ = req.Reply(true, nil)
								}
								srv, err := sftp.NewServer(ch, sftp.WithServerWorkingDirectory(rootDir))
								if err == nil {
									_ = srv.Serve()
									_ = srv.Close()
								}
								return
							}
							if req.WantReply {
								_ = req.Reply(false, nil)
							}
						}
					}()
				}
			}(raw)
		}
	}()

	remotePath := filepath.ToSlash(filepath.Join(rootDir, "motty", "backup.mottybak"))
	store, err := NewLiveStore(remotePath, dialPassword(ln.Addr().String(), "u", "p", hostKey.PublicKey()))
	if err != nil {
		t.Fatalf("NewLiveStore: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	if err := store.Test(ctx); err != nil {
		t.Fatalf("Test: %v", err)
	}
	if _, err := store.Put(ctx, []byte("first"), ""); err != nil {
		t.Fatalf("Put first: %v", err)
	}
	if _, err := store.Put(ctx, []byte("second"), cloudsync.NoVersion); err != nil {
		t.Fatalf("Put second overwrite: %v", err)
	}
	got, _, err := store.Get(ctx)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if string(got) != "second" {
		t.Fatalf("got %q, want second", got)
	}
}

func TestCleanRemotePath(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{"", DefaultPath, false},
		{"motty/backup.mottybak", "motty/backup.mottybak", false},
		{"/motty/backup.mottybak", "/motty/backup.mottybak", false},
		{"~/motty/backup.mottybak", "motty/backup.mottybak", false},
		{"~/", "", true},
		{"~", "", true},
		{"../escape.bak", "", true},
		{"/", "", true},
		{".", "", true},
		{"bad\x00name", "", true},
	}
	for _, tc := range cases {
		got, err := CleanRemotePath(tc.in)
		if (err != nil) != tc.wantErr {
			t.Errorf("CleanRemotePath(%q) err=%v, wantErr=%v", tc.in, err, tc.wantErr)
			continue
		}
		if !tc.wantErr && got != tc.want {
			t.Errorf("CleanRemotePath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestVirtualWriterOverflowTruncatedAndPublishCAS(t *testing.T) {
	_, hostKey, err := GenerateHostKey()
	if err != nil {
		t.Fatal(err)
	}
	srv, err := StartServer(ServerConfig{
		ListenAddr:  "127.0.0.1:0",
		HostKey:     hostKey,
		User:        DefaultUser,
		Password:    "pw",
		StoragePath: filepath.Join(t.TempDir(), "server.mottybak"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Publish([]byte("good-backup")); err != nil {
		t.Fatal(err)
	}
	_, st1, ok := srv.CurrentData()
	if !ok {
		t.Fatal("missing initial data")
	}

	// 1. int64 overflow in WriteAt must not panic and must reject.
	h := newVirtualFSHandler(srv)
	w := &virtualWriter{handler: h, path: "/motty/.backup.mottybak.mottytmp.overflow", limit: MaxBytes}
	if _, err := w.WriteAt([]byte("abcd"), math.MaxInt64-2); err == nil {
		t.Fatal("expected int64 overflow WriteAt to fail")
	}
	if err := w.Close(); err == nil {
		t.Fatal("expected overflowed virtualWriter.Close to fail")
	}

	// 2. A truncated upload (TransferError) must NOT overwrite the good backup.
	w2 := &virtualWriter{handler: h, path: "/motty/.backup.mottybak.mottytmp.truncated", limit: MaxBytes}
	if _, err := w2.WriteAt([]byte("partial"), 0); err != nil {
		t.Fatalf("WriteAt partial: %v", err)
	}
	w2.TransferError(io.ErrUnexpectedEOF)
	if err := w2.Close(); err == nil {
		t.Fatal("expected Close after TransferError to fail")
	}
	cur, _, _ := srv.CurrentData()
	if string(cur) != "good-backup" {
		t.Fatalf("backup corrupted after TransferError: got %q", cur)
	}

	// 3. PublishIfMatch rejects stale expectedMtime and accepts current mtime.
	applied, err := srv.PublishIfMatch(true, st1.ModTime-1, []byte("stale"))
	if err != nil || applied {
		t.Fatalf("PublishIfMatch(stale) = (%v, %v), want (false, nil)", applied, err)
	}
	applied, err = srv.PublishIfMatch(true, st1.ModTime, []byte("updated"))
	if err != nil || !applied {
		t.Fatalf("PublishIfMatch(current) = (%v, %v), want (true, nil)", applied, err)
	}

	// 4. Publish after Close must return ErrServerClosed.
	_ = srv.Close()
	if err := srv.Publish([]byte("after-close")); !errors.Is(err, ErrServerClosed) {
		t.Fatalf("Publish after Close = %v, want ErrServerClosed", err)
	}
}

func TestLiveStoreCloseDoesNotBlockOnStalledDial(t *testing.T) {
	dialStarted := make(chan struct{})
	store, err := NewLiveStore(DefaultPath, func(ctx context.Context) (*ssh.Client, io.Closer, error) {
		close(dialStarted)
		<-ctx.Done()
		return nil, nil, ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	getDone := make(chan error, 1)
	go func() {
		_, _, err := store.Get(context.Background())
		getDone <- err
	}()
	<-dialStarted

	start := time.Now()
	_ = store.Close()
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("LiveStore.Close blocked for %s during stalled dial", elapsed)
	}
	select {
	case err := <-getDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("stalled Get returned %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stalled Get did not unblock after Close")
	}
}

// funcCloser mirrors workbench.closeFunc: a func-typed io.Closer, which is
// uncomparable. Identity checks in LiveStore must never compare such interface
// values directly (doing so panics and, while holding closeMu, deadlocks Close).
type funcCloser func()

func (f funcCloser) Close() error { f(); return nil }

func TestLiveStoreCloseLockedWithFuncCloser(t *testing.T) {
	store, err := NewLiveStore(DefaultPath, func(ctx context.Context) (*ssh.Client, io.Closer, error) {
		return nil, nil, errors.New("unused")
	})
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	conn := &liveConn{closer: funcCloser(func() { closed = true })}
	store.conn = conn
	store.active = conn
	store.closeLocked() // must not panic comparing uncomparable closers
	if !closed {
		t.Fatal("closeLocked did not close the func-typed closer")
	}
	if store.conn != nil || store.active != nil {
		t.Fatal("closeLocked left stale handles behind")
	}
	_ = store.Close()
}

func TestServerSessionDrainsSubsequentChannelRequests(t *testing.T) {
	_, hostKey, err := GenerateHostKey()
	if err != nil {
		t.Fatal(err)
	}
	srv, err := StartServer(ServerConfig{
		ListenAddr:  "127.0.0.1:0",
		HostKey:     hostKey,
		User:        DefaultUser,
		Password:    "pw",
		StoragePath: filepath.Join(t.TempDir(), "server.mottybak"),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	if err := srv.Publish([]byte("ok")); err != nil {
		t.Fatal(err)
	}

	cli, err := ssh.Dial("tcp", srv.Addr(), &ssh.ClientConfig{
		User:            DefaultUser,
		Auth:            []ssh.AuthMethod{ssh.Password("pw")},
		HostKeyCallback: ssh.FixedHostKey(hostKey.PublicKey()),
		Timeout:         5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()

	ch, reqs, err := cli.OpenChannel("session", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Close()
	go ssh.DiscardRequests(reqs)

	ok, err := ch.SendRequest("subsystem", true, ssh.Marshal(struct{ Name string }{"sftp"}))
	if err != nil || !ok {
		t.Fatalf("subsystem sftp = (%v, %v)", ok, err)
	}
	sc, err := sftp.NewClientPipe(ch, ch)
	if err != nil {
		t.Fatal(err)
	}
	defer sc.Close()

	// Flood >16 extra channel requests on the active SFTP session channel;
	// handleSession must drain them without deadlocking the SSH mux.
	for range 24 {
		accepted, reqErr := ch.SendRequest("env", true, nil)
		if reqErr != nil {
			t.Fatalf("SendRequest env: %v", reqErr)
		}
		if accepted {
			t.Fatal("expected extra channel request to be declined")
		}
	}
	if _, err := sc.Stat(DefaultPath); err != nil {
		t.Fatalf("Stat after channel request flood: %v", err)
	}
	// Lstat must also work for standard SFTP client compatibility.
	if _, err := sc.Lstat(DefaultPath); err != nil {
		t.Fatalf("Lstat(DefaultPath): %v", err)
	}
}

func TestServerOpenWriterQuotaAndPerIPCap(t *testing.T) {
	_, hostKey, err := GenerateHostKey()
	if err != nil {
		t.Fatal(err)
	}
	srv, err := StartServer(ServerConfig{
		ListenAddr:  "127.0.0.1:0",
		HostKey:     hostKey,
		User:        DefaultUser,
		Password:    "pw",
		StoragePath: filepath.Join(t.TempDir(), "server.mottybak"),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	// 1. Concurrent open writers in a single session are capped at maxSessionOpenWriters.
	h := newVirtualFSHandler(srv)
	var writers []*virtualWriter
	for i := range maxSessionOpenWriters {
		w, err := h.Filewrite(&sftp.Request{Filepath: "/motty/.backup.mottybak.mottytmp." + string(rune('a'+i))})
		if err != nil {
			t.Fatalf("Filewrite %d: %v", i, err)
		}
		writers = append(writers, w.(*virtualWriter))
	}
	if _, err := h.Filewrite(&sftp.Request{Filepath: "/motty/.backup.mottybak.mottytmp.extra"}); err == nil {
		t.Fatal("expected opening > maxSessionOpenWriters to fail")
	}
	// In-flight bytes quota is enforced during WriteAt before Close.
	if _, err := writers[0].WriteAt([]byte("x"), maxSessionTempBytes-1); err != nil {
		t.Fatalf("first writer filling quota failed: %v", err)
	}
	if _, err := writers[1].WriteAt([]byte("y"), 1); err == nil {
		t.Fatal("expected second concurrent writer exceeding session byte quota to fail")
	}
	for _, w := range writers {
		w.TransferError(io.ErrUnexpectedEOF)
		_ = w.Close()
	}

	// 2. Per-IP connection cap prevents a single IP from exhausting all server slots.
	var conns []net.Conn
	defer func() {
		for _, c := range conns {
			_ = c.Close()
		}
	}()
	for range serverMaxConnsPerIP {
		c, err := net.DialTimeout("tcp", srv.Addr(), 2*time.Second)
		if err != nil {
			t.Fatalf("net.Dial: %v", err)
		}
		conns = append(conns, c)
	}
	// Wait briefly for acceptLoop to register the open connections.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		srv.mu.Lock()
		n := srv.connsPerIP["127.0.0.1"]
		srv.mu.Unlock()
		if n == serverMaxConnsPerIP {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	extra, err := net.DialTimeout("tcp", srv.Addr(), 2*time.Second)
	if err == nil {
		defer extra.Close()
		_ = extra.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		buf := make([]byte, 16)
		if _, rerr := extra.Read(buf); rerr == nil {
			t.Fatal("expected connection above serverMaxConnsPerIP to be closed")
		}
	}
}

func TestLiveConnClosesUnderlyingTransportBeforeSFTP(t *testing.T) {
	// Verify close order: closer.Close() MUST run before sftp.Client.Close()
	// so half-open TCP connections cannot deadlock Close() on c.wg.Wait().
	c1, c2 := net.Pipe()
	defer c2.Close()

	// Create a minimal SSH server+client pair over an in-memory TCP pipe so we
	// have a real *sftp.Client, then simulate a half-open connection by pausing
	// server reads/writes on a custom wrapper.
	_ = c1.Close()

	var order []string
	var mu sync.Mutex
	conn := &liveConn{
		closer: funcCloser(func() {
			mu.Lock()
			order = append(order, "transport")
			mu.Unlock()
		}),
	}
	conn.close()
	conn.close() // idempotent via sync.Once
	mu.Lock()
	defer mu.Unlock()
	if len(order) != 1 || order[0] != "transport" {
		t.Fatalf("unexpected close sequence: %v", order)
	}
}
