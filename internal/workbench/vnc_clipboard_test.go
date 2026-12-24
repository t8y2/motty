package workbench

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/internal/desktop"
	layoutcore "motty/internal/workspace"
)

// A simulated VNC peer offers one new copy at a time and records local offers.
type clipboardVNC struct {
	*followingDesktop
	copied    string
	onRequest string
	requests  int
	given     []string
	typed     []string
}

func (s *clipboardVNC) SetClipboardSharing(shared bool) {
	s.followingDesktop.SetClipboardSharing(shared)
	if shared {
		s.requests++
		if s.onRequest != "" {
			s.copied = s.onRequest
		}
	}
}

func (s *clipboardVNC) ShareNextClipboardCopy() {
	s.followingDesktop.SetClipboardSharing(true)
}

func (s *clipboardVNC) SetClipboard(text string) error {
	s.given = append(s.given, text)
	return nil
}

func (s *clipboardVNC) SendText(text string) error {
	s.typed = append(s.typed, text)
	return nil
}

func (s *clipboardVNC) Info() desktop.Info { return desktop.Info{Protocol: "VNC"} }

func (s *clipboardVNC) RemoteClipboard() (string, bool) {
	text := s.copied
	s.copied = ""
	return text, text != ""
}

func addClipboardVNC(t *testing.T, state *State, id uint32) (*clipboardVNC, layoutcore.WorkspaceID) {
	t.Helper()
	remote := &clipboardVNC{
		followingDesktop: newFollowingDesktop(64, 48, false),
	}
	workspace, pane, err := state.deck.Create("VNC")
	if err != nil {
		t.Fatal(err)
	}
	if err := state.deck.Bind(workspace, pane, layoutcore.SessionID(id)); err != nil {
		t.Fatal(err)
	}
	state.sessions = append(state.sessions, Session{ID: id, host: Host{Protocol: protocolVNC, Clipboard: true}, desk: newDesktopView(remote, true)})
	state.activeSection = sectionTerminal
	return remote, workspace
}

func TestVNCClipboardIsolationAcrossTabs(t *testing.T) {
	systemText := "local text"
	state := newTestState(t, Options{
		ClipboardText:    func() (string, error) { return systemText, nil },
		SetClipboardText: func(text string) error { systemText = text; return nil },
	})
	first, firstWorkspace := addClipboardVNC(t, state, 1)
	second, secondWorkspace := addClipboardVNC(t, state, 2)
	state.deck.ActivateWorkspace(firstWorkspace)
	state.activeSessionID = 1
	second.copied = "background copy"
	state.Wake()
	if systemText != "local text" {
		t.Fatalf("background tab changed the system clipboard: %q", systemText)
	}
	first.copied = "selected copy 中文"
	state.Wake()
	if systemText != "selected copy 中文" {
		t.Fatalf("selected tab's copy was lost: %q", systemText)
	}

	state.deck.ActivateWorkspace(secondWorkspace)
	state.activeSessionID = 2
	// Merely activating a pane offers the clipboard even without a watcher event.
	state.Wake()
	// Clicking the desktop also checks the system clipboard.
	state.desktopPointer(&state.sessions[1], gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Viewport: gfx.Size{Width: 800, Height: 600}})
	if systemText != "selected copy 中文" || len(second.given) != 0 {
		t.Fatalf("switching tabs changed the system clipboard to %q or offered %q", systemText, second.given)
	}
	state.desktopKey(&state.sessions[1], gfx.KeyEvent{Text: "v", Modifiers: gfx.ModifierControl | gfx.ModifierAlt})
	if len(second.given) != 0 || len(second.typed) != 0 {
		t.Fatalf("an unrelated shortcut offered %q or typed %q", second.given, second.typed)
	}
	state.desktopKey(&state.sessions[1], gfx.KeyEvent{Text: "v", Modifiers: gfx.ModifierControl})
	if got := second.typed; len(got) != 0 || !slices.Equal(second.given, []string{systemText}) {
		t.Fatalf("explicit paste typed %q and offered %q", got, second.given)
	}

	first.copied = "background update"
	state.Wake()
	if systemText != "selected copy 中文" {
		t.Fatalf("background update replaced the system clipboard: %q", systemText)
	}
	state.deck.ActivateWorkspace(firstWorkspace)
	state.activeSessionID = 1
	state.desktopKey(&state.sessions[0], gfx.KeyEvent{Text: "v", Modifiers: gfx.ModifierControl})
	if got := first.typed; len(got) != 0 {
		t.Fatalf("explicit paste after the remote clipboard changed typed %q", got)
	}
	if len(first.given) == 0 || first.given[len(first.given)-1] != systemText {
		t.Fatalf("explicit paste after the remote clipboard changed offered %q", first.given)
	}
}

