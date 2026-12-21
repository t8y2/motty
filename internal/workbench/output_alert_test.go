package workbench

import (
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
)

// A terminal behind the settings page is not painted, so its shell must not
// be told a new size until the terminal is on screen again. Sending a hidden
// shell a window-change makes it repaint its prompt; that repaint arrives as
// unseen output and tints every hidden tab.
func TestHiddenTerminalResizeWaitsForTerminalPage(t *testing.T) {
	state, _, _, shell := liveSession(t)
	state.activeSection = sectionSettings
	before := shell.resizeCount()
	state.Resize(gfx.Size{Width: 900, Height: 650})
	if shell.resizeCount() != before {
		t.Fatalf("hidden shell received %d window changes while covered", shell.resizeCount()-before)
	}
	if !state.sessions[0].term.shellWaiting {
		t.Fatal("hidden terminal did not queue its shell size")
	}
	state.activeSection = sectionTerminal
	state.sessions[0].term.shellWaitAt = state.options.WallNow().Add(-shellResizeDelay - time.Second)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 900, Height: 650})
	if shell.resizeCount() != before+1 {
		t.Fatalf("the painted terminal sent %d window changes, want one", shell.resizeCount()-before)
	}
	cols, rows := state.sessions[0].term.screen.Size()
	if got := shell.lastResize(); got != [2]int{cols, rows} {
		t.Fatalf("shell received %v after painting, want %dx%d", got, cols, rows)
	}
}

// Resize can leave a repaint in flight as the terminal disappears behind the
// settings page. It is still the shell answering the resize, not output a
// background command produced.
func TestResizePromptRedrawDoesNotRaiseOutputAlert(t *testing.T) {
	newHiddenPrompt := func(t *testing.T) (*State, *Session, func(string) string) {
		t.Helper()
		state, _, _, _ := liveSession(t)
		session := &state.sessions[0]
		token := session.term.folderToken
		marker := func(kind string) string { return "\x1b]133;" + kind + ";motty=" + token + "\x07" }
		state.applyOutput(session, []byte(marker("A")+"$ "+marker("B")))
		state.backgroundOutputAlerts = true
		state.activeSection = sectionSettings
		session.outputAlert.kind = outputAlertNone
		state.Resize(gfx.Size{Width: 900, Height: 650})
		return state, session, marker
	}
	t.Run("prompt repaint ignored", func(t *testing.T) {
		state, session, marker := newHiddenPrompt(t)
		state.applyOutput(session, []byte("\r\x1b[K$ "+marker("B")))
		if session.outputAlert.kind != outputAlertNone {
			t.Fatalf("resize prompt repaint raised alert kind %v", session.outputAlert.kind)
		}
		state.applyOutput(session, []byte("job says hi\r\n"))
		if session.outputAlert.kind != outputAlertRunning {
			t.Fatalf("real background output raised alert kind %v, want running", session.outputAlert.kind)
		}
	})
	t.Run("output after resize alerts", func(t *testing.T) {
		state, session, _ := newHiddenPrompt(t)
		state.applyOutput(session, []byte("job says hi\r\n"))
		if session.outputAlert.kind != outputAlertRunning {
			t.Fatalf("background output after resize raised alert kind %v, want running", session.outputAlert.kind)
		}
	})
}
