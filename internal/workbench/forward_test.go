package workbench

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"motty/internal/portforward"
	"motty/internal/sshconn"
)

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

func TestForwardBindAddressesSurviveRestart(t *testing.T) {
	state := newTestState(t, testOptions(t))
	addForwardRuleWithBind(t, state, "IPv4", "127.0.0.1", 8080, "example.test", 80)
	addForwardRuleWithBind(t, state, "IPv6", "::1", 8080, "example.test", 80)
	saved := state.snapshot()
	if _, shared := saved.ForwardBindAddresses[forwardBindKey(state.forwards[1])]; shared {
		t.Fatalf("duplicate-endpoint forwards used the endpoint-only key: %v", saved.ForwardBindAddresses)
	}
	if got := saved.ForwardBindAddresses[labeledForwardBindKey(state.forwards[1])]; got != "::1" {
		t.Fatalf("labeled bind address = %q, want %q", got, "::1")
	}

	restarted := newTestState(t, testOptions(t))
	restarted.restoreForwardsWithBindAddresses(saved.Forwards, saved.ForwardBindAddresses)
	if len(restarted.forwards) != 2 {
		t.Fatalf("restored forwards = %+v", restarted.forwards)
	}
	for index, want := range []string{"127.0.0.1", "::1"} {
		if got := restarted.forwards[index].listenHost(); got != want {
			t.Errorf("forward %q bind address = %q, want %q", restarted.forwards[index].Label, got, want)
		}
	}
}

func TestForwardBindAddressesDoNotFollowReassignedIDs(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	addForwardRuleWithBind(t, state, "Local", "0.0.0.0", 8080, "example.test", 80)
	saved := state.snapshot()
	synced := saved.Forwards[0]
	synced.Label, synced.LocalPort = "Synced", 8081

	// Sync can insert a different rule with the same device-assigned ID first,
	// causing the local rule to be renumbered.
	state.restoreForwardsWithBindAddresses([]savedForward{synced, saved.Forwards[0]}, saved.ForwardBindAddresses)
	if len(state.forwards) != 2 || state.forwards[0].ID != synced.ID || state.forwards[1].ID == synced.ID {
		t.Fatalf("restored forwards = %+v", state.forwards)
	}
	if got := state.forwards[0].listenHost(); got != defaultForwardBindAddress {
		t.Fatalf("synced forward inherited local bind address %q", got)
	}
	if got := state.forwards[1].listenHost(); got != "0.0.0.0" {
		t.Fatalf("renumbered local forward bind address = %q, want %q", got, "0.0.0.0")
	}

	if err := state.saveWithResult(); err != nil {
		t.Fatal(err)
	}
	reloaded := newTestState(t, options)
	if len(reloaded.forwards) != 2 || reloaded.forwards[0].ID != synced.ID || reloaded.forwards[1].ID == synced.ID {
		t.Fatalf("reloaded forwards = %+v", reloaded.forwards)
	}
	if got := reloaded.forwards[0].listenHost(); got != defaultForwardBindAddress {
		t.Fatalf("reloaded synced forward bind address = %q, want %q", got, defaultForwardBindAddress)
	}
	if got := reloaded.forwards[1].listenHost(); got != "0.0.0.0" {
		t.Fatalf("reloaded local forward bind address = %q, want %q", got, "0.0.0.0")
	}
}

func TestForwardBindAddressesSurviveRename(t *testing.T) {
	for _, id := range []uint32{0, 7} {
		t.Run(fmt.Sprint(id), func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			entry := savedForward{
				ID: id, Label: "Original", HostAddress: "prod.example.com", HostUser: "deploy", HostPort: 22,
				LocalPort: 8080, DestinationHost: "example.test", DestinationPort: 80,
			}
			key := joinKey("", "prod.example.com", "deploy", "22", "8080", "example.test", "80")
			record, ok := forwardRecordFromSaved(entry, id)
			if !ok {
				t.Fatalf("invalid forward fixture: %+v", entry)
			}
			labeledKey := labeledForwardBindKey(record)
			state.restoreForwardsWithBindAddresses([]savedForward{entry}, map[string]string{labeledKey: "::1"})
			if len(state.forwards) != 1 || state.forwards[0].listenHost() != "::1" {
				t.Fatalf("restored labeled forward = %+v", state.forwards)
			}
			saved := state.snapshot()
			if len(saved.ForwardBindAddresses) != 2 || saved.ForwardBindAddresses[key] != "::1" || saved.ForwardBindAddresses[labeledKey] != "::1" {
				t.Fatalf("snapshot bind addresses = %v, want %q and %q: %q", saved.ForwardBindAddresses, key, labeledKey, "::1")
			}
			renamed := saved.Forwards[0]
			renamed.Label = "Renamed"
			state.restoreForwardsWithBindAddresses([]savedForward{renamed}, saved.ForwardBindAddresses)
			if len(state.forwards) != 1 || state.forwards[0].listenHost() != "::1" {
				t.Fatalf("renamed forward = %+v", state.forwards)
			}
		})
	}
}