func TestVNCClipboardIsolationAcrossWindows(t *testing.T) {
	systemText := "local text"
	group := NewGroup()
	options := Options{
		Group:            group,
		ClipboardText:    func() (string, error) { return systemText, nil },
		SetClipboardText: func(text string) error { systemText = text; return nil },
	}
	firstState, secondState := newTestState(t, options), newTestState(t, options)
	first, firstWorkspace := addClipboardVNC(t, firstState, 1)
	second, secondWorkspace := addClipboardVNC(t, secondState, 2)
	firstState.deck.ActivateWorkspace(firstWorkspace)
	secondState.deck.ActivateWorkspace(secondWorkspace)
	firstState.activeSessionID, secondState.activeSessionID = 1, 2
	firstWindow, secondWindow := firstState.WindowConfig(app.Config{}), secondState.WindowConfig(app.Config{})
	firstWindow.OnActivate()
	secondWindow.OnDeactivate()

	first.copied = "front window copy"
	firstState.Wake()
	if systemText != "front window copy" {
		t.Fatalf("active window's copy was lost: %q", systemText)
	}
	firstWindow.OnDeactivate()
	secondWindow.OnActivate()
	first.copied = "inactive window copy"
	group.ClipboardChanged()
	firstState.Wake()
	secondState.Wake()
	if systemText != "front window copy" || len(second.given) != 0 {
		t.Fatalf("window switch changed the system clipboard to %q or offered %q", systemText, second.given)
	}
	firstState.Close()
	group.ClipboardChanged()
	secondState.Wake()
	if len(second.given) != 0 {
		t.Fatalf("closing the source window forwarded %q", second.given)
	}
	systemText = ""
	group.ClipboardChanged()
	secondState.Wake()
	systemText = "front window copy"
	group.ClipboardChanged()
	secondState.Wake()
	if got := second.given; !slices.Equal(got, []string{systemText}) {
		t.Fatalf("local copy after clearing the clipboard offered %q", got)
	}

	systemText = "new local copy"
	group.ClipboardChanged()
	secondState.Wake()
	if got := second.given; !slices.Equal(got, []string{"front window copy", systemText}) {
		t.Fatalf("local copies offered %q", got)
	}
}

