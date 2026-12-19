package workbench

import (
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"motty/internal/x11fwd"
)

func x11RemoteTestState(t *testing.T, dir string, listen func(network, address string) (net.Listener, error)) *State {
	t.Helper()
	state := newTestState(t, Options{
		StatePath:      filepath.Join(dir, "state.json"),
		KnownHostsPath: filepath.Join(dir, "known_hosts"),
		ListenLocal:    listen,
	})
	return state
}

func readSetupReply(t *testing.T, conn net.Conn) (byte, string) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	header := make([]byte, 8)
	if _, err := io.ReadFull(conn, header); err != nil {
		t.Fatalf("setup reply: %v", err)
	}
	if header[0] != 0 {
		return header[0], ""
	}
	reason := make([]byte, int(header[1]))
	if _, err := io.ReadFull(conn, reason); err != nil {
		t.Fatalf("setup failure reason: %v", err)
	}
	return header[0], string(reason)
}

func TestX11RemoteLocalNeedsTheCookieAndServesTheClient(t *testing.T) {
	dir := testProfileDir(t)
	addressed := make(chan string, 1)
	state := x11RemoteTestState(t, dir, func(network, address string) (net.Listener, error) {
		addressed <- network + " " + address
		return net.Listen("tcp", "127.0.0.1:0")
	})
	state.x11RemoteMode = x11RemoteLocal
	state.x11Display = 2
	state.applyX11RemoteAccess()
	if state.x11RemoteErr != nil {
		t.Fatalf("remote error: %+v", state.x11RemoteErr)
	}
	if got := <-addressed; got != "tcp 127.0.0.1:6002" {
		t.Fatalf("bound %q, want tcp 127.0.0.1:6002", got)
	}
	if !state.x11Builtin().(*x11Windows).Owns(x11fwd.Display{Network: "tcp", Host: "127.0.0.1", Number: 2}) {
		t.Fatal("the listener's own display is not recognized")
	}
	if state.x11Builtin().(*x11Windows).Owns(x11fwd.Display{Network: "tcp", Host: "127.0.0.1", Number: 0}) {
		t.Fatal("another display number was taken for the listener")
	}

	data, err := os.ReadFile(state.x11AuthorityPath())
	if err != nil {
		t.Fatal(err)
	}
	entries, err := x11fwd.ParseXauthority(data)
	if err != nil {
		t.Fatal(err)
	}
	hostname, _ := os.Hostname()
	auth, ok := x11fwd.Lookup(entries, x11fwd.Display{Network: "tcp", Host: "127.0.0.1", Number: 2}, hostname)
	if !ok || auth.Name != "MIT-MAGIC-COOKIE-1" || len(auth.Data) != 16 {
		t.Fatalf("cookie file lookup = %+v ok=%v", auth, ok)
	}

	manager := state.x11RemoteManager()
	manager.mu.Lock()
	address := manager.server.Addr().String()
	manager.mu.Unlock()

	// A wrong cookie is refused with the protocol's setup failure.
	conn, err := net.Dial("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = conn.Write(x11fwd.Setup{Order: 'l', Major: 11, AuthName: "MIT-MAGIC-COOKIE-1", AuthData: make([]byte, 16)}.Marshal())
	if status, reason := readSetupReply(t, conn); status != 0 || reason != "Invalid MIT-MAGIC-COOKIE-1 key" {
		t.Fatalf("bad cookie reply status=%d reason=%q", status, reason)
	}
	conn.Close()

	// The cookie from the file reaches the built-in server.
	conn, err = net.Dial("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = conn.Write(x11fwd.Setup{Order: 'l', Major: 11, AuthName: auth.Name, AuthData: auth.Data}.Marshal())
	if status, reason := readSetupReply(t, conn); status != 1 {
		t.Fatalf("cookie reply status=%d reason=%q", status, reason)
	}
	conn.Close()

	// Turning the option off stops the listener and removes the cookie file.
	state.x11RemoteMode = x11RemoteOff
	state.applyX11RemoteAccess()
	if state.x11RemoteErr != nil {
		t.Fatal(state.x11RemoteErr)
	}
	if _, err := os.Stat(state.x11AuthorityPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cookie file still exists after turning the port off: %v", err)
	}
	if state.x11Builtin().(*x11Windows).Owns(x11fwd.Display{Network: "tcp", Host: "127.0.0.1", Number: 2}) {
		t.Fatal("a stopped listener still claims its display")
	}
}

func TestX11RemotePortInUseIsReportedAndRecovers(t *testing.T) {
	dir := testProfileDir(t)
	var allowListen bool
	state := x11RemoteTestState(t, dir, func(network, address string) (net.Listener, error) {
		if !allowListen {
			return nil, errors.New("address already in use")
		}
		return net.Listen("tcp", "127.0.0.1:0")
	})
	state.x11RemoteMode = x11RemoteLAN
	state.x11Display = 0
	state.applyX11RemoteAccess()
	if state.x11RemoteErr == nil || state.x11RemoteErr.kind != x11RemoteErrBind || state.x11RemoteErr.port != 6000 {
		t.Fatalf("remote error = %+v", state.x11RemoteErr)
	}
	if _, err := os.Stat(state.x11AuthorityPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cookie file left behind after a failed bind: %v", err)
	}
	// The port frees up: applying again starts listening and clears the notice.
	allowListen = true
	state.applyX11RemoteAccess()
	if state.x11RemoteErr != nil {
		t.Fatalf("remote error after retry: %+v", state.x11RemoteErr)
	}
	if _, err := os.Stat(state.x11AuthorityPath()); err != nil {
		t.Fatalf("cookie file missing after recovery: %v", err)
	}
}

func TestX11RemoteAsksOnceForAnotherDeviceAndRemembersAllow(t *testing.T) {
	dir := testProfileDir(t)
	state := x11RemoteTestState(t, dir, func(network, address string) (net.Listener, error) {
		return net.Listen("tcp", "127.0.0.1:0")
	})
	state.x11RemoteMode = x11RemoteLAN
	state.applyX11RemoteAccess()
	if state.x11RemoteErr != nil {
		t.Fatal(state.x11RemoteErr)
	}
	manager := state.x11RemoteManager()
	manager.mu.Lock()
	generation := manager.generation
	manager.mu.Unlock()
	remote := net.ParseIP("192.0.2.10")

	answer := make(chan bool, 1)
	go func() { answer <- manager.authorize(generation, remote) }()
	deadline := time.Now().Add(3 * time.Second)
	for state.modal != modalX11Access {
		if time.Now().After(deadline) {
			t.Fatal("the connection question did not open")
		}
		state.Wake()
		time.Sleep(5 * time.Millisecond)
	}
	if state.x11Access.current == nil || state.x11Access.current.ip != "192.0.2.10" {
		t.Fatalf("current question = %+v", state.x11Access.current)
	}
	state.clickX11Access(hitX11AccessAllow)
	if ok := <-answer; !ok {
		t.Fatal("allowing did not admit the connection")
	}
	if len(state.x11AllowedHosts) != 1 || state.x11AllowedHosts[0] != "192.0.2.10" {
		t.Fatalf("allowed hosts = %v", state.x11AllowedHosts)
	}
	if state.modal != modalNone {
		t.Fatalf("modal = %v after answering", state.modal)
	}
	// The remembered device is admitted at once, with no second question.
	done := make(chan bool, 1)
	go func() { done <- manager.authorize(generation, remote) }()
	select {
	case ok := <-done:
		if !ok {
			t.Fatal("remembered device was refused")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("remembered device waited for a second question")
	}
	if state.modal != modalNone {
		t.Fatal("a remembered device opened a question")
	}
}

func TestX11RemoteDenyAndStopRefuseWaitingConnections(t *testing.T) {
	dir := testProfileDir(t)
	state := x11RemoteTestState(t, dir, func(network, address string) (net.Listener, error) {
		return net.Listen("tcp", "127.0.0.1:0")
	})
	state.x11RemoteMode = x11RemoteLAN
	state.applyX11RemoteAccess()
	manager := state.x11RemoteManager()
	manager.mu.Lock()
	generation := manager.generation
	manager.mu.Unlock()
	remote := net.ParseIP("192.0.2.11")

	answer := make(chan bool, 1)
	go func() { answer <- manager.authorize(generation, remote) }()
	deadline := time.Now().Add(3 * time.Second)
	for state.modal != modalX11Access {
		if time.Now().After(deadline) {
			t.Fatal("the connection question did not open")
		}
		state.Wake()
		time.Sleep(5 * time.Millisecond)
	}
	state.clickX11Access(hitX11AccessDeny)
	if ok := <-answer; ok {
		t.Fatal("denying admitted the connection")
	}
	if len(state.x11AllowedHosts) != 0 {
		t.Fatalf("a denied device was remembered: %v", state.x11AllowedHosts)
	}

	// Stopping the listener while a question is on screen refuses that
	// connection and closes the dialog.
	answer = make(chan bool, 1)
	go func() { answer <- manager.authorize(generation, remote) }()
	deadline = time.Now().Add(3 * time.Second)
	for state.modal != modalX11Access {
		if time.Now().After(deadline) {
			t.Fatal("the second question did not open")
		}
		state.Wake()
		time.Sleep(5 * time.Millisecond)
	}
	state.x11RemoteMode = x11RemoteOff
	state.applyX11RemoteAccess()
	select {
	case ok := <-answer:
		if ok {
			t.Fatal("stopping the listener admitted the connection")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stopping the listener left the connection waiting")
	}
	if state.modal == modalX11Access {
		t.Fatal("the question stayed on screen after the listener stopped")
	}
}

func TestX11RemoteForgetDevicesClearsRememberedHosts(t *testing.T) {
	dir := testProfileDir(t)
	state := x11RemoteTestState(t, dir, func(network, address string) (net.Listener, error) {
		return net.Listen("tcp", "127.0.0.1:0")
	})
	state.x11RemoteMode = x11RemoteLAN
	state.applyX11RemoteAccess()
	state.activeSection = sectionSettings
	state.rememberX11Host("192.0.2.10")
	state.rememberX11Host("192.0.2.9")
	if got := state.x11AllowedHosts; len(got) != 2 || got[0] != "192.0.2.10" || got[1] != "192.0.2.9" {
		t.Fatalf("allowed hosts = %v", got)
	}
	if !state.clickSettings(hitSettingsX11ForgetAccess) {
		t.Fatal("forget action not handled")
	}
	if len(state.x11AllowedHosts) != 0 {
		t.Fatalf("allowed hosts after forget = %v", state.x11AllowedHosts)
	}
	manager := state.x11RemoteManager()
	manager.mu.Lock()
	stillAllowed := manager.allowed["192.0.2.10"] || manager.allowed["192.0.2.9"]
	manager.mu.Unlock()
	if stillAllowed {
		t.Fatal("the listener still admits forgotten hosts")
	}
}

func TestX11ServerPreferencePersists(t *testing.T) {
	dir := testProfileDir(t)
	options := Options{
		StatePath:      filepath.Join(dir, "state.json"),
		KnownHostsPath: filepath.Join(dir, "known_hosts"),
		ListenLocal:    func(network, address string) (net.Listener, error) { return net.Listen(network, address) },
	}
	state := newTestState(t, options)
	if state.x11Server != x11fwd.ServerAuto {
		t.Fatalf("default server mode = %v", state.x11Server)
	}
	state.x11Server = x11fwd.ServerExternal
	state.save()
	state.Close()
	restored := newTestState(t, options)
	if restored.x11Server != x11fwd.ServerExternal {
		t.Fatalf("restored server mode = %v", restored.x11Server)
	}
	if got := restored.snapshot().X11Server; got != "external" {
		t.Fatalf("saved server mode = %q", got)
	}
}
