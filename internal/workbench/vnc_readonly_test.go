package workbench

import (
	"errors"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"motty/internal/ai/tools"
	layoutcore "motty/internal/workspace"
)

// vncReadOnlyState opens a VNC host whose read-only switch is set, the way the
// host form saves it.
func vncReadOnlyState(t *testing.T, fixture *vncFixture) (*State, *Session) {
	t.Helper()
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.options.Invalidate = func() {}
	state.connectionReconnect = reconnectOff
	_, port, _ := net.SplitHostPort(fixture.listener.Addr().String())
	number, _ := strconv.Atoi(port)
	addStreamHost(state, Host{Label: "Desk", Address: "127.0.0.1", Protocol: protocolVNC, Port: uint16(number), Clipboard: true, ReadOnly: true})
	openHost(state)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	return state, session
}

// vncLiveState opens an interactive VNC host whose clipboard sharing starts on.
func vncLiveState(t *testing.T, fixture *vncFixture) (*State, *Session) {
	t.Helper()
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.options.Invalidate = func() {}
	state.connectionReconnect = reconnectOff
	_, port, _ := net.SplitHostPort(fixture.listener.Addr().String())
	number, _ := strconv.Atoi(port)
	addStreamHost(state, Host{Label: "Desk", Address: "127.0.0.1", Protocol: protocolVNC, Port: uint16(number), Clipboard: true})
	openHost(state)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	return state, session
}

// The VNC host form saves the read-only switch, restores it when the host is
// edited again, and keeps the clipboard preference for when read-only is off.
func TestVNCHostReadOnlyOptionRoundTrips(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.openHostDialog()
	state.editor.setProtocol(protocolVNC)
	typeInto(state, hitDialogLabel, "Desk")
	typeInto(state, hitDialogAddress, "desk.example.com")
	state.Click(hitDialogReadOnly)
	if !state.editor.readOnly {
		t.Fatal("read-only switch did not turn on")
	}

	size := gfx.Size{Width: 900, Height: 900}
	paintAt(state, size)
	scrollHostFormToControl(t, state, hitDialogReadOnly)
	canvas, texts := paintAt(state, size)
	if !contains(texts, state.messages.Desktop.ReadOnly) {
		t.Fatalf("read-only switch was not painted: %q", texts)
	}
	readOnly, ok := hitByID(canvas, hitDialogReadOnly)
	if !ok || !readOnly.Checked {
		t.Fatalf("read-only checkbox = %+v, painted=%v", readOnly, ok)
	}
	clipboard, ok := hitByID(canvas, hitDialogClipboard)
	if !ok || !clipboard.Disabled || clipboard.Checked {
		t.Fatalf("clipboard checkbox in read-only = %+v, painted=%v; want dimmed and unchecked", clipboard, ok)
	}
	before := state.editor.clipboard
	state.Click(hitDialogClipboard)
	if state.editor.clipboard != before {
		t.Fatal("the dimmed clipboard switch changed while read-only was on")
	}

	state.Click(hitDialogSubmit)
	if state.modal != modalNone || state.dialogError != "" {
		t.Fatalf("submit: modal=%d error=%q", state.modal, state.dialogError)
	}
	saved, ok := state.hostByID(state.hosts[len(state.hosts)-1].ID)
	if !ok || saved.Protocol != protocolVNC || !saved.ReadOnly || !saved.Clipboard {
		t.Fatalf("saved VNC host = %+v, want read-only with its clipboard preference kept", saved)
	}

	transport := saved.transport()
	if !transport.ReadOnly {
		t.Fatal("saved transport dropped read-only")
	}
	restored := Host{}
	if !restored.applyTransport(transport) || !restored.ReadOnly || !restored.Clipboard {
		t.Fatalf("restored VNC host = %+v", restored)
	}
	savedRecord := savedHost{ID: "desk", savedTransport: transport}
	withoutReadOnly := savedHost{ID: "desk", savedTransport: transport}
	withoutReadOnly.ReadOnly = false
	if sameSavedHost(savedRecord, withoutReadOnly) {
		t.Fatal("incremental persistence treated read-only as unchanged")
	}

	state.openEditHostID(saved.ID)
	if !state.editor.readOnly {
		t.Fatal("editing the host did not restore read-only")
	}
	paintAt(state, size)
	scrollHostFormToControl(t, state, hitDialogReadOnly)
	canvas, _ = paintAt(state, size)
	readOnly, ok = hitByID(canvas, hitDialogReadOnly)
	if !ok || !readOnly.Checked {
		t.Fatalf("reopened read-only checkbox = %+v, painted=%v", readOnly, ok)
	}
	state.Click(hitDialogReadOnly)
	canvas, _ = paintAt(state, size)
	clipboard, ok = hitByID(canvas, hitDialogClipboard)
	if !ok || clipboard.Disabled || !clipboard.Checked {
		t.Fatalf("clipboard checkbox after turning read-only off = %+v, painted=%v; want enabled and checked", clipboard, ok)
	}
	state.Click(hitDialogSubmit)
	updated, _ := state.hostByID(saved.ID)
	if updated.ReadOnly || !updated.Clipboard {
		t.Fatalf("updated host = %+v, want read-only off and clipboard preference kept", updated)
	}

	state.Close()
	again := newTestState(t, options)
	reloaded, ok := again.hostByID(saved.ID)
	if !ok || reloaded.ReadOnly || !reloaded.Clipboard {
		t.Fatalf("host after restart = %+v (found=%v)", reloaded, ok)
	}
}

