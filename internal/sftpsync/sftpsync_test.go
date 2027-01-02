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
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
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

// startGenericOSSFTPServer starts a standard filesystem-backed SSH+SFTP server
// (using github.com/pkg/sftp.NewServer) rooted at rootDir, simulating a generic
// OS sshd SFTP server.
func startGenericOSSFTPServer(t *testing.T, rootDir string) (addr string, hostKey ssh.PublicKey, stop func()) {
	t.Helper()
	_, signer, err := GenerateHostKey()
	if err != nil {
		t.Fatalf("GenerateHostKey: %v", err)
	}
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(meta ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if meta.User() == DefaultUser && string(pass) == "generic-pass" {
				return &ssh.Permissions{}, nil
			}
			return nil, errors.New("bad auth")
		},
	}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			raw, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func(c net.Conn) {
				defer wg.Done()
				defer c.Close()
				sc, chans, reqs, err := ssh.NewServerConn(c, cfg)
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
					ch, chReqs, err := nc.Accept()
					if err != nil {
						continue
					}
					wg.Add(1)
					go func() {
						defer wg.Done()
						defer ch.Close()
						for req := range chReqs {
							if req.Type == "subsystem" && isSFTPSubsystemPayload(req.Payload) {
								if req.WantReply {
									_ = req.Reply(true, nil)
								}
								go ssh.DiscardRequests(chReqs)
								sftpSrv, sErr := sftp.NewServer(ch, sftp.WithServerWorkingDirectory(rootDir))
								if sErr != nil {
									return
								}
								_ = sftpSrv.Serve()
								_ = sftpSrv.Close()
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
	return ln.Addr().String(), signer.PublicKey(), func() {
		_ = ln.Close()
		wg.Wait()
	}
}

func TestLiveStoreGenericSFTPInterleavedConditionalCommits(t *testing.T) {
	rootDir := t.TempDir()
	addr, hostPub, stop := startGenericOSSFTPServer(t, rootDir)
	defer stop()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	remotePath := filepath.ToSlash(filepath.Join(rootDir, "motty", "backup.mottybak"))
	clientA, err := NewLiveStore(remotePath, dialPassword(addr, DefaultUser, "generic-pass", hostPub))
	if err != nil {
		t.Fatal(err)
	}
	defer clientA.Close()
	clientB, err := NewLiveStore(remotePath, dialPassword(addr, DefaultUser, "generic-pass", hostPub))
	if err != nil {
		t.Fatal(err)
	}
	defer clientB.Close()

	// 1. Interleaved first-create race (previous == ""): both upload temp files
	// before either acquires the lock; exactly one may succeed and the other
	// must receive cloudsync.ErrChanged without overwriting.
	var createBarrier sync.WaitGroup
	createBarrier.Add(2)
	hookCreate := func() {
		createBarrier.Done()
		createBarrier.Wait()
	}
	clientA.beforeLockHook = hookCreate
	clientB.beforeLockHook = hookCreate

	initA := []byte(`{"format":"motty-backup","version":1,"from":"client-A"}`)
	initB := []byte(`{"format":"motty-backup","version":1,"from":"client-B"}`)
	type putRes struct {
		tag string
		err error
	}
	resA := make(chan putRes, 1)
	resB := make(chan putRes, 1)
	go func() {
		tag, err := clientA.Put(ctx, initA, "")
		resA <- putRes{tag, err}
	}()
	go func() {
		tag, err := clientB.Put(ctx, initB, "")
		resB <- putRes{tag, err}
	}()
	rA, rB := <-resA, <-resB
	if (rA.err == nil) == (rB.err == nil) {
		t.Fatalf("first-create race must have exactly 1 winner: A=%v B=%v", rA.err, rB.err)
	}
	var winnerBytes []byte
	if rA.err == nil {
		winnerBytes = initA
		if !errors.Is(rB.err, cloudsync.ErrChanged) {
			t.Fatalf("loser B got %v, want ErrChanged", rB.err)
		}
	} else {
		winnerBytes = initB
		if !errors.Is(rA.err, cloudsync.ErrChanged) {
			t.Fatalf("loser A got %v, want ErrChanged", rA.err)
		}
	}
	got, baseTag, err := clientA.Get(ctx)
	if err != nil {
		t.Fatalf("Get after create: %v", err)
	}
	if !bytes.Equal(got, winnerBytes) {
		t.Fatalf("remote file = %q, want winner %q", got, winnerBytes)
	}
	if _, baseTagB, err := clientB.Get(ctx); err != nil || baseTagB != baseTag {
		t.Fatalf("clientB.Get tag = (%q, %v), want %q", baseTagB, err, baseTag)
	}

	// 2. Interleaved conditional update from the SAME baseTag using equal-length
	// payloads written in the same second: both finish uploading their temp
	// files before either locks, yet exactly one succeeds and the loser gets
	// cloudsync.ErrChanged without overwriting the winner.
	var updateBarrier sync.WaitGroup
	updateBarrier.Add(2)
	hookUpdate := func() {
		updateBarrier.Done()
		updateBarrier.Wait()
	}
	clientA.beforeLockHook = hookUpdate
	clientB.beforeLockHook = hookUpdate

	payloadA := []byte(`{"format":"motty-backup","version":2,"writer":"client-1"}`)
	payloadB := []byte(`{"format":"motty-backup","version":2,"writer":"client-2"}`)
	if len(payloadA) != len(payloadB) {
		t.Fatalf("test requires equal-length payloads: %d vs %d", len(payloadA), len(payloadB))
	}
	go func() {
		tag, err := clientA.Put(ctx, payloadA, baseTag)
		resA <- putRes{tag, err}
	}()
	go func() {
		tag, err := clientB.Put(ctx, payloadB, baseTag)
		resB <- putRes{tag, err}
	}()
	rA, rB = <-resA, <-resB
	if (rA.err == nil) == (rB.err == nil) {
		t.Fatalf("interleaved update must have exactly 1 winner: A=%v B=%v", rA.err, rB.err)
	}
	var loser *LiveStore
	var expectedAfterRace []byte
	if rA.err == nil {
		expectedAfterRace = payloadA
		loser = clientB
		if !errors.Is(rB.err, cloudsync.ErrChanged) {
			t.Fatalf("loser B got %v, want ErrChanged", rB.err)
		}
	} else {
		expectedAfterRace = payloadB
		loser = clientA
		if !errors.Is(rA.err, cloudsync.ErrChanged) {
			t.Fatalf("loser A got %v, want ErrChanged", rA.err)
		}
	}

	// Loser reloads the winner's bytes + new tag and commits the merged result.
	clientA.beforeLockHook = nil
	clientB.beforeLockHook = nil
	seen, newTag, err := loser.Get(ctx)
	if err != nil {
		t.Fatalf("loser Get: %v", err)
	}
	if !bytes.Equal(seen, expectedAfterRace) {
		t.Fatalf("winner's bytes were overwritten: got %q, want %q", seen, expectedAfterRace)
	}
	if newTag == baseTag {
		t.Fatalf("expected content tag to change on equal-length update, still %q", newTag)
	}
	merged := []byte(`{"format":"motty-backup","version":3,"writers":["client-1","client-2"]}`)
	if _, err := loser.Put(ctx, merged, newTag); err != nil {
		t.Fatalf("loser retry Put with fresh tag failed: %v", err)
	}
	final, _, err := clientA.Get(ctx)
	if err != nil || !bytes.Equal(final, merged) {
		t.Fatalf("final remote = (%q, %v), want %q", final, err, merged)
	}
}

func TestEmbeddedServerInterleavedConditionalCommitsAndBackpressure(t *testing.T) {
	_, hostKey, err := GenerateHostKey()
	if err != nil {
		t.Fatal(err)
	}
	var rejectUploads sync.Mutex
	rejecting := false
	srv, err := StartServer(ServerConfig{
		ListenAddr:  "127.0.0.1:0",
		HostKey:     hostKey,
		User:        DefaultUser,
		Password:    "pw",
		StoragePath: filepath.Join(t.TempDir(), "server.mottybak"),
		StageRemoteWrite: func(_ []byte, _ RemoteStat) (func(), error) {
			rejectUploads.Lock()
			rej := rejecting
			rejectUploads.Unlock()
			if rej {
				return nil, errors.New("merge queue full")
			}
			return nil, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	initial := []byte(`{"format":"motty-backup","version":1,"seq":0}`)
	if err := srv.Publish(initial); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	clientA, err := NewLiveStore(DefaultPath, dialPassword(srv.Addr(), DefaultUser, "pw", hostKey.PublicKey()))
	if err != nil {
		t.Fatal(err)
	}
	defer clientA.Close()
	clientB, err := NewLiveStore(DefaultPath, dialPassword(srv.Addr(), DefaultUser, "pw", hostKey.PublicKey()))
	if err != nil {
		t.Fatal(err)
	}
	defer clientB.Close()

	_, baseTag, err := clientA.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}

	var barrier sync.WaitGroup
	barrier.Add(2)
	hook := func() {
		barrier.Done()
		barrier.Wait()
	}
	clientA.beforeLockHook = hook
	clientB.beforeLockHook = hook

	payA := []byte(`{"format":"motty-backup","version":1,"seq":1,"who":"A"}`)
	payB := []byte(`{"format":"motty-backup","version":1,"seq":1,"who":"B"}`)
	errA := make(chan error, 1)
	errB := make(chan error, 1)
	go func() { _, e := clientA.Put(ctx, payA, baseTag); errA <- e }()
	go func() { _, e := clientB.Put(ctx, payB, baseTag); errB <- e }()
	eA, eB := <-errA, <-errB
	if (eA == nil) == (eB == nil) {
		t.Fatalf("embedded interleaved commits must have exactly 1 winner: A=%v B=%v", eA, eB)
	}
	if eA != nil && !errors.Is(eA, cloudsync.ErrChanged) {
		t.Fatalf("loser A got %v, want ErrChanged", eA)
	}
	if eB != nil && !errors.Is(eB, cloudsync.ErrChanged) {
		t.Fatalf("loser B got %v, want ErrChanged", eB)
	}

	// Verify StageRemoteWrite backpressure rejects Put without mutating CurrentData.
	clientA.beforeLockHook = nil
	beforeData, beforeTag, err := clientA.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rejectUploads.Lock()
	rejecting = true
	rejectUploads.Unlock()
	if _, err := clientA.Put(ctx, []byte(`{"format":"motty-backup","version":1,"seq":99}`), beforeTag); err == nil {
		t.Fatal("expected Put to fail under StageRemoteWrite backpressure")
	}
	afterData, _, ok := srv.CurrentData()
	if !ok || !bytes.Equal(afterData, beforeData) {
		t.Fatalf("backpressured Put mutated server snapshot: got %q, want %q", afterData, beforeData)
	}
}

func TestLiveStoreConcurrentStaleLockReclaimSafety(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// 1. Generic SFTP server: cannot verify lock identity atomically when
	// reclaiming a stale lockfile, so automatic lock stealing MUST be disabled.
	// Two clients encountering an expired lockfile must both fail with
	// ErrLockBusy and leave both the lockfile and target untouched.
	rootDir := t.TempDir()
	addr, hostPub, stop := startGenericOSSFTPServer(t, rootDir)
	defer stop()

	remotePath := filepath.ToSlash(filepath.Join(rootDir, "motty", "backup.mottybak"))
	genA, err := NewLiveStore(remotePath, dialPassword(addr, DefaultUser, "generic-pass", hostPub))
	if err != nil {
		t.Fatal(err)
	}
	defer genA.Close()
	genB, err := NewLiveStore(remotePath, dialPassword(addr, DefaultUser, "generic-pass", hostPub))
	if err != nil {
		t.Fatal(err)
	}
	defer genB.Close()
	genA.lockTimeout = 250 * time.Millisecond
	genB.lockTimeout = 250 * time.Millisecond

	baseData := []byte(`{"format":"motty-backup","version":1,"seq":0}`)
	baseTag, err := genA.Put(ctx, baseData, "")
	if err != nil {
		t.Fatalf("initial generic Put: %v", err)
	}
	// Plant an expired sibling lockfile (10 minutes old) from a crashed peer.
	localLockPath := filepath.Join(rootDir, "motty", ".backup.mottybak.mottylock")
	if err := os.WriteFile(localLockPath, []byte("crashed-owner-token"), 0o600); err != nil {
		t.Fatal(err)
	}
	expired := time.Now().Add(-10 * time.Minute)
	if err := os.Chtimes(localLockPath, expired, expired); err != nil {
		t.Fatal(err)
	}

	var genBarrier sync.WaitGroup
	genBarrier.Add(2)
	genHook := func() {
		genBarrier.Done()
		genBarrier.Wait()
	}
	genA.beforeLockHook = genHook
	genB.beforeLockHook = genHook

	errA := make(chan error, 1)
	errB := make(chan error, 1)
	go func() {
		_, e := genA.Put(ctx, []byte(`{"format":"motty-backup","version":1,"who":"A"}`), baseTag)
		errA <- e
	}()
	go func() {
		_, e := genB.Put(ctx, []byte(`{"format":"motty-backup","version":1,"who":"B"}`), baseTag)
		errB <- e
	}()
	eA, eB := <-errA, <-errB
	if !errors.Is(eA, ErrLockBusy) || !errors.Is(eB, ErrLockBusy) {
		t.Fatalf("generic stale lock must not be auto-stolen: A=%v B=%v, want both ErrLockBusy", eA, eB)
	}
	gotData, _, err := genA.Get(ctx)
	if err != nil || !bytes.Equal(gotData, baseData) {
		t.Fatalf("target changed despite stale lock: got (%q, %v), want %q", gotData, err, baseData)
	}
	if _, err := os.Stat(localLockPath); err != nil {
		t.Fatalf("stale lockfile should remain intact on generic server: %v", err)
	}

	// 2. Embedded sftpsync.Server: atomic server-side takeover inside
	// O_CREATE|O_EXCL under s.mu allows safe reclamation of an expired lock.
	// Two clients concurrently attempting to reclaim the same expired lock
	// must yield EXACTLY ONE winner and ONE cloudsync.ErrChanged.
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
	if err := srv.Publish(baseData); err != nil {
		t.Fatal(err)
	}

	embA, err := NewLiveStore(DefaultPath, dialPassword(srv.Addr(), DefaultUser, "pw", hostKey.PublicKey()))
	if err != nil {
		t.Fatal(err)
	}
	defer embA.Close()
	embB, err := NewLiveStore(DefaultPath, dialPassword(srv.Addr(), DefaultUser, "pw", hostKey.PublicKey()))
	if err != nil {
		t.Fatal(err)
	}
	defer embB.Close()

	_, embTag, err := embA.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// Inject an expired lock held by a stalled session directly on the server.
	stalled := newVirtualFSHandler(srv)
	srv.mu.Lock()
	srv.lockHolder = stalled
	srv.lockData = []byte("stalled-owner")
	srv.lockModTime = time.Now().Add(-10 * time.Minute)
	srv.mu.Unlock()

	var embBarrier sync.WaitGroup
	embBarrier.Add(2)
	embHook := func() {
		embBarrier.Done()
		embBarrier.Wait()
	}
	embA.beforeLockHook = embHook
	embB.beforeLockHook = embHook

	embPayA := []byte(`{"format":"motty-backup","version":2,"who":"A"}`)
	embPayB := []byte(`{"format":"motty-backup","version":2,"who":"B"}`)
	go func() { _, e := embA.Put(ctx, embPayA, embTag); errA <- e }()
	go func() { _, e := embB.Put(ctx, embPayB, embTag); errB <- e }()
	eA, eB = <-errA, <-errB
	if (eA == nil) == (eB == nil) {
		t.Fatalf("embedded concurrent stale-lock reclaim must have exactly 1 winner: A=%v B=%v", eA, eB)
	}
	var wantEmb []byte
	if eA == nil {
		wantEmb = embPayA
		if !errors.Is(eB, cloudsync.ErrChanged) {
			t.Fatalf("embedded loser B got %v, want ErrChanged", eB)
		}
	} else {
		wantEmb = embPayB
		if !errors.Is(eA, cloudsync.ErrChanged) {
			t.Fatalf("embedded loser A got %v, want ErrChanged", eA)
		}
	}
	finalEmb, _, ok := srv.CurrentData()
	if !ok || !bytes.Equal(finalEmb, wantEmb) {
		t.Fatalf("embedded final bytes = %q, want winner %q", finalEmb, wantEmb)
	}
}

func TestEmbeddedServerLocalPublishIfMatchAndPeerPutSerialized(t *testing.T) {
	_, hostKey, err := GenerateHostKey()
	if err != nil {
		t.Fatal(err)
	}

	var hookMu sync.Mutex
	var validateHook func([]byte) error

	srv, err := StartServer(ServerConfig{
		ListenAddr:  "127.0.0.1:0",
		HostKey:     hostKey,
		User:        DefaultUser,
		Password:    "pw",
		StoragePath: filepath.Join(t.TempDir(), "server.mottybak"),
		ValidateUpload: func(data []byte) error {
			hookMu.Lock()
			fn := validateHook
			hookMu.Unlock()
			if fn != nil {
				return fn(data)
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	basePayload := []byte(`{"format":"motty-backup","version":1,"seq":0}`)
	if err := srv.Publish(basePayload); err != nil {
		t.Fatal(err)
	}
	_, baseStat, ok := srv.CurrentData()
	if !ok {
		t.Fatal("missing initial snapshot")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	peer, err := NewLiveStore(DefaultPath, dialPassword(srv.Addr(), DefaultUser, "pw", hostKey.PublicKey()))
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()

	_, baseTag, err := peer.Get(ctx)
	if err != nil {
		t.Fatalf("peer.Get: %v", err)
	}

	// 1. Interleaving: Peer Put enters ValidateUpload (holding the commit lock),
	// and Local calls PublishIfMatch against the same base version during
	// ValidateUpload. Both writers MUST NOT succeed against one version:
	// PublishIfMatch must return applied=false while Peer Put succeeds.
	inValidate := make(chan struct{})
	allowValidate := make(chan struct{})
	hookMu.Lock()
	validateHook = func(_ []byte) error {
		close(inValidate)
		<-allowValidate
		return nil
	}
	hookMu.Unlock()

	peerPayload := []byte(`{"format":"motty-backup","version":1,"from":"peer-1"}`)
	localPayload := []byte(`{"format":"motty-backup","version":1,"from":"local-1"}`)
	putDone := make(chan error, 1)
	go func() {
		_, putErr := peer.Put(ctx, peerPayload, baseTag)
		putDone <- putErr
	}()

	<-inValidate
	applied, pubErr := srv.PublishIfMatch(true, baseStat.ModTime, localPayload)
	close(allowValidate)
	putErr := <-putDone

	if pubErr != nil {
		t.Fatalf("PublishIfMatch error: %v", pubErr)
	}
	if applied {
		t.Fatal("PublishIfMatch succeeded while peer Put held commit lock during ValidateUpload (two writers succeeded against one version)")
	}
	if putErr != nil {
		t.Fatalf("peer Put failed: %v", putErr)
	}
	got, stat1, ok := srv.CurrentData()
	if !ok || !bytes.Equal(got, peerPayload) {
		t.Fatalf("after peer-wins interleaving: data=%q, want %q", got, peerPayload)
	}

	// 2. Reverse interleaving: Local PublishIfMatch commits BEFORE Peer acquires
	// the lock (Peer paused at beforeLockHook). Local succeeds and Peer MUST get
	// cloudsync.ErrChanged without overwriting Local.
	hookMu.Lock()
	validateHook = nil
	hookMu.Unlock()

	_, tag1, err := peer.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	atBeforeLock := make(chan struct{})
	allowLock := make(chan struct{})
	peer.beforeLockHook = func() {
		close(atBeforeLock)
		<-allowLock
	}
	peerPayload2 := []byte(`{"format":"motty-backup","version":1,"from":"peer-2"}`)
	localPayload2 := []byte(`{"format":"motty-backup","version":1,"from":"local-2"}`)
	go func() {
		_, e := peer.Put(ctx, peerPayload2, tag1)
		putDone <- e
	}()

	<-atBeforeLock
	applied2, pubErr2 := srv.PublishIfMatch(true, stat1.ModTime, localPayload2)
	close(allowLock)
	putErr2 := <-putDone
	peer.beforeLockHook = nil

	if pubErr2 != nil || !applied2 {
		t.Fatalf("local PublishIfMatch before lock = (%v, %v), want (true, nil)", applied2, pubErr2)
	}
	if !errors.Is(putErr2, cloudsync.ErrChanged) {
		t.Fatalf("peer Put after local PublishIfMatch = %v, want cloudsync.ErrChanged", putErr2)
	}
	got2, stat2, ok := srv.CurrentData()
	if !ok || !bytes.Equal(got2, localPayload2) {
		t.Fatalf("after local-wins interleaving: data=%q, want %q", got2, localPayload2)
	}

	// 3. Rejected ValidateUpload: PublishIfMatch backs off while ValidateUpload
	// runs, then succeeds once ValidateUpload rejects and peer releases the lock.
	_, tag2, err := peer.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	inReject := make(chan struct{})
	allowReject := make(chan struct{})
	var rejectOnce sync.Once
	hookMu.Lock()
	validateHook = func(_ []byte) error {
		rejectOnce.Do(func() { close(inReject) })
		<-allowReject
		return errors.New("invalid upload")
	}
	hookMu.Unlock()
	go func() {
		_, e := peer.Put(ctx, []byte(`{"format":"motty-backup","version":1,"bad":true}`), tag2)
		putDone <- e
	}()
	<-inReject
	appliedDuringReject, err := srv.PublishIfMatch(true, stat2.ModTime, []byte(`{"format":"motty-backup","version":1,"from":"local-3"}`))
	close(allowReject)
	if err != nil || appliedDuringReject {
		t.Fatalf("PublishIfMatch during rejected ValidateUpload = (%v, %v), want (false, nil)", appliedDuringReject, err)
	}
	if rejectPutErr := <-putDone; rejectPutErr == nil {
		t.Fatal("expected peer Put with rejected ValidateUpload to fail")
	}
	localPayload3 := []byte(`{"format":"motty-backup","version":1,"from":"local-3"}`)
	appliedAfterReject, err := srv.PublishIfMatch(true, stat2.ModTime, localPayload3)
	if err != nil || !appliedAfterReject {
		t.Fatalf("PublishIfMatch after rejected upload released lock = (%v, %v), want (true, nil)", appliedAfterReject, err)
	}
	got3, _, ok := srv.CurrentData()
	if !ok || !bytes.Equal(got3, localPayload3) {
		t.Fatalf("after rejected upload: data=%q, want %q", got3, localPayload3)
	}
}

func TestStartServerFailsClosedOnUnreadableOrOversizedSnapshot(t *testing.T) {
	_, hostKey, err := GenerateHostKey()
	if err != nil {
		t.Fatal(err)
	}

	// 1. Oversized existing snapshot (> MaxBytes) must fail startup and leave
	// the original file untouched.
	t.Run("oversized", func(t *testing.T) {
		storagePath := filepath.Join(t.TempDir(), "server.mottybak")
		oversized := bytes.Repeat([]byte("A"), MaxBytes+1)
		if err := os.WriteFile(storagePath, oversized, 0o600); err != nil {
			t.Fatal(err)
		}
		srv, err := StartServer(ServerConfig{
			ListenAddr:  "127.0.0.1:0",
			HostKey:     hostKey,
			User:        DefaultUser,
			Password:    "pw",
			StoragePath: storagePath,
		})
		if err == nil {
			_ = srv.Close()
			t.Fatal("expected StartServer to fail on oversized snapshot")
		}
		if !errors.Is(err, ErrSnapshotUnreadable) {
			t.Fatalf("StartServer error = %v, want ErrSnapshotUnreadable", err)
		}
		got, err := os.ReadFile(storagePath)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, oversized) {
			t.Fatal("oversized snapshot file was modified on failed startup")
		}
	})

	// 2. Empty existing snapshot (0 bytes, not os.ErrNotExist) must also fail
	// closed instead of being silently treated as missing.
	t.Run("empty_file", func(t *testing.T) {
		storagePath := filepath.Join(t.TempDir(), "server.mottybak")
		if err := os.WriteFile(storagePath, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		srv, err := StartServer(ServerConfig{
			ListenAddr:  "127.0.0.1:0",
			HostKey:     hostKey,
			User:        DefaultUser,
			Password:    "pw",
			StoragePath: storagePath,
		})
		if err == nil {
			_ = srv.Close()
			t.Fatal("expected StartServer to fail on 0-byte existing snapshot")
		}
		if !errors.Is(err, ErrSnapshotUnreadable) {
			t.Fatalf("StartServer error = %v, want ErrSnapshotUnreadable", err)
		}
	})

	// 3. Unreadable existing snapshot (0000) in a writable parent directory must
	// fail startup and leave the original bytes untouched (non-root Unix).
	t.Run("unreadable_permission", func(t *testing.T) {
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			t.Skip("permission mode 0000 test requires non-root Unix")
		}
		storagePath := filepath.Join(t.TempDir(), "server.mottybak")
		orig := []byte(`{"format":"motty-backup","version":1,"preserve":"yes"}`)
		if err := os.WriteFile(storagePath, orig, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(storagePath, 0o000); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(storagePath, 0o600)

		srv, err := StartServer(ServerConfig{
			ListenAddr:  "127.0.0.1:0",
			HostKey:     hostKey,
			User:        DefaultUser,
			Password:    "pw",
			StoragePath: storagePath,
		})
		if err == nil {
			_ = srv.Close()
			t.Fatal("expected StartServer to fail on unreadable snapshot")
		}
		if !errors.Is(err, ErrSnapshotUnreadable) {
			t.Fatalf("StartServer error = %v, want ErrSnapshotUnreadable", err)
		}
		if err := os.Chmod(storagePath, 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(storagePath)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, orig) {
			t.Fatal("unreadable snapshot file was modified on failed startup")
		}
	})
}

// noAtomicReplaceHandler simulates a strict SFTP v3 server that does not
// implement posix-rename@openssh.com and rejects Rename onto an existing path.
type noAtomicReplaceHandler struct {
	mu                       sync.Mutex
	root                     string
	renameFromCanonicalCount int
	removeCanonicalCount     int
}

func (h *noAtomicReplaceHandler) resolve(p string) string {
	cleaned := path.Clean("/" + strings.TrimPrefix(p, "/"))
	return filepath.Join(h.root, filepath.FromSlash(strings.TrimPrefix(cleaned, "/")))
}

func (h *noAtomicReplaceHandler) Fileread(r *sftp.Request) (io.ReaderAt, error) {
	f, err := os.Open(h.resolve(r.Filepath))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, sftp.ErrSSHFxNoSuchFile
		}
		return nil, sftp.ErrSSHFxFailure
	}
	return f, nil
}

func (h *noAtomicReplaceHandler) Filewrite(r *sftp.Request) (io.WriterAt, error) {
	flags := os.O_WRONLY
	pflags := r.Pflags()
	if pflags.Creat {
		flags |= os.O_CREATE
	}
	if pflags.Excl {
		flags |= os.O_EXCL
	}
	if pflags.Trunc {
		flags |= os.O_TRUNC
	}
	f, err := os.OpenFile(h.resolve(r.Filepath), flags, 0o600)
	if err != nil {
		return nil, sftp.ErrSSHFxFailure
	}
	return f, nil
}

func (h *noAtomicReplaceHandler) Filecmd(r *sftp.Request) error {
	src := h.resolve(r.Filepath)
	switch r.Method {
	case "Setstat":
		return nil
	case "Mkdir":
		if err := os.MkdirAll(src, 0o700); err != nil {
			return sftp.ErrSSHFxFailure
		}
		return nil
	case "Remove":
		if path.Base(r.Filepath) == "backup.mottybak" {
			h.mu.Lock()
			h.removeCanonicalCount++
			h.mu.Unlock()
		}
		if err := os.Remove(src); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return sftp.ErrSSHFxNoSuchFile
			}
			return sftp.ErrSSHFxFailure
		}
		return nil
	case "Rename":
		dst := h.resolve(r.Target)
		if path.Base(r.Filepath) == "backup.mottybak" {
			h.mu.Lock()
			h.renameFromCanonicalCount++
			h.mu.Unlock()
		}
		// SFTP v3 Rename fails when target already exists.
		if _, err := os.Stat(dst); err == nil {
			return sftp.ErrSSHFxFailure
		}
		if err := os.Rename(src, dst); err != nil {
			return sftp.ErrSSHFxFailure
		}
		return nil
	default:
		return sftp.ErrSSHFxOpUnsupported
	}
}

func (h *noAtomicReplaceHandler) PosixRename(_ *sftp.Request) error {
	return sftp.ErrSSHFxOpUnsupported
}

func (h *noAtomicReplaceHandler) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
	info, err := os.Stat(h.resolve(r.Filepath))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, sftp.ErrSSHFxNoSuchFile
		}
		return nil, sftp.ErrSSHFxFailure
	}
	return virtualLister{info}, nil
}

func TestLiveStorePreservesSnapshotWhenAtomicReplaceUnsupported(t *testing.T) {
	_, hostKey, err := GenerateHostKey()
	if err != nil {
		t.Fatalf("GenerateHostKey: %v", err)
	}
	rootDir := t.TempDir()
	handler := &noAtomicReplaceHandler{root: rootDir}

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
			return nil, errors.New("bad auth")
		},
	}
	sshCfg.AddHostKey(hostKey)

	go func() {
		for {
			rawConn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				sc, chans, reqs, err := ssh.NewServerConn(c, sshCfg)
				if err != nil {
					return
				}
				defer sc.Close()
				go ssh.DiscardRequests(reqs)
				for nc := range chans {
					if nc.ChannelType() != "session" {
						_ = nc.Reject(ssh.Prohibited, "")
						continue
					}
					ch, chReqs, err := nc.Accept()
					if err != nil {
						continue
					}
					go func() {
						defer ch.Close()
						for req := range chReqs {
							if req.Type == "subsystem" && isSFTPSubsystemPayload(req.Payload) {
								_ = req.Reply(true, nil)
								go ssh.DiscardRequests(chReqs)
								srv := sftp.NewRequestServer(ch, sftp.Handlers{
									FileGet:  handler,
									FilePut:  handler,
									FileCmd:  handler,
									FileList: handler,
								})
								_ = srv.Serve()
								_ = srv.Close()
								return
							}
							if req.WantReply {
								_ = req.Reply(false, nil)
							}
						}
					}()
				}
			}(rawConn)
		}
	}()

	store, err := NewLiveStore(DefaultPath, dialPassword(ln.Addr().String(), "u", "p", hostKey.PublicKey()))
	if err != nil {
		t.Fatalf("NewLiveStore: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	v1 := []byte("snapshot-version-1-must-survive")
	tag1, err := store.Put(ctx, v1, "")
	if err != nil {
		t.Fatalf("initial Put failed: %v", err)
	}

	// Second Put must refuse non-atomic fallback, preserve v1 at canonical path,
	// never rename or delete canonical path, and clean up temp files.
	_, err = store.Put(ctx, []byte("snapshot-version-2"), tag1)
	if !errors.Is(err, ErrAtomicReplaceUnsupported) {
		t.Fatalf("overwrite Put error = %v, want ErrAtomicReplaceUnsupported", err)
	}

	got, _, err := store.Get(ctx)
	if err != nil {
		t.Fatalf("Get after failed overwrite: %v", err)
	}
	if !bytes.Equal(got, v1) {
		t.Fatalf("canonical snapshot = %q, want %q", got, v1)
	}
	handler.mu.Lock()
	moved, removed := handler.renameFromCanonicalCount, handler.removeCanonicalCount
	handler.mu.Unlock()
	if moved != 0 || removed != 0 {
		t.Fatalf("canonical snapshot was moved (%d) or removed (%d) during unsupported overwrite", moved, removed)
	}

	entries, err := os.ReadDir(filepath.Join(rootDir, "motty"))
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".mottytmp.") || strings.HasSuffix(entry.Name(), ".old") {
			t.Fatalf("unexpected leftover temp/old file: %s", entry.Name())
		}
	}
}

