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
	replaceForwardField(state, hitForwardPortLocal.At(0), fmt.Sprint(localPort))
	replaceForwardField(state, hitForwardPortDestination.At(0), destination)
	replaceForwardField(state, hitForwardPortDestinationPort.At(0), fmt.Sprint(destinationPort))
	if result := windowKeyRoutes(state, gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitForwardPortDestinationPort.At(0)}); !result.Handled {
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
	replaceForwardField(state, hitForwardPortLocal.At(0), fmt.Sprint(localPort))
	replaceForwardField(state, hitForwardPortDestination.At(0), destination)
	replaceForwardField(state, hitForwardPortDestinationPort.At(0), fmt.Sprint(destinationPort))
	if result := windowKeyRoutes(state, gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitForwardPortDestinationPort.At(0)}); !result.Handled {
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
	replaceForwardField(state, hitForwardPortLocal.At(0), fmt.Sprint(localPort))
	replaceForwardField(state, hitForwardPortDestination.At(0), destination)
	replaceForwardField(state, hitForwardPortDestinationPort.At(0), fmt.Sprint(destinationPort))
	if result := windowKeyRoutes(state, gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitForwardPortDestinationPort.At(0)}); !result.Handled {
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
	replaceForwardField(state, hitForwardPortLocal.At(0), fmt.Sprint(localPort))
	if result := windowKeyRoutes(state, gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitForwardPortLocal.At(0)}); !result.Handled {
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
	replaceForwardField(state, hitForwardPortLocal.At(0), fmt.Sprint(remotePort))
	replaceForwardField(state, hitForwardPortDestination.At(0), destination)
	replaceForwardField(state, hitForwardPortDestinationPort.At(0), fmt.Sprint(destinationPort))
	if result := windowKeyRoutes(state, gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitForwardPortDestinationPort.At(0)}); !result.Handled {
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
	replaceForwardField(state, hitForwardPortLocal.At(0), fmt.Sprint(localPort))
	if result := windowKeyRoutes(state, gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitForwardPortLocal.At(0)}); !result.Handled {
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
	replaceForwardField(state, hitForwardPortLocal.At(0), fmt.Sprint(localPort))
	replaceForwardField(state, hitForwardPortDestination.At(0), destination)
	replaceForwardField(state, hitForwardPortDestinationPort.At(0), fmt.Sprint(destinationPort))
	state.Click(hitForwardDialogViaShell)
	replaceForwardField(state, hitForwardDialogRelay, "ncat %h %p")
	if result := windowKeyRoutes(state, gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitForwardDialogRelay}); !result.Handled {
		t.Fatal("Enter did not submit the forward dialog")
	}
	if state.modal != modalNone || state.forwardDialogError != "" {
		t.Fatalf("forward submit modal=%d error=%q", state.modal, state.forwardDialogError)
	}
}

// TestForwardRuleSavesEveryPortUnderOneName saves two port rows from one dialog
// and reads them back as one rule: the records share the name and the settings
// the dialog owns, and each keeps its own identity and listener port.
func TestForwardRuleSavesEveryPortUnderOneName(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	openForwardEditor(t, state)
	replaceForwardField(state, hitForwardDialogLabel, "Web")
	replaceForwardField(state, hitForwardPortLocal.At(0), "8080")
	replaceForwardField(state, hitForwardPortDestination.At(0), "web.internal")
	replaceForwardField(state, hitForwardPortDestinationPort.At(0), "80")
	state.Click(hitForwardPortAdd)
	if len(state.forwardEditor.ports) != 2 {
		t.Fatalf("port rows after add = %d, want 2", len(state.forwardEditor.ports))
	}
	replaceForwardField(state, hitForwardPortLocal.At(1), "8443")
	replaceForwardField(state, hitForwardPortDestination.At(1), "web.internal")
	replaceForwardField(state, hitForwardPortDestinationPort.At(1), "443")
	if result := windowKeyRoutes(state, gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitForwardPortDestinationPort.At(1)}); !result.Handled {
		t.Fatal("Enter did not submit the forward dialog")
	}
	if state.modal != modalNone || state.forwardDialogError != "" {
		t.Fatalf("forward submit modal=%d error=%q", state.modal, state.forwardDialogError)
	}
	if len(state.forwards) != 2 {
		t.Fatalf("saved forwards = %d, want 2: %+v", len(state.forwards), state.forwards)
	}
	first, second := state.forwards[0], state.forwards[1]
	if first.Label != "Web" || second.Label != "Web" {
		t.Fatalf("labels = %q and %q", first.Label, second.Label)
	}
	if first.LocalPort != 8080 || second.LocalPort != 8443 {
		t.Fatalf("local ports = %d and %d", first.LocalPort, second.LocalPort)
	}
	if first.UID == "" || second.UID == "" || first.UID == second.UID {
		t.Fatalf("record identities = %q and %q", first.UID, second.UID)
	}
	rules := state.forwardRules()
	if len(rules) != 1 || len(rules[0].Entries) != 2 {
		t.Fatalf("rules = %+v, want one rule of two ports", rules)
	}
}

