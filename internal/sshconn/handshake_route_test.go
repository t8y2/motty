package sshconn

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/crypto/ssh/knownhosts"
)

// darkRelay forwards TCP between a client and a server until it goes dark:
// from then on it reads and drops every byte in both directions and keeps the
// connections open, as a path that lost its route does. cut, when set, sees
// the server's bytes as they pass and may turn the relay dark itself.
type darkRelay struct {
	listener net.Listener
	dark     atomic.Bool
	cut      func(fromServer []byte) (forward int, goDark bool)
	mu       sync.Mutex
	sockets  []net.Conn
}

func startDarkRelay(t *testing.T, server string) *darkRelay {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	relay := &darkRelay{listener: listener}
	go func() {
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			upstream, err := net.Dial("tcp", server)
			if err != nil {
				client.Close()
				continue
			}
			relay.mu.Lock()
			relay.sockets = append(relay.sockets, client, upstream)
			relay.mu.Unlock()
			go relay.pipe(upstream, client, false)
			go relay.pipe(client, upstream, true)
		}
	}()
	t.Cleanup(func() {
		listener.Close()
		relay.mu.Lock()
		defer relay.mu.Unlock()
		for _, socket := range relay.sockets {
			socket.Close()
		}
	})
	return relay
}

func (relay *darkRelay) pipe(to, from net.Conn, fromServer bool) {
	buffer := make([]byte, 32<<10)
	for {
		n, err := from.Read(buffer)
		if n > 0 && !relay.dark.Load() {
			forward := n
			if fromServer && relay.cut != nil {
				var goDark bool
				forward, goDark = relay.cut(buffer[:n])
				if goDark {
					relay.dark.Store(true)
				}
			}
			if _, werr := to.Write(buffer[:forward]); werr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

func (relay *darkRelay) host() (string, uint16) {
	return "127.0.0.1", uint16(relay.listener.Addr().(*net.TCPAddr).Port)
}

// newKeysCut passes the server's version line and its key-exchange packets and
// turns the relay dark at the server's NEWKEYS: the client has seen the host
// key by then, and waits for a packet that never comes. With passNewKeys the
// NEWKEYS itself still passes, and the path goes dark after it: the key
// exchange is over, and the client waits for the server to accept its service
// request. The packets up to NEWKEYS are not encrypted, so their framing can
// be read.
func newKeysCut(passNewKeys bool) func([]byte) (int, bool) {
	var seen []byte // every byte of the server's so far
	offset := 0     // where the next packet starts in seen; 0 until the version line ends
	versionSeen := false
	return func(data []byte) (int, bool) {
		start := len(seen)
		seen = append(seen, data...)
		if !versionSeen {
			for index := 0; index+1 < len(seen); index++ {
				if seen[index] == '\r' && seen[index+1] == '\n' {
					versionSeen, offset = true, index+2
					break
				}
			}
			if !versionSeen {
				return len(data), false
			}
		}
		for len(seen)-offset >= 6 {
			length := int(binary.BigEndian.Uint32(seen[offset:]))
			if seen[offset+5] == msgNewKeysType {
				if !passNewKeys {
					// Forward what comes before this packet, then nothing.
					return max(offset-start, 0), true
				}
				if len(seen)-offset < 4+length {
					return len(data), false
				}
				// Forward up to the end of this packet, then nothing.
				return min(max(offset+4+length-start, 0), len(data)), true
			}
			if len(seen)-offset < 4+length {
				break
			}
			offset += 4 + length
		}
		return len(data), false
	}
}

const msgNewKeysType = 21

// silentListener accepts connections and never answers on them. heard, when
// set, is signaled (without blocking) once a client's first bytes arrive: the
// client has started its handshake. stop closes it and every connection it
// holds; a test whose jump host forwards to it calls stop first, since the jump
// waits for its forwarded connections when it stops.
func silentListener(t *testing.T, heard chan<- struct{}) (address string, stop func()) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var held []net.Conn
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			socket, err := listener.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			held = append(held, socket)
			mu.Unlock()
			go func() {
				buffer := make([]byte, 256)
				if n, _ := socket.Read(buffer); n > 0 && heard != nil {
					select {
					case heard <- struct{}{}:
					default:
					}
				}
				_, _ = io.Copy(io.Discard, socket)
			}()
		}
	}()
	var once sync.Once
	stop = func() {
		once.Do(func() {
			listener.Close()
			<-done
			mu.Lock()
			defer mu.Unlock()
			for _, socket := range held {
				socket.Close()
			}
		})
	}
	t.Cleanup(stop)
	return listener.Addr().String(), stop
}

