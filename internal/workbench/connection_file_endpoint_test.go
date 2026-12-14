package workbench

import (
	"bufio"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"github.com/vivaui/viva/app"
	"golang.org/x/crypto/ssh"

	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

// endpointProbeRemote is a file backend whose working directory, directory
// entries, and readable identity files stand in for the endpoint that answered
// on a connection.
type endpointProbeRemote struct {
	cwd     string
	getErr  error
	entries []os.FileInfo
	dirErr  error
	files   map[string]string
	fileErr map[string]error
	closed  bool
}

func (r *endpointProbeRemote) Getwd() (string, error) { return r.cwd, r.getErr }
func (r *endpointProbeRemote) ReadDir(string) ([]os.FileInfo, error) {
	return r.entries, r.dirErr
}
func (r *endpointProbeRemote) Open(name string) (io.ReadCloser, error) {
	if err, ok := r.fileErr[name]; ok {
		return nil, err
	}
	if content, ok := r.files[name]; ok {
		return io.NopCloser(strings.NewReader(content)), nil
	}
	return nil, os.ErrNotExist
}
func (r *endpointProbeRemote) Close() error { r.closed = true; return nil }

func linuxIdentityFiles(bootID, machineID, hostname string) map[string]string {
	return map[string]string{
		"/proc/sys/kernel/random/boot_id":   bootID + "\n",
		"/etc/machine-id":                   machineID + "\n",
		"/etc/hostname":                     hostname + "\n",
		"/proc/1/cgroup":                    "0::/init.scope\n",
		"/etc/ssh/ssh_host_ed25519_key.pub": "ssh-ed25519 AAAA-" + hostname + "\n",
	}
}

func cloneFilesMap(src map[string]string) map[string]string {
	out := make(map[string]string, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func TestRemotesShareEndpointComparesWorkingDirectoryAndEntries(t *testing.T) {
	when := time.Unix(1_700_000_000, 0)
	sameEntries := []os.FileInfo{
		workbenchFileInfo{name: "alpha.txt", size: 5, mode: 0o644, when: when},
		workbenchFileInfo{name: "docs", mode: os.ModeDir | 0o755, when: when},
	}
	sameID := linuxIdentityFiles("boot-1", "machine-1", "vm-1")
	if !remotesShareEndpoint(
		&endpointProbeRemote{cwd: "/home/user", entries: sameEntries, files: cloneFilesMap(sameID)},
		&endpointProbeRemote{cwd: "/home/user", entries: []os.FileInfo{sameEntries[1], sameEntries[0]}, files: cloneFilesMap(sameID)},
	) {
		t.Fatal("same working directory, matching host identity, and matching entries should share endpoint")
	}

	// Fallback to /var/lib/dbus/machine-id when /etc/machine-id is absent.
	dbusOnly := cloneFilesMap(sameID)
	delete(dbusOnly, "/etc/machine-id")
	dbusOnly["/var/lib/dbus/machine-id"] = "machine-1\n"
	if !remotesShareEndpoint(
		&endpointProbeRemote{cwd: "/home/user", entries: sameEntries, files: cloneFilesMap(sameID)},
		&endpointProbeRemote{cwd: "/home/user", entries: sameEntries, files: dbusOnly},
	) {
		t.Fatal("matching boot_id and dbus machine-id fallback should share endpoint")
	}

	// Uncertain identity (empty or identical directories without host identity)
	// must conservatively return false so dedicated falls back to primary.
	if remotesShareEndpoint(
		&endpointProbeRemote{cwd: "/home/user", entries: sameEntries},
		&endpointProbeRemote{cwd: "/home/user", entries: sameEntries},
	) {
		t.Fatal("identical directories without reliable host identity must conservatively return false")
	}
	if remotesShareEndpoint(
		&endpointProbeRemote{cwd: "/home/user", entries: nil},
		&endpointProbeRemote{cwd: "/home/user", entries: nil},
	) {
		t.Fatal("identical empty directories without host identity must conservatively return false")
	}
	if remotesShareEndpoint(
		&endpointProbeRemote{cwd: "/home/user", entries: nil, files: cloneFilesMap(sameID), dirErr: errors.New("unreadable")},
		&endpointProbeRemote{cwd: "/home/user", entries: nil, files: cloneFilesMap(sameID), dirErr: errors.New("unreadable")},
	) {
		t.Fatal("unreadable working directory listing must conservatively return false")
	}

	// Differing boot_id, machine-id, hostname, cgroup, or host key must never
	// match even when working directories are empty and identical.
	diffBoot := linuxIdentityFiles("boot-2", "machine-1", "vm-1")
	if remotesShareEndpoint(
		&endpointProbeRemote{cwd: "/root", files: cloneFilesMap(sameID)},
		&endpointProbeRemote{cwd: "/root", files: diffBoot},
	) {
		t.Fatal("different boot_id with empty identical directories must not share endpoint")
	}
	diffMachine := linuxIdentityFiles("boot-1", "machine-2", "vm-1")
	if remotesShareEndpoint(
		&endpointProbeRemote{cwd: "/root", files: cloneFilesMap(sameID)},
		&endpointProbeRemote{cwd: "/root", files: diffMachine},
	) {
		t.Fatal("different machine-id with same boot_id must not share endpoint")
	}
	diffContainerHost := linuxIdentityFiles("boot-1", "machine-1", "container-2")
	if remotesShareEndpoint(
		&endpointProbeRemote{cwd: "/root", files: cloneFilesMap(sameID)},
		&endpointProbeRemote{cwd: "/root", files: diffContainerHost},
	) {
		t.Fatal("different hostname with shared kernel/machine-id must not share endpoint")
	}
	diffCgroup := cloneFilesMap(sameID)
	diffCgroup["/proc/1/cgroup"] = "1:name=systemd:/docker/other\n"
	if remotesShareEndpoint(
		&endpointProbeRemote{cwd: "/root", files: cloneFilesMap(sameID)},
		&endpointProbeRemote{cwd: "/root", files: diffCgroup},
	) {
		t.Fatal("different /proc/1/cgroup must not share endpoint")
	}
	missingHostname := cloneFilesMap(sameID)
	delete(missingHostname, "/etc/hostname")
	if remotesShareEndpoint(
		&endpointProbeRemote{cwd: "/root", files: cloneFilesMap(sameID)},
		&endpointProbeRemote{cwd: "/root", files: missingHostname},
	) {
		t.Fatal("asymmetric /etc/hostname readability must not share endpoint")
	}

	if remotesShareEndpoint(
		&endpointProbeRemote{cwd: "/home/user", entries: sameEntries, files: cloneFilesMap(sameID)},
		&endpointProbeRemote{cwd: "/var/bastion", entries: sameEntries, files: cloneFilesMap(sameID)},
	) {
		t.Fatal("different working directory must not share endpoint")
	}
	// Issue #2840: when both the unbound bastion root and a chrooted/root asset
	// report "/", directory entries distinguish them even on identical hosts.
	if remotesShareEndpoint(
		&endpointProbeRemote{cwd: "/", entries: []os.FileInfo{
			workbenchFileInfo{name: "asset-file.txt", size: 12, mode: 0o644, when: when},
		}, files: cloneFilesMap(sameID)},
		&endpointProbeRemote{cwd: "/", entries: []os.FileInfo{
			workbenchFileInfo{name: "!now_UTF-8,next_gb18030", mode: os.ModeDir | 0o755, when: when},
			workbenchFileInfo{name: "10.0.0.1:22_sftp", mode: os.ModeDir | 0o755, when: when},
		}, files: cloneFilesMap(sameID)},
	) {
		t.Fatal("same working directory with different entries must not share endpoint")
	}
	if remotesShareEndpoint(
		&endpointProbeRemote{cwd: "/root", entries: []os.FileInfo{
			workbenchFileInfo{name: ".bashrc", size: 100, mode: 0o644, when: when},
		}, files: cloneFilesMap(sameID)},
		&endpointProbeRemote{cwd: "/root", entries: []os.FileInfo{
			workbenchFileInfo{name: ".bashrc", size: 250, mode: 0o644, when: when},
		}, files: cloneFilesMap(sameID)},
	) {
		t.Fatal("same working directory and names with different metadata must not share endpoint")
	}
}

func TestResolveFileEndpointReusesProbeAndHandlesConcurrencyLimits(t *testing.T) {
	primary := &ssh.Client{}
	dedicatedClient := &ssh.Client{}
	when := time.Unix(1_700_000_000, 0)

	t.Run("mismatch reuses opened primary probe without second open", func(t *testing.T) {
		var primaryOpens int
		dedicated := &endpointProbeRemote{cwd: "/"}
		probe := &endpointProbeRemote{cwd: "/root"}
		open := func(client *ssh.Client) (sftpclient.Remote, error) {
			if client == primary {
				primaryOpens++
				return probe, nil
			}
			return nil, errors.New("unexpected reopen of dedicated")
		}
		gotClient, gotRemote, unavailable, err := resolveFileEndpoint(open, primary, dedicatedClient, dedicated)
		if err != nil {
			t.Fatalf("resolveFileEndpoint: %v", err)
		}
		if gotClient != primary || gotRemote != probe || unavailable {
			t.Fatalf("got (%v, %v, %v), want primary probe", gotClient == primary, gotRemote == probe, unavailable)
		}
		if !dedicated.closed || probe.closed || primaryOpens != 1 {
			t.Fatalf("dedicated.closed=%v probe.closed=%v primaryOpens=%d", dedicated.closed, probe.closed, primaryOpens)
		}
	})

	t.Run("concurrent limit of one closes dedicated and retries primary", func(t *testing.T) {
		dedicated := &endpointProbeRemote{cwd: "/"}
		probe := &endpointProbeRemote{cwd: "/root"}
		open := func(client *ssh.Client) (sftpclient.Remote, error) {
			if client != primary {
				return nil, errors.New("unexpected client")
			}
			if !dedicated.closed {
				return nil, errors.New("too many concurrent sftp sessions")
			}
			return probe, nil
		}
		gotClient, gotRemote, unavailable, err := resolveFileEndpoint(open, primary, dedicatedClient, dedicated)
		if err != nil {
			t.Fatalf("resolveFileEndpoint: %v", err)
		}
		if gotClient != primary || gotRemote != probe || unavailable {
			t.Fatalf("expected switch to primary probe after dedicated closed")
		}
	})

	t.Run("channel refused on primary keeps dedicated intact", func(t *testing.T) {
		dedicated := &endpointProbeRemote{cwd: "/home/user", entries: []os.FileInfo{
			workbenchFileInfo{name: "alpha.txt", size: 5, mode: 0o644, when: when},
		}}
		open := func(client *ssh.Client) (sftpclient.Remote, error) {
			if client == primary {
				return nil, fmt.Errorf("sftp: start subsystem: %w", &ssh.OpenChannelError{Reason: ssh.Prohibited, Message: "open failed"})
			}
			return nil, errors.New("should not reopen dedicated")
		}
		gotClient, gotRemote, unavailable, err := resolveFileEndpoint(open, primary, dedicatedClient, dedicated)
		if err != nil {
			t.Fatalf("resolveFileEndpoint: %v", err)
		}
		if gotClient != dedicatedClient || gotRemote != dedicated || !unavailable || dedicated.closed {
			t.Fatal("expected dedicated to remain open and marked primaryUnavailable")
		}
	})

	t.Run("subsystem refused on primary rejects dedicated", func(t *testing.T) {
		dedicated := &endpointProbeRemote{cwd: "/"}
		open := func(client *ssh.Client) (sftpclient.Remote, error) {
			return nil, errors.New("sftp: start subsystem: ssh: subsystem request failed")
		}
		_, _, _, err := resolveFileEndpoint(open, primary, dedicatedClient, dedicated)
		if !sftpclient.IsSubsystemRefused(err) || !dedicated.closed {
			t.Fatalf("expected subsystem refused with closed dedicated, got err=%v closed=%v", err, dedicated.closed)
		}
	})

	t.Run("empty identical directories without host identity switch to primary", func(t *testing.T) {
		dedicated := &endpointProbeRemote{cwd: "/"}
		probe := &endpointProbeRemote{cwd: "/"}
		open := func(client *ssh.Client) (sftpclient.Remote, error) {
			if client == primary {
				return probe, nil
			}
			return nil, errors.New("unexpected reopen of dedicated")
		}
		gotClient, gotRemote, unavailable, err := resolveFileEndpoint(open, primary, dedicatedClient, dedicated)
		if err != nil {
			t.Fatalf("resolveFileEndpoint: %v", err)
		}
		if gotClient != primary || gotRemote != probe || unavailable || !dedicated.closed || probe.closed {
			t.Fatal("expected switch to primary when endpoint identity is uncertain")
		}
	})

	t.Run("identical directories with matching host identity keep dedicated", func(t *testing.T) {
		id := linuxIdentityFiles("boot-same", "mach-same", "same-host")
		entries := []os.FileInfo{workbenchFileInfo{name: "data.txt", size: 4, mode: 0o644, when: when}}
		dedicated := &endpointProbeRemote{cwd: "/home/user", entries: entries, files: cloneFilesMap(id)}
		probe := &endpointProbeRemote{cwd: "/home/user", entries: entries, files: cloneFilesMap(id)}
		open := func(client *ssh.Client) (sftpclient.Remote, error) {
			if client == primary {
				return probe, nil
			}
			return nil, errors.New("unexpected reopen of dedicated")
		}
		gotClient, gotRemote, unavailable, err := resolveFileEndpoint(open, primary, dedicatedClient, dedicated)
		if err != nil {
			t.Fatalf("resolveFileEndpoint: %v", err)
		}
		if gotClient != dedicatedClient || gotRemote != dedicated || unavailable || dedicated.closed || !probe.closed {
			t.Fatal("expected dedicated to remain active when working dir, host identity, and listing match")
		}
	})

	t.Run("transient primary error reopens dedicated without marking primaryUnavailable", func(t *testing.T) {
		dedicated := &endpointProbeRemote{cwd: "/bastion"}
		reopened := &endpointProbeRemote{cwd: "/bastion"}
		var dedicatedOpens int
		open := func(client *ssh.Client) (sftpclient.Remote, error) {
			if client == primary {
				return nil, errors.New("i/o timeout")
			}
			dedicatedOpens++
			return reopened, nil
		}
		gotClient, gotRemote, unavailable, err := resolveFileEndpoint(open, primary, dedicatedClient, dedicated)
		if err != nil {
			t.Fatalf("resolveFileEndpoint: %v", err)
		}
		if gotClient != dedicatedClient || gotRemote != reopened || dedicatedOpens != 1 || !dedicated.closed {
			t.Fatalf("expected reopened dedicated after transient primary error, got sameClient=%v opens=%d closed=%v",
				gotClient == dedicatedClient, dedicatedOpens, dedicated.closed)
		}
		if unavailable {
			t.Fatal("transient primary error must NOT mark primaryUnavailable=true")
		}
	})
}

type bastionTestServer struct {
	addr            string
	unboundDir      string
	assetDir        string
	conns           atomic.Int32
	sftpLive        atomic.Int32
	sftpOpens       atomic.Int32
	limitOneSFTP    bool
	oneSession      bool
	virtualSlash    bool
	unboundDirs     []string
	assetFiles      []string
	unboundHandlers *sftp.Handlers
	assetHandlers   *sftp.Handlers
}

type bastionTestOpts struct {
	virtualSlash  bool
	limitOneSFTP  bool
	oneSession    bool
	persistentMem bool
	unboundDirs   []string
	assetDirs     []string
	unboundFiles  map[string]string
	assetFilesMap map[string]string
}

func makeInMemSFTPRootMap(dirs []string, files map[string]string) sftp.Handlers {
	h := sftp.InMemHandler()
	ensureMemParents := func(p string) {
		cur := ""
		for _, part := range strings.Split(strings.Trim(path.Dir(path.Clean(p)), "/"), "/") {
			if part == "" || part == "." {
				continue
			}
			cur += "/" + part
			_ = h.FileCmd.Filecmd(&sftp.Request{Method: "Mkdir", Filepath: cur})
		}
	}
	for _, d := range dirs {
		clean := "/" + strings.Trim(d, "/")
		ensureMemParents(clean + "/x")
		_ = h.FileCmd.Filecmd(&sftp.Request{Method: "Mkdir", Filepath: clean})
	}
	for f, body := range files {
		clean := "/" + strings.TrimLeft(f, "/")
		ensureMemParents(clean)
		w, err := h.FilePut.Filewrite(&sftp.Request{Method: "Open", Filepath: clean, Flags: 0x0a})
		if err == nil {
			_, _ = w.WriteAt([]byte(body), 0)
			if c, ok := w.(io.Closer); ok {
				_ = c.Close()
			}
		}
	}
	return h
}

func makeInMemSFTPRoot(dirs, files []string) sftp.Handlers {
	fileMap := make(map[string]string, len(files))
	for _, f := range files {
		fileMap[f] = f
	}
	return makeInMemSFTPRootMap(dirs, fileMap)
}

func startBastionTestServer(t *testing.T, virtualSlash, limitOneSFTP, oneSession bool) *bastionTestServer {
	return startBastionTestServerWith(t, bastionTestOpts{
		virtualSlash: virtualSlash,
		limitOneSFTP: limitOneSFTP,
		oneSession:   oneSession,
		unboundDirs:  []string{"!now_UTF-8,next_gb18030", "10.0.0.1_22_sftp"},
		assetFilesMap: map[string]string{
			"asset-file.txt": "asset-file.txt",
		},
	})
}

func startBastionTestServerWith(t *testing.T, opts bastionTestOpts) *bastionTestServer {
	t.Helper()
	root := t.TempDir()
	unboundDir := filepath.Join(root, "bastion")
	assetDir := filepath.Join(root, "asset", "root")
	if err := os.MkdirAll(unboundDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(assetDir, 0o755); err != nil {
		t.Fatal(err)
	}
	assetFileNames := make([]string, 0, len(opts.assetFilesMap))
	for name := range opts.assetFilesMap {
		assetFileNames = append(assetFileNames, name)
	}
	slices.Sort(assetFileNames)
	if !opts.virtualSlash && !opts.persistentMem {
		for _, name := range opts.unboundDirs {
			if err := os.MkdirAll(filepath.Join(unboundDir, name), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		for name, body := range opts.unboundFiles {
			dst := filepath.Join(unboundDir, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(dst, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		for _, name := range opts.assetDirs {
			if err := os.MkdirAll(filepath.Join(assetDir, name), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		for name, body := range opts.assetFilesMap {
			dst := filepath.Join(assetDir, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(dst, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.ParsePrivateKey(pem.EncodeToMemory(block))
	if err != nil {
		t.Fatal(err)
	}

	srv := &bastionTestServer{
		unboundDir:   unboundDir,
		assetDir:     assetDir,
		limitOneSFTP: opts.limitOneSFTP,
		oneSession:   opts.oneSession,
		virtualSlash: opts.virtualSlash || opts.persistentMem,
		unboundDirs:  opts.unboundDirs,
		assetFiles:   assetFileNames,
	}
	if opts.persistentMem {
		uh := makeInMemSFTPRootMap(opts.unboundDirs, opts.unboundFiles)
		ah := makeInMemSFTPRootMap(opts.assetDirs, opts.assetFilesMap)
		srv.unboundHandlers = &uh
		srv.assetHandlers = &ah
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv.addr = ln.Addr().String()
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			raw, err := ln.Accept()
			if err != nil {
				return
			}
			connNum := srv.conns.Add(1)
			go srv.serve(raw, signer, connNum)
		}
	}()
	return srv
}

func (s *bastionTestServer) serve(raw net.Conn, signer ssh.Signer, connNum int32) {
	defer raw.Close()
	cfg := &ssh.ServerConfig{
		ServerVersion: "SSH-2.0-OpenSSH_for_Windows_9.5p2",
		PasswordCallback: func(_ ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if string(pass) == "secret" {
				return nil, nil
			}
			return nil, errors.New("bad password")
		},
	}
	cfg.AddHostKey(signer)
	_, chans, reqs, err := ssh.NewServerConn(raw, cfg)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)

	var mu sync.Mutex
	var bound bool
	var usedSession bool
	for newChan := range chans {
		if newChan.ChannelType() != "session" {
			_ = newChan.Reject(ssh.UnknownChannelType, "unsupported")
			continue
		}
		if s.oneSession && usedSession {
			_ = newChan.Reject(ssh.Prohibited, "open failed")
			continue
		}
		usedSession = s.oneSession
		ch, requests, err := newChan.Accept()
		if err != nil {
			continue
		}
		go func() {
			defer ch.Close()
			for req := range requests {
				switch req.Type {
				case "pty-req", "env":
					if req.WantReply {
						_ = req.Reply(true, nil)
					}
				case "shell":
					if req.WantReply {
						_ = req.Reply(true, nil)
					}
					go func() {
						_, _ = io.WriteString(ch, "[GateShell]\r\nasset> ")
						buf := make([]byte, 64)
						for {
							n, rerr := ch.Read(buf)
							if n > 0 && strings.Contains(string(buf[:n]), "1") {
								mu.Lock()
								bound = true
								mu.Unlock()
								_, _ = io.WriteString(ch, "\r\nroot@vm:~# ")
							}
							if rerr != nil {
								return
							}
						}
					}()
				case "subsystem":
					if len(req.Payload) >= 4 && string(req.Payload[4:]) == "sftp" {
						if s.limitOneSFTP && !s.sftpLive.CompareAndSwap(0, 1) {
							if req.WantReply {
								_ = req.Reply(false, nil)
							}
							return
						}
						if req.WantReply {
							_ = req.Reply(true, nil)
						}
						s.sftpOpens.Add(1)
						mu.Lock()
						isBound := bound && connNum == 1
						mu.Unlock()
						if s.virtualSlash {
							var handlers sftp.Handlers
							if s.unboundHandlers != nil && s.assetHandlers != nil {
								if isBound {
									handlers = *s.assetHandlers
								} else {
									handlers = *s.unboundHandlers
								}
							} else if isBound {
								handlers = makeInMemSFTPRoot(nil, s.assetFiles)
							} else {
								handlers = makeInMemSFTPRoot(s.unboundDirs, nil)
							}
							rs := sftp.NewRequestServer(ch, handlers)
							_ = rs.Serve()
							_ = rs.Close()
						} else {
							dir := s.unboundDir
							if isBound {
								dir = s.assetDir
							}
							server, serr := sftp.NewServer(ch, sftp.WithServerWorkingDirectory(dir))
							if serr == nil {
								_ = server.Serve()
								_ = server.Close()
							}
						}
						if s.limitOneSFTP {
							s.sftpLive.Store(0)
						}
						return
					}
					if req.WantReply {
						_ = req.Reply(false, nil)
					}
				case "exec":
					var command struct{ Value string }
					if ssh.Unmarshal(req.Payload, &command) == nil && strings.Contains(command.Value, "sftp-server") {
						if req.WantReply {
							_ = req.Reply(true, nil)
						}
						_, _ = io.WriteString(ch.Stderr(), "motty-sudo-password:")
						pass, rerr := bufio.NewReader(ch).ReadString('\n')
						if rerr != nil || pass != "secret\n" {
							_, _ = io.WriteString(ch.Stderr(), "motty-sudo-password:")
							return
						}
						_, _ = io.WriteString(ch.Stderr(), "motty-sudo-ready:")
						server, serr := sftp.NewServer(ch, sftp.WithServerWorkingDirectory(s.unboundDir))
						if serr == nil {
							_ = server.Serve()
							_ = server.Close()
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
		}()
	}
}

func dialBastionTestConn(t *testing.T, srv *bastionTestServer) (*sshconn.Conn, *sshconn.Shell) {
	return dialBastionTestConnMode(t, srv, true)
}

func dialBastionTestConnMode(t *testing.T, srv *bastionTestServer, reusable bool) (*sshconn.Conn, *sshconn.Shell) {
	t.Helper()
	host, portStr, _ := net.SplitHostPort(srv.addr)
	var port int
	fmt.Sscanf(portStr, "%d", &port)
	conn := sshconn.Dial(sshconn.Config{
		Host:           host,
		Port:           uint16(port),
		User:           "tester",
		PrimaryShell:   true,
		NoProbes:       true,
		KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts"),
	})
	t.Cleanup(func() { conn.Cancel() })
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st := conn.Status()
		switch st.Phase {
		case sshconn.PhaseHostKeyPrompt:
			conn.TrustHostKey(true)
		case sshconn.PhasePasswordPrompt:
			if reusable {
				conn.SubmitReusablePassword("secret")
			} else {
				conn.SubmitPassword("secret")
			}
		case sshconn.PhaseConnected:
			sh, err := conn.OpenShell(sshconn.ShellConfig{Cols: 80, Rows: 24})
			if err != nil {
				t.Fatalf("OpenShell: %v", err)
			}
			t.Cleanup(func() { sh.Close() })
			return conn, sh
		case sshconn.PhaseFailed, sshconn.PhaseClosed:
			t.Fatalf("conn failed: %v", st.Err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timeout connecting to bastion test server")
	return nil, nil
}

func waitBastionShellText(t *testing.T, sh *sshconn.Shell, substr string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	var buf []byte
	for time.Now().Before(deadline) {
		buf = sh.Drain(buf)
		if strings.Contains(string(buf), substr) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for shell output %q, got %q", substr, string(buf))
}

func readRemoteRootNames(t *testing.T, rc realConn) []string {
	t.Helper()
	rem, err := rc.OpenSFTP()
	if err != nil {
		t.Fatalf("OpenSFTP: %v", err)
	}
	defer rem.Close()
	cwd, err := rem.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	entries, err := rem.ReadDir(cwd)
	if err != nil {
		t.Fatalf("ReadDir(%q): %v", cwd, err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestBastionOpenSFTPReusesPrimaryWhenWorkingDirsShareSlash(t *testing.T) {
	srv := startBastionTestServer(t, true, false, false)
	conn, sh := dialBastionTestConn(t, srv)
	waitBastionShellText(t, sh, "asset>")
	if !sh.Write([]byte("1\r")) {
		t.Fatal("shell Write failed")
	}
	waitBastionShellText(t, sh, "root@vm:~#")

	rc := realConn{conn}
	names := readRemoteRootNames(t, rc)
	if !strings.Contains(strings.Join(names, ","), "asset-file.txt") {
		t.Fatalf("expected asset-file.txt, got bastion directory %v", names)
	}

	// Fallback must be latched so a second OpenSFTP does not dial the bastion again.
	connsAfterFirst := srv.conns.Load()
	names2 := readRemoteRootNames(t, rc)
	if !strings.Contains(strings.Join(names2, ","), "asset-file.txt") {
		t.Fatalf("second OpenSFTP got %v", names2)
	}
	if srv.conns.Load() != connsAfterFirst {
		t.Fatalf("second OpenSFTP dialed extra connection: %d -> %d", connsAfterFirst, srv.conns.Load())
	}
}

func TestBastionOpenSFTPReusesPrimaryWhenConcurrentSFTPLimitedToOne(t *testing.T) {
	srv := startBastionTestServer(t, false, true, false)
	conn, sh := dialBastionTestConn(t, srv)
	waitBastionShellText(t, sh, "asset>")
	if !sh.Write([]byte("1\r")) {
		t.Fatal("shell Write failed")
	}
	waitBastionShellText(t, sh, "root@vm:~#")

	names := readRemoteRootNames(t, realConn{conn})
	if !strings.Contains(strings.Join(names, ","), "asset-file.txt") {
		t.Fatalf("expected asset-file.txt under limitOneSFTP, got %v", names)
	}
}

func TestBastionFilesPanelOpenedBeforeAssetPickedUpdatesOnRefreshAndReopen(t *testing.T) {
	srv := startBastionTestServer(t, false, false, false)
	conn, sh := dialBastionTestConn(t, srv)
	waitBastionShellText(t, sh, "asset>")

	_, options := newWorld(t)
	options.Invalidate = func() {}
	state := newTestState(t, options)
	host := Host{ID: 1, Label: "bastion", Address: "127.0.0.1", Protocol: protocolSSH}
	state.sessions = []Session{{
		ID:      1,
		HostID:  1,
		Title:   "bastion",
		Address: srv.addr,
		host:    host,
		conn:    realConn{conn},
		phase:   sshconn.PhaseConnected,
		term:    newTerminalWithScrollback(80, 24, 100),
	}}
	state.activeSessionID = 1
	state.activeSection = sectionTerminal

	// Panel opens before any asset is chosen in GateShell.
	state.showFilesPanel(&state.sessions[0])
	waitSFTP(t, state, &state.sessions[0], func(v *sftpView) bool { return !v.busy })
	if view := state.sessions[0].files; len(view.rows) == 0 || view.rows[0].entry.Name == "asset-file.txt" {
		t.Fatalf("expected initial GateShell listing before selection, got %+v", view.rows)
	}

	// User picks an asset in the terminal shell.
	if !sh.Write([]byte("1\r")) {
		t.Fatal("shell Write failed")
	}
	waitBastionShellText(t, sh, "root@vm:~#")

	// Refresh must re-verify against primary, switch to the asset, and land in the asset's home directory.
	state.Click(hitSFTPRefresh)
	waitSFTP(t, state, &state.sessions[0], func(v *sftpView) bool { return !v.busy })
	view := state.sessions[0].files
	if sftpRowIndexOrNegative(view, "asset-file.txt") < 0 {
		t.Fatalf("after asset selection and refresh, expected asset-file.txt, got path=%q rows=%+v", view.path, view.rows)
	}
	if len(view.sftpFolder.history.entries) != 1 || view.sftpFolder.history.entries[0].path != view.path {
		t.Fatalf("expected clean asset history root, got %+v", view.sftpFolder.history.entries)
	}
}

func TestBastionFilesPanelOpenedBeforeAssetPickedUpdatesOnReopen(t *testing.T) {
	srv := startBastionTestServer(t, false, false, false)
	conn, sh := dialBastionTestConn(t, srv)
	waitBastionShellText(t, sh, "asset>")

	_, options := newWorld(t)
	options.Invalidate = func() {}
	state := newTestState(t, options)
	host := Host{ID: 1, Label: "bastion", Address: "127.0.0.1", Protocol: protocolSSH}
	state.sessions = []Session{{
		ID:      1,
		HostID:  1,
		Title:   "bastion",
		Address: srv.addr,
		host:    host,
		conn:    realConn{conn},
		phase:   sshconn.PhaseConnected,
		term:    newTerminalWithScrollback(80, 24, 100),
	}}
	state.activeSessionID = 1
	state.activeSection = sectionTerminal

	state.showFilesPanel(&state.sessions[0])
	waitSFTP(t, state, &state.sessions[0], func(v *sftpView) bool { return !v.busy })

	state.hideFilesPanel(&state.sessions[0])
	if !sh.Write([]byte("1\r")) {
		t.Fatal("shell Write failed")
	}
	waitBastionShellText(t, sh, "root@vm:~#")

	state.showFilesPanel(&state.sessions[0])
	waitSFTP(t, state, &state.sessions[0], func(v *sftpView) bool {
		return !v.busy && sftpRowIndexOrNegative(v, "asset-file.txt") >= 0
	})
}

func TestOneSessionPerConnectionKeepsDedicatedFileClient(t *testing.T) {
	srv := startBastionTestServer(t, false, false, true)
	conn, sh := dialBastionTestConn(t, srv)
	waitBastionShellText(t, sh, "asset>")

	rc := realConn{conn}
	rem, err := rc.OpenSFTP()
	if err != nil {
		t.Fatalf("OpenSFTP on one-session server: %v", err)
	}
	defer rem.Close()
	ver, ok := rem.(sftpclient.EndpointVerifier)
	if !ok {
		t.Fatal("OpenSFTP remote should implement EndpointVerifier")
	}
	primary, perr := conn.SessionClient(t.Context())
	fileClient, ferr := conn.FileClient(t.Context())
	if perr != nil || ferr != nil || fileClient == primary {
		t.Fatalf("expected dedicated file client distinct from primary on one-session server (perr=%v ferr=%v same=%v)", perr, ferr, fileClient == primary)
	}
	if !sh.Write([]byte("1\r")) {
		t.Fatal("shell Write failed")
	}
	if ver.NeedsReverify(false) || ver.NeedsReverify(true) {
		t.Fatal("one-session server where primary refused channels must not trigger reverify")
	}
}

func TestBastionFilesPanelOpenedBeforeAssetPickedUpdatesOnDetachedWindow(t *testing.T) {
	srv := startBastionTestServer(t, false, false, false)
	conn, sh := dialBastionTestConn(t, srv)
	waitBastionShellText(t, sh, "asset>")

	_, options := newWorld(t)
	options.Invalidate = func() {}
	state := newTestState(t, options)
	host := Host{ID: 1, Label: "bastion", Address: "127.0.0.1", Protocol: protocolSSH}
	state.sessions = []Session{{
		ID:      1,
		HostID:  1,
		Title:   "bastion",
		Address: srv.addr,
		host:    host,
		conn:    realConn{conn},
		phase:   sshconn.PhaseConnected,
		term:    newTerminalWithScrollback(80, 24, 100),
	}}
	state.activeSessionID = 1
	state.activeSection = sectionTerminal

	state.showFilesPanel(&state.sessions[0])
	waitSFTP(t, state, &state.sessions[0], func(v *sftpView) bool { return !v.busy })

	if !sh.Write([]byte("1\r")) {
		t.Fatal("shell Write failed")
	}
	waitBastionShellText(t, sh, "root@vm:~#")

	w := state.newSFTPWindow(&state.sessions[0])
	if w.initialRemote != "" {
		t.Fatalf("expected detached window initialRemote cleared for unverified dedicated listing, got %q", w.initialRemote)
	}
	w.startBrowser()
	waitSFTPTab(t, state, w, func() bool {
		return !w.view.busy && sftpRowIndexOrNegative(w.view, "asset-file.txt") >= 0
	})
}

func TestBastionPrimaryFilePanelUpdatesOnRefreshAfterInteractivePassword(t *testing.T) {
	srv := startBastionTestServer(t, false, false, false)
	conn, sh := dialBastionTestConnMode(t, srv, false)
	waitBastionShellText(t, sh, "asset>")

	_, options := newWorld(t)
	options.Invalidate = func() {}
	state := newTestState(t, options)
	host := Host{ID: 1, Label: "bastion", Address: "127.0.0.1", Protocol: protocolSSH}
	state.sessions = []Session{{
		ID:      1,
		HostID:  1,
		Title:   "bastion",
		Address: srv.addr,
		host:    host,
		conn:    realConn{conn},
		phase:   sshconn.PhaseConnected,
		term:    newTerminalWithScrollback(80, 24, 100),
	}}
	state.activeSessionID = 1
	state.activeSection = sectionTerminal

	// With non-reusable auth, SFTP opens directly on primary while at asset>.
	state.showFilesPanel(&state.sessions[0])
	waitSFTP(t, state, &state.sessions[0], func(v *sftpView) bool { return !v.busy })
	if view := state.sessions[0].files; len(view.rows) == 0 || view.rows[0].entry.Name == "asset-file.txt" {
		t.Fatalf("expected initial GateShell listing before selection, got %+v", view.rows)
	}
	if srv.conns.Load() != 1 {
		t.Fatalf("expected single primary SSH connection, got %d", srv.conns.Load())
	}

	if !sh.Write([]byte("1\r")) {
		t.Fatal("shell Write failed")
	}
	waitBastionShellText(t, sh, "root@vm:~#")

	// Refresh must drop the idle pre-asset SFTP subsystem on primary and re-list `.`.
	state.Click(hitSFTPRefresh)
	waitSFTP(t, state, &state.sessions[0], func(v *sftpView) bool { return !v.busy })
	view := state.sessions[0].files
	if sftpRowIndexOrNegative(view, "asset-file.txt") < 0 {
		t.Fatalf("after asset selection and refresh on primary, expected asset-file.txt, got path=%q rows=%+v", view.path, view.rows)
	}
	if len(view.sftpFolder.history.entries) != 1 || view.sftpFolder.history.entries[0].path != view.path {
		t.Fatalf("expected clean asset history root, got %+v", view.sftpFolder.history.entries)
	}

	// Second refresh without shell input stays cleanly on the asset directory.
	state.Click(hitSFTPRefresh)
	waitSFTP(t, state, &state.sessions[0], func(v *sftpView) bool { return !v.busy })
	if sftpRowIndexOrNegative(view, "asset-file.txt") < 0 {
		t.Fatalf("expected second refresh to stay on asset-file.txt, got path=%q rows=%+v", view.path, view.rows)
	}
}

func TestBastionEmptyIdenticalDirsFallsBackToPrimary(t *testing.T) {
	srv := startBastionTestServerWith(t, bastionTestOpts{
		virtualSlash: true,
		unboundDirs:  nil,
		assetFilesMap: map[string]string{
			// Asset populates nothing before asset selection; after selection, asset-file distinguishes primary.
			"asset-file.txt": "asset-file.txt",
		},
	})
	conn, sh := dialBastionTestConn(t, srv)
	waitBastionShellText(t, sh, "asset>")
	// Pick asset first or check while both are empty `/` without identity:
	// while at asset>, both dedicated and primary have empty `/` without host identity,
	// so OpenSFTP must conservatively reject dedicated and latch primary fallback.
	names := readRemoteRootNames(t, realConn{conn})
	if len(names) != 0 {
		t.Fatalf("expected empty bastion root before selection, got %v", names)
	}
	primary, _ := conn.SessionClient(t.Context())
	fileClient, _ := conn.FileClient(t.Context())
	if fileClient != primary {
		t.Fatal("empty identical directories without host identity must fall back to primary connection")
	}

	if !sh.Write([]byte("1\r")) {
		t.Fatal("shell Write failed")
	}
	waitBastionShellText(t, sh, "root@vm:~#")
	afterNames := readRemoteRootNames(t, realConn{conn})
	if !slices.Contains(afterNames, "asset-file.txt") {
		t.Fatalf("expected asset-file.txt on latched primary connection, got %v", afterNames)
	}
}

func TestBastionLinuxIdentityKeepsDedicatedUntilAssetSwitch(t *testing.T) {
	unboundFiles := linuxIdentityFiles("boot-bastion", "mach-bastion", "bastion")
	unboundFiles["bastion-only.txt"] = "bastion\n"
	assetFiles := linuxIdentityFiles("boot-asset-1", "mach-asset-1", "asset-1")
	assetFiles["asset-file.txt"] = "asset\n"

	srv := startBastionTestServerWith(t, bastionTestOpts{
		persistentMem: true,
		unboundFiles:  unboundFiles,
		assetFilesMap: assetFiles,
	})
	conn, sh := dialBastionTestConn(t, srv)
	waitBastionShellText(t, sh, "asset>")

	_, options := newWorld(t)
	options.Invalidate = func() {}
	state := newTestState(t, options)
	host := Host{ID: 1, Label: "bastion", Address: "127.0.0.1", Protocol: protocolSSH}
	state.sessions = []Session{{
		ID:      1,
		HostID:  1,
		Title:   "bastion",
		Address: srv.addr,
		host:    host,
		conn:    realConn{conn},
		phase:   sshconn.PhaseConnected,
		term:    newTerminalWithScrollback(80, 24, 100),
	}}
	state.activeSessionID = 1
	state.activeSection = sectionTerminal

	// Before asset selection, primary and dedicated reach the same Linux host
	// identity (boot_id + machine-id + hostname + cgroup + host key), so
	// dedicated stays active.
	state.showFilesPanel(&state.sessions[0])
	waitSFTP(t, state, &state.sessions[0], func(v *sftpView) bool { return !v.busy })
	view := state.sessions[0].files
	if sftpRowIndexOrNegative(view, "bastion-only.txt") < 0 {
		t.Fatalf("expected bastion-only.txt while on bastion host, got %+v", view.rows)
	}
	primary, _ := conn.SessionClient(t.Context())
	fileClient, _ := conn.FileClient(t.Context())
	if fileClient == primary {
		t.Fatal("expected dedicated transport to remain active when Linux host identity matches")
	}

	// Pick asset 1 in shell -> terminal moves to host boot-asset-1.
	if !sh.Write([]byte("1\r")) {
		t.Fatal("shell Write failed")
	}
	waitBastionShellText(t, sh, "root@vm:~#")

	// Refresh re-verifies dedicated vs primary, detects differing host identity,
	// rejects dedicated, and switches Files to asset-1.
	state.Click(hitSFTPRefresh)
	waitSFTP(t, state, &state.sessions[0], func(v *sftpView) bool {
		return !v.busy && sftpRowIndexOrNegative(v, "asset-file.txt") >= 0
	})
	fileClientAfter, _ := conn.FileClient(t.Context())
	if fileClientAfter != primary {
		t.Fatal("expected Files refresh after asset selection to switch to primary connection")
	}
}

func TestBastionOpenDocumentEndpointSafetyAfterRefresh(t *testing.T) {
	openDocInApp := func(t *testing.T, opts bastionTestOpts, reusable bool, saveAsTarget string, run func(t *testing.T, state *State, srv *bastionTestServer, conn *sshconn.Conn, sh *sshconn.Shell, view *sftpView, document *fileDocument)) {
		t.Helper()
		srv := startBastionTestServerWith(t, opts)
		conn, sh := dialBastionTestConnMode(t, srv, reusable)
		waitBastionShellText(t, sh, "asset>")

		host := &sftpNativeHost{scale: 1}
		app.UseApplicationRunner(func(start func(app.Host) error) error { return start(host) })
		t.Cleanup(func() { host.Quit(); app.UseApplicationRunner(nil) })

		if err := app.RunApplication(func(application *app.Application) error {
			_, options := newWorld(t)
			options.Invalidate = func() {}
			if saveAsTarget != "" {
				options.SaveFile = func(app.SaveFileOptions) (string, error) { return saveAsTarget, nil }
			}
			state := newTestState(t, options)
			useTestApplication(state, application)
			sessionHost := Host{ID: 1, Label: "bastion", Address: "127.0.0.1", Protocol: protocolSSH}
			state.sessions = []Session{{
				ID:      1,
				HostID:  1,
				Title:   "bastion",
				Address: srv.addr,
				host:    sessionHost,
				conn:    realConn{conn},
				phase:   sshconn.PhaseConnected,
				term:    newTerminalWithScrollback(80, 24, 100),
			}}
			state.activeSessionID = 1
			state.activeSection = sectionTerminal

			state.showFilesPanel(&state.sessions[0])
			waitSFTP(t, state, &state.sessions[0], func(v *sftpView) bool { return !v.busy })
			view := state.sessions[0].files

			docPath := path.Join(view.path, "notes.txt")
			state.openFileWindow(view, docPath, false)
			var document *fileDocument
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				state.Wake()
				for _, candidate := range state.fileWindows.documents {
					if candidate.view == view && !candidate.closed {
						document = candidate
					}
				}
				if document != nil && document.ready && !document.busy {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
			if document == nil || !document.ready {
				t.Fatal("document did not open")
			}

			run(t, state, srv, conn, sh, view, document)
			if document.worker != nil {
				document.worker.Close()
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("same reliable Linux host rebinds open document and saves edits", func(t *testing.T) {
		id := linuxIdentityFiles("boot-same", "mach-same", "same-host")
		unboundFiles := cloneFilesMap(id)
		unboundFiles["notes.txt"] = "initial linux\n"
		assetFiles := cloneFilesMap(id)
		assetFiles["notes.txt"] = "initial linux\n"

		openDocInApp(t, bastionTestOpts{
			persistentMem: true,
			unboundFiles:  unboundFiles,
			assetFilesMap: assetFiles,
		}, true, "", func(t *testing.T, state *State, _ *bastionTestServer, conn *sshconn.Conn, sh *sshconn.Shell, view *sftpView, document *fileDocument) {
			if document.endpointID == "" {
				t.Fatal("expected document to capture reliable Linux host identity on open")
			}
			app.TextEvent{Kind: app.TextCommandEvent, Command: app.TextSelectAll}.Apply(&document.editor)
			document.editor.Insert("unsaved edit on same host\n")

			// Busy guard: an in-flight save must block re-verification.
			document.saveInFlight = true
			if !sh.Write([]byte("# busy check\r")) {
				t.Fatal("shell Write failed")
			}
			if _, reverified := state.prepareSFTPReverify(view, view.path, true); reverified {
				t.Fatal("prepareSFTPReverify must not reset shared pool while document save is in flight")
			}
			document.saveInFlight = false

			state.Click(hitSFTPRefresh)
			waitSFTP(t, state, &state.sessions[0], func(v *sftpView) bool { return !v.busy })

			if document.endpointStale {
				t.Fatal("document on the same verified Linux host should be rebound, not marked stale")
			}
			if !document.dirty() || document.editor.String() != "unsaved edit on same host\n" {
				t.Fatalf("refresh lost unsaved document edits: dirty=%t text=%q", document.dirty(), document.editor.String())
			}

			document.saveDirect(false)
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				state.Wake()
				if !document.busy && !document.saveInFlight {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
			if document.busy || document.saveInFlight || document.problem != "" || document.dirty() {
				t.Fatalf("save after refresh on same host failed: busy=%t saveInFlight=%t problem=%q dirty=%t",
					document.busy, document.saveInFlight, document.problem, document.dirty())
			}

			rem, err := realConn{conn}.OpenSFTP()
			if err != nil {
				t.Fatalf("OpenSFTP to verify saved file: %v", err)
			}
			defer rem.Close()
			f, err := rem.Open("/notes.txt")
			if err != nil {
				t.Fatalf("Open saved /notes.txt: %v", err)
			}
			defer f.Close()
			data, rerr := io.ReadAll(f)
			if rerr != nil || string(data) != "unsaved edit on same host\n" {
				t.Fatalf("saved /notes.txt = %q, err=%v", string(data), rerr)
			}
		})
	})

	t.Run("switched asset with identical path and content marks document stale and blocks saving onto wrong machine", func(t *testing.T) {
		bastionFiles := linuxIdentityFiles("boot-bastion", "mach-bastion", "bastion")
		bastionFiles["notes.txt"] = "same template\n"
		assetFiles := linuxIdentityFiles("boot-asset", "mach-asset", "asset-1")
		assetFiles["notes.txt"] = "same template\n"
		assetFiles["asset-file.txt"] = "asset\n"

		saveAsPath := filepath.Join(t.TempDir(), "notes-local-copy.txt")
		openDocInApp(t, bastionTestOpts{
			persistentMem: true,
			unboundFiles:  bastionFiles,
			assetFilesMap: assetFiles,
		}, true, saveAsPath, func(t *testing.T, state *State, _ *bastionTestServer, conn *sshconn.Conn, sh *sshconn.Shell, view *sftpView, document *fileDocument) {
			app.TextEvent{Kind: app.TextCommandEvent, Command: app.TextSelectAll}.Apply(&document.editor)
			document.editor.Insert("edited on bastion only\n")

			// Select asset 1 in terminal, then refresh Files so it switches to asset-1.
			if !sh.Write([]byte("1\r")) {
				t.Fatal("shell Write failed")
			}
			waitBastionShellText(t, sh, "root@vm:~#")

			state.Click(hitSFTPRefresh)
			waitSFTP(t, state, &state.sessions[0], func(v *sftpView) bool {
				return !v.busy && sftpRowIndexOrNegative(v, "asset-file.txt") >= 0
			})

			if !document.endpointStale {
				t.Fatal("document opened on bastion must be marked endpointStale after Files switches to asset")
			}
			if document.worker != nil {
				t.Fatal("endpointStale document must close and drop its remote worker")
			}
			if document.editor.String() != "edited on bastion only\n" {
				t.Fatalf("stale document must preserve unsaved text for copying/saving locally, got %q", document.editor.String())
			}

			// Attempted direct save and save request must be blocked and must NEVER overwrite asset's /notes.txt.
			document.requestSave(false)
			document.saveDirect(false)
			if document.confirm != "" || document.saveInFlight {
				t.Fatalf("stale document must reject save: confirm=%q saveInFlight=%t", document.confirm, document.saveInFlight)
			}

			rem, err := realConn{conn}.OpenSFTP()
			if err != nil {
				t.Fatalf("OpenSFTP on asset: %v", err)
			}
			defer rem.Close()
			f, err := rem.Open("/notes.txt")
			if err != nil {
				t.Fatalf("Open asset /notes.txt: %v", err)
			}
			defer f.Close()
			assetData, rerr := io.ReadAll(f)
			if rerr != nil || string(assetData) != "same template\n" {
				t.Fatalf("asset /notes.txt was overwritten or unreadable! got %q err=%v", string(assetData), rerr)
			}

			// Save As must still let the user rescue unsaved edits locally.
			document.saveAs(false)
			localCopy, err := os.ReadFile(saveAsPath)
			if err != nil || string(localCopy) != "edited on bastion only\n" {
				t.Fatalf("Save As copy failed: data=%q err=%v", string(localCopy), err)
			}
		})
	})

	t.Run("unverifiable host identity marks open document stale instead of rebinding", func(t *testing.T) {
		saveAsPath := filepath.Join(t.TempDir(), "notes-unverified-copy.txt")
		openDocInApp(t, bastionTestOpts{
			unboundFiles: map[string]string{
				"notes.txt": "same content\n",
			},
			assetFilesMap: map[string]string{
				"notes.txt":      "same content\n",
				"asset-file.txt": "asset\n",
			},
		}, false, saveAsPath, func(t *testing.T, state *State, srv *bastionTestServer, _ *sshconn.Conn, sh *sshconn.Shell, view *sftpView, document *fileDocument) {
			if document.endpointID != "" {
				t.Fatalf("expected empty endpointID without Linux identity, got %q", document.endpointID)
			}
			app.TextEvent{Kind: app.TextCommandEvent, Command: app.TextSelectAll}.Apply(&document.editor)
			document.editor.Insert("edited without host id\n")

			if !sh.Write([]byte("1\r")) {
				t.Fatal("shell Write failed")
			}
			waitBastionShellText(t, sh, "root@vm:~#")

			state.Click(hitSFTPRefresh)
			waitSFTP(t, state, &state.sessions[0], func(v *sftpView) bool {
				return !v.busy && sftpRowIndexOrNegative(v, "asset-file.txt") >= 0
			})

			if !document.endpointStale || document.worker != nil {
				t.Fatalf("without reliable identity, document must become endpointStale instead of rebinding (stale=%t worker=%v)",
					document.endpointStale, document.worker != nil)
			}
			document.saveDirect(false)
			assetData, err := os.ReadFile(filepath.Join(srv.assetDir, "notes.txt"))
			if err != nil || string(assetData) != "same content\n" {
				t.Fatalf("asset notes.txt must remain untouched, got %q err=%v", string(assetData), err)
			}

			document.saveAs(false)
			localCopy, err := os.ReadFile(saveAsPath)
			if err != nil || string(localCopy) != "edited without host id\n" {
				t.Fatalf("Save As copy failed: data=%q err=%v", string(localCopy), err)
			}
		})
	})
}

func TestNormalLinuxHostNavigationAfterShellInputDoesNotReopenSFTP(t *testing.T) {
	id := linuxIdentityFiles("boot-normal", "mach-normal", "linux-host")
	files := cloneFilesMap(id)
	files["work/readme.txt"] = "hello\n"

	srv := startBastionTestServerWith(t, bastionTestOpts{
		persistentMem: true,
		unboundDirs:   []string{"work"},
		assetDirs:     []string{"work"},
		unboundFiles:  files,
		assetFilesMap: cloneFilesMap(files),
	})
	conn, sh := dialBastionTestConn(t, srv)
	waitBastionShellText(t, sh, "asset>")

	_, options := newWorld(t)
	options.Invalidate = func() {}
	state := newTestState(t, options)
	host := Host{ID: 1, Label: "linux", Address: "127.0.0.1", Protocol: protocolSSH}
	state.sessions = []Session{{
		ID:      1,
		HostID:  1,
		Title:   "linux",
		Address: srv.addr,
		host:    host,
		conn:    realConn{conn},
		phase:   sshconn.PhaseConnected,
		term:    newTerminalWithScrollback(80, 24, 100),
	}}
	state.activeSessionID = 1
	state.activeSection = sectionTerminal

	state.showFilesPanel(&state.sessions[0])
	waitSFTP(t, state, &state.sessions[0], func(v *sftpView) bool { return !v.busy })
	view := state.sessions[0].files

	// Confirm dedicated transport stayed active on the matching Linux host.
	primary, _ := conn.SessionClient(t.Context())
	fileClient, _ := conn.FileClient(t.Context())
	if fileClient == primary {
		t.Fatal("expected dedicated transport on matching Linux host")
	}

	opensBefore := srv.sftpOpens.Load()

	// Typing in the shell followed by navigating into a subdirectory must NOT reopen SFTP.
	if !sh.Write([]byte("ls\r")) {
		t.Fatal("shell Write failed")
	}
	state.openSFTPDirectory(view, path.Join(view.path, "work"))
	waitSFTP(t, state, &state.sessions[0], func(v *sftpView) bool {
		return !v.busy && strings.HasSuffix(v.path, "/work")
	})

	// Typing again and refreshing inside the subdirectory must also NOT reopen SFTP.
	if !sh.Write([]byte("pwd\r")) {
		t.Fatal("shell Write failed")
	}
	state.Click(hitSFTPRefresh)
	waitSFTP(t, state, &state.sessions[0], func(v *sftpView) bool {
		return !v.busy && strings.HasSuffix(v.path, "/work")
	})

	if opensAfter := srv.sftpOpens.Load(); opensAfter != opensBefore {
		t.Fatalf("routine shell input + directory navigation reopened SFTP on normal Linux host: opens %d -> %d", opensBefore, opensAfter)
	}
}

func TestRealConnOpenSudoSFTPPreservesTransferAndDocumentSave(t *testing.T) {
	srv := startBastionTestServerWith(t, bastionTestOpts{
		unboundFiles: map[string]string{
			"config.yaml": "before\n",
		},
		assetFilesMap: map[string]string{
			"asset-file.txt": "asset\n",
		},
	})
	conn, sh := dialBastionTestConnMode(t, srv, false)
	waitBastionShellText(t, sh, "asset>")

	rc := realConn{conn}
	shared := sftpclient.NewShared(func() (sftpclient.Remote, error) {
		return rc.OpenSudoSFTP("secret")
	})
	defer shared.Close()

	rem, err := shared.Acquire()
	if err != nil {
		t.Fatalf("OpenSudoSFTP via Shared.Acquire: %v", err)
	}
	if _, ok := rem.(sftpclient.Sharer); !ok {
		_ = rem.Close()
		t.Fatalf("OpenSudoSFTP remote lost Sharer capability: %T", rem)
	}
	_ = rem.Close()

	worker := sftpclient.NewWorker(shared.Acquire, func() {})
	defer worker.Close()
	if !worker.OpenText("config.yaml") {
		t.Fatal("OpenText was not queued")
	}
	opened := <-worker.Results()
	if opened.Err != nil || opened.Document.Text != "before\n" {
		t.Fatalf("OpenText via OpenSudoSFTP = %+v", opened)
	}
	if !worker.SaveText("config.yaml", "after-realconn-sudo\n", opened.Document.Revision, false) {
		t.Fatal("SaveText was not queued")
	}
	saved := <-worker.Results()
	if saved.Err != nil {
		t.Fatalf("SaveText via OpenSudoSFTP failed (atomic replacement lost?): %v", saved.Err)
	}
	data, err := os.ReadFile(filepath.Join(srv.unboundDir, "config.yaml"))
	if err != nil || string(data) != "after-realconn-sudo\n" {
		t.Fatalf("saved config.yaml = %q, err = %v", string(data), err)
	}
}

func TestBastionMultiWindowRefreshDoesNotMaskOlderPanel(t *testing.T) {
	t.Run("docked panel still refreshes after detached window opens newer subsystem", func(t *testing.T) {
		srv := startBastionTestServer(t, false, false, false)
		conn, sh := dialBastionTestConn(t, srv)
		waitBastionShellText(t, sh, "asset>")

		_, options := newWorld(t)
		options.Invalidate = func() {}
		state := newTestState(t, options)
		host := Host{ID: 1, Label: "bastion", Address: "127.0.0.1", Protocol: protocolSSH}
		state.sessions = []Session{{
			ID:      1,
			HostID:  1,
			Title:   "bastion",
			Address: srv.addr,
			host:    host,
			conn:    realConn{conn},
			phase:   sshconn.PhaseConnected,
			term:    newTerminalWithScrollback(80, 24, 100),
		}}
		state.activeSessionID = 1
		state.activeSection = sectionTerminal

		// Docked panel (Window 1) opens before any asset is chosen.
		state.showFilesPanel(&state.sessions[0])
		waitSFTP(t, state, &state.sessions[0], func(v *sftpView) bool { return !v.busy })
		if view := state.sessions[0].files; len(view.rows) == 0 || view.rows[0].entry.Name == "asset-file.txt" {
			t.Fatalf("expected initial GateShell listing on Window 1, got %+v", view.rows)
		}

		// User picks an asset in the terminal.
		if !sh.Write([]byte("1\r")) {
			t.Fatal("shell Write failed")
		}
		waitBastionShellText(t, sh, "root@vm:~#")

		// Window 2 opens a newer subsystem on the asset BEFORE Window 1 refreshes.
		w := state.newSFTPWindow(&state.sessions[0])
		w.startBrowser()
		waitSFTPTab(t, state, w, func() bool {
			return !w.view.busy && sftpRowIndexOrNegative(w.view, "asset-file.txt") >= 0
		})

		// Now Window 1 clicks Refresh: it must NOT be masked by Window 2's newer subsystem.
		state.Click(hitSFTPRefresh)
		waitSFTP(t, state, &state.sessions[0], func(v *sftpView) bool {
			return !v.busy && sftpRowIndexOrNegative(v, "asset-file.txt") >= 0
		})
	})

	t.Run("reopened docked panel still discards stale history after detached window opens", func(t *testing.T) {
		srv := startBastionTestServer(t, false, false, false)
		conn, sh := dialBastionTestConnMode(t, srv, false)
		waitBastionShellText(t, sh, "asset>")

		_, options := newWorld(t)
		options.Invalidate = func() {}
		state := newTestState(t, options)
		host := Host{ID: 1, Label: "bastion", Address: "127.0.0.1", Protocol: protocolSSH}
		state.sessions = []Session{{
			ID:      1,
			HostID:  1,
			Title:   "bastion",
			Address: srv.addr,
			host:    host,
			conn:    realConn{conn},
			phase:   sshconn.PhaseConnected,
			term:    newTerminalWithScrollback(80, 24, 100),
		}}
		state.activeSessionID = 1
		state.activeSection = sectionTerminal

		state.showFilesPanel(&state.sessions[0])
		waitSFTP(t, state, &state.sessions[0], func(v *sftpView) bool { return !v.busy })
		state.hideFilesPanel(&state.sessions[0])

		if !sh.Write([]byte("1\r")) {
			t.Fatal("shell Write failed")
		}
		waitBastionShellText(t, sh, "root@vm:~#")

		// Window 2 opens a newer primary subsystem before Window 1 reopens.
		w := state.newSFTPWindow(&state.sessions[0])
		w.startBrowser()
		waitSFTPTab(t, state, w, func() bool {
			return !w.view.busy && sftpRowIndexOrNegative(w.view, "asset-file.txt") >= 0
		})

		// Reopening Window 1 must still invalidate saved[1] from its own closed subsystem.
		state.showFilesPanel(&state.sessions[0])
		waitSFTP(t, state, &state.sessions[0], func(v *sftpView) bool {
			return !v.busy && sftpRowIndexOrNegative(v, "asset-file.txt") >= 0
		})
	})
}
