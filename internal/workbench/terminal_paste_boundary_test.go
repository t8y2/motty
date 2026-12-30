package workbench

import (
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

// A container shell has no integration markers. Pasting must establish the
// same conservative erase boundary as typing, including after a redraw.
func TestPastedInputKeepsPredictionOffContainerPrompt(t *testing.T) {
	for _, bracketed := range []bool{false, true} {
		t.Run(map[bool]string{false: "plain", true: "bracketed"}[bracketed], func(t *testing.T) {
			state, _, _, shell := liveSession(t)
			session := &state.sessions[0]
			terminal := session.term
			shell.say("\x1b[2J\x1b[Hroot@container:/# ")
			if bracketed {
				shell.say("\x1b[?2004h")
			}
			state.Wake()
			start := terminal.screen.Cursor().X
			state.Paint(&gfx.Canvas{}, gfx.Size{Width: 1400, Height: 900})
			input := state.TerminalInput(app.TextInputContext{ID: terminalHit(state, 0), Terminal: true})
			uuid := "2bd2507a-b286-428d-acfa-b2d1d72b4276"
			input.OnEvent(app.TextEvent{Kind: app.TextPaste, Text: uuid})
			if got, known := terminal.prediction.inputStart(terminal.screen); !known || got != start {
				t.Fatalf("paste boundary = %d (known=%v), want %d", got, known, start)
			}
			shell.say(uuid)
			state.Wake()
			// Completion or an IME composition can reset the overlay on this row.
			terminal.prediction.reset()
			now := time.Second
			terminal.prediction.echo = 100 * time.Millisecond
			terminal.prediction.shown = true
			for range len(uuid) + 20 {
				terminal.prediction.key(terminal, []byte{127}, now, true, 0)
				now += time.Millisecond
			}
			if terminal.prediction.predCursorX < start {
				t.Fatalf("erase crossed prompt: %d < %d", terminal.prediction.predCursorX, start)
			}
			if !strings.HasPrefix(terminal.screen.RowText(terminal.screen.Cursor().Y), "root@container:/# ") {
				t.Fatal("prediction changed emulator contents")
			}
			// A different physical row must never inherit the old prompt boundary.
			terminal.screen.Write([]byte("\r\n$ "))
			if got, known := terminal.prediction.inputStart(terminal.screen); known {
				t.Fatalf("new row inherited boundary %d", got)
			}
		})
	}
}