func TestSyncedForwardWithSameEndpointsStaysLoopback(t *testing.T) {
	state := newTestState(t, testOptions(t))
	addForwardRuleWithBind(t, state, "Local", "0.0.0.0", 8080, "example.test", 80)
	local := state.forwards[0]
	saved := state.snapshot()
	if len(saved.ForwardBindAddresses) != 2 ||
		saved.ForwardBindAddresses[labeledForwardBindKey(local)] != "0.0.0.0" ||
		saved.ForwardBindAddresses[forwardBindKey(local)] != "0.0.0.0" {
		t.Fatalf("unique bind addresses = %v", saved.ForwardBindAddresses)
	}
	synced := saved.Forwards[0]
	synced.Label = "Synced"
	state.restoreForwardsWithBindAddresses([]savedForward{synced, saved.Forwards[0]}, saved.ForwardBindAddresses)
	if len(state.forwards) != 2 {
		t.Fatalf("restored forwards = %+v", state.forwards)
	}
	if got := state.forwards[0].listenHost(); got != defaultForwardBindAddress {
		t.Fatalf("synced forward bind address = %q, want %q", got, defaultForwardBindAddress)
	}
	if got := state.forwards[1].listenHost(); got != "0.0.0.0" {
		t.Fatalf("local forward bind address = %q, want %q", got, "0.0.0.0")
	}

	// Legacy data from main has only the endpoint-only key, so both rules still load it.
	state.restoreForwardsWithBindAddresses([]savedForward{synced, saved.Forwards[0]}, map[string]string{forwardBindKey(local): "0.0.0.0"})
	if len(state.forwards) != 2 || state.forwards[0].listenHost() != "0.0.0.0" || state.forwards[1].listenHost() != "0.0.0.0" {
		t.Fatalf("legacy duplicate bind addresses = %+v", state.forwards)
	}
}

func TestForwardWithAutoStartStartsWhenATabConnectsToItsHost(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	addForwardRule(t, state, "Auto", freePort(t), "db.internal", 5432)
	addForwardRule(t, state, "Manual", freePort(t), "web.internal", 8080)
	state.selectedForwardID = state.forwards[0].ID
	state.Click(hitForwardRowEditList.At(int(state.selectedForwardID)))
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

func TestForwardWithAutoStartStartsWhenMottyOpens(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	addForwardRule(t, state, "Auto", freePort(t), "db.internal", 5432)
	addForwardRule(t, state, "Manual", freePort(t), "web.internal", 8080)
	state.selectedForwardID = state.forwards[0].ID
	state.Click(hitForwardRowEditList.At(int(state.selectedForwardID)))
	state.Click(hitForwardDialogAutoStart)
	state.Click(hitForwardDialogSubmit)
	if !state.forwards[0].AutoStart || state.forwards[1].AutoStart {
		t.Fatalf("saved auto-start choices = %+v", state.forwards)
	}

	restarted := newTestState(t, options)
	before := len(world.conns)
	restarted.Wake()
	if len(world.conns) != before+1 {
		t.Fatalf("opening Motty dialed %d connections, want one background tunnel", len(world.conns)-before)
	}
	if !restarted.forwards[0].pending || restarted.forwards[1].pending || restarted.forwards[1].runner != nil {
		t.Fatalf("forwards after opening = %+v", restarted.forwards)
	}
	world.conns[before].set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	restarted.Wake()
	if restarted.forwards[0].runner == nil || restarted.forwards[1].runner != nil {
		t.Fatalf("forwards after the tunnel connected = %+v", restarted.forwards)
	}
}

func TestAutoStartForwardsStartInOnlyOneWindowOfAProcess(t *testing.T) {
	world, options := newWorld(t)
	options.Group = NewGroup()
	state := newTestState(t, options)
	addForwardRule(t, state, "Auto", freePort(t), "db.internal", 5432)
	state.Click(hitForwardRowEditList.At(int(state.selectedForwardID)))
	state.Click(hitForwardDialogAutoStart)
	state.Click(hitForwardDialogSubmit)
	if !state.forwards[0].AutoStart {
		t.Fatalf("saved forward = %+v", state.forwards[0])
	}

	first := newTestState(t, options)
	before := len(world.conns)
	first.Wake()
	if len(world.conns) != before+1 {
		t.Fatalf("first window dialed %d connections, want one", len(world.conns)-before)
	}
	second := newTestState(t, options)
	second.Wake()
	if len(world.conns) != before+1 {
		t.Fatalf("second window dialed %d extra connections", len(world.conns)-before-1)
	}
	if second.forwards[0].pending || second.forwards[0].runner != nil {
		t.Fatalf("second window started the forward: %+v", second.forwards[0])
	}
}

// socks5ConnectThrough performs a SOCKS5 greeting and CONNECT for an IPv4
// destination through proxyAddress.
func socks5ConnectThrough(t testing.TB, proxyAddress, destination string) net.Conn {
	t.Helper()
	host, portText, err := net.SplitHostPort(destination)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}
	ip := net.ParseIP(host).To4()
	if ip == nil {
		t.Fatalf("destination %q is not IPv4", destination)
	}
	connection, err := net.Dial("tcp", proxyAddress)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := connection.Write([]byte{5, 1, 0}); err != nil {
		_ = connection.Close()
		t.Fatal(err)
	}
	var method [2]byte
	if _, err := io.ReadFull(connection, method[:]); err != nil {
		_ = connection.Close()
		t.Fatal(err)
	}
	if method != [2]byte{5, 0} {
		_ = connection.Close()
		t.Fatalf("SOCKS5 method reply = %v", method)
	}
	request := []byte{5, 1, 0, 1, ip[0], ip[1], ip[2], ip[3], byte(port >> 8), byte(port)}
	if _, err := connection.Write(request); err != nil {
		_ = connection.Close()
		t.Fatal(err)
	}
	var reply [10]byte
	if _, err := io.ReadFull(connection, reply[:]); err != nil {
		_ = connection.Close()
		t.Fatal(err)
	}
	if reply[0] != 5 || reply[1] != 0 {
		_ = connection.Close()
		t.Fatalf("SOCKS5 reply = %v", reply)
	}
	return connection
}

