package websession

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"motty/internal/sshconn"
)

// fakeSSH is a minimal loopback SSH server for the session protocol tests:
// password authentication, direct-tcpip, remote forwarding, a pty shell that
// echoes input, exec/stream commands and SFTP over a temporary directory.
type fakeSSH struct {
	dir      string
	listener net.Listener
	port     uint16
	closing  chan struct{}
	once     sync.Once
}

func startFakeSSH(t *testing.T) *fakeSSH {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	config := &ssh.ServerConfig{
		PasswordCallback: func(meta ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			if meta.User() == "user" && string(password) == "secret" {
				return nil, nil
			}
			return nil, errors.New("denied")
		},
	}
	config.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := uint16(listener.Addr().(*net.TCPAddr).Port)
	server := &fakeSSH{dir: t.TempDir(), listener: listener, port: port, closing: make(chan struct{})}
	go server.serve(config)
	t.Cleanup(server.close)
	return server
}

func (server *fakeSSH) close() {
	server.once.Do(func() {
		close(server.closing)
		_ = server.listener.Close()
	})
}

func (server *fakeSSH) serve(config *ssh.ServerConfig) {
	for {
		tcp, err := server.listener.Accept()
		if err != nil {
			return
		}
		go func() {
			conn, chans, reqs, err := ssh.NewServerConn(tcp, config)
			if err != nil {
				_ = tcp.Close()
				return
			}
			defer conn.Close()
			go server.handleGlobal(conn, reqs)
			for channel := range chans {
				go server.handleChannel(channel)
			}
		}()
	}
}

func (server *fakeSSH) handleGlobal(conn *ssh.ServerConn, requests <-chan *ssh.Request) {
	var mu sync.Mutex
	listeners := map[string]net.Listener{}
	for request := range requests {
		switch request.Type {
		case "tcpip-forward":
			var payload struct {
				Addr string
				Port uint32
			}
			if ssh.Unmarshal(request.Payload, &payload) != nil {
				if request.WantReply {
					_ = request.Reply(false, nil)
				}
				continue
			}
			host := payload.Addr
			if host == "" {
				host = "127.0.0.1"
			}
			listener, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(int(payload.Port))))
			if err != nil {
				if request.WantReply {
					_ = request.Reply(false, nil)
				}
				continue
			}
			port := uint32(listener.Addr().(*net.TCPAddr).Port)
			key := net.JoinHostPort(host, strconv.Itoa(int(port)))
			mu.Lock()
			listeners[key] = listener
			mu.Unlock()
			var reply []byte
			if payload.Port == 0 {
				reply = ssh.Marshal(struct{ Port uint32 }{port})
			}
			if request.WantReply {
				_ = request.Reply(true, reply)
			}
			go server.acceptForwarded(conn, listener, host, port)
		case "cancel-tcpip-forward":
			var payload struct {
				Addr string
				Port uint32
			}
			if ssh.Unmarshal(request.Payload, &payload) == nil {
				key := net.JoinHostPort(payload.Addr, strconv.Itoa(int(payload.Port)))
				mu.Lock()
				listener := listeners[key]
				delete(listeners, key)
				mu.Unlock()
				if listener != nil {
					_ = listener.Close()
				}
				if request.WantReply {
					_ = request.Reply(true, nil)
				}
				continue
			}
			if request.WantReply {
				_ = request.Reply(false, nil)
			}
		default:
			if request.WantReply {
				_ = request.Reply(false, nil)
			}
		}
	}
}

func (server *fakeSSH) acceptForwarded(conn *ssh.ServerConn, listener net.Listener, host string, port uint32) {
	for {
		local, err := listener.Accept()
		if err != nil {
			return
		}
		go func(local net.Conn) {
			defer local.Close()
			originHost, originPort := splitHostPort(local.RemoteAddr())
			payload := ssh.Marshal(struct {
				Addr       string
				Port       uint32
				OriginAddr string
				OriginPort uint32
			}{host, port, originHost, uint32(originPort)})
			channel, requests, err := conn.OpenChannel("forwarded-tcpip", payload)
			if err != nil {
				return
			}
			go ssh.DiscardRequests(requests)
			bridge(local, channel)
		}(local)
	}
}

func splitHostPort(addr net.Addr) (string, int) {
	host, portText, err := net.SplitHostPort(addr.String())
	if err != nil {
		return "127.0.0.1", 0
	}
	port, _ := strconv.Atoi(portText)
	return host, port
}