func TestVNCClipboardPendingLocalCopy(t *testing.T) {
	systemText := "local"
	state := newTestState(t, Options{
		ClipboardText:    func() (string, error) { return systemText, nil },
		SetClipboardText: func(text string) error { systemText = text; return nil },
	})
	remote, workspace := addClipboardVNC(t, state, 1)
	state.deck.ActivateWorkspace(workspace)
	state.activeSessionID = 1
	window := state.WindowConfig(app.Config{})
	window.OnDeactivate()
	state.ClipboardChanged()
	state.Wake()
	window.OnActivate()
	visible := false
	state.windowVisible = func() bool { return visible }
	remote.copied = "hidden"
	state.Wake()
	if len(remote.given) != 0 || systemText != "local" {
		t.Fatalf("inactive or hidden window exchanged %q / %q", remote.given, systemText)
	}

	visible = true
	state.Wake()
	if !slices.Equal(remote.given, []string{"local"}) {
		t.Fatalf("pending local copy offered %q", remote.given)
	}

	session := &state.sessions[0]
	state.toggleDesktopClipboard(session)
	systemText = "next"
	remote.copied = "disabled"
	state.ClipboardChanged()
	state.Wake()
	if remote.sharedClipboard() || len(remote.given) != 1 || systemText != "next" {
		t.Fatalf("disabled sharing exchanged %q / %q", remote.given, systemText)
	}
	// Re-enabling, a late notification, regaining focus and clicking
	// must all leave the copy made with sharing off on this computer.
	state.toggleDesktopClipboard(session)
	state.Wake()
	state.ClipboardChanged()
	state.Wake()
	window.OnDeactivate()
	state.Wake()
	window.OnActivate()
	state.Wake()
	state.desktopPointer(session, gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Viewport: gfx.Size{Width: 800, Height: 600}})
	if !remote.sharedClipboard() || !slices.Equal(remote.given, []string{"local"}) || systemText != "next" {
		t.Fatalf("resuming sharing offered %q, local text %q", remote.given, systemText)
	}
	state.desktopKey(session, gfx.KeyEvent{Text: "v", Modifiers: gfx.ModifierControl})
	if len(remote.typed) != 0 || !slices.Equal(remote.given, []string{"local", "next"}) {
		t.Fatalf("paste typed %q and offered %q", remote.typed, remote.given)
	}
	systemText = "copied after enabling"
	state.ClipboardChanged()
	state.Wake()
	if !slices.Equal(remote.given, []string{"local", "next", systemText}) {
		t.Fatalf("fresh local copy offered %q", remote.given)
	}
	session.desk.ended = true
	remote.copied = "ended"
	state.Wake()
	if systemText != "copied after enabling" {
		t.Fatalf("ended session wrote %q", systemText)
	}
}

func TestVNCClipboardReactivationPreservesLocalCopyWithoutHold(t *testing.T) {
	for _, mode := range []string{"notification", "text without notification", "sequence without notification"} {
		t.Run(mode, func(t *testing.T) {
			text, sequence := "initial", uint32(42)
			state := newTestState(t, Options{
				ClipboardText:     func() (string, error) { return text, nil },
				SetClipboardText:  func(value string) error { text = value; return nil },
				ClipboardSequence: func() uint32 { return sequence },
			})
			remote, workspace := addClipboardVNC(t, state, 1)
			state.deck.ActivateWorkspace(workspace)
			state.activeSessionID = 1
			state.Wake()
			view := state.sessions[0].desk
			remote.onRequest = "old remote copy"
			remote.given = nil
			window := state.WindowConfig(app.Config{})
			window.OnDeactivate()
			if !view.inactiveClipboardKnown {
				t.Fatal("active clipboard baseline was not captured while inactive")
			}
			if *state.desktopTextHold() != (desktopClipboardHold{}) {
				t.Fatalf("unexpected initial hold: %+v", state.desktopTextHold())
			}
			if mode != "sequence without notification" {
				text = "new local copy"
			}
			sequence++
			if mode == "notification" {
				state.ClipboardChanged()
			}
			if mode == "text without notification" {
				sequence--
			}
			window.OnActivate()
			state.Wake()
			if remote.requests != 1 {
				t.Fatalf("requests = %d, want only the initial request", remote.requests)
			}
			want := "new local copy"
			if mode == "sequence without notification" {
				want = "initial"
			}
			if text != want || !slices.Equal(remote.given, []string{want}) {
				t.Fatalf("clipboard = %q, offered %q, want %q", text, remote.given, want)
			}
			remote.copied = "fresh remote copy"
			state.Wake()
			if text != "fresh remote copy" {
				t.Fatalf("fresh remote copy = %q", text)
			}
		})
	}
}

