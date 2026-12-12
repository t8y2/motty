package workbench

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/internal/configstore"
	"motty/internal/desktop"
)

// clippingDesktop records what it was given for the remote clipboard.
type clippingDesktop struct {
	*followingDesktop
	mu    sync.Mutex
	given []string
	err   error
}

func (s *clippingDesktop) SetClipboard(text string) error {
	s.mu.Lock()
	err := s.err
	if err == nil {
		s.given = append(s.given, text)
	}
	s.mu.Unlock()
	return err
}

func (s *clippingDesktop) offered() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.given...)
}

// imagingDesktop records the text and the pictures it was given for the remote
// clipboard.
type imagingDesktop struct {
	*followingDesktop
	mu     sync.Mutex
	given  []string
	images [][]byte
	err    error
}

func (s *imagingDesktop) SetClipboard(text string) error {
	s.mu.Lock()
	err := s.err
	if err == nil {
		s.given = append(s.given, text)
	}
	s.mu.Unlock()
	return err
}

func (s *imagingDesktop) SetClipboardImage(png []byte) error {
	s.mu.Lock()
	err := s.err
	if err == nil {
		s.images = append(s.images, append([]byte(nil), png...))
	}
	s.mu.Unlock()
	return err
}

func (s *imagingDesktop) offered() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.given...)
}

func (s *imagingDesktop) offeredImages() [][]byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([][]byte(nil), s.images...)
}

// clipboardStateWithTwoDesktops is a window with two sharing desktop sessions,
// the first of them in front.
func clipboardStateWithTwoDesktops(t *testing.T) (state *State, front, behind *clippingDesktop) {
	t.Helper()
	state = newTestState(t, Options{
		ClipboardText: func() (string, error) { return "pasted text", nil },
	})
	front = &clippingDesktop{followingDesktop: newFollowingDesktop(64, 48, false)}
	behind = &clippingDesktop{followingDesktop: newFollowingDesktop(64, 48, false)}
	firstSession := &Session{ID: 1, Address: "one:0"}
	secondSession := &Session{ID: 2, Address: "two:0"}
	firstSession.desk = newDesktopView(front, true)
	secondSession.desk = newDesktopView(behind, true)
	state.sessions = append(state.sessions, *firstSession, *secondSession)
	state.activeSessionID = 1
	state.activeSection = sectionTerminal
	return state, front, behind
}

// TestClipboardChangeReachesOnlyTheDesktopInFront marks the clipboard changed
// the way the platform watcher does and checks the next Wake offers the new
// content to the session the user is working in, without any pointer moving,
// and to no other: what is copied elsewhere is not handed to every host the
// window holds open.
func TestClipboardChangeReachesOnlyTheDesktopInFront(t *testing.T) {
	state, front, behind := clipboardStateWithTwoDesktops(t)

	// The watcher's word, from any goroutine.
	state.ClipboardChanged()
	state.Wake()
	if offered := front.offered(); len(offered) != 1 || offered[0] != "pasted text" {
		t.Fatalf("the session in front was offered %v", offered)
	}
	if offered := behind.offered(); len(offered) != 0 {
		t.Fatalf("a session behind was offered %v", offered)
	}

	// Without new news a Wake offers nothing new: the same text is not sent
	// again.
	state.Wake()
	if offered := front.offered(); len(offered) != 1 {
		t.Fatalf("unchanged clipboard was sent again: %v", offered)
	}
}

// TestClipboardChangeWaitsForADesktopInFront: a change made while the user is
// elsewhere, or the window is out of sight, stays pending and reaches the
// desktop once the user is at it.
func TestClipboardChangeWaitsForADesktopInFront(t *testing.T) {
	state, front, behind := clipboardStateWithTwoDesktops(t)
	shown := false
	state.windowVisible = func() bool { return shown }

	state.ClipboardChanged()
	state.Wake()
	if offered := front.offered(); len(offered) != 0 {
		t.Fatalf("a hidden window offered %v", offered)
	}

	shown = true
	state.activeSessionID = 2
	state.Wake()
	if offered := front.offered(); len(offered) != 0 {
		t.Fatalf("the session the user left was offered %v", offered)
	}
	if offered := behind.offered(); len(offered) != 1 || offered[0] != "pasted text" {
		t.Fatalf("the session the user came to was offered %v", offered)
	}
}

// TestClipboardChangeSkipsHostsWithoutSharing: a session whose host does not
// share the clipboard never sees one.
func TestClipboardChangeSkipsHostsWithoutSharing(t *testing.T) {
	state := newTestState(t, Options{
		ClipboardText: func() (string, error) { return "private", nil },
	})
	private := &clippingDesktop{followingDesktop: newFollowingDesktop(64, 48, false)}
	session := &Session{ID: 3, Address: "three:0"}
	session.desk = newDesktopView(private, false) // the host shares nothing
	state.sessions = append(state.sessions, *session)
	state.activeSessionID = session.ID
	state.activeSection = sectionTerminal

	state.ClipboardChanged()
	state.Wake()

	if offered := private.offered(); len(offered) != 0 {
		t.Fatalf("a host that shares nothing was offered %v", offered)
	}
}

// A clipboard of a screenshot and no words is offered to the desktop in front as
// a picture, and only once: a click does not send it again, a new picture does,
// and text copied since takes its place until a picture is copied again.
func TestClipboardPictureReachesTheDesktopInFront(t *testing.T) {
	picture := redSquarePNG(t)
	other := append([]byte(nil), picture...)
	other[len(other)-1] ^= 0xFF // another copy, not another valid PNG: only the digest is compared
	var text string
	current := picture
	state, remote := pictureDesktopState(t,
		func() (string, error) { return text, nil },
		func() ([]byte, error) { return current, nil })
	front := &state.sessions[0]

	state.ClipboardChanged()
	state.Wake()
	if images := remote.offeredImages(); len(images) != 1 || !bytes.Equal(images[0], picture) {
		t.Fatalf("the desktop in front was offered %d pictures", len(images))
	}
	if offered := remote.offered(); len(offered) != 0 {
		t.Fatalf("a picture was sent as text too: %v", offered)
	}

	// The same picture is not offered again by a click.
	state.syncClipboard(front.desk)
	if images := remote.offeredImages(); len(images) != 1 {
		t.Fatalf("an unchanged picture was offered again: %d", len(images))
	}

	// A different picture is news.
	current = other
	state.syncClipboard(front.desk)
	images := remote.offeredImages()
	if len(images) != 2 || !bytes.Equal(images[1], other) {
		t.Fatalf("a new picture was not offered: %d pictures", len(images))
	}

	// Text copied since replaces the picture on the remote clipboard, so copying
	// the same picture again is offered again rather than taken as unchanged.
	text = "words"
	state.syncClipboard(front.desk)
	if offered := remote.offered(); len(offered) != 1 || offered[0] != text {
		t.Fatalf("text after the picture = %v", offered)
	}
	text = ""
	state.syncClipboard(front.desk)
	if images := remote.offeredImages(); len(images) != 3 || !bytes.Equal(images[2], other) {
		t.Fatalf("the picture copied again was not offered: %d pictures", len(images))
	}
}

