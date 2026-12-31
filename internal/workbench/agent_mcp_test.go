package workbench

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"motty/internal/ai/gate"
	"motty/internal/configstore"
	"motty/internal/vault"
)

// agentServer is a real SSH server on the loopback interface for the headless
// MCP server to work against. It takes one password, answers a few fixed
// commands and serves SFTP from a directory.
type agentServer struct {
	listener net.Listener
	hostKey  ssh.Signer
	password string
	root     string
	port     uint16

	mu             sync.Mutex
	connections    int // authenticated connections accepted so far
	active         int // and how many are open now
	commands       []string
	conns          []*ssh.ServerConn
	group          sync.WaitGroup
	stallSFTP      chan struct{}
	commandHandler func(ssh.Channel, string, <-chan struct{})
	refuseSFTP     bool
	shellHandler   func(ssh.Channel)
	refuseSession  atomic.Bool
	// challenge, when set, is the keyboard-interactive login in place of the
	// password callback.
	challenge func(ssh.ConnMetadata, ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error)
}

func startAgentServer(t *testing.T) *agentServer {
	return startAgentServerWith(t, nil, nil)
}

func startAgentServerWith(t *testing.T, challenge func(ssh.ConnMetadata, ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error), shellHandler func(ssh.Channel)) *agentServer {
	t.Helper()
	_, private, err := newTestEd25519()
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &agentServer{
		listener: listener, hostKey: signer, password: "pw", root: t.TempDir(),
		port: uint16(listener.Addr().(*net.TCPAddr).Port), challenge: challenge, shellHandler: shellHandler,
	}
	server.group.Add(1)
	go func() {
		defer server.group.Done()
		for {
			raw, err := listener.Accept()
			if err != nil {
				return
			}
			server.group.Add(1)
			go server.handle(raw)
		}
	}()
	t.Cleanup(func() {
		listener.Close()
		server.mu.Lock()
		conns := append([]*ssh.ServerConn(nil), server.conns...)
		server.mu.Unlock()
		for _, conn := range conns {
			conn.Close()
		}
		server.group.Wait()
	})
	return server
}

func (server *agentServer) handle(raw net.Conn) {
	defer server.group.Done()
	config := &ssh.ServerConfig{
		PasswordCallback: func(_ ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			if string(password) == server.password {
				return nil, nil
			}
			return nil, os.ErrPermission
		},
	}
	if server.challenge != nil {
		config.KeyboardInteractiveCallback = server.challenge
	}
	config.AddHostKey(server.hostKey)
	conn, channels, requests, err := ssh.NewServerConn(raw, config)
	if err != nil {
		raw.Close()
		return
	}
	server.mu.Lock()
	server.connections++
	server.active++
	server.conns = append(server.conns, conn)
	server.mu.Unlock()
	defer func() {
		conn.Close()
		server.mu.Lock()
		server.active--
		server.mu.Unlock()
	}()
	server.group.Add(1)
	go func() {
		defer server.group.Done()
		ssh.DiscardRequests(requests)
	}()
	for newChannel := range channels {
		if newChannel.ChannelType() != "session" {
			newChannel.Reject(ssh.UnknownChannelType, "no")
			continue
		}
		if server.refuseSession.Load() {
			newChannel.Reject(ssh.ResourceShortage, "session limit")
			continue
		}
		channel, sessionRequests, err := newChannel.Accept()
		if err != nil {
			continue
		}
		server.group.Add(1)
		go server.session(channel, sessionRequests)
	}
}

func (server *agentServer) session(channel ssh.Channel, requests <-chan *ssh.Request) {
	defer server.group.Done()
	defer channel.Close()
	closed := make(chan struct{})
	var running sync.WaitGroup
	for request := range requests {
		switch request.Type {
		case "pty-req":
			request.Reply(server.shellHandler != nil, nil)
		case "shell":
			if server.shellHandler == nil {
				request.Reply(false, nil)
				continue
			}
			request.Reply(true, nil)
			running.Add(1)
			go func() {
				defer running.Done()
				server.shellHandler(channel)
				channel.Close()
			}()
		case "exec":
			var payload struct{ Command string }
			if ssh.Unmarshal(request.Payload, &payload) != nil {
				request.Reply(false, nil)
				continue
			}
			request.Reply(true, nil)
			server.mu.Lock()
			server.commands = append(server.commands, payload.Command)
			server.mu.Unlock()
			running.Add(1)
			go func() {
				defer running.Done()
				server.run(channel, payload.Command, closed)
			}()
		case "subsystem":
			var payload struct{ Name string }
			if ssh.Unmarshal(request.Payload, &payload) != nil || payload.Name != "sftp" || server.refuseSFTP {
				request.Reply(false, nil)
				continue
			}
			request.Reply(true, nil)
			running.Add(1)
			go func() {
				defer running.Done()
				if server.stallSFTP != nil {
					select {
					case server.stallSFTP <- struct{}{}:
					default:
					}
					<-closed
					return
				}
				files, err := sftp.NewServer(channel, sftp.WithServerWorkingDirectory(server.root))
				if err == nil {
					_ = files.Serve()
					files.Close()
				}
			}()
		default:
			request.Reply(false, nil)
		}
	}
	close(closed)
	running.Wait()
}

