package workbench

import (
	"strings"
	"testing"
	"time"

	"motty/internal/term"
)

// echoed plays what a server does with typed text: it arrives after delay, is
// drawn on the emulator and then judged against the prediction.
func echoed(screen *term.Terminal, prediction *terminalPrediction, output string, now time.Duration) bool {
	screen.Write([]byte(output))
	return prediction.reconcile(screen, now)
}

// slowLink replaces the workbench clock with one the test moves, so that echoes
// can take as long as a long link makes them. The workbench draws no guess where
// the echo beats the next frame, which a test running in microseconds would be.
func slowLink(state *State) (advance func(time.Duration)) {
	now := state.now()
	state.options.Now = func() time.Duration { return now }
	return func(delay time.Duration) { now += delay }
}

func visibleAt(prediction *terminalPrediction, now time.Duration) (string, bool) {
	text, _, visible := prediction.overlay(now)
	return text, visible
}

func containsExact(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func containsSubstring(values []string, sub string) bool {
	for _, value := range values {
		if strings.Contains(value, sub) {
			return true
		}
	}
	return false
}

func TestPredictionStopsBeforeACustomSuggestionColor(t *testing.T) {
	screen := term.New(40, 4, 0)
	screen.SetPromptToken("owner")
	screen.Write([]byte("\x1b]777;motty-suggestion;owner;#d3aa8d\x07"))
	color := term.RGB(0xd3, 0xaa, 0x8d)
	cells := make([]term.Cell, 20)
	for i, r := range "git" {
		cells[i] = term.Cell{R: r}
	}
	for i, r := range " status" {
		cells[3+i] = term.Cell{R: r, FG: color}
	}
	if end := predictionRowEditEnd(screen, cells, 20, 3); end != 3 {
		t.Fatalf("edit end = %d, want 3 before the colored suggestion", end)
	}
}