// Read-only belongs to VNC alone: an RDP or SPICE record that carries the bit
// does not inherit the mode.
func TestReadOnlyIsVNCOnly(t *testing.T) {
	for _, test := range []struct {
		protocol hostProtocol
		name     string
	}{
		{protocolRDP, "rdp"},
		{protocolSPICE, "spice"},
	} {
		host := Host{Protocol: test.protocol, Clipboard: true, ReadOnly: true}
		if host.desktopReadOnly() || host.transport().ReadOnly {
			t.Fatalf("%v host kept read-only", test.protocol)
		}
		var restored Host
		if !restored.applyTransport(savedTransport{Protocol: test.name, Clipboard: true, ReadOnly: true}) || restored.ReadOnly {
			t.Fatalf("%v transport restored read-only: %+v", test.protocol, restored)
		}
	}
}

// Through the loopback VNC server, a read-only desktop still shows its picture
// but sends no key or pointer message, hides the input controls, and leaves
// Motty's own shortcuts working.
func TestVNCReadOnlySendsNoRFBInput(t *testing.T) {
	fixture := startVNCFixture(t, "secret")
	state, session := vncReadOnlyState(t, fixture)
	connectDesktop(t, state, session, "secret")
	view := session.desk
	if !view.readOnly || view.clipboard {
		t.Fatalf("read-only view = readOnly=%v clipboard=%v, want true/false", view.readOnly, view.clipboard)
	}
	if state.desktopTextInput(session) != nil {
		t.Fatal("read-only desktop exposed a text input surface")
	}

	driver := desktopDriver(t, state)
	if err := repaintDesktopDriver(driver, state); err != nil {
		t.Fatal(err)
	}
	snapshot := driver.Snapshot()
	for _, id := range []gfx.ID{hitDesktopCapture, hitDesktopCtrlAltDel, hitDesktopClipboard} {
		if _, ok := hitByIDInSnapshot(snapshot, id); ok {
			t.Fatalf("read-only desktop painted input control %v", id)
		}
	}
	readOnlyLabel := state.messages.Desktop.StripReadOnly
	foundLabel := false
	for _, painted := range snapshot.Texts {
		if painted.Value == readOnlyLabel {
			foundLabel = true
			break
		}
	}
	if !foundLabel {
		t.Fatalf("status line did not show %q", readOnlyLabel)
	}

	picture := hitOf(t, driver, hitTerminalList.At(int(session.ID)))
	center := gfx.Point{X: picture.Bounds.X + picture.Bounds.Width/2, Y: picture.Bounds.Y + picture.Bounds.Height/2}
	if err := driver.Click(center.X, center.Y); err != nil {
		t.Fatal(err)
	}
	if err := driver.Move(center.X+20, center.Y+10); err != nil {
		t.Fatal(err)
	}
	if err := driver.Scroll(gfx.ScrollEvent{X: center.X, Y: center.Y, DeltaY: 120, Precise: true}); err != nil {
		t.Fatal(err)
	}
	if err := driver.KeyDown(gfx.KeyEnter, ""); err != nil {
		t.Fatal(err)
	}
	if err := driver.KeyUp(gfx.KeyEnter, ""); err != nil {
		t.Fatal(err)
	}
	if err := driver.Type("typed"); !errors.Is(err, app.ErrNoTextInput) {
		t.Fatalf("driver.Type in read-only = %v, want no text input", err)
	}

	target := hitTerminalList.At(int(session.ID))
	state.options.ClipboardText = func() (string, error) { return "pasted", nil }
	for _, event := range []gfx.KeyEvent{
		{Target: target, Text: "a"},
		{Target: target, Text: "a", Release: true},
		{Target: target, Key: gfx.KeyEnter},
		{Target: target, Key: gfx.KeyEnter, Release: true},
		{Target: target, Text: "v", Modifiers: gfx.ModifierControl},
	} {
		state.Key(event)
	}
	state.Shortcut(gfx.KeyEvent{Target: target, Modifiers: keymap.Primary, Text: "v"})
	state.Shortcut(gfx.KeyEvent{Target: target, Modifiers: gfx.ModifierControl, Text: "v"})
	state.desktopText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: "typed"})
	state.desktopText(session.ID, app.TextEvent{Kind: app.TextPaste, Text: "pasted"})
	state.pasteDesktopFromClipboard(view)
	state.Click(state.paneIdentity(session, hitDesktopCtrlAltDel))
	state.toggleCapture(view)
	if view.released {
		t.Fatal("read-only desktop took the keyboard")
	}
	state.toggleDesktopClipboard(session)
	if view.clipboard || !session.host.Clipboard {
		t.Fatalf("clipboard toggle changed read-only view: clipboard=%v host=%v", view.clipboard, session.host.Clipboard)
	}
	if focused, view := state.focusedDesktop(target); focused != nil || view != nil || state.desktopHoldsTheKeyboard() {
		t.Fatal("read-only desktop still claimed the keyboard")
	}

	// Motty's own shortcuts are not intercepted by the read-only desktop.
	palette := state.shortcuts.chords.Chord(shortcutCommandPalette)
	result := state.Shortcut(gfx.KeyEvent{Target: target, Modifiers: palette.Modifiers, Text: string([]byte{palette.Char})})
	if !result.Handled || state.modal != modalCommandPalette {
		t.Fatalf("command palette shortcut on read-only desktop = %+v modal=%d", result, state.modal)
	}
	state.modal = modalNone

	state.Wake()
	time.Sleep(30 * time.Millisecond)
	if messages := fixture.got(); len(messages) != 0 {
		t.Fatalf("read-only desktop sent %d input messages to the server: %v", len(messages), messages)
	}
	if requests := fixture.gotRequests(); len(requests) == 0 {
		t.Fatal("read-only desktop stopped asking for framebuffer updates")
	}
}

