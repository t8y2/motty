package workbench

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/internal/outputlog"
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
	records, err := state.store().Records()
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
	for _, h := range []Host{{ID: localHostID}, {Protocol: protocolVNC}, {Protocol: protocolWSL}, {Protocol: protocolADB}} {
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
	state.withTerminalOutputLog(term, func() { term.write([]byte("manual")) })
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

func TestAutoOutputLogSerialProtocol(t *testing.T) {
	dir := t.TempDir()
	state := newTestState(t, testOptions(t))
	state.autoLog = autoLogSettings{Enabled: true, Directory: dir}
	term := newTerminal(80, 24)
	term.shell = &fakeShell{done: make(chan struct{})}
	state.sessions = []Session{{ID: 1, term: term}}
	session := &state.sessions[0]
	session.host = Host{Protocol: protocolSerial, Label: "serial console", Address: "COM3"}
	state.startAutoOutputLog(session)
	if term.outputLog.auto == nil || !term.outputLog.active {
		t.Fatal("serial connection was not logged")
	}
	w := term.outputLog.auto
	state.withTerminalOutputLog(term, func() { term.write([]byte("boot ok\r\n")) })
	state.flushTerminalOutputLog(term)
	state.closeAutoOutputLog(term)
	select {
	case <-w.done:
	case <-time.After(5 * time.Second):
		t.Fatal("log writer did not finish")
	}
	if w.err != nil {
		t.Fatal(w.err)
	}
	paths, err := filepath.Glob(filepath.Join(dir, "*", "*.txt"))
	if err != nil || len(paths) != 1 {
		t.Fatalf("files = %v, %v", paths, err)
	}
	if data, err := os.ReadFile(paths[0]); err != nil || string(data) != "boot ok\r\n" {
		t.Fatalf("log = %q, %v", data, err)
	}
}

func typeAutoLogStepper(t *testing.T, state *State, id gfx.ID, value string) {
	t.Helper()
	state.Click(id)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 3400})
	input := state.WindowConfig(app.Config{}).TextInput(app.TextInputContext{ID: id})
	if input == nil {
		t.Fatalf("stepper %v has no page editor", id)
	}
	input.Editor.Insert(value)
	state.Key(gfx.KeyEvent{Target: id, Key: gfx.KeyEnter})
}

func TestAutoLogRotationSettingsPersistAndClamp(t *testing.T) {
	dir := t.TempDir()
	options := testOptions(t)
	state := newTestState(t, options)
	state.autoLog = autoLogSettings{Enabled: true, Directory: dir}
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	state.selectSettingsTab(settingsTabTerminalBehavior)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 3400})
	typeAutoLogStepper(t, state, hitAutoLogSegmentValue, "50")
	typeAutoLogStepper(t, state, hitAutoLogKeepValue, "10")
	if state.autoLog.fileSizeMB() != 50 || state.autoLog.keepFiles() != 10 {
		t.Fatalf("rotation settings = %d MiB, %d files", state.autoLog.fileSizeMB(), state.autoLog.keepFiles())
	}
	state.Close()
	restored := newTestState(t, options)
	if restored.autoLog.fileSizeMB() != 50 || restored.autoLog.keepFiles() != 10 {
		t.Fatalf("restored rotation settings = %d MiB, %d files", restored.autoLog.fileSizeMB(), restored.autoLog.keepFiles())
	}
	restored.Click(hitSettings)
	restored.selectSettingsCategory(settingsTerminal)
	restored.selectSettingsTab(settingsTabTerminalBehavior)
	restored.Paint(&canvas, gfx.Size{Width: 1400, Height: 3400})
	restored.Click(hitAutoLogSegmentPlus)
	restored.Click(hitAutoLogKeepPlus)
	if restored.autoLog.fileSizeMB() != 50+autoLogFileSizeStep || restored.autoLog.keepFiles() != 11 {
		t.Fatalf("stepped rotation settings = %d MiB, %d files", restored.autoLog.fileSizeMB(), restored.autoLog.keepFiles())
	}
	typeAutoLogStepper(t, restored, hitAutoLogSegmentValue, "9999")
	typeAutoLogStepper(t, restored, hitAutoLogKeepValue, "0")
	if restored.autoLog.fileSizeMB() != outputlog.MaxSegmentMiB || restored.autoLog.keepFiles() != outputlog.MinMaxFiles {
		t.Fatalf("clamped rotation settings = %d MiB, %d files", restored.autoLog.fileSizeMB(), restored.autoLog.keepFiles())
	}
	restored.Close()
}