func (h *harness) timedOut(within time.Duration) Status {
	h.t.Helper()
	started := time.Now()
	status := h.phase(PhaseFailed)
	if !errors.Is(status.Err, ErrHandshakeTimeout) {
		h.t.Fatalf("err = %v, want ErrHandshakeTimeout", status.Err)
	}
	if elapsed := time.Since(started); elapsed > within {
		h.t.Fatalf("failed after %v, want within %v", elapsed, within)
	}
	return status
}

// trustServer writes the server's host key to the connection's known_hosts, so
// the handshake passes the host key without asking.
func trustServer(t *testing.T, path string, host string, port uint16, server *testServer) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	line := knownhosts.Line([]string{knownhosts.Normalize(net.JoinHostPort(host, strconv.Itoa(int(port))))}, server.hostKey.PublicKey())
	if err := os.WriteFile(path, []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A target behind a jump host whose path goes dark once the target's handshake
// has started: the channel to the target can no longer be closed through the jump,
// so the handshake ends only because its route is closed under it.
func TestATargetBehindAJumpThatGoesDarkFailsWithinItsTimeout(t *testing.T) {
	heard := make(chan struct{}, 1)
	targetAddress, stopTarget := silentListener(t, heard)
	defer stopTarget()
	jump := startServer(t, func(server *testServer) {
		server.password = "jump-secret"
		server.direct = targetAddress
	})
	jumpHost, jumpPort := jump.host()
	relay := startDarkRelay(t, net.JoinHostPort(jumpHost, itoa(jumpPort)))
	relayHost, relayPort := relay.host()
	go func() {
		// The channel to the target is open and its handshake has begun.
		<-heard
		relay.dark.Store(true)
	}()
	targetHost, targetPortText, _ := net.SplitHostPort(targetAddress)
	targetPort, _ := strconv.Atoi(targetPortText)

	h := dial(t, jump, func(config *Config) {
		config.Host, config.Port = targetHost, uint16(targetPort)
		config.ProxyJumps = []Endpoint{{Host: relayHost, Port: relayPort, User: "bastion"}}
		config.DialTimeout = 300 * time.Millisecond
	})
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(true)
	h.phase(PhasePasswordPrompt)
	h.conn.SubmitPassword("jump-secret")
	h.timedOut(5 * time.Second)
}

// A trusted host asks nothing at the host key, so the bound still runs after
// it: a server that stops before NEWKEYS ends the handshake.
func TestAServerThatStopsAfterTheHostKeyFailsWithinItsTimeout(t *testing.T) {
	server := startServer(t, func(server *testServer) { server.password = "secret" })
	serverHost, serverPort := server.host()
	relay := startDarkRelay(t, net.JoinHostPort(serverHost, itoa(serverPort)))
	relay.cut = newKeysCut(false)
	relayHost, relayPort := relay.host()
	h := dial(t, server, func(config *Config) {
		config.Host, config.Port = relayHost, relayPort
		config.DialTimeout = 300 * time.Millisecond
		trustServer(t, config.KnownHostsPath, relayHost, relayPort, server)
	})
	status := h.timedOut(5 * time.Second)
	if status.Phase != PhaseFailed {
		t.Fatalf("phase = %v", status.Phase)
	}
}

// The user's questions are not network waits: a host-key question and a
// password answered after more than the bound still connect.
func TestPromptsAnsweredAfterTheTimeoutStillConnect(t *testing.T) {
	server := startServer(t, func(server *testServer) { server.password = "secret" })
	h := dial(t, server, func(config *Config) {
		config.DialTimeout = 200 * time.Millisecond
	})
	h.phase(PhaseHostKeyPrompt)
	time.Sleep(600 * time.Millisecond)
	h.conn.TrustHostKey(true)
	h.phase(PhasePasswordPrompt)
	time.Sleep(600 * time.Millisecond)
	h.conn.SubmitPassword("secret")
	if status := h.phase(PhaseConnected); h.conn.Client() == nil {
		t.Fatalf("connected status = %+v", status)
	}
}

// slowAgent signs only after a delay, as an agent does that waits for the user
// to touch a security key or approve the request.
type slowAgent struct {
	agent.Agent
	delay time.Duration
}

func (slow slowAgent) Sign(key ssh.PublicKey, data []byte) (*ssh.Signature, error) {
	time.Sleep(slow.delay)
	return slow.Agent.Sign(key, data)
}

// An agent that waits for the user longer than the bound is the user's time,
// not the network's: the handshake still connects.
func TestAnAgentThatWaitsForTheUserPastTheTimeoutStillConnects(t *testing.T) {
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	keyring := agent.NewKeyring()
	if err := keyring.Add(agent.AddedKey{PrivateKey: private}); err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	// t.TempDir is too long for a unix socket on macOS (104 bytes).
	dir, err := os.MkdirTemp("", "motty-agent-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "agent.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			link, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer link.Close()
				_ = agent.ServeAgent(slowAgent{Agent: keyring, delay: 600 * time.Millisecond}, link)
			}()
		}
	}()
	t.Setenv("SSH_AUTH_SOCK", "")
	server := startServer(t, func(s *testServer) { s.authorized = []ssh.PublicKey{signer.PublicKey()} })
	h := dial(t, server, func(c *Config) {
		c.Agent = true
		c.AgentAddress = path
		c.DialTimeout = 200 * time.Millisecond
	})
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	if connected := h.phase(PhaseConnected); connected.Method != "publickey" {
		t.Fatalf("connected = %+v", connected)
	}
}

