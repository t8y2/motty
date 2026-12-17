package workbench

import (
	"strings"
	"testing"
	"time"

	"motty/internal/cmdhistory"

	"github.com/vivaui/viva/gfx"
)

func TestLongHistoryCompletionUsesTerminalWidth(t *testing.T) {
	state, shell, advance := shellSuggestionSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	state.history.on = true
	command := "deploy " + strings.Repeat("service-", 16) + "production"
	state.history.ghost = map[string][]cmdhistory.Entry{historyKey(session): {{Command: command, Used: time.Now()}}, "": nil}
	echoShellWithSuggestion(shell, "", "")
	advance(100 * time.Millisecond)
	typeTerminalText(state, "dep")
	state.Wake()
	for _, width := range []float32{1400, 760} {
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: width, Height: 900})
		hit, ok := hitByID(&canvas, hitCompletionList.At(0))
		if !ok || hit.Label != command {
			t.Fatal("missing history row")
		}
		shown := false
		for _, label := range canvas.Texts() {
			if label.Value == command {
				shown = true
			}
		}
		if shown != (width == 1400) {
			t.Errorf("window %v, row %v: full command visible = %v", width, hit.Bounds, shown)
		}
	}
}
