package workbench

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/internal/desktop"
)

type clipboardTypingDesktop struct {
	*fileDesktop
	clipboard string
	sendError error
}

func (remote *clipboardTypingDesktop) SendText(text string) error {
	if remote.sendError != nil {
		return remote.sendError
	}
	return remote.fileDesktop.SendText(text)
}

func desktopTypingState(t *testing.T, text string) (*State, *Session, *clipboardTypingDesktop) {
	t.Helper()
	remote := &clipboardTypingDesktop{fileDesktop: newFileDesktop(), clipboard: text}
	state, session := fileDesktopState(t, remote, false, Options{
		ClipboardFiles: func() ([]string, error) { return nil, app.ErrNoFiles },
		ClipboardText:  func() (string, error) { return remote.clipboard, nil },
	})
	return state, session, remote
}

func TestRDPTypeClipboardFromTabMenu(t *testing.T) {
	state, session, remote := desktopTypingState(t, "one\r\ntwo")
	driver := desktopDriver(t, state)
	state.tabMenu = tabMenu{open: true, workspace: state.deck.ActiveWorkspace(), at: gfx.Point{X: 40, Y: 50}}
	if err := repaintDesktopDriver(driver, state); err != nil {
		t.Fatal(err)
	}
	clickMenuRow(t, driver, state, state.messages.Desktop.TypeClipboardText)
	if state.modal != modalDesktopTyping || len(remote.typedTexts()) != 0 {
		t.Fatal("multiline text must require confirmation")
	}
	if _, ok := hitByIDInSnapshot(driver.Snapshot(), hitDesktopTypingCancel); !ok {
		t.Fatal("no cancel button in confirmation")
	}
	clickDesktopBar(t, driver, state, hitDesktopTypingConfirm)
	if state.modal != modalNone || !slices.Equal(remote.typedTexts(), []string{remote.clipboard}) {
		t.Fatalf("confirmed typing = %q, dialog = %v", remote.typedTexts(), state.modal)
	}
	if session.desk.clipboard || len(remote.sentTexts()) != 0 || remote.pasted() {
		t.Fatal("explicit typing must not enable sharing, replace the remote clipboard or paste")
	}
}

func TestRDPTypeClipboardReleasesHeldKeys(t *testing.T) {
	state, session, remote := desktopTypingState(t, " text 文 ")
	view := session.desk
	view.clip.pending = 7
	view.press(gfx.KeyControlLeft, "", desktop.KeyEvent{Key: desktop.KeyControl})
	view.press(gfx.KeyMetaLeft, "", desktop.KeyEvent{Key: desktop.KeyMeta})
	view.press(gfx.KeyShiftLeft, "", desktop.KeyEvent{Key: desktop.KeyShift})
	state.typeDesktopClipboard(session)
	if view.clip.pending != 0 {
		t.Fatal("pending paste survived explicit typing")
	}
	if !slices.Equal(remote.typedTexts(), []string{remote.clipboard}) || len(view.held) != 0 {
		t.Fatalf("typed %q, keys still down = %v", remote.typedTexts(), view.held)
	}
	if len(remote.keys) != 6 || remote.keys[3].Down || remote.keys[4].Down || remote.keys[5].Down {
		t.Fatalf("unexpected modifier sequence %v", remote.keys)
	}
}

func TestRDPTypeClipboardChecksTargetBeforeAndAfterReading(t *testing.T) {
	state, session, remote := desktopTypingState(t, "private")
	reads := 0
	state.options.ClipboardText = func() (string, error) {
		reads++
		state.windowInactive = true
		return remote.clipboard, nil
	}
	session.desk.released = true
	state.typeDesktopClipboard(session)
	if reads != 0 {
		t.Fatal("read the clipboard while the remote did not hold the keyboard")
	}
	session.desk.released = false
	state.typeDesktopClipboard(session)
	if reads != 1 || len(remote.typedTexts()) != 0 {
		t.Fatal("typed after losing focus during the clipboard read")
	}
}

func TestRDPTypeClipboardCancellationAndChanges(t *testing.T) {
	for _, reason := range []string{"escape", "cancel", "clipboard", "reconnect", "another tab", "released", "disconnect", "inactive window"} {
		t.Run(reason, func(t *testing.T) {
			state, session, remote := desktopTypingState(t, "field\tvalue")
			state.typeDesktopClipboard(session)
			if state.modal != modalDesktopTyping {
				t.Fatal("Tab did not require confirmation")
			}
			state.Key(gfx.KeyEvent{Target: hitDesktopTypingConfirm, Key: gfx.KeyEnter, Repeat: true})
			if state.modal != modalDesktopTyping {
				t.Fatal("repeat accepted confirmation")
			}
			switch reason {
			case "escape":
				state.Key(gfx.KeyEvent{Key: gfx.KeyEscape})
			case "cancel":
				state.Click(hitDesktopTypingCancel)
			case "clipboard":
				remote.clipboard = "new text"
			case "reconnect":
				session.desk = newDesktopView(remote, false)
			case "another tab":
				state.activeSessionID++
			case "released":
				session.desk.released = true
			case "disconnect":
				session.desk.ended = true
			case "inactive window":
				state.windowInactive = true
			}
			if reason != "escape" && reason != "cancel" {
				state.Click(hitDesktopTypingConfirm)
			}
			if state.modal != modalNone || state.desktopTyping.view != nil || len(remote.typedTexts()) != 0 {
				t.Fatalf("dialog = %v, typed %q", state.modal, remote.typedTexts())
			}
		})
	}
}

func TestRDPTypeClipboardLengthAndErrors(t *testing.T) {
	state, session, remote := desktopTypingState(t, strings.Repeat("文", desktop.MaxRDPTypedRunes+1))
	state.typeDesktopClipboard(session)
	if len(remote.typedTexts()) != 0 || len(state.fileNotices.items) == 0 {
		t.Fatal("long text must fail visibly before the first character")
	}
	remote.clipboard = strings.Repeat("字", desktop.MaxRDPTypedRunes)
	state.typeDesktopClipboard(session)
	if !slices.Equal(remote.typedTexts(), []string{remote.clipboard}) {
		t.Fatal("character limit was applied to UTF-8 bytes")
	}
	m := state.messages.Desktop
	remote.sendError = errors.New("closed connection")
	state.typeDesktopClipboard(session)
	if state.status != m.TypeClipboardFailed {
		t.Fatal("typing error not reported")
	}
	state.options.ClipboardText = func() (string, error) { return "", errors.New("busy") }
	state.typeDesktopClipboard(session)
	if state.status != m.TypeClipboardReadFailed {
		t.Fatal("clipboard error not reported")
	}
	state.options.ClipboardFiles = func() ([]string, error) { return []string{"file.txt"}, nil }
	state.options.ClipboardText = func() (string, error) { return "file.txt", nil }
	state.typeDesktopClipboard(session)
	if state.status != m.TypeClipboardEmpty || len(remote.typedTexts()) != 1 {
		t.Fatal("copied file name treated as text")
	}
}
