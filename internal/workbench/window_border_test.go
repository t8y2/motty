package workbench

import "testing"

// The main window's system border is the line that separates it from whatever
// is behind it; matching the window's own surface made it invisible, and a
// translucent color let the desktop show through. It must stay opaque, use the
// same edge color as the rest of the window chrome, and follow theme switches.
func TestWindowBorderDrawsTheWindowEdge(t *testing.T) {
	state := newTestState(t, testOptions(t))
	dark := state.WindowBorderColor()
	if dark.Alpha != 1 {
		t.Fatalf("border alpha = %v, want an opaque color", dark.Alpha)
	}
	if dark == windowClearColor(state.WindowColor()) {
		t.Fatal("border matches the window surface and does not read as a line")
	}
	if want := windowClearColor(state.pal.windowStroke); dark != want {
		t.Fatalf("border = %v, want the palette's window stroke %v", dark, want)
	}

	state.Click(hitTheme)
	light := state.WindowBorderColor()
	if want := windowClearColor(state.pal.windowStroke); light != want {
		t.Fatalf("light border = %v, want the palette's window stroke %v", light, want)
	}
	if light == dark {
		t.Fatal("border did not follow the theme switch")
	}
}