func bridge(left io.ReadWriteCloser, right io.ReadWriteCloser) {
	var group sync.WaitGroup
	group.Add(2)
	go func() {
		defer group.Done()
		_, _ = io.Copy(left, right)
		_ = left.Close()
	}()
	go func() {
		defer group.Done()
		_, _ = io.Copy(right, left)
		_ = right.Close()
	}()
	group.Wait()
}

func (server *fakeSSH) handleChannel(newChannel ssh.NewChannel) {
	switch newChannel.ChannelType() {
	case "session":
		channel, requests, err := newChannel.Accept()
		if err != nil {
			return
		}
		go server.handleSession(channel, requests)
	case "direct-tcpip":
		var payload struct {
			Host       string
			Port       uint32
			OriginHost string
			OriginPort uint32
		}
		if ssh.Unmarshal(newChannel.ExtraData(), &payload) != nil {
			_ = newChannel.Reject(ssh.ConnectionFailed, "bad payload")
			return
		}
		target, err := net.DialTimeout("tcp", net.JoinHostPort(payload.Host, strconv.Itoa(int(payload.Port))), 3*time.Second)
		if err != nil {
			_ = newChannel.Reject(ssh.ConnectionFailed, err.Error())
			return
		}
		channel, requests, err := newChannel.Accept()
		if err != nil {
			_ = target.Close()
			return
		}
		go ssh.DiscardRequests(requests)
		go func() {
			defer target.Close()
			bridge(target, channel)
		}()
	default:
		_ = newChannel.Reject(ssh.UnknownChannelType, "unsupported")
	}
}

func (server *fakeSSH) handleSession(channel ssh.Channel, requests <-chan *ssh.Request) {
	for request := range requests {
		reply := func(ok bool) {
			if request.WantReply {
				_ = request.Reply(ok, nil)
			}
		}
		switch request.Type {
		case "pty-req", "env", "window-change":
			reply(true)
		case "shell":
			reply(true)
			go func() {
				_, _ = io.Copy(channel, channel)
				_ = channel.Close()
			}()
		case "subsystem":
			var payload struct{ Name string }
			if ssh.Unmarshal(request.Payload, &payload) == nil && payload.Name == "sftp" {
				reply(true)
				server, err := sftp.NewServer(channel, sftp.WithServerWorkingDirectory(server.dir))
				if err != nil {
					_ = channel.Close()
					return
				}
				go func() {
					_ = server.Serve()
					_ = server.Close()
					_ = channel.Close()
				}()
			} else {
				reply(false)
			}
		case "exec":
			var payload struct{ Command string }
			if ssh.Unmarshal(request.Payload, &payload) != nil {
				reply(false)
				continue
			}
			reply(true)
			go func() {
				if strings.HasPrefix(payload.Command, "sudo -S -p ") {
					_, _ = io.WriteString(channel.Stderr(), "motty-sudo-ready:")
					input, _ := io.ReadAll(channel)
					if len(input) > 0 {
						_, _ = io.WriteString(channel, "sudo-stdin:"+string(input)+"\n")
					} else {
						_, _ = io.WriteString(channel, "sudo:"+payload.Command+"\n")
					}
				} else if payload.Command == "echo-stdin" {
					input, _ := io.ReadAll(channel)
					_, _ = io.WriteString(channel, "stdin:"+string(input)+"\n")
				} else if payload.Command == "oversized-line" {
					_, _ = io.WriteString(channel, strings.Repeat("x", (16<<10)+1)+"\nafter oversized line\n")
				} else {
					_, _ = io.WriteString(channel, "ran:"+payload.Command+"\n")
				}
				_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
				_ = channel.Close()
			}()
		default:
			reply(false)
		}
	}
}

// testClient is a synchronous protocol peer for the server tests.
type testClient struct {
	t        *testing.T
	ws       *websocket.Conn
	framer   *Framer
	tunnelID string

	mu          sync.Mutex
	nextID      uint64
	replies     map[uint64]chan Envelope
	data        map[uint32]chan []byte
	pendingData map[uint32][][]byte
	dones       map[uint32]chan error
	pendingDone map[uint32]*WireError
	doneSet     map[uint32]bool
	events      chan Envelope
	closed      chan struct{}
}

