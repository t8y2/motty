package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"motty/internal/sshconn"
)

func TestAutoOutputLogDeviceOptIn(t *testing.T) {
	dir := t.TempDir()
	options := testOptions(t)
	options.OpenDirectory = func(app.OpenDirectoryOptions) (string, error) { return "", app.ErrCanceled }
	state := newTestState(t, options)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	state.selectSettingsTab(settingsTabTerminalBehavior)
	state.Click(hitAutoLog)
	if state.autoLog.Enabled {
		t.Fatal("cancel enabled logging")
	}
	state.options.OpenDirectory = func(app.OpenDirectoryOptions) (string, error) { return dir, nil }
	state.Click(hitAutoLog)
	records, err := state.config.Records()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range records {
		if r.ID == "auto_output_log" || strings.Contains(string(r.Payload), filepath.Base(filepath.Dir(dir))) {
			t.Fatalf("device setting in shared record %q", r.ID)
		}
	}
	state.Close()
	restored := newTestState(t, options)
	if !restored.autoLog.Enabled || restored.autoLog.Directory != dir {
		t.Fatal("opt-in did not survive restart")
	}
	restored.restoreSettingsDefaults(settingsTerminal, settingsTabTerminalBehavior)
	if restored.autoLog.Enabled || restored.autoLog.Directory != "" {
		t.Fatal("reset kept logging enabled")
	}
}

func TestAutoOutputLogReconnectAndStop(t *testing.T) {
	dir := t.TempDir()
	world, options := newWorld(t)
	now := time.Second
	options.Now = func() time.Duration { return now }
	fixed := time.Date(2026, 1, 2, 3, 4, 5, 0, time.Local)
	options.WallNow = func() time.Time { return fixed }
	state := newTestState(t, options)
	state.autoLog = autoLogSettings{Enabled: true, Directory: dir}
	state.outputLogTimestamp = outputLogTimeMilliseconds
	state.connectionReconnect = reconnectThree
	conn := connect(t, state, world)
	opened := func() {
		conn.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseConnected })
		state.Wake()
	}
	redial := func() {
		disconnectEstablished(conn, state)
		now += time.Minute
		state.Wake()
		next := world.conns[len(world.conns)-1]
		if next == conn {
			t.Fatal("no retry")
		}
		conn = next
		opened()
	}
	opened()
	shell := conn.shell(t)
	shell.say("\x1b[3")
	state.Wake()
	shell.say("1mhello\x1b[0m\r")
	state.Wake()
	state.sessions[0].term.sendSecret([]byte("unseen-password"))
	shell.say("\nlast")
	redial()
	conn.shell(t).say("second")
	state.Wake()
	state.toggleTerminalOutputLog(&state.sessions[0])
	conn.shell(t).say("after-stop")
	state.Wake()
	redial()
	conn.shell(t).say("after-retry")
	state.Wake()
	state.Close()
	paths, err := filepath.Glob(filepath.Join(dir, "*", "*.txt"))
	if err != nil || len(paths) != 2 {
		t.Fatalf("files = %v, %v", paths, err)
	}
	stamp := "[2026-01-02 03:04:05.000] "
	want := map[string]bool{stamp + "hello\r\n" + stamp + "last": true, stamp + "second": true}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil || !want[string(data)] {
			t.Fatalf("unexpected log: %q, %v", data, err)
		}
		delete(want, string(data))
	}
}

func TestAutoOutputLogScopeAndManualFallback(t *testing.T) {
	dir := t.TempDir()
	state := newTestState(t, testOptions(t))
	state.autoLog = autoLogSettings{Enabled: true, Directory: filepath.Join(dir, "missing")}
	term := newTerminal(80, 24)
	term.shell = &fakeShell{done: make(chan struct{})}
	state.sessions = []Session{{ID: 1, term: term}}
	session := &state.sessions[0]
	for _, h := range []Host{{ID: localHostID}, {Protocol: protocolSerial}, {Protocol: protocolWSL}, {Protocol: protocolADB}} {
		session.host = h
		state.startAutoOutputLog(session)
		if term.outputLog.active {
			t.Fatalf("unexpected capture: %v", h.Protocol)
		}
	}
	session.host = Host{Protocol: protocolTelnet, Label: "serial console"}
	state.startAutoOutputLog(session)
	if term.outputLog.auto == nil {
		t.Fatal("telnet skipped")
	}
	<-term.outputLog.auto.done
	state.drainOutputLogs()
	if term.outputLog.active || term.shell == nil {
		t.Fatal("failed logging affected terminal or blocked manual logging")
	}
	path := filepath.Join(dir, "manual.txt")
	state.options.SaveFile = func(app.SaveFileOptions) (string, error) { return path, nil }
	state.toggleTerminalOutputLog(session)
	state.applyAutoLog(autoLogSettings{})
	state.appendTerminalOutputLog(term, []byte("manual"))
	state.toggleTerminalOutputLog(session)
	if data, err := os.ReadFile(path); err != nil || string(data) != "manual" {
		t.Fatalf("fallback = %q, %v", data, err)
	}
}

func TestAutoOutputLogRedirectAndDisable(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.autoLog = autoLogSettings{Enabled: true, Directory: first}
	conn := connect(t, state, world)
	conn.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseConnected })
	state.Wake()
	shell := conn.shell(t)
	shell.say("before\x1b]0;invisible")
	state.Wake()
	state.applyAutoLog(autoLogSettings{Enabled: true, Directory: second})
	shell.say("title\aafter")
	state.Wake()
	state.applyAutoLog(autoLogSettings{Directory: second})
	shell.say("private")
	state.Wake()
	state.Close()
	for dir, want := range map[string]string{first: "before", second: "after"} {
		paths, err := filepath.Glob(filepath.Join(dir, "*", "*.txt"))
		if err != nil || len(paths) != 1 {
			t.Fatalf("files %v: %v", paths, err)
		}
		data, err := os.ReadFile(paths[0])
		if err != nil || string(data) != want {
			t.Fatalf("log=%q, %v; want %q", data, err, want)
		}
	}
}