func TestVNCClipboardSwitchWhileOff(t *testing.T) {
	var systemText string
	state := newTestState(t, Options{
		ClipboardText:    func() (string, error) { return systemText, nil },
		SetClipboardText: func(text string) error { systemText = text; return nil },
	})
	first, workspace := addClipboardVNC(t, state, 1)
	second, other := addClipboardVNC(t, state, 2)
	state.deck.ActivateWorkspace(workspace)
	state.activeSessionID = 1
	state.Wake()
	state.toggleDesktopClipboard(&state.sessions[0])
	systemText = "copied with sharing off"
	state.ClipboardChanged()
	state.Wake()

	// Switch directly to a different host without turning the first one back on.
	state.deck.ActivateWorkspace(other)
	state.activeSessionID = 2
	second.onRequest = "old remote copy"
	state.Wake()
	state.syncClipboard(state.sessions[1].desk)
	if systemText != "copied with sharing off" || len(first.given)+len(second.given) != 0 {
		t.Fatalf("switch left %q locally, offered %q / %q", systemText, first.given, second.given)
	}
	systemText = "copied for the second host"
	state.ClipboardChanged()
	state.Wake()
	if !slices.Equal(second.given, []string{systemText}) {
		t.Fatalf("fresh copy offered %q", second.given)
	}
}

func TestVNCClipboardHostStartsWithSharingOff(t *testing.T) {
	var systemText string
	state := newTestState(t, Options{
		ClipboardText: func() (string, error) { return systemText, nil },
	})
	_, private := addClipboardVNC(t, state, 1)
	second, shared := addClipboardVNC(t, state, 2)
	state.sessions[0].desk.clipboard = false
	state.sessions[0].host.Clipboard = false
	// A background desktop with sharing disabled must not suppress
	// copies made for the active desktop.
	state.deck.ActivateWorkspace(shared)
	state.activeSessionID = 2
	state.Wake()
	systemText = "initial"
	state.ClipboardChanged()
	state.Wake()
	if !slices.Equal(second.given, []string{systemText}) {
		t.Fatalf("background desktop blocked %q", second.given)
	}
	for _, text := range []string{"first visit", "second visit"} {
		state.deck.ActivateWorkspace(private)
		state.activeSessionID = 1
		state.Wake()
		systemText = text
		// The platform need not provide change notifications.
		state.deck.ActivateWorkspace(shared)
		state.activeSessionID = 2
		second.given = nil
		state.Wake()
		state.syncClipboard(state.sessions[1].desk)
		if len(second.given) != 0 {
			t.Fatalf("leaving a disabled desktop offered %q", second.given)
		}
		systemText = "shared " + text
		state.ClipboardChanged()
		state.Wake()
		if !slices.Equal(second.given, []string{systemText}) {
			t.Fatalf("copy on shared desktop offered %q", second.given)
		}
	}
}

func TestVNCClipboardResumeWithoutNotification(t *testing.T) {
	systemText := "private"
	busy := true
	state := newTestState(t, Options{ClipboardText: func() (string, error) {
		if busy {
			return "", errors.New("clipboard busy")
		}
		return systemText, nil
	}})
	first, workspace := addClipboardVNC(t, state, 1)
	second, other := addClipboardVNC(t, state, 2)
	state.deck.ActivateWorkspace(workspace)
	state.activeSessionID = 1
	session := &state.sessions[0]
	state.toggleDesktopClipboard(session)
	state.Wake()
	state.toggleDesktopClipboard(session)
	state.Wake()
	// A busy clipboard and a platform without notifications must not
	// turn the first successful read into permission to send this text.
	busy = false
	click := gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Viewport: gfx.Size{Width: 800, Height: 600}}
	state.desktopPointer(session, click)
	state.deck.ActivateWorkspace(other)
	state.activeSessionID = 2
	state.Wake()
	state.desktopPointer(&state.sessions[1], click)
	if len(first.given) != 0 || len(second.given) != 0 {
		t.Fatalf("private text reached the first or second desktop: %q / %q", first.given, second.given)
	}
	systemText = "new"
	state.desktopPointer(&state.sessions[1], click)
	if !slices.Equal(second.given, []string{systemText}) {
		t.Fatalf("copy without a watcher offered %q", second.given)
	}
}