func newTestClient(t *testing.T, url string) *testClient {
	t.Helper()
	ws, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &testClient{
		t:           t,
		ws:          ws,
		framer:      NewFramer(&wsStream{conn: ws}),
		replies:     map[uint64]chan Envelope{},
		data:        map[uint32]chan []byte{},
		pendingData: map[uint32][][]byte{},
		dones:       map[uint32]chan error{},
		pendingDone: map[uint32]*WireError{},
		doneSet:     map[uint32]bool{},
		events:      make(chan Envelope, 1024),
		closed:      make(chan struct{}),
	}
	go client.readLoop()
	t.Cleanup(func() { _ = ws.Close() })
	return client
}

func (client *testClient) readLoop() {
	defer close(client.closed)
	for {
		envelope, err := client.framer.ReadFrame(client.onData)
		if err != nil {
			return
		}
		if envelope.Event == EventStreamDone {
			var done StreamDoneEvent
			if json.Unmarshal(envelope.Data, &done) == nil {
				client.mu.Lock()
				ch := client.dones[done.Stream]
				if ch == nil {
					client.pendingDone[done.Stream] = done.Error
					client.doneSet[done.Stream] = true
				}
				client.mu.Unlock()
				if ch != nil {
					client.deliverDone(done.Stream, done.Error)
				}
			}
			continue
		}
		if envelope.Event != "" {
			client.events <- envelope
			continue
		}
		if envelope.ID == 0 {
			continue
		}
		client.mu.Lock()
		ch := client.replies[envelope.ID]
		delete(client.replies, envelope.ID)
		client.mu.Unlock()
		if ch != nil {
			ch <- envelope
		}
	}
}

func (client *testClient) deliverDone(id uint32, wire *WireError) {
	client.mu.Lock()
	ch := client.dones[id]
	delete(client.dones, id)
	client.mu.Unlock()
	if ch != nil {
		ch <- DecodeError(wire)
	}
}

func (client *testClient) onData(id uint32, data []byte) {
	client.mu.Lock()
	ch := client.data[id]
	if ch == nil {
		client.pendingData[id] = append(client.pendingData[id], append([]byte(nil), data...))
	}
	client.mu.Unlock()
	if ch != nil {
		ch <- append([]byte(nil), data...)
	}
}

func (client *testClient) stream(id uint32) (chan []byte, chan error) {
	client.mu.Lock()
	dataCh, ok := client.data[id]
	if !ok {
		dataCh = make(chan []byte, 4096)
		client.data[id] = dataCh
		for _, chunk := range client.pendingData[id] {
			dataCh <- chunk
		}
		delete(client.pendingData, id)
	}
	doneCh := make(chan error, 1)
	if client.doneSet[id] {
		doneCh <- DecodeError(client.pendingDone[id])
		delete(client.pendingDone, id)
		delete(client.doneSet, id)
	} else {
		client.dones[id] = doneCh
	}
	client.mu.Unlock()
	return dataCh, doneCh
}

func (client *testClient) call(op string, args any) (json.RawMessage, error) {
	client.t.Helper()
	var payload []byte
	if args != nil {
		var err error
		payload, err = json.Marshal(args)
		if err != nil {
			client.t.Fatal(err)
		}
	}
	client.mu.Lock()
	client.nextID++
	id := client.nextID
	reply := make(chan Envelope, 1)
	client.replies[id] = reply
	client.mu.Unlock()
	if err := client.framer.WriteJSON(Envelope{ID: id, Op: op, Args: payload}); err != nil {
		client.t.Fatal(err)
	}
	select {
	case envelope := <-reply:
		return envelope.Result, DecodeError(envelope.Error)
	case <-time.After(5 * time.Second):
		client.t.Fatalf("timed out waiting for %s", op)
		return nil, nil
	}
}

func (client *testClient) send(op string, args any) {
	var payload []byte
	if args != nil {
		payload, _ = json.Marshal(args)
	}
	if err := client.framer.WriteJSON(Envelope{Op: op, Args: payload}); err != nil {
		client.t.Fatal(err)
	}
}

