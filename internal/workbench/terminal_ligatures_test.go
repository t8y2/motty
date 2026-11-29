package workbench

import (
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
)

// The terminal shapes a font's ligatures inside the cell grid unless the reader
// turns them off. The choice is part of what a row is prepared for, so the same
// row is built again when it changes.
func TestTerminalLigaturesFollowTheSetting(t *testing.T) {
	state, _, _, shell := liveSession(t)
	shell.say("-> x")
	state.Wake()

	runs := func() []gfx.TextRun {
		t.Helper()
		canvas, _ := paintedTexts(state)
		for _, text := range canvas.Texts() {
			if strings.HasPrefix(text.Value, "->") {
				return canvas.TextRuns(text)
			}
		}
		t.Fatal("the terminal row was not painted")
		return nil
	}
	if got := runs(); len(got) != 1 || !got[0].Ligatures {
		t.Fatalf("ligatures on: runs = %+v, want one shaped run", got)
	}
	state.terminalLigaturesOff = true
	if got := runs(); len(got) != 1 || got[0].Ligatures {
		t.Fatalf("ligatures off: runs = %+v, want one run drawn cell by cell", got)
	}
	state.terminalLigaturesOff = false
	if got := runs(); len(got) != 1 || !got[0].Ligatures {
		t.Fatalf("ligatures on again: runs = %+v, want the row shaped again", got)
	}
}

// The switch is a row of the terminal settings page, reachable by its name, and
// pressing it turns the shaping off.
func TestTheTerminalSettingsOfferTheLigatureSwitch(t *testing.T) {
	state := newTestState(t, testOptions(t))
	searchSettings(t, state, state.messages.SettingsTerminalLigatures)
	found := -1
	for index := 0; index < state.settings.count; index++ {
		if state.settings.results[index].label == state.messages.SettingsTerminalLigatures {
			found = index
		}
	}
	if found < 0 {
		t.Fatalf("the ligature switch is not in the settings search: %+v", state.settings.results[:state.settings.count])
	}
	state.Click(hitSettingsResultList.At(found))

	size := gfx.Size{Width: 1200, Height: 840}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	canvas = gfx.Canvas{}
	state.Paint(&canvas, size)
	hit, ok := hitByID(&canvas, hitSettingsLigatures)
	if !ok || hit.Label != state.messages.SettingsTerminalLigatures {
		t.Fatalf("the ligature switch is not painted: hit=%+v ok=%v", hit, ok)
	}
	state.Click(hit.ID)
	if !state.terminalLigaturesOff {
		t.Fatal("the ligature switch did not turn ligatures off")
	}
}

// The choice is kept across windows: off stays off, and on is the default a
// state that says nothing gets.
func TestTerminalLigaturesAreKeptAcrossWindows(t *testing.T) {
	options := freshOptions(t)
	state := newTestState(t, options)
	state.Click(hitSettingsLigatures)
	if !state.terminalLigaturesOff {
		t.Fatal("pressing the switch did not turn ligatures off")
	}
	state.save()

	reopened := newTestState(t, options)
	if !reopened.terminalLigaturesOff {
		t.Fatal("the saved ligature choice was not restored")
	}
	reopened.Click(hitSettingsLigatures)
	if reopened.terminalLigaturesOff {
		t.Fatal("pressing the switch again did not turn ligatures back on")
	}
	reopened.save()

	again := newTestState(t, options)
	if again.terminalLigaturesOff {
		t.Fatal("the default ligatures-on state was not restored")
	}
}
