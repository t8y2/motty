package workbench

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"golang.org/x/crypto/ssh"
	"motty/internal/i18n"
	"motty/internal/portforward"
	"motty/internal/sshconn"
)

func TestForwardDialogValidatesConfiguration(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(*State)
		want    func(*State) string
	}{
		{
			name:    "name required",
			prepare: func(state *State) { replaceForwardField(state, hitForwardDialogLabel, "") },
			want:    func(state *State) string { return state.messages.ErrForwardNameRequired },
		},
		{
			name:    "host required",
			prepare: func(state *State) { state.forwardEditor.hostID = 9999 },
			want:    func(state *State) string { return state.messages.ErrForwardHostRequired },
		},
		{
			name:    "local port invalid",
			prepare: func(state *State) { replaceForwardField(state, hitForwardDialogLocalPort, "0") },
			want:    func(state *State) string { return state.messages.ErrForwardPortInvalid },
		},
		{
			name:    "destination port invalid",
			prepare: func(state *State) { replaceForwardField(state, hitForwardDialogDestinationPort, "65536") },
			want:    func(state *State) string { return state.messages.ErrForwardPortInvalid },
		},
		{
			name:    "bind address invalid",
			prepare: func(state *State) { replaceForwardField(state, hitForwardDialogBindAddress, "localhost") },
			want:    func(state *State) string { return state.messages.ErrForwardBindInvalid },
		},
		{
			name:    "destination required",
			prepare: func(state *State) { replaceForwardField(state, hitForwardDialogDestination, "bad host") },
			want:    func(state *State) string { return state.messages.ErrForwardDestinationRequired },
		},
		{
			name: "name duplicate",
			prepare: func(state *State) {
				state.forwards = append(state.forwards, forwardRecord{Label: "Web", LocalPort: 9000})
			},
			want: func(state *State) string { return state.messages.ErrForwardNameTaken },
		},
		{
			name: "local port duplicate saves",
			prepare: func(state *State) {
				state.forwards = append(state.forwards, forwardRecord{Label: "Other", LocalPort: 8080})
			},
			want: func(*State) string { return "" },
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			openForwardEditor(t, state)
			replaceForwardField(state, hitForwardDialogLabel, "Web")
			replaceForwardField(state, hitForwardDialogDestination, "internal.example")
			test.prepare(state)
			if got, want := state.forwardEditor.validate(state), test.want(state); got != want {
				t.Fatalf("validation = %q, want %q", got, want)
			}
		})
	}
}

func TestForwardDialogPersistsWithoutStarting(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	addForwardRule(t, state, "Web", freePort(t), "web.internal", 8080)
	if len(state.forwards) != 1 || state.forwards[0].runner != nil || state.forwards[0].pending {
		t.Fatalf("created forward = %+v", state.forwards)
	}

	restarted := newTestState(t, options)
	if len(restarted.forwards) != 1 {
		t.Fatalf("restored forwards = %+v", restarted.forwards)
	}
	restored := restarted.forwards[0]
	if restored.Label != "Web" || restored.Mode != portforward.ModeLocal || restored.DestinationHost != "web.internal" || restored.DestinationPort != 8080 || restored.runner != nil || restored.pending {
		t.Fatalf("restored forward = %+v", restored)
	}
	if restored.status != forwardStopped {
		t.Fatalf("restored status = %v", restored.status)
	}
}

func TestForwardDialogSavesACustomBindAddress(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	openForwardEditor(t, state)
	replaceForwardField(state, hitForwardDialogLabel, "LAN")
	replaceForwardField(state, hitForwardDialogBindAddress, "0.0.0.0")
	localPort := freePort(t)
	replaceForwardField(state, hitForwardDialogLocalPort, fmt.Sprint(localPort))
	replaceForwardField(state, hitForwardDialogDestination, "web.internal")
	replaceForwardField(state, hitForwardDialogDestinationPort, "8080")
	if _, texts := paintedTexts(state); !contains(texts, state.messages.ForwardBindWarning) {
		t.Fatalf("non-loopback bind dialog does not warn: %v", texts)
	}
	if result := windowKeyRoutes(state, gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitForwardDialogDestinationPort}); !result.Handled {
		t.Fatal("Enter did not submit the forward dialog")
	}
	if state.modal != modalNone || state.forwardDialogError != "" {
		t.Fatalf("forward submit modal=%d error=%q", state.modal, state.forwardDialogError)
	}
	if len(state.forwards) != 1 || state.forwards[0].BindAddress != "0.0.0.0" {
		t.Fatalf("created forward = %+v", state.forwards)
	}
	if got, want := state.forwards[0].listenAddress(), fmt.Sprintf("0.0.0.0:%d", localPort); got != want {
		t.Fatalf("listen address = %q, want %q", got, want)
	}
	restarted := newTestState(t, options)
	if len(restarted.forwards) != 1 {
		t.Fatalf("restored forwards = %+v", restarted.forwards)
	}
	if got, want := restarted.forwards[0].listenAddress(), fmt.Sprintf("0.0.0.0:%d", localPort); got != want {
		t.Fatalf("restored listen address = %q, want %q", got, want)
	}
}

func TestACustomBindAddressListensOnTheNetwork(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	fake := connect(t, state, world)
	fake.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	target := forwardEchoServer(t)
	fake.dial = func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", target.Addr().String())
	}
	port := freePort(t)
	addForwardRuleWithBind(t, state, "LAN", "0.0.0.0", port, "web.internal", 80)
	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))
	forward := &state.forwards[0]
	if forward.runner == nil {
		t.Fatalf("forward did not start: %+v", *forward)
	}
	host, _, err := net.SplitHostPort(forward.runner.Status().ListenAddress)
	if err != nil {
		t.Fatal(err)
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsUnspecified() {
		t.Fatalf("listener = %q, want a wildcard address", forward.runner.Status().ListenAddress)
	}
	client, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if _, err := client.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	reply := make([]byte, 5)
	if _, err := io.ReadFull(client, reply); err != nil || string(reply) != "HELLO" {
		t.Fatalf("echo = %q, %v", reply, err)
	}
}

func TestForwardBindAddressStaysOutOfSharedRecords(t *testing.T) {
	state := newTestState(t, testOptions(t))
	addForwardRuleWithBind(t, state, "LAN", "0.0.0.0", freePort(t), "web.internal", 80)
	snapshot := state.snapshot()
	if len(snapshot.ForwardBindAddresses) != 1 {
		t.Fatalf("device-local bind addresses = %+v", snapshot.ForwardBindAddresses)
	}
	entries, local, _, err := splitState(snapshot, newConfigBase(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.Contains(string(entry.Payload), "bind_address") {
			t.Fatalf("shared record %s/%s contains a bind address: %s", entry.Kind, entry.ID, entry.Payload)
		}
	}
	if !strings.Contains(string(local), "forward_bind_addresses") {
		t.Fatalf("device document does not carry the bind address: %s", local)
	}
	other := newTestState(t, testOptions(t))
	other.restoreForwards(snapshot.Forwards)
	if len(other.forwards) != 1 || other.forwards[0].listenHost() != defaultForwardBindAddress {
		t.Fatalf("a forward restored without this device's map = %+v", other.forwards)
	}
}

// A forward renamed on another device is still the same forward: the shared
// record's identity has no label, so this device keeps its listen address for it.
func TestForwardBindAddressSurvivesARenameFromAnotherDevice(t *testing.T) {
	state := newTestState(t, testOptions(t))
	host := state.hosts[0]
	saved := savedForward{
		Label: "Database", Mode: "local", HostLabel: host.Label, HostAddress: host.Address,
		HostUser: host.User, HostPort: host.Port, LocalPort: 9000,
		DestinationHost: "db.internal", DestinationPort: 5432,
	}
	state.restoreForwards([]savedForward{saved})
	key := forwardBindKey(state.forwards[0])
	renamed := saved
	renamed.Label = "Database (renamed elsewhere)"
	state.restoreForwardsWithBindAddresses([]savedForward{renamed}, map[string]string{key: "192.168.1.100"})
	if got, want := state.forwards[0].listenAddress(), "192.168.1.100:9000"; got != want {
		t.Fatalf("listen address after a rename = %q, want this device's %q", got, want)
	}
}

func TestForwardBindAddressDefaultsToLoopback(t *testing.T) {
	state := newTestState(t, testOptions(t))
	host := state.hosts[0]
	saved := savedForward{
		Label: "Legacy", Mode: "local", HostLabel: host.Label, HostAddress: host.Address,
		HostUser: host.User, HostPort: host.Port, LocalPort: 9000,
		DestinationHost: "db.internal", DestinationPort: 5432,
	}
	state.restoreForwards([]savedForward{saved})
	if len(state.forwards) != 1 {
		t.Fatalf("restored forwards = %+v", state.forwards)
	}
	if got, want := state.forwards[0].listenAddress(), "127.0.0.1:9000"; got != want {
		t.Fatalf("listen address = %q, want %q", got, want)
	}
	if got := bindAddressForSave(state.forwards[0].listenHost()); got != "" {
		t.Fatalf("default bind address saved as %q, want the omitted default", got)
	}

	key := forwardBindKey(state.forwards[0])
	state.restoreForwardsWithBindAddresses([]savedForward{saved}, map[string]string{key: "not an address"})
	if got, want := state.forwards[0].listenAddress(), "127.0.0.1:9000"; got != want {
		t.Fatalf("damaged local bind address = %q, want the loopback default %q", got, want)
	}
	state.restoreForwardsWithBindAddresses([]savedForward{saved}, map[string]string{key: "192.168.1.100"})
	if got, want := state.forwards[0].listenAddress(), "192.168.1.100:9000"; got != want {
		t.Fatalf("custom listen address = %q, want %q", got, want)
	}
	state.restoreForwardsWithBindAddresses([]savedForward{saved}, map[string]string{key: "192.168.1.100"})
	if got, want := state.forwards[0].listenAddress(), "192.168.1.100:9000"; got != want {
		t.Fatalf("a reload with the device address lost it: %q, want %q", got, want)
	}
	if got := state.snapshot().ForwardBindAddresses[key]; got != "192.168.1.100" {
		t.Fatalf("saved device-local bind address = %q", got)
	}
	state.restoreForwards([]savedForward{saved})
	if got, want := state.forwards[0].listenAddress(), "127.0.0.1:9000"; got != want {
		t.Fatalf("shared record without a device address = %q, want %q", got, want)
	}
}

func TestSOCKS5ForwardPersistsAndUsesSSHRemoteDial(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	fake := connect(t, state, world)
	fake.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	target := forwardEchoServer(t)
	fake.dial = func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", target.Addr().String())
	}
	localPort := freePort(t)
	addSOCKS5ForwardRule(t, state, "Browser Proxy", localPort)

	forward := &state.forwards[0]
	if forward.Mode != portforward.ModeSOCKS5 || forward.DestinationHost != "" || forward.DestinationPort != 0 || forward.cells[3] != state.messages.ForwardModeSOCKS5 {
		t.Fatalf("SOCKS5 forward = %+v", *forward)
	}
	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))
	if forward.runner == nil {
		t.Fatal("SOCKS5 forward did not start")
	}
	client, err := net.Dial("tcp", forward.runner.Status().ListenAddress)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	writeForwardTestBytes(t, client, []byte{5, 1, 0})
	readForwardTestBytes(t, client, []byte{5, 0})
	domain := []byte("echo.internal")
	request := []byte{5, 1, 0, 3, byte(len(domain))}
	request = append(request, domain...)
	request = binary.BigEndian.AppendUint16(request, 4321)
	writeForwardTestBytes(t, client, request)
	reply := make([]byte, 10)
	if _, err := io.ReadFull(client, reply); err != nil {
		t.Fatal(err)
	}
	if reply[1] != 0 {
		t.Fatalf("SOCKS5 reply = %v", reply)
	}
	if _, err := io.WriteString(client, "through ssh"); err != nil {
		t.Fatal(err)
	}
	readForwardTestBytes(t, client, []byte("THROUGH SSH"))

	fake.mu.Lock()
	if len(fake.dialCalls) != 1 || fake.dialCalls[0] != (fakeDialCall{network: "tcp", address: "echo.internal:4321"}) {
		t.Fatalf("remote dial calls = %+v", fake.dialCalls)
	}
	fake.mu.Unlock()
	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))

	restarted := newTestState(t, options)
	if len(restarted.forwards) != 1 || restarted.forwards[0].Mode != portforward.ModeSOCKS5 || restarted.forwards[0].cells[3] != restarted.messages.ForwardModeSOCKS5 {
		t.Fatalf("restored SOCKS5 forwards = %+v", restarted.forwards)
	}
}

