package sshfiles

import (
	"bytes"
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

type simFS struct {
	root  string
	reads *atomic.Int32
}

func (f simFS) mapPath(p string) string {
	clean := filepath.Clean(filepath.FromSlash(strings.TrimPrefix(p, "/")))
	if clean == "." || clean == "" {
		return f.root
	}
	return filepath.Join(f.root, clean)
}

func (f simFS) Fileread(r *sftp.Request) (io.ReaderAt, error) {
	if f.reads != nil {
		f.reads.Add(1)
	}
	data, err := os.ReadFile(f.mapPath(r.Filepath))
	if err != nil {
		return nil, err
	}
	return bytes.NewReader(data), nil
}

func (f simFS) Filewrite(r *sftp.Request) (io.WriterAt, error) {
	full := f.mapPath(r.Filepath)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return nil, err
	}
	return os.OpenFile(full, os.O_CREATE|os.O_RDWR, 0o644)
}

func (f simFS) Filecmd(r *sftp.Request) error {
	switch r.Method {
	case "Setstat":
		return nil
	case "Rename":
		return os.Rename(f.mapPath(r.Filepath), f.mapPath(r.Target))
	case "Remove":
		return os.Remove(f.mapPath(r.Filepath))
	case "Mkdir":
		return os.MkdirAll(f.mapPath(r.Filepath), 0o755)
	}
	return sftp.ErrSSHFxOpUnsupported
}

func (f simFS) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
	switch r.Method {
	case "List":
		entries, err := os.ReadDir(f.mapPath(r.Filepath))
		if err != nil {
			return nil, err
		}
		infos := make([]os.FileInfo, 0, len(entries))
		for _, e := range entries {
			if i, err := e.Info(); err == nil {
				infos = append(infos, i)
			}
		}
		return listerAt(infos), nil
	case "Stat", "Lstat":
		info, err := os.Lstat(f.mapPath(r.Filepath))
		if err != nil {
			return nil, err
		}
		return listerAt{info}, nil
	}
	return nil, sftp.ErrSSHFxOpUnsupported
}

type listerAt []os.FileInfo

func (l listerAt) ListAt(dst []os.FileInfo, off int64) (int, error) {
	if off >= int64(len(l)) {
		return 0, io.EOF
	}
	n := copy(dst, l[off:])
	if off+int64(n) >= int64(len(l)) {
		return n, io.EOF
	}
	return n, nil
}

func TestRealSSHBastionEndToEnd(t *testing.T) {
	testBastionFileSession(t, false)
}

func TestInteractiveSFTPWithoutProbes(t *testing.T) {
	testBastionFileSession(t, true)
}