// TestForwardRuleEditSavesOneRuleOnly removes one port row from a saved rule and
// renames it: the port that stayed keeps its record identity, and the removed
// port's record is gone.
func TestForwardRuleEditSavesOneRuleOnly(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	openForwardEditor(t, state)
	replaceForwardField(state, hitForwardDialogLabel, "Web")
	replaceForwardField(state, hitForwardPortLocal.At(0), "8080")
	replaceForwardField(state, hitForwardPortDestination.At(0), "web.internal")
	replaceForwardField(state, hitForwardPortDestinationPort.At(0), "80")
	state.Click(hitForwardPortAdd)
	replaceForwardField(state, hitForwardPortLocal.At(1), "8443")
	replaceForwardField(state, hitForwardPortDestination.At(1), "web.internal")
	replaceForwardField(state, hitForwardPortDestinationPort.At(1), "443")
	if result := windowKeyRoutes(state, gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitForwardPortDestinationPort.At(1)}); !result.Handled {
		t.Fatal("Enter did not submit the forward dialog")
	}
	if len(state.forwards) != 2 {
		t.Fatalf("saved forwards = %d, want 2", len(state.forwards))
	}
	kept := state.forwards[1]
	state.Click(hitForwardRowEditList.At(int(kept.ID)))
	if state.modal != modalNewForward || len(state.forwardEditor.ports) != 2 {
		t.Fatalf("editor modal=%d rows=%d, want both rows", state.modal, len(state.forwardEditor.ports))
	}
	replaceForwardField(state, hitForwardDialogLabel, "Web secure")
	state.Click(hitForwardPortRemove.At(0))
	if len(state.forwardEditor.ports) != 1 {
		t.Fatalf("port rows after remove = %d, want 1", len(state.forwardEditor.ports))
	}
	if result := windowKeyRoutes(state, gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitForwardPortLocal.At(0)}); !result.Handled {
		t.Fatal("Enter did not submit the forward dialog")
	}
	if state.modal != modalNone || state.forwardDialogError != "" {
		t.Fatalf("forward submit modal=%d error=%q", state.modal, state.forwardDialogError)
	}
	if len(state.forwards) != 1 {
		t.Fatalf("saved forwards = %d, want 1: %+v", len(state.forwards), state.forwards)
	}
	remaining := state.forwards[0]
	if remaining.Label != "Web secure" || remaining.LocalPort != 8443 {
		t.Fatalf("remaining forward = %+v, want the kept row under the new name", remaining)
	}
	if remaining.UID != kept.UID {
		t.Fatalf("kept record identity = %q, want %q", remaining.UID, kept.UID)
	}
	if remaining.DestinationPort != 443 {
		t.Fatalf("remaining destination port = %d, want 443", remaining.DestinationPort)
	}
}