func TestHTTPConnectForwardPersistsAndUsesSSHRemoteDial(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	fake := connect(t, state, world)
	fake.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	target := forwardEchoServer(t)
	fake.dial = func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", target.Addr().String())
	}
	localPort := freePort(t)
	addHTTPConnectForwardRule(t, state, "HTTP Proxy", localPort)

	forward := &state.forwards[0]
	if forward.Mode != portforward.ModeHTTPConnect || forward.DestinationHost != "" || forward.DestinationPort != 0 || forward.cells[3] != state.messages.ForwardModeHTTPConnect {
		t.Fatalf("HTTP CONNECT forward = %+v", *forward)
	}
	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))
	if forward.runner == nil {
		t.Fatal("HTTP CONNECT forward did not start")
	}
	client, err := net.Dial("tcp", forward.runner.Status().ListenAddress)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	destination := "echo.remote.test:8443"
	request := "CONNECT " + destination + " HTTP/1.1\r\nHost: " + destination + "\r\n\r\nthrough ssh"
	if _, err := io.WriteString(client, request); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(client)
	readForwardHTTPConnectResponse(t, reader, "HTTP/1.1 200 Connection Established")
	readForwardTestBytes(t, reader, []byte("THROUGH SSH"))

	fake.mu.Lock()
	if len(fake.dialCalls) != 1 || fake.dialCalls[0] != (fakeDialCall{network: "tcp", address: destination}) {
		t.Fatalf("remote dial calls = %+v", fake.dialCalls)
	}
	fake.mu.Unlock()
	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))

	restarted := newTestState(t, options)
	if len(restarted.forwards) != 1 || restarted.forwards[0].Mode != portforward.ModeHTTPConnect || restarted.forwards[0].cells[3] != restarted.messages.ForwardModeHTTPConnect {
		t.Fatalf("restored HTTP CONNECT forwards = %+v", restarted.forwards)
	}
}

func TestRemoteForwardPersistsAndBridgesServerListenerToLocalTarget(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	fake := connect(t, state, world)
	fake.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()

	target := forwardEchoServer(t)
	targetPort := uint16(target.Addr().(*net.TCPAddr).Port)
	remotePort := freePort(t)
	fake.listen = net.Listen
	addRemoteForwardRule(t, state, "Remote Web", remotePort, "127.0.0.1", targetPort)

	forward := &state.forwards[0]
	if forward.Mode != portforward.ModeRemote || forward.DestinationHost != "127.0.0.1" || forward.DestinationPort != targetPort {
		t.Fatalf("remote forward = %+v", *forward)
	}
	if got, want := forward.cells[2], fmt.Sprintf(state.messages.ForwardRemoteListenerFmt, forward.listenAddress()); got != want {
		t.Fatalf("remote listener cell = %q, want %q", got, want)
	}
	restarted := newTestState(t, options)
	if len(restarted.forwards) != 1 || restarted.forwards[0].Mode != portforward.ModeRemote || restarted.forwards[0].runner != nil || restarted.forwards[0].starting {
		t.Fatalf("restored remote forwards = %+v", restarted.forwards)
	}

	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))
	waitForward(t, state, func() bool { return forward.runner != nil })
	fake.mu.Lock()
	listenCalls := append([]fakeListenCall(nil), fake.listenCalls...)
	dialCalls := append([]fakeDialCall(nil), fake.dialCalls...)
	fake.mu.Unlock()
	if len(listenCalls) != 1 || listenCalls[0] != (fakeListenCall{network: "tcp", address: forward.listenAddress()}) {
		t.Fatalf("remote listen calls = %+v", listenCalls)
	}
	if len(dialCalls) != 0 {
		t.Fatalf("remote forward used SSH dial = %+v", dialCalls)
	}

	client, err := net.Dial("tcp", forward.listenAddress())
	if err != nil {
		t.Fatal(err)
	}
	writeForwardTestBytes(t, client, []byte("through remote ssh"))
	readForwardTestBytes(t, client, []byte("THROUGH REMOTE SSH"))
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	waitForward(t, state, func() bool {
		status := forward.runner.Status()
		return status.Accepted == 1 && status.Active == 0 && status.Uploaded > 0 && status.Downloaded > 0
	})

	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))
	if forward.runner != nil || forward.starting || forward.pending {
		t.Fatalf("stopped remote forward = %+v", *forward)
	}
}

func TestRemoteForwardStartDoesNotBlockAndStopClosesLateListener(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	fake := connect(t, state, world)
	fake.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	target := forwardEchoServer(t)
	remotePort := freePort(t)
	addRemoteForwardRule(t, state, "Remote", remotePort, "127.0.0.1", uint16(target.Addr().(*net.TCPAddr).Port))

	entered := make(chan struct{})
	release := make(chan struct{})
	created := make(chan net.Listener, 1)
	fake.listen = func(network, address string) (net.Listener, error) {
		close(entered)
		<-release
		listener, err := net.Listen(network, address)
		if err == nil {
			created <- listener
		}
		return listener, err
	}

	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))
	forward := &state.forwards[0]
	if !forward.starting || forward.runner != nil {
		t.Fatalf("starting remote forward = %+v", *forward)
	}
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("remote Listen was not started in the background")
	}
	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))
	if forward.starting || forward.startID != 0 {
		t.Fatalf("stopped pending start = %+v", *forward)
	}
	close(release)
	listener := <-created
	waitForwardResult(t, state)
	deadline := time.Now().Add(time.Second)
	for {
		connection, err := net.DialTimeout("tcp", listener.Addr().String(), 20*time.Millisecond)
		if err != nil {
			break
		}
		connection.Close()
		if time.Now().After(deadline) {
			t.Fatal("late remote listener remained open after stop")
		}
		time.Sleep(time.Millisecond)
	}
	if forward.runner != nil || forward.lastError != "" {
		t.Fatalf("late remote result changed stopped forward = %+v", *forward)
	}
}

func TestRemoteForwardListenFailureCanRetry(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	fake := connect(t, state, world)
	fake.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	target := forwardEchoServer(t)
	addRemoteForwardRule(t, state, "Remote", freePort(t), "127.0.0.1", uint16(target.Addr().(*net.TCPAddr).Port))

	wantErr := errors.New("remote port unavailable")
	attempt := 0
	fake.listen = func(network, address string) (net.Listener, error) {
		attempt++
		if attempt == 1 {
			return nil, wantErr
		}
		return net.Listen(network, address)
	}
	forward := &state.forwards[0]
	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))
	waitForward(t, state, func() bool { return !forward.starting && forward.lastError != "" })
	if !strings.Contains(forward.lastError, wantErr.Error()) || forward.runner != nil || forward.status != forwardStoppedError {
		t.Fatalf("failed remote start = %+v", *forward)
	}

	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))
	waitForward(t, state, func() bool { return forward.runner != nil })
	if forward.lastError != "" || attempt != 2 {
		t.Fatalf("retried remote start = %+v attempts=%d", *forward, attempt)
	}
	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))
}

func TestRemoteForwardStopDoesNotWaitForServerCancellation(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	fake := connect(t, state, world)
	fake.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	target := forwardEchoServer(t)
	addRemoteForwardRule(t, state, "Remote", freePort(t), "127.0.0.1", uint16(target.Addr().(*net.TCPAddr).Port))

	closeStarted := make(chan struct{})
	releaseClose := make(chan struct{})
	fake.listen = func(network, address string) (net.Listener, error) {
		listener, err := net.Listen(network, address)
		if err != nil {
			return nil, err
		}
		return &delayedCloseListener{Listener: listener, started: closeStarted, release: releaseClose}, nil
	}
	forward := &state.forwards[0]
	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))
	waitForward(t, state, func() bool { return forward.runner != nil })

	stopped := make(chan struct{})
	go func() {
		state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(100 * time.Millisecond):
		close(releaseClose)
		<-stopped
		t.Fatal("stopping a remote forward blocked on listener cancellation")
	}
	select {
	case <-closeStarted:
	case <-time.After(time.Second):
		close(releaseClose)
		t.Fatal("remote listener close did not start")
	}
	if forward.runner != nil || forward.starting {
		close(releaseClose)
		t.Fatalf("stopped remote forward = %+v", *forward)
	}
	close(releaseClose)
}

func TestForwardDialogModesShowDestinationsAndSupportKeyboard(t *testing.T) {
	state := newTestState(t, testOptions(t))
	openForwardEditor(t, state)
	canvas, _ := paintedTexts(state)
	local := forwardModeChoice(t, canvas, state.messages.ForwardModeLocal)
	remote := forwardModeChoice(t, canvas, state.messages.ForwardModeRemote)
	socks := forwardModeChoice(t, canvas, state.messages.ForwardModeSOCKS5)
	connect := forwardModeChoice(t, canvas, state.messages.ForwardModeHTTPConnect)
	if !hasHit(canvas, hitForwardDialogDestination) {
		t.Fatalf("local forward dialog hits = %+v", canvas.Hits())
	}
	// The mode switch is a page Choice: its arrows report the segment to activate
	// as a click, and the click's event pass writes the value.
	press := func(from, to gfx.Hit, key gfx.Key, want portforward.Mode) {
		t.Helper()
		result := windowKeyRoutes(state, gfx.KeyEvent{Key: key, Target: from.ID})
		if !result.Handled || result.Focus != to.ID || result.Activate != to.ID {
			t.Fatalf("mode key %v from %q result=%+v", key, from.Label, result)
		}
		activateChoice(t, state, result.Activate)
		if state.forwardEditor.mode != want {
			t.Fatalf("mode after %v = %d, want %d", key, state.forwardEditor.mode, want)
		}
	}
	press(local, remote, gfx.KeyRight, portforward.ModeRemote)
	canvas, texts := paintedTexts(state)
	if !hasHit(canvas, hitForwardDialogDestination) || !hasHit(canvas, hitForwardDialogDestinationPort) || !contains(texts, state.messages.ForwardFieldRemotePort) {
		t.Fatalf("remote dialog texts=%v hits=%+v", texts, canvas.Hits())
	}
	press(remote, socks, gfx.KeyRight, portforward.ModeSOCKS5)
	canvas, texts = paintedTexts(state)
	if hasHit(canvas, hitForwardDialogDestination) || hasHit(canvas, hitForwardDialogDestinationPort) || !contains(texts, state.messages.ForwardSOCKS5Hint) {
		t.Fatalf("SOCKS5 dialog texts=%v hits=%+v", texts, canvas.Hits())
	}
	press(socks, connect, gfx.KeyRight, portforward.ModeHTTPConnect)
	canvas, texts = paintedTexts(state)
	if hasHit(canvas, hitForwardDialogDestination) || hasHit(canvas, hitForwardDialogDestinationPort) || !contains(texts, state.messages.ForwardHTTPConnectHint) {
		t.Fatalf("HTTP CONNECT dialog texts=%v hits=%+v", texts, canvas.Hits())
	}
	replaceForwardField(state, hitForwardDialogLabel, "Proxy")
	replaceForwardField(state, hitForwardDialogLocalPort, fmt.Sprint(freePort(t)))
	if got := state.forwardEditor.validate(state); got != "" {
		t.Fatalf("HTTP CONNECT validation = %q", got)
	}
	press(connect, socks, gfx.KeyLeft, portforward.ModeSOCKS5)
	press(socks, remote, gfx.KeyLeft, portforward.ModeRemote)
	press(remote, local, gfx.KeyLeft, portforward.ModeLocal)
}