func TestVNCClipboardResumeAndRecopy(t *testing.T) {
	systemText := "local copy"
	sequence := uint32(42)
	state := newTestState(t, Options{
		ClipboardText:     func() (string, error) { return systemText, nil },
		SetClipboardText:  func(text string) error { systemText = text; sequence++; return nil },
		ClipboardSequence: func() uint32 { return sequence },
	})
	remote, workspace := addClipboardVNC(t, state, 1)
	state.deck.ActivateWorkspace(workspace)
	state.activeSessionID = 1
	session := &state.sessions[0]
	state.toggleDesktopClipboard(session)
	state.Wake()
	remote.onRequest = "old remote copy"
	state.toggleDesktopClipboard(session)
	state.Wake()
	state.ClipboardChanged() // delayed notification for the old local copy
	state.Wake()
	if !remote.sharedClipboard() || systemText != "local copy" || len(remote.given) != 0 {
		t.Fatalf("resume yielded %q locally, offered %q", systemText, remote.given)
	}

	// A fresh local copy from another application wins over a server
	// that would immediately answer a request for its old clipboard.
	window := state.WindowConfig(app.Config{})
	window.OnDeactivate()
	sequence++ // the user copied exactly the same text again
	state.ClipboardChanged()
	window.OnActivate()
	state.Wake()
	state.ClipboardChanged()
	state.Wake()
	if systemText != "local copy" || !slices.Equal(remote.given, []string{"local copy"}) {
		t.Fatalf("re-copy left %q locally, offered %q", systemText, remote.given)
	}
	remote.copied = "new remote copy"
	state.Wake()
	if systemText != "new remote copy" {
		t.Fatalf("fresh remote copy was lost: %q", systemText)
	}
	// Clearing the clipboard in another window releases the hold before
	// the next activation decides whether to ask for the server's copy.
	window.OnDeactivate()
	systemText = ""
	sequence++
	state.ClipboardChanged()
	window.OnActivate()
	state.Wake()
	if systemText != "old remote copy" {
		t.Fatalf("empty clipboard did not receive current remote text: %q", systemText)
	}
	// The system sequence can change before the watcher notifies us.
	systemText = "newer local copy"
	sequence++
	remote.copied = "late remote text"
	state.Wake()
	state.ClipboardChanged()
	state.Wake()
	if systemText != "newer local copy" || !slices.Equal(remote.given, []string{"local copy", "newer local copy"}) {
		t.Fatalf("before watcher notification, local %q, offered %q", systemText, remote.given)
	}
}

func TestVNCClipboardResumeBeforePendingWake(t *testing.T) {
	var systemText string
	state := newTestState(t, Options{
		ClipboardText:    func() (string, error) { return systemText, nil },
		SetClipboardText: func(text string) error { systemText = text; return nil },
	})
	remote, workspace := addClipboardVNC(t, state, 1)
	state.deck.ActivateWorkspace(workspace)
	state.activeSessionID = 1
	state.Wake()
	session := &state.sessions[0]
	clickDesktopClipboardSwitch(t, state, session)
	systemText = "copied while off"
	state.ClipboardChanged()
	// Resume before the watcher has had a chance to wake the workbench.
	clickDesktopClipboardSwitch(t, state, session)
	remote.copied = "first copy after enabling"
	state.Wake()
	if systemText != "first copy after enabling" || len(remote.given) != 0 {
		t.Fatalf("clipboard = %q, offered %q", systemText, remote.given)
	}
	// A late notification about the protected copy may race with a
	// new remote copy. The local clipboard still holds the same text.
	state.ClipboardChanged()
	remote.copied = "second copy after enabling"
	state.Wake()
	if systemText != "second copy after enabling" || len(remote.given) != 0 {
		t.Fatalf("delayed notification left %q locally, offered %q", systemText, remote.given)
	}
	// A genuine local edit at the same point must still win.
	systemText = "fresh local copy"
	state.ClipboardChanged()
	remote.copied = "older remote copy"
	state.Wake()
	if systemText != "fresh local copy" || !slices.Equal(remote.given, []string{systemText}) {
		t.Fatalf("concurrent local edit left %q locally, offered %q", systemText, remote.given)
	}
}

