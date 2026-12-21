package workbench

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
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