func TestForwardDialogModeSwitchTakesClicks(t *testing.T) {
	state := newTestState(t, testOptions(t))
	openForwardEditor(t, state)
	canvas, _ := paintedTexts(state)
	socks := forwardModeChoice(t, canvas, state.messages.ForwardModeSOCKS5)
	clickSettingsChoiceHit(t, state, socks)
	if state.forwardEditor.mode != portforward.ModeSOCKS5 {
		t.Fatalf("mode after a click = %d", state.forwardEditor.mode)
	}
	local := settingsChoiceHit(t, state, state.messages.ForwardModeLocal)
	clickSettingsChoiceHit(t, state, local)
	if state.forwardEditor.mode != portforward.ModeLocal {
		t.Fatalf("mode after a second click = %d", state.forwardEditor.mode)
	}
}

// forwardModeChoice finds the forward type switch's segment with label in the
// painted dialog.
func forwardModeChoice(t testing.TB, canvas *gfx.Canvas, label string) gfx.Hit {
	t.Helper()
	hit, ok := settingsChoiceIn(canvas, label)
	if !ok {
		t.Fatalf("no forward mode choice labeled %q", label)
	}
	return hit
}

// activateChoice delivers the click an arrow key reported, so the page Choice
// writes its value in the event pass.
func activateChoice(t testing.TB, state *State, id gfx.ID) {
	t.Helper()
	var canvas gfx.Canvas
	canvas.BeginEventPass(id, gfx.ClickInfo{})
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	canvas.EndEventPass()
}

func TestForwardListenersOverlapOnlyWhenTheyWouldTakeOneSocket(t *testing.T) {
	tests := []struct {
		name  string
		one   forwardRecord
		other forwardRecord
		want  bool
	}{
		{name: "same loopback", one: forwardRecord{LocalPort: 8080}, other: forwardRecord{LocalPort: 8080}, want: true},
		{name: "wildcard and loopback", one: forwardRecord{LocalPort: 8080, BindAddress: "0.0.0.0"}, other: forwardRecord{LocalPort: 8080}, want: true},
		{name: "wildcard and a specific address", one: forwardRecord{LocalPort: 8080, BindAddress: "0.0.0.0"}, other: forwardRecord{LocalPort: 8080, BindAddress: "192.168.1.100"}, want: true},
		{name: "ipv6 wildcard and a specific address", one: forwardRecord{LocalPort: 8080, BindAddress: "::"}, other: forwardRecord{LocalPort: 8080, BindAddress: "192.168.1.100"}, want: true},
		{name: "two specific addresses", one: forwardRecord{LocalPort: 8080, BindAddress: "127.0.0.1"}, other: forwardRecord{LocalPort: 8080, BindAddress: "192.168.1.100"}},
		{name: "different ports", one: forwardRecord{LocalPort: 8080, BindAddress: "0.0.0.0"}, other: forwardRecord{LocalPort: 8081}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := forwardListenersOverlap(test.one, test.other); got != test.want {
				t.Fatalf("forwardListenersOverlap(%+v, %+v) = %t, want %t", test.one, test.other, got, test.want)
			}
		})
	}
}

// A local port can be saved on several forwards, but only one of them listens
// at a time: the forward whose start comes second reports the taken port, and it
// runs once the first one stops.
func TestForwardsSharingALocalPortRunOneAtATime(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	port := freePort(t)
	addForwardRule(t, state, "Dev", port, "dev.internal", 8080)
	addForwardRule(t, state, "Test", port, "test.internal", 9090)

	// Neither forward has a tab to borrow a connection from, so both wait on the
	// one tunnel their host dials.
	state.selectedForwardID = state.forwards[0].ID
	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))
	state.selectedForwardID = state.forwards[1].ID
	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))
	if len(world.conns) != 1 || len(state.forwardTunnels) != 1 {
		t.Fatalf("two waiting forwards dialed conns=%d tunnels=%d", len(world.conns), len(state.forwardTunnels))
	}
	world.conns[0].set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()

	first, second := &state.forwards[0], &state.forwards[1]
	if first.runner == nil {
		t.Fatalf("the first forward did not start: %+v", *first)
	}
	if second.runner != nil || second.pending || second.lastError != state.messages.ErrForwardLocalTaken || second.status != forwardStoppedError {
		t.Fatalf("the second forward after the tunnel connected = %+v", *second)
	}
	if !strings.Contains(state.status, state.messages.ErrForwardLocalTaken) {
		t.Fatalf("status = %q", state.status)
	}

	// The port serves the other forward once its first holder stops.
	state.selectedForwardID = first.ID
	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))
	state.selectedForwardID = second.ID
	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))
	if !second.pending || second.sessionID == 0 || len(state.forwardTunnels) != 1 || len(world.conns) != 2 {
		t.Fatalf("restarted forward = %+v tunnels=%d conns=%d", *second, len(state.forwardTunnels), len(world.conns))
	}
	world.conns[1].set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	if second.runner == nil || second.lastError != "" || first.runner != nil {
		t.Fatalf("the second forward on its own start = %+v first=%+v", *second, *first)
	}
	if got := second.runner.Status().ListenAddress; got != second.listenAddress() {
		t.Fatalf("restarted listener = %q, want %q", got, second.listenAddress())
	}
}

// A forward whose port a running forward already holds is refused before
// anything is dialed for it.
func TestStartingAForwardOnATakenPortDoesNotDial(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	fake := connect(t, state, world)
	fake.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	port := freePort(t)
	addForwardRule(t, state, "Dev", port, "dev.internal", 8080)
	addForwardRuleOnHost(t, state, "Staging Copy", port, "test.internal", 9090, "stag")

	state.selectedForwardID = state.forwards[0].ID
	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))
	if state.forwards[0].runner == nil {
		t.Fatal("the first forward did not start")
	}
	state.selectedForwardID = state.forwards[1].ID
	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))
	second := &state.forwards[1]
	if second.runner != nil || second.lastError != state.messages.ErrForwardLocalTaken || second.status != forwardStoppedError {
		t.Fatalf("refused start = %+v", *second)
	}
	if len(world.conns) != 1 || len(state.forwardTunnels) != 0 {
		t.Fatalf("the refused start dialed conns=%d tunnels=%d", len(world.conns), len(state.forwardTunnels))
	}
}

// A remote port can be saved on several forwards of one SSH host; the second
// one to start is told the host already uses the port, and it runs once the
// first one stops.
func TestRemoteForwardsSharingAPortOnOneHostRunOneAtATime(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	fake := connect(t, state, world)
	fake.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	fake.listen = net.Listen
	targetA := forwardEchoServer(t)
	targetB := forwardEchoServer(t)
	remotePort := freePort(t)
	addRemoteForwardRule(t, state, "Remote A", remotePort, "127.0.0.1", uint16(targetA.Addr().(*net.TCPAddr).Port))
	addRemoteForwardRule(t, state, "Remote B", remotePort, "127.0.0.1", uint16(targetB.Addr().(*net.TCPAddr).Port))

	state.selectedForwardID = state.forwards[0].ID
	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))
	first := &state.forwards[0]
	waitForward(t, state, func() bool { return first.runner != nil })

	state.selectedForwardID = state.forwards[1].ID
	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))
	second := &state.forwards[1]
	if second.runner != nil || second.starting || second.lastError != state.messages.ErrForwardRemoteTaken || second.status != forwardStoppedError {
		t.Fatalf("conflicting remote start = %+v", *second)
	}
	if !strings.Contains(state.status, state.messages.ErrForwardRemoteTaken) {
		t.Fatalf("status = %q", state.status)
	}

	// A remote listener closes in the background: the port is free once a dial to
	// it stops succeeding.
	state.selectedForwardID = first.ID
	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))
	address := fmt.Sprintf("127.0.0.1:%d", remotePort)
	deadline := time.Now().Add(2 * time.Second)
	for {
		connection, err := net.DialTimeout("tcp", address, 20*time.Millisecond)
		if err != nil {
			break
		}
		connection.Close()
		if time.Now().After(deadline) {
			t.Fatal("the first remote listener stayed open after stopping")
		}
		time.Sleep(time.Millisecond)
	}

	state.selectedForwardID = second.ID
	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))
	waitForward(t, state, func() bool { return second.runner != nil })
	if second.lastError != "" || first.runner != nil {
		t.Fatalf("the second remote forward on its own start = %+v first=%+v", *second, *first)
	}
}

func TestRestoreForwardsValidatesModesAndCanonicalizesProxyModes(t *testing.T) {
	state := newTestState(t, testOptions(t))
	host := state.hosts[0]
	state.restoreForwards([]savedForward{
		{
			Label: "Remote", Mode: "remote", HostLabel: host.Label, HostAddress: host.Address,
			HostUser: host.User, HostPort: host.Port, LocalPort: 9000,
			DestinationHost: "127.0.0.1", DestinationPort: 3000,
		},
		{
			Label: "Proxy", Mode: "socks5", HostLabel: host.Label, HostAddress: host.Address,
			HostUser: host.User, HostPort: host.Port, LocalPort: 1080,
			DestinationHost: "stale.example", DestinationPort: 80,
		},
		{
			Label: "HTTP Proxy", Mode: "http-connect", HostLabel: host.Label, HostAddress: host.Address,
			HostUser: host.User, HostPort: host.Port, LocalPort: 8080,
			DestinationHost: "stale.example", DestinationPort: 443,
		},
		{
			Label: "Future", Mode: "future", HostLabel: host.Label, HostAddress: host.Address,
			HostUser: host.User, HostPort: host.Port, LocalPort: 1081,
		},
	})
	if len(state.forwards) != 3 {
		t.Fatalf("restored forwards = %+v", state.forwards)
	}
	remote := state.forwards[0]
	if remote.Mode != portforward.ModeRemote || remote.DestinationHost != "127.0.0.1" || remote.DestinationPort != 3000 {
		t.Fatalf("restored remote forward = %+v", remote)
	}
	for index, mode := range []portforward.Mode{portforward.ModeSOCKS5, portforward.ModeHTTPConnect} {
		forward := state.forwards[index+1]
		if forward.Mode != mode || forward.DestinationHost != "" || forward.DestinationPort != 0 {
			t.Fatalf("canonical proxy forward = %+v", forward)
		}
	}
}

// A forward with no tab to borrow a connection from dials one for itself: it
// never opens a terminal, waits for that connection, and stops when it closes.
func TestForwardDialsABackgroundTunnelWithoutATerminal(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	addForwardRule(t, state, "Database", freePort(t), "database.internal", 5432)
	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))

	forward := &state.forwards[0]
	if !forward.pending || forward.runner != nil || len(state.sessions) != 0 || state.activeSection != sectionForwards {
		t.Fatalf("waiting forward=%+v sessions=%d section=%d", *forward, len(state.sessions), state.activeSection)
	}
	if len(world.conns) != 1 || len(state.forwardTunnels) != 1 {
		t.Fatalf("dialed conns=%d tunnels=%d", len(world.conns), len(state.forwardTunnels))
	}
	tunnel := state.forwardTunnels[0]
	if forward.sessionID != tunnel.id || tunnel.host.ID != state.hosts[0].ID {
		t.Fatalf("forward=%+v tunnel=%+v", *forward, *tunnel)
	}
	fake := world.conns[0]
	fake.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	if forward.pending || forward.runner == nil || forward.sessionID != tunnel.id || tunnel.closed {
		t.Fatalf("started forward = %+v tunnel=%+v", *forward, *tunnel)
	}

	fake.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseClosed })
	state.Wake()
	if forward.runner != nil || forward.pending || forward.lastError != state.messages.ForwardConnectionClosed {
		t.Fatalf("closed forward = %+v", *forward)
	}
	if forward.status != forwardStoppedError || len(state.forwardTunnels) != 0 {
		t.Fatalf("closed status = %v tunnels=%d", forward.status, len(state.forwardTunnels))
	}
	if len(state.sessions) != 0 {
		t.Fatalf("background forward opened %d terminal sessions", len(state.sessions))
	}
}

