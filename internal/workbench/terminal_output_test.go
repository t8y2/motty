package workbench

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
)

func TestSaveTerminalOutputIncludesGutterTimeOnlyWhenEnabled(t *testing.T) {
	state, session, _ := selectionState()
	state.viewport.Width = 600
	stamp := time.Date(2026, 1, 2, 23, 59, 59, 0, time.Local).UnixMilli()
	state.wallClock = func() int64 { return stamp }
	state.setTerminalGutter(gutterBoth)
	session.term.write([]byte("alpha\r\n"))
	stamp += 1000
	session.term.write([]byte("beta"))
	path := filepath.Join(t.TempDir(), "output.txt")
	state.options.SaveFile = func(app.SaveFileOptions) (string, error) { return path, nil }
	check := func(want string) {
		t.Helper()
		state.saveTerminalOutput(session)
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Fatalf("saved output = %q, %v, want %q", got, err, want)
		}
	}
	const plain = "alpha\nbeta\n"
	const dated = "2026-01-02 23:59:59 alpha\n2026-01-03 00:00:00 beta\n"
	check(plain)
	state.outputSaveTime = true
	check(dated)
	state.setTerminalGutter(gutterTime)
	check(dated)
	state.setTerminalGutter(gutterNumbers)
	check(plain)
	state.setTerminalGutter(gutterOff)
	check(plain)
}

func TestSaveTerminalOutputTimeSettingPersists(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	state.selectSettingsTab(settingsTabTerminalBehavior)
	state.Click(hitSettingsOutputSaveTime)
	restored := newTestState(t, options)
	if !restored.outputSaveTime {
		t.Fatal("save output timestamps setting did not persist")
	}
	restored.restoreSettingsDefaults(settingsTerminal, settingsTabTerminalBehavior)
	if restored.outputSaveTime {
		t.Fatal("restore defaults kept save output timestamps enabled")
	}
}
