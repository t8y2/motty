package workbench

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
)

func TestFormatGutterMilliseconds(t *testing.T) {
	state := &State{terminalGutterMillis: true}
	at := time.Date(2026, 1, 2, 14, 32, 1, 123000000, time.Local).UnixMilli()
	if line, got := formatGutter(gutterBoth, state.gutterTimeLayout(), 7, at); line != "7" || got != "14:32:01.123" {
		t.Fatalf("millisecond gutter = %q, %q, want %q, %q", line, got, "7", "14:32:01.123")
	}
	if _, got := formatGutter(gutterTime, (&State{}).gutterTimeLayout(), 7, at); got != "14:32:01" {
		t.Fatalf("second gutter = %q, want %q", got, "14:32:01")
	}
	if _, got := formatGutter(gutterTime, state.gutterTimeLayout(), 7, 0); got != "" {
		t.Fatalf("unwritten line time = %q, want empty", got)
	}
}

func TestTerminalGutterMillisSettingAppliesAndPersists(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	state.selectSettingsTab(settingsTabTerminalDisplay)
	state.Click(hitSettingsGutterMillis)
	if state.terminalGutter != gutterTime || !state.terminalGutterMillis {
		t.Fatalf("after choosing milliseconds: gutter=%v millis=%v", state.terminalGutter, state.terminalGutterMillis)
	}
	state.selectSettingsTab(settingsTabTerminalInput)
	restored := newTestState(t, options)
	if restored.terminalGutter != gutterTime || !restored.terminalGutterMillis {
		t.Fatalf("restored: gutter=%v millis=%v", restored.terminalGutter, restored.terminalGutterMillis)
	}
	restored.restoreSettingsDefaults(settingsTerminal, settingsTabTerminalDisplay)
	if restored.terminalGutter != gutterOff || restored.terminalGutterMillis {
		t.Fatalf("after restore defaults: gutter=%v millis=%v", restored.terminalGutter, restored.terminalGutterMillis)
	}
}

func TestTerminalGutterMillisecondsFollowTimestampParts(t *testing.T) {
	state := newTestState(t, testOptions(t))
	if !state.setTerminalGutterMillis(true) || state.terminalGutter != gutterTime || !state.terminalGutterMillis {
		t.Fatalf("milliseconds alone: gutter=%v millis=%v", state.terminalGutter, state.terminalGutterMillis)
	}
	state.setTerminalGutter(gutterNumbers)
	if !state.setTerminalGutterMillis(true) || state.terminalGutter != gutterBoth || !state.terminalGutterMillis {
		t.Fatalf("milliseconds with numbers: gutter=%v millis=%v", state.terminalGutter, state.terminalGutterMillis)
	}
	state.toggleTerminalGutterNumbers()
	if state.terminalGutter != gutterTime || !state.terminalGutterMillis {
		t.Fatalf("numbers hidden: gutter=%v millis=%v", state.terminalGutter, state.terminalGutterMillis)
	}
	state.toggleTerminalGutterTime()
	if state.terminalGutter != gutterOff || state.terminalGutterMillis {
		t.Fatalf("time hidden: gutter=%v millis=%v", state.terminalGutter, state.terminalGutterMillis)
	}
	state.setTerminalGutterMillis(true)
	state.setTerminalGutter(gutterNumbers)
	if state.terminalGutterMillis {
		t.Fatal("hiding the times kept milliseconds on")
	}
}

func TestSaveTerminalOutputUsesGutterMilliseconds(t *testing.T) {
	state, session, _ := selectionState()
	state.viewport.Width = 600
	state.outputSaveTime = true
	at := time.Date(2026, 1, 2, 14, 32, 1, 123000000, time.Local).UnixMilli()
	state.wallClock = func() int64 { return at }
	if !state.setTerminalGutterMillis(true) {
		t.Fatal("millisecond timestamps did not turn on")
	}
	session.term.write([]byte("UART TX\r\n"))
	path := filepath.Join(t.TempDir(), "output.txt")
	state.options.SaveFile = func(app.SaveFileOptions) (string, error) { return path, nil }
	state.saveTerminalOutput(session)
	if got, err := os.ReadFile(path); err != nil || string(got) != "2026-01-02 14:32:01.123 UART TX\n" {
		t.Fatalf("saved output = %q, %v", got, err)
	}
}

// The public preference goes through the same setter as the settings page:
// turning milliseconds on must also show the times it belongs to.
func TestGutterMillisPreferenceTurnsTimestampsOn(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	row, ok := roundTripRow(state, "terminal_gutter_millis")
	if !ok || row.current != false {
		t.Fatalf("gutter milliseconds preference = %+v, %v", row, ok)
	}
	change, err := preparePreference(state, row, true, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !change() {
		t.Fatal("preference change did not save")
	}
	if state.terminalGutter != gutterTime || !state.terminalGutterMillis {
		t.Fatalf("after preference: gutter=%v millis=%v", state.terminalGutter, state.terminalGutterMillis)
	}
	restored := newTestState(t, options)
	if restored.terminalGutter != gutterTime || !restored.terminalGutterMillis {
		t.Fatalf("restored preference: gutter=%v millis=%v", restored.terminalGutter, restored.terminalGutterMillis)
	}
}