func TestAutoLogSettingsApplyToRunningWriter(t *testing.T) {
	dir := t.TempDir()
	state := newTestState(t, testOptions(t))
	state.autoLog = autoLogSettings{Enabled: true, Directory: dir}
	w := &autoOutputWriter{}
	term := newTerminal(80, 24)
	term.outputLog = terminalOutputLog{auto: w, active: true}
	state.sessions = []Session{{ID: 1, term: term}}
	next := state.autoLog
	next.FileSizeMB = 50
	next.KeepFiles = 10
	state.applyAutoLog(next)
	if w.segmentMB.Load() != 50 || w.keepFiles.Load() != 10 || w.days.Load() != 30 {
		t.Fatalf("writer policy = %d MiB, %d files, %d days", w.segmentMB.Load(), w.keepFiles.Load(), w.days.Load())
	}
	term.outputLog = terminalOutputLog{}
	state.Close()
}

func TestAutoLogPendingBufferIsBounded(t *testing.T) {
	w := &autoOutputWriter{ready: make(chan struct{}, 1), done: make(chan struct{})}
	big := make([]byte, outputLogMaxPending+1)
	if err := w.enqueue(big); !errors.Is(err, errLogBacklog) {
		t.Fatalf("over-budget enqueue: %v", err)
	}
	if len(w.pending) != 0 {
		t.Fatalf("rejected bytes were buffered: %d", len(w.pending))
	}
	if err := w.enqueue(big[:outputLogMaxPending]); err != nil {
		t.Fatalf("full budget enqueue: %v", err)
	}
	if err := w.enqueue([]byte("x")); !errors.Is(err, errLogBacklog) {
		t.Fatalf("enqueue past budget: %v", err)
	}
	if len(w.pending) != outputLogMaxPending {
		t.Fatalf("pending = %d, want %d", len(w.pending), outputLogMaxPending)
	}
}

func TestAutoOutputLogPortableDirectory(t *testing.T) {
	options := testOptions(t)
	options.PortableRoot = t.TempDir()
	state := newTestState(t, options)
	dir := filepath.Join(options.PortableRoot, "AuditLogs")
	state.applyAutoLog(autoLogSettings{Enabled: true, Directory: dir, Days: 7})
	saved := state.snapshot()
	if got := saved.AutoLog.Directory; got != "AuditLogs" || state.autoLog.Directory != dir {
		t.Fatalf("saved directory = %q, live = %q", got, state.autoLog.Directory)
	}

	moved := testOptions(t)
	moved.PortableRoot = t.TempDir()
	restored := newTestState(t, moved)
	restored.restoreSettings(saved)
	want := filepath.Join(moved.PortableRoot, "AuditLogs")
	if cfg := restored.autoLog; !cfg.Enabled || cfg.Directory != want || cfg.Days != 7 {
		t.Fatalf("after moving portable copy: %+v, want directory %q", cfg, want)
	}

	nested := filepath.Join(options.PortableRoot, "AuditLogs", "2026")
	state.applyAutoLog(autoLogSettings{Enabled: true, Directory: nested, Days: 7})
	saved = state.snapshot()
	if got := saved.AutoLog.Directory; got != "AuditLogs/2026" || state.autoLog.Directory != nested {
		t.Fatalf("saved nested directory = %q, live = %q", got, state.autoLog.Directory)
	}
	restored.restoreSettings(saved)
	want = filepath.Join(moved.PortableRoot, "AuditLogs", "2026")
	if cfg := restored.autoLog; !cfg.Enabled || cfg.Directory != want || cfg.Days != 7 {
		t.Fatalf("after moving nested portable copy: %+v, want directory %q", cfg, want)
	}

	outside := t.TempDir()
	state.applyAutoLog(autoLogSettings{Enabled: true, Directory: outside})
	if got := state.snapshot().AutoLog.Directory; got != outside {
		t.Fatalf("external directory changed to %q", got)
	}
	installed := newTestState(t, testOptions(t))
	installed.restoreSettings(saved)
	if installed.autoLog.Enabled || installed.autoLog.Directory != "" {
		t.Fatal("installed copy accepted a relative log directory")
	}
	saved.AutoLog.Directory = filepath.Join("..", "elsewhere")
	restored.restoreSettings(saved)
	if restored.autoLog.Enabled || restored.autoLog.Directory != "" {
		t.Fatal("relative log directory escaped the portable folder")
	}
}