// A server may stay silent during authentication for longer than the dial
// timeout once the user has answered: a push to a phone, a PAM approval. That
// is not a dark path, and the handshake waits for it.
func TestAServerSilentPastTheTimeoutAfterTheUserAnswersStillConnects(t *testing.T) {
	server := startServer(t, func(server *testServer) {
		server.interactive = func(_ ssh.ConnMetadata, challenge ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			answers, err := challenge("", "", []string{"Passcode or option (1-3): "}, []bool{true})
			if err != nil {
				return nil, err
			}
			if len(answers) != 1 || answers[0] != "1" {
				return nil, os.ErrPermission
			}
			time.Sleep(800 * time.Millisecond) // the push waits on the phone
			return nil, nil
		}
	})
	h := dial(t, server, func(config *Config) {
		config.DialTimeout = 200 * time.Millisecond
	})
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	h.phase(PhasePasswordPrompt)
	h.conn.SubmitAnswers([]string{"1"})
	if status := h.phase(PhaseConnected); h.conn.Client() == nil {
		t.Fatalf("connected status = %+v", status)
	}
}

func TestHandshakeDeadlineRestartsOnBytesAndHoldsWhilePaused(t *testing.T) {
	fired := make(chan struct{}, 1)
	deadline := armHandshakeDeadline(80*time.Millisecond, func() { fired <- struct{}{} })
	// Bytes arriving more often than the bound keep it from firing.
	for range 5 {
		time.Sleep(40 * time.Millisecond)
		deadline.heard()
	}
	select {
	case <-fired:
		t.Fatal("the bound fired while the server was answering")
	default:
	}
	// A pause holds it however long the user takes.
	resume := deadline.pause()
	time.Sleep(200 * time.Millisecond)
	select {
	case <-fired:
		t.Fatal("the bound fired while the user was asked")
	default:
	}
	resume()
	resume() // a second call is harmless
	select {
	case <-fired:
	case <-time.After(2 * time.Second):
		t.Fatal("the bound did not run again after the pause")
	}
	if !deadline.stop() {
		t.Fatal("stop does not report the fired bound")
	}
	deadline.heard() // after the end, a read costs nothing and starts nothing
}

// stalledConn is a socket on a path that stopped taking bytes: once stalled,
// every write blocks until the socket is closed, as a write does whose kernel
// buffer is full and whose peer reads nothing more.
type stalledConn struct {
	net.Conn
	stalled chan struct{}
	closed  chan struct{}
	once    sync.Once
}

func (socket *stalledConn) Write(p []byte) (int, error) {
	select {
	case <-socket.stalled:
		<-socket.closed
		return 0, net.ErrClosed
	default:
	}
	return socket.Conn.Write(p)
}

func (socket *stalledConn) Close() error {
	socket.once.Do(func() { close(socket.closed) })
	return socket.Conn.Close()
}

// The channel to a target behind a jump host cannot be closed while the jump's
// transport is stalled: closing it writes a message, and that write blocks.
// Ending a handshake closes the route first, so it never waits on that write,
// and the route's end lets the channel's own close return too.
func TestAnExpiredHandshakeClosesItsRouteBeforeAChannelOnAStalledPath(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	accepted := make(chan net.Conn, 1)
	go func() {
		if socket, err := listener.Accept(); err == nil {
			accepted <- socket
		}
	}()
	clientSide, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	serverSide := <-accepted
	defer serverSide.Close()
	path := &stalledConn{Conn: clientSide, stalled: make(chan struct{}), closed: make(chan struct{})}
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	serverConfig := &ssh.ServerConfig{NoClientAuth: true}
	serverConfig.AddHostKey(signer)
	go func() {
		server, channels, requests, err := ssh.NewServerConn(serverSide, serverConfig)
		if err != nil {
			return
		}
		defer server.Close()
		go ssh.DiscardRequests(requests)
		for request := range channels {
			channel, channelRequests, err := request.Accept()
			if err != nil {
				continue
			}
			go ssh.DiscardRequests(channelRequests)
			defer channel.Close()
		}
	}()
	jumpConn, channels, requests, err := ssh.NewClientConn(path, "jump", &ssh.ClientConfig{
		User:            "bastion",
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
	})
	if err != nil {
		t.Fatal(err)
	}
	jump := ssh.NewClient(jumpConn, channels, requests)
	defer jump.Close()
	channel, channelRequests, err := jump.OpenChannel("session", nil)
	if err != nil {
		t.Fatal(err)
	}
	go ssh.DiscardRequests(channelRequests)

	close(path.stalled)
	closing := make(chan struct{})
	go func() {
		channel.Close()
		close(closing)
	}()
	select {
	case <-closing:
		t.Fatal("closing the channel did not wait on the stalled path")
	case <-time.After(200 * time.Millisecond):
	}

	conn := &Conn{route: []interface{ Close() error }{jump}}
	abandoned := make(chan struct{})
	go func() {
		conn.abandonHandshake(channel)
		close(abandoned)
	}()
	for name, done := range map[string]chan struct{}{"the abandoned handshake": abandoned, "the channel's close": closing} {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s still waits on the stalled path", name)
		}
	}
}