func TestRemoteSOCKS5ForwardSavesRestoresAndShowsRemotePort(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	port := freePort(t)

	openForwardEditor(t, state)
	clickSettingsChoice(t, state, state.messages.ForwardModeRemoteSOCKS5)
	canvas, texts := paintedTexts(state)
	if !contains(texts, state.messages.ForwardFieldRemotePort) || !contains(texts, state.messages.ForwardRemoteSOCKS5Hint) {
		t.Fatalf("remote SOCKS5 editor texts = %q", texts)
	}
	if hasHit(canvas, hitForwardDialogDestination) || hasHit(canvas, hitForwardDialogDestinationPort) {
		t.Fatal("remote SOCKS5 editor shows destination fields")
	}
	replaceForwardField(state, hitForwardDialogLabel, "Remote proxy")
	replaceForwardField(state, hitForwardDialogLocalPort, fmt.Sprint(port))
	if result := windowKeyRoutes(state, gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitForwardDialogLocalPort}); !result.Handled {
		t.Fatal("Enter did not submit the remote SOCKS5 forward dialog")
	}
	if state.modal != modalNone || state.forwardDialogError != "" {
		t.Fatalf("remote SOCKS5 submit modal=%d error=%q", state.modal, state.forwardDialogError)
	}
	forward := state.forwards[0]
	if forward.Mode != portforward.ModeRemoteSOCKS5 || forward.LocalPort != port {
		t.Fatalf("saved forward = %+v", forward)
	}
	if forward.DestinationHost != "" || forward.DestinationPort != 0 || forward.ViaShell || forward.Relay != "" {
		t.Fatalf("remote SOCKS5 saved a destination or relay: %+v", forward)
	}
	if saved := savedForwardOf(forward); saved.Mode != "remote-socks5" || saved.DestinationHost != "" || saved.ViaShell {
		t.Fatalf("saved remote SOCKS5 record = %+v", saved)
	}
	listener := fmt.Sprintf(state.messages.ForwardRemoteListenerFmt, forward.listenAddress())
	if forward.cells[2] != listener || forward.cells[3] != state.messages.ForwardModeSOCKS5 {
		t.Fatalf("remote SOCKS5 row = %q", forward.cells)
	}

	restarted := newTestState(t, options)
	t.Cleanup(restarted.Close)
	if len(restarted.forwards) != 1 {
		t.Fatalf("restored forwards = %+v", restarted.forwards)
	}
	restored := restarted.forwards[0]
	if restored.Mode != portforward.ModeRemoteSOCKS5 || restored.LocalPort != port || restored.DestinationHost != "" ||
		restored.DestinationPort != 0 || restored.ViaShell || restored.Relay != "" || restored.cells != forward.cells {
		t.Fatalf("restored remote SOCKS5 forward = %+v, cells %q want %q", restored, restored.cells, forward.cells)
	}
}