// A host whose protocol carries only clipboard text (VNC) never reads the
// clipboard's picture: there is nothing to offer it to.
func TestClipboardPictureIsNotReadByAHostThatTakesOnlyText(t *testing.T) {
	reads := 0
	state := newTestState(t, Options{
		ClipboardText:     func() (string, error) { return "", nil },
		ClipboardImagePNG: func() ([]byte, error) { reads++; return nil, app.ErrNoImage },
	})
	remote := &clippingDesktop{followingDesktop: newFollowingDesktop(64, 48, false)}
	session := &Session{ID: 4, Address: "four:0"}
	session.desk = newDesktopView(remote, true)
	state.sessions = append(state.sessions, *session)
	state.activeSessionID = session.ID
	state.activeSection = sectionTerminal

	state.ClipboardChanged()
	state.Wake()

	if reads != 0 {
		t.Fatalf("the clipboard's picture was read %d times for a text-only host", reads)
	}
	if offered := remote.offered(); len(offered) != 0 {
		t.Fatalf("a text-only host was offered %v", offered)
	}
}

// pictureDesktopState is a window with one sharing desktop in front whose system
// clipboard answers from the functions the test can change.
func pictureDesktopState(t *testing.T, text func() (string, error), picture func() ([]byte, error)) (*State, *imagingDesktop) {
	t.Helper()
	state := newTestState(t, Options{
		ClipboardText:     text,
		ClipboardImagePNG: picture,
	})
	remote := &imagingDesktop{followingDesktop: newFollowingDesktop(64, 48, false)}
	session := &Session{ID: 5, Address: "five:0"}
	session.desk = newDesktopView(remote, true)
	state.sessions = append(state.sessions, *session)
	state.activeSessionID = session.ID
	state.activeSection = sectionTerminal
	return state, remote
}

// The fakes above only implement what syncClipboard touches.
var (
	_ desktop.Session        = (*clippingDesktop)(nil)
	_ desktop.ImageClipboard = (*imagingDesktop)(nil)
)

// vncProtocolDesktop wraps fileDesktop while reporting the VNC protocol.
type vncProtocolDesktop struct {
	*fileDesktop
}

func (s *vncProtocolDesktop) Info() desktop.Info { return desktop.Info{Protocol: "VNC"} }

// TestRDPPasteWithClipboardSharingUsesRemoteClipboardAndReleasesMeta reproduces
// the macOS Cmd+V multiline paste bug: holding Command left desktop.KeyMeta
// down on the remote while desktopText typed characters via SendText, turning
// every Enter into Win+Enter and flattening multiline text into one line.
// With clipboard sharing enabled on RDP, TextPaste syncs the clipboard and
// presses remote Ctrl+V while cleanly releasing held Meta (masked by Control so
// the Windows Start Menu / GNOME overview does not open, and that Control is
// let go of before the chord: held across the Meta release it does not reach
// the chord on an RDP server).
func TestRDPPasteWithClipboardSharingUsesRemoteClipboardAndReleasesMeta(t *testing.T) {
	multiline := "line1\nline2\nline3"
	remote := newFileDesktop()
	state, session := fileDesktopState(t, remote, true, Options{
		ClipboardText: func() (string, error) { return multiline, nil },
	})
	hit := state.activeTerminalFocusHit()

	// User holds Command (Meta) before pressing V.
	state.Key(gfx.KeyEvent{Key: gfx.KeyMetaLeft, Modifiers: gfx.ModifierMeta, Target: hit})
	// AppKit performKeyEquivalent delivers TextPaste while Meta is held.
	state.desktopText(session.ID, pasteEvent(app.TextPaste, multiline))

	if typed := remote.typedTexts(); len(typed) != 0 {
		t.Fatalf("multiline paste typed %v instead of pasting via remote clipboard", typed)
	}
	if offered := remote.sentTexts(); len(offered) != 1 || offered[0] != multiline {
		t.Fatalf("remote clipboard offered %v, want [%q]", offered, multiline)
	}
	wantKeys := []desktop.KeyEvent{
		{Key: desktop.KeyMeta, Down: true},
		{Key: desktop.KeyControl, Down: true},
		{Key: desktop.KeyMeta, Down: false},
		{Key: desktop.KeyControl, Down: false},
		{Key: desktop.KeyControl, Down: true},
		{Rune: 'v', Down: true},
		{Rune: 'v', Down: false},
		{Key: desktop.KeyControl, Down: false},
	}
	if !slices.Equal(remote.keys, wantKeys) {
		t.Fatalf("remote keys = %+v, want %+v", remote.keys, wantKeys)
	}

	// Releasing the physical Command key sends no duplicate Meta up.
	state.Key(gfx.KeyEvent{Key: gfx.KeyMetaLeft, Release: true, Target: hit})
	if len(remote.keys) != len(wantKeys) {
		t.Fatalf("physical Meta release sent extra keys: %+v", remote.keys[len(wantKeys):])
	}

	// TextPasteNoText with a clipboard image offers the picture and presses Ctrl+V.
	picture := redSquarePNG(t)
	state.options.ClipboardText = func() (string, error) { return "", nil }
	state.options.ClipboardImagePNG = func() ([]byte, error) { return picture, nil }
	beforeKeys := len(remote.keys)
	state.desktopText(session.ID, pasteEvent(app.TextPasteNoText, ""))
	if images := remote.offeredImages(); len(images) != 1 || !bytes.Equal(images[0], picture) {
		t.Fatalf("offered images = %d, want 1", len(images))
	}
	if !remote.pasted() || len(remote.keys) != beforeKeys+4 {
		t.Fatalf("image paste keys = %+v, want Ctrl+V", remote.keys[beforeKeys:])
	}

	// TextPasteNoText with an empty clipboard does not press Ctrl+V.
	state.options.ClipboardImagePNG = func() ([]byte, error) { return nil, app.ErrNoImage }
	beforeKeys = len(remote.keys)
	state.desktopText(session.ID, pasteEvent(app.TextPasteNoText, ""))
	if len(remote.keys) != beforeKeys {
		t.Fatalf("empty clipboard paste pressed keys: %+v", remote.keys[beforeKeys:])
	}
}

