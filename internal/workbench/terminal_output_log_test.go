package workbench

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
)

func TestOutputLogStripperKeepsTextAndDropsSequences(t *testing.T) {
	tests := []struct {
		name  string
		input []string
		want  string
	}{
		{name: "plain text", input: []string{"show running-config\r\n!"}, want: "show running-config\r\n!"},
		{name: "colors", input: []string{"\x1b[31mred\x1b[0m normal"}, want: "red normal"},
		{name: "cursor movement", input: []string{"line1\r\n\x1b[1A\x1b[Kline2"}, want: "line1\r\nline2"},
		{name: "osc title bel", input: []string{"\x1b]0;router\x07after"}, want: "after"},
		{name: "osc title st", input: []string{"\x1b]12;blue\x1b\\after"}, want: "after"},
		{name: "charset escapes", input: []string{"\x1b(B\x1b)0plain"}, want: "plain"},
		{name: "bel and backspace dropped", input: []string{"a\x07b\x08c"}, want: "abc"},
		{name: "dcs payload", input: []string{"x\x1bP0;1 y\x1b\\z"}, want: "xz"},
		{name: "utf-8 kept", input: []string{"设备\x1b[1m配置\x1b[m\r\n"}, want: "设备配置\r\n"},
		{name: "sequence split across chunks", input: []string{"a\x1b[3", "1mb"}, want: "ab"},
		{name: "string split across chunks", input: []string{"a\x1b]0;ti", "tle\x07b"}, want: "ab"},
		{name: "terminator split across chunks", input: []string{"a\x1b]0;x\x1b", "\\b"}, want: "ab"},
		{name: "interrupted sequence restarts", input: []string{"a\x1b[1\x1b[2mb"}, want: "ab"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var strip outputLogStripper
			var out []byte
			for _, chunk := range test.input {
				out = strip.append(out, []byte(chunk), nil)
			}
			if got := string(out); got != test.want {
				t.Fatalf("strip(%q) = %q, want %q", strings.Join(test.input, "+"), got, test.want)
			}
		})
	}
}