func TestForwardsOnOneHostShareABackgroundTunnel(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	addForwardRule(t, state, "Web", freePort(t), "web.internal", 8080)
	addForwardRule(t, state, "Database", freePort(t), "db.internal", 5432)

	state.selectedForwardID = state.forwards[0].ID
	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))
	state.selectedForwardID = state.forwards[1].ID
	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))
	if len(world.conns) != 1 || len(state.forwardTunnels) != 1 || len(state.sessions) != 0 {
		t.Fatalf("conns=%d tunnels=%d sessions=%d", len(world.conns), len(state.forwardTunnels), len(state.sessions))
	}
	tunnel := state.forwardTunnels[0]
	if state.forwards[0].sessionID != tunnel.id || state.forwards[1].sessionID != tunnel.id {
		t.Fatalf("forwards = %+v", state.forwards)
	}
	world.conns[0].set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	if state.forwards[0].runner == nil || state.forwards[1].runner == nil {
		t.Fatalf("forwards after connect = %+v", state.forwards)
	}

	// Stopping one leaves the other's transport alone.
	state.selectedForwardID = state.forwards[0].ID
	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))
	if len(state.forwardTunnels) != 1 || tunnel.closed {
		t.Fatal("stopping one forward closed the shared tunnel")
	}
	state.selectedForwardID = state.forwards[1].ID
	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))
	if len(state.forwardTunnels) != 0 || !tunnel.closed {
		t.Fatal("stopping the last forward kept its tunnel")
	}
}

func TestForwardBackgroundTunnelAsksForAuthentication(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	addForwardRule(t, state, "Database", freePort(t), "database.internal", 5432)
	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))

	tunnel := state.forwardTunnels[0]
	fake := world.conns[0]
	fake.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhasePasswordPrompt
		status.Attempt = 1
		status.Questions = []sshconn.Question{{Text: "Password: ", Secret: true}}
	})
	state.Wake()
	if state.modal != modalPassword || state.modalSession != tunnel.id {
		t.Fatalf("authentication modal=%d session=%d, want the tunnel's %d", state.modal, state.modalSession, tunnel.id)
	}

	state.passwordFields[0].Insert("secret")
	state.submitPassword()
	if len(fake.passwords) != 1 || fake.passwords[0] != "secret" {
		t.Fatalf("submitted passwords = %v, want one", fake.passwords)
	}
	fake.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	if state.forwards[0].runner == nil || len(state.sessions) != 0 {
		t.Fatalf("forward after authentication = %+v sessions=%d", state.forwards[0], len(state.sessions))
	}
}

func TestForwardBackgroundTunnelResumesAfterItsConnectionDrops(t *testing.T) {
	world, options := newWorld(t)
	now := 10 * time.Second
	options.Now = func() time.Duration { return now }
	state := newTestState(t, options)
	state.connectionReconnect = reconnectForever
	addForwardRule(t, state, "Database", freePort(t), "database.internal", 5432)
	state.Click(hitForwardRowEditList.At(int(state.selectedForwardID)))
	state.Click(hitForwardDialogResume)
	state.Click(hitForwardDialogSubmit)
	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))

	tunnel := state.forwardTunnels[0]
	world.conns[0].set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	if state.forwards[0].runner == nil {
		t.Fatal("forward did not start over the tunnel")
	}

	world.conns[0].set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseClosed
		status.Err = errors.Join(sshconn.ErrDisconnected, errors.New("network lost"))
	})
	state.Wake()
	forward := &state.forwards[0]
	if forward.runner != nil || !forward.pending || tunnel.retryDue == 0 {
		t.Fatalf("forward after the drop = %+v tunnels=%d", *forward, len(state.forwardTunnels))
	}
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if _, scheduled := canvas.NextFrame(); !scheduled {
		t.Fatal("a tunnel waiting for its retry scheduled no frame")
	}
	now += time.Second
	state.Wake()
	if len(world.conns) != 2 {
		t.Fatalf("retry dialed %d connections, want 2", len(world.conns))
	}
	world.conns[1].set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	if forward.runner == nil || forward.pending || len(state.sessions) != 0 {
		t.Fatalf("forward after the retry = %+v sessions=%d", *forward, len(state.sessions))
	}
}

// A background forward is a service: a latency spike can outlast the session
// retry budget, and the transport must keep trying on its own rather than park
// the forward on "action required" until the network path changes.
func TestBackgroundForwardTunnelKeepsRetryingPastTheReconnectBudget(t *testing.T) {
	world, options := newWorld(t)
	now := 10 * time.Second
	options.Now = func() time.Duration { return now }
	state := newTestState(t, options)
	state.connectionReconnect = reconnectThree
	addForwardRule(t, state, "Database", freePort(t), "database.internal", 5432)
	state.Click(hitForwardRowEditList.At(int(state.selectedForwardID)))
	state.Click(hitForwardDialogResume)
	state.Click(hitForwardDialogSubmit)
	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))
	forward := &state.forwards[0]
	world.conns[0].set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()

	// The RTT spike trips keepalive; every retry inside the budget times out
	// while the network path itself stays the same.
	world.conns[0].set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseClosed
		status.Err = errors.Join(sshconn.ErrDisconnected, sshconn.ErrKeepAliveTimeout)
	})
	state.Wake()
	for _, delay := range []time.Duration{time.Second, 2 * time.Second, 4 * time.Second} {
		now += delay
		state.Wake()
		world.conns[len(world.conns)-1].set(func(status *sshconn.Status) {
			status.Phase = sshconn.PhaseFailed
			status.Err = errors.New("i/o timeout")
		})
		state.Wake()
	}

	if forward.runner != nil || !forward.pending || len(state.forwardTunnels) != 1 {
		t.Fatalf("after the retry budget: forward=%+v tunnels=%d", *forward, len(state.forwardTunnels))
	}
	if forward.status != forwardWaiting {
		t.Fatalf("status after the retry budget = %v, want the waiting state", forward.status)
	}
	tunnel := state.forwardTunnels[0]
	if !tunnel.retryPending || tunnel.retryDue <= now {
		t.Fatalf("tunnel retry pending=%v due=%v now=%v", tunnel.retryPending, tunnel.retryDue, now)
	}

	// With no link change, the tunnel retries on its own, and the forward comes
	// back once the path is fast again.
	dialed := len(world.conns)
	now = tunnel.retryDue
	state.Wake()
	if len(world.conns) != dialed+1 {
		t.Fatalf("self retry dialed %d connections, want %d", len(world.conns), dialed+1)
	}
	world.conns[len(world.conns)-1].set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	if forward.runner == nil || forward.pending {
		t.Fatalf("forward after self recovery = %+v", *forward)
	}
}

// Retrying is for a transport that can come back: a rejected login still stops
// the forward and asks the user, however long it waits.
func TestBackgroundForwardTunnelStopsOnRejectedCredentials(t *testing.T) {
	world, options := newWorld(t)
	now := 10 * time.Second
	options.Now = func() time.Duration { return now }
	state := newTestState(t, options)
	state.connectionReconnect = reconnectForever
	addForwardRule(t, state, "Database", freePort(t), "database.internal", 5432)
	state.Click(hitForwardRowEditList.At(int(state.selectedForwardID)))
	state.Click(hitForwardDialogResume)
	state.Click(hitForwardDialogSubmit)
	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))
	forward := &state.forwards[0]

	world.conns[0].set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseFailed
		status.Err = sshconn.ErrAuthFailed
	})
	state.Wake()
	if len(state.forwardTunnels) != 0 || forward.pending || forward.status != forwardStoppedError {
		t.Fatalf("forward after a rejected login: forward=%+v tunnels=%d", *forward, len(state.forwardTunnels))
	}
	now += 30 * time.Second
	state.Wake()
	if len(world.conns) != 1 {
		t.Fatalf("rejected login dialed %d connections, want no retry", len(world.conns))
	}
}

func TestForwardBackgroundTunnelStopsWhenReconnectIsOff(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	addForwardRule(t, state, "Database", freePort(t), "database.internal", 5432)
	state.Click(hitForwardRowEditList.At(int(state.selectedForwardID)))
	state.Click(hitForwardDialogResume)
	state.Click(hitForwardDialogSubmit)
	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))

	world.conns[0].set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	world.conns[0].set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseClosed
		status.Err = errors.Join(sshconn.ErrDisconnected, errors.New("network lost"))
	})
	state.Wake()
	forward := &state.forwards[0]
	if forward.runner != nil || forward.pending || len(state.forwardTunnels) != 0 || forward.lastError != state.messages.ForwardConnectionClosed {
		t.Fatalf("forward with reconnect off = %+v tunnels=%d", *forward, len(state.forwardTunnels))
	}
}

func TestStoppingAForwardClosesItsBackgroundTunnel(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	addForwardRule(t, state, "Database", freePort(t), "database.internal", 5432)
	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))

	tunnel := state.forwardTunnels[0]
	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))
	forward := &state.forwards[0]
	if forward.pending || forward.sessionID != 0 || len(state.forwardTunnels) != 0 || !tunnel.closed {
		t.Fatalf("stopped forward = %+v tunnels=%d", *forward, len(state.forwardTunnels))
	}
	if world.conns[0].canceled != 1 {
		t.Fatalf("tunnel canceled %d times, want once", world.conns[0].canceled)
	}
}

func TestTurningReconnectOffStopsAWaitingTunnel(t *testing.T) {
	world, options := newWorld(t)
	now := 10 * time.Second
	options.Now = func() time.Duration { return now }
	state := newTestState(t, options)
	state.connectionReconnect = reconnectForever
	addForwardRule(t, state, "Database", freePort(t), "database.internal", 5432)
	state.Click(hitForwardRowEditList.At(int(state.selectedForwardID)))
	state.Click(hitForwardDialogResume)
	state.Click(hitForwardDialogSubmit)
	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))
	world.conns[0].set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	world.conns[0].set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseClosed
		status.Err = errors.Join(sshconn.ErrDisconnected, errors.New("network lost"))
	})
	state.Wake()
	if !state.forwards[0].pending || len(state.forwardTunnels) != 1 {
		t.Fatalf("forward after the drop = %+v tunnels=%d", state.forwards[0], len(state.forwardTunnels))
	}

	state.setReconnectPolicy(reconnectOff)
	forward := &state.forwards[0]
	if forward.pending || forward.lastError != state.messages.ForwardConnectionClosed || len(state.forwardTunnels) != 0 {
		t.Fatalf("forward with reconnect turned off = %+v tunnels=%d", *forward, len(state.forwardTunnels))
	}
}

func TestABackgroundTunnelFollowsAnEditedHost(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	addForwardRule(t, state, "Web", freePort(t), "web.internal", 8080)
	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))

	tunnel := state.forwardTunnels[0]
	index := state.hostIndex(tunnel.host.ID)
	previous := state.hosts[index]
	updated := previous
	updated.Address = "moved.example.com"
	state.replaceHost(index, previous, updated)
	if tunnel.host.Address != "moved.example.com" || tunnel.session.host.Address != "moved.example.com" {
		t.Fatalf("tunnel host=%q session host=%q", tunnel.host.Address, tunnel.session.host.Address)
	}
}

func TestConnectedTabIsPreferredOverANewTunnel(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	fake := connect(t, state, world)
	fake.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	addForwardRule(t, state, "Database", freePort(t), "database.internal", 5432)
	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))
	if state.forwards[0].runner == nil || len(world.conns) != 1 || len(state.forwardTunnels) != 0 {
		t.Fatalf("forward=%+v conns=%d tunnels=%d", state.forwards[0], len(world.conns), len(state.forwardTunnels))
	}
}

