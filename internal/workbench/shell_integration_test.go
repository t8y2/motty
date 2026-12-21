package workbench

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"motty/internal/i18n"
	"motty/internal/shellkind"
	"motty/internal/sshconn"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
)

type recordingIntegrationConn struct {
	*fakeConn
	mu                sync.Mutex
	probePath         string
	probeKind         shellkind.Kind
	probeErr          error
	userShell         string
	uploadCalls       []sshconn.IntegrationOptions
	ptyCalls          []sshconn.IntegrationOptions
	probeCalls        int
	uploadDone        chan struct{}
	ptyDone           chan struct{}
	subshellUploadHit chan sshconn.IntegrationOptions
}

func (c *recordingIntegrationConn) ProbeShellResult(context.Context) (string, shellkind.Kind, error) {
	c.mu.Lock()
	c.probeCalls++
	path, kind, err := c.probePath, c.probeKind, c.probeErr
	c.mu.Unlock()
	return path, kind, err
}

func (c *recordingIntegrationConn) ProbeUserShell(context.Context, string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.userShell
}

func (c *recordingIntegrationConn) UploadIntegration(_ context.Context, shellPath, token, directory string, opts sshconn.IntegrationOptions) (string, error) {
	c.mu.Lock()
	c.uploadCalls = append(c.uploadCalls, opts)
	uploadDone := c.uploadDone
	subHit := c.subshellUploadHit
	c.mu.Unlock()
	if uploadDone != nil {
		select {
		case uploadDone <- struct{}{}:
		default:
		}
	}
	if subHit != nil {
		select {
		case subHit <- opts:
		default:
		}
	}
	if shellPath == "" {
		return "", sshconn.ErrIntegrationUnsupported
	}
	return ": motty-" + token + "; printf '\\033]7777;motty-ready;" + token + "\\007'\n", nil
}

func (c *recordingIntegrationConn) PtyShellIntegration(token, directory string, opts sshconn.IntegrationOptions) (string, bool) {
	c.mu.Lock()
	c.ptyCalls = append(c.ptyCalls, opts)
	ptyDone := c.ptyDone
	c.mu.Unlock()
	if ptyDone != nil {
		select {
		case ptyDone <- struct{}{}:
		default:
		}
	}
	return sshconn.PtyDirectoryIntegration(token, directory, opts), true
}

func TestShellIntegrationEffectiveModeAndOptions(t *testing.T) {
	state := newTestState(t, testOptions(t))
	cases := []struct {
		global       shellIntegrationMode
		host         shellIntegrationMode
		wantMode     shellIntegrationMode
		wantPreserve bool
	}{
		{shellIntegrationStandard, shellIntegrationFollowGlobal, shellIntegrationStandard, false},
		{shellIntegrationPreserveHistory, shellIntegrationFollowGlobal, shellIntegrationPreserveHistory, true},
		{shellIntegrationOff, shellIntegrationFollowGlobal, shellIntegrationOff, false},
		{shellIntegrationStandard, shellIntegrationPreserveHistory, shellIntegrationPreserveHistory, true},
		{shellIntegrationStandard, shellIntegrationOff, shellIntegrationOff, false},
		{shellIntegrationPreserveHistory, shellIntegrationStandard, shellIntegrationStandard, false},
		{shellIntegrationPreserveHistory, shellIntegrationOff, shellIntegrationOff, false},
		{shellIntegrationOff, shellIntegrationStandard, shellIntegrationStandard, false},
		{shellIntegrationOff, shellIntegrationPreserveHistory, shellIntegrationPreserveHistory, true},
	}
	for _, tc := range cases {
		state.shellIntegration = tc.global
		host := Host{Protocol: protocolSSH, ShellIntegration: tc.host}
		if got := state.effectiveShellIntegration(host); got != tc.wantMode {
			t.Errorf("effectiveShellIntegration(global=%q, host=%q) = %q, want %q", tc.global, tc.host, got, tc.wantMode)
		}
		if got := state.shellIntegrationOptions(host).PreserveHistory; got != tc.wantPreserve {
			t.Errorf("PreserveHistory(global=%q, host=%q) = %v, want %v", tc.global, tc.host, got, tc.wantPreserve)
		}
	}
}