func TestVNCClipboardFailedWriteKeepsPreviousOrigin(t *testing.T) {
	var systemText string
	state := newTestState(t, Options{
		ClipboardText: func() (string, error) { return systemText, nil },
		SetClipboardText: func(text string) error {
			if systemText != "" {
				return errors.New("clipboard busy")
			}
			systemText = strings.ReplaceAll(text, "\n", "\r\n")
			return nil
		},
	})
	first, workspace := addClipboardVNC(t, state, 1)
	second, other := addClipboardVNC(t, state, 2)
	state.deck.ActivateWorkspace(workspace)
	state.activeSessionID = 1
	first.copied = "第一行\nsecond"
	state.Wake()
	first.copied = "failed"
	state.Wake()
	state.deck.ActivateWorkspace(other)
	state.activeSessionID = 2
	state.ClipboardChanged()
	state.Wake()
	if systemText != "第一行\r\nsecond" || len(second.given) != 0 {
		t.Fatalf("after a failed write clipboard is %q, offered %q", systemText, second.given)
	}
	systemText = "failed"
	state.ClipboardChanged()
	state.Wake()
	if !slices.Equal(second.given, []string{"failed"}) {
		t.Fatalf("local copy matching the failed write offered %q", second.given)
	}
}

func TestVNCClipboardCopyRequiresPasteOnRDP(t *testing.T) {
	var systemText string
	var picture []byte
	var files []string
	rdp := newFileDesktop()
	state, session := fileDesktopState(t, rdp, true, Options{
		ClipboardText:     func() (string, error) { return systemText, nil },
		SetClipboardText:  func(text string) error { systemText = text; return nil },
		ClipboardImagePNG: func() ([]byte, error) { return picture, nil },
		ClipboardFiles:    func() ([]string, error) { return files, nil },
	})
	id, workspace := session.ID, state.deck.ActiveWorkspace()
	vnc, other := addClipboardVNC(t, state, id+1)
	state.deck.ActivateWorkspace(other)
	state.activeSessionID = id + 1
	vnc.copied = "from VNC"
	state.Wake()
	state.deck.ActivateWorkspace(workspace)
	state.activeSessionID = id
	picture = []byte("secondary image")
	state.ClipboardChanged()
	state.Wake()
	if systemText != "from VNC" || len(rdp.sentTexts()) != 0 || len(rdp.offeredImages()) != 0 {
		t.Fatalf("clipboard is %q, RDP received %q and %d images", systemText, rdp.sentTexts(), len(rdp.offeredImages()))
	}
	picture = nil
	session, _ = state.sessionByIDPointer(id)
	state.desktopKey(session, gfx.KeyEvent{Text: "v", Modifiers: gfx.ModifierControl})
	if got := rdp.sentTexts(); !slices.Equal(got, []string{systemText}) || !rdp.pasted() {
		t.Fatalf("explicit paste to RDP offered %q, pasted %v", got, rdp.pasted())
	}

	systemText, picture = "", []byte("image")
	state.ClipboardChanged()
	state.Wake()
	if got := rdp.offeredImages(); len(got) != 1 || !slices.Equal(got[0], picture) {
		t.Fatalf("picture offered %q", got)
	}
	picture, files = nil, copiedFiles(t, "local.txt")
	state.ClipboardChanged()
	state.Wake()
	waitForOffer(t, rdp)
	if got := rdp.offered(); len(got) != 1 || !slices.Equal(got[0], files) {
		t.Fatalf("files offered %q", got)
	}
}
