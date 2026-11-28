package workbench

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/internal/ai/gate"
	"motty/internal/i18n"
	layoutcore "motty/internal/workspace"
)

func TestTerminalSidebarMigrationAndExplicitOff(t *testing.T) {
	for _, tt := range []struct {
		name string
		raw  string
		want terminalSidebarSet
	}{
		{
			name: "legacy-sftp-true",
			raw:  `{"sftp_panel_auto_open":true}`,
			want: terminalSidebarSet(0).set(terminalSidebarSFTP, true),
		},
		{
			name: "explicit-empty-overrides-legacy",
			raw:  `{"terminal_sidebars":[],"sftp_panel_auto_open":true}`,
			want: 0,
		},
		{
			name: "explicit-off-overrides-legacy",
			raw:  `{"terminal_sidebars":["off","sftp"],"sftp_panel_auto_open":true}`,
			want: 0,
		},
		{
			name: "deduplicates-and-ignores-unknown",
			raw:  `{"terminal_sidebars":["notes","notes","bad","ai","sftp"]}`,
			want: terminalSidebarSet(0).set(terminalSidebarAI, true).set(terminalSidebarNotes, true).set(terminalSidebarSFTP, true),
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var saved savedState
			if err := json.Unmarshal([]byte(tt.raw), &saved); err != nil {
				t.Fatal(err)
			}
			got := restoreTerminalSidebars(saved.TerminalSidebars, saved.SFTPPanelAutoOpen)
			if got != tt.want {
				t.Fatalf("%s: got %v, want %v", tt.raw, got, tt.want)
			}
			saved.TerminalSidebars = got.saved()
			saved.SFTPPanelAutoOpen = false
			bytes, err := json.Marshal(saved)
			if err != nil {
				t.Fatal(err)
			}
			var round savedState
			if err := json.Unmarshal(bytes, &round); err != nil {
				t.Fatal(err)
			}
			if round.TerminalSidebars == nil || round.SFTPPanelAutoOpen {
				t.Fatalf("round-trip did not keep single source of truth: %+v", round)
			}
			if again := restoreTerminalSidebars(round.TerminalSidebars, true); again != tt.want {
				t.Fatalf("explicit value failed to override legacy field after round-trip: %v", again)
			}
		})
	}
}