func TestRemoteSOCKS5ForwardListensOnServerAndDialsLocally(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	target := forwardEchoServer(t)
	fake := connect(t, state, world)
	fake.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()

	remoteListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	fake.listen = func(string, string) (net.Listener, error) { return remoteListener, nil }
	port := freePort(t)
	addRemoteSOCKS5ForwardRule(t, state, "Remote proxy", port)
	forward := &state.forwards[0]
	state.Click(hitForwardRowToggleList.At(int(forward.ID)))
	waitForward(t, state, func() bool { return forward.runner != nil })
	if forward.status != forwardRunning || forward.sessionID != state.sessions[0].ID {
		t.Fatalf("started remote SOCKS5 forward = %+v", forward)
	}
	fake.mu.Lock()
	listenCalls := append([]fakeListenCall(nil), fake.listenCalls...)
	dialCalls := append([]fakeDialCall(nil), fake.dialCalls...)
	fake.mu.Unlock()
	if len(listenCalls) != 1 || listenCalls[0].network != "tcp" || listenCalls[0].address != fmt.Sprintf("127.0.0.1:%d", port) {
		t.Fatalf("remote listener calls = %+v", listenCalls)
	}
	if len(dialCalls) != 0 {
		t.Fatalf("remote SOCKS5 dialed through SSH instead of locally: %+v", dialCalls)
	}

	client := socks5ConnectThrough(t, remoteListener.Addr().String(), target.Addr().String())
	if _, err := io.WriteString(client, "via-remote"); err != nil {
		t.Fatal(err)
	}
	response := make([]byte, len("VIA-REMOTE"))
	if _, err := io.ReadFull(client, response); err != nil {
		t.Fatal(err)
	}
	if string(response) != "VIA-REMOTE" {
		t.Fatalf("response = %q", response)
	}
	_ = client.Close()
	waitForward(t, state, func() bool { return forward.runner.Status().Active == 0 && forward.runner.Status().Accepted == 1 })
}

func TestRemoteSOCKS5ForwardPortConflicts(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	runner, err := portforward.Start(portforward.Config{
		ListenAddress: "127.0.0.1:0", Mode: portforward.ModeSOCKS5, Dial: (&net.Dialer{}).DialContext,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		state.forwards = nil
		runner.Close()
	})
	state.forwards = append(state.forwards, forwardRecord{
		ID: 1, Label: "Proxy", Mode: portforward.ModeRemoteSOCKS5,
		HostAddress: "prod.example.com", HostUser: "deploy", HostPort: 22, BindAddress: "127.0.0.1",
		LocalPort: 18080, runner: runner,
	})
	remote := forwardRecord{ID: 2, Mode: portforward.ModeRemote, HostAddress: "prod.example.com", HostUser: "deploy",
		HostPort: 22, BindAddress: "127.0.0.1", LocalPort: 18080}
	if got := state.forwardPortConflict(remote); got != state.messages.ErrForwardRemoteTaken {
		t.Fatalf("remote forward on the remote SOCKS5 port = %q", got)
	}
	sameMode := remote
	sameMode.Mode = portforward.ModeRemoteSOCKS5
	if got := state.forwardPortConflict(sameMode); got != state.messages.ErrForwardRemoteTaken {
		t.Fatalf("remote SOCKS5 forward on the remote SOCKS5 port = %q", got)
	}
	otherHost := remote
	otherHost.HostAddress = "staging.example.com"
	if got := state.forwardPortConflict(otherHost); got != "" {
		t.Fatalf("remote forward on another server = %q", got)
	}
	local := forwardRecord{ID: 3, Mode: portforward.ModeLocal, HostAddress: "prod.example.com", HostUser: "deploy",
		HostPort: 22, BindAddress: "127.0.0.1", LocalPort: 18080}
	if got := state.forwardPortConflict(local); got != "" {
		t.Fatalf("local forward on the same port = %q", got)
	}
	state.forwards = []forwardRecord{{ID: 4, Label: "Local", Mode: portforward.ModeLocal,
		HostAddress: "prod.example.com", HostUser: "deploy", HostPort: 22, BindAddress: "127.0.0.1", LocalPort: 18080, runner: runner}}
	if got := state.forwardPortConflict(remote); got != "" {
		t.Fatalf("remote forward against a local listener on the same port = %q", got)
	}
}

func addRemoteSOCKS5ForwardRule(t testing.TB, state *State, label string, remotePort uint16) {
	t.Helper()
	openForwardEditor(t, state)
	clickSettingsChoice(t, state, state.messages.ForwardModeRemoteSOCKS5)
	replaceForwardField(state, hitForwardDialogLabel, label)
	replaceForwardField(state, hitForwardDialogLocalPort, fmt.Sprint(remotePort))
	if result := windowKeyRoutes(state, gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitForwardDialogLocalPort}); !result.Handled {
		t.Fatal("Enter did not submit the remote SOCKS5 forward dialog")
	}
	if state.modal != modalNone || state.forwardDialogError != "" {
		t.Fatalf("remote SOCKS5 forward submit modal=%d error=%q", state.modal, state.forwardDialogError)
	}
}
