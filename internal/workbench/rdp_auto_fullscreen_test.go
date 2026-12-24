package workbench

import (
	"context"
	"slices"
	"sync"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/desktop"
)

type fullscreenRecorder struct {
	mu    sync.Mutex
	calls []bool
}

func (recorder *fullscreenRecorder) record(fullscreen bool) {
	recorder.mu.Lock()
	recorder.calls = append(recorder.calls, fullscreen)
	recorder.mu.Unlock()
}

func (recorder *fullscreenRecorder) snapshot() []bool {
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	return append([]bool(nil), recorder.calls...)
}

// autoFullscreenHarness opens an RDP host through the loopback desktop dialer
// with fullscreen requests recorded. A native window reports its new state
// while the request runs, which the recorder follows.
func autoFullscreenHarness(t *testing.T, host Host) (*State, *Session, *fullscreenRecorder) {
	t.Helper()
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.options.Invalidate = func() {}
	state.connectionReconnect = reconnectOff
	state.dialDesktop = func(_ context.Context, request desktopRequest) (desktop.Session, error) {
		width, height := request.Width, request.Height
		if width == 0 {
			width, height = 1600, 900
		}
		return newFollowingDesktop(width, height, true), nil
	}
	recorder := &fullscreenRecorder{}
	state.SetFullscreenControl(func(fullscreen bool) error {
		recorder.record(fullscreen)
		state.SetWindowFullscreen(fullscreen)
		return nil
	})
	screen := newFrames(state, 1)
	screen.paint(gfx.Size{Width: 1400, Height: 900}, 0)
	eventCanvases[state] = &screen.canvas
	addStreamHost(state, host)
	openHost(state)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	return state, session, recorder
}

// The RDP host form saves the fullscreen switch, restores it when the host is
// edited again, and writes it through the saved transport and its change check.
func TestRDPAutoFullscreenOptionRoundTrips(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.openHostDialog()
	state.editor.setProtocol(protocolRDP)
	typeInto(state, hitDialogLabel, "Win")
	typeInto(state, hitDialogAddress, "win.example.com")
	typeInto(state, hitDialogUser, "alice")
	state.Click(hitDialogAutoFullscreen)
	if !state.editor.autoFullscreen {
		t.Fatal("fullscreen switch did not turn on")
	}

	canvas, texts := paintAt(state, gfx.Size{Width: 900, Height: 1400})
	if !contains(texts, state.messages.Desktop.FullscreenOnConnect) {
		t.Fatalf("fullscreen switch was not painted: %q", texts)
	}
	fullscreen, ok := hitByID(canvas, hitDialogAutoFullscreen)
	if !ok || !fullscreen.Checked {
		t.Fatalf("fullscreen checkbox = %+v, painted=%v", fullscreen, ok)
	}

	state.Click(hitDialogSubmit)
	if state.modal != modalNone || state.dialogError != "" {
		t.Fatalf("submit: modal=%d error=%q", state.modal, state.dialogError)
	}
	saved, ok := state.hostByID(state.hosts[len(state.hosts)-1].ID)
	if !ok || saved.Protocol != protocolRDP || !saved.AutoFullscreen {
		t.Fatalf("saved RDP host = %+v, want fullscreen on connect", saved)
	}

	transport := saved.transport()
	if !transport.AutoFullscreen {
		t.Fatal("saved transport dropped fullscreen on connect")
	}
	restored := Host{}
	if !restored.applyTransport(transport) || restored.Protocol != protocolRDP || !restored.AutoFullscreen {
		t.Fatalf("restored RDP host = %+v", restored)
	}
	savedRecord := savedHost{ID: "win", savedTransport: transport}
	withoutFullscreen := savedHost{ID: "win", savedTransport: transport}
	withoutFullscreen.AutoFullscreen = false
	if sameSavedHost(savedRecord, withoutFullscreen) {
		t.Fatal("incremental persistence treated fullscreen on connect as unchanged")
	}

	state.openEditHostID(saved.ID)
	if !state.editor.autoFullscreen {
		t.Fatal("editing the host did not restore fullscreen on connect")
	}
	canvas, _ = paintAt(state, gfx.Size{Width: 900, Height: 1400})
	fullscreen, ok = hitByID(canvas, hitDialogAutoFullscreen)
	if !ok || !fullscreen.Checked {
		t.Fatalf("reopened fullscreen checkbox = %+v, painted=%v", fullscreen, ok)
	}
	state.Click(hitDialogAutoFullscreen)
	state.Click(hitDialogSubmit)
	updated, _ := state.hostByID(saved.ID)
	if updated.AutoFullscreen {
		t.Fatalf("updated host = %+v, want fullscreen on connect off", updated)
	}
}