func (client *testClient) nextEvent(t *testing.T, match string) Envelope {
	t.Helper()
	for {
		select {
		case envelope := <-client.events:
			if envelope.Event == match {
				return envelope
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for event %s", match)
		}
	}
}

func (client *testClient) connect(t *testing.T, port uint16) {
	t.Helper()
	config := Config{
		Host: "127.0.0.1", Port: port, User: "user",
		IdentityFiles: []string{},
		Authentication: []AuthEntry{{
			Endpoint:       sshconn.Endpoint{Host: "127.0.0.1", Port: port, User: "user"},
			Authentication: sshconn.Authentication{Methods: sshconn.AuthPassword},
		}},
	}
	raw, err := client.call("connect", ConnectArgs{Config: config})
	if err != nil {
		t.Fatal(err)
	}
	var connected ConnectResult
	if err := json.Unmarshal(raw, &connected); err != nil || connected.ID == "" {
		t.Fatalf("connect result = %s, %v", raw, err)
	}
	client.tunnelID = connected.ID
	deadline := time.After(5 * time.Second)
	for {
		select {
		case envelope := <-client.events:
			if envelope.Event != EventStatus {
				continue
			}
			var status Status
			if json.Unmarshal(envelope.Data, &status) != nil {
				continue
			}
			switch status.Phase {
			case sshconn.PhaseHostKeyPrompt:
				client.send("trust", ActionArgs{Save: false})
			case sshconn.PhasePasswordPrompt:
				client.send("submit_password", ActionArgs{Password: "secret"})
			case sshconn.PhaseConnected:
				return
			case sshconn.PhaseFailed:
				t.Fatalf("connection failed: %v", DecodeError(status.Err))
			}
		case <-deadline:
			t.Fatal("timed out connecting")
		}
	}
}

func TestStreamCommandLongLines(t *testing.T) {
	sshServer := startFakeSSH(t)
	service := &Service{
		Upgrader:       &websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }},
		KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts"),
	}
	httpServer := httptest.NewServer(service)
	defer httpServer.Close()
	client := newTestClient(t, "ws"+strings.TrimPrefix(httpServer.URL, "http")+"/session")
	client.connect(t, sshServer.port)

	for _, tc := range []struct {
		name string
		skip bool
	}{
		{name: "strict"},
		{name: "skip", skip: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := client.call("stream_command", StreamCommandArgs{
				Command: "oversized-line", Limit: 16 << 10, SkipLongLines: tc.skip,
			})
			if err != nil {
				t.Fatal(err)
			}
			var open StreamOpenResult
			if err := json.Unmarshal(raw, &open); err != nil {
				t.Fatal(err)
			}
			data, done := client.stream(open.Stream)
			select {
			case err := <-done:
				if !tc.skip {
					if !errors.Is(err, sshconn.ErrCommandOutputTooLarge) {
						t.Fatalf("stream error = %v, want %v", err, sshconn.ErrCommandOutputTooLarge)
					}
					return
				}
				if err != nil {
					t.Fatalf("stream error after skipping oversized line: %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for stream done")
			}
			select {
			case line := <-data:
				if string(line) != "after oversized line\n" {
					t.Fatalf("streamed line = %q (%d bytes)", line[:min(len(line), 32)], len(line))
				}
			default:
				t.Fatal("missing output after oversized line")
			}
			if len(data) != 0 {
				t.Fatal("unexpected additional streamed output")
			}
		})
	}
}

func TestStreamCommandFeedsInput(t *testing.T) {
	sshServer := startFakeSSH(t)
	service := &Service{
		Upgrader:       &websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }},
		KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts"),
	}
	httpServer := httptest.NewServer(service)
	defer httpServer.Close()
	client := newTestClient(t, "ws"+strings.TrimPrefix(httpServer.URL, "http")+"/session")
	client.connect(t, sshServer.port)

	raw, err := client.call("stream_command", StreamCommandArgs{
		Command: "echo-stdin", Input: []byte("payload"), Limit: 4096,
	})
	if err != nil {
		t.Fatal(err)
	}
	var open StreamOpenResult
	if err := json.Unmarshal(raw, &open); err != nil {
		t.Fatal(err)
	}
	data, done := client.stream(open.Stream)
	select {
	case line := <-data:
		if string(line) != "stdin:payload\n" {
			t.Fatalf("streamed line = %q, want the stdin payload", line)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for streamed line")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("stream_command error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for stream done")
	}
}