// TestRDPPasteWithoutClipboardSharingReleasesMetaBeforeTyping guards the
// typing fallback when clipboard sharing is disabled: held Meta must still be
// released before SendText runs so Enter keys are not sent as Win+Enter.
func TestRDPPasteWithoutClipboardSharingReleasesMetaBeforeTyping(t *testing.T) {
	multiline := "alpha\nbeta"
	remote := newFileDesktop()
	state, session := fileDesktopState(t, remote, false, Options{
		ClipboardText: func() (string, error) { return multiline, nil },
	})
	hit := state.activeTerminalFocusHit()

	state.Key(gfx.KeyEvent{Key: gfx.KeyMetaLeft, Modifiers: gfx.ModifierMeta, Target: hit})
	state.desktopText(session.ID, pasteEvent(app.TextPaste, multiline))

	if typed := remote.typedTexts(); len(typed) != 1 || typed[0] != multiline {
		t.Fatalf("typed = %v, want [%q]", typed, multiline)
	}
	wantKeys := []desktop.KeyEvent{
		{Key: desktop.KeyMeta, Down: true},
		{Key: desktop.KeyControl, Down: true},
		{Key: desktop.KeyMeta, Down: false},
		{Key: desktop.KeyControl, Down: false},
	}
	if !slices.Equal(remote.keys, wantKeys) {
		t.Fatalf("remote keys = %+v, want %+v", remote.keys, wantKeys)
	}
	if len(session.desk.held) != 0 {
		t.Fatalf("held keys remained after paste: %+v", session.desk.held)
	}
	state.Key(gfx.KeyEvent{Key: gfx.KeyMetaLeft, Release: true, Target: hit})
	if len(remote.keys) != len(wantKeys) {
		t.Fatalf("physical Meta release sent extra keys: %+v", remote.keys[len(wantKeys):])
	}
}

// TestMacOSCommandCInRDPCopiesViaRemoteControlC reproduces the macOS Cmd+C
// bug: previously desktopShortcut left Cmd+C unhandled so the macOS Edit->Copy
// menu fell through to terminal copySelection (empty) and the remote desktop
// never received Ctrl+C. On macOS, Cmd+C on a focused RDP session sends remote
// Ctrl+C (cleanly releasing held Meta) and handles the shortcut so the menu
// bar does not swallow it; on Windows/Linux Win+C stays untouched, and VNC
// keeps Meta+C for a Mac VNC server.
func TestMacOSCommandCInRDPCopiesViaRemoteControlC(t *testing.T) {
	savedPrimary := primaryModifier
	primaryModifier = gfx.ModifierMeta
	t.Cleanup(func() { primaryModifier = savedPrimary })

	remote := newFileDesktop()
	state, session := fileDesktopState(t, remote, true, Options{})
	hit := state.activeTerminalFocusHit()

	// User holds Command, then presses C.
	state.Key(gfx.KeyEvent{Key: gfx.KeyMetaLeft, Modifiers: gfx.ModifierMeta, Target: hit})
	cmdC := gfx.KeyEvent{Modifiers: gfx.ModifierMeta, Text: "c", Target: hit}
	if result := state.Shortcut(cmdC); !result.Handled {
		t.Fatalf("macOS Cmd+C on RDP was not handled by desktopShortcut: %+v", result)
	}
	wantKeys := []desktop.KeyEvent{
		{Key: desktop.KeyMeta, Down: true},
		// Control masks the Meta release, and is let go of before the chord:
		// Control held across that release does not reach the chord on an RDP
		// server, where the letter then arrives alone.
		{Key: desktop.KeyControl, Down: true},
		{Key: desktop.KeyMeta, Down: false},
		{Key: desktop.KeyControl, Down: false},
		{Key: desktop.KeyControl, Down: true},
		{Rune: 'c', Down: true},
		{Rune: 'c', Down: false},
		{Key: desktop.KeyControl, Down: false},
	}
	if !slices.Equal(remote.keys, wantKeys) {
		t.Fatalf("remote keys = %+v, want %+v", remote.keys, wantKeys)
	}

	// Key repeat is swallowed without sending a second Ctrl+C.
	repeatCmdC := cmdC
	repeatCmdC.Repeat = true
	if result := state.Shortcut(repeatCmdC); !result.Handled || len(remote.keys) != len(wantKeys) {
		t.Fatalf("repeat Cmd+C = %+v, keys = %d", result, len(remote.keys))
	}

	// Physical Command release sends nothing extra.
	state.Key(gfx.KeyEvent{Key: gfx.KeyMetaLeft, Release: true, Target: hit})
	if len(remote.keys) != len(wantKeys) {
		t.Fatalf("physical Meta release sent extra keys: %+v", remote.keys[len(wantKeys):])
	}

	// When keyboard capture is released, Cmd+C is no longer sent to the remote.
	state.toggleCapture(session.desk)
	before := len(remote.keys)
	state.Shortcut(cmdC)
	if len(remote.keys) != before {
		t.Fatalf("released desktop still sent Ctrl+C: %+v", remote.keys[before:])
	}

	// On Windows/Linux (Control primary), Win+C is left alone for the remote.
	state.toggleCapture(session.desk)
	primaryModifier = gfx.ModifierControl
	if result := state.Shortcut(cmdC); result.Handled || len(remote.keys) != before {
		t.Fatalf("Win+C on non-macOS was intercepted: %+v, keys = %+v", result, remote.keys[before:])
	}

	// On VNC, Cmd+C stays Meta+C: the remote may be a Mac desktop.
	primaryModifier = gfx.ModifierMeta
	vncRemote := &vncProtocolDesktop{fileDesktop: newFileDesktop()}
	vncState, _ := fileDesktopState(t, vncRemote, true, Options{})
	vncHit := vncState.activeTerminalFocusHit()
	if result := vncState.Shortcut(gfx.KeyEvent{Modifiers: gfx.ModifierMeta, Text: "c", Target: vncHit}); result.Handled || len(vncRemote.keys) != 0 {
		t.Fatalf("Cmd+C on VNC was intercepted: %+v, keys = %+v", result, vncRemote.keys)
	}
}