// An RDP host with fullscreen on connect opens its desktop on the fullscreen
// page once the connection brings the picture up, and leaving fullscreen stays
// the user's choice: the automatic entry is not repeated.
func TestRDPAutoFullscreenEntersWhenDesktopOpens(t *testing.T) {
	state, session, recorder := autoFullscreenHarness(t, Host{
		Label: "Win", Address: "win.example.com", User: "alice",
		Protocol: protocolRDP, AutoFullscreen: true,
	})
	waitUntil(t, state, "the fullscreen desktop", func() bool {
		return state.fullscreenDesktop() == session && session.desk != nil && session.desk.fullscreen
	})
	if got := recorder.snapshot(); !slices.Equal(got, []bool{true}) {
		t.Fatalf("fullscreen requests = %v, want [true]", got)
	}
	if session.autoFullscreen {
		t.Fatal("automatic fullscreen was left armed after entering")
	}

	state.toggleDesktopFullscreen(session)
	if state.winChrome.fullscreen || state.winChrome.fullscreenSession != 0 || session.desk.fullscreen {
		t.Fatalf("leaving fullscreen left state fullscreen=%v session=%d view=%v", state.winChrome.fullscreen, state.winChrome.fullscreenSession, session.desk.fullscreen)
	}
	for range 3 {
		state.Wake()
	}
	if got := recorder.snapshot(); !slices.Equal(got, []bool{true, false}) {
		t.Fatalf("fullscreen requests after leaving = %v, want [true false]", got)
	}
	if state.fullscreenDesktop() != nil {
		t.Fatal("the desktop entered fullscreen again after the user left it")
	}
}

// Without the switch, an RDP desktop stays in its pane.
func TestRDPAutoFullscreenOffStaysWindowed(t *testing.T) {
	state, session, recorder := autoFullscreenHarness(t, Host{
		Label: "Win", Address: "win.example.com", User: "alice", Protocol: protocolRDP,
	})
	waitUntil(t, state, "the picture", func() bool { return session.desk != nil && session.desk.width > 0 })
	state.Wake()
	if got := recorder.snapshot(); len(got) != 0 {
		t.Fatalf("fullscreen requests = %v, want none", got)
	}
	if state.winChrome.fullscreen || state.winChrome.fullscreenSession != 0 || session.desk.fullscreen {
		t.Fatal("a host without fullscreen on connect opened fullscreen")
	}
}

// A dialog that arrives with the desktop holds the automatic entry until it
// closes, as the password and certificate prompts do.
func TestRDPAutoFullscreenWaitsForDialog(t *testing.T) {
	state, session, recorder := autoFullscreenHarness(t, Host{
		Label: "Win", Address: "win.example.com", User: "alice",
		Protocol: protocolRDP, AutoFullscreen: true,
	})
	state.modal = modalNewHost
	waitUntil(t, state, "the picture behind the dialog", func() bool {
		return session.desk != nil && session.desk.width > 0
	})
	if got := recorder.snapshot(); len(got) != 0 {
		t.Fatalf("fullscreen requests with a dialog open = %v, want none", got)
	}
	if !session.autoFullscreen {
		t.Fatal("the pending fullscreen entry was dropped while the dialog was open")
	}
	state.modal = modalNone
	state.Wake()
	if state.fullscreenDesktop() != session {
		t.Fatal("the desktop did not enter fullscreen after the dialog closed")
	}
	if got := recorder.snapshot(); !slices.Equal(got, []bool{true}) {
		t.Fatalf("fullscreen requests after the dialog = %v, want [true]", got)
	}
}