// startedForwardOverReconnectingSession is a forward that resumes after a
// reconnect, running over an established tab whose automatic reconnect setting
// is policy.
func startedForwardOverReconnectingSession(t *testing.T, policy reconnectPolicy) (*State, *world, *fakeConn, *time.Duration, *forwardRecord) {
	t.Helper()
	state, world, connection, clock := reconnectingSession(t, policy)
	addForwardRule(t, state, "Database", freePort(t), "database.internal", 5432)
	forward := &state.forwards[0]
	state.Click(hitForwardRowEditList.At(int(state.selectedForwardID)))
	state.Click(hitForwardDialogResume)
	state.Click(hitForwardDialogSubmit)
	if state.modal != modalNone || !forward.Resume {
		t.Fatalf("forward after choosing resume: modal=%d forward=%+v", state.modal, *forward)
	}
	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))
	if forward.runner == nil || forward.sessionID != state.sessions[0].ID {
		t.Fatalf("started forward = %+v", *forward)
	}
	return state, world, connection, clock, forward
}

func TestForwardResumesAfterAutomaticReconnect(t *testing.T) {
	state, world, connection, clock, forward := startedForwardOverReconnectingSession(t, reconnectThree)
	sessionID := forward.sessionID

	disconnectEstablished(connection, state)
	if forward.runner != nil || !forward.pending || forward.sessionID != sessionID || forward.lastError != "" {
		t.Fatalf("waiting forward = %+v", *forward)
	}
	if forward.status != forwardWaiting {
		t.Fatalf("waiting status = %v", forward.status)
	}

	*clock += time.Second
	state.Wake()
	if len(world.conns) != 2 || !forward.pending || forward.sessionID != sessionID {
		t.Fatalf("automatic dial conns=%d forward=%+v", len(world.conns), *forward)
	}
	world.conns[1].set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	if forward.runner == nil || forward.pending || forward.sessionID != sessionID || forward.lastError != "" {
		t.Fatalf("resumed forward = %+v", *forward)
	}
	// The listener is bound again on the same port.
	if got := forward.runner.Status().ListenAddress; got != forward.listenAddress() {
		t.Fatalf("resumed listener = %q, want %q", got, forward.listenAddress())
	}
}

func TestForwardStopsOnLostConnectionWhenAutomaticReconnectIsOff(t *testing.T) {
	state, _, connection, _, forward := startedForwardOverReconnectingSession(t, reconnectOff)
	disconnectEstablished(connection, state)
	if forward.runner != nil || forward.pending || forward.sessionID != 0 || forward.lastError != state.messages.ForwardConnectionClosed {
		t.Fatalf("forward without automatic reconnect = %+v", *forward)
	}
}

func TestForwardStopsWhenAutomaticReconnectGivesUp(t *testing.T) {
	state, world, connection, clock, forward := startedForwardOverReconnectingSession(t, reconnectThree)
	disconnectEstablished(connection, state)
	for _, delay := range []time.Duration{time.Second, 2 * time.Second, 4 * time.Second} {
		if !forward.pending {
			t.Fatalf("forward stopped before the retries ran out: %+v", *forward)
		}
		*clock += delay
		state.Wake()
		world.conns[len(world.conns)-1].set(func(status *sshconn.Status) {
			status.Phase = sshconn.PhaseFailed
			status.Err = errors.New("temporary network failure")
		})
		state.Wake()
	}
	if !state.sessions[0].reconnectExhausted {
		t.Fatal("retries did not run out")
	}
	if forward.runner != nil || forward.pending || forward.lastError != state.messages.ForwardConnectionClosed {
		t.Fatalf("forward after the last retry = %+v", *forward)
	}
	if forward.status != forwardStoppedError {
		t.Fatalf("status after the last retry = %v", forward.status)
	}
}

func TestForwardWithoutResumeStopsDespiteAutomaticReconnect(t *testing.T) {
	state, world, connection, clock, forward := startedForwardOverReconnectingSession(t, reconnectForever)
	state.Click(hitForwardRowEditList.At(int(state.selectedForwardID)))
	state.Click(hitForwardDialogResume)
	state.Click(hitForwardDialogSubmit)
	if state.modal != modalNone || forward.Resume {
		t.Fatalf("edited forward modal=%d forward=%+v", state.modal, *forward)
	}
	// Saving stopped it, as any edit does; start it again before the drop.
	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))
	if forward.runner == nil {
		t.Fatalf("restarted forward = %+v", *forward)
	}

	disconnectEstablished(connection, state)
	if !state.sessions[0].reconnectPending {
		t.Fatal("the tab did not plan a reconnect")
	}
	if forward.runner != nil || forward.pending || forward.lastError != state.messages.ForwardConnectionClosed {
		t.Fatalf("forward without resume = %+v", *forward)
	}
	*clock += time.Second
	state.Wake()
	world.conns[len(world.conns)-1].set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	if forward.runner != nil || forward.pending {
		t.Fatalf("forward without resume started after the reconnect: %+v", *forward)
	}
}

func TestForwardResumeChoiceIsOffByDefaultAndPersists(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	addForwardRule(t, state, "Web", freePort(t), "web.internal", 8080)
	addForwardRule(t, state, "Database", freePort(t), "db.internal", 5432)
	if state.forwards[0].Resume || state.forwards[1].Resume {
		t.Fatalf("new forwards = %+v", state.forwards)
	}

	state.selectedForwardID = state.forwards[1].ID
	state.Click(hitForwardRowEditList.At(int(state.selectedForwardID)))
	if state.forwardEditor.resume {
		t.Fatal("edit dialog shows resume on for a forward without it")
	}
	state.Click(hitForwardDialogResume)
	state.Click(hitForwardDialogSubmit)
	if !state.forwards[1].Resume {
		t.Fatalf("edited forward = %+v", state.forwards[1])
	}

	restarted := newTestState(t, options)
	resume := map[string]bool{}
	for _, forward := range restarted.forwards {
		resume[forward.Label] = forward.Resume
	}
	if len(resume) != 2 || resume["Web"] || !resume["Database"] {
		t.Fatalf("restored resume choices = %v", resume)
	}
	restarted.selectedForwardID = restarted.forwards[1].ID
	restarted.Click(hitForwardRowEditList.At(int(restarted.selectedForwardID)))
	if !restarted.forwardEditor.resume {
		t.Fatal("edit dialog did not load the saved resume choice")
	}
}

func TestForwardSavedBeforeTheResumeChoiceDoesNotResume(t *testing.T) {
	state := newTestState(t, testOptions(t))
	host := state.hosts[0]
	state.restoreForwards([]savedForward{{
		ID: 1, Label: "Old", HostLabel: host.Label, HostAddress: host.Address, HostUser: host.User, HostPort: host.Port,
		LocalPort: freePort(t), DestinationHost: "db.internal", DestinationPort: 5432,
	}})
	if len(state.forwards) != 1 || state.forwards[0].Resume {
		t.Fatalf("restored forwards = %+v", state.forwards)
	}
}

func TestWaitingForwardFollowsTheRetryItWaitsFor(t *testing.T) {
	stopped := func(t *testing.T, state *State, forward *forwardRecord) {
		t.Helper()
		if forward.runner != nil || forward.pending || forward.sessionID != 0 || forward.lastError != state.messages.ForwardConnectionClosed {
			t.Fatalf("forward = %+v", *forward)
		}
	}

	t.Run("cancel button", func(t *testing.T) {
		state, _, connection, _, forward := startedForwardOverReconnectingSession(t, reconnectForever)
		disconnectEstablished(connection, state)
		state.Click(hitConnCancelReconnect)
		if state.sessions[0].reconnectPending {
			t.Fatal("cancel did not stop the retry")
		}
		stopped(t, state, forward)
	})

	t.Run("setting turned off", func(t *testing.T) {
		state, _, connection, _, forward := startedForwardOverReconnectingSession(t, reconnectForever)
		disconnectEstablished(connection, state)
		state.setReconnectPolicy(reconnectOff)
		stopped(t, state, forward)
	})

	t.Run("tab closed", func(t *testing.T) {
		state, _, connection, _, forward := startedForwardOverReconnectingSession(t, reconnectForever)
		disconnectEstablished(connection, state)
		state.closeSession(state.sessions[0].ID)
		if forward.runner != nil || forward.pending || forward.sessionID != 0 {
			t.Fatalf("forward of a closed tab = %+v", *forward)
		}
	})

	t.Run("manual reconnect keeps it waiting", func(t *testing.T) {
		state, world, connection, _, forward := startedForwardOverReconnectingSession(t, reconnectForever)
		sessionID := forward.sessionID
		disconnectEstablished(connection, state)
		state.reconnect(&state.sessions[0])
		state.Wake()
		if len(world.conns) != 2 || !forward.pending || forward.sessionID != sessionID {
			t.Fatalf("manual dial conns=%d forward=%+v", len(world.conns), *forward)
		}
		world.conns[1].set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
		state.Wake()
		if forward.runner == nil || forward.pending {
			t.Fatalf("forward after manual reconnect = %+v", *forward)
		}
	})
}

func TestForwardCanStopRestartAndRemove(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	fake := connect(t, state, world)
	fake.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	addForwardRule(t, state, "Cache", freePort(t), "cache.internal", 6379)

	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))
	if state.forwards[0].runner == nil {
		t.Fatal("connected session did not start the forward")
	}
	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))
	if state.forwards[0].runner != nil || state.forwards[0].lastError != "" {
		t.Fatalf("stopped forward = %+v", state.forwards[0])
	}
	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))
	if state.forwards[0].runner == nil {
		t.Fatal("forward did not restart")
	}
	state.Click(hitForwardRowRemoveList.At(int(state.selectedForwardID)))
	if len(state.forwards) != 0 || state.selectedForwardID != 0 {
		t.Fatalf("remove left forwards=%+v selected=%d", state.forwards, state.selectedForwardID)
	}
	if restarted := newTestState(t, options); len(restarted.forwards) != 0 {
		t.Fatalf("removed forward was restored: %+v", restarted.forwards)
	}
}

// The buttons at the end of a forward's row act on that forward, not on
// whichever row the page has selected.
func TestForwardRowActionsActOnTheirOwnRow(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	fake := connect(t, state, world)
	fake.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	addForwardRule(t, state, "First", freePort(t), "first.internal", 8080)
	addForwardRule(t, state, "Second", freePort(t), "second.internal", 9090)
	first, second := state.forwards[0], state.forwards[1]
	state.selectedForwardID = second.ID

	state.Click(hitForwardRowToggleList.At(int(first.ID)))
	if state.forwards[0].runner == nil || state.forwards[1].runner != nil || state.selectedForwardID != second.ID {
		t.Fatalf("the first row's toggle started %+v and left the second %+v selected %d", state.forwards[0], state.forwards[1], state.selectedForwardID)
	}
	state.Click(hitForwardRowToggleList.At(int(first.ID)))
	if state.forwards[0].runner != nil {
		t.Fatalf("the first row's toggle did not stop it: %+v", state.forwards[0])
	}

	state.Click(hitForwardRowEditList.At(int(first.ID)))
	if state.modal != modalNewForward || !state.forwardEditor.editing || state.forwardEditor.forwardID != first.ID {
		t.Fatalf("the first row's edit opened modal=%d editing=%v forward=%d, want %d", state.modal, state.forwardEditor.editing, state.forwardEditor.forwardID, first.ID)
	}
	if state.forwardEditor.label.String() != first.Label {
		t.Fatalf("the first row's edit loaded %q, want %q", state.forwardEditor.label.String(), first.Label)
	}
	state.Click(hitForwardDialogCancel)

	state.selectedForwardID = second.ID
	state.Click(hitForwardRowRemoveList.At(int(first.ID)))
	if len(state.forwards) != 1 || state.forwards[0].ID != second.ID || state.selectedForwardID != second.ID {
		t.Fatalf("the first row's remove left forwards=%+v selected=%d", state.forwards, state.selectedForwardID)
	}
}