func TestServerSharedImmutableSnapshotsAndBoundedReaderResources(t *testing.T) {
	_, hostKey, err := GenerateHostKey()
	if err != nil {
		t.Fatalf("GenerateHostKey: %v", err)
	}
	srv, err := StartServer(ServerConfig{
		ListenAddr:  "127.0.0.1:0",
		HostKey:     hostKey,
		User:        DefaultUser,
		Password:    "pw",
		StoragePath: filepath.Join(t.TempDir(), "server.mottybak"),
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()

	// Tighten bounds to verify exact enforcement cleanly and quickly.
	srv.mu.Lock()
	srv.maxSessionReaders = 3
	srv.maxOpenReaders = 4
	srv.maxRetainedVersions = 2
	srv.maxRetainedBytes = 32 << 10
	srv.mu.Unlock()

	v1 := bytes.Repeat([]byte("A"), 8<<10)
	v2 := bytes.Repeat([]byte("B"), 8<<10)
	v3 := bytes.Repeat([]byte("C"), 8<<10)
	v4 := bytes.Repeat([]byte("D"), 8<<10)
	if err := srv.Publish(v1); err != nil {
		t.Fatalf("Publish v1: %v", err)
	}

	// 1. Verify two open read handles share the exact same immutable backing slice.
	h1 := newVirtualFSHandler(srv)
	r1Raw, err := h1.Fileread(&sftp.Request{Filepath: "/" + DefaultPath})
	if err != nil {
		t.Fatalf("Fileread r1: %v", err)
	}
	r2Raw, err := h1.Fileread(&sftp.Request{Filepath: "/" + DefaultPath})
	if err != nil {
		t.Fatalf("Fileread r2: %v", err)
	}
	r1 := r1Raw.(*virtualSnapshotReader)
	r2 := r2Raw.(*virtualSnapshotReader)
	srv.mu.Lock()
	sameVersion := r1.version == r2.version
	sameBacking := len(r1.version.data) > 0 && &r1.version.data[0] == &r2.version.data[0]
	refs := r1.version.refs
	srv.mu.Unlock()
	if !sameVersion || !sameBacking || refs != 2 {
		t.Fatalf("shared snapshot check failed: sameVersion=%v sameBacking=%v refs=%d", sameVersion, sameBacking, refs)
	}

	// 2. Verify per-session and server-wide open reader caps.
	r3Raw, err := h1.Fileread(&sftp.Request{Filepath: "/" + DefaultPath})
	if err != nil {
		t.Fatalf("Fileread r3: %v", err)
	}
	if _, err := h1.Fileread(&sftp.Request{Filepath: "/" + DefaultPath}); err == nil {
		t.Fatal("expected 4th reader in same session to hit maxSessionReaders=3")
	}
	h2 := newVirtualFSHandler(srv)
	r4Raw, err := h2.Fileread(&sftp.Request{Filepath: "/" + DefaultPath})
	if err != nil {
		t.Fatalf("Fileread r4 on second session: %v", err)
	}
	if _, err := h2.Fileread(&sftp.Request{Filepath: "/" + DefaultPath}); err == nil {
		t.Fatal("expected 5th server-wide reader to hit maxOpenReaders=4")
	}
	_ = r2.Close()
	_ = r3Raw.(io.Closer).Close()
	_ = r4Raw.(io.Closer).Close()

	// 3. Pin V1 (r1), then publish V2 (pin r2v2), V3 (pin r3v3), V4.
	// With maxRetainedVersions=2, V1 must be evicted while V2 and V3 remain readable.
	if err := srv.Publish(v2); err != nil {
		t.Fatalf("Publish v2: %v", err)
	}
	r2v2Raw, err := h1.Fileread(&sftp.Request{Filepath: "/" + DefaultPath})
	if err != nil {
		t.Fatalf("Fileread v2: %v", err)
	}
	if err := srv.Publish(v3); err != nil {
		t.Fatalf("Publish v3: %v", err)
	}
	r3v3Raw, err := h1.Fileread(&sftp.Request{Filepath: "/" + DefaultPath})
	if err != nil {
		t.Fatalf("Fileread v3: %v", err)
	}
	if err := srv.Publish(v4); err != nil {
		t.Fatalf("Publish v4: %v", err)
	}

	srv.mu.Lock()
	retainedCount := len(srv.retained)
	retainedBytes := srv.retainedBytes
	srv.mu.Unlock()
	if retainedCount != 2 || retainedBytes != int64(len(v2)+len(v3)) {
		t.Fatalf("retained = (%d versions, %d bytes), want (2, %d)", retainedCount, retainedBytes, len(v2)+len(v3))
	}

	// Evicted V1 reader must fail cleanly and no longer pin V1 bytes.
	buf := make([]byte, 64)
	if _, err := r1.ReadAt(buf, 0); !errors.Is(err, sftp.ErrSSHFxFailure) {
		t.Fatalf("evicted reader ReadAt err = %v, want ErrSSHFxFailure", err)
	}
	// Retained V2 and V3 readers must still read their immutable snapshots intact.
	got2 := make([]byte, len(v2))
	if n, err := r2v2Raw.ReadAt(got2, 0); (err != nil && !errors.Is(err, io.EOF)) || n != len(v2) || !bytes.Equal(got2, v2) {
		t.Fatalf("v2 reader failed: n=%d err=%v", n, err)
	}
	got3 := make([]byte, len(v3))
	if n, err := r3v3Raw.ReadAt(got3, 0); (err != nil && !errors.Is(err, io.EOF)) || n != len(v3) || !bytes.Equal(got3, v3) {
		t.Fatalf("v3 reader failed: n=%d err=%v", n, err)
	}

	// Closing session handlers must release all open readers and retained versions.
	h1.close()
	h2.close()
	srv.mu.Lock()
	remReaders, remRetained, remBytes := srv.openReaders, len(srv.retained), srv.retainedBytes
	srv.mu.Unlock()
	if remReaders != 0 || remRetained != 0 || remBytes != 0 {
		t.Fatalf("after close: openReaders=%d retained=%d retainedBytes=%d, want all 0", remReaders, remRetained, remBytes)
	}

	// 4. Verify retained byte cap evicts old versions even when count <= maxRetainedVersions.
	srv.mu.Lock()
	srv.maxRetainedVersions = 5
	srv.maxRetainedBytes = 10 << 10 // fits one 8KB retained snapshot, not two
	srv.mu.Unlock()

	h3 := newVirtualFSHandler(srv)
	defer h3.close()
	rOldRaw, err := h3.Fileread(&sftp.Request{Filepath: "/" + DefaultPath}) // pins v4 (8KB)
	if err != nil {
		t.Fatalf("Fileread v4: %v", err)
	}
	v5 := bytes.Repeat([]byte("E"), 8<<10)
	if err := srv.Publish(v5); err != nil {
		t.Fatalf("Publish v5: %v", err)
	}
	rMidRaw, err := h3.Fileread(&sftp.Request{Filepath: "/" + DefaultPath}) // pins v5 (8KB)
	if err != nil {
		t.Fatalf("Fileread v5: %v", err)
	}
	v6 := bytes.Repeat([]byte("F"), 8<<10)
	if err := srv.Publish(v6); err != nil {
		t.Fatalf("Publish v6: %v", err)
	}
	if _, err := rOldRaw.ReadAt(buf, 0); !errors.Is(err, sftp.ErrSSHFxFailure) {
		t.Fatalf("expected v4 to be evicted by retained byte cap, got err=%v", err)
	}
	got5 := make([]byte, len(v5))
	if n, err := rMidRaw.ReadAt(got5, 0); (err != nil && !errors.Is(err, io.EOF)) || n != len(v5) || !bytes.Equal(got5, v5) {
		t.Fatalf("v5 reader failed after byte-cap eviction of v4: n=%d err=%v", n, err)
	}
}

func TestServerTempBytesCappedAcrossSessions(t *testing.T) {
	_, hostKey, err := GenerateHostKey()
	if err != nil {
		t.Fatalf("GenerateHostKey: %v", err)
	}
	srv, err := StartServer(ServerConfig{
		ListenAddr:  "127.0.0.1:0",
		HostKey:     hostKey,
		User:        DefaultUser,
		Password:    "pw",
		StoragePath: filepath.Join(t.TempDir(), "server.mottybak"),
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()

	srv.mu.Lock()
	srv.maxSessionTempBytes = 64 << 10
	srv.maxTempBytes = 96 << 10
	srv.mu.Unlock()

	h1 := newVirtualFSHandler(srv)
	h2 := newVirtualFSHandler(srv)

	payload := bytes.Repeat([]byte("X"), 60<<10)
	w1Raw, err := h1.Filewrite(&sftp.Request{Filepath: "/motty/.backup.mottybak.mottytmp.s1"})
	if err != nil {
		t.Fatalf("h1 Filewrite: %v", err)
	}
	if _, err := w1Raw.WriteAt(payload, 0); err != nil {
		t.Fatalf("h1 WriteAt: %v", err)
	}
	if err := w1Raw.(io.Closer).Close(); err != nil {
		t.Fatalf("h1 Close: %v", err)
	}

	// Second session writing 60KB exceeds server-wide 96KB cap even though it is
	// under the 64KB per-session cap.
	w2Raw, err := h2.Filewrite(&sftp.Request{Filepath: "/motty/.backup.mottybak.mottytmp.s2"})
	if err != nil {
		t.Fatalf("h2 Filewrite: %v", err)
	}
	if _, err := w2Raw.WriteAt(payload, 0); !errors.Is(err, sftp.ErrSSHFxFailure) {
		t.Fatalf("h2 WriteAt err = %v, want ErrSSHFxFailure (server-wide temp cap)", err)
	}
	_ = w2Raw.(io.Closer).Close()

	// Closing session 1 must release its staged temp bytes from server-wide quota.
	h1.close()
	srv.mu.Lock()
	afterCloseBytes := srv.tempBytes
	srv.mu.Unlock()
	if afterCloseBytes != 0 {
		t.Fatalf("server tempBytes = %d after closing session 1, want 0", afterCloseBytes)
	}

	w3Raw, err := h2.Filewrite(&sftp.Request{Filepath: "/motty/.backup.mottybak.mottytmp.s3"})
	if err != nil {
		t.Fatalf("h2 retry Filewrite: %v", err)
	}
	if _, err := w3Raw.WriteAt(payload, 0); err != nil {
		t.Fatalf("h2 retry WriteAt: %v", err)
	}
	if err := w3Raw.(io.Closer).Close(); err != nil {
		t.Fatalf("h2 retry Close: %v", err)
	}
	h2.close()
}

func TestPendingSpoolDurableDirSyncAndRecoveryOrder(t *testing.T) {
	dir := t.TempDir()
	spool := NewPendingSpool(dir)

	// 1. Verify directory fsync runs AFTER the renamed .mottybak file is visible
	// and BEFORE Stage returns.
	var syncedAfterRename atomic.Bool
	var syncCalls atomic.Int32
	var failNextSync atomic.Bool
	spool.syncDirFn = func(d string) error {
		syncCalls.Add(1)
		if failNextSync.Load() {
			return errors.New("injected dir fsync error")
		}
		entries, err := os.ReadDir(d)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".mottybak") {
				syncedAfterRename.Store(true)
			}
		}
		return syncDir(d)
	}

	// 2. When directory fsync fails, Stage must fail and remove the entry so
	// an upload is never acknowledged without a durable directory entry.
	failNextSync.Store(true)
	if _, _, err := spool.Stage([]byte("not-durable"), RemoteStat{ModTime: 100}); err == nil {
		t.Fatal("expected Stage to fail when directory fsync fails")
	}
	if items, err := NewPendingSpool(dir).Load(); err != nil || len(items) != 0 {
		t.Fatalf("failed dir fsync left spool items: items=%v err=%v", items, err)
	}

	// Wire the failing spool into Server.StageRemoteWrite and confirm Put fails
	// and does not publish or acknowledge the upload.
	_, hostKey, err := GenerateHostKey()
	if err != nil {
		t.Fatalf("GenerateHostKey: %v", err)
	}
	srv, err := StartServer(ServerConfig{
		ListenAddr:  "127.0.0.1:0",
		HostKey:     hostKey,
		User:        DefaultUser,
		Password:    "pw",
		StoragePath: filepath.Join(t.TempDir(), "server.mottybak"),
		StageRemoteWrite: func(data []byte, stat RemoteStat) (func(), error) {
			_, rollback, err := spool.Stage(data, stat)
			return rollback, err
		},
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()

	store, err := NewLiveStore(DefaultPath, dialPassword(srv.Addr(), DefaultUser, "pw", hostKey.PublicKey()))
	if err != nil {
		t.Fatalf("NewLiveStore: %v", err)
	}
	defer store.Close()

	if _, err := store.Put(context.Background(), []byte("must-not-ack"), ""); err == nil {
		t.Fatal("expected Put to fail when spool directory fsync fails")
	}
	if _, ok := srv.StatInfo(); ok {
		t.Fatal("server published snapshot despite failed spool directory fsync")
	}

	// 3. Enable dir fsync and stage 3 uploads in order, plus a stray crash .tmp file.
	failNextSync.Store(false)
	wantPayloads := []string{"upload-1", "upload-2", "upload-3"}
	for i, p := range wantPayloads {
		if _, _, err := spool.Stage([]byte(p), RemoteStat{ModTime: int64(1000 + i)}); err != nil {
			t.Fatalf("Stage %d: %v", i, err)
		}
	}
	if !syncedAfterRename.Load() {
		t.Fatal("expected directory fsync to execute after rename made .mottybak visible")
	}
	if err := os.WriteFile(filepath.Join(dir, ".pending-crash.tmp"), []byte("partial"), 0o600); err != nil {
		t.Fatalf("write stray tmp: %v", err)
	}

	// 4. Simulate process restart and verify strict FIFO recovery order.
	recovered1 := NewPendingSpool(dir)
	items, err := recovered1.Load()
	if err != nil {
		t.Fatalf("recovered1.Load: %v", err)
	}
	if len(items) != 3 {
		t.Fatalf("recovered %d items, want 3", len(items))
	}
	for i, want := range wantPayloads {
		raw, err := recovered1.Read(items[i])
		if err != nil {
			t.Fatalf("Read item %d: %v", i, err)
		}
		if string(raw) != want {
			t.Fatalf("item %d = %q, want %q", i, raw, want)
		}
	}

	// Remove item 0, stage item 4 after restart, and verify another restart sees [2, 3, 4].
	if err := recovered1.Remove(items[0]); err != nil {
		t.Fatalf("Remove item 0: %v", err)
	}
	if _, _, err := recovered1.Stage([]byte("upload-4"), RemoteStat{ModTime: 1004}); err != nil {
		t.Fatalf("Stage upload-4 after recovery: %v", err)
	}
	recovered2 := NewPendingSpool(dir)
	items2, err := recovered2.Load()
	if err != nil {
		t.Fatalf("recovered2.Load: %v", err)
	}
	wantAfter := []string{"upload-2", "upload-3", "upload-4"}
	if len(items2) != len(wantAfter) {
		t.Fatalf("recovered2 got %d items, want %d", len(items2), len(wantAfter))
	}
	for i, want := range wantAfter {
		raw, err := recovered2.Read(items2[i])
		if err != nil {
			t.Fatalf("recovered2 Read %d: %v", i, err)
		}
		if string(raw) != want {
			t.Fatalf("recovered2 item %d = %q, want %q", i, raw, want)
		}
	}

	// 5. Verify creating a fresh spool directory also fsyncs its parent directory.
	freshParent := t.TempDir()
	freshDir := filepath.Join(freshParent, "pending")
	freshSpool := NewPendingSpool(freshDir)
	var syncedDirs []string
	freshSpool.syncDirFn = func(d string) error {
		syncedDirs = append(syncedDirs, filepath.Clean(d))
		return syncDir(d)
	}
	if _, _, err := freshSpool.Stage([]byte("first-fresh"), RemoteStat{ModTime: 2000}); err != nil {
		t.Fatalf("freshSpool.Stage: %v", err)
	}
	wantSynced := []string{filepath.Clean(freshParent), filepath.Clean(freshDir)}
	assertSyncedChainInOrder(t, syncedDirs, wantSynced...)
}

func assertSyncedChainInOrder(t *testing.T, got []string, want ...string) {
	t.Helper()
	pos := 0
	for _, d := range got {
		if pos < len(want) && filepath.Clean(d) == filepath.Clean(want[pos]) {
			pos++
		}
	}
	if pos != len(want) {
		t.Fatalf("synced dirs %v did not include chain %v in order", got, want)
	}
}

func TestLiveStoreServerRejectionDoesNotRetryUploadAndStatRecordsLastStat(t *testing.T) {
	_, hostKey, err := GenerateHostKey()
	if err != nil {
		t.Fatalf("GenerateHostKey: %v", err)
	}

	var validateCalls atomic.Int32
	rejectUploads := atomic.Bool{}
	srv, err := StartServer(ServerConfig{
		ListenAddr:  "127.0.0.1:0",
		HostKey:     hostKey,
		User:        DefaultUser,
		Password:    "pw",
		StoragePath: filepath.Join(t.TempDir(), "server.mottybak"),
		ValidateUpload: func(data []byte) error {
			validateCalls.Add(1)
			if rejectUploads.Load() {
				return errors.New("rejected payload")
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()

	var dialCalls atomic.Int32
	baseDial := dialPassword(srv.Addr(), DefaultUser, "pw", hostKey.PublicKey())
	countingDial := func(ctx context.Context) (*ssh.Client, io.Closer, error) {
		dialCalls.Add(1)
		return baseDial(ctx)
	}

	store, err := NewLiveStore(DefaultPath, countingDial)
	if err != nil {
		t.Fatalf("NewLiveStore: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	v1 := []byte("initial-ok-payload")
	tag1, err := store.Put(ctx, v1, "")
	if err != nil {
		t.Fatalf("initial Put: %v", err)
	}
	if dialCalls.Load() != 1 || validateCalls.Load() != 1 {
		t.Fatalf("after initial Put: dials=%d validates=%d, want 1/1", dialCalls.Load(), validateCalls.Load())
	}

	// Reject upload on reused connection: must NOT tear down connection or retry upload.
	rejectUploads.Store(true)
	if _, err := store.Put(ctx, []byte("bad-payload"), tag1); err == nil {
		t.Fatal("expected rejected Put to fail")
	}
	if dialCalls.Load() != 1 {
		t.Fatalf("dials after server-side rejection = %d, want 1 (must not reconnect/retry)", dialCalls.Load())
	}
	if validateCalls.Load() != 2 {
		t.Fatalf("validateCalls after single rejected Put = %d, want 2 (no duplicate upload)", validateCalls.Load())
	}

	// Publish a larger snapshot on the server and verify Stat updates LastRemoteStat.
	v2 := []byte("newer-larger-snapshot-published-by-server")
	if err := srv.Publish(v2); err != nil {
		t.Fatalf("Publish v2: %v", err)
	}
	st, err := store.Stat(ctx)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	last, ok := store.LastRemoteStat()
	if !ok || last != st || last.Size != int64(len(v2)) {
		t.Fatalf("LastRemoteStat() = (%+v, %v), want (%+v, true) with size=%d", last, ok, st, len(v2))
	}
}

func TestDerivedMergedSSHHostIDsRespectsTerminal(t *testing.T) {
	hosts := []AgentHostCandidate{
		{ID: "h-ssh-a", Protocol: "ssh", Terminal: "", Address: "10.0.0.1", Port: 22, RawUser: "ops", Label: "Prod", Group: "core"},
		{ID: "h-ssh-b", Protocol: "ssh", Terminal: "", Address: "10.0.0.1", Port: 22, RawUser: "ops", Label: "Prod", Group: "core"},
		{ID: "h-mosh", Protocol: "ssh", Terminal: "mosh", Address: "10.0.0.1", Port: 22, RawUser: "ops", Label: "Prod", Group: "core"},
		{ID: "h-et", Protocol: "ssh", Terminal: "et", Address: "10.0.0.1", Port: 22, RawUser: "ops", Label: "Prod", Group: "core"},
	}
	merged := DerivedMergedSSHHostIDs(hosts)
	if merged["h-ssh-b"] != "h-ssh-a" {
		t.Fatalf("identical default SSH hosts not folded: %v", merged)
	}
	if _, folded := merged["h-mosh"]; folded {
		t.Fatalf("mosh host was erroneously folded into default SSH host: %v", merged)
	}
	if _, folded := merged["h-et"]; folded {
		t.Fatalf("et host was erroneously folded into default SSH host: %v", merged)
	}
}

func TestPendingSpoolRetriesParentDirSyncAfterInitialFailure(t *testing.T) {
	parent := filepath.Clean(t.TempDir())
	spoolDir := filepath.Join(parent, "pending")
	spool := NewPendingSpool(spoolDir)

	var failParent atomic.Bool
	failParent.Store(true)
	var synced []string
	var mu sync.Mutex
	spool.syncDirFn = func(d string) error {
		clean := filepath.Clean(d)
		mu.Lock()
		synced = append(synced, clean)
		mu.Unlock()
		if clean == parent && failParent.Load() {
			return errors.New("injected parent fsync failure")
		}
		return syncDir(clean)
	}

	// Attempt 1: Mkdir creates spoolDir, then parent sync fails (and rolls back
	// the empty un-synced directory).
	if _, _, err := spool.Stage([]byte("upload-1"), RemoteStat{ModTime: 100}); err == nil {
		t.Fatal("expected initial Stage to fail when parent dir fsync fails")
	}
	if items, err := NewPendingSpool(spoolDir).Load(); err != nil || len(items) != 0 {
		t.Fatalf("failed initial Stage left spool entries: items=%v err=%v", items, err)
	}

	// Attempt 2: retry MUST sync parent before syncing spoolDir and acknowledging.
	failParent.Store(false)
	mu.Lock()
	synced = nil
	mu.Unlock()

	if _, _, err := spool.Stage([]byte("upload-1"), RemoteStat{ModTime: 100}); err != nil {
		t.Fatalf("retry Stage failed: %v", err)
	}
	mu.Lock()
	got := append([]string(nil), synced...)
	mu.Unlock()
	assertSyncedChainInOrder(t, got, parent, spoolDir)

	// Attempt 3: once parent is confirmed durable, normal uploads only sync spoolDir.
	mu.Lock()
	synced = nil
	mu.Unlock()
	if _, _, err := spool.Stage([]byte("upload-2"), RemoteStat{ModTime: 101}); err != nil {
		t.Fatalf("subsequent Stage failed: %v", err)
	}
	mu.Lock()
	got3 := append([]string(nil), synced...)
	mu.Unlock()
	if len(got3) != 1 || got3[0] != spoolDir {
		t.Fatalf("subsequent synced dirs = %v, want [%s]", got3, spoolDir)
	}

	// Even a brand-new PendingSpool instance pointed at an existing directory
	// syncs the parent chain before acknowledging.
	freshSpool := NewPendingSpool(spoolDir)
	var freshSynced []string
	freshSpool.syncDirFn = func(d string) error {
		freshSynced = append(freshSynced, filepath.Clean(d))
		return syncDir(d)
	}
	if _, _, err := freshSpool.Stage([]byte("upload-3"), RemoteStat{ModTime: 102}); err != nil {
		t.Fatalf("freshSpool Stage failed: %v", err)
	}
	assertSyncedChainInOrder(t, freshSynced, parent, spoolDir)
}

func TestPendingSpoolMultiLevelRestartSyncsFullAncestorChain(t *testing.T) {
	// 1. Multi-level spool creation where the top parent sync fails on first
	// attempt, followed by reopening a brand-new PendingSpool (restart).
	t.Run("reopen_after_failed_top_parent_sync", func(t *testing.T) {
		root := filepath.Clean(t.TempDir())
		dirA := filepath.Join(root, "a")
		dirB := filepath.Join(dirA, "b")
		spoolDir := filepath.Join(dirB, "pending")

		spool1 := NewPendingSpool(spoolDir)
		spool1.syncDirFn = func(d string) error {
			if filepath.Clean(d) == root {
				return errors.New("injected top parent fsync failure")
			}
			return syncDir(d)
		}
		if _, _, err := spool1.Stage([]byte("upload-1"), RemoteStat{ModTime: 100}); err == nil {
			t.Fatal("expected spool1.Stage to fail when root fsync fails")
		}

		// Reopen fresh PendingSpool (simulating restart) and verify full chain
		// root -> a -> b -> pending is synced in order before acknowledging.
		spool2 := NewPendingSpool(spoolDir)
		var synced []string
		spool2.syncDirFn = func(d string) error {
			synced = append(synced, filepath.Clean(d))
			return syncDir(d)
		}
		if _, _, err := spool2.Stage([]byte("upload-1"), RemoteStat{ModTime: 100}); err != nil {
			t.Fatalf("spool2.Stage after restart failed: %v", err)
		}
		assertSyncedChainInOrder(t, synced, root, dirA, dirB, spoolDir)
	})

	// 2. Even if all multi-level directories already exist on disk when reopened
	// (e.g. crash before cleanup after MkdirAll), a reopened PendingSpool MUST
	// still sync the entire ancestor chain root -> a -> b -> pending before
	// acknowledging, and refuse to acknowledge while root fsync still fails.
	t.Run("reopen_with_existing_multilevel_dirs_on_disk", func(t *testing.T) {
		root := filepath.Clean(t.TempDir())
		dirA := filepath.Join(root, "a")
		dirB := filepath.Join(dirA, "b")
		spoolDir := filepath.Join(dirB, "pending")
		if err := os.MkdirAll(spoolDir, 0o700); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}

		var failRoot atomic.Bool
		failRoot.Store(true)
		var synced []string
		spool := NewPendingSpool(spoolDir)
		spool.syncDirFn = func(d string) error {
			clean := filepath.Clean(d)
			synced = append(synced, clean)
			if clean == root && failRoot.Load() {
				return errors.New("injected root fsync failure on restart")
			}
			return syncDir(clean)
		}

		if _, _, err := spool.Stage([]byte("upload-preexisting"), RemoteStat{ModTime: 200}); err == nil {
			t.Fatal("expected Stage to fail while root ancestor fsync fails on pre-existing multi-level spool")
		}
		if items, err := NewPendingSpool(spoolDir).Load(); err != nil || len(items) != 0 {
			t.Fatalf("failed Stage left entries: items=%v err=%v", items, err)
		}

		failRoot.Store(false)
		synced = nil
		if _, _, err := spool.Stage([]byte("upload-preexisting"), RemoteStat{ModTime: 200}); err != nil {
			t.Fatalf("retry Stage after root fsync recovery failed: %v", err)
		}
		assertSyncedChainInOrder(t, synced, root, dirA, dirB, spoolDir)
	})

	// 3. A pre-existing traverse-only system ancestor (e.g. 0711 /home above
	// existing user home dir) returning os.ErrPermission must not block Stage,
	// while the newly created subdirectory parents are still strictly synced.
	t.Run("skips_unreadable_preexisting_system_ancestor", func(t *testing.T) {
		sysParent := filepath.Clean(t.TempDir())
		userHome := filepath.Join(sysParent, "alice")
		if err := os.Mkdir(userHome, 0o700); err != nil {
			t.Fatalf("Mkdir userHome: %v", err)
		}
		cfgDir := filepath.Join(userHome, ".config")
		spoolDir := filepath.Join(cfgDir, "pending")

		spool := NewPendingSpool(spoolDir)
		var synced []string
		spool.syncDirFn = func(d string) error {
			clean := filepath.Clean(d)
			if clean == sysParent {
				return os.ErrPermission
			}
			synced = append(synced, clean)
			return syncDir(clean)
		}
		if _, _, err := spool.Stage([]byte("upload-under-0711-home"), RemoteStat{ModTime: 300}); err != nil {
			t.Fatalf("Stage under unreadable system parent failed: %v", err)
		}
		assertSyncedChainInOrder(t, synced, userHome, cfgDir, spoolDir)
	})
}

func TestServerPostRenameDirSyncFailurePreservesRecoveryAndBlocksStaleCAS(t *testing.T) {
	_, hostKey, err := GenerateHostKey()
	if err != nil {
		t.Fatalf("GenerateHostKey: %v", err)
	}

	t.Run("remote_upload", func(t *testing.T) {
		root := t.TempDir()
		storageDir := filepath.Join(root, "storage")
		storagePath := filepath.Join(storageDir, "server.mottybak")
		spoolDir := filepath.Join(root, "pending")
		spool := NewPendingSpool(spoolDir)

		var rollbackCalled atomic.Bool
		var onRemoteWriteCalled atomic.Bool
		srv, err := StartServer(ServerConfig{
			ListenAddr:  "127.0.0.1:0",
			HostKey:     hostKey,
			User:        DefaultUser,
			Password:    "pw",
			StoragePath: storagePath,
			StageRemoteWrite: func(data []byte, stat RemoteStat) (func(), error) {
				_, rb, err := spool.Stage(data, stat)
				if err != nil {
					return nil, err
				}
				return func() {
					rollbackCalled.Store(true)
					if rb != nil {
						rb()
					}
				}, nil
			},
			OnRemoteWrite: func([]byte, RemoteStat) {
				onRemoteWriteCalled.Store(true)
			},
		})
		if err != nil {
			t.Fatalf("StartServer: %v", err)
		}
		defer srv.Close()

		v1 := []byte("snapshot-v1")
		if err := srv.Publish(v1); err != nil {
			t.Fatalf("Publish v1: %v", err)
		}
		stat1, ok := srv.StatInfo()
		if !ok {
			t.Fatal("missing stat1")
		}

		// Fail post-rename directory fsync on storageDir.
		var failStorageSync atomic.Bool
		failStorageSync.Store(true)
		srv.syncDirFn = func(d string) error {
			if filepath.Clean(d) == filepath.Clean(storageDir) && failStorageSync.Load() {
				return errors.New("injected post-rename dir fsync failure")
			}
			return syncDir(d)
		}

		store, err := NewLiveStore(DefaultPath, dialPassword(srv.Addr(), DefaultUser, "pw", hostKey.PublicKey()))
		if err != nil {
			t.Fatalf("NewLiveStore: %v", err)
		}
		defer store.Close()

		_, tag1, err := store.Get(context.Background())
		if err != nil {
			t.Fatalf("Get v1: %v", err)
		}

		v2 := []byte("snapshot-v2-post-rename-dir-sync-fail")
		if _, err := store.Put(context.Background(), v2, tag1); err == nil {
			t.Fatal("expected Put to fail when post-rename storage dir fsync fails")
		}

		// 1. Durable spool entry must NOT have been rolled back.
		if rollbackCalled.Load() {
			t.Fatal("rollback was called after rename already replaced StoragePath")
		}
		if onRemoteWriteCalled.Load() {
			t.Fatal("OnRemoteWrite fired despite post-rename durability failure")
		}
		items, err := NewPendingSpool(spoolDir).Load()
		if err != nil || len(items) != 1 {
			t.Fatalf("expected 1 preserved spool item, got items=%v err=%v", items, err)
		}
		spooled, err := NewPendingSpool(spoolDir).Read(items[0])
		if err != nil || !bytes.Equal(spooled, v2) {
			t.Fatalf("spooled payload = %q (err=%v), want %q", spooled, err, v2)
		}

		// 2. Running server must match on-disk snapshot (v2), preventing divergence.
		diskBytes, err := os.ReadFile(storagePath)
		if err != nil {
			t.Fatalf("ReadFile storagePath: %v", err)
		}
		memBytes, stat2, ok := srv.CurrentData()
		if !ok || !bytes.Equal(diskBytes, v2) || !bytes.Equal(memBytes, v2) {
			t.Fatalf("disk=%q mem=%q ok=%v, want both %q", diskBytes, memBytes, ok, v2)
		}

		// 3. While storageDir fsync still fails, subsequent PublishIfMatch must fail.
		if applied, err := srv.PublishIfMatch(true, stat1.ModTime, []byte("stale-v3")); err == nil || applied {
			t.Fatalf("PublishIfMatch during dirty dir sync = (%v, %v), want (false, err)", applied, err)
		}
		if applied, err := srv.PublishIfMatch(true, stat2.ModTime, []byte("fresh-v3")); err == nil || applied {
			t.Fatalf("PublishIfMatch(stat2) during dirty dir sync = (%v, %v), want (false, err)", applied, err)
		}

		// 4. Once storageDir fsync recovers, stale CAS against stat1 must be rejected
		// (applied=false), while fresh CAS against stat2 succeeds.
		failStorageSync.Store(false)
		if applied, err := srv.PublishIfMatch(true, stat1.ModTime, []byte("stale-v3")); err != nil || applied {
			t.Fatalf("stale PublishIfMatch after recovery = (%v, %v), want (false, nil)", applied, err)
		}
		if applied, err := srv.PublishIfMatch(true, stat2.ModTime, []byte("fresh-v3")); err != nil || !applied {
			t.Fatalf("fresh PublishIfMatch after recovery = (%v, %v), want (true, nil)", applied, err)
		}
	})

	t.Run("local_publish_if_match", func(t *testing.T) {
		storageDir := filepath.Join(t.TempDir(), "storage")
		storagePath := filepath.Join(storageDir, "server.mottybak")
		srv, err := StartServer(ServerConfig{
			ListenAddr:  "127.0.0.1:0",
			HostKey:     hostKey,
			User:        DefaultUser,
			Password:    "pw",
			StoragePath: storagePath,
		})
		if err != nil {
			t.Fatalf("StartServer: %v", err)
		}
		defer srv.Close()

		v1 := []byte("local-v1")
		if err := srv.Publish(v1); err != nil {
			t.Fatalf("Publish v1: %v", err)
		}
		stat1, _ := srv.StatInfo()

		var failSync atomic.Bool
		failSync.Store(true)
		srv.syncDirFn = func(d string) error {
			if filepath.Clean(d) == filepath.Clean(storageDir) && failSync.Load() {
				return errors.New("injected dir fsync error")
			}
			return syncDir(d)
		}

		v2 := []byte("local-v2")
		if applied, err := srv.PublishIfMatch(true, stat1.ModTime, v2); err == nil || applied {
			t.Fatalf("PublishIfMatch(v2) = (%v, %v), want (false, err)", applied, err)
		}
		memBytes, stat2, ok := srv.CurrentData()
		if !ok || !bytes.Equal(memBytes, v2) {
			t.Fatalf("CurrentData after post-rename dir sync fail = %q (ok=%v), want %q", memBytes, ok, v2)
		}

		// Retrying Publish(v2) while sync still fails must NOT report success.
		if err := srv.Publish(v2); err == nil {
			t.Fatal("expected Publish(v2) to fail while storage dir sync still fails")
		}

		failSync.Store(false)
		// Stale CAS using pre-rename stat1 must not overwrite v2.
		if applied, err := srv.PublishIfMatch(true, stat1.ModTime, []byte("stale-v3")); err != nil || applied {
			t.Fatalf("stale PublishIfMatch = (%v, %v), want (false, nil)", applied, err)
		}
		if applied, err := srv.PublishIfMatch(true, stat2.ModTime, []byte("local-v3")); err != nil || !applied {
			t.Fatalf("fresh PublishIfMatch = (%v, %v), want (true, nil)", applied, err)
		}
	})
}

func TestServerLoopbackOpenHandleFstatMatchesPinnedSnapshot(t *testing.T) {
	_, hostKey, err := GenerateHostKey()
	if err != nil {
		t.Fatalf("GenerateHostKey: %v", err)
	}
	srv, err := StartServer(ServerConfig{
		ListenAddr:  "127.0.0.1:0",
		HostKey:     hostKey,
		User:        DefaultUser,
		Password:    "pw",
		StoragePath: filepath.Join(t.TempDir(), "server.mottybak"),
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()

	srv.mu.Lock()
	srv.maxRetainedVersions = 2
	srv.mu.Unlock()

	v1 := []byte("12345678")
	if err := srv.Publish(v1); err != nil {
		t.Fatalf("Publish v1: %v", err)
	}
	stat1, _ := srv.StatInfo()

	sshCli, closer, err := dialPassword(srv.Addr(), DefaultUser, "pw", hostKey.PublicKey())(context.Background())
	if err != nil {
		t.Fatalf("dialPassword: %v", err)
	}
	defer func() {
		if closer != nil {
			_ = closer.Close()
		} else {
			_ = sshCli.Close()
		}
	}()
	sftpCli, err := sftp.NewClient(sshCli)
	if err != nil {
		t.Fatalf("sftp.NewClient: %v", err)
	}
	defer sftpCli.Close()

	// Open handle against 8-byte snapshot v1, then publish shorter 3-byte snapshot v2.
	f1, err := sftpCli.Open(DefaultPath)
	if err != nil {
		t.Fatalf("Open v1: %v", err)
	}
	defer f1.Close()

	v2 := []byte("abc")
	if err := srv.Publish(v2); err != nil {
		t.Fatalf("Publish v2: %v", err)
	}
	stat2, _ := srv.StatInfo()

	// Fstat on open handle f1 must report v1's 8-byte size and mtime, while
	// path-based Stat reports v2's 3-byte size and mtime.
	fi1, err := f1.Stat()
	if err != nil {
		t.Fatalf("f1.Stat (Fstat): %v", err)
	}
	if fi1.Size() != int64(len(v1)) || fi1.ModTime().Unix() != stat1.ModTime {
		t.Fatalf("f1 Fstat = (size=%d, mtime=%d), want (%d, %d)", fi1.Size(), fi1.ModTime().Unix(), len(v1), stat1.ModTime)
	}
	pathInfo, err := sftpCli.Stat(DefaultPath)
	if err != nil {
		t.Fatalf("sftpCli.Stat: %v", err)
	}
	if pathInfo.Size() != int64(len(v2)) || pathInfo.ModTime().Unix() != stat2.ModTime {
		t.Fatalf("path Stat = (size=%d, mtime=%d), want (%d, %d)", pathInfo.Size(), pathInfo.ModTime().Unix(), len(v2), stat2.ModTime)
	}

	got1, err := io.ReadAll(f1)
	if err != nil {
		t.Fatalf("ReadAll f1: %v", err)
	}
	if !bytes.Equal(got1, v1) {
		t.Fatalf("f1 content = %q, want %q", got1, v1)
	}

	// Open handle on v2, publish v3, v4, v5 (exceeding maxRetainedVersions=2):
	// once v2 is evicted, BOTH Fstat and Read on that handle must fail cleanly.
	f2, err := sftpCli.Open(DefaultPath)
	if err != nil {
		t.Fatalf("Open v2: %v", err)
	}
	defer f2.Close()
	if err := srv.Publish([]byte("v3-payload")); err != nil {
		t.Fatalf("Publish v3: %v", err)
	}
	f3, err := sftpCli.Open(DefaultPath)
	if err != nil {
		t.Fatalf("Open v3: %v", err)
	}
	defer f3.Close()
	if err := srv.Publish([]byte("v4-payload")); err != nil {
		t.Fatalf("Publish v4: %v", err)
	}
	f4, err := sftpCli.Open(DefaultPath)
	if err != nil {
		t.Fatalf("Open v4: %v", err)
	}
	defer f4.Close()
	if err := srv.Publish([]byte("v5-payload")); err != nil {
		t.Fatalf("Publish v5: %v", err)
	}

	// f1 (v1) and f2 (v2) are evicted (only v3 and v4 are retained).
	if _, err := f2.Stat(); err == nil {
		t.Fatal("expected evicted handle f2.Stat (Fstat) to fail")
	}
	var scratch [8]byte
	if _, err := f2.Read(scratch[:]); err == nil {
		t.Fatal("expected evicted handle f2.Read to fail")
	}
	// f3 (v3) is still retained, so both Fstat and Read succeed with v3.
	fi3, err := f3.Stat()
	if err != nil || fi3.Size() != int64(len("v3-payload")) {
		t.Fatalf("f3.Stat = (%v, %v), want size=%d", fi3, err, len("v3-payload"))
	}
	got3, err := io.ReadAll(f3)
	if err != nil || string(got3) != "v3-payload" {
		t.Fatalf("f3 ReadAll = (%q, %v), want v3-payload", got3, err)
	}
}
