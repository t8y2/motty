package workbench

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/keymap"

	"motty/internal/ai/gate"
	"motty/internal/ai/store"
	"motty/internal/ai/tools"
)

// TestAISettingsSearchDoesNotWrite checks discovery with an unopened or broken AI store.
func TestAISettingsSearchDoesNotWrite(t *testing.T) {
	options := roundTripOptions(t)
	missing := options.AIStorePath + ".missing"
	if _, err := store.ReadSettings(missing, "ai.context_lines"); err == nil {
		t.Fatal("missing store was accepted")
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatalf("read created a database: %v", err)
	}
	db, err := store.Open(options.AIStorePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetSetting("ai.context_lines", "123"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	s := newTestState(t, options)
	before, err := os.ReadFile(options.AIStorePath)
	if err != nil {
		t.Fatal(err)
	}
	search := desktopSettings(s, nil, nil, true, false)
	done := make(chan gate.Result, 1)
	go func() { done <- search(t.Context(), tools.NameSettingsSearch, []byte(`{"query":"ai_context_lines"}`)) }()
	pumpUntil(t, s, "read-only search", func() bool { return len(done) > 0 })
	result := <-done
	after, err := os.ReadFile(options.AIStorePath)
	if err != nil || !bytes.Equal(before, after) || s.ai.store != nil || s.ai.storeTried ||
		result.IsError || !strings.Contains(result.Text, `"current":123`) {
		t.Fatalf("search changed the store or returned stale settings: %v, %s", err, result.Text)
	}
	// A broken AI database must not prevent searching the other settings.
	if err := os.WriteFile(options.AIStorePath, []byte("invalid database"), 0600); err != nil {
		t.Fatal(err)
	}
	go func() {
		done <- search(t.Context(), tools.NameSettingsSearch, []byte(`{"query":"terminal_font_size"}`))
	}()
	pumpUntil(t, s, "search with unavailable AI store", func() bool { return len(done) > 0 })
	result = <-done
	if result.IsError || !strings.Contains(result.Text, `"total":1`) || !strings.Contains(result.Text, "ai_settings_unavailable") {
		t.Fatalf("other settings unavailable: %s", result.Text)
	}
}

// TestAISettingsPickerCancellation checks cancellation after a native picker returns.
func TestAISettingsPickerCancellation(t *testing.T) {
	for _, id := range []string{"background_enabled", "auto_output_log", "default_editor"} {
		t.Run(id, func(t *testing.T) {
			if id == "default_editor" && !customEditorSupported() {
				t.Skip("custom editor unavailable")
			}
			options := roundTripOptions(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			picture := filepath.Join(filepath.Dir(options.StatePath), "background.png")
			editor := filepath.Join(filepath.Dir(options.StatePath), "editor.exe")
			if err := os.WriteFile(editor, []byte("test"), 0600); err != nil {
				t.Fatal(err)
			}
			options.OpenFiles = func(app.OpenFileOptions) ([]string, error) {
				cancel()
				if id == "default_editor" {
					return []string{editor}, nil
				}
				return []string{picture}, nil
			}
			options.OpenDirectory = func(app.OpenDirectoryOptions) (string, error) {
				cancel()
				return filepath.Dir(options.StatePath), nil
			}
			s := newTestState(t, options)
			row, found := roundTripRow(s, id)
			if !found {
				t.Fatal("missing setting")
			}
			var target any = true
			if id == "default_editor" {
				target = string(editorCustom)
			}
			commit, err := preparePreference(s, row, target, ctx)
			if err != nil {
				t.Fatal(err)
			}
			if commit() || s.bg.set || s.autoLog.Enabled || s.defaultEditor == editorCustom {
				t.Fatal("cancelled picker changed the setting")
			}
		})
	}
}

// TestAISettingsDefaultEditorZedDoesNotChooseCustom checks that choosing Zed is
// not treated as the custom executable, even when no custom path is saved.
func TestAISettingsDefaultEditorZedDoesNotChooseCustom(t *testing.T) {
	options := roundTripOptions(t)
	pickers := 0
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) {
		pickers++
		return nil, app.ErrCanceled
	}
	s := newTestState(t, options)
	row, found := roundTripRow(s, "default_editor")
	if !found {
		t.Fatal("missing default_editor")
	}
	commit, err := preparePreference(s, row, string(editorZed), t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !commit() {
		t.Fatal("setting default_editor to zed failed")
	}
	if pickers != 0 {
		t.Fatalf("zed opened the custom editor picker %d times", pickers)
	}
	if s.defaultEditor != editorZed || !s.defaultEditorOpensFiles {
		t.Fatalf("editor = %q opens=%v, want zed", s.defaultEditor, s.defaultEditorOpensFiles)
	}
}

// TestAISettingsSaveFailure preserves paths and pending pastes on a refused save.
func TestAISettingsSaveFailure(t *testing.T) {
	s := newTestState(t, roundTripOptions(t))
	s.sshAgent = agentChoice{kind: agentKindCustom, path: "custom-agent"}
	originalAgent := s.sshAgent
	originalScrollback := s.terminalScrollback
	terminal := &terminal{pasteQueue: terminalPasteQueue{active: true}}
	originalSessions := s.sessions
	s.sessions = append(s.sessions, Session{term: terminal})
	defer func() { s.sessions = originalSessions }()
	s.pauseSave++
	defer func() { s.pauseSave-- }()
	for _, tc := range []struct {
		id     string
		target any
	}{
		{"ssh_agent", aiChoiceKey(agentKindSystem)},
		{"terminal_scrollback", originalScrollback + terminalScrollbackStep},
		{"terminal_paste_confirm", false},
	} {
		row, found := roundTripRow(s, tc.id)
		if !found {
			t.Fatalf("missing setting %s", tc.id)
		}
		commit, err := preparePreference(s, row, settingWireValue(tc.target), t.Context())
		if err != nil || commit() {
			t.Fatalf("%s: expected save failure, got %v", tc.id, err)
		}
	}
	if s.sshAgent != originalAgent || s.terminalScrollback != originalScrollback || !terminal.pasteQueue.active {
		t.Fatal("failed save changed live resources")
	}
}

// TestAISettingsRefusedLiveEffects checks both the running process and the saved profile.
func TestAISettingsRefusedLiveEffects(t *testing.T) {
	for _, tc := range []struct {
		id     string
		target any
	}{
		{"connection_debug_log", true},
		{"x11_remote_access", aiChoiceKey(x11RemoteLocal)},
		{"x11_display", 3},
	} {
		t.Run(tc.id, func(t *testing.T) {
			s := newTestState(t, roundTripOptions(t))
			s.sshDebugLogProcess = new(atomic.Bool)
			s.setSSHDebugLog(false)
			s.x11RemoteMode, s.x11Display = x11RemoteOff, 1
			if tc.id == "x11_display" {
				s.x11RemoteMode = x11RemoteLocal
			}
			if !s.saveResult() {
				t.Fatal("save initial settings")
			}
			before := *s.lastSaved()
			s.options.ListenLocal = func(string, string) (net.Listener, error) {
				t.Error("attempted to start the X11 listener")
				return nil, errors.New("unexpected listen")
			}
			row, found := roundTripRow(s, tc.id)
			if !found {
				t.Fatal("missing setting")
			}
			commit, err := preparePreference(s, row, settingWireValue(tc.target), t.Context())
			if err != nil {
				t.Fatal(err)
			}
			s.pauseSave++
			ok := commit()
			s.pauseSave--
			if ok {
				t.Fatal("expected save failure")
			}
			if s.sshDebugLog.Load() || s.sshDebugLogEnabled() ||
				s.x11RemoteMode.String() != before.X11RemoteAccess || s.x11Display != before.X11Display {
				t.Error("refused save changed runtime settings")
			}
			saved, _, err := loadState(s.options.StatePath)
			if err != nil || saved.ConnectionDebugLog ||
				saved.X11RemoteAccess != before.X11RemoteAccess || saved.X11Display != before.X11Display {
				t.Fatalf("unexpected stored settings after refused save: %v", err)
			}
		})
	}
}

// TestAISettingsSaveFailureKeepsWorkers checks that failed saves leave live workers alone.
func TestAISettingsSaveFailureKeepsWorkers(t *testing.T) {
	s := newTestState(t, roundTripOptions(t))
	s.autoLog = autoLogSettings{Enabled: true, Directory: t.TempDir(), Days: 30}
	writer := &autoOutputWriter{ready: make(chan struct{}, 1), done: make(chan struct{})}
	close(writer.done)
	writer.days.Store(30)
	term := &terminal{outputLog: terminalOutputLog{auto: writer, active: true}}
	s.sessions = append(s.sessions, Session{term: term})
	s.sync.url = "https://example.invalid/sync"
	previous := errors.New("previous error")
	s.sync.err, s.sync.retries, s.sync.runText = previous, 2, "previous status"
	s.sync.timer = time.NewTimer(time.Hour)
	timer := s.sync.timer
	defer s.stopSyncTimer()
	s.pauseSave++
	defer func() { s.pauseSave-- }()
	if changeAutoLogContext(s, true, t.Context()) || !s.autoLog.Enabled || term.outputLog.auto != writer {
		t.Fatal("failed save stopped the active log")
	}
	row, found := roundTripRow(s, "auto_log_retention_days")
	if !found {
		t.Fatal("missing log retention setting")
	}
	commit, err := preparePreference(s, row, float64(7), t.Context())
	if err != nil || commit() || s.autoLog.Days != 30 || writer.days.Load() != 30 {
		t.Fatalf("failed save changed log retention: %v", err)
	}
	s.sessionLogsOff, s.sessionLogs.enabled = false, true
	row, found = roundTripRow(s, "session_logs")
	if !found {
		t.Fatal("missing session log setting")
	}
	commit, err = preparePreference(s, row, false, t.Context())
	if err != nil || commit() || s.sessionLogsOff || !s.sessionLogs.enabled {
		t.Fatalf("failed save changed session logs: %v", err)
	}
	row, found = roundTripRow(s, "sync_auto")
	if !found {
		t.Fatal("missing sync setting")
	}
	commit, err = preparePreference(s, row, false, t.Context())
	if err != nil || commit() || s.sync.manual || s.sync.timer != timer || s.sync.err != previous || s.sync.retries != 2 || s.sync.runText != "previous status" {
		t.Fatalf("failed save changed sync state: %v", err)
	}
}

// TestAISettingsTerminalOnlyHome checks that enabling the mode opens its home terminal.
func TestAISettingsTerminalOnlyHome(t *testing.T) {
	s := newTestState(t, roundTripOptions(t))
	s.activeSection = sectionHosts
	// Prepare the terminal without starting a shell in the test process.
	s.preparingInitialLocal = true
	defer func() { s.preparingInitialLocal = false }()
	row, found := roundTripRow(s, "terminal_only")
	if !found {
		t.Fatal("missing terminal-only setting")
	}
	commit, err := preparePreference(s, row, aiChoiceKey(true), t.Context())
	if err != nil || !commit() || !s.terminalOnly || len(s.sessions) != 1 || !s.sessions[0].isLocal() {
		t.Fatalf("terminal-only home was not opened: %v", err)
	}
}

// TestAISettingsPortal waits for the desktop decision and discards cancelled requests.
func TestAISettingsPortal(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		t.Run(fmt.Sprint(cancelled), func(t *testing.T) {
			options := roundTripOptions(t)
			var reply func(app.GlobalShortcutResult)
			var binding keymap.Chord
			options.GlobalShortcutPortal = &GlobalShortcutPortal{
				Request: func(_ app.GlobalShortcut, done func(app.GlobalShortcutResult)) error { reply = done; return nil },
				Binding: func() (keymap.Chord, bool) { return binding, true },
			}
			s := newTestState(t, options)
			row, found := roundTripRow(s, "shortcut_global_toggle")
			if !found {
				t.Fatal("missing global shortcut")
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			raw, err := json.Marshal(map[string]any{"id": row.id, "expected_current": row.current, "value": "Ctrl+Alt+Shift+F12"})
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan gate.Result, 1)
			go func() { done <- desktopSettings(s, nil, nil, true, false)(ctx, tools.NameSettingsSet, raw) }()
			pumpUntil(t, s, "approval", func() bool { return len(s.ai.approvals) > 0 || len(done) > 0 })
			if len(s.ai.approvals) != 1 {
				t.Fatalf("missing approval: %s", (<-done).Text)
			}
			s.aiAnswerApproval(true)
			pumpUntil(t, s, "portal request", func() bool { return reply != nil || len(done) > 0 })
			if reply == nil {
				t.Fatalf("portal was not requested: %s", (<-done).Text)
			}
			if cancelled {
				cancel()
			}
			binding, _ = parsePreferenceChord("Ctrl+Alt+Shift+F12")
			reply(app.GlobalShortcutResult{Status: app.GlobalShortcutBound})
			pumpUntil(t, s, "portal result", func() bool { return len(done) > 0 })
			result := <-done
			if result.IsError != cancelled || cancelled && s.globalToggleLabel() != row.current ||
				!cancelled && s.globalToggleLabel() != binding.Label() {
				t.Fatalf("unexpected portal result: %s, %s", result.Text, s.globalToggleLabel())
			}
		})
	}
}

// TestAISettingsPortalRejectsRemapping checks that only the approved chord can be saved.
func TestAISettingsPortalRejectsRemapping(t *testing.T) {
	for _, known := range []bool{false, true} {
		t.Run(fmt.Sprint(known), func(t *testing.T) {
			options := roundTripOptions(t)
			var reply func(app.GlobalShortcutResult)
			var requests []app.GlobalShortcut
			var binding keymap.Chord
			options.GlobalShortcutPortal = &GlobalShortcutPortal{
				Request: func(key app.GlobalShortcut, done func(app.GlobalShortcutResult)) error {
					requests = append(requests, key)
					reply = done
					return nil
				},
				Binding: func() (keymap.Chord, bool) { return binding, known },
			}
			s := newTestState(t, options)
			old := defaultGlobalToggleShortcut()
			s.setGlobalToggleChord(old)
			s.globalToggleApproved = true
			if !s.saveResult() {
				t.Fatal("save initial shortcut")
			}
			row, _ := roundTripRow(s, "shortcut_global_toggle")
			raw, _ := json.Marshal(map[string]any{"id": row.id, "expected_current": row.current, "value": "Ctrl+Alt+Shift+F12"})
			done := make(chan gate.Result, 1)
			go func() { done <- desktopSettings(s, nil, nil, true, false)(t.Context(), tools.NameSettingsSet, raw) }()
			pumpUntil(t, s, "approval", func() bool { return len(s.ai.approvals) > 0 || len(done) > 0 })
			if len(s.ai.approvals) != 1 {
				t.Fatal("missing approval")
			}
			s.aiAnswerApproval(true)
			pumpUntil(t, s, "portal request", func() bool { return reply != nil || len(done) > 0 })
			if reply == nil {
				t.Fatal("missing portal request")
			}
			binding, _ = parsePreferenceChord("Ctrl+Alt+Shift+F11")
			reply(app.GlobalShortcutResult{Status: app.GlobalShortcutBound})
			previous, _ := chordToGlobalShortcut(old)
			if len(requests) != 2 || requests[1] != previous || s.globalToggleShortcut != old {
				t.Fatalf("remapped shortcut was accepted: %+v", requests)
			}
			binding = old
			reply(app.GlobalShortcutResult{Status: app.GlobalShortcutBound, Trigger: old.Label()})
			pumpUntil(t, s, "rejected edit", func() bool { return len(done) > 0 })
			if result := <-done; !result.IsError || s.globalToggleShortcut != old || !s.globalToggleApproved {
				t.Fatalf("unexpected remap result: %+v", result)
			}
		})
	}
}

// TestAISettingsShortcutClearFailure checks that a failed system unbind is reported.
func TestAISettingsShortcutClearFailure(t *testing.T) {
	s := newTestState(t, roundTripOptions(t))
	old := defaultGlobalToggleShortcut()
	s.setGlobalToggleChord(old)
	s.options.SetGlobalToggleShortcut = func(app.GlobalShortcut, bool) error { return errors.New("unbind refused") }
	row, _ := roundTripRow(s, "shortcut_global_toggle")
	commit, err := preparePreference(s, row, "—", t.Context())
	if err != nil || commit() || s.globalToggleShortcut != old {
		t.Fatalf("failed unbind was accepted: %v", err)
	}
}

// TestAISettingsPortalRestoreFailure reports a failed restoration of the old binding.
func TestAISettingsPortalRestoreFailure(t *testing.T) {
	for _, failure := range []string{"request", "failed", "remapped"} {
		t.Run(failure, func(t *testing.T) {
			options := roundTripOptions(t)
			var reply func(app.GlobalShortcutResult)
			var binding keymap.Chord
			requests, unbound := 0, 0
			options.GlobalShortcutPortal = &GlobalShortcutPortal{
				Request: func(_ app.GlobalShortcut, done func(app.GlobalShortcutResult)) error {
					requests++
					if requests == 2 && failure == "request" {
						return errors.New("restore request failed")
					}
					reply = done
					return nil
				},
				Binding: func() (keymap.Chord, bool) { return binding, true },
			}
			s := newTestState(t, options)
			s.options.SetGlobalToggleShortcut = func(_ app.GlobalShortcut, on bool) error {
				if !on {
					unbound++
				}
				return nil
			}
			old := defaultGlobalToggleShortcut()
			s.setGlobalToggleChord(old)
			s.globalToggleApproved = true
			if !s.saveResult() {
				t.Fatal("save initial shortcut")
			}
			requested, _ := parsePreferenceChord("Ctrl+Alt+Shift+F12")
			global, _ := chordToGlobalShortcut(requested)
			binding, _ = parsePreferenceChord("Ctrl+Alt+Shift+F11")
			completed := false
			err := bindGlobalToggleShortcutChecked(s, requested, global, toggleEdit, func() bool { return true }, func(ok bool) {
				completed = !ok
			})
			if err != nil || reply == nil {
				t.Fatalf("request failed: %v", err)
			}
			reply(app.GlobalShortcutResult{Status: app.GlobalShortcutBound})
			if requests != 2 || !completed {
				t.Fatal("restoration was not requested")
			}
			switch failure {
			case "failed":
				reply(app.GlobalShortcutResult{Status: app.GlobalShortcutFailed, Err: errors.New("restore failed")})
			case "remapped":
				reply(app.GlobalShortcutResult{Status: app.GlobalShortcutBound})
			}
			if s.globalToggleShortcut != old || !s.globalToggleApproved || s.globalToggleErr == nil || s.globalToggleError == "" || unbound != 1 {
				t.Fatalf("restore failure not reported: key=%v error=%v unbound=%d", s.globalToggleShortcut, s.globalToggleErr, unbound)
			}
		})
	}
}

// TestAISettingsPortalRejectsChangedWindow checks conflicts and closing the source window.
func TestAISettingsPortalRejectsChangedWindow(t *testing.T) {
	for _, closeWindow := range []bool{false, true} {
		t.Run(fmt.Sprint(closeWindow), func(t *testing.T) {
			options := roundTripOptions(t)
			options.Group = NewGroup()
			var reply func(app.GlobalShortcutResult)
			var requests []app.GlobalShortcut
			chord, _ := parsePreferenceChord("Ctrl+Alt+Shift+F12")
			options.GlobalShortcutPortal = &GlobalShortcutPortal{
				Request: func(key app.GlobalShortcut, done func(app.GlobalShortcutResult)) error {
					requests = append(requests, key)
					reply = done
					return nil
				},
				Binding: func() (keymap.Chord, bool) { return chord, true },
			}
			s := newTestState(t, options)
			other := newTestState(t, options)
			old := defaultGlobalToggleShortcut()
			s.setGlobalToggleChord(old)
			other.setGlobalToggleChord(old)
			s.globalToggleApproved, other.globalToggleApproved = true, true
			before := other.globalToggleLabel()
			row, found := roundTripRow(s, "shortcut_global_toggle")
			if !found {
				t.Fatal("missing global shortcut")
			}
			raw, err := json.Marshal(map[string]any{"id": row.id, "expected_current": row.current, "value": chord.Label()})
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan gate.Result, 1)
			go func() { done <- desktopSettings(s, nil, nil, true, false)(t.Context(), tools.NameSettingsSet, raw) }()
			pumpUntil(t, s, "approval", func() bool { return len(s.ai.approvals) > 0 || len(done) > 0 })
			if len(s.ai.approvals) != 1 {
				t.Fatalf("missing approval: %s", (<-done).Text)
			}
			s.aiAnswerApproval(true)
			pumpUntil(t, s, "portal request", func() bool { return reply != nil || len(done) > 0 })
			if reply == nil {
				t.Fatalf("missing portal request: %s", (<-done).Text)
			}
			if closeWindow {
				s.Close()
			} else if _, ok := s.shortcuts.bind(shortcutNewTab, chord); !ok {
				t.Fatal("could not create shortcut conflict")
			}
			reply(app.GlobalShortcutResult{Status: app.GlobalShortcutBound})
			oldGlobal, _ := chordToGlobalShortcut(old)
			if len(requests) != 2 || requests[1] != oldGlobal {
				t.Fatalf("previous shortcut was not requested for restoration: %+v", requests)
			}
			select {
			case result := <-done:
				if !result.IsError || other.globalToggleLabel() != before || !closeWindow && s.globalToggleLabel() != row.current {
					t.Fatalf("unconfirmed binding was accepted: %s", result.Text)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("portal request did not finish")
			}
		})
	}
}

// TestAISettingsMCPProtectsOwnConnection checks external restrictions and built-in edits.
func TestAISettingsMCPProtectsOwnConnection(t *testing.T) {
	options := roundTripOptions(t)
	db, err := store.Open(options.AIStorePath)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.SetSetting("ai.mcp.enabled", "on"); err == nil {
		err = db.SetSetting("ai.mcp.mode", "allow-all")
	}
	if closeErr := db.Close(); err != nil || closeErr != nil {
		t.Fatalf("prepare database: %v, %v", err, closeErr)
	}
	s := newTestState(t, options)
	s.reloadAISettings()
	hub := NewAIHub(options.AIStorePath)
	t.Cleanup(hub.Close)
	hub.Add(s, nil)
	if err := hub.Reconfigure(); err != nil {
		t.Fatal(err)
	}
	addr, token := hub.Address(), hub.token
	for _, tc := range []struct {
		id     string
		target any
	}{
		{"mcp_enabled", false},
		{"mcp_mode", aiChoiceKey(gate.ModeObserve)},
		{"mcp_port", 19876},
		{"mcp_approval_notify", true},
	} {
		row, found := roundTripRow(s, tc.id)
		if !found {
			t.Fatalf("missing %s", tc.id)
		}
		search := readAISettings(s, nil, tools.SettingsArgs{Query: tc.id}, true, nil, &s.ai.settings, true)
		if !strings.Contains(search.Text, `"writable":false`) || !strings.Contains(search.Text, externalMCPSettingsReason) {
			t.Fatalf("external search: %s", search.Text)
		}
		params, err := json.Marshal(map[string]any{"name": tools.NameSettingsSet, "arguments": map[string]any{"id": tc.id, "expected_current": row.current, "value": tc.target}})
		if err != nil {
			t.Fatal(err)
		}
		body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":%s}`, params)
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, addr, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		type response struct {
			data   []byte
			status int
			err    error
		}
		done := make(chan response, 1)
		go func() {
			resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
			if err != nil {
				done <- response{err: err}
				return
			}
			defer resp.Body.Close()
			data, err := io.ReadAll(resp.Body)
			done <- response{data, resp.StatusCode, err}
		}()
		pumpUntil(t, s, "external MCP rejection", func() bool { return len(done) > 0 || len(s.ai.approvals) > 0 })
		if len(s.ai.approvals) != 0 {
			t.Fatalf("%s requested approval", tc.id)
		}
		got := <-done
		if got.err != nil || got.status != http.StatusOK || !strings.Contains(string(got.data), `"isError":true`) || !strings.Contains(string(got.data), externalMCPSettingsReason) {
			t.Fatalf("MCP %s: %v, %s", tc.id, got.err, got.data)
		}
		if len(s.ai.approvals) != 0 || hub.Address() != addr {
			t.Fatalf("%s requested approval or changed the service", tc.id)
		}
	}
	for _, tc := range []struct {
		id     string
		target any
	}{
		{"mcp_port", 19876},
		{"mcp_mode", aiChoiceKey(gate.ModeObserve)},
		{"mcp_enabled", false},
	} {
		row, _ := roundTripRow(s, tc.id)
		result, approved := applyRoundTripSetting(t, s, row, tc.target, true)
		if !approved || result.IsError {
			t.Fatalf("built-in %s: %s", tc.id, result.Text)
		}
	}
}

// TestAISettingsConnectionTimeout checks the native timeout bounds.
func TestAISettingsConnectionTimeout(t *testing.T) {
	s := newTestState(t, roundTripOptions(t))
	row, ok := roundTripRow(s, "connection_timeout_seconds")
	if !ok || row.choices != nil {
		t.Fatal("connection timeout must accept a numeric range")
	}
	for _, value := range []int{0, 1, 17, 120, 121} {
		apply, err := preparePreference(s, row, float64(value), t.Context())
		if valid := validConnectionTimeoutSeconds(value); valid != (err == nil && apply != nil) {
			t.Errorf("timeout %d: valid %v, error %v", value, valid, err)
		}
	}
}
