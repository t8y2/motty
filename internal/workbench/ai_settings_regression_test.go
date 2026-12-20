package workbench

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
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
				target = s.editorChoiceName(editorCustom)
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
		{"ssh_agent", s.settingsAgentKindLabel(agentKindSystem)},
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

// TestAISettingsSaveFailureKeepsWorkers checks that failed saves leave live workers alone.
func TestAISettingsSaveFailureKeepsWorkers(t *testing.T) {
	s := newTestState(t, roundTripOptions(t))
	s.autoLog = autoLogSettings{Enabled: true, Directory: t.TempDir(), Days: 30}
	writer := &autoOutputWriter{ready: make(chan struct{}, 1), done: make(chan struct{})}
	close(writer.done)
	term := &terminal{outputLog: terminalOutputLog{auto: writer, active: true}}
	s.sessions = append(s.sessions, Session{term: term})
	s.sync.url = "https://example.invalid/sync"
	s.sync.err, s.sync.retries, s.sync.runText = "previous error", 2, "previous status"
	s.sync.timer = time.NewTimer(time.Hour)
	timer := s.sync.timer
	defer s.stopSyncTimer()
	s.pauseSave++
	defer func() { s.pauseSave-- }()
	if changeAutoLogContext(s, true, t.Context()) || !s.autoLog.Enabled || term.outputLog.auto != writer {
		t.Fatal("failed save stopped the active log")
	}
	row, found := roundTripRow(s, "sync_auto")
	if !found {
		t.Fatal("missing sync setting")
	}
	commit, err := preparePreference(s, row, false, t.Context())
	if err != nil || commit() || s.sync.manual || s.sync.timer != timer || s.sync.err != "previous error" || s.sync.retries != 2 || s.sync.runText != "previous status" {
		t.Fatalf("failed save changed sync state: %v", err)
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
		{"mcp_mode", s.aiMCPModeLabel(gate.ModeObserve)},
		{"mcp_port", 19876},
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
		{"mcp_mode", s.aiMCPModeLabel(gate.ModeObserve)},
		{"mcp_enabled", false},
	} {
		row, _ := roundTripRow(s, tc.id)
		result, approved := applyRoundTripSetting(t, s, row, tc.target, true)
		if !approved || result.IsError {
			t.Fatalf("built-in %s: %s", tc.id, result.Text)
		}
	}
}