// Turning a VNC desktop read-only from its bar and back from the tab menu
// takes effect in the running session: it releases keys held on the remote,
// forces clipboard sharing off without changing the host's saved clipboard
// preference, saves the read-only choice with the host, and stops sending
// input until read-only is turned off again.
func TestVNCReadOnlyTogglesLive(t *testing.T) {
	fixture := startVNCFixture(t, "secret")
	state, session := vncLiveState(t, fixture)
	connectDesktop(t, state, session, "secret")
	view := session.desk
	if view.readOnly || !view.clipboard {
		t.Fatalf("interactive view = readOnly=%v clipboard=%v, want false/true", view.readOnly, view.clipboard)
	}
	driver := desktopDriver(t, state)
	if err := repaintDesktopDriver(driver, state); err != nil {
		t.Fatal(err)
	}
	for _, id := range []gfx.ID{hitDesktopReadOnly, hitDesktopHideBars, hitDesktopCapture, hitDesktopClipboard} {
		hitOf(t, driver, id)
	}
	picture := hitOf(t, driver, hitTerminalList.At(int(session.ID)))
	center := gfx.Point{X: picture.Bounds.X + picture.Bounds.Width/2, Y: picture.Bounds.Y + picture.Bounds.Height/2}
	if err := driver.Click(center.X, center.Y); err != nil {
		t.Fatal(err)
	}
	if err := repaintDesktopDriver(driver, state); err != nil {
		t.Fatal(err)
	}
	if err := driver.KeyDown(gfx.KeyEnter, ""); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, state, "held key on the server", func() bool { return len(keySyms(fixture.got())) > 0 })

	clickDesktopBar(t, driver, state, hitDesktopReadOnly)
	waitUntil(t, state, "release of the held key", func() bool {
		keys := keySyms(fixture.got())
		return len(keys) >= 2 && keys[len(keys)-1] == "up ff0d"
	})
	before := len(fixture.got())
	if !view.readOnly || view.released || view.clipboard {
		t.Fatalf("after turning read-only on: readOnly=%v released=%v clipboard=%v", view.readOnly, view.released, view.clipboard)
	}
	if !session.host.ReadOnly || !session.host.Clipboard {
		t.Fatalf("session host after read-only on = %+v, want ReadOnly and Clipboard kept", session.host)
	}
	if index := state.hostIndex(session.HostID); index < 0 || !state.hosts[index].ReadOnly || !state.hosts[index].Clipboard {
		t.Fatalf("saved host after read-only on = %+v (index=%d), want ReadOnly with Clipboard kept", state.hosts, index)
	}
	if session.reusePolicy.clipboard {
		t.Fatal("read-only session still advertises clipboard reuse")
	}
	if _, ok := hitByIDInSnapshot(driver.Snapshot(), hitDesktopCapture); ok {
		t.Fatal("read-only desktop still painted the capture button")
	}
	if _, ok := hitByIDInSnapshot(driver.Snapshot(), hitDesktopCtrlAltDel); ok {
		t.Fatal("read-only desktop still painted Ctrl+Alt+Del")
	}
	if _, ok := hitByIDInSnapshot(driver.Snapshot(), hitDesktopClipboard); ok {
		t.Fatal("read-only desktop still painted the clipboard switch")
	}
	hitOf(t, driver, hitDesktopReadOnly)
	hitOf(t, driver, hitDesktopHideBars)
	if state.desktopTextInput(session) != nil {
		t.Fatal("read-only desktop exposed a text input surface")
	}
	stripLabel := state.messages.Desktop.StripReadOnly
	shown := 0
	for _, painted := range driver.Snapshot().Texts {
		if painted.Value == stripLabel {
			shown++
		}
	}
	if shown < 2 {
		t.Fatalf("status line did not show %q beside the bar button: shown %d times", stripLabel, shown)
	}

	if err := driver.Click(center.X, center.Y); err != nil {
		t.Fatal(err)
	}
	if err := driver.Move(center.X+20, center.Y+10); err != nil {
		t.Fatal(err)
	}
	if err := driver.Scroll(gfx.ScrollEvent{X: center.X, Y: center.Y, DeltaY: 120, Precise: true}); err != nil {
		t.Fatal(err)
	}
	if err := driver.KeyDown(gfx.KeyEnter, ""); err != nil {
		t.Fatal(err)
	}
	if err := driver.KeyUp(gfx.KeyEnter, ""); err != nil {
		t.Fatal(err)
	}
	if err := driver.Type("typed"); !errors.Is(err, app.ErrNoTextInput) {
		t.Fatalf("driver.Type in read-only = %v, want no text input", err)
	}
	target := hitTerminalList.At(int(session.ID))
	for _, event := range []gfx.KeyEvent{
		{Target: target, Text: "a"},
		{Target: target, Text: "a", Release: true},
		{Target: target, Text: "v", Modifiers: gfx.ModifierControl},
	} {
		state.Key(event)
	}
	state.desktopText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: "typed"})
	state.desktopText(session.ID, app.TextEvent{Kind: app.TextPaste, Text: "pasted"})
	state.Click(state.paneIdentity(session, hitDesktopCtrlAltDel))
	state.toggleCapture(view)
	state.toggleDesktopClipboard(session)
	state.Wake()
	time.Sleep(30 * time.Millisecond)
	if messages := fixture.got(); len(messages) != before {
		t.Fatalf("read-only desktop sent %d input messages to the server: %v", len(messages)-before, messages[before:])
	}
	if requests := fixture.gotRequests(); len(requests) == 0 {
		t.Fatal("read-only desktop stopped asking for framebuffer updates")
	}

	state.tabMenu = tabMenu{open: true, workspace: state.deck.ActiveWorkspace()}
	canvas, _ := paintAt(state, gfx.Size{Width: 1400, Height: 900})
	if !canvasHasMenuRow(canvas, state.messages.Desktop.ReadOnly) {
		t.Fatalf("tab menu has no %q row", state.messages.Desktop.ReadOnly)
	}
	state.chooseTabMenu(hitTabMenuReadOnly)
	state.tabMenu.open = false
	if view.readOnly || view.released || !view.clipboard {
		t.Fatalf("after turning read-only off: readOnly=%v released=%v clipboard=%v", view.readOnly, view.released, view.clipboard)
	}
	if session.host.ReadOnly || !session.host.Clipboard {
		t.Fatalf("session host after read-only off = %+v, want ReadOnly false and Clipboard kept", session.host)
	}
	if index := state.hostIndex(session.HostID); index < 0 || state.hosts[index].ReadOnly || !state.hosts[index].Clipboard {
		t.Fatalf("saved host after read-only off = %+v (index=%d), want ReadOnly false with Clipboard kept", state.hosts, index)
	}
	if !session.reusePolicy.clipboard {
		t.Fatal("interactive session did not restore clipboard reuse")
	}
	if err := repaintDesktopDriver(driver, state); err != nil {
		t.Fatal(err)
	}
	for _, id := range []gfx.ID{hitDesktopReadOnly, hitDesktopHideBars, hitDesktopCapture, hitDesktopClipboard, hitDesktopCtrlAltDel} {
		hitOf(t, driver, id)
	}
	if state.desktopTextInput(session) == nil {
		t.Fatal("turning read-only off did not give the keyboard back to the desktop")
	}
	if err := driver.KeyDown(gfx.KeyEnter, ""); err != nil {
		t.Fatal(err)
	}
	if err := driver.KeyUp(gfx.KeyEnter, ""); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, state, "input after read-only off", func() bool { return len(fixture.got()) > before })
}