// TestMenuBarCopyAndPasteWorkOnFocusedRDPDesktop checks choosing Edit -> Copy
// and Edit -> Paste from the macOS menu bar while an RDP session holds the
// keyboard.
func TestMenuBarCopyAndPasteWorkOnFocusedRDPDesktop(t *testing.T) {
	savedPrimary := primaryModifier
	primaryModifier = gfx.ModifierMeta
	t.Cleanup(func() { primaryModifier = savedPrimary })

	clipboard := "first\nsecond"
	remote := newFileDesktop()
	state, _ := fileDesktopState(t, remote, true, Options{
		ClipboardText: func() (string, error) { return clipboard, nil },
	})

	// Edit -> Copy sends Ctrl+C to the remote desktop.
	state.MenuBar()[1].Items[0].OnSelect()
	wantCopy := []desktop.KeyEvent{
		{Key: desktop.KeyControl, Down: true},
		{Rune: 'c', Down: true},
		{Rune: 'c', Down: false},
		{Key: desktop.KeyControl, Down: false},
	}
	if !slices.Equal(remote.keys, wantCopy) {
		t.Fatalf("menu Copy keys = %+v, want %+v", remote.keys, wantCopy)
	}

	// Edit -> Paste syncs clipboard text and sends Ctrl+V to the remote desktop.
	state.MenuBar()[1].Items[1].OnSelect()
	if offered := remote.sentTexts(); len(offered) != 1 || offered[0] != clipboard {
		t.Fatalf("menu Paste offered %v, want [%q]", offered, clipboard)
	}
	if !remote.pasted() {
		t.Fatalf("menu Paste did not press Ctrl+V: %+v", remote.keys)
	}
}

// TestClipboardTextAndImageSyncAgainAfterNotReady verifies that when the
// clipboard channel is still handshaking, syncClipboard does not cache text or
// image as sent so the next sync offers them once the channel is ready.
func TestClipboardTextAndImageSyncAgainAfterNotReady(t *testing.T) {
	state, front, _ := clipboardStateWithTwoDesktops(t)
	frontView := state.sessions[0].desk

	front.mu.Lock()
	front.err = desktop.ErrClipboardNotReady
	front.mu.Unlock()

	state.syncClipboard(frontView)
	if offered := front.offered(); len(offered) != 0 {
		t.Fatalf("text offered while not ready = %v, want empty", offered)
	}

	front.mu.Lock()
	front.err = nil
	front.mu.Unlock()

	state.syncClipboard(frontView)
	if offered := front.offered(); len(offered) != 1 || offered[0] != "pasted text" {
		t.Fatalf("text offered after ready = %v, want [\"pasted text\"]", offered)
	}

	picture := redSquarePNG(t)
	imgState, imgRemote := pictureDesktopState(t,
		func() (string, error) { return "", nil },
		func() ([]byte, error) { return picture, nil })
	imgView := imgState.sessions[0].desk

	imgRemote.mu.Lock()
	imgRemote.err = desktop.ErrClipboardNotReady
	imgRemote.mu.Unlock()

	imgState.syncClipboard(imgView)
	if images := imgRemote.offeredImages(); len(images) != 0 {
		t.Fatalf("image offered while not ready = %d, want 0", len(images))
	}

	imgRemote.mu.Lock()
	imgRemote.err = nil
	imgRemote.mu.Unlock()

	imgState.syncClipboard(imgView)
	if images := imgRemote.offeredImages(); len(images) != 1 || !bytes.Equal(images[0], picture) {
		t.Fatalf("image offered after ready = %d, want 1 matching PNG", len(images))
	}
}

