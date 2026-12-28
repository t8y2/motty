package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"motty/internal/i18n"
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

func TestExportTruncatedTerminalOutput(t *testing.T) {
	for _, tc := range []struct {
		name   string
		export func(*State, *Session)
	}{
		{"text", (*State).saveTerminalOutput},
		{"connection log", (*State).exportConnectionLog},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, session, _ := selectionState()
			state.messages = i18n.For(i18n.English)
			screen := session.term.screen
			screen.SetScrollbackLimit(1)
			session.term.write([]byte("first\r\n2\r\n3\r\n4\r\n5\r\n6"))
			path := filepath.Join(t.TempDir(), "out.txt")
			state.options.SaveFile = func(app.SaveFileOptions) (string, error) {
				// Output can arrive between taking the snapshot and choosing the file.
				session.term.write([]byte("\r\nlast"))
				return path, nil
			}
			tc.export(state, session)
			if len(state.fileNotices.items) != 0 {
				t.Fatal("warned for a complete snapshot")
			}
			state.options.SaveFile = func(app.SaveFileOptions) (string, error) { return "", app.ErrCanceled }
			tc.export(state, session)
			if len(state.fileNotices.items) != 0 {
				t.Fatal("warned on cancellation")
			}
			state.options.SaveFile = func(app.SaveFileOptions) (string, error) {
				screen.ClearScrollback()
				return path, nil
			}
			tc.export(state, session)
			notices := state.fileNotices.items
			if len(notices) != 1 || notices[0].kind != components.ToastWarning || !strings.Contains(notices[0].detail, state.messages.ScrollbackUnlimited) {
				t.Fatalf("missing truncation guidance: %+v", notices)
			}
			data, err := os.ReadFile(path)
			if err != nil || !strings.HasSuffix(string(data), "2\n3\n4\n5\n6\nlast\n") || strings.Contains(string(data), "first") {
				t.Fatalf("export = %q, %v", data, err)
			}
			if !strings.Contains(state.status, path) || !strings.HasSuffix(screen.Text(), "last") {
				t.Fatalf("save feedback changed the live shell or lost the path: %q, %q", state.status, screen.Text())
			}
			session.term.write([]byte("\r\n7\r\n8"))
			state.fileNotices = fileNotices{}
			state.options.SaveFile = func(app.SaveFileOptions) (string, error) { return "", os.ErrPermission }
			tc.export(state, session)
			if items := state.fileNotices.items; len(items) != 1 || items[0].kind != components.ToastError {
				t.Fatalf("save failure should report only the error: %+v", items)
			}
		})
	}
}