// TestForwardRuleRejectsPortUsedTwice refuses two rows that listen on the same
// port, naming the port, and saves nothing.
func TestForwardRuleRejectsPortUsedTwice(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	openForwardEditor(t, state)
	replaceForwardField(state, hitForwardDialogLabel, "Web")
	replaceForwardField(state, hitForwardPortLocal.At(0), "9000")
	replaceForwardField(state, hitForwardPortDestination.At(0), "web.internal")
	replaceForwardField(state, hitForwardPortDestinationPort.At(0), "80")
	state.Click(hitForwardPortAdd)
	replaceForwardField(state, hitForwardPortLocal.At(1), "9000")
	replaceForwardField(state, hitForwardPortDestination.At(1), "web.internal")
	replaceForwardField(state, hitForwardPortDestinationPort.At(1), "443")
	if result := windowKeyRoutes(state, gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitForwardPortDestinationPort.At(1)}); !result.Handled {
		t.Fatal("Enter did not submit the forward dialog")
	}
	want := fmt.Sprintf(state.messages.ErrForwardPortDuplicateFmt, 9000)
	if state.forwardDialogError != want {
		t.Fatalf("dialog error = %q, want %q", state.forwardDialogError, want)
	}
	if state.modal != modalNewForward || len(state.forwards) != 0 {
		t.Fatalf("modal=%d forwards=%d, want the dialog still open and nothing saved", state.modal, len(state.forwards))
	}
}

// TestForwardPortRowsKeepTheirFieldsWhenTheRuleGrows types into a port row, then
// adds, copies and removes rows: the field keeps pointing at its own row, so the
// text the window sends lands in the record the dialog saves.
func TestForwardPortRowsKeepTheirFieldsWhenTheRuleGrows(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	openForwardEditor(t, state)
	editor := &state.forwardEditor
	first := editor.ports[0]
	// What declaring the dialog does for each row.
	first.texts[forwardPortFieldLocal].Bind(&first.values[forwardPortFieldLocal])
	first.texts[forwardPortFieldDestination].Bind(&first.values[forwardPortFieldDestination])
	first.texts[forwardPortFieldDestinationPort].Bind(&first.values[forwardPortFieldDestinationPort])
	replaceForwardField(state, hitForwardDialogLabel, "Web")
	state.Click(hitForwardPortAdd)
	state.Click(hitForwardPortDuplicate.At(1))
	state.Click(hitForwardPortRemove.At(2))
	if len(editor.ports) != 2 {
		t.Fatalf("port rows after add, duplicate and remove = %d, want 2", len(editor.ports))
	}
	if got := first.texts[forwardPortFieldLocal].GetEditor(); got != &editor.ports[0].values[forwardPortFieldLocal] {
		t.Fatal("the first row's field no longer edits the first row after the rows changed")
	}
	// The window sends text to the declared field, not to the editor the row
	// holds now.
	first.texts[forwardPortFieldLocal].SetText("18092")
	first.texts[forwardPortFieldDestination].SetText("127.0.0.1")
	first.texts[forwardPortFieldDestinationPort].SetText("28080")
	replaceForwardField(state, hitForwardPortLocal.At(1), "18093")
	replaceForwardField(state, hitForwardPortDestination.At(1), "127.0.0.1")
	replaceForwardField(state, hitForwardPortDestinationPort.At(1), "28080")
	if result := windowKeyRoutes(state, gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitForwardPortDestinationPort.At(1)}); !result.Handled {
		t.Fatal("Enter did not submit the forward dialog")
	}
	if state.modal != modalNone || state.forwardDialogError != "" {
		t.Fatalf("forward submit modal=%d error=%q", state.modal, state.forwardDialogError)
	}
	if len(state.forwards) != 2 {
		t.Fatalf("saved forwards = %d, want 2: %+v", len(state.forwards), state.forwards)
	}
	if state.forwards[0].LocalPort != 18092 || state.forwards[1].LocalPort != 18093 {
		t.Fatalf("saved local ports = %d and %d, want 18092 and 18093", state.forwards[0].LocalPort, state.forwards[1].LocalPort)
	}
	if state.forwards[0].DestinationHost != "127.0.0.1" || state.forwards[0].DestinationPort != 28080 {
		t.Fatalf("first saved forward = %+v, want the destination typed into its row", state.forwards[0])
	}
}