// TestMacOSCommandEditingChordsInRDPTranslateToControlChords reproduces issue
// #1851 and guards sibling macOS editing/find chords in RDP sessions:
// previously desktopShortcut only translated Cmd+C, so Cmd+A fell through to
// desktopKey while desktop.KeyMeta was still held and sent Win+A (opening the
// Windows Action/Notification Center) instead of Ctrl+A; similarly Cmd+X,
// Cmd+Z and Cmd+F failed to translate to Ctrl+X, Ctrl+Z and Ctrl+F (with
// Cmd+F falling through to openTerminalFind on macOS).
func TestMacOSCommandEditingChordsInRDPTranslateToControlChords(t *testing.T) {
	savedPrimary := primaryModifier
	primaryModifier = gfx.ModifierMeta
	t.Cleanup(func() { primaryModifier = savedPrimary })

	// bound says whether a desktop that does not translate the chord hands it
	// back to Motty's own table (copy, paste, find) or leaves it to the remote.
	for _, tc := range []struct {
		text  string
		want  rune
		bound bool
	}{
		{"a", 'a', false},
		{"A", 'a', false},
		{"c", 'c', true},
		{"f", 'f', true},
		{"x", 'x', false},
		{"z", 'z', false},
		{"n", 'n', false},
		{"o", 'o', false},
		{"s", 's', false},
		{"y", 'y', false},
	} {
		t.Run(tc.text, func(t *testing.T) {
			remote := newFileDesktop()
			state, session := fileDesktopState(t, remote, true, Options{})
			hit := state.activeTerminalFocusHit()

			// Viva delivers flagsChanged (Command down), then Shortcut, falling back
			// to raw Key only when Shortcut returns Handled == false.
			state.Key(gfx.KeyEvent{Key: gfx.KeyMetaLeft, Modifiers: gfx.ModifierMeta, Target: hit})
			chord := gfx.KeyEvent{Modifiers: gfx.ModifierMeta, Text: tc.text, Target: hit}
			result := state.Shortcut(chord)
			if !result.Handled {
				state.Key(chord)
			}
			wantKeys := []desktop.KeyEvent{
				{Key: desktop.KeyMeta, Down: true},
				// Control masks the Meta release and is let go of before the
				// chord: held across that release it does not reach the chord
				// on an RDP server, where the letter then arrives alone.
				{Key: desktop.KeyControl, Down: true},
				{Key: desktop.KeyMeta, Down: false},
				{Key: desktop.KeyControl, Down: false},
				{Key: desktop.KeyControl, Down: true},
				{Rune: tc.want, Down: true},
				{Rune: tc.want, Down: false},
				{Key: desktop.KeyControl, Down: false},
			}
			if !result.Handled || !slices.Equal(remote.keys, wantKeys) {
				t.Fatalf("macOS Cmd+%s on RDP handled=%v keys=%+v, want handled=true keys=%+v",
					tc.text, result.Handled, remote.keys, wantKeys)
			}

			// Key repeat is swallowed without sending a second Ctrl chord.
			repeatChord := chord
			repeatChord.Repeat = true
			if rep := state.Shortcut(repeatChord); !rep.Handled || len(remote.keys) != len(wantKeys) {
				t.Fatalf("repeat Cmd+%s = %+v, keys = %+v", tc.text, rep, remote.keys)
			}

			// Physical Command release sends nothing extra.
			state.Key(gfx.KeyEvent{Key: gfx.KeyMetaLeft, Release: true, Target: hit})
			if len(remote.keys) != len(wantKeys) {
				t.Fatalf("physical Meta release sent extra keys: %+v", remote.keys[len(wantKeys):])
			}

			// Holding Command across two consecutive chords (e.g. Cmd+A then Cmd+C)
			// sends both without a stray Meta up.
			beforeSecond := len(remote.keys)
			state.Key(gfx.KeyEvent{Key: gfx.KeyMetaLeft, Modifiers: gfx.ModifierMeta, Target: hit})
			if r1 := state.Shortcut(chord); !r1.Handled {
				t.Fatalf("first consecutive Cmd+%s not handled", tc.text)
			}
			if r2 := state.Shortcut(gfx.KeyEvent{Modifiers: gfx.ModifierMeta, Text: "c", Target: hit}); !r2.Handled {
				t.Fatal("second consecutive Cmd+C not handled")
			}
			state.Key(gfx.KeyEvent{Key: gfx.KeyMetaLeft, Release: true, Target: hit})
			wantConsecutive := []desktop.KeyEvent{
				{Key: desktop.KeyMeta, Down: true},
				{Key: desktop.KeyControl, Down: true},
				{Key: desktop.KeyMeta, Down: false},
				{Key: desktop.KeyControl, Down: false},
				{Key: desktop.KeyControl, Down: true},
				{Rune: tc.want, Down: true},
				{Rune: tc.want, Down: false},
				{Key: desktop.KeyControl, Down: false},
				// Meta is gone from the remote, so the second chord needs no mask.
				{Key: desktop.KeyControl, Down: true},
				{Rune: 'c', Down: true},
				{Rune: 'c', Down: false},
				{Key: desktop.KeyControl, Down: false},
			}
			if !slices.Equal(remote.keys[beforeSecond:], wantConsecutive) {
				t.Fatalf("consecutive Cmd+%s -> Cmd+C keys = %+v, want %+v",
					tc.text, remote.keys[beforeSecond:], wantConsecutive)
			}

			// Releasing keyboard capture stops translating the chord. A chord
			// Motty's own table binds (Cmd+C, Cmd+V, Cmd+F) is then Motty's
			// action again, and is taken; any other is left to the remote.
			state.toggleCapture(session.desk)
			before := len(remote.keys)
			res := state.Shortcut(chord)
			if len(remote.keys) != before {
				t.Fatalf("released desktop still sent Cmd+%s to remote: %+v", tc.text, remote.keys[before:])
			}
			if res.Handled != tc.bound {
				t.Fatalf("released desktop: Cmd+%s handled=%v, want %v", tc.text, res.Handled, tc.bound)
			}
			state.toggleCapture(session.desk)

			// Ending the desktop does the same.
			session.desk.ended = true
			res = state.Shortcut(chord)
			if len(remote.keys) != before {
				t.Fatalf("ended desktop still sent Cmd+%s to remote: %+v", tc.text, remote.keys[before:])
			}
			if res.Handled != tc.bound {
				t.Fatalf("ended desktop: Cmd+%s handled=%v, want %v", tc.text, res.Handled, tc.bound)
			}
			session.desk.ended = false
		})
	}

	// Extra modifiers (Cmd+Shift+A) and Windows-key chords (Cmd+R, Cmd+E, Cmd+D)
	// remain unhandled so they pass through to the remote as Win chords.
	remote := newFileDesktop()
	state, _ := fileDesktopState(t, remote, true, Options{})
	hit := state.activeTerminalFocusHit()
	for _, pass := range []gfx.KeyEvent{
		{Modifiers: gfx.ModifierMeta | gfx.ModifierShift, Text: "a", Target: hit},
		{Modifiers: gfx.ModifierMeta, Text: "r", Target: hit},
		{Modifiers: gfx.ModifierMeta, Text: "e", Target: hit},
		{Modifiers: gfx.ModifierMeta, Text: "d", Target: hit},
	} {
		if res := state.Shortcut(pass); res.Handled || len(remote.keys) != 0 {
			t.Fatalf("non-editing chord %+v was intercepted: %+v, keys=%+v", pass, res, remote.keys)
		}
	}

	// On Windows/Linux (Control primary), Win+A/C/F/N/O/S/X/Y/Z pass through to
	// the remote.
	primaryModifier = gfx.ModifierControl
	for _, letter := range []string{"a", "c", "f", "n", "o", "s", "x", "y", "z"} {
		if res := state.Shortcut(gfx.KeyEvent{Modifiers: gfx.ModifierMeta, Text: letter, Target: hit}); res.Handled || len(remote.keys) != 0 {
			t.Fatalf("Win+%s on non-macOS was intercepted: %+v, keys=%+v", letter, res, remote.keys)
		}
	}

	// On VNC, Cmd+A/C/F/N/O/S/X/Y/Z stay Meta chords: the remote may be a Mac
	// or Linux desktop, where Ctrl+C is not what Command+C means.
	primaryModifier = gfx.ModifierMeta
	vncRemote := &vncProtocolDesktop{fileDesktop: newFileDesktop()}
	vncState, _ := fileDesktopState(t, vncRemote, true, Options{})
	vncHit := vncState.activeTerminalFocusHit()
	for _, letter := range []string{"a", "c", "f", "n", "o", "s", "x", "y", "z"} {
		if res := vncState.Shortcut(gfx.KeyEvent{Modifiers: gfx.ModifierMeta, Text: letter, Target: vncHit}); res.Handled || len(vncRemote.keys) != 0 {
			t.Fatalf("Cmd+%s on VNC was intercepted: %+v, keys=%+v", letter, res, vncRemote.keys)
		}
	}
}