// The "none" request is authentication too: a server may hold its answer while
// it waits for an approval made elsewhere. The bound has stopped by then, so a
// trusted host that answers "none" after more than the timeout still connects.
func TestAServerThatAnswersNoneAfterTheTimeoutStillConnects(t *testing.T) {
	server := startServer(t, func(server *testServer) {
		server.noneAuth = func(ssh.ConnMetadata) (*ssh.Permissions, error) {
			time.Sleep(800 * time.Millisecond) // approved on another device
			return nil, nil
		}
	})
	h := dial(t, server, func(config *Config) {
		config.DialTimeout = 200 * time.Millisecond
		trustServer(t, config.KnownHostsPath, config.Host, config.Port, server)
	})
	if status := h.phase(PhaseConnected); h.conn.Client() == nil {
		t.Fatalf("connected status = %+v", status)
	}
}

// The client's first authentication request is the write after its service
// request, which is its first write after its NEWKEYS packet, however its
// earlier writes split the stream.
func TestClientPacketsSeeTheFirstAuthenticationRequest(t *testing.T) {
	packet := func(kind byte, body int) []byte {
		payload := append([]byte{kind}, make([]byte, body)...)
		padding := 4
		frame := binary.BigEndian.AppendUint32(nil, uint32(1+len(payload)+padding))
		frame = append(frame, byte(padding))
		frame = append(frame, payload...)
		return append(frame, make([]byte, padding)...)
	}
	version := []byte("SSH-2.0-Motty\r\n")
	kex := append(append([]byte(nil), packet(20, 300)...), packet(30, 40)...)
	newKeys := packet(sshMsgNewKeys, 0)
	service, none := []byte("encrypted service request"), []byte("encrypted none request")
	early := append(append(append([]byte(nil), version...), kex...), newKeys...)

	for _, size := range []int{1, 2, 5, 7, 64, len(early)} {
		var sent clientPackets
		for offset := 0; offset < len(early); offset += size {
			if sent.authenticating(early[offset:min(offset+size, len(early))]) {
				t.Fatalf("writes of %d bytes: authentication seen at byte %d, before NEWKEYS ended", size, offset)
			}
		}
		if sent.authenticating(service) {
			t.Fatalf("writes of %d bytes: the service request was taken for authentication", size)
		}
		if !sent.authenticating(none) {
			t.Fatalf("writes of %d bytes: the none request was not seen", size)
		}
	}
	var sent clientPackets
	if sent.authenticating(append(append([]byte(nil), early...), service...)) {
		t.Fatal("NEWKEYS and the service request in one write were taken for authentication")
	}
	if !sent.authenticating(none) {
		t.Fatal("the none request after a joint write was not seen")
	}
}

// A path that goes dark once the key exchange is over leaves the client
// waiting for the server to accept its ssh-userauth service request. A server
// answers that at once, without asking anyone, so the bound still runs there
// and ends the handshake.
func TestAServerThatStopsAfterTheKeyExchangeFailsWithinItsTimeout(t *testing.T) {
	server := startServer(t, func(server *testServer) { server.password = "secret" })
	serverHost, serverPort := server.host()
	relay := startDarkRelay(t, net.JoinHostPort(serverHost, itoa(serverPort)))
	relay.cut = newKeysCut(true)
	relayHost, relayPort := relay.host()
	h := dial(t, server, func(config *Config) {
		config.Host, config.Port = relayHost, relayPort
		config.DialTimeout = 300 * time.Millisecond
		trustServer(t, config.KnownHostsPath, relayHost, relayPort, server)
	})
	h.timedOut(5 * time.Second)
}
