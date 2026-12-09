package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
)

// Typing into a text field repaints through a text event, which must not run
// the window's frame wake: that wake is where a terminal's output is parsed, so
// running it on a keystroke would put the echoed character behind whatever
// output is queued (t8y2/motty#2488). A real wake still runs it.
func TestTextInputRepaintsWithoutRunningTheFrameWake(t *testing.T) {
	state, _ := startupInputSession(t)
	wakes := 0
	var invalidator app.Invalidator
	config := state.WindowConfig(app.Config{
		Width: 1400, Height: 900, Tree: Tree(), Paint: state.Paint,
		OnKey: state.Key, OnShortcut: state.Shortcut, OnPointer: state.Pointer,
		TextInput:   state.TerminalFindInput,
		Invalidator: &invalidator,
		OnWake:      func() { wakes++; state.Wake() },
	})
	driver, err := app.NewDriver(config, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(driver.Close)

	// Open Find so the keyboard is in a text field, then settle any wake the
	// opening itself asked for.
	find := state.shortcuts.chords.Chord(shortcutFind)
	if err := driver.Chord(find.Modifiers, string(find.Char)); err != nil {
		t.Fatal(err)
	}
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	before := wakes
	if err := driver.Type("abc"); err != nil {
		t.Fatal(err)
	}
	if wakes != before {
		t.Fatalf("typing ran the frame wake %d times, want none", wakes-before)
	}

	invalidator.Invalidate()
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	if wakes == before {
		t.Fatal("a wake did not run the frame wake")
	}
}