func TestShellIntegrationPersistenceAndLegacyMigration(t *testing.T) {
	t.Run("legacy global shell_integration_off migrates to off", func(t *testing.T) {
		state := newTestState(t, testOptions(t))
		saved := state.snapshot()
		saved.ShellIntegration = ""
		saved.ShellIntegrationOff = true
		state.restoreSettings(saved)
		if state.shellIntegration != shellIntegrationOff {
			t.Fatalf("migrated global shellIntegration = %q, want %q", state.shellIntegration, shellIntegrationOff)
		}
		next := state.snapshot()
		if next.ShellIntegration != "off" || next.ShellIntegrationOff {
			t.Fatalf("rewritten snapshot = (mode=%q, legacyOff=%v), want (\"off\", false)", next.ShellIntegration, next.ShellIntegrationOff)
		}
	})

	t.Run("legacy host no_shell_integration migrates to off", func(t *testing.T) {
		var host Host
		if !host.applyTransport(savedTransport{Protocol: "ssh", NoShellIntegration: true}) {
			t.Fatal("applyTransport rejected legacy no_shell_integration host")
		}
		if host.ShellIntegration != shellIntegrationOff {
			t.Fatalf("migrated host ShellIntegration = %q, want %q", host.ShellIntegration, shellIntegrationOff)
		}
	})

	t.Run("global and per-host modes round-trip through store", func(t *testing.T) {
		_, options := newWorld(t)
		state := newTestState(t, options)
		state.shellIntegration = shellIntegrationPreserveHistory
		if len(state.hosts) == 0 {
			t.Fatal("test world has no hosts")
		}
		for _, mode := range []shellIntegrationMode{
			shellIntegrationFollowGlobal,
			shellIntegrationStandard,
			shellIntegrationPreserveHistory,
			shellIntegrationOff,
		} {
			state.hosts[0].ShellIntegration = mode
			state.save()
			reloaded := newTestState(t, options)
			if reloaded.shellIntegration != shellIntegrationPreserveHistory {
				t.Fatalf("reloaded global shellIntegration = %q, want %q", reloaded.shellIntegration, shellIntegrationPreserveHistory)
			}
			if reloaded.hosts[0].ShellIntegration != mode {
				t.Fatalf("reloaded host ShellIntegration = %q, want %q", reloaded.hosts[0].ShellIntegration, mode)
			}
		}
	})

	t.Run("savedTransport JSON round-trip and sameSavedHost detection", func(t *testing.T) {
		hostA := Host{Protocol: protocolSSH, Address: "10.0.0.1", User: "ops", Port: 22, ShellIntegration: shellIntegrationPreserveHistory}
		transport := hostA.transport()
		if transport.ShellIntegration != "preserve_history" {
			t.Fatalf("transport.ShellIntegration = %q, want preserve_history", transport.ShellIntegration)
		}
		raw, err := json.Marshal(transport)
		if err != nil {
			t.Fatal(err)
		}
		var decoded savedTransport
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatal(err)
		}
		var restored Host
		if !restored.applyTransport(decoded) {
			t.Fatal("applyTransport failed on decoded transport")
		}
		if restored.ShellIntegration != shellIntegrationPreserveHistory {
			t.Fatalf("restored.ShellIntegration = %q, want %q", restored.ShellIntegration, shellIntegrationPreserveHistory)
		}
		left := savedHost{savedTransport: savedTransport{ShellIntegration: "preserve_history"}}
		right := savedHost{savedTransport: savedTransport{ShellIntegration: "off"}}
		if sameSavedHost(left, right) {
			t.Fatal("sameSavedHost ignored ShellIntegration difference")
		}
	})
}