func TestTerminalOutputLogWritesStrippedOutputToTheChosenFile(t *testing.T) {
	now := time.Second
	state, _, shell := liveRecordingSession(t, &now)
	session := &state.sessions[0]
	path := filepath.Join(t.TempDir(), "session.log")
	state.options.SaveFile = func(app.SaveFileOptions) (string, error) { return path, nil }

	state.toggleTerminalOutputLog(session)
	if !session.term.outputLog.active {
		t.Fatal("the log did not start")
	}
	if state.status == "" || !strings.Contains(state.status, path) {
		t.Fatalf("start status = %q, want it to name %q", state.status, path)
	}
	// What arrived before the toggle is already on the screen, not in the file.
	if data, err := os.ReadFile(path); err != nil || len(data) != 0 {
		t.Fatalf("the file started with %q, %v", data, err)
	}
	shell.say("interface GigabitEthernet0/1\r\n\x1b[1mdescription up\x1b[0m\x1b[?25l\r\n")
	state.Wake()
	shell.say("end\r")
	state.Wake()

	state.toggleTerminalOutputLog(session)
	if session.term.outputLog.active {
		t.Fatal("the log did not stop")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := "interface GigabitEthernet0/1\r\ndescription up\r\nend\r"; string(data) != want {
		t.Fatalf("log = %q, want %q", data, want)
	}
	requirePrivateFile(t, path)
}

func TestTerminalOutputLogTimestampsFollowVisibleLines(t *testing.T) {
	const first = "[2026-10-31 15:04:05.123] "
	const second = "[2026-10-31 15:04:06.123] "
	const rest = "设备\r\n" + second + "\n" + second + "two\r" + second + "last"
	for _, test := range []struct{ name, format, existing, lead, want string }{
		{"milliseconds", "milliseconds", "", "", first + rest},
		{"existing partial line", "milliseconds", "old", "", "old" + rest},
		{"existing carriage return", "milliseconds", "old\r", "\n", "old\r\n" + first + rest},
		{"seconds", "seconds", "old\n", "", "old\n[2026-10-31 15:04:05] 设备\r\n[2026-10-31 15:04:06] \n[2026-10-31 15:04:06] two\r[2026-10-31 15:04:06] last"},
		{"default", "", "old", "", "old设备\r\n\ntwo\rlast"},
	} {
		t.Run(test.name, func(t *testing.T) {
			now := time.Second
			state, _, shell := liveRecordingSession(t, &now)
			saved := state.snapshot()
			saved.OutputLogTimestamp = test.format
			state.restoreShared(saved)
			wall := time.Date(2026, 10, 31, 15, 4, 5, 123000000, time.Local)
			state.options.WallNow = func() time.Time { return wall }
			path := filepath.Join(t.TempDir(), "session.log")
			if test.existing != "" {
				if err := os.WriteFile(path, []byte(test.existing), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			state.options.SaveFile = func(app.SaveFileOptions) (string, error) { return path, nil }
			session := &state.sessions[0]
			state.toggleTerminalOutputLog(session)
			for _, chunk := range []string{test.lead + "\x1b[3", "1m设", "备\r\x1b[0m"} {
				shell.say(chunk)
				state.Wake()
			}
			wall = wall.Add(time.Second)
			shell.say("\n\ntwo\rlast")
			state.Wake()
			state.toggleTerminalOutputLog(session)
			if got, err := os.ReadFile(path); err != nil || string(got) != test.want {
				t.Fatalf("log = %q, %v; want %q", got, err, test.want)
			}
		})
	}
}

func TestTerminalOutputLogTimestampSettingPersists(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	clickSettingsChoiceInRow(t, state, state.messages.Tools.OutputLogTimeRow, state.messages.Tools.OutputLogMilliseconds)
	restored := newTestState(t, options)
	if got := restored.outputLogTimestamp; got != outputLogTimeMilliseconds {
		t.Fatalf("restored timestamp precision = %q, want milliseconds", got)
	}
	restored.restoreSettingsDefaults(settingsTerminal)
	if got := restored.outputLogTimestamp; got != outputLogTimeOff {
		t.Fatalf("timestamp precision after restoring defaults = %q, want off", got)
	}
}

func TestTerminalOutputLogAppendsToAnExistingFile(t *testing.T) {
	now := time.Second
	state, _, shell := liveRecordingSession(t, &now)
	session := &state.sessions[0]
	path := filepath.Join(t.TempDir(), "session.log")
	if err := os.WriteFile(path, []byte("earlier\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	state.options.SaveFile = func(app.SaveFileOptions) (string, error) { return path, nil }

	state.toggleTerminalOutputLog(session)
	shell.say("later\r\n")
	state.Wake()
	state.toggleTerminalOutputLog(session)

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := "earlier\r\nlater\r\n"; string(data) != want {
		t.Fatalf("log = %q, want %q", data, want)
	}
	// An existing file is the user's: the log keeps its permissions instead of
	// rewriting a mode the picker never asked for. (Windows modes are not
	// Unix permission bits; the chmod path is only checked on Unix.)
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o644 {
			t.Fatalf("existing file mode = %v, want it left at 0644", info.Mode().Perm())
		}
	}
}

func TestTerminalOutputLogStopsWhenTheShellEnds(t *testing.T) {
	now := time.Second
	state, _, shell := liveRecordingSession(t, &now)
	session := &state.sessions[0]
	state.closeOnEnd = closeOnEndKeep // the log stopping, not the close, is what is tested
	path := filepath.Join(t.TempDir(), "session.log")
	state.options.SaveFile = func(app.SaveFileOptions) (string, error) { return path, nil }
	state.toggleTerminalOutputLog(session)
	shell.say("last words\r\n")
	shell.end(nil)
	state.Wake()

	if session.term.outputLog.active {
		t.Fatal("logging stayed on after the shell ended")
	}
	if !strings.Contains(state.status, path) {
		t.Fatalf("stop status = %q, want it to name %q", state.status, path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := "last words\r\n"; string(data) != want {
		t.Fatalf("log = %q, want %q", data, want)
	}
}

func TestTerminalOutputLogStopsOnAWriteFailure(t *testing.T) {
	now := time.Second
	state, _, shell := liveRecordingSession(t, &now)
	session := &state.sessions[0]
	path := filepath.Join(t.TempDir(), "session.log")
	state.options.SaveFile = func(app.SaveFileOptions) (string, error) { return path, nil }
	state.toggleTerminalOutputLog(session)
	// Pull the file out from under the log, the way a full disk or a deleted
	// file would.
	if err := session.term.outputLog.file.Close(); err != nil {
		t.Fatal(err)
	}
	shell.say("after the failure\r\n")
	state.Wake()

	if session.term.outputLog.active {
		t.Fatal("logging stayed on after a failed write")
	}
	want := strings.SplitN(state.messages.OutputLogFailedFmt, "%", 2)[0]
	if !strings.HasPrefix(state.status, want) {
		t.Fatalf("failure status = %q, want it to start with %q", state.status, want)
	}
	// A second failure cannot revive the closed log.
	shell.say("more\r\n")
	state.Wake()
	if session.term.outputLog.active {
		t.Fatal("a stopped log restarted on its own")
	}
}

func TestTerminalOutputLogCancellingThePickerChangesNothing(t *testing.T) {
	now := time.Second
	state, _, _ := liveRecordingSession(t, &now)
	session := &state.sessions[0]
	state.options.SaveFile = func(app.SaveFileOptions) (string, error) { return "", app.ErrCanceled }
	before := state.status
	state.toggleTerminalOutputLog(session)
	if session.term.outputLog.active {
		t.Fatal("cancelling the picker started a log")
	}
	if state.status != before {
		t.Fatalf("cancelling changed the status from %q to %q", before, state.status)
	}
}

func TestTerminalOutputLogMenuRowTogglesIt(t *testing.T) {
	now := time.Second
	state, _, _ := liveRecordingSession(t, &now)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	path := filepath.Join(t.TempDir(), "session.log")
	state.options.SaveFile = func(app.SaveFileOptions) (string, error) { return path, nil }

	// The context-menu row is the entry point: choosing it starts the log.
	rightClick(state, session, 400, 300)
	chooseMenu(t, state, hitTerminalMenuLog)
	if !session.term.outputLog.active {
		t.Fatal("the menu row did not start a log")
	}

	// With one running, the row names the way out, and choosing it closes the
	// file: reopening the menu offers the start label again.
	rightClick(state, session, 400, 300)
	chooseMenu(t, state, hitTerminalMenuLog)
	if session.term.outputLog.active {
		t.Fatal("the menu row did not stop the log")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("the log file is missing: %v", err)
	}
}

// A window that closes releases its shells without another pump pass, so the
// log's buffered tail must reach the file before it closes.
func TestTerminalOutputLogWindowCloseWritesTheBufferedTail(t *testing.T) {
	now := time.Second
	state, _, _ := liveRecordingSession(t, &now)
	session := &state.sessions[0]
	path := filepath.Join(t.TempDir(), "session.log")
	state.options.SaveFile = func(app.SaveFileOptions) (string, error) { return path, nil }
	state.toggleTerminalOutputLog(session)
	// Text that arrived after the last flush: it sits in the buffer now.
	state.appendTerminalOutputLog(session.term, []byte("last\x1b[0m words\r\n"))

	state.Close()

	if session.term.outputLog.active {
		t.Fatal("closing the window left the log active")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := "last words\r\n"; string(data) != want {
		t.Fatalf("log = %q, want %q", data, want)
	}
}
