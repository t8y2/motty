package workbench

import (
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
)

var testFonts = []string{"Fira Code", "Iosevka", "JetBrains Mono", "Menlo"}

func fontOptions(t testing.TB, families []string) Options {
	options := freshOptions(t)
	options.StatePath = options.KnownHostsPath[:strings.LastIndex(options.KnownHostsPath, "known_hosts")] + "state.json"
	options.Keystore = &memKeys{}
	options.MonoFamilies = func() []string { return families }
	return options
}

// waitFor drives the window's wake-ups until condition holds: the font list is
// read off the window thread and arrives through them.
func waitFor(t testing.TB, state *State, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(waitBudget())
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for the window")
		}
		state.Wake()
		time.Sleep(2 * time.Millisecond)
	}
}

// waitForPicker drives the window's paints until condition holds: the font list
// is the picker page's effect, so its result lands on a paint that takes it.
func waitForPicker(t testing.TB, state *State, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	var canvas gfx.Canvas
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for the picker")
		}
		state.Wake()
		canvas.Reset()
		state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
		time.Sleep(2 * time.Millisecond)
	}
}

// clickFontPickerRow delivers a click on a row of the open picker the way the
// runtime does: the paint it runs is the event pass of that row's click, where
// the row reads Clicked in place.
func clickFontPickerRow(t testing.TB, state *State, row int) {
	t.Helper()
	var canvas gfx.Canvas
	canvas.BeginEventPass(hitFontPickerItemList.At(row), gfx.ClickInfo{})
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	canvas.EndEventPass()
}

func fontOptionsFrom(options Options, family string) Options {
	state := New(options)
	state.useTerminalFont(fontEntry{family: family})
	state.save()
	state.Close()
	return options
}