func TestTerminalSidebarSettingsDialogAndSearch(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsFiles)
	var filesCanvas gfx.Canvas
	state.Paint(&filesCanvas, gfx.Size{Width: 1500, Height: 1200})
	if _, ok := hitByID(&filesCanvas, tree.ID(sftpHits, "settings-panel-auto-open")); ok {
		t.Fatal("legacy auto-open switch remains visible")
	}

	state.selectSettingsCategory(settingsTerminal)
	for _, language := range []i18n.Language{i18n.English, i18n.Chinese, i18n.TraditionalChinese} {
		state.setLanguage(language)
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1500, Height: 1200})
		customize, ok := hitByID(&canvas, hitTerminalSidebarsOpen)
		if !ok || customize.Label != state.messages.Toolbars.Customize {
			t.Fatalf("missing terminal sidebars customize button: %+v, %v", customize, ok)
		}
		if state.terminalSidebarsSummary() != state.messages.SettingsTerminalSidebarsOff {
			t.Fatalf("summary = %q, want %q", state.terminalSidebarsSummary(), state.messages.SettingsTerminalSidebarsOff)
		}

		state.Click(hitTerminalSidebarsOpen)
		if state.modal != modalTerminalSidebarSettings {
			t.Fatal("customize button did not open terminal sidebar settings dialog")
		}
		clickPageLabel(t, state, gfx.RoleSwitch, state.messages.SettingsTerminalSidebarChoices[terminalSidebarNotes])
		clickPageLabel(t, state, gfx.RoleSwitch, state.messages.SettingsTerminalSidebarChoices[terminalSidebarSFTP])
		wantSummary := state.messages.SettingsTerminalSidebarChoices[terminalSidebarNotes] + state.messages.SettingsStartupJoiner + state.messages.SettingsTerminalSidebarChoices[terminalSidebarSFTP]
		if state.terminalSidebarsSummary() != wantSummary {
			t.Fatalf("summary = %q, want %q", state.terminalSidebarsSummary(), wantSummary)
		}

		state.Click(hitTerminalSidebarsClearAll)
		if state.terminalSidebars != 0 {
			t.Fatalf("turn all off left sidebars enabled: %v", state.terminalSidebars)
		}
		state.Click(hitTerminalSidebarsClose)
		if state.modal != modalNone {
			t.Fatal("close button did not dismiss dialog")
		}

		state.Click(hitTerminalSidebarsOpen)
		clickPageLabel(t, state, gfx.RoleSwitch, state.messages.SettingsTerminalSidebarChoices[terminalSidebarMonitor])
		state.Click(hitTerminalSidebarsDismiss)
		if state.modal != modalNone || !state.terminalSidebars.has(terminalSidebarMonitor) {
			t.Fatalf("dismiss failed to keep change or close modal: modal=%v set=%v", state.modal, state.terminalSidebars)
		}
		state.Click(hitTerminalSidebarsOpen)
		state.Click(hitTerminalSidebarsClearAll)
		state.Click(hitTerminalSidebarsClose)
	}

	// Verify persistence across restarts and search discovery.
	state.Click(hitTerminalSidebarsOpen)
	clickPageLabel(t, state, gfx.RoleSwitch, state.messages.SettingsTerminalSidebarChoices[terminalSidebarNotes])
	clickPageLabel(t, state, gfx.RoleSwitch, state.messages.SettingsTerminalSidebarChoices[terminalSidebarSFTP])
	state.Click(hitTerminalSidebarsClose)

	restored := newTestState(t, state.options)
	if !restored.terminalSidebars.has(terminalSidebarNotes) || !restored.terminalSidebars.has(terminalSidebarSFTP) {
		t.Fatalf("selections lost across restart: %v", restored.terminalSidebars)
	}

	for _, query := range []string{"SFTP", "monitor"} {
		app.TextEvent{Kind: app.TextCommandEvent, Command: app.TextSelectAll}.Apply(&state.settings.search)
		searchSettings(t, state, query)
		found := false
		for _, res := range state.settings.results[:state.settings.count] {
			if res.category == settingsTerminal && res.label == state.messages.SettingsTerminalSidebars {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("search for %q did not find %q", query, state.messages.SettingsTerminalSidebars)
		}
	}
}

