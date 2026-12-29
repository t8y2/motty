package workbench

import (
	"context"
	"testing"
	"time"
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