func TestForwardPagePaintsRowsDialogAndHostOptions(t *testing.T) {
	state := newTestState(t, testOptions(t))
	addForwardRule(t, state, "Web", freePort(t), "web.internal", 8080)
	canvas, texts := paintedTexts(state)
	if !contains(texts, state.messages.ForwardTitle) || !contains(texts, "Web") || !contains(texts, "web.internal") {
		t.Fatalf("forward page texts = %v", texts)
	}
	forward := state.forwards[0]
	for _, id := range []gfx.ID{
		hitForwardRowList.At(0), hitForwardRowEditList.At(int(forward.ID)),
		hitForwardRowToggleList.At(int(forward.ID)), hitForwardRowRemoveList.At(int(forward.ID)),
	} {
		if !hasHit(canvas, id) {
			t.Fatalf("forward page hits are missing %d: %+v", id, canvas.Hits())
		}
	}
	// A row's buttons are icons: each names itself for the pointer and for
	// assistive technology with the action it takes.
	for _, action := range []struct {
		id   gfx.ID
		hint string
	}{
		{hitForwardRowEditList.At(int(forward.ID)), state.messages.ForwardEdit},
		{hitForwardRowToggleList.At(int(forward.ID)), state.messages.ForwardStart},
		{hitForwardRowRemoveList.At(int(forward.ID)), state.messages.ForwardRemove},
	} {
		hit, ok := hitByID(canvas, action.id)
		if !ok || hit.Hint != action.hint || hit.Label != action.hint {
			t.Fatalf("row action %d hit=%+v, want hint %q", action.id, hit, action.hint)
		}
	}

	state.Click(hitForwardAdd)
	if state.modal != modalNewForward || state.EditorFor(hitForwardDialogLabel) == nil {
		t.Fatalf("forward dialog modal=%d editor=%v", state.modal, state.EditorFor(hitForwardDialogLabel))
	}
	clickPageLabel(t, state, gfx.RoleCombobox, state.messages.ForwardFieldHost)
	canvas, texts = paintedTexts(state)
	if !contains(texts, state.messages.ForwardDialogTitle) || !hasLabel(canvas, "Production", gfx.RoleOption) {
		t.Fatalf("forward dialog texts=%v hits=%+v", texts, canvas.Hits())
	}
}

// A card narrowed to the smallest window keeps each forward's three buttons
// inside its row, where the pointer can still reach them.
func TestForwardNarrowWindowRowActionsRemainReachable(t *testing.T) {
	state := newTestState(t, testOptions(t))
	addForwardRule(t, state, "Web", freePort(t), "web.internal", 8080)
	addForwardRule(t, state, "Db", freePort(t), "db.internal", 5432)
	state.activeSection = sectionForwards
	var canvas gfx.Canvas
	size := gfx.Size{Width: 960, Height: 640}
	state.Paint(&canvas, size)
	canvas = gfx.Canvas{}
	state.Paint(&canvas, size)

	row, ok := hitByID(&canvas, hitForwardRowList.At(0))
	if !ok || row.Bounds.Width <= 0 {
		t.Fatalf("a forward row is not painted at 960 pixels: %+v", row.Bounds)
	}
	for _, forward := range state.forwards {
		for _, action := range []gfx.ID{
			hitForwardRowEditList.At(int(forward.ID)),
			hitForwardRowToggleList.At(int(forward.ID)),
			hitForwardRowRemoveList.At(int(forward.ID)),
		} {
			hit, ok := hitByID(&canvas, action)
			if !ok || hit.Bounds.Width < 20 {
				t.Fatalf("forward %d action %d is missing or clipped at 960 pixels: %+v", forward.ID, action, hit.Bounds)
			}
			if hit.Bounds.X+hit.Bounds.Width > row.Bounds.X+row.Bounds.Width {
				t.Fatalf("forward %d action %d overflows the row: %+v past %+v", forward.ID, action, hit.Bounds, row.Bounds)
			}
		}
	}

	first := state.forwards[0]
	state.Click(hitForwardRowEditList.At(int(first.ID)))
	if state.modal != modalNewForward || !state.forwardEditor.editing || state.forwardEditor.forwardID != first.ID {
		t.Fatalf("a row's edit at 960 pixels opened modal=%d editing=%v forward=%d", state.modal, state.forwardEditor.editing, state.forwardEditor.forwardID)
	}
}

// The host picker filters by what identifies a host, not only its label:
// typing an address or an account narrows the list to the host that has it.
func TestForwardHostSelectChoosesStableHostID(t *testing.T) {
	state := newTestState(t, testOptions(t))
	for index := len(state.hosts); index < 9; index++ {
		host := Host{ID: state.nextHostID, Label: fmt.Sprintf("Host %d", index), Address: fmt.Sprintf("host-%d.example", index), User: "deploy", Port: 22}
		host.finish()
		state.hosts = append(state.hosts, host)
		state.nextHostID++
	}
	openForwardEditor(t, state)
	clickPageLabel(t, state, gfx.RoleCombobox, state.messages.ForwardFieldHost)
	pageComboboxType(t, state, state.messages.ForwardFieldHost, "Host 8")
	clickPageLabel(t, state, gfx.RoleOption, "Host 8")
	last := state.hosts[len(state.hosts)-1]
	if state.forwardEditor.hostID != last.ID {
		t.Fatalf("selected host=%d, want %d", state.forwardEditor.hostID, last.ID)
	}
}

func TestForwardsSteadyStatePaintDoesNotAllocate(t *testing.T) {
	state := newTestState(t, testOptions(t))
	addForwardRule(t, state, "Web", freePort(t), "web.internal", 8080)
	var canvas gfx.Canvas
	size := gfx.Size{Width: 1400, Height: 900}
	state.Paint(&canvas, size)
	allocations := testing.AllocsPerRun(100, func() {
		canvas.Reset()
		state.Paint(&canvas, size)
	})
	if allocations != 0 {
		t.Fatalf("forwards steady-state paint allocations = %v", allocations)
	}
}

func TestSOCKS5ForwardsSteadyStatePaintDoesNotAllocate(t *testing.T) {
	state := newTestState(t, testOptions(t))
	addSOCKS5ForwardRule(t, state, "Browser Proxy", freePort(t))
	var canvas gfx.Canvas
	size := gfx.Size{Width: 1400, Height: 900}
	state.Paint(&canvas, size)
	allocations := testing.AllocsPerRun(100, func() {
		canvas.Reset()
		state.Paint(&canvas, size)
	})
	if allocations != 0 {
		t.Fatalf("SOCKS5 forwards steady-state paint allocations = %v", allocations)
	}
}

func TestHTTPConnectForwardsSteadyStatePaintDoesNotAllocate(t *testing.T) {
	state := newTestState(t, testOptions(t))
	addHTTPConnectForwardRule(t, state, "HTTP Proxy", freePort(t))
	var canvas gfx.Canvas
	size := gfx.Size{Width: 1400, Height: 900}
	state.Paint(&canvas, size)
	allocations := testing.AllocsPerRun(100, func() {
		canvas.Reset()
		state.Paint(&canvas, size)
	})
	if allocations != 0 {
		t.Fatalf("HTTP CONNECT forwards steady-state paint allocations = %v", allocations)
	}
}

func TestRemoteForwardsSteadyStatePaintDoesNotAllocate(t *testing.T) {
	state := newTestState(t, testOptions(t))
	addRemoteForwardRule(t, state, "Remote", freePort(t), "127.0.0.1", 8080)
	var canvas gfx.Canvas
	size := gfx.Size{Width: 1400, Height: 900}
	state.Paint(&canvas, size)
	allocations := testing.AllocsPerRun(100, func() {
		canvas.Reset()
		state.Paint(&canvas, size)
	})
	if allocations != 0 {
		t.Fatalf("remote forwards steady-state paint allocations = %v", allocations)
	}
}

func BenchmarkPaintForwardsPage(b *testing.B) {
	state := newTestState(b, testOptions(b))
	addForwardRule(b, state, "Web", freePort(b), "web.internal", 8080)
	var canvas gfx.Canvas
	size := gfx.Size{Width: 1400, Height: 900}
	state.Paint(&canvas, size)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		canvas.Reset()
		state.Paint(&canvas, size)
	}
}

// pageComboboxID is the input of the page combobox named label, as painted.
func pageComboboxID(t testing.TB, state *State, label string) gfx.ID {
	t.Helper()
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	for _, hit := range canvas.Hits() {
		if hit.Role == gfx.RoleCombobox && hit.Label == label {
			return hit.ID
		}
	}
	t.Fatalf("no combobox %q is painted", label)
	return gfx.ID{}
}

// pageComboboxType types text into the page combobox named label, as the
// platform's text service does, and paints once so the list filters.
func pageComboboxType(t testing.TB, state *State, label, textValue string) {
	t.Helper()
	id := pageComboboxID(t, state, label)
	config := state.WindowConfig(app.Config{})
	input := config.TextInput(app.TextInputContext{ID: id})
	if input == nil {
		t.Fatalf("the combobox %q has no text input", label)
	}
	input.Editor.Insert(textValue)
	state.Paint(&gfx.Canvas{}, gfx.Size{Width: 1400, Height: 900})
}

func openForwardEditor(t testing.TB, state *State) {
	t.Helper()
	state.Click(hitPortForwarding)
	state.Click(hitForwardAdd)
	if state.modal != modalNewForward {
		t.Fatalf("forward modal = %d", state.modal)
	}
}

func addForwardRule(t testing.TB, state *State, label string, localPort uint16, destination string, destinationPort uint16) {
	t.Helper()
	openForwardEditor(t, state)
	replaceForwardField(state, hitForwardDialogLabel, label)
	replaceForwardField(state, hitForwardDialogLocalPort, fmt.Sprint(localPort))
	replaceForwardField(state, hitForwardDialogDestination, destination)
	replaceForwardField(state, hitForwardDialogDestinationPort, fmt.Sprint(destinationPort))
	if result := windowKeyRoutes(state, gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitForwardDialogDestinationPort}); !result.Handled {
		t.Fatal("Enter did not submit the forward dialog")
	}
	if state.modal != modalNone || state.forwardDialogError != "" {
		t.Fatalf("forward submit modal=%d error=%q", state.modal, state.forwardDialogError)
	}
}

func addForwardRuleWithBind(t testing.TB, state *State, label, bind string, localPort uint16, destination string, destinationPort uint16) {
	t.Helper()
	openForwardEditor(t, state)
	replaceForwardField(state, hitForwardDialogLabel, label)
	replaceForwardField(state, hitForwardDialogBindAddress, bind)
	replaceForwardField(state, hitForwardDialogLocalPort, fmt.Sprint(localPort))
	replaceForwardField(state, hitForwardDialogDestination, destination)
	replaceForwardField(state, hitForwardDialogDestinationPort, fmt.Sprint(destinationPort))
	if result := windowKeyRoutes(state, gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitForwardDialogDestinationPort}); !result.Handled {
		t.Fatal("Enter did not submit the forward dialog")
	}
	if state.modal != modalNone || state.forwardDialogError != "" {
		t.Fatalf("forward submit modal=%d error=%q", state.modal, state.forwardDialogError)
	}
}

// addForwardRuleOnHost saves a local forward the way addForwardRule does, but on
// the host the given filter narrows the picker to.
func addForwardRuleOnHost(t testing.TB, state *State, label string, localPort uint16, destination string, destinationPort uint16, hostFilter string) {
	t.Helper()
	openForwardEditor(t, state)
	clickPageLabel(t, state, gfx.RoleCombobox, state.messages.ForwardFieldHost)
	pageComboboxType(t, state, state.messages.ForwardFieldHost, hostFilter)
	clickPageLabel(t, state, gfx.RoleOption, "Staging")
	replaceForwardField(state, hitForwardDialogLabel, label)
	replaceForwardField(state, hitForwardDialogLocalPort, fmt.Sprint(localPort))
	replaceForwardField(state, hitForwardDialogDestination, destination)
	replaceForwardField(state, hitForwardDialogDestinationPort, fmt.Sprint(destinationPort))
	if result := windowKeyRoutes(state, gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitForwardDialogDestinationPort}); !result.Handled {
		t.Fatal("Enter did not submit the forward dialog")
	}
	if state.modal != modalNone || state.forwardDialogError != "" {
		t.Fatalf("forward submit modal=%d error=%q", state.modal, state.forwardDialogError)
	}
}