func addReadOnlyVNC(t *testing.T, state *State, id uint32) (*clipboardVNC, layoutcore.WorkspaceID) {
	t.Helper()
	remote := &clipboardVNC{followingDesktop: newFollowingDesktop(64, 48, false)}
	workspace, pane, err := state.deck.Create("VNC")
	if err != nil {
		t.Fatal(err)
	}
	if err := state.deck.Bind(workspace, pane, layoutcore.SessionID(id)); err != nil {
		t.Fatal(err)
	}
	view := newDesktopView(remote, false)
	view.readOnly = true
	state.sessions = append(state.sessions, Session{ID: id, host: Host{Protocol: protocolVNC, Clipboard: true, ReadOnly: true}, desk: view})
	state.activeSection = sectionTerminal
	return remote, workspace
}

// A read-only VNC desktop neither offers nor receives clipboard content, and
// the clipboard switch cannot turn sharing back on.
func TestVNCReadOnlyKeepsClipboardOff(t *testing.T) {
	systemText := "local text"
	state := newTestState(t, Options{
		ClipboardText:    func() (string, error) { return systemText, nil },
		SetClipboardText: func(text string) error { systemText = text; return nil },
	})
	remote, workspace := addReadOnlyVNC(t, state, 1)
	state.deck.ActivateWorkspace(workspace)
	state.activeSessionID = 1
	session := &state.sessions[0]
	view := session.desk
	remote.copied = "remote copy"
	state.Wake()
	state.syncDesktopSharing(view)
	if systemText != "local text" {
		t.Fatalf("read-only desktop changed the system clipboard to %q", systemText)
	}
	if remote.sharedClipboard() || remote.requests != 0 {
		t.Fatalf("read-only desktop shared clipboard=%v requests=%d", remote.sharedClipboard(), remote.requests)
	}
	if state.ownsDesktopClipboard(view) {
		t.Fatal("read-only desktop owned the clipboard")
	}

	systemText = "new local text"
	state.ClipboardChanged()
	state.Wake()
	state.desktopPointer(session, gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Viewport: gfx.Size{Width: 800, Height: 600}})
	state.desktopKey(session, gfx.KeyEvent{Text: "v", Modifiers: gfx.ModifierControl})
	state.pasteDesktopFromClipboard(view)
	if len(remote.given) != 0 || len(remote.typed) != 0 {
		t.Fatalf("read-only desktop received clipboard %q or typed %q", remote.given, remote.typed)
	}
	state.toggleDesktopClipboard(session)
	if view.clipboard || !session.host.Clipboard {
		t.Fatalf("clipboard toggle changed read-only view: clipboard=%v host=%v", view.clipboard, session.host.Clipboard)
	}

	// The guards hold even if a view somehow still had sharing marked on.
	view.clipboard = true
	if state.ownsDesktopClipboard(view) {
		t.Fatal("read-only desktop owned the clipboard with sharing marked on")
	}
	state.syncDesktopSharing(view)
	if remote.sharedClipboard() {
		t.Fatal("read-only desktop enabled clipboard sharing")
	}
}