func TestSessionProtocolRoundTrip(t *testing.T) {
	sshServer := startFakeSSH(t)
	service := &Service{
		Upgrader:       &websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }},
		KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts"),
	}
	httpServer := httptest.NewServer(service)
	defer httpServer.Close()
	url := "ws" + strings.TrimPrefix(httpServer.URL, "http") + "/session"
	client := newTestClient(t, url)
	client.connect(t, sshServer.port)

	// Exec and RunCommand.
	raw, err := client.call("exec", ExecArgs{Command: "echo hi", Limit: 4096})
	if err != nil {
		t.Fatal(err)
	}
	var execResult ExecResult
	if err := json.Unmarshal(raw, &execResult); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(execResult.Output), "ran:echo hi") {
		t.Fatalf("exec output = %q", execResult.Output)
	}
	raw, err = client.call("run_command", ExecArgs{Command: "whoami", Limit: 4096})
	if err != nil {
		t.Fatal(err)
	}
	var runResult RunCommandResult
	if err := json.Unmarshal(raw, &runResult); err != nil {
		t.Fatal(err)
	}
	if string(runResult.Output) != "ran:whoami\n" {
		t.Fatalf("run_command output = %q", runResult.Output)
	}

	// StreamCommand delivers lines and then a done event.
	raw, err = client.call("stream_command", StreamCommandArgs{Command: "list", Limit: 4096})
	if err != nil {
		t.Fatal(err)
	}
	var streamOpen StreamOpenResult
	if err := json.Unmarshal(raw, &streamOpen); err != nil {
		t.Fatal(err)
	}
	streamData, streamDone := client.stream(streamOpen.Stream)
	select {
	case line := <-streamData:
		if string(line) != "ran:list\n" {
			t.Fatalf("streamed line = %q", line)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for streamed line")
	}
	select {
	case err := <-streamDone:
		if err != nil {
			t.Fatalf("stream_command error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for stream done")
	}

	// Interactive shell: input is echoed and the pump carries output bytes.
	raw, err = client.call("open_shell", OpenShellArgs{Config: ShellConfig{Cols: 80, Rows: 24}})
	if err != nil {
		t.Fatal(err)
	}
	var shellOpen OpenShellResult
	if err := json.Unmarshal(raw, &shellOpen); err != nil {
		t.Fatal(err)
	}
	shellData, _ := client.stream(shellOpen.ID)
	if err := client.framer.WriteData(shellOpen.ID, []byte("hello shell\n")); err != nil {
		t.Fatal(err)
	}
	select {
	case data := <-shellData:
		if string(data) != "hello shell\n" {
			t.Fatalf("shell echoed %q", data)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for shell output")
	}
	client.send(OpStreamClose, ShellIDArgs{ID: shellOpen.ID})

	// SFTP: list, write, read back and stat a file in the test server's folder.
	raw, err = client.call("open_sftp", OpenSftpArgs{})
	if err != nil {
		t.Fatal(err)
	}
	var sftpOpen OpenSftpResult
	if err := json.Unmarshal(raw, &sftpOpen); err != nil {
		t.Fatal(err)
	}
	raw, err = client.call("sftp_getwd", SftpPathArgs{ID: sftpOpen.ID})
	if err != nil {
		t.Fatal(err)
	}
	var cwd SftpPathResult
	if err := json.Unmarshal(raw, &cwd); err != nil {
		t.Fatal(err)
	}
	filePath := filepath.Join(cwd.Path, "hello.txt")
	raw, err = client.call("sftp_open_transfer", SftpOpenFileArgs{ID: sftpOpen.ID, Path: filePath, Flags: os.O_WRONLY | os.O_CREATE | os.O_TRUNC})
	if err != nil {
		t.Fatal(err)
	}
	var writeHandle OpenSftpResult
	if err := json.Unmarshal(raw, &writeHandle); err != nil {
		t.Fatal(err)
	}
	if _, err := client.call("sftp_write", SftpWriteArgs{Handle: writeHandle.ID, Data: []byte("hello sftp")}); err != nil {
		t.Fatal(err)
	}
	if _, err := client.call("sftp_close_file", SftpFileArgs{Handle: writeHandle.ID}); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filePath); err != nil || string(data) != "hello sftp" {
		t.Fatalf("server file = %q, %v", data, err)
	}
	raw, err = client.call("sftp_open_transfer", SftpOpenFileArgs{ID: sftpOpen.ID, Path: filePath, Flags: os.O_RDONLY})
	if err != nil {
		t.Fatal(err)
	}
	var readHandle OpenSftpResult
	if err := json.Unmarshal(raw, &readHandle); err != nil {
		t.Fatal(err)
	}
	raw, err = client.call("sftp_read", SftpReadArgs{Handle: readHandle.ID, Length: 64})
	if err != nil {
		t.Fatal(err)
	}
	var readResult SftpReadResult
	if err := json.Unmarshal(raw, &readResult); err != nil {
		t.Fatal(err)
	}
	if string(readResult.Data) != "hello sftp" {
		t.Fatalf("read back %q", readResult.Data)
	}
	if _, err := client.call("sftp_close_file", SftpFileArgs{Handle: readHandle.ID}); err != nil {
		t.Fatal(err)
	}
	raw, err = client.call("sftp_stat", SftpPathArgs{ID: sftpOpen.ID, Path: filePath})
	if err != nil {
		t.Fatal(err)
	}
	var info SftpInfoResult
	if err := json.Unmarshal(raw, &info); err != nil {
		t.Fatal(err)
	}
	if info.Info == nil || info.Info.Size != int64(len("hello sftp")) || info.Info.IsDir {
		t.Fatalf("stat = %+v", info.Info)
	}

	// Direct-tcpip: a stream echoes bytes through the SSH server.
	echoListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echoListener.Close()
	go func() {
		conn, err := echoListener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = io.Copy(conn, conn)
	}()
	raw, err = client.call("dial", DialArgs{Network: "tcp", Address: echoListener.Addr().String()})
	if err != nil {
		t.Fatal(err)
	}
	var dialOpen StreamOpenResult
	if err := json.Unmarshal(raw, &dialOpen); err != nil {
		t.Fatal(err)
	}
	dialData, dialDone := client.stream(dialOpen.Stream)
	if err := client.framer.WriteData(dialOpen.Stream, []byte("ping")); err != nil {
		t.Fatal(err)
	}
	select {
	case data := <-dialData:
		if string(data) != "ping" {
			t.Fatalf("dial echoed %q", data)
		}
	case err := <-dialDone:
		t.Fatalf("dial stream ended early: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for dial echo")
	}
	client.send(OpStreamClose, ShellIDArgs{ID: dialOpen.Stream})

	// Remote forwarding: listen on the SSH server, accept a stream and carry
	// bytes both ways.
	raw, err = client.call("listen", ListenArgs{Network: "tcp", Address: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	var listenResult ListenResult
	if err := json.Unmarshal(raw, &listenResult); err != nil {
		t.Fatal(err)
	}
	outside, err := net.DialTimeout("tcp", listenResult.Address, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer outside.Close()
	acceptEvent := client.nextEvent(t, EventAccept)
	var accept AcceptEvent
	if err := json.Unmarshal(acceptEvent.Data, &accept); err != nil {
		t.Fatal(err)
	}
	if accept.Listener != listenResult.Listener {
		t.Fatalf("accept listener = %d, want %d", accept.Listener, listenResult.Listener)
	}
	acceptedData, _ := client.stream(accept.Stream)
	if _, err := outside.Write([]byte("in")); err != nil {
		t.Fatal(err)
	}
	select {
	case data := <-acceptedData:
		if string(data) != "in" {
			t.Fatalf("forwarded inbound = %q", data)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for forwarded inbound bytes")
	}
	if err := client.framer.WriteData(accept.Stream, []byte("out")); err != nil {
		t.Fatal(err)
	}
	buffer := make([]byte, 3)
	if _, err := io.ReadFull(outside, buffer); err != nil || string(buffer) != "out" {
		t.Fatalf("forwarded outbound = %q, %v", buffer, err)
	}
	client.send(OpStreamClose, ShellIDArgs{ID: listenResult.Listener})
	client.send(OpStreamClose, ShellIDArgs{ID: accept.Stream})
}

func TestSessionShareKeepsTransportAfterOwnerLeaves(t *testing.T) {
	sshServer := startFakeSSH(t)
	service := &Service{
		Upgrader:       &websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }},
		KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts"),
	}
	httpServer := httptest.NewServer(service)
	defer httpServer.Close()
	url := "ws" + strings.TrimPrefix(httpServer.URL, "http") + "/session"

	owner := newTestClient(t, url)
	owner.connect(t, sshServer.port)
	raw, err := owner.call("share", nil)
	if err != nil {
		t.Fatalf("share: %v", err)
	}
	var shared ShareResult
	if err := json.Unmarshal(raw, &shared); err != nil || shared.Token == "" {
		t.Fatalf("share result = %+v, %v", shared, err)
	}
	// A token is one-time: a second attach must fail.
	extra := newTestClient(t, url)
	if _, err := extra.call("attach_share", AttachShareArgs{Token: shared.Token}); err != nil {
		t.Fatalf("first attach: %v", err)
	}
	third := newTestClient(t, url)
	if _, err := third.call("attach_share", AttachShareArgs{Token: shared.Token}); err == nil {
		t.Fatal("reused share token was accepted")
	}

	// The owner tab lets go; the borrowed tab keeps its shell on the shared
	// transport, as sshconn.Share promises.
	_ = owner.ws.Close()
	connected := extra.nextEvent(t, EventStatus)
	var status Status
	if err := json.Unmarshal(connected.Data, &status); err != nil || status.Phase != sshconn.PhaseConnected {
		t.Fatalf("shared status = %+v, %v", status, err)
	}
	raw, err = extra.call("open_shell", OpenShellArgs{Config: ShellConfig{Cols: 80, Rows: 24}})
	if err != nil {
		t.Fatalf("open shell on shared transport: %v", err)
	}
	var shell OpenShellResult
	if err := json.Unmarshal(raw, &shell); err != nil {
		t.Fatal(err)
	}
	shellData, _ := extra.stream(shell.ID)
	if err := extra.framer.WriteData(shell.ID, []byte("still here\n")); err != nil {
		t.Fatal(err)
	}
	select {
	case data := <-shellData:
		if string(data) != "still here\n" {
			t.Fatalf("shared shell echoed %q", data)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for shared shell output")
	}
	extra.send(OpStreamClose, ShellIDArgs{ID: shell.ID})

	// Shell-integration probes and the exported trace are served, not rejected
	// as unknown operations.
	if _, err := extra.call("probe_shell", nil); err != nil && strings.Contains(err.Error(), "unknown operation") {
		t.Fatalf("probe_shell: %v", err)
	}
	if _, err := extra.call("upload_integration", UploadIntegrationArgs{
		ShellPath: "/bin/ash",
		Token:     "0123456789abcdef",
	}); !errors.Is(err, sshconn.ErrIntegrationUnsupported) {
		t.Fatalf("upload_integration(/bin/ash) err = %v, want %v", err, sshconn.ErrIntegrationUnsupported)
	}
	if _, err := extra.call("debug_trace", nil); err != nil {
		t.Fatalf("debug_trace: %v", err)
	}
}

func TestServiceDialTunnelUsesLiveSession(t *testing.T) {
	sshServer := startFakeSSH(t)
	service := &Service{
		Upgrader:       &websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }},
		KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts"),
	}
	httpServer := httptest.NewServer(service)
	defer httpServer.Close()
	client := newTestClient(t, "ws"+strings.TrimPrefix(httpServer.URL, "http")+"/session")
	client.connect(t, sshServer.port)

	echo, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	go func() {
		conn, err := echo.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = io.Copy(conn, conn)
	}()
	tunnel, err := service.DialTunnel(context.Background(), client.tunnelID, "", "tcp", echo.Addr().String())
	if err != nil {
		t.Fatalf("DialTunnel: %v", err)
	}
	defer tunnel.Close()
	if _, err := tunnel.Write([]byte("via")); err != nil {
		t.Fatal(err)
	}
	buffer := make([]byte, 3)
	if _, err := io.ReadFull(tunnel, buffer); err != nil || string(buffer) != "via" {
		t.Fatalf("tunnel echo = %q, %v", buffer, err)
	}
	if _, err := service.DialTunnel(context.Background(), "missing", "", "tcp", echo.Addr().String()); err == nil {
		t.Fatal("DialTunnel accepted an unknown session")
	}
}

func TestDialDirectStreamsFromRelayWithoutSSHAndHonorsAllowDial(t *testing.T) {
	service := &Service{
		Upgrader:       &websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }},
		KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts"),
	}
	httpServer := httptest.NewServer(service)
	defer httpServer.Close()
	client := newTestClient(t, "ws"+strings.TrimPrefix(httpServer.URL, "http")+"/session")

	echo, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	go func() {
		for {
			conn, err := echo.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(conn)
		}
	}()
	raw, err := client.call("dial_direct", DialArgs{Network: "tcp", Address: echo.Addr().String()})
	if err != nil {
		t.Fatalf("dial_direct: %v", err)
	}
	var opened StreamOpenResult
	if err := json.Unmarshal(raw, &opened); err != nil {
		t.Fatal(err)
	}
	data, done := client.stream(opened.Stream)
	if err := client.framer.WriteData(opened.Stream, []byte("direct")); err != nil {
		t.Fatal(err)
	}
	select {
	case chunk := <-data:
		if string(chunk) != "direct" {
			t.Fatalf("direct echo = %q", chunk)
		}
	case err := <-done:
		t.Fatalf("direct stream ended early: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for direct echo")
	}
	client.send(OpStreamClose, ShellIDArgs{ID: opened.Stream})

	service.AllowDial = func(_, address string) bool { return address == "allowed.example:80" }
	if _, err := client.call("dial_direct", DialArgs{Network: "tcp", Address: echo.Addr().String()}); err == nil {
		t.Fatal("dial_direct ignored AllowDial")
	}
}