// Command+Shift+Z is the Mac's redo, and reaches an RDP desktop as its
// Ctrl+Shift+Z. Whichever of Command and Shift went down first, what arrives is
// the same: the mask of the Meta release, then the chord over the Shift the
// user's own key keeps down there. Shift is not tapped with the chord: the key
// is still held here, and its release is what lifts it there.
func TestMacOSCommandShiftZInRDPTranslateToControlShiftZ(t *testing.T) {
	savedPrimary := primaryModifier
	primaryModifier = gfx.ModifierMeta
	t.Cleanup(func() { primaryModifier = savedPrimary })

	chord := []desktop.KeyEvent{
		{Key: desktop.KeyControl, Down: true},
		{Key: desktop.KeyMeta, Down: false},
		{Key: desktop.KeyControl, Down: false},
		{Key: desktop.KeyControl, Down: true},
		{Rune: 'z', Down: true},
		{Rune: 'z', Down: false},
		{Key: desktop.KeyControl, Down: false},
	}
	for _, tc := range []struct {
		name string
		down []gfx.KeyEvent
		held []desktop.KeyEvent
	}{
		{"command then shift", []gfx.KeyEvent{
			{Key: gfx.KeyMetaLeft, Modifiers: gfx.ModifierMeta},
			{Key: gfx.KeyShiftLeft, Modifiers: gfx.ModifierMeta | gfx.ModifierShift},
		}, []desktop.KeyEvent{
			{Key: desktop.KeyMeta, Down: true},
			{Key: desktop.KeyShift, Down: true},
		}},
		{"shift then command", []gfx.KeyEvent{
			{Key: gfx.KeyShiftLeft, Modifiers: gfx.ModifierShift},
			{Key: gfx.KeyMetaLeft, Modifiers: gfx.ModifierShift | gfx.ModifierMeta},
		}, []desktop.KeyEvent{
			{Key: desktop.KeyShift, Down: true},
			{Key: desktop.KeyMeta, Down: true},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			remote := newFileDesktop()
			state, _ := fileDesktopState(t, remote, true, Options{})
			hit := state.activeTerminalFocusHit()
			for _, down := range tc.down {
				down.Target = hit
				state.Key(down)
			}
			press := gfx.KeyEvent{Modifiers: gfx.ModifierMeta | gfx.ModifierShift, Text: "z", Target: hit}
			if res := state.Shortcut(press); !res.Handled {
				t.Fatalf("Command+Shift+Z not handled: %+v", res)
			}
			// A repeat of the letter, and the letter going up, send nothing more.
			repeat := press
			repeat.Repeat = true
			if res := state.Shortcut(repeat); !res.Handled {
				t.Fatalf("repeat of Command+Shift+Z not handled: %+v", res)
			}
			state.Key(gfx.KeyEvent{Release: true, Modifiers: press.Modifiers, Text: "z", Target: hit})
			want := append(slices.Clone(tc.held), chord...)
			if !slices.Equal(remote.keys, want) {
				t.Fatalf("Command+Shift+Z keys = %+v, want %+v", remote.keys, want)
			}
			// The physical releases add Shift's own: the mask let go of Meta.
			state.Key(gfx.KeyEvent{Key: gfx.KeyShiftLeft, Release: true, Modifiers: gfx.ModifierMeta, Target: hit})
			state.Key(gfx.KeyEvent{Key: gfx.KeyMetaLeft, Release: true, Target: hit})
			want = append(want, desktop.KeyEvent{Key: desktop.KeyShift})
			if !slices.Equal(remote.keys, want) {
				t.Fatalf("after Shift and Command go up keys = %+v, want %+v", remote.keys, want)
			}
		})
	}

	// A Shift the remote does not hold, as one that went down before the
	// desktop took the keyboard, is tapped with the chord.
	aloneRemote := newFileDesktop()
	aloneState, _ := fileDesktopState(t, aloneRemote, true, Options{})
	alonePress := gfx.KeyEvent{Modifiers: gfx.ModifierMeta | gfx.ModifierShift, Text: "z", Target: aloneState.activeTerminalFocusHit()}
	if res := aloneState.Shortcut(alonePress); !res.Handled {
		t.Fatalf("Command+Shift+Z without Shift held on the remote not handled: %+v", res)
	}
	wantTap := []desktop.KeyEvent{
		{Key: desktop.KeyControl, Down: true},
		{Key: desktop.KeyShift, Down: true},
		{Rune: 'z', Down: true},
		{Rune: 'z', Down: false},
		{Key: desktop.KeyShift, Down: false},
		{Key: desktop.KeyControl, Down: false},
	}
	if !slices.Equal(aloneRemote.keys, wantTap) {
		t.Fatalf("Command+Shift+Z without Shift held on the remote = %+v, want %+v", aloneRemote.keys, wantTap)
	}

	// Shift is kept for Z alone. Command+Shift+N, a new folder on Windows, is
	// left to the remote, as is a chord with Ctrl or Option held.
	remote := newFileDesktop()
	state, _ := fileDesktopState(t, remote, true, Options{})
	hit := state.activeTerminalFocusHit()
	for _, pass := range []gfx.KeyEvent{
		{Modifiers: gfx.ModifierMeta | gfx.ModifierShift, Text: "n"},
		{Modifiers: gfx.ModifierMeta | gfx.ModifierShift | gfx.ModifierControl, Text: "z"},
		{Modifiers: gfx.ModifierMeta | gfx.ModifierShift | gfx.ModifierAlt, Text: "z"},
		{Modifiers: gfx.ModifierMeta | gfx.ModifierAlt, Text: "c"},
	} {
		pass.Target = hit
		if res := state.Shortcut(pass); res.Handled || len(remote.keys) != 0 {
			t.Fatalf("Command chord %+v was translated, want it left to the remote: %+v, keys=%+v", pass, res, remote.keys)
		}
	}

	// With the setting off Command+Shift+Z is left alone as well.
	state.desktopCommandCtrlOff = true
	press := gfx.KeyEvent{Modifiers: gfx.ModifierMeta | gfx.ModifierShift, Text: "z", Target: hit}
	if res := state.Shortcut(press); res.Handled || len(remote.keys) != 0 {
		t.Fatalf("Command+Shift+Z was translated with the setting off: %+v, keys=%+v", res, remote.keys)
	}
}

// The rows under the switch name exactly the Command chords the desktop takes,
// and only those: a chord taken without a row, or a row for a chord the desktop
// leaves to the remote, would have the settings page say one thing and the
// keyboard do another.
func TestDesktopCommandCtrlRowsNameTheTakenChords(t *testing.T) {
	savedPrimary := primaryModifier
	primaryModifier = gfx.ModifierMeta
	t.Cleanup(func() { primaryModifier = savedPrimary })

	state, _ := fileDesktopState(t, newFileDesktop(), true, Options{ClipboardText: func() (string, error) { return "", nil }})
	hit := state.activeTerminalFocusHit()
	rows := map[string]bool{}
	for _, pair := range state.desktopCommandCtrlKeys() {
		rows[pair.mac] = true
	}
	for _, shift := range []bool{false, true} {
		for r := 'a'; r <= 'z'; r++ {
			event := gfx.KeyEvent{Modifiers: gfx.ModifierMeta, Text: string(r), Target: hit}
			mac := "Command+" + string(r-'a'+'A')
			if shift {
				event.Modifiers |= gfx.ModifierShift
				mac = "Command+Shift+" + string(r-'a'+'A')
			}
			if taken := state.Shortcut(event).Handled; taken != rows[mac] {
				t.Fatalf("%s taken by the desktop=%v, listed in the settings rows=%v", mac, taken, rows[mac])
			}
		}
	}
}

// With the setting off the chords are left alone: Command stays the Windows key
// for all of them.
func TestDesktopCommandAsCtrlSettingOff(t *testing.T) {
	savedPrimary := primaryModifier
	primaryModifier = gfx.ModifierMeta
	t.Cleanup(func() { primaryModifier = savedPrimary })

	remote := newFileDesktop()
	state, _ := fileDesktopState(t, remote, true, Options{})
	hit := state.activeTerminalFocusHit()
	state.Key(gfx.KeyEvent{Key: gfx.KeyMetaLeft, Modifiers: gfx.ModifierMeta, Target: hit})
	state.desktopCommandCtrlOff = true
	before := len(remote.keys)
	if res := state.Shortcut(gfx.KeyEvent{Modifiers: gfx.ModifierMeta, Text: "c", Target: hit}); res.Handled {
		t.Fatalf("Command+C was translated with the setting off: %+v", res)
	}
	state.Key(gfx.KeyEvent{Modifiers: gfx.ModifierMeta, Text: "c", Target: hit})
	if want := []desktop.KeyEvent{
		{Rune: 'c', Down: true},
	}; !slices.Equal(remote.keys[before:], want) {
		t.Fatalf("Command+C with the setting off sent %+v, want Win+C %+v", remote.keys[before:], want)
	}
}