func addSOCKS5ForwardRule(t testing.TB, state *State, label string, localPort uint16) {
	t.Helper()
	openForwardEditor(t, state)
	clickSettingsChoice(t, state, state.messages.ForwardModeSOCKS5)
	replaceForwardField(state, hitForwardDialogLabel, label)
	replaceForwardField(state, hitForwardDialogLocalPort, fmt.Sprint(localPort))
	if result := windowKeyRoutes(state, gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitForwardDialogLocalPort}); !result.Handled {
		t.Fatal("Enter did not submit the SOCKS5 forward dialog")
	}
	if state.modal != modalNone || state.forwardDialogError != "" {
		t.Fatalf("SOCKS5 forward submit modal=%d error=%q", state.modal, state.forwardDialogError)
	}
}

func addRemoteForwardRule(t testing.TB, state *State, label string, remotePort uint16, destination string, destinationPort uint16) {
	t.Helper()
	openForwardEditor(t, state)
	clickSettingsChoice(t, state, state.messages.ForwardModeRemote)
	replaceForwardField(state, hitForwardDialogLabel, label)
	replaceForwardField(state, hitForwardDialogLocalPort, fmt.Sprint(remotePort))
	replaceForwardField(state, hitForwardDialogDestination, destination)
	replaceForwardField(state, hitForwardDialogDestinationPort, fmt.Sprint(destinationPort))
	if result := windowKeyRoutes(state, gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitForwardDialogDestinationPort}); !result.Handled {
		t.Fatal("Enter did not submit the remote forward dialog")
	}
	if state.modal != modalNone || state.forwardDialogError != "" {
		t.Fatalf("remote forward submit modal=%d error=%q", state.modal, state.forwardDialogError)
	}
}

func waitForward(t testing.TB, state *State, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !ready() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for forward state")
		}
		state.Wake()
		time.Sleep(time.Millisecond)
	}
}

func waitForwardResult(t testing.TB, state *State) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for len(state.forwardStarts) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for forward start result")
		}
		time.Sleep(time.Millisecond)
	}
	state.Wake()
}

func addHTTPConnectForwardRule(t testing.TB, state *State, label string, localPort uint16) {
	t.Helper()
	openForwardEditor(t, state)
	clickSettingsChoice(t, state, state.messages.ForwardModeHTTPConnect)
	replaceForwardField(state, hitForwardDialogLabel, label)
	replaceForwardField(state, hitForwardDialogLocalPort, fmt.Sprint(localPort))
	if result := windowKeyRoutes(state, gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitForwardDialogLocalPort}); !result.Handled {
		t.Fatal("Enter did not submit the HTTP CONNECT forward dialog")
	}
	if state.modal != modalNone || state.forwardDialogError != "" {
		t.Fatalf("HTTP CONNECT forward submit modal=%d error=%q", state.modal, state.forwardDialogError)
	}
}

func forwardEchoServer(t testing.TB) net.Listener {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer connection.Close()
				buffer := make([]byte, 4096)
				for {
					count, err := connection.Read(buffer)
					if count > 0 {
						_, _ = connection.Write([]byte(strings.ToUpper(string(buffer[:count]))))
					}
					if err != nil {
						return
					}
				}
			}()
		}
	}()
	return listener
}

func writeForwardTestBytes(t testing.TB, writer io.Writer, data []byte) {
	t.Helper()
	for _, value := range data {
		if _, err := writer.Write([]byte{value}); err != nil {
			t.Fatal(err)
		}
	}
}

func readForwardTestBytes(t testing.TB, reader io.Reader, want []byte) {
	t.Helper()
	got := make([]byte, len(want))
	if _, err := io.ReadFull(reader, got); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("bytes = %v, want %v", got, want)
	}
}

func TestForwardEditModifiesAndPersists(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	port1 := freePort(t)
	port2 := freePort(t)
	addForwardRule(t, state, "Web", port1, "web.internal", 8080)
	addForwardRule(t, state, "Database", port2, "db.internal", 5432)

	// Select first forward and edit
	state.selectedForwardID = state.forwards[0].ID
	state.Click(hitForwardRowEditList.At(int(state.selectedForwardID)))
	if state.modal != modalNewForward || !state.forwardEditor.editing || state.forwardEditor.forwardID != state.forwards[0].ID {
		t.Fatalf("edit forward modal=%d editing=%v forwardID=%d", state.modal, state.forwardEditor.editing, state.forwardEditor.forwardID)
	}
	if state.forwardEditor.value(forwardFieldLabel) != "Web" || state.forwardEditor.value(forwardFieldLocalPort) != fmt.Sprint(port1) {
		t.Fatalf("editor prefill: label=%q port=%q", state.forwardEditor.value(forwardFieldLabel), state.forwardEditor.value(forwardFieldLocalPort))
	}

	// Keeping own label and port should be valid
	if err := state.forwardEditor.validate(state); err != "" {
		t.Fatalf("validating own unchanged forward failed: %q", err)
	}

	// Renaming to another existing forward's label should fail validation
	replaceForwardField(state, hitForwardDialogLabel, "Database")
	if err := state.forwardEditor.validate(state); err != state.messages.ErrForwardNameTaken {
		t.Fatalf("expected ErrForwardNameTaken, got %q", err)
	}

	// Modify to unique values
	newPort := freePort(t)
	replaceForwardField(state, hitForwardDialogLabel, "Web Service")
	replaceForwardField(state, hitForwardDialogLocalPort, fmt.Sprint(newPort))
	replaceForwardField(state, hitForwardDialogDestination, "web2.internal")
	replaceForwardField(state, hitForwardDialogDestinationPort, "8443")

	state.Click(hitForwardDialogSubmit)
	if state.modal != modalNone || state.forwardDialogError != "" {
		t.Fatalf("submit edit forward: modal=%d error=%q", state.modal, state.forwardDialogError)
	}
	if len(state.forwards) != 2 {
		t.Fatalf("forwards count = %d, want 2", len(state.forwards))
	}
	edited := state.forwards[0]
	if edited.Label != "Web Service" || edited.LocalPort != newPort || edited.DestinationHost != "web2.internal" || edited.DestinationPort != 8443 {
		t.Fatalf("edited forward = %+v", edited)
	}
	if !strings.HasPrefix(state.status, state.messages.ForwardUpdated) {
		t.Fatalf("status = %q, want prefix %q", state.status, state.messages.ForwardUpdated)
	}

	// Verify persistence
	restarted := newTestState(t, options)
	if len(restarted.forwards) != 2 {
		t.Fatalf("restored forwards count = %d, want 2: %+v", len(restarted.forwards), restarted.forwards)
	}
	var restored forwardRecord
	for _, f := range restarted.forwards {
		if f.Label == "Web Service" {
			restored = f
			break
		}
	}
	if restored.Label != "Web Service" || restored.LocalPort != newPort || restored.DestinationHost != "web2.internal" || restored.DestinationPort != 8443 {
		t.Fatalf("restored forward = %+v", restored)
	}
}

// A forward keeps the number it was saved with, so a window that reloads the
// catalog does not re-point a dialog that was opened on it at another forward.
func TestAForwardKeepsItsSavedNumberAcrossAReload(t *testing.T) {
	state := newTestState(t, testOptions(t))
	host := state.hosts[0]
	saved := func(id uint32, label string, port uint16) savedForward {
		return savedForward{
			ID: id, Label: label, Mode: "local", HostLabel: host.Label, HostAddress: host.Address,
			HostUser: host.User, HostPort: host.Port, LocalPort: port,
			DestinationHost: "127.0.0.1", DestinationPort: 80,
		}
	}
	state.restoreForwards([]savedForward{saved(7, "Seven", 9107), saved(3, "Three", 9103)})
	if got := [2]uint32{state.forwards[0].ID, state.forwards[1].ID}; got != [2]uint32{7, 3} {
		t.Fatalf("restored numbers = %v, want the saved 7 and 3", got)
	}
	if state.nextForwardID != 8 {
		t.Fatalf("next forward number = %d, want one past the largest saved", state.nextForwardID)
	}

	// A record older than the number gets the lowest free one, and the numbers
	// already in use are not handed out again.
	state.restoreForwards([]savedForward{saved(7, "Seven", 9107), saved(0, "Legacy", 9108)})
	if got := [2]uint32{state.forwards[0].ID, state.forwards[1].ID}; got != [2]uint32{7, 1} {
		t.Fatalf("numbers after a legacy record = %v, want 7 and the free 1", got)
	}
}

// Saving an edit whose forward is gone reports it instead of quietly adding a
// second copy under a new number.
func TestEditingAForwardThatIsGoneReportsItInsteadOfAddingACopy(t *testing.T) {
	state := newTestState(t, testOptions(t))
	port := freePort(t)
	addForwardRule(t, state, "Web", port, "web.internal", 8080)

	state.selectedForwardID = state.forwards[0].ID
	state.Click(hitForwardRowEditList.At(int(state.selectedForwardID)))
	if state.modal != modalNewForward || !state.forwardEditor.editing {
		t.Fatalf("edit dialog = %d editing=%v", state.modal, state.forwardEditor.editing)
	}
	// The record goes away under the open dialog, as it does when another window
	// removes it.
	state.forwards = nil
	state.Click(hitForwardDialogSubmit)
	if state.forwardDialogError != state.messages.ErrForwardEditMissing {
		t.Fatalf("error = %q, want %q", state.forwardDialogError, state.messages.ErrForwardEditMissing)
	}
	if len(state.forwards) != 0 {
		t.Fatalf("forwards = %+v, want no copy appended", state.forwards)
	}
	if state.modal != modalNewForward {
		t.Fatalf("the dialog closed on a failed save: modal = %d", state.modal)
	}
}

// Editing a forward whose SSH host was removed asks for a host rather than
// moving the tunnel to whichever host happens to be first.
func TestEditingAForwardWhoseHostIsGoneAsksForAHost(t *testing.T) {
	state := newTestState(t, testOptions(t))
	addForwardRule(t, state, "Web", freePort(t), "web.internal", 8080)

	state.selectedForwardID = state.forwards[0].ID
	state.Click(hitForwardRowEditList.At(int(state.selectedForwardID)))
	if state.modal != modalNewForward {
		t.Fatalf("edit dialog = %d", state.modal)
	}
	// The dialog opens on the host the forward travels through, not on some
	// other one: another host would move the tunnel as soon as the form is saved.
	if state.forwardEditor.hostID != state.hosts[0].ID {
		t.Fatalf("the dialog opened on host %d, want the saved one %d", state.forwardEditor.hostID, state.hosts[0].ID)
	}
	// With that host gone, saving reports why instead of picking a replacement.
	state.hosts = nil
	state.forwardEditor.hostID = 0
	if err := state.forwardEditor.validate(state); err != state.messages.ErrForwardHostMissing {
		t.Fatalf("error = %q, want %q", err, state.messages.ErrForwardHostMissing)
	}
}

func readForwardHTTPConnectResponse(t testing.TB, reader *bufio.Reader, wantStatus string) {
	t.Helper()
	status, err := reader.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimRight(status, "\r\n") != wantStatus {
		t.Fatalf("status = %q, want %q", status, wantStatus)
	}
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if line == "\r\n" {
			return
		}
	}
}

func replaceForwardField(state *State, hit gfx.ID, value string) {
	editor := state.EditorFor(hit)
	editor.SetSelection(text.Range{Start: 0, End: editor.RuneCount()})
	editor.Insert(value)
}

func freePort(t testing.TB) uint16 {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := uint16(listener.Addr().(*net.TCPAddr).Port)
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	return port
}

func hasHit(canvas *gfx.Canvas, id gfx.ID) bool {
	if _, ok := menuRowLabel(id); ok {
		_, found := hitByID(canvas, id)
		return found
	}
	for _, hit := range canvas.Hits() {
		if hit.ID == id {
			return true
		}
	}
	return false
}