// Read-only VNC still allows looking at the picture, including the assistant's
// screenshot, but refuses the assistant's input and dropped files.
func TestVNCReadOnlyBlocksFileAndAIActions(t *testing.T) {
	remote := newFileDesktop()
	state, session := fileDesktopState(t, remote, true, Options{})
	view := session.desk
	view.readOnly = true
	state.dropDesktopFiles(view, []string{"/tmp/one"})
	if offers := remote.offered(); len(offers) != 0 {
		t.Fatalf("read-only desktop was offered files: %v", offers)
	}
	if state.pasteFiles(view) {
		t.Fatal("read-only desktop accepted a file paste")
	}
	state.offerDesktopFiles(view, fileOfferRequest{paths: []string{"/tmp/two"}, explicit: true})

	// Drive the normal inbox so the session log writer still posts to the window.
	call := func(run func() error) (err error) {
		done := make(chan error, 1)
		go func() { done <- run() }()
		waitUntil(t, state, "the desktop call", func() bool {
			select {
			case err = <-done:
				return true
			default:
				return false
			}
		})
		return err
	}
	backend := &aiBackend{state: state}
	handle := sessionHandle(session.ID)
	err := call(func() error {
		_, err := backend.DesktopAct(t.Context(), tools.DesktopActArgs{
			Session: handle,
			Actions: []tools.DesktopAction{{Kind: tools.DesktopType, Text: "hello"}},
		})
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("DesktopAct on read-only desktop = %v, want read-only error", err)
	}
	remote.mu.Lock()
	keys, typed := len(remote.keys), len(remote.typed)
	remote.mu.Unlock()
	if keys != 0 || typed != 0 {
		t.Fatalf("read-only desktop received AI input: keys=%d typed=%d", keys, typed)
	}
	if err := call(func() error {
		_, err := backend.DesktopScreenshot(t.Context(), tools.DesktopScreenshotArgs{Session: handle})
		return err
	}); err != nil {
		t.Fatalf("DesktopScreenshot on read-only desktop: %v", err)
	}
}