func TestTerminalSidebarInitializationAndIsolation(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.viewport = gfx.Size{Width: 800, Height: 700}
	state.ai.open = true

	old := state.newHostSession(state.hosts[0])
	oldWorkspace, _, _ := state.deck.PaneForSession(layoutcore.SessionID(old.ID))

	state.terminalSidebars = terminalSidebarSet(0).
		set(terminalSidebarAI, true).
		set(terminalSidebarMonitor, true)
	fresh := state.newHostSession(state.hosts[1])
	freshWorkspace, _, _ := state.deck.PaneForSession(layoutcore.SessionID(fresh.ID))
	c, _ := state.deck.Context(freshWorkspace)
	if !c.MonitorOpen || state.aiPanelVisibleFor(freshWorkspace) {
		t.Fatal("narrow window must keep monitor and not open two drawers")
	}
	if !state.ai.open || !state.aiPanelVisibleFor(oldWorkspace) {
		t.Fatal("new defaults changed existing workspace or global AI visibility")
	}

	// Open a wide window tab with Notes + SFTP, then modify it and split: defaults
	// must not be reapplied to the existing workspace.
	state.ai.open = false
	state.viewport = gfx.Size{Width: 1600, Height: 900}
	state.terminalSidebars = terminalSidebarSet(0).
		set(terminalSidebarNotes, true).
		set(terminalSidebarSFTP, true)
	wideSession := state.newHostSession(state.hosts[0])
	wideWorkspace, _, _ := state.deck.PaneForSession(layoutcore.SessionID(wideSession.ID))
	wc, _ := state.deck.Context(wideWorkspace)
	if !wc.Open || wc.Kind != layoutcore.ContextSFTP || !state.notesPanelOpenFor(wideWorkspace) {
		t.Fatalf("wide workspace did not open Notes and SFTP: context=%+v notes=%v", wc, state.notesPanelOpenFor(wideWorkspace))
	}
	wc.Open = false
	_ = state.deck.SetContext(wideWorkspace, wc)
	state.noteSidebarFor(wideWorkspace).open = false
	state.terminalSidebars = terminalSidebarSet(0).
		set(terminalSidebarAI, true).
		set(terminalSidebarNotes, true).
		set(terminalSidebarMonitor, true).
		set(terminalSidebarSFTP, true)

	// Split the existing workspace with another session: initializeTerminalSidebars
	// must leave the workspace's existing presentation alone.
	paneID := state.deck.ActivePane(wideWorkspace)
	splitPane, err := state.deck.Split(wideWorkspace, paneID, layoutcore.Horizontal)
	if err != nil {
		t.Fatal(err)
	}
	if state.bindSessionToPane(wideWorkspace, splitPane, state.hosts[1], state.sessionAddress(state.hosts[1]), "split", nil, "", nil) == nil {
		t.Fatal("failed to bind split pane")
	}
	after, _ := state.deck.Context(wideWorkspace)
	if after.Open || after.MonitorOpen || state.notesPanelOpenFor(wideWorkspace) || state.aiPanelVisibleFor(wideWorkspace) {
		t.Fatalf("splitting reapplied startup defaults: context=%+v notes=%v ai=%v", after, state.notesPanelOpenFor(wideWorkspace), state.aiPanelVisibleFor(wideWorkspace))
	}
	if _, scoped := state.startupAIVisibility[wideWorkspace]; scoped {
		t.Fatal("splitting wrote startup AI visibility onto an existing workspace")
	}

	// Cold restore preserves restored Notes/Monitor state without re-applying defaults.
	state.save()
	restored := newTestState(t, state.options)
	restoredAfter, _ := restored.deck.Context(wideWorkspace)
	if restoredAfter.MonitorOpen || restored.notesPanelOpenFor(wideWorkspace) {
		t.Fatalf("cold restore reapplied Notes/Monitor defaults: context=%+v notes=%v", restoredAfter, restored.notesPanelOpenFor(wideWorkspace))
	}
}