func testBastionFileSession(t *testing.T, interactive bool) {
	t.Helper()
	bastionDir := t.TempDir()
	assetDir := t.TempDir()
	mustWrite := func(base, rel, body string) {
		full := filepath.Join(base, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite(bastionDir, "notes.txt", "same\n")
	mustWrite(assetDir, "notes.txt", "same\n")
	mustWrite(bastionDir, "proc/sys/kernel/random/boot_id", "boot-bastion\n")
	mustWrite(bastionDir, "etc/machine-id", "machine-bastion\n")
	mustWrite(assetDir, "proc/sys/kernel/random/boot_id", "boot-asset\n")
	mustWrite(assetDir, "etc/machine-id", "machine-asset\n")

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

	var switchPrimary atomic.Bool
	var connSeq, sessions, reads, unexpected atomic.Int32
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
					sessions.Add(1)
					ch, sreqs, err := nc.Accept()
					if err != nil {
						return
					}
					go func() {
						defer ch.Close()
						for req := range sreqs {
							switch req.Type {
							case "pty-req":
								_ = req.Reply(true, nil)
							case "shell":
								_ = req.Reply(true, nil)
								go func() {
									buf := make([]byte, 256)
									for {
										n, err := ch.Read(buf)
										if err != nil {
											return
										}
										if strings.ContainsAny(string(buf[:n]), "\r\n") {
											switchPrimary.Store(true)
										}
									}
								}()
							case "subsystem":
								if len(req.Payload) >= 4 && string(req.Payload[4:]) == "sftp" {
									_ = req.Reply(true, nil)
									root := bastionDir
									if cid == 1 && switchPrimary.Load() {
										root = assetDir
									}
									fs := simFS{root: root, reads: &reads}
									srv := sftp.NewRequestServer(ch, sftp.Handlers{
										FileGet: fs, FilePut: fs, FileCmd: fs, FileList: fs,
									})
									_ = srv.Serve()
									_ = srv.Close()
									return
								}
								_ = req.Reply(false, nil)
							default:
								unexpected.Add(1)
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

	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	var port uint16
	for _, c := range portStr {
		port = port*10 + uint16(c-'0')
	}
	notify := make(chan struct{}, 4)
	conn := sshconn.Dial(sshconn.Config{
		Host:            host,
		Port:            port,
		User:            "tester",
		KnownHostsPath:  filepath.Join(t.TempDir(), "known_hosts"),
		IdentityFiles:   []string{},
		PrimaryShell:    true,
		InteractiveOnly: interactive,
		InteractiveSFTP: interactive,
		Notify: func() {
			select {
			case notify <- struct{}{}:
			default:
			}
		},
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

	worker := sftpclient.NewWorker(func() (sftpclient.Remote, error) {
		return OpenSFTP(conn)
	}, func() {})
	defer worker.Close()

	if interactive {
		if _, err := OpenSCP(conn); !errors.Is(err, sshconn.ErrInteractiveOnly) {
			t.Fatalf("SCP should be refused locally: %v", err)
		}
		if _, err := OpenSudoSFTP(conn, ""); !errors.Is(err, sshconn.ErrInteractiveOnly) {
			t.Fatalf("sudo should be refused locally: %v", err)
		}
		if sessions.Load() != 1 || !worker.List("/") {
			t.Fatal("expected only the shell before requesting the first listing")
		}
		select {
		case listing := <-worker.Results():
			if listing.Err != nil || len(listing.Entries) == 0 {
				t.Fatalf("listing failed: %v", listing.Err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("timeout listing gateway")
		}
		if connSeq.Load() != 1 || sessions.Load() != 2 || unexpected.Load() != 0 || reads.Load() != 0 {
			t.Fatalf("want only shell and subsystem, no probes: connections=%d channels=%d unexpected requests=%d files read=%d",
				connSeq.Load(), sessions.Load(), unexpected.Load(), reads.Load())
		}
	}

	if !worker.OpenText("/notes.txt") {
		t.Fatal("OpenText failed")
	}
	var opened sftpclient.Result
	select {
	case opened = <-worker.Results():
	case <-time.After(5 * time.Second):
		t.Fatal("timed out opening /notes.txt")
	}
	if opened.Err != nil {
		t.Fatalf("open failed: %v", opened.Err)
	}
	if !interactive && opened.Document.Revision.EndpointID == "" {
		t.Fatal("expected non-empty EndpointID on bastion")
	}

	if interactive {
		dir := t.TempDir()
		mustWrite(dir, "upload.txt", "via sftp\n")
		transfer := func(queued bool) {
			t.Helper()
			if !queued {
				t.Fatal("could not queue transfer")
			}
			select {
			case result := <-worker.Results():
				if result.Err != nil {
					t.Fatal(result.Err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("timeout transferring file")
			}
		}
		transfer(worker.Upload(filepath.Join(dir, "upload.txt"), "/file.txt"))
		transfer(worker.Download("/file.txt", filepath.Join(dir, "download.txt")))
		if got, err := os.ReadFile(filepath.Join(dir, "download.txt")); err != nil || string(got) != "via sftp\n" {
			t.Fatalf("SFTP round trip = %q, %v", got, err)
		}
		if unexpected.Load() != 0 || connSeq.Load() != 1 {
			t.Fatal("file transfer used a command or additional connection")
		}
	}

	// Select asset in interactive shell.
	if !shell.Write([]byte("1\r")) {
		t.Fatal("shell.Write failed")
	}
	switchDeadline := time.Now().Add(2 * time.Second)
	for !switchPrimary.Load() && time.Now().Before(switchDeadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !switchPrimary.Load() {
		t.Fatal("server did not observe shell selection")
	}

	// Drop idle client (simulates refresh OR transport invalidation) and try saving.
	worker.DropIdleClient()
	if !worker.SaveText("/notes.txt", "evil overwrite\n", opened.Document.Revision, false) {
		t.Fatal("SaveText enqueue failed")
	}
	var saved sftpclient.Result
	select {
	case saved = <-worker.Results():
	case <-time.After(5 * time.Second):
		t.Fatal("timed out saving /notes.txt")
	}
	if !errors.Is(saved.Err, sftpclient.ErrEndpointChanged) {
		t.Fatalf("expected ErrEndpointChanged, got %v", saved.Err)
	}
	assetBytes, _ := os.ReadFile(filepath.Join(assetDir, "notes.txt"))
	if string(assetBytes) != "same\n" {
		t.Fatalf("asset /notes.txt was overwritten: %q", string(assetBytes))
	}
	bastionBytes, _ := os.ReadFile(filepath.Join(bastionDir, "notes.txt"))
	if string(bastionBytes) != "same\n" {
		t.Fatalf("bastion /notes.txt unexpectedly changed: %q", string(bastionBytes))
	}
}
