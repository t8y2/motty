package workbench

import (
	"encoding/json"
	"testing"

	"github.com/vivaui/viva/gfx"
)

// TestTerminalLineHeightScalesCellHeight checks the spacing rescales the row
// height from the same font, and only the height (columns are untouched), and that
// the default leaves the font's own cell as it was.
func TestTerminalLineHeightScalesCellHeight(t *testing.T) {
	state := newTestState(t, testOptions(t))
	var canvas gfx.Canvas
	paint := func() { state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900}) }
	paint()
	if state.terminalLineHeight.Value != terminalLineHeightDefault {
		t.Fatalf("default spacing = %v, want %d", state.terminalLineHeight.Value, terminalLineHeightDefault)
	}
	base, baseWidth := state.cellHeight, state.cellWidth
	for _, percent := range []float32{terminalLineHeightMin, 125, terminalLineHeightMax} {
		state.terminalLineHeight.Value = percent
		paint()
		if want := base * percent / terminalLineHeightDefault; !aboutEqual(state.cellHeight, want) {
			t.Fatalf("at %v%% cell height = %v, want %v", percent, state.cellHeight, want)
		}
		if !aboutEqual(state.cellWidth, baseWidth) {
			t.Fatalf("at %v%% cell width changed to %v, want %v", percent, state.cellWidth, baseWidth)
		}
	}
	state.terminalLineHeight.Value = terminalLineHeightDefault
	paint()
	if !aboutEqual(state.cellHeight, base) {
		t.Fatalf("back at the default cell height = %v, want base %v", state.cellHeight, base)
	}
}

// TestTerminalLineHeightPersistsRoundTrip checks the setting survives a save and
// load with the same spacing and the same derived cell height.
func TestTerminalLineHeightPersistsRoundTrip(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.terminalLineHeight.Value = 115
	state.save()
	reloaded := newTestState(t, options)
	if reloaded.terminalLineHeight.Value != 115 {
		t.Fatalf("reloaded spacing = %v, want 115", reloaded.terminalLineHeight.Value)
	}
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	reloaded.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if !aboutEqual(reloaded.cellHeight, state.cellHeight) {
		t.Fatalf("reloaded cell height = %v, want %v", reloaded.cellHeight, state.cellHeight)
	}
}

// TestTerminalLineHeightReadsTheThreeNamedSpacings keeps the choice made before
// the slider: a file that names a spacing lands on the percentage it drew at.
func TestTerminalLineHeightReadsTheThreeNamedSpacings(t *testing.T) {
	state := newTestState(t, testOptions(t))
	for name, want := range map[string]float32{"compact": 90, "roomy": 125, "normal": 100, "": 100} {
		state.restoreTerminalLineHeight(savedState{TerminalLineHeight: name})
		if state.terminalLineHeight.Value != want {
			t.Fatalf("%q restored as %v, want %v", name, state.terminalLineHeight.Value, want)
		}
	}
	state.restoreTerminalLineHeight(savedState{TerminalLineHeight: "roomy", TerminalLineHeightPercent: 110})
	if state.terminalLineHeight.Value != 110 {
		t.Fatalf("a saved percentage must win over the old name, got %v", state.terminalLineHeight.Value)
	}
	state.restoreTerminalLineHeight(savedState{TerminalLineHeightPercent: 900})
	if state.terminalLineHeight.Value != terminalLineHeightMax {
		t.Fatalf("an out-of-range file must clamp, got %v", state.terminalLineHeight.Value)
	}
}

func aboutEqual(a, b float32) bool {
	const eps = 0.01
	return a-b < eps && b-a < eps
}

// TestSyncedLineSpacingRefitsOpenTerminals covers the live-window restore path:
// a spacing that arrives from another device has to change the open grid with the
// next frame, not on the next resize.
func TestSyncedLineSpacingRefitsOpenTerminals(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.sessions = append(state.sessions, Session{ID: 1, term: newTerminal(80, 24)})
	state.activeSessionID = 1
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	state.fitTerminals()
	_, before := state.sessions[0].term.screen.Size()

	var saved savedState
	if err := json.Unmarshal([]byte(`{"terminal_line_height":"roomy"}`), &saved); err != nil {
		t.Fatal(err)
	}
	state.restoreShared(saved)
	if state.terminalLineHeight.Value != 125 {
		t.Fatalf("spacing = %v, want 125", state.terminalLineHeight.Value)
	}
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	_, after := state.sessions[0].term.screen.Size()
	if after >= before {
		t.Fatalf("rows %d then %d: a taller row should fit fewer", before, after)
	}
	state.fitTerminals()
	if _, again := state.sessions[0].term.screen.Size(); again != after {
		t.Fatalf("rows %d after a second fit, want the same %d", again, after)
	}
}