func TestTerminalSidebarNonSSHTabsKeepSFTPUnboundAndGateUnsupportedPanels(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.viewport = gfx.Size{Width: 1600, Height: 900}
	state.terminalSidebars = terminalSidebarSet(0).
		set(terminalSidebarAI, true).
		set(terminalSidebarNotes, true).
		set(terminalSidebarMonitor, true).
		set(terminalSidebarSFTP, true)

	for _, tc := range []struct {
		name      string
		host      Host
		wantNotes bool
		wantAI    bool
	}{
		{
			name:      "telnet",
			host:      Host{ID: 901, Label: "telnet-box", Address: "127.0.0.1", Port: 23, Protocol: protocolTelnet},
			wantNotes: true,
			wantAI:    true,
		},
		{
			name:      "serial",
			host:      Host{ID: 902, Label: "serial-com1", Address: "COM1", Protocol: protocolSerial},
			wantNotes: true,
			wantAI:    true,
		},
		{
			name:      "mosh",
			host:      Host{ID: 903, Label: "mosh-box", Address: "127.0.0.1", User: "root", Port: 22, Protocol: protocolSSH, Terminal: terminalMosh},
			wantNotes: true,
			wantAI:    true,
		},
		{
			name:      "vnc",
			host:      Host{ID: 904, Label: "vnc-box", Address: "127.0.0.1", Port: 5900, Protocol: protocolVNC},
			wantNotes: false,
			wantAI:    false,
		},
		{
			name:      "rdp",
			host:      Host{ID: 905, Label: "rdp-box", Address: "127.0.0.1", Port: 3389, Protocol: protocolRDP},
			wantNotes: false,
			wantAI:    false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			session := state.newHostSession(tc.host)
			if session == nil {
				t.Fatalf("failed to open %s session", tc.name)
			}
			ws, _, ok := state.deck.PaneForSession(layoutcore.SessionID(session.ID))
			if !ok {
				t.Fatalf("missing workspace for %s", tc.name)
			}
			c, _ := state.deck.Context(ws)
			if c.Kind != layoutcore.ContextNone || c.Open {
				t.Fatalf("%s wrote ContextSFTP/Open instead of keeping ContextNone: %+v", tc.name, c)
			}
			if c.MonitorOpen {
				t.Fatalf("%s opened unsupported Monitor panel: %+v", tc.name, c)
			}
			if state.notesPanelOpenFor(ws) != tc.wantNotes {
				t.Fatalf("%s notes = %v, want %v", tc.name, state.notesPanelOpenFor(ws), tc.wantNotes)
			}
			if state.aiPanelVisibleFor(ws) != tc.wantAI {
				t.Fatalf("%s AI = %v, want %v", tc.name, state.aiPanelVisibleFor(ws), tc.wantAI)
			}
		})
	}

	// An empty workspace that keeps ContextNone must still allow initializeSFTPPanel
	// to initialize ContextSFTP once a file-capable session is bound later.
	emptyWS, emptyPane, err := state.deck.Create("empty")
	if err != nil {
		t.Fatal(err)
	}
	state.initializeSFTPPanel(emptyWS, false)
	state.initializeTerminalSidebars(emptyWS)
	if c, _ := state.deck.Context(emptyWS); c.Kind != layoutcore.ContextNone {
		t.Fatalf("empty workspace did not stay ContextNone: %+v", c)
	}
	sshSession := state.bindSessionToPane(emptyWS, emptyPane, state.hosts[0], state.sessionAddress(state.hosts[0]), state.hosts[0].Label, nil, "", nil)
	if sshSession == nil {
		t.Fatal("failed to bind SSH session into empty workspace")
	}
	if c, _ := state.deck.Context(emptyWS); c.Kind != layoutcore.ContextSFTP || !c.Open {
		t.Fatalf("late SSH binding did not initialize ContextSFTP: %+v", c)
	}

	// A local terminal supports both SFTP and Monitor.
	local := state.openLocalTerminal()
	localWS, _, _ := state.deck.PaneForSession(layoutcore.SessionID(local.ID))
	lc, _ := state.deck.Context(localWS)
	if lc.Kind != layoutcore.ContextSFTP || !lc.Open || !lc.MonitorOpen {
		t.Fatalf("local terminal missing expected SFTP/Monitor defaults: %+v", lc)
	}
}

func TestTerminalSidebarAIVisibilityDefaultsAndManualIsolation(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.viewport = gfx.Size{Width: 1600, Height: 900}
	state.terminalSidebars = terminalSidebarSet(0).set(terminalSidebarAI, true)

	s1 := state.newHostSession(state.hosts[0])
	s2 := state.newHostSession(state.hosts[1])
	ws1, _, _ := state.deck.PaneForSession(layoutcore.SessionID(s1.ID))
	ws2, _, _ := state.deck.PaneForSession(layoutcore.SessionID(s2.ID))

	state.activeSection = sectionHosts
	if state.aiPanelVisible() || state.ai.open {
		t.Fatal("startup AI visibility on terminal tabs leaked into Hosts page")
	}

	state.activeSection = sectionTerminal
	state.activateWorkspace(ws1)
	if !state.aiPanelVisible() {
		t.Fatal("first terminal did not open AI from startup default")
	}
	state.setAIPanelOpen(false)
	if state.aiPanelVisibleFor(ws1) || !state.aiPanelVisibleFor(ws2) {
		t.Fatalf("toggling AI on tab 1 affected tab 2: ws1=%v ws2=%v", state.aiPanelVisibleFor(ws1), state.aiPanelVisibleFor(ws2))
	}

	// Switching to a tab without startup AI and opening approval opens the scoped panel cleanly.
	state.terminalSidebars = 0
	s3 := state.newHostSession(state.hosts[0])
	ws3, _, _ := state.deck.PaneForSession(layoutcore.SessionID(s3.ID))
	state.activateWorkspace(ws3)
	if state.aiPanelVisible() {
		t.Fatal("new tab opened AI after startup AI was turned off")
	}
	state.activateWorkspace(ws1)
	if state.aiPanelVisible() {
		t.Fatal("tab 1 lost its manual closed state")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		approved, _, err := state.aiApprover(ctx, gate.Request{Summary: "ls"})
		if err == nil && !approved {
			err = fmt.Errorf("approval was not accepted")
		}
		done <- err
	}()
	pumpWindow(t, state, func() bool { return len(state.ai.approvals) == 1 })
	if !state.aiPanelVisible() || state.ai.open {
		t.Fatal("approval must open scoped terminal AI without flipping global visibility")
	}
	state.Click(hitAIApprove)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("approver did not receive approval response")
	}
}