func (server *agentServer) run(channel ssh.Channel, command string, closed <-chan struct{}) {
	if server.commandHandler != nil && !strings.HasPrefix(command, "printf 'kernel=") {
		server.commandHandler(channel, command, closed)
		return
	}
	status := uint32(0)
	switch command {
	case "echo hello":
		io.WriteString(channel, "hello\n")
	case "fail":
		io.WriteString(channel, "partial\n")
		io.WriteString(channel.Stderr(), "boom\n")
		status = 3
	case "hang":
		io.WriteString(channel, "started\n")
		<-closed
		return
	default:
		io.WriteString(channel, "unknown command\n")
		status = 127
	}
	channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{status}))
	channel.Close()
}

func (server *agentServer) counts() (connections, active int) {
	server.mu.Lock()
	defer server.mu.Unlock()
	return server.connections, server.active
}

// ran is the commands the tests asked for. The connection itself runs one more
// to learn what system the host is; that is not a call and is left out.
func (server *agentServer) ran() []string {
	server.mu.Lock()
	defer server.mu.Unlock()
	var asked []string
	for _, command := range server.commands {
		if !strings.HasPrefix(command, "printf 'kernel=") {
			asked = append(asked, command)
		}
	}
	return asked
}

func (server *agentServer) address() string {
	return net.JoinHostPort("127.0.0.1", strconv.Itoa(int(server.port)))
}

// agentWorld is a server, a vault holding the password for it, a file of
// trusted host keys, and the catalog of one host opened to agents.
type agentWorld struct {
	t       *testing.T
	server  *agentServer
	dir     string
	keys    *memKeys
	options AgentOptions
	catalog hostCatalog
}

func newAgentWorld(t *testing.T) *agentWorld {
	t.Helper()
	server := startAgentServer(t)
	dir := t.TempDir()
	world := &agentWorld{t: t, server: server, dir: dir, keys: &memKeys{}}
	world.options = AgentOptions{
		KnownHostsPath: filepath.Join(dir, "known_hosts"),
		StatePath:      filepath.Join(dir, "config.db"),
		AIDatabasePath: filepath.Join(dir, "ai.db"),
		VaultPath:      filepath.Join(dir, "vault.json"),
		Keystore:       world.keys,
		Idle:           time.Minute,
	}
	world.trust(server.hostKey)
	host := Host{
		ID: 1, CatalogID: "host_web", Label: "web", Address: "127.0.0.1", Port: server.port, User: "ops",
		Protocol: protocolSSH, Auth: authPassword,
	}
	world.catalog = hostCatalog{
		hosts: []Host{host}, systemUser: "tester", connectionTimeout: 5 * time.Second,
		agentHosts: map[string]bool{"host_web": true},
	}
	world.savePassword("pw")
	return world
}

// trust makes key the trusted key of the server, replacing any other.
func (world *agentWorld) trust(key ssh.Signer) {
	world.t.Helper()
	line := knownhosts.Line([]string{knownhosts.Normalize(world.server.address())}, key.PublicKey())
	if err := os.WriteFile(world.options.KnownHostsPath, []byte(line+"\n"), 0o600); err != nil {
		world.t.Fatal(err)
	}
}

func (world *agentWorld) savePassword(password string) {
	world.t.Helper()
	saved, err := vault.Open(world.options.VaultPath, world.keys)
	if err != nil {
		world.t.Fatal(err)
	}
	host, ok := world.catalog.hostByConnection("127.0.0.1", "ops", world.server.port)
	if !ok {
		world.t.Fatal("the agent test has no host for its server")
	}
	if err := saved.Set(hostSecretName(host.CatalogID, hostPasswordPart), password); err != nil {
		world.t.Fatal(err)
	}
}

func (world *agentWorld) backend() *agentBackend {
	world.t.Helper()
	backend := newAgentBackend(world.catalog, world.options.withDefaults())
	world.t.Cleanup(backend.Close)
	return backend
}

// serveAgent runs ServeAgentMCP on the given requests and returns the replies
// by request id.
func serveAgent(t *testing.T, options AgentOptions, requests ...string) map[int]string {
	t.Helper()
	var out strings.Builder
	input := strings.NewReader(strings.Join(requests, "\n") + "\n")
	if err := ServeAgentMCP(context.Background(), input, &syncWriter{writer: &out}, options); err != nil {
		t.Fatal(err)
	}
	replies := map[int]string{}
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if line == "" {
			continue
		}
		var reply struct {
			ID int `json:"id"`
		}
		if json.Unmarshal([]byte(line), &reply) != nil {
			t.Fatalf("not JSON: %q", line)
		}
		replies[reply.ID] = line
	}
	return replies
}