// The switch is a preference about the keys rather than about this computer,
// so a second Mac gets the same choice: it travels with the shared settings
// and is not kept to the device that made it. Like every synced setting, its
// zero value has no record, which here is the default: the mapping is on, so
// a device that reads no record agrees with the one that wrote none.
func TestDesktopCommandAsCtrlSettingIsSynced(t *testing.T) {
	if !syncedSettings["desktop_command_ctrl_off"] {
		t.Fatal("the remote desktop switch is not a synced setting")
	}
	for _, off := range []bool{true, false} {
		path := filepath.Join(t.TempDir(), "config.db")
		want := richState()
		want.DesktopCommandCtrlOff = off
		if err := saveState(path, want); err != nil {
			t.Fatal(err)
		}
		got, report, err := loadState(path)
		if err != nil || report.outcome != loadOK {
			t.Fatalf("load: %+v, %v", report, err)
		}
		if got.DesktopCommandCtrlOff != off {
			t.Fatalf("off=%v: the saved switch did not come back (got %v)", off, got.DesktopCommandCtrlOff)
		}
		store, err := configstore.Open(path, configFormat)
		if err != nil {
			t.Fatal(err)
		}
		entries, local, err := store.Load()
		store.Close()
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(local[localKey], []byte("desktop_command_ctrl_off")) {
			t.Fatalf("off=%v: the switch is kept to this device: %s", off, local[localKey])
		}
		// A shared setting that is set is one record of its own, named after
		// the field, with its value under "d".
		var payload []byte
		for _, entry := range entries {
			if entry.Kind == kindSetting && entry.ID == "desktop_command_ctrl_off" {
				payload = entry.Payload
			}
		}
		if !off {
			if payload != nil {
				t.Fatalf("off=%v: the default has a record, so a device could read a choice that was never made: %s", off, payload)
			}
			continue
		}
		var data struct {
			D *bool `json:"d"`
		}
		if err := json.Unmarshal(payload, &data); err != nil || data.D == nil || !*data.D {
			t.Fatalf("off=%v: the shared record does not carry the choice: %s (%v)", off, payload, err)
		}
	}
}

// remoteClipDesktop is a desktop that has something on its clipboard and hands
// it out, as a server does after a copy on the remote.
type remoteClipDesktop struct {
	*fileDesktop
	text string
}

func (s *remoteClipDesktop) RemoteClipboard() (string, bool) { return s.text, true }

// refusingClipDesktop is a desktop whose clipboard cannot be written, as one
// whose clipboard channel is not ready: it takes keys and typed text as usual.
type refusingClipDesktop struct {
	*fileDesktop
}

func (s *refusingClipDesktop) SetClipboard(string) error {
	return errors.New("clipboard not ready")
}

// commandVPaste presses Command with V on a focused RDP desktop the way Viva
// delivers it: Command goes down first, then the chord. It returns the result
// of the shortcut table.
func commandVPaste(state *State, hit gfx.ID) gfx.EventResult {
	state.Key(gfx.KeyEvent{Key: gfx.KeyMetaLeft, Modifiers: gfx.ModifierMeta, Target: hit})
	return state.Shortcut(gfx.KeyEvent{Modifiers: gfx.ModifierMeta, Text: "v", Target: hit})
}

// wantCommandVPasteKeys is what reaches the remote for a Command+V that pastes:
// Meta goes down with the physical key, Control masks its release, and the
// chord is a whole press of its own.
var wantCommandVPasteKeys = []desktop.KeyEvent{
	{Key: desktop.KeyMeta, Down: true},
	{Key: desktop.KeyControl, Down: true},
	{Key: desktop.KeyMeta, Down: false},
	{Key: desktop.KeyControl, Down: false},
	{Key: desktop.KeyControl, Down: true},
	{Rune: 'v', Down: true},
	{Rune: 'v', Down: false},
	{Key: desktop.KeyControl, Down: false},
}