func TestTerminalSidebarBackgroundReservesAndPanelWidths(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.viewport = gfx.Size{Width: 1600, Height: 900}
	state.terminalSidebars = terminalSidebarSet(0).set(terminalSidebarAI, true)
	aSession := state.newHostSession(state.hosts[0])
	a, _, _ := state.deck.PaneForSession(layoutcore.SessionID(aSession.ID))

	state.terminalSidebars = terminalSidebarSet(0).set(terminalSidebarMonitor, true)
	bSession := state.newHostSession(state.hosts[1])
	b, _, _ := state.deck.PaneForSession(layoutcore.SessionID(bSession.ID))

	medium := gfx.Size{Width: 1000, Height: 700}
	if state.monitorAndAICanCoexist(b, medium) {
		t.Fatal("fixture must not fit both panels")
	}
	aiReserve := state.aiReserve(a, state.viewport)
	monitorReserve := state.independentMonitorReserve(b, medium)
	if aiReserve <= 0 || monitorReserve <= 0 {
		t.Fatalf("missing initial reserves: AI=%v monitor=%v", aiReserve, monitorReserve)
	}
	for _, active := range []layoutcore.WorkspaceID{a, b} {
		state.activateWorkspace(active)
		for _, section := range []uint8{sectionTerminal, sectionHosts} {
			state.activeSection = section
			if got := state.aiReserve(a, state.viewport); got != aiReserve {
				t.Fatalf("AI reserve depends on active page: %v, want %v", got, aiReserve)
			}
			if state.aiReserve(b, state.viewport) != 0 || state.aiReserve(0, state.viewport) != 0 {
				t.Fatal("closed workspace or section inherited active terminal AI reserve")
			}
			if got := state.independentMonitorReserve(b, medium); got != monitorReserve {
				t.Fatalf("monitor reserve depends on active page: %v, want %v", got, monitorReserve)
			}
		}
	}
}

func TestTerminalSidebarHiddenNavigationDoesNotHidePanels(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.viewport = gfx.Size{Width: 1600, Height: 900}
	state.hiddenNav = state.hiddenNav.set(navPageNotes, true).set(navPageMonitor, true)
	state.terminalSidebars = terminalSidebarSet(0).
		set(terminalSidebarNotes, true).
		set(terminalSidebarMonitor, true)
	session := state.newHostSession(state.hosts[0])
	id, _, _ := state.deck.PaneForSession(layoutcore.SessionID(session.ID))
	state.activateWorkspace(id)
	state.activeSection = sectionTerminal
	if !state.noteSidebarVisible() || !state.notesPanelOpenFor(id) || !state.monitorShown(id) {
		t.Fatal("hidden navigation suppressed terminal startup panels")
	}
	if state.independentMonitorReserve(id, gfx.Size{Width: 1600, Height: 900}) <= 0 {
		t.Fatal("hidden Monitor navigation suppressed terminal monitor layout")
	}
}