func TestSudoDispatchWithEmptyPassword(t *testing.T) {
	sshServer := startFakeSSH(t)
	service := &Service{
		Upgrader:       &websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }},
		KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts"),
	}
	httpServer := httptest.NewServer(service)
	defer httpServer.Close()
	client := newTestClient(t, "ws"+strings.TrimPrefix(httpServer.URL, "http")+"/session")
	client.connect(t, sshServer.port)

	// run_command with Sudo: true and empty password uses RunSudoCommandInput.
	raw, err := client.call("run_command", ExecArgs{
		Command: "exec /bin/sh -s", Input: []byte("details"), Sudo: true, Limit: 4096,
	})
	if err != nil {
		t.Fatalf("run_command sudo stdin: %v", err)
	}
	var runResult RunCommandResult
	if err := json.Unmarshal(raw, &runResult); err != nil {
		t.Fatal(err)
	}
	if string(runResult.Output) != "sudo-stdin:details\n" {
		t.Fatalf("run_command output = %q, want sudo-stdin:details\\n", runResult.Output)
	}

	// stream_command covers sudo+input, sudo+no-input, sudo+SkipLongLines, and fails closed on sudo+input+SkipLongLines.
	streamCall := func(args StreamCommandArgs) (string, error) {
		raw, err := client.call("stream_command", args)
		if err != nil {
			return "", err
		}
		var open StreamOpenResult
		if err := json.Unmarshal(raw, &open); err != nil {
			t.Fatal(err)
		}
		data, done := client.stream(open.Stream)
		var out strings.Builder
		for {
			select {
			case chunk := <-data:
				out.Write(chunk)
			case err := <-done:
				for len(data) > 0 {
					out.Write(<-data)
				}
				return out.String(), err
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for stream_command")
			}
		}
	}

	if got, err := streamCall(StreamCommandArgs{
		Command: "exec /bin/sh -s", Input: []byte("sample"), Sudo: true, Limit: 4096,
	}); err != nil || got != "sudo-stdin:sample\n" {
		t.Fatalf("stream_command sudo+input = %q, %v", got, err)
	}
	if got, err := streamCall(StreamCommandArgs{
		Command: "id", Sudo: true, Limit: 4096,
	}); err != nil || !strings.HasPrefix(got, "sudo:sudo -S -p ") {
		t.Fatalf("stream_command sudo no-input = %q, %v", got, err)
	}
	if got, err := streamCall(StreamCommandArgs{
		Command: "tail -f log", Sudo: true, SkipLongLines: true, Limit: 4096,
	}); err != nil || !strings.HasPrefix(got, "sudo:sudo -S -p ") {
		t.Fatalf("stream_command sudo+SkipLongLines = %q, %v", got, err)
	}
	if _, err := streamCall(StreamCommandArgs{
		Command: "exec /bin/sh -s", Input: []byte("sample"), Sudo: true, SkipLongLines: true, Limit: 4096,
	}); err == nil || !strings.Contains(err.Error(), "cannot skip long lines") {
		t.Fatalf("stream_command sudo+input+SkipLongLines err = %v, want fail-closed error", err)
	}
}