type delayedCloseListener struct {
	net.Listener
	started chan struct{}
	release chan struct{}
}

func (listener *delayedCloseListener) Close() error {
	close(listener.started)
	<-listener.release
	return listener.Listener.Close()
}

// The open host list belongs to the keyboard too: arrows move the highlighted
// row past disabled hosts, and Enter chooses it.
func TestForwardHostSelectTakesTheArrowKeys(t *testing.T) {
	state := newTestState(t, testOptions(t))
	openForwardEditor(t, state)
	clickPageLabel(t, state, gfx.RoleCombobox, state.messages.ForwardFieldHost)
	input := pageComboboxID(t, state, state.messages.ForwardFieldHost)
	if result := windowKeyRoutes(state, gfx.KeyEvent{Key: gfx.KeyDown, Target: input}); !result.Handled {
		t.Fatalf("Down was not taken: %+v", result)
	}
	result := windowKeyRoutes(state, gfx.KeyEvent{Key: gfx.KeyEnter, Target: input})
	paintAt(state, gfx.Size{Width: 1400, Height: 900})
	if !result.Handled || state.forwardEditor.hostID != state.hosts[1].ID {
		t.Fatalf("Enter = %+v host=%d, want the second host", result, state.forwardEditor.hostID)
	}
}

// Typing filters the open list instead of closing it: only the hosts whose
// name, address or account match stay, and Enter chooses the one left.
func TestForwardHostSelectFiltersWhileTyping(t *testing.T) {
	state := newTestState(t, testOptions(t))
	openForwardEditor(t, state)
	clickPageLabel(t, state, gfx.RoleCombobox, state.messages.ForwardFieldHost)
	var staging uint32
	for _, host := range state.hosts {
		if host.Label == "Staging" {
			staging = host.ID
		}
	}
	pageComboboxType(t, state, state.messages.ForwardFieldHost, "stag")
	input := pageComboboxID(t, state, state.messages.ForwardFieldHost)
	result := windowKeyRoutes(state, gfx.KeyEvent{Key: gfx.KeyEnter, Target: input})
	paintAt(state, gfx.Size{Width: 1400, Height: 900})
	if !result.Handled || state.forwardEditor.hostID != staging {
		t.Fatalf("Enter = %+v host=%d, want Staging", result, state.forwardEditor.hostID)
	}
}

// Tab leaves an open host list: the picker asks the runtime to settle the close
// first, then traverse the page, instead of cycling through the options.
func TestTabClosesAnOpenSelectBeforeTraversal(t *testing.T) {
	state := newTestState(t, testOptions(t))
	openForwardEditor(t, state)
	clickPageLabel(t, state, gfx.RoleCombobox, state.messages.ForwardFieldHost)
	input := pageComboboxID(t, state, state.messages.ForwardFieldHost)
	result := windowKeyRoutes(state, gfx.KeyEvent{Key: gfx.KeyTab, Target: input})
	if !result.ContinueTraversal || !result.Handled {
		t.Fatalf("Tab = %+v, want close then traversal", result)
	}
}

// A server that refuses forwarded channels can still carry a forward through a
// shell: the relay switch makes each accepted connection run a program there
// instead of opening a channel, and that program's input and output are the
// stream.
func TestForwardThroughTheHostsShellUsesTheRelayInsteadOfAChannel(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	fake := connect(t, state, world)
	fake.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()

	target := forwardEchoServer(t)
	fake.dial = func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("direct-tcpip disabled")
	}
	fake.shellDial = func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", target.Addr().String())
	}
	addViaShellForwardRule(t, state, "Bastion Web", freePort(t), "127.0.0.1", 3336)

	forward := &state.forwards[0]
	if !forward.ViaShell || forward.Relay != "ncat %h %p" {
		t.Fatalf("forward = %+v", *forward)
	}
	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))
	waitForward(t, state, func() bool { return forward.runner != nil })
	client, err := net.Dial("tcp", forward.runner.Status().ListenAddress)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	writeForwardTestBytes(t, client, []byte("through the shell"))
	readForwardTestBytes(t, client, []byte("THROUGH THE SHELL"))

	fake.mu.Lock()
	channels := len(fake.dialCalls)
	shellDials := append([]fakeShellDialCall(nil), fake.shellDialCalls...)
	fake.mu.Unlock()
	if channels != 0 {
		t.Fatalf("the forward opened %d forwarded channels", channels)
	}
	if len(shellDials) != 1 || shellDials[0] != (fakeShellDialCall{command: "ncat %h %p", address: "127.0.0.1:3336"}) {
		t.Fatalf("shell relay calls = %+v", shellDials)
	}
	state.Click(hitForwardRowToggleList.At(int(state.selectedForwardID)))

	restarted := newTestState(t, options)
	if len(restarted.forwards) != 1 || !restarted.forwards[0].ViaShell || restarted.forwards[0].Relay != "ncat %h %p" {
		t.Fatalf("restored forward = %+v", restarted.forwards)
	}
}

// A forward the server refuses says where the way out is, instead of repeating
// the protocol's own words; one that already relayed says the relay was refused.
func TestARefusedForwardExplainsTheShellRelay(t *testing.T) {
	messages := i18n.For(i18n.English)
	refused := &ssh.OpenChannelError{Reason: ssh.Prohibited}
	if got := forwardFailureText(messages, forwardRecord{}, refused); got != messages.ForwardRefusedHint {
		t.Fatalf("refused detail = %q", got)
	}
	if got := forwardFailureText(messages, forwardRecord{ViaShell: true}, refused); got != messages.ForwardRelayRefused {
		t.Fatalf("relayed detail = %q", got)
	}
	other := errors.New("connection refused")
	if got := forwardFailureText(messages, forwardRecord{}, other); got != other.Error() {
		t.Fatalf("other detail = %q", got)
	}
}

func addViaShellForwardRule(t testing.TB, state *State, label string, localPort uint16, destination string, destinationPort uint16) {
	t.Helper()
	openForwardEditor(t, state)
	replaceForwardField(state, hitForwardDialogLabel, label)
	replaceForwardField(state, hitForwardDialogLocalPort, fmt.Sprint(localPort))
	replaceForwardField(state, hitForwardDialogDestination, destination)
	replaceForwardField(state, hitForwardDialogDestinationPort, fmt.Sprint(destinationPort))
	state.Click(hitForwardDialogViaShell)
	replaceForwardField(state, hitForwardDialogRelay, "ncat %h %p")
	if result := windowKeyRoutes(state, gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitForwardDialogRelay}); !result.Handled {
		t.Fatal("Enter did not submit the forward dialog")
	}
	if state.modal != modalNone || state.forwardDialogError != "" {
		t.Fatalf("forward submit modal=%d error=%q", state.modal, state.forwardDialogError)
	}
}

func TestForwardWithAutoStartStartsWhenATabConnectsToItsHost(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	addForwardRule(t, state, "Auto", freePort(t), "db.internal", 5432)
	addForwardRule(t, state, "Manual", freePort(t), "web.internal", 8080)
	state.selectedForwardID = state.forwards[0].ID
	state.Click(hitForwardRowEditList.At(int(state.selectedForwardID)))
	if state.forwardEditor.autoStart {
		t.Fatal("a new forward starts with its host by default")
	}
	state.Click(hitForwardDialogAutoStart)
	state.Click(hitForwardDialogSubmit)
	if !state.forwards[0].AutoStart {
		t.Fatalf("edited forward = %+v", state.forwards[0])
	}

	restarted := newTestState(t, options)
	if !restarted.forwards[0].AutoStart || restarted.forwards[1].AutoStart {
		t.Fatalf("restored auto-start choices = %+v", restarted.forwards)
	}

	state.activeSection = sectionHosts
	fake := connect(t, state, world)
	if state.forwards[0].runner != nil {
		t.Fatal("forward started before its host was connected")
	}
	fake.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	if state.forwards[0].runner == nil || state.forwards[0].sessionID != state.sessions[0].ID {
		t.Fatalf("auto-start forward = %+v", state.forwards[0])
	}
	if state.forwards[1].runner != nil {
		t.Fatalf("forward without auto-start was started: %+v", state.forwards[1])
	}
}

func TestForwardRuntimeRefusalShowsDeduplicatedNotice(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	fake := connect(t, state, world)
	fake.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()

	fake.dial = func(context.Context, string, string) (net.Conn, error) {
		return nil, &ssh.OpenChannelError{Reason: ssh.Prohibited, Message: "open failed"}
	}
	addForwardRule(t, state, "PermitOpen Refused", freePort(t), "127.0.0.1", 3306)
	refusedFwd := &state.forwards[0]

	// Starting a forward does not produce speculative warnings before a connection is actually refused.
	state.Click(hitForwardRowToggleList.At(int(refusedFwd.ID)))
	waitForward(t, state, func() bool { return refusedFwd.runner != nil })
	if want := "0 active · 0 accepted · 0 B up · 0 B down"; refusedFwd.status != forwardRunning || refusedFwd.detail != want {
		t.Fatalf("running forward status = %v, detail = %q, want running and %q", refusedFwd.status, refusedFwd.detail, want)
	}
	if len(state.fileNotices.items) != 0 {
		t.Fatalf("unexpected speculative notice on start: %+v", state.fileNotices.items)
	}

	// First refused connection triggers a visible toast notice and updates the row detail.
	client1, err := net.Dial("tcp", refusedFwd.runner.Status().ListenAddress)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(client1)
	_ = client1.Close()

	waitForward(t, state, func() bool { return len(state.fileNotices.items) == 1 })
	if got := state.fileNotices.items[0]; got.title != "PermitOpen Refused" || got.detail != state.messages.ForwardRefusedHint {
		t.Fatalf("notice = %+v, want title %q and detail %q", got, "PermitOpen Refused", state.messages.ForwardRefusedHint)
	}
	if refusedFwd.status != forwardRunningError || refusedFwd.detail != state.messages.ForwardRefusedHint {
		t.Fatalf("forward status = %v, detail = %q, want running with errors and %q", refusedFwd.status, refusedFwd.detail, state.messages.ForwardRefusedHint)
	}

	// Subsequent refused connections on the same running forward do not spam duplicate notices.
	client2, err := net.Dial("tcp", refusedFwd.runner.Status().ListenAddress)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(client2)
	_ = client2.Close()
	state.Wake()
	if len(state.fileNotices.items) != 1 {
		t.Fatalf("expected 1 deduplicated notice, got %d", len(state.fileNotices.items))
	}
	state.Click(hitForwardRowToggleList.At(int(refusedFwd.ID)))
}

func TestRemoteForwardRefusedShowsLocalizedWarning(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	fake := connect(t, state, world)
	fake.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()

	fake.listen = func(string, string) (net.Listener, error) {
		return nil, errors.New("ssh: tcpip-forward request denied by peer")
	}
	openForwardEditor(t, state)
	state.forwardEditor.mode = portforward.ModeRemote
	replaceForwardField(state, hitForwardDialogLabel, "Remote Web")
	replaceForwardField(state, hitForwardDialogLocalPort, "18080")
	replaceForwardField(state, hitForwardDialogDestination, "127.0.0.1")
	replaceForwardField(state, hitForwardDialogDestinationPort, "8080")
	state.Click(hitForwardDialogSubmit)

	forward := &state.forwards[0]
	state.Click(hitForwardRowToggleList.At(int(forward.ID)))
	waitForward(t, state, func() bool { return !forward.starting && forward.lastError != "" })
	if forward.lastError != state.messages.ForwardRemoteRefusedHint {
		t.Fatalf("lastError = %q, want %q", forward.lastError, state.messages.ForwardRemoteRefusedHint)
	}
	if len(state.fileNotices.items) != 1 || state.fileNotices.items[0].detail != state.messages.ForwardRemoteRefusedHint {
		t.Fatalf("notices = %+v, want remote forward refused warning", state.fileNotices.items)
	}
}