type syncWriter struct {
	mu     sync.Mutex
	writer io.Writer
}

func (w *syncWriter) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.writer.Write(data)
}

// saveAgentState writes the world's host into a configuration store the way the
// application does, with the host opened to agents.
func saveAgentState(t *testing.T, world *agentWorld, open bool) {
	t.Helper()
	var opened []string
	if open {
		opened = []string{"host_web"}
	}
	saveAgentHosts(t, world, []savedHost{{
		ID: "host_web", Label: "web", Address: "127.0.0.1", User: "ops", Port: world.server.port,
		savedTransport: savedTransport{Authentication: "password"},
	}}, opened)
}

func saveAgentHosts(t *testing.T, world *agentWorld, hosts []savedHost, opened []string) {
	t.Helper()
	saveAgentCatalog(t, world, savedState{Hosts: hosts, AgentHosts: opened})
}

func saveAgentCatalog(t *testing.T, world *agentWorld, saved savedState) {
	t.Helper()
	entries, local, _, err := splitState(saved, newConfigBase(), nil)
	if err != nil {
		t.Fatal(err)
	}
	config, err := configstore.Open(world.options.StatePath, configFormat)
	if err != nil {
		t.Fatal(err)
	}
	defer config.Close()
	if _, err := config.Commit(configstore.Change{Put: entries, Local: map[string][]byte{localKey: local}}); err != nil {
		t.Fatal(err)
	}
}

func newTestEd25519() (ed25519.PublicKey, ed25519.PrivateKey, error) {
	return ed25519.GenerateKey(rand.Reader)
}

func newTestSigner(t *testing.T) ssh.Signer {
	t.Helper()
	_, private, err := newTestEd25519()
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	return signer
}

// grantForTest publishes mode with the command-line transfer roots, as a read
// of ai.db would.
func (b *agentBackend) grantForTest(mode gate.Mode) {
	b.accessMu.Lock()
	defer b.accessMu.Unlock()
	b.applyAccessLocked(&agentAccess{mode: mode, roots: b.commandRoots})
}

// Cancellation can arrive either during the grant read or after that read
// succeeded, while loading the catalog. Only confirmed revocations may stop
// work owned by other calls. A new grant must wait for a complete refresh.
func TestAgentCanceledPermissionRefresh(t *testing.T) {
	for _, tc := range []struct {
		name     string
		protocol hostProtocol
		token    string
	}{
		{"FTP", protocolFTP, ""},
		{"SSH", protocolSSH, ""},
		{"Web", protocolSSH, "test-token"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newAgentWorld(t)
			saveAgentState(t, w, true)
			w.options.webToken = tc.token
			w.catalog.hosts = []Host{
				{ID: 1, CatalogID: "keep", Protocol: tc.protocol},
				{ID: 2, CatalogID: "revoke", Protocol: tc.protocol},
				{ID: 3, CatalogID: "new", Protocol: tc.protocol},
			}
			w.catalog.agentHosts = map[string]bool{"keep": true, "revoke": true}
			b := w.backend()
			transfer := func(id string) context.Context {
				ctx, cancel := context.WithCancel(t.Context())
				t.Cleanup(cancel)
				b.transfers = append(b.transfers, &agentTransfer{value: gate.Transfer{Session: id}, protocol: tc.protocol, cancel: cancel})
				return ctx
			}
			keep, revoke := transfer("keep"), transfer("revoke")
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			apply := func(grants agentGrants, readErr error) {
				t.Helper()
				b.refreshMu.Lock()
				dropped, err := b.applyAgentGrantsLocked(ctx, grants, readErr)
				b.refreshMu.Unlock()
				b.finishClosing(dropped)
				if !errors.Is(err, ctx.Err()) {
					t.Errorf("refresh returned %v, want %v", err, ctx.Err())
				}
			}
			apply(agentGrants{}, ctx.Err())
			if keep.Err() != nil || revoke.Err() != nil {
				t.Error("canceled grant read interrupted another call")
			}
			ids := []string{"keep", "new"}
			grants := agentGrants{SSH: ids}
			if tc.protocol == protocolFTP {
				grants = agentGrants{FTP: ids}
			}
			apply(grants, nil)
			view := b.snapshot()
			if keep.Err() != nil || revoke.Err() == nil || !view.agentHosts["keep"] || view.agentHosts["revoke"] || view.agentHosts["new"] {
				t.Fatalf("catalog canceled: grants=%v, kept transfer=%v, revoked transfer=%v", view.agentHosts, keep.Err(), revoke.Err())
			}
		})
	}
}