func TestShellIntegrationSyncResetAndSearch(t *testing.T) {
	if !syncedSettings["shell_integration"] {
		t.Fatal("shell_integration must be listed in syncedSettings")
	}

	state := newTestState(t, testOptions(t))
	state.shellIntegration = shellIntegrationPreserveHistory
	state.restoreSettingsDefaults(settingsConnection, settingsTabNone)
	if state.shellIntegration != shellIntegrationStandard {
		t.Fatalf("restoreSettingsDefaults(settingsConnection) left shellIntegration = %q, want %q", state.shellIntegration, shellIntegrationStandard)
	}

	queries := []struct {
		lang  i18n.Language
		query string
	}{
		{i18n.English, "compliance"},
		{i18n.English, "history"},
		{i18n.Chinese, "合规"},
		{i18n.Chinese, "审计"},
		{i18n.TraditionalChinese, "合規"},
		{i18n.TraditionalChinese, "稽核"},
	}
	for _, tc := range queries {
		state.language = tc.lang
		state.applyLanguage()
		state.settings.search = text.Editor{}
		state.settings.search.Insert(tc.query)
		state.settings.built = false
		if !state.settingsSearching() {
			t.Fatalf("settingsSearching() returned false for query %q", tc.query)
		}
		wantLabel := state.messages.SettingsShellIntegration
		found := false
		for i := 0; i < state.settings.count; i++ {
			if state.settings.results[i].label == wantLabel {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("settings search (%v, %q) did not match %q", tc.lang, tc.query, wantLabel)
		}
	}
}

func TestShellIntegrationOffAndCompliancePropagateToAllPaths(t *testing.T) {
	t.Run("off mode disables IntegrateShell and sends no probes", func(t *testing.T) {
		state := newTestState(t, testOptions(t))
		state.shellIntegration = shellIntegrationOff
		conn := &recordingIntegrationConn{fakeConn: &fakeConn{}, probePath: "/bin/bash", probeKind: shellkind.POSIX}
		session := &Session{
			ID:   1,
			host: Host{Protocol: protocolSSH, Address: "10.0.0.2", User: "ops", Port: 22},
			conn: conn,
			term: newTerminal(80, 24),
		}
		state.openShell(session)
		if len(conn.configs) != 1 {
			t.Fatalf("OpenShell calls = %d, want 1", len(conn.configs))
		}
		if conn.configs[0].IntegrateShell {
			t.Fatal("openShell enabled IntegrateShell while shell integration is off")
		}
		if session.term.integrated {
			t.Fatal("term.integrated = true while shell integration is off")
		}
		if conn.probeCalls != 0 || len(conn.uploadCalls) != 0 || len(conn.ptyCalls) != 0 {
			t.Fatalf("off mode invoked prober: probes=%d uploads=%d pty=%d", conn.probeCalls, len(conn.uploadCalls), len(conn.ptyCalls))
		}
	})

	t.Run("upload path passes PreserveHistory in compliance mode", func(t *testing.T) {
		state := newTestState(t, testOptions(t))
		state.shellIntegration = shellIntegrationPreserveHistory
		uploadDone := make(chan struct{}, 1)
		conn := &recordingIntegrationConn{
			fakeConn:   &fakeConn{},
			probePath:  "/bin/bash",
			probeKind:  shellkind.POSIX,
			uploadDone: uploadDone,
		}
		term := newTerminal(80, 24)
		term.integrated = true
		term.folderToken = "tok2098"
		shell := kindShell{fakeShell: &fakeShell{done: make(chan struct{})}, kind: shellkind.POSIX}
		term.shell = shell
		session := &Session{
			ID:   1,
			host: Host{Protocol: protocolSSH, Address: "10.0.0.3", User: "ops", Port: 22},
			conn: conn,
			term: term,
		}
		state.startInjection(session, shell)
		select {
		case <-uploadDone:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for UploadIntegration")
		}
		conn.mu.Lock()
		calls := append([]sshconn.IntegrationOptions(nil), conn.uploadCalls...)
		conn.mu.Unlock()
		if len(calls) != 1 || !calls[0].PreserveHistory {
			t.Fatalf("UploadIntegration opts = %+v, want [{PreserveHistory:true}]", calls)
		}
	})

	t.Run("pty fallback path passes PreserveHistory in compliance mode", func(t *testing.T) {
		state := newTestState(t, testOptions(t))
		ptyDone := make(chan struct{}, 1)
		conn := &recordingIntegrationConn{
			fakeConn: &fakeConn{},
			probeErr: sshconn.ErrIntegrationUnavailable,
			ptyDone:  ptyDone,
		}
		term := newTerminal(80, 24)
		term.integrated = true
		term.folderToken = "tokpty2098"
		shell := kindShell{fakeShell: &fakeShell{done: make(chan struct{})}, kind: shellkind.Unknown}
		term.shell = shell
		session := &Session{
			ID: 1,
			host: Host{
				Protocol:         protocolSSH,
				Address:          "10.0.0.4",
				User:             "ops",
				Port:             22,
				ShellIntegration: shellIntegrationPreserveHistory,
			},
			conn: conn,
			term: term,
		}
		state.startInjection(session, shell)
		select {
		case <-ptyDone:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for PtyShellIntegration fallback")
		}
		conn.mu.Lock()
		calls := append([]sshconn.IntegrationOptions(nil), conn.ptyCalls...)
		conn.mu.Unlock()
		if len(calls) != 1 || !calls[0].PreserveHistory {
			t.Fatalf("PtyShellIntegration opts = %+v, want [{PreserveHistory:true}]", calls)
		}
	})

	t.Run("subshell re-injection inherits PreserveHistory and respects off", func(t *testing.T) {
		state := newTestState(t, testOptions(t))
		state.shellIntegration = shellIntegrationPreserveHistory
		subHit := make(chan sshconn.IntegrationOptions, 1)
		conn := &recordingIntegrationConn{
			fakeConn:          &fakeConn{},
			userShell:         "/bin/bash",
			subshellUploadHit: subHit,
		}
		term := newTerminal(80, 24)
		term.integrated = true
		term.folderToken = "toksub2098"
		term.shell = &fakeShell{done: make(chan struct{})}
		session := &Session{
			ID:   1,
			host: Host{Protocol: protocolSSH, Address: "10.0.0.5", User: "ops", Port: 22},
			conn: conn,
			term: term,
		}
		state.startSubshellInjection(session, subshellInjection{targetUser: "root"})
		select {
		case got := <-subHit:
			if !got.PreserveHistory {
				t.Fatalf("subshell UploadIntegration PreserveHistory = false, want true")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for subshell UploadIntegration")
		}

		// When per-host override is off, armSubshellInjection does not arm a
		// pending wait and startSubshellInjection does not run at all.
		session.host.ShellIntegration = shellIntegrationOff
		state.armSubshellInjection(session, interactiveShellSwitch{targetUser: "root"}, "sudo -i", "$ ")
		if session.term.injection.subshell.pending {
			t.Fatal("armSubshellInjection armed a pending subshell under host off override")
		}
		conn.mu.Lock()
		before := len(conn.uploadCalls)
		conn.mu.Unlock()
		state.startSubshellInjection(session, subshellInjection{targetUser: "root"})
		time.Sleep(30 * time.Millisecond)
		conn.mu.Lock()
		after := len(conn.uploadCalls)
		conn.mu.Unlock()
		if after != before {
			t.Fatalf("subshell UploadIntegration ran under host off override: calls %d -> %d", before, after)
		}
	})
}

func TestShellIntegrationUnknownModeFailSafe(t *testing.T) {
	if got := parseGlobalShellIntegration("", false); got != shellIntegrationStandard {
		t.Fatalf("parseGlobalShellIntegration(\"\", false) = %q, want %q", got, shellIntegrationStandard)
	}
	if got := parseGlobalShellIntegration("future_strict_audit", false); got != shellIntegrationPreserveHistory {
		t.Fatalf("parseGlobalShellIntegration(unknown) = %q, want fail-safe %q", got, shellIntegrationPreserveHistory)
	}
	if got := parseHostShellIntegration("", false); got != shellIntegrationFollowGlobal {
		t.Fatalf("parseHostShellIntegration(\"\", false) = %q, want %q", got, shellIntegrationFollowGlobal)
	}
	if got := parseHostShellIntegration("future_strict_audit", false); got != shellIntegrationPreserveHistory {
		t.Fatalf("parseHostShellIntegration(unknown) = %q, want fail-safe %q", got, shellIntegrationPreserveHistory)
	}
}

func TestHostFormShellIntegrationChoiceLayoutAndSave(t *testing.T) {
	state := newTestState(t, testOptions(t))
	if len(state.hosts) == 0 {
		t.Fatal("expected test host")
	}
	host := state.hosts[0]
	host.ShellIntegration = shellIntegrationPreserveHistory
	state.hosts[0] = host
	state.openEditHostID(host.ID)
	if !state.editor.advancedOpen {
		t.Fatal("editing a host with ShellIntegration override did not auto-open Advanced section")
	}
	if state.editor.shellIntegration != shellIntegrationPreserveHistory {
		t.Fatalf("editor.shellIntegration = %q, want %q", state.editor.shellIntegration, shellIntegrationPreserveHistory)
	}
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 3000})
	if !state.editor.form.algoBody.shellIntegration.Valid() {
		t.Fatal("host form did not lay out shellIntegration choice box")
	}
	if state.editor.form.choiceIDs.shellIntegration.IsZero() {
		t.Fatal("host form did not register shellIntegration choice in tab ring")
	}
	if state.editor.form.pageScroll != nil && state.editor.form.maxOffset > 0 {
		t.Fatalf("expanded SSH host form clipped at tall viewport: maxOffset = %v", state.editor.form.maxOffset)
	}
	// Switch to off, save, and verify persistence on the host record.
	state.editor.shellIntegration = shellIntegrationOff
	state.submitHostDialog()
	if state.hosts[0].ShellIntegration != shellIntegrationOff {
		t.Fatalf("saved host.ShellIntegration = %q, want %q", state.hosts[0].ShellIntegration, shellIntegrationOff)
	}

	// Opening Add Host after editing a host with an override must reset
	// editor.shellIntegration back to Follow global (hostEditor.reset).
	state.openHostDialog()
	if state.editor.shellIntegration != shellIntegrationFollowGlobal {
		t.Fatalf("openHostDialog() left stale editor.shellIntegration = %q, want %q", state.editor.shellIntegration, shellIntegrationFollowGlobal)
	}
	if state.editor.advancedOpen {
		t.Fatal("openHostDialog() left advancedOpen = true after reset")
	}
}