// TestMacOSCommandVPastesTheLocalClipboard guards Command+V on a focused RDP
// desktop. The chord is not translated like Command+C: pressing the remote's
// Ctrl+V alone would paste what the remote already held, which is not what is
// on this computer's clipboard unless it was shared. It takes the path of the
// Edit -> Paste menu entry instead, which gives the remote the clipboard first
// and types the text when it cannot.
func TestMacOSCommandVPastesTheLocalClipboard(t *testing.T) {
	savedPrimary := primaryModifier
	primaryModifier = gfx.ModifierMeta
	t.Cleanup(func() { primaryModifier = savedPrimary })

	const copied = "copied on the Mac"

	t.Run("clipboard shared", func(t *testing.T) {
		remote := newFileDesktop()
		state, session := fileDesktopState(t, remote, true, Options{
			ClipboardText: func() (string, error) { return copied, nil },
		})
		if res := commandVPaste(state, state.activeTerminalFocusHit()); !res.Handled {
			t.Fatalf("Command+V was not handled: %+v", res)
		}
		if offered := remote.sentTexts(); len(offered) != 1 || offered[0] != copied {
			t.Fatalf("the remote clipboard was offered %v, want [%q]: Ctrl+V would paste what it held before", offered, copied)
		}
		if typed := remote.typedTexts(); len(typed) != 0 {
			t.Fatalf("text was typed although the clipboard was shared: %q", typed)
		}
		if !slices.Equal(remote.keys, wantCommandVPasteKeys) {
			t.Fatalf("remote keys = %+v, want %+v", remote.keys, wantCommandVPasteKeys)
		}
		if len(session.desk.held) != 0 {
			t.Fatalf("held keys remained: %+v", session.desk.held)
		}
	})

	// A copy made on the remote and pasted there: the remote already has the
	// text, so it is not sent back, and only the paste chord reaches it.
	t.Run("copied on the remote", func(t *testing.T) {
		const copiedThere = "copied on the remote"
		var onThisMac string
		remote := &remoteClipDesktop{fileDesktop: newFileDesktop(), text: copiedThere}
		state, session := fileDesktopState(t, remote, true, Options{
			// What this computer's clipboard answers from now on.
			ClipboardText: func() (string, error) { return onThisMac, nil },
			// Motty puts the remote's clipboard on this computer's.
			SetClipboardText: func(text string) error { onThisMac = text; return nil },
		})

		// The server reports its clipboard, as after a copy on the remote.
		state.pumpDesktop(session)
		if got := session.desk.sentClip; got != copiedThere {
			t.Fatalf("sentClip = %q, want %q: what the remote has is not to be sent back", got, copiedThere)
		}
		if res := commandVPaste(state, state.activeTerminalFocusHit()); !res.Handled {
			t.Fatalf("Command+V was not handled: %+v", res)
		}
		if offered := remote.sentTexts(); len(offered) != 0 {
			t.Fatalf("the clipboard was sent back to the remote: %q. It already had it", offered)
		}
		if typed := remote.typedTexts(); len(typed) != 0 {
			t.Fatalf("text was typed: %q", typed)
		}
		if !slices.Equal(remote.keys, wantCommandVPasteKeys) {
			t.Fatalf("remote keys = %+v, want only the paste chord %+v", remote.keys, wantCommandVPasteKeys)
		}
	})

	t.Run("clipboard not shared", func(t *testing.T) {
		remote := newFileDesktop()
		state, _ := fileDesktopState(t, remote, false, Options{
			ClipboardText: func() (string, error) { return copied, nil },
		})
		if res := commandVPaste(state, state.activeTerminalFocusHit()); !res.Handled {
			t.Fatalf("Command+V was not handled: %+v", res)
		}
		if offered := remote.sentTexts(); len(offered) != 0 {
			t.Fatalf("the clipboard was offered although it is not shared: %q", offered)
		}
		if remote.pasted() {
			t.Fatalf("Ctrl+V was pressed with the clipboard not shared, pasting what the remote held: %+v", remote.keys)
		}
		if typed := remote.typedTexts(); len(typed) != 1 || typed[0] != copied {
			t.Fatalf("typed = %q, want [%q]: the clipboard's text is what the user is pasting", typed, copied)
		}
	})

	t.Run("clipboard cannot be shared", func(t *testing.T) {
		remote := &refusingClipDesktop{fileDesktop: newFileDesktop()}
		state, _ := fileDesktopState(t, remote, true, Options{
			ClipboardText: func() (string, error) { return copied, nil },
		})
		if res := commandVPaste(state, state.activeTerminalFocusHit()); !res.Handled {
			t.Fatalf("Command+V was not handled: %+v", res)
		}
		if remote.pasted() {
			t.Fatalf("Ctrl+V was pressed although the remote never got the text, pasting what it held: %+v", remote.keys)
		}
		if typed := remote.typedTexts(); len(typed) != 1 || typed[0] != copied {
			t.Fatalf("typed = %q, want [%q]", typed, copied)
		}
	})

	t.Run("nothing to paste", func(t *testing.T) {
		remote := newFileDesktop()
		state, _ := fileDesktopState(t, remote, true, Options{
			ClipboardText: func() (string, error) { return "", nil },
		})
		before := len(remote.keys)
		if res := commandVPaste(state, state.activeTerminalFocusHit()); !res.Handled {
			t.Fatalf("Command+V was not handled: %+v", res)
		}
		if remote.pasted() {
			t.Fatalf("Ctrl+V was pressed with an empty clipboard, pasting what the remote held: %+v", remote.keys[before:])
		}
	})

	t.Run("with the setting off", func(t *testing.T) {
		remote := newFileDesktop()
		state, _ := fileDesktopState(t, remote, true, Options{
			ClipboardText: func() (string, error) { return copied, nil },
		})
		state.desktopCommandCtrlOff = true
		if res := commandVPaste(state, state.activeTerminalFocusHit()); res.Handled {
			t.Fatalf("Command+V was taken with the setting off: %+v", res)
		}
	})

	// The translation itself must not know the letter. desktopShortcut takes
	// Command+V before the translation sees it, so the cases above pass whether
	// or not it is in the list: this asks the translation directly, where a V
	// in the list would send a bare Ctrl+V and paste what the remote held.
	t.Run("V is not a translated chord", func(t *testing.T) {
		remote := newFileDesktop()
		state, session := fileDesktopState(t, remote, true, Options{
			ClipboardText: func() (string, error) { return copied, nil },
		})
		hit := state.activeTerminalFocusHit()
		state.Key(gfx.KeyEvent{Key: gfx.KeyMetaLeft, Modifiers: gfx.ModifierMeta, Target: hit})
		before := len(remote.keys)
		if state.desktopControlChord(session.desk, gfx.KeyEvent{Modifiers: gfx.ModifierMeta, Text: "v", Target: hit}) {
			t.Fatalf("the translation took Command+V and sent %+v: it would paste what the remote held, not the clipboard of this computer", remote.keys[before:])
		}
		if _, ok := desktopControlRune("v"); ok {
			t.Fatal("V is in the list of translated letters")
		}
	})
}

// TestMenuBarFindOnFocusedDesktopDoesNotOpenTerminalFind checks that choosing
// Edit -> Find from the macOS menu bar sends Ctrl+F to a focused RDP desktop
// (and does nothing on VNC) instead of opening the terminal find bar.
func TestMenuBarFindOnFocusedDesktopDoesNotOpenTerminalFind(t *testing.T) {
	savedPrimary := primaryModifier
	primaryModifier = gfx.ModifierMeta
	t.Cleanup(func() { primaryModifier = savedPrimary })

	remote := newFileDesktop()
	state, session := fileDesktopState(t, remote, true, Options{})

	state.MenuBar()[1].Items[3].OnSelect()
	if session.term.find.open {
		t.Fatal("menu Find opened the terminal find bar on a focused RDP desktop")
	}
	wantFind := []desktop.KeyEvent{
		{Key: desktop.KeyControl, Down: true},
		{Rune: 'f', Down: true},
		{Rune: 'f', Down: false},
		{Key: desktop.KeyControl, Down: false},
	}
	if !slices.Equal(remote.keys, wantFind) {
		t.Fatalf("menu Find keys = %+v, want %+v", remote.keys, wantFind)
	}

	vncRemote := &vncProtocolDesktop{fileDesktop: newFileDesktop()}
	vncState, vncSession := fileDesktopState(t, vncRemote, true, Options{})
	vncState.MenuBar()[1].Items[3].OnSelect()
	if vncSession.term.find.open || len(vncRemote.keys) != 0 {
		t.Fatalf("menu Find on VNC opened=%v keys=%+v, want false/empty", vncSession.term.find.open, vncRemote.keys)
	}
}

func TestShortcutResetTurnsDesktopCommandCtrlBackOn(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.desktopCommandCtrlOff = true
	state.Click(hitShortcutReset)
	if state.desktopCommandCtrlOff {
		t.Fatal("Reset defaults left Command-as-Ctrl for remote desktops turned off")
	}
}
