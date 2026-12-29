package workbench

import (
	"context"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
)

func TestTerminalGutterDatePreference(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.setTerminalGutter(gutterNumbers)
	row, ok := roundTripRow(state, "terminal_gutter_date")
	if !ok || row.current != false {
		t.Fatalf("expected an opt-in date preference, got %+v, %v", row, ok)
	}
	change, err := preparePreference(state, row, true, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !change() {
		t.Fatal("preference change did not save")
	}
	restored := newTestState(t, options)
	if restored.terminalGutter != gutterBoth {
		t.Fatalf("date should enable timestamps and keep line numbers, got %v", restored.terminalGutter)
	}
	if !restored.terminalGutterDate {
		t.Fatal("date setting was not restored")
	}
	restored.restoreSettingsDefaults(settingsTerminal, settingsTabTerminalDisplay)
	if restored.terminalGutterDate || restored.terminalGutter != gutterOff {
		t.Fatal("display reset left dated timestamps enabled")
	}
}

func TestTerminalGutterDateLayout(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.cellWidth = 8
	state.setTerminalGutter(gutterTime)
	before := state.gutterWidth()
	state.Click(hitSettingsGutterDate)
	if got := state.gutterWidth() - before; got != 11*state.cellWidth {
		t.Fatalf("date added %v pixels, want 11 cells", got)
	}
	at := time.Date(2026, 1, 2, 3, 4, 5, 123000000, time.Local).UnixMilli()
	for _, tc := range []struct {
		millis bool
		want   string
	}{
		{false, "2026-01-02 03:04:05"},
		{true, "2026-01-02 03:04:05.123"},
	} {
		state.setTerminalGutterMillis(tc.millis)
		_, got := formatGutter(gutterTime, state.gutterTimeLayout(), 1, at)
		if got != tc.want {
			t.Errorf("dated timestamp = %q, want %q", got, tc.want)
		}
	}
	state.toggleTerminalGutterTime()
	if state.terminalGutterDate {
		t.Fatal("hiding timestamps did not turn the date off")
	}
}

func TestTerminalGutterDateToggleFollowsTimestampParts(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.toggleTerminalGutterDate()
	if state.terminalGutter != gutterTime || !state.terminalGutterDate {
		t.Fatalf("date alone: gutter=%v date=%v", state.terminalGutter, state.terminalGutterDate)
	}
	restored := newTestState(t, options)
	if restored.terminalGutter != gutterTime || !restored.terminalGutterDate {
		t.Fatalf("restored: gutter=%v date=%v", restored.terminalGutter, restored.terminalGutterDate)
	}

	state.setTerminalGutter(gutterNumbers)
	state.toggleTerminalGutterDate()
	if state.terminalGutter != gutterBoth || !state.terminalGutterDate {
		t.Fatalf("date with numbers: gutter=%v date=%v", state.terminalGutter, state.terminalGutterDate)
	}
	state.toggleTerminalGutterNumbers()
	if state.terminalGutter != gutterTime || !state.terminalGutterDate {
		t.Fatalf("numbers hidden: gutter=%v date=%v", state.terminalGutter, state.terminalGutterDate)
	}
	state.toggleTerminalGutterTime()
	if state.terminalGutter != gutterOff || state.terminalGutterDate {
		t.Fatalf("time hidden: gutter=%v date=%v", state.terminalGutter, state.terminalGutterDate)
	}

	state.toggleTerminalGutterDate()
	state.setTerminalGutterMillis(true)
	if !state.terminalGutterDate || !state.terminalGutterMillis {
		t.Fatalf("date and milliseconds: date=%v millis=%v", state.terminalGutterDate, state.terminalGutterMillis)
	}
	state.toggleTerminalGutterDate()
	if state.terminalGutterDate || !state.terminalGutterMillis || !state.terminalGutter.times() {
		t.Fatalf("date hidden: gutter=%v date=%v millis=%v", state.terminalGutter, state.terminalGutterDate, state.terminalGutterMillis)
	}
	state.setTerminalGutter(gutterNumbers)
	if state.terminalGutterDate {
		t.Fatal("hiding the times kept the date on")
	}
}

func TestTerminalMenuGutterDateCheckbox(t *testing.T) {
	state, _, _, _ := liveSession(t)
	session := &state.sessions[0]
	paintMenu := func() *gfx.Canvas {
		t.Helper()
		state.openTerminalMenu(session)
		canvas, _ := paintedTexts(state)
		return canvas
	}
	dateHit := func() gfx.Hit {
		t.Helper()
		hit, ok := menuHit(paintMenu(), state, hitTerminalMenuGutterDate)
		if !ok {
			t.Fatal("terminal menu has no date checkbox")
		}
		return hit
	}

	if hit := dateHit(); hit.Checked {
		t.Fatal("date checkbox started checked")
	}
	if hit, ok := menuHit(paintMenu(), state, hitTerminalMenuGutterTime); !ok || hit.Checked {
		t.Fatalf("timestamps checkbox = %+v, painted=%v", hit, ok)
	}

	state.openTerminalMenu(session)
	chooseMenu(t, state, hitTerminalMenuGutterDate)
	if !state.terminalGutterDate || state.terminalGutter != gutterTime {
		t.Fatalf("after choosing date: gutter=%v date=%v", state.terminalGutter, state.terminalGutterDate)
	}
	if hit := dateHit(); !hit.Checked {
		t.Fatal("date checkbox stayed unchecked after choosing it")
	}
	if hit, ok := menuHit(paintMenu(), state, hitTerminalMenuGutterTime); !ok || !hit.Checked {
		t.Fatalf("choosing date left timestamps unchecked: %+v, painted=%v", hit, ok)
	}

	state.openTerminalMenu(session)
	chooseMenu(t, state, hitTerminalMenuGutterDate)
	if state.terminalGutterDate || !state.terminalGutter.times() {
		t.Fatalf("unchecking date: gutter=%v date=%v", state.terminalGutter, state.terminalGutterDate)
	}
	if hit := dateHit(); hit.Checked {
		t.Fatal("date checkbox stayed checked after choosing it again")
	}

	state.setTerminalGutter(gutterNumbers)
	state.openTerminalMenu(session)
	chooseMenu(t, state, hitTerminalMenuGutterDate)
	if state.terminalGutter != gutterBoth || !state.terminalGutterDate || !state.terminalGutter.numbers() {
		t.Fatalf("date with line numbers: gutter=%v date=%v", state.terminalGutter, state.terminalGutterDate)
	}

	state.setTerminalGutterMillis(true)
	state.openTerminalMenu(session)
	chooseMenu(t, state, hitTerminalMenuGutterDate)
	if state.terminalGutterDate || !state.terminalGutterMillis || !state.terminalGutter.times() {
		t.Fatalf("hiding date dropped milliseconds: gutter=%v date=%v millis=%v", state.terminalGutter, state.terminalGutterDate, state.terminalGutterMillis)
	}
	if hit, ok := menuHit(paintMenu(), state, hitTerminalMenuGutterMillis); !ok || !hit.Checked {
		t.Fatalf("milliseconds checkbox = %+v, painted=%v", hit, ok)
	}
}
