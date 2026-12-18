package workbench

import (
	"slices"
	"strings"
	"testing"

	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
)

func TestClosingSplitRestoresPopulatedTerminal(t *testing.T) {
	for _, test := range []struct {
		name  string
		axis  layoutcore.Axis
		empty bool
	}{
		{"right session", layoutcore.Horizontal, false},
		{"down session", layoutcore.Vertical, false},
		{"right empty", layoutcore.Horizontal, true},
		{"down empty", layoutcore.Vertical, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			openHost(state)
			state.cellWidth, state.cellHeight = 8, 16
			size := gfx.Size{Width: 1200, Height: 800}
			state.Resize(size)
			originalID := state.sessions[0].ID
			terminal := state.sessions[0].term
			shell := &fakeShell{done: make(chan struct{})}
			terminal.shell, terminal.live = shell, true
			state.fitTerminal(&state.sessions[0])
			terminal.screen.Write([]byte(strings.Repeat("0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz--RIGHT-EDGE-END\r\n", 80) + "prompt> "))
			before := string(terminal.screen.AppendRetainedText(nil))
			cols, rows := terminal.screen.Size()
			if test.empty {
				if !state.splitActivePane(test.axis) {
					t.Fatal("split did not open")
				}
			} else if test.axis == layoutcore.Horizontal {
				state.Click(hitPaneSplitHorizontal)
			} else {
				state.Click(hitPaneSplitVertical)
			}
			if len(state.Panes(nil)) != 2 {
				t.Fatal("split did not produce two panes")
			}
			state.Click(hitPaneClose)
			if len(state.Panes(nil)) != 1 || state.activeSessionID != originalID {
				t.Fatal("closing the new pane did not restore the original session")
			}
			if c, r := terminal.screen.Size(); c != cols || r != rows {
				t.Fatalf("terminal stayed at %dx%d, want %dx%d", c, r, cols, rows)
			}
			lastResize := shell.lastResize()
			if lastResize != [2]int{cols, rows} {
				t.Fatalf("shell stayed at %v, want %dx%d", lastResize, cols, rows)
			}
			if after := string(terminal.screen.AppendRetainedText(nil)); after != before {
				t.Fatal("split/close permanently changed existing output")
			}
			var canvas gfx.Canvas
			state.Paint(&canvas, size)
			hit, ok := hitByID(&canvas, terminalTestHitByID(state, originalID))
			rails := state.toolbarDockSideReserveFor(true, true) + state.toolbarDockSideReserveFor(false, true)
			if !ok || hit.Bounds.Width != 1200-rails {
				t.Fatalf("restored terminal hit = %+v", hit)
			}
		})
	}
}

func TestManagementUsesSidebarAndTerminalUsesFullWorkspace(t *testing.T) {
	state := newTestState(t, testOptions(t))
	size := gfx.Size{Width: 1200, Height: 800}
	var management gfx.Canvas
	state.Paint(&management, size)
	hosts, ok := hitByID(&management, hitHosts)
	if !ok || hosts.Bounds.Width < 150 || !hosts.Selected {
		t.Fatalf("management hosts item = %+v", hosts)
	}

	openHost(state)
	state.sessions[0].term.live = true
	var terminal gfx.Canvas
	state.Paint(&terminal, size)
	for _, id := range []gfx.ID{hitHosts, hitKeychain, hitProxies, hitPortForwarding, hitKnownHosts, hitSettings} {
		if hit, ok := hitByID(&terminal, id); ok {
			t.Fatalf("terminal painted management navigation %d: %+v", id, hit)
		}
	}

	left, right := state.toolbarDockSideReserveFor(true, true), state.toolbarDockSideReserveFor(false, true)
	if right != terminalToolRailExtent {
		t.Fatalf("right rail = %v, want %v", right, terminalToolRailExtent)
	}
	if bounds := state.workspacePixelBounds(size); bounds.X != left || bounds.Width != size.Width-left-right {
		t.Fatalf("terminal workspace = %+v, want the room between the rails", bounds)
	}
	terminalHit, ok := hitByID(&terminal, terminalTestHit(state, &state.sessions[0]))
	if !ok || terminalHit.Bounds.X != left || terminalHit.Bounds.Width != size.Width-left-right {
		t.Fatalf("single terminal does not use full workspace: %+v", terminalHit)
	}
}

func TestSplitPanesShareOneWorkspaceToolbar(t *testing.T) {
	state := newTestState(t, testOptions(t))
	openHost(state)
	openHostInSplit(t, state, 2, layoutcore.Horizontal)
	for index := range state.sessions {
		state.sessions[index].term.live = true
	}
	size := gfx.Size{Width: 1200, Height: 800}
	state.Resize(size)

	assertToolbarOwnership := func() {
		t.Helper()
		var canvas gfx.Canvas
		state.Paint(&canvas, size)
		frame := state.workspacePixelBounds(size)
		if _, ok := hitByID(&canvas, hitSFTPOpen); !ok {
			t.Fatal("shared toolbar Files control is missing")
		}
		for _, pane := range state.Panes(nil) {
			session, ok := state.sessionByIDPointer(pane.SessionID)
			if !ok {
				t.Fatalf("pane %d has no session", pane.ID)
			}
			_, hasFiles := hitByID(&canvas, tree.MountID(paneMount(session), hitSFTPOpen))
			_, hasClose := hitByID(&canvas, tree.MountID(paneMount(session), hitPaneClose))
			if hasFiles || hasClose {
				t.Fatalf("pane %d active=%v Files=%v Close=%v", pane.ID, pane.Active, hasFiles, hasClose)
			}
			bounds := pixelBounds(frame, pane.Bounds)
			geometry := state.layoutForSession(session.ID)
			wantY, wantWidth := bounds.Y+infoBarHeight, bounds.Width
			if geometry.area.Y != wantY || geometry.area.Width != wantWidth || geometry.area.X != bounds.X {
				t.Fatalf("pane %d active=%v terminal area=%+v, want x=%v y=%v width=%v", pane.ID, pane.Active, geometry.area, bounds.X, wantY, wantWidth)
			}
			cols, rows := session.term.screen.Size()
			if cols != geometry.cols || rows != geometry.rows {
				t.Fatalf("pane %d screen=%dx%d geometry=%dx%d", pane.ID, cols, rows, geometry.cols, geometry.rows)
			}
		}
	}

	assertToolbarOwnership()
	first := state.sessions[0].ID
	if !state.ActivatePane(first) {
		t.Fatal("activate first pane")
	}
	assertToolbarOwnership()
}

func TestSharedToolbarCloseButtonClosesActivePane(t *testing.T) {
	state := newTestState(t, testOptions(t))
	openHost(state)
	openHostInSplit(t, state, 2, layoutcore.Horizontal)
	closedSession := state.activeSessionID
	size := gfx.Size{Width: 1200, Height: 800}
	driver, err := app.NewDriver(app.Config{
		Title: "pane close", Width: int(size.Width), Height: int(size.Height), Tree: Tree(),
		Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key, OnShortcut: state.Shortcut, OnResize: state.Resize,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(driver.Close)

	var closeHit gfx.Hit
	for _, hit := range driver.Snapshot().Hits {
		if hit.ID == hitPaneClose {
			closeHit = hit
			break
		}
	}
	if closeHit.ID.IsZero() {
		t.Fatal("shared toolbar close hit is missing")
	}
	if err := driver.Click(closeHit.Bounds.X+closeHit.Bounds.Width/2, closeHit.Bounds.Y+closeHit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if _, present := state.sessionByIDPointer(closedSession); present || len(state.sessions) != 1 || len(state.Panes(nil)) != 1 {
		t.Fatalf("toolbar close left sessions=%d panes=%+v closed=%d present=%v", len(state.sessions), state.Panes(nil), closedSession, present)
	}
}

func TestWorkspacePanesPaintDistinctInteractiveViews(t *testing.T) {
	state := threeVisiblePaneState(t)
	size := gfx.Size{Width: 1200, Height: 800}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)

	for _, id := range []gfx.ID{hitPaneSplitHorizontal, hitPaneSplitVertical, hitPaneClose} {
		if _, ok := hitByID(&canvas, id); !ok {
			t.Fatalf("shared toolbar action %d is missing", id)
		}
	}
	for index, split := range state.paneSplits {
		divider, ok := hitByID(&canvas, hitPaneDividerList.At(index))
		if !ok {
			t.Fatalf("pane divider %d is not hittable", index)
		}
		want := gfx.PointerCursorResizeHorizontal
		if split.Axis == layoutcore.Vertical {
			want = gfx.PointerCursorResizeVertical
		}
		if divider.Cursor != want {
			t.Fatalf("pane divider %d cursor = %v, want %v", index, divider.Cursor, want)
		}
	}

	frame := state.workspacePixelBounds(size)
	panes := state.Panes(state.panes[:0])
	for index := range panes {
		session, _ := state.sessionByIDPointer(panes[index].SessionID)
		activateID := hitPaneActivateList.At(int(session.paneSlot) - 1)
		activate, ok := hitByID(&canvas, activateID)
		if !ok || activate.Bounds != pixelBounds(frame, panes[index].Bounds) {
			t.Fatalf("pane %d activation hit = %+v", index, activate)
		}
		terminalID := terminalTestHit(state, session)
		terminal, ok := hitByID(&canvas, terminalID)
		if !ok {
			t.Fatalf("pane %d terminal hit %d is missing", index, terminalID)
		}
		paneBounds := pixelBounds(frame, panes[index].Bounds)
		if terminal.Bounds.X < paneBounds.X || terminal.Bounds.Y < paneBounds.Y ||
			terminal.Bounds.X+terminal.Bounds.Width > paneBounds.X+paneBounds.Width ||
			terminal.Bounds.Y+terminal.Bounds.Height > paneBounds.Y+paneBounds.Height {
			t.Fatalf("terminal bounds %+v escape pane %+v", terminal.Bounds, paneBounds)
		}
		if !panes[index].Active && terminal.Autofocus {
			t.Fatalf("background pane %d requested autofocus", index)
		}
	}
}

func TestWorkspacePaintsEverySessionPageInsideItsPane(t *testing.T) {
	state := threeVisiblePaneState(t)
	openHostInSplit(t, state, 1, layoutcore.Horizontal)
	for index := range state.sessions {
		state.sessions[index].term.live = true
	}
	state.sessions[1].restored = true
	state.sessions[1].term = nil
	state.sessions[2].files = &sftpView{sftpFolder: sftpFolder{path: "/"}}
	if err := state.deck.SetContext(state.deck.ActiveWorkspace(), layoutcore.ContextState{Kind: layoutcore.ContextSFTP, Open: true, Width: layoutcore.DefaultContextWidth}); err != nil {
		t.Fatal(err)
	}
	state.sessions[3].term.live = false
	state.sessions[3].term.shell = nil
	state.ActivatePane(state.sessions[2].ID)

	size := gfx.Size{Width: 1400, Height: 900}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	assertTextInsidePane(t, state, &canvas, size, state.sessions[1].ID, state.messages.SessionRestoredTitle)
	assertTextInsidePane(t, state, &canvas, size, state.sessions[3].ID, state.messages.HostStateConnecting)
	foundSFTP := false
	for _, text := range canvas.Texts() {
		if text.Value == state.messages.SFTPFiles {
			foundSFTP = true
		}
	}
	if !foundSFTP {
		t.Fatal("active pane SFTP context panel is missing")
	}

	terminal := &state.sessions[0]
	terminalID := terminalTestHit(state, terminal)
	if _, ok := hitByID(&canvas, terminalID); !ok {
		t.Fatalf("terminal page hit %d is missing", terminalID)
	}
	if _, ok := hitByID(&canvas, contextID(hitSFTPClose)); !ok {
		t.Fatal("SFTP context panel controls are missing")
	}
}

func TestMaximizedPaneTabsPosition(t *testing.T) {
	state, first, second := twoLivePanes(t)
	size := gfx.Size{Width: 1200, Height: 800}
	state.Resize(size)
	id := state.deck.ActiveWorkspace()
	tiled := state.workspacePixelBounds(size)
	state.togglePaneMaximized(0)
	bottom := state.workspaceFocusTabsBounds(id, size)
	if bottom.Y+bottom.Height != tiled.Y+tiled.Height || state.terminalFocusTabsTop {
		t.Fatal("the tab strip should default to the bottom")
	}
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	state.selectSettingsTab(settingsTabTerminalDisplay)
	clickSettingsChoiceInRow(t, state, state.messages.SettingsPaneTabsPosition, state.messages.Desktop.FullscreenBarDockTop)
	state.closeSettingsTab()
	saved, _, err := loadState(state.options.StatePath)
	if err != nil || !saved.TerminalFocusTabsTop {
		t.Fatalf("top position did not persist: %v", err)
	}
	driver := paneDriver(t, state, size)
	frame := state.workspacePixelBounds(size)
	top := state.workspaceFocusTabsBounds(id, size)
	if top.Y != tiled.Y || top.Y+top.Height != frame.Y || frame.Height+top.Height != tiled.Height {
		t.Fatalf("tiled=%v strip=%v content=%v", tiled, top, frame)
	}
	pane := state.Panes(nil)[0]
	tab := hitOf(t, driver, hitWorkspaceFocusTab.At(int(pane.ID)))
	x, y := tab.Bounds.X+10, tab.Bounds.Y+10
	if !pointInRect(x, y, top) || state.workspaceFocusDropBoundary(gfx.Point{X: x, Y: y}) != 0 {
		t.Fatal("click or drag target is outside the top strip")
	}
	if err := driver.Click(x, y); err != nil {
		t.Fatal(err)
	}
	if err := driver.Type("test"); err != nil {
		t.Fatal(err)
	}
	if state.activeSessionID != pane.SessionID || first.typed() != "test" || second.typed() != "" {
		t.Fatal("keyboard input missed the selected pane")
	}
	state.togglePaneMaximized(0)
	if state.workspacePixelBounds(size) != tiled {
		t.Fatal("restoring the split left a gap")
	}
	state.restoreSettingsDefaults(settingsTerminal, settingsTabTerminalDisplay)
	if state.terminalFocusTabsTop {
		t.Fatal("reset should restore the bottom position")
	}
}

func TestTerminalSubtabCloseKeepsActiveShell(t *testing.T) {
	state, world, _, first := liveSession(t)
	state.terminalFocusTabsTop = true
	size := gfx.Size{Width: 1050, Height: 690}
	state.Resize(size)
	workspace := state.deck.ActiveWorkspace()
	original := state.deck.ActivePane(workspace)
	hostTitle := state.workspaceTabs[0].Title
	driver := paneDriver(t, state, size)
	click := func(id gfx.ID) {
		t.Helper()
		hit := hitOf(t, driver, id)
		if err := driver.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= 2; i++ {
		click(hitFocusTabAdd)
		if len(world.conns) != i+1 || state.deck.ActiveWorkspace() != workspace || len(state.workspaceTabs) != 1 {
			t.Fatalf("new terminal %d did not stay under its host", i)
		}
		if state.workspaceTabs[0].Title != hostTitle {
			t.Fatal("adding a subtab replaced the host name")
		}
		conn := world.conns[i]
		conn.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseConnected })
		state.Wake()
		conn.shell(t).say("ready")
		state.Wake()
		if err := driver.Paint(); err != nil {
			t.Fatal(err)
		}
	}
	panes := state.Panes(nil)
	if len(panes) != 3 || !state.deck.PaneMaximized(workspace) {
		t.Fatal("expected three terminal tabs")
	}
	for _, pane := range panes {
		tab := hitOf(t, driver, hitWorkspaceFocusTab.At(int(pane.ID))).Bounds
		close := hitOf(t, driver, hitFocusTabClose.At(int(pane.ID))).Bounds
		if close.X < tab.X+tab.Width/2 || close.X+close.Width > tab.X+tab.Width {
			t.Fatal("close control must be inside its tab on the right")
		}
	}
	click(hitWorkspaceFocusTab.At(int(original)))
	click(hitFocusTabClose.At(int(panes[1].ID)))
	if state.modal != modalCloseTabs || state.tabsClose.session != panes[1].SessionID {
		t.Fatal("close confirmation targeted the wrong terminal")
	}
	state.Click(hitTabsCloseConfirm)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if _, exists := state.sessionByIDPointer(panes[1].SessionID); exists || len(state.sessions) != 2 || state.deck.ActivePane(workspace) != original {
		t.Fatal("closing a background tab disturbed the active pane")
	}
	if err := driver.Type("hello"); err != nil || first.typed() != "hello" {
		t.Fatalf("active terminal lost keyboard input: %v", err)
	}
}

func TestTerminalSubtabNumberKeys(t *testing.T) {
	state, _, _, shell := liveSession(t)
	state.terminalFocusTabsTop = true
	state.Resize(gfx.Size{Width: 1100, Height: 690})
	workspace := state.deck.ActiveWorkspace()
	for i := 1; i < 9; i++ {
		state.Click(hitFocusTabAdd)
	}
	panes := state.Panes(nil)
	if len(panes) != 9 {
		t.Fatalf("expected nine terminals, got %d", len(panes))
	}
	modifier := state.focusTabChord(0).Modifiers
	for _, digit := range "1234567891" {
		event := gfx.KeyEvent{Target: state.activePaneContentFocus(), Modifiers: modifier, Text: string(digit)}
		result := state.Shortcut(event)
		if !result.Handled || state.activeSessionID != panes[digit-'1'].SessionID || state.deck.ActiveWorkspace() != workspace {
			t.Fatalf("subtab shortcut %c selected session %d", digit, state.activeSessionID)
		}
		event.Target, event.Release = result.Focus, true
		if !state.Shortcut(event).Handled {
			t.Fatalf("subtab shortcut %c release reached the terminal", digit)
		}
	}
	if shell.typed() != "" {
		t.Fatal("tab numbers leaked to the shell")
	}
	state.closeConfirmOff = true
	state.Click(hitFocusTabClose.At(int(panes[1].ID)))
	key := gfx.KeyEvent{Modifiers: modifier, Text: "9"}
	if state.Shortcut(key).Handled || state.activeSessionID != panes[0].SessionID {
		t.Fatal("a missing subtab must leave the digit to the terminal")
	}
	key.Text = "2"
	state.Shortcut(key)
	if state.activeSessionID != panes[2].SessionID {
		t.Fatal("shortcut did not follow visible order after close")
	}
}

func TestTerminalSubtabShortcutRouting(t *testing.T) {
	for _, platform := range []struct {
		name            string
		primary, subtab gfx.Modifiers
		label           string
	}{
		{"macOS", gfx.ModifierMeta, gfx.ModifierControl, "Ctrl+1"},
		{"Windows and Linux", gfx.ModifierControl, gfx.ModifierAlt, "Alt+1"},
	} {
		t.Run(platform.name, func(t *testing.T) {
			old := primaryModifier
			primaryModifier = platform.primary
			defer func() { primaryModifier = old }()
			state, _, _, _ := liveSession(t)
			state.terminalFocusTabsTop = true
			state.Resize(gfx.Size{Width: 1100, Height: 690})
			first := state.deck.ActiveWorkspace()
			state.newHostSession(state.sessions[0].host)
			second := state.deck.ActiveWorkspace()
			outer := gfx.KeyEvent{Modifiers: platform.primary, Text: "1"}
			if !state.Shortcut(outer).Handled || state.deck.ActiveWorkspace() != first {
				t.Fatal("a single subtab intercepted the outer shortcut")
			}
			for _, release := range []bool{false, true} {
				if state.Shortcut(gfx.KeyEvent{Modifiers: platform.subtab, Text: "2", Release: release}).Handled {
					t.Fatal("an out-of-range shortcut was swallowed")
				}
			}
			state.Click(hitFocusTabAdd)
			panes := state.Panes(nil)
			if len(panes) != 2 {
				t.Fatal("expected two subtabs")
			}
			key := gfx.KeyEvent{Modifiers: platform.subtab, Text: "1"}
			if !state.Shortcut(key).Handled || state.activeSessionID != panes[0].SessionID {
				t.Fatal("the platform shortcut did not select the first pane")
			}
			for i, pane := range panes {
				session, _ := state.sessionByIDPointer(pane.SessionID)
				state.renameSession(session, []string{"Logs", "Console"}[i])
				session.customTitle = true
				state.workspaceFocusTabLabel(i, pane, true)
			}
			state.reorderWorkspaceFocusTab(first, panes[1].ID, 0)
			moved := state.Panes(nil)[0]
			label := state.workspaceFocusTabLabel(0, moved, true)
			if moved.ID != panes[1].ID || label.title != "Console" || !strings.HasSuffix(label.tooltip, platform.label) {
				t.Fatalf("wrong shortcut after moving the second subtab: %q", label.tooltip)
			}
			if !state.Shortcut(key).Handled || state.activeSessionID != moved.SessionID {
				t.Fatal("reordered tooltip and keyboard target disagree")
			}
			outer.Text = "2"
			if !state.Shortcut(outer).Handled || state.deck.ActiveWorkspace() != second {
				t.Fatal("subtabs intercepted the outer shortcut")
			}
			state.activateWorkspace(first)
			chord := state.focusTabChord(0)
			if _, ok := state.shortcuts.bind(shortcutTabNumber, chord); !ok {
				t.Fatal("cannot assign a custom outer shortcut")
			}
			if strings.HasSuffix(state.workspaceFocusTabLabel(0, moved, true).tooltip, platform.label) {
				t.Fatal("tooltip still advertises a shortcut assigned to the outer tabs")
			}
			key.Text = "2"
			if !state.Shortcut(key).Handled || state.deck.ActiveWorkspace() != second {
				t.Fatal("custom outer shortcut was ignored")
			}
		})
	}
}

func TestEmptyTerminalRestoresWithoutConnecting(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.terminalFocusTabsTop = true
	state.closeConfirmOff = true
	openHost(state)
	id := state.deck.ActiveWorkspace()
	title := state.workspaceTabs[0].Title
	target := state.sessions[0].host.CatalogID
	state.closeActivePaneOrTab()
	if err := state.saveWithResult(); err != nil {
		t.Fatal(err)
	}
	restored := newTestState(t, options)
	restored.Wake()
	if !restored.terminalPage() || restored.deck.ActiveWorkspace() != id || restored.activeSessionID != 0 ||
		len(restored.sessions) != 0 || len(world.conns) != 1 || restored.workspaceTabs[0].Title != title {
		t.Fatal("restart must retain the empty host tab without dialing")
	}
	empty := restored.focusTabs.emptyHosts[id]
	if empty == nil || empty.target.CatalogID != target || empty.badge.ID == 0 {
		t.Fatal("lost the saved host identity or icon")
	}
	restored.Click(hitFocusTabCreate)
	if len(world.conns) != 2 || len(restored.sessions) != 1 || restored.sessions[0].host.CatalogID != target ||
		restored.deck.ActiveWorkspace() != id || len(restored.focusTabs.emptyHosts) != 0 {
		t.Fatal("restart did not open the original host in place")
	}
}

func TestEmptyTerminalHostMergeSurvivesTwoRestarts(t *testing.T) {
	for _, when := range []string{"on startup", "while open"} {
		t.Run(when, func(t *testing.T) {
			world, options := newWorld(t)
			state := newTestState(t, options)
			state.terminalFocusTabsTop = true
			state.closeConfirmOff = true
			openHost(state)
			id := state.deck.ActiveWorkspace()
			title := state.workspaceTabs[0].Title
			state.closeActivePaneOrTab()

			// A synced duplicate with a smaller catalog ID replaces the original.
			saved := state.snapshot()
			duplicate := saved.Hosts[0]
			duplicate.ID = "a-" + duplicate.ID
			duplicate.Icon = "key"
			saved.Hosts = append(saved.Hosts, duplicate)
			if when == "while open" {
				state.restoreShared(saved)
				state.Close()
			} else {
				state.Close()
				if err := saveState(options.StatePath, saved); err != nil {
					t.Fatal(err)
				}
			}

			for restart := 1; restart <= 2; restart++ {
				state = newTestState(t, options)
				state.Wake()
				empty := state.focusTabs.emptyHosts[id]
				if empty == nil || !state.terminalPage() || state.deck.ActiveWorkspace() != id ||
					state.workspaceTabs[0].Title != title || empty.badge.Icon != hostIconKey {
					t.Fatalf("restart %d lost the empty host tab or its badge", restart)
				}
				if len(world.conns) != 1 || len(state.sessions) != 0 {
					t.Fatalf("restart %d connected before New terminal", restart)
				}
				if restart == 1 {
					state.Close()
				}
			}
			state.Click(hitFocusTabCreate)
			if len(world.conns) != 2 || len(state.sessions) != 1 || state.sessions[0].host.CatalogID != duplicate.ID ||
				state.deck.ActiveWorkspace() != id {
				t.Fatal("New terminal did not reopen the surviving host in place")
			}
		})
	}
}

func TestTerminalSubtabEmptyAndReopen(t *testing.T) {
	state, world, _, _ := liveSession(t)
	state.terminalFocusTabsTop = true
	size := gfx.Size{Width: 960, Height: 600}
	state.Resize(size)
	workspace := state.deck.ActiveWorkspace()
	pane := state.deck.ActivePane(workspace)
	original := state.sessions[0].ID
	host := state.sessions[0].HostID
	hostTitle := state.workspaceTabs[0].Title
	state.sessions[0].host.Icon = hostIconKey
	closeHit := hitFocusTabClose.At(int(pane))
	state.Click(closeHit)
	state.Click(hitTabsCloseCancel)
	if state.activeSessionID != original || state.focusTabs.emptyHosts[workspace] != nil {
		t.Fatal("cancel must keep the terminal")
	}
	state.Click(closeHit)
	state.Click(hitTabsCloseConfirm)
	if !state.terminalPage() || state.deck.ActiveWorkspace() != workspace || state.activeSessionID != 0 || len(state.sessions) != 0 || state.showFocusTabs(workspace) {
		t.Fatal("last close must leave just the host tab")
	}
	if state.workspaceTabs[0].Title != hostTitle {
		t.Fatal("empty tab lost its host name")
	}
	if empty := state.focusTabs.emptyHosts[workspace]; empty == nil || empty.badge.Icon != hostIconKey {
		t.Fatal("empty host tab lost its custom icon")
	}
	driver := paneDriver(t, state, size)
	create := hitOf(t, driver, hitFocusTabCreate).Bounds
	if err := driver.Click(create.X+create.Width/2, create.Y+create.Height/2); err != nil {
		t.Fatal(err)
	}
	if len(world.conns) != 2 || len(state.sessions) != 1 || state.sessions[0].HostID != host || state.activeSessionID == original ||
		state.deck.ActiveWorkspace() != workspace || state.deck.ActivePane(workspace) != pane || state.focusTabs.emptyHosts[workspace] != nil {
		t.Fatal("new terminal must dial the same host in place")
	}
	state.closeConfirmOff = true
	state.closeActivePaneOrTab()
	if state.focusTabs.emptyHosts[workspace] == nil {
		t.Fatal("closing the last subtab with the keyboard should leave the host")
	}
	state.Click(hitTabCloseList.At(int(workspace)))
	if state.deck.ActiveWorkspace() != 0 || len(state.focusTabs.emptyHosts) != 0 {
		t.Fatal("the outer close must remove the empty host tab")
	}
}

func TestEmptyTerminalStaysWithItsHostTab(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.terminalFocusTabsTop = true
	first := state.deck.ActiveWorkspace()
	host := state.sessions[0].host
	if err := state.deck.SetLocked(first, true); err != nil {
		t.Fatal(err)
	}
	state.closeActivePaneOrTab()
	if state.modal != modalCloseTabs || state.tabsClose.locked != 1 {
		t.Fatal("locked tab must still ask")
	}
	state.Click(hitTabsCloseConfirm)
	if state.deck.ActiveWorkspace() != first || state.activeSessionID != 0 || !state.deck.Locked(first) {
		t.Fatal("last close dropped the locked parent")
	}
	secondSession := state.newHostSession(host).ID
	second := state.deck.ActiveWorkspace()
	state.Click(hitTabList.At(int(first)))
	if state.activeSessionID != 0 || state.activePaneContentFocus() != hitFocusTabCreate {
		t.Fatal("returning to empty tab stole the other shell")
	}
	state.Click(hitFocusTabCreate)
	if state.deck.ActiveWorkspace() != first || state.activeSessionID == secondSession || len(state.workspaceTabs) != 2 {
		t.Fatal("reopen did not reuse the empty host tab")
	}
	state.Click(hitTabList.At(int(second)))
	if state.activeSessionID != secondSession {
		t.Fatal("reopening changed the other host tab")
	}
}

func TestWorkspacePaneActionsSplitActivateAndClose(t *testing.T) {
	state := threeVisiblePaneState(t)
	first := state.sessions[0].ID
	state.ActivatePane(first)

	state.Click(hitPaneSplitHorizontal)
	panes := state.Panes(nil)
	if len(panes) != 4 || panes[1].SessionID == 0 || !panes[1].Active || len(state.sessions) != 4 {
		t.Fatalf("split right panes = %+v sessions=%d", panes, len(state.sessions))
	}
	if opened, source := state.sessions[3], state.sessions[0]; opened.HostID != source.HostID || opened.host.Address != source.host.Address {
		t.Fatalf("the split opened %+v, want the host of %+v", opened.host, source.host)
	}
	state.Click(hitPaneClose)
	if len(state.sessions) != 3 || len(state.Panes(nil)) != 3 {
		t.Fatalf("closing the split pane left sessions=%d panes=%+v", len(state.sessions), state.Panes(nil))
	}

	active := state.activeSessionID
	state.Click(hitPaneNext)
	if state.activeSessionID == active {
		t.Fatal("next pane did not activate another session")
	}
	state.Click(hitPanePrevious)
	if state.activeSessionID != active {
		t.Fatalf("previous pane active = %d, want %d", state.activeSessionID, active)
	}

	_, layout := state.activeWorkspaceLayout()
	if err := layout.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestWorkspaceBackgroundPointerActivatesPane(t *testing.T) {
	state := threeVisiblePaneState(t)
	size := gfx.Size{Width: 1200, Height: 800}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)

	background := state.sessions[0].ID
	if background == state.activeSessionID {
		background = state.sessions[1].ID
	}
	session, _ := state.sessionByIDPointer(background)
	target := terminalTestHit(state, session)
	hit, ok := hitByID(&canvas, target)
	if !ok {
		t.Fatalf("background terminal hit %d is missing", target)
	}
	result := state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: target,
		X: hit.Bounds.X + 10, Y: hit.Bounds.Y + 10, Viewport: size,
	})
	if state.activeSessionID != background || !result.Handled || !result.Repaint {
		t.Fatalf("activation active=%d result=%+v", state.activeSessionID, result)
	}
}

func TestWorkspaceBackgroundTerminalKeepsFocusThroughActivation(t *testing.T) {
	state := threeVisiblePaneState(t)
	size := gfx.Size{Width: 1200, Height: 800}
	driver, err := app.NewDriver(app.Config{
		Title: "panes", Width: int(size.Width), Height: int(size.Height),
		Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key,
		OnScroll: state.Scroll, OnResize: state.Resize,
		TextInput: func(context app.TextInputContext) *app.TextInput {
			if context.Terminal {
				return state.TerminalInput(context)
			}
			return nil
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(driver.Close)

	background := &state.sessions[0]
	if background.ID == state.activeSessionID {
		background = &state.sessions[1]
	}
	target := terminalTestHit(state, background)
	var terminal gfx.Hit
	for _, hit := range driver.Snapshot().Hits {
		if hit.ID == target {
			terminal = hit
			break
		}
	}
	if terminal.ID.IsZero() {
		t.Fatalf("background terminal hit %d is missing", target)
	}
	if err := driver.Press(terminal.Bounds.X+12, terminal.Bounds.Y+terminal.Bounds.Height-12, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if state.activeSessionID != background.ID || driver.Snapshot().Focused != target {
		t.Fatalf("active=%d focus=%d, want %d/%d", state.activeSessionID, driver.Snapshot().Focused, background.ID, target)
	}
}

func TestNativeTextInputOnlyTargetsTheActivePane(t *testing.T) {
	state, world, _, firstShell := liveSession(t)
	if !state.splitActivePane(layoutcore.Horizontal) {
		t.Fatal("split right")
	}
	state.chooseHostSection()
	state.Click(hitHostList.At(2))
	openHost(state)
	secondConn := world.conns[1]
	secondConn.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	secondShell := secondConn.shell(t)
	secondShell.say("ready")
	state.Wake()

	first := &state.sessions[0]
	second := &state.sessions[1]
	firstTarget := terminalTestHit(state, first)
	secondTarget := terminalTestHit(state, second)
	if input := state.TerminalInput(app.TextInputContext{ID: firstTarget, Terminal: true}); input != nil {
		t.Fatal("inactive pane exposed a native text receiver")
	}
	input := state.TerminalInput(app.TextInputContext{ID: secondTarget, Terminal: true})
	if input == nil {
		t.Fatal("active pane has no native text receiver")
	}
	if _, err := input.OnEvent(app.TextEvent{Kind: app.TextInsert, Text: "x"}); err != nil {
		t.Fatal(err)
	}
	if firstShell.typed() != "" || secondShell.typed() != "x" {
		t.Fatalf("typed first=%q second=%q", firstShell.typed(), secondShell.typed())
	}
}

func TestSFTPContextFollowsActivePaneWithoutReusingAnotherSession(t *testing.T) {
	state := threeVisiblePaneState(t)
	first := &state.sessions[0]
	second := &state.sessions[1]
	first.files = &sftpView{sftpFolder: sftpFolder{path: "/first"}}
	if err := state.deck.SetContext(state.deck.ActiveWorkspace(), layoutcore.ContextState{Kind: layoutcore.ContextSFTP, Open: true, Width: 340}); err != nil {
		t.Fatal(err)
	}
	state.ActivatePane(second.ID)
	size := gfx.Size{Width: 1400, Height: 900}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)

	panes := state.workspacePixelBounds(size)
	if panes.X <= 340 {
		t.Fatalf("panes start at %v, want them after the 340 wide files panel", panes.X)
	}
	foundTarget := false
	for _, text := range canvas.Texts() {
		if text.Value == second.Title && text.Bounds.X < panes.X {
			foundTarget = true
		}
	}
	if !foundTarget {
		t.Fatal("context panel did not identify the active pane session")
	}
	if _, ok := hitByID(&canvas, contextID(hitSFTPEntryList.At(0))); ok {
		t.Fatal("context panel reused the inactive pane's SFTP rows")
	}
}

func TestContextPanelCollapseRemovesGapAndNarrowWindowUsesDrawer(t *testing.T) {
	state, _, _, _ := openTestSFTP(t)
	wide := gfx.Size{Width: 1400, Height: 900}
	openBounds := state.workspacePixelBounds(wide)
	state.Click(hitSFTPClose)
	closedBounds := state.workspacePixelBounds(wide)
	if closedBounds != state.baseWorkspacePixelBounds(wide) || closedBounds.Width <= openBounds.Width {
		t.Fatalf("collapsed bounds open=%+v closed=%+v base=%+v", openBounds, closedBounds, state.baseWorkspacePixelBounds(wide))
	}
	var closed gfx.Canvas
	state.Paint(&closed, wide)
	if _, ok := hitByID(&closed, hitContextDivider); ok {
		t.Fatal("collapsed context left a divider or gap")
	}

	state.Click(hitSFTPOpen)
	narrow := gfx.Size{Width: 800, Height: 700}
	var drawer gfx.Canvas
	state.Paint(&drawer, narrow)
	if state.workspacePixelBounds(narrow) != state.baseWorkspacePixelBounds(narrow) {
		t.Fatalf("drawer reserved terminal width: %+v", state.workspacePixelBounds(narrow))
	}
	if drawer.TrappedFocusScope().IsZero() {
		t.Fatal("drawer does not trap the keyboard")
	}
	if _, ok := hitByID(&drawer, contextID(hitSFTPClose)); !ok {
		t.Fatal("drawer SFTP content is missing")
	}
}

// TestHoveringTheSFTPDrawerBackdropLeavesItsCloseButtonAlone is the drawer's
// half of the rule the dialog follows: the backdrop that dismisses the drawer
// and its corner button are separate targets, so the hover of the one must not
// reach the other.
func TestHoveringTheSFTPDrawerBackdropLeavesItsCloseButtonAlone(t *testing.T) {
	state, _, _, _ := openTestSFTP(t)
	size := gfx.Size{Width: 800, Height: 700}
	var quiet gfx.Canvas
	state.Paint(&quiet, size)
	dismiss := gfx.ID{}
	for _, hit := range quiet.Hits() {
		if hit.Backdrop {
			dismiss = hit.ID
			break
		}
	}
	if dismiss.IsZero() {
		t.Fatal("the drawer has no backdrop to hover")
	}
	paintedWith := func(hovered gfx.ID) []gfx.Rectangle {
		var canvas gfx.Canvas
		canvas.SetInteraction(hovered, gfx.ID{}, gfx.ID{}, false)
		state.Paint(&canvas, size)
		return dialogLayerRectangles(&canvas)
	}
	if !slices.Equal(paintedWith(gfx.ID{}), paintedWith(dismiss)) {
		t.Fatal("hovering the backdrop paints the drawer's controls as hovered")
	}

	state.Click(hitSFTPDrawerClose)
	if context, _ := state.deck.Context(state.deck.ActiveWorkspace()); context.Open {
		t.Fatal("the drawer's close button left the panel open")
	}
}

func TestContextDividerPersistsWidthAndRestoresTerminalFocus(t *testing.T) {
	state, _, _, _ := openTestSFTP(t)
	size := gfx.Size{Width: 1400, Height: 900}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	divider, ok := hitByID(&canvas, hitContextDivider)
	if !ok {
		t.Fatal("context divider is missing")
	}
	if divider.Cursor != gfx.PointerCursorResizeHorizontal {
		t.Fatalf("context divider cursor = %v", divider.Cursor)
	}
	pressX := divider.Bounds.X + divider.Bounds.Width/2

	dragX := pressX + 400 - state.panelExtent(sidePanelFiles, size)
	y := divider.Bounds.Y + divider.Bounds.Height/2
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: hitContextDivider, X: pressX, Y: y, Viewport: size})
	move := state.Pointer(gfx.PointerEvent{Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary, Target: hitContextDivider, Captured: true, X: dragX, Y: y, Viewport: size})
	release := state.Pointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, Target: hitContextDivider, Captured: true, X: dragX, Y: y, Viewport: size})
	context, _ := state.deck.Context(state.deck.ActiveWorkspace())
	if !move.Repaint || context.Width < 399 || context.Width > 401 || release.Focus != state.activeTerminalFocusHit() {
		t.Fatalf("drag move=%+v release=%+v context=%+v", move, release, context)
	}
	restored := New(state.options)
	t.Cleanup(restored.Close)
	restoredContext, ok := restored.deck.Context(restored.deck.ActiveWorkspace())
	if !ok || restoredContext.Open != state.sftpPanelAutoOpen || restoredContext.Kind != layoutcore.ContextSFTP || restoredContext.Width != context.Width {
		t.Fatalf("restored context = %+v, %v; want %+v", restoredContext, ok, context)
	}
}

func TestWorkspaceDividerDragResizesTerminalsAndPersists(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	openHost(state)
	openHostInSplit(t, state, 2, layoutcore.Horizontal)
	for index := range state.sessions {
		state.sessions[index].term.live = true
	}
	size := gfx.Size{Width: 1000, Height: 700}
	state.Resize(size)
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	builds := state.workspaceViewBuilds
	divider, ok := hitByID(&canvas, hitPaneDividerList.At(0))
	if !ok {
		t.Fatal("divider hit missing")
	}
	y := divider.Bounds.Y + divider.Bounds.Height/2
	frame := state.workspacePixelBounds(size)
	dragX := frame.X + 0.5 + (frame.Width-1)*0.70
	target := hitPaneDividerList.At(0)
	canvas.DeliverPointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: target, X: divider.Bounds.X + 2, Y: y, Viewport: size}, size, state.Paint)
	canvas.DeliverPointer(gfx.PointerEvent{Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary, Target: target, Captured: true, X: dragX, Y: y, Viewport: size}, size, state.Paint)
	beforeRelease := newTestState(t, options).PaneSplits(nil)
	if len(beforeRelease) != 1 || beforeRelease[0].Ratio != defaultPaneRatio {
		t.Fatalf("divider move persisted before pointer up: %+v", beforeRelease)
	}
	if ratio := state.PaneSplits(nil)[0].Ratio; ratio < 0.65 || ratio > 0.75 {
		t.Fatalf("divider move did not resize: ratio %v", ratio)
	}
	canvas.DeliverPointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, Target: target, Captured: true, X: dragX, Y: y, Viewport: size}, size, state.Paint)
	if got, want := canvas.FocusRequest(), state.activeTerminalFocusHit(); got != want {
		t.Fatalf("releasing the divider asked for focus %v, want the terminal %v", got, want)
	}
	if state.workspaceViewBuilds != builds {
		t.Fatalf("splitter drag rebuilt the complete workspace view: %d -> %d", builds, state.workspaceViewBuilds)
	}

	splits := state.PaneSplits(nil)
	if len(splits) != 1 || splits[0].Axis != layoutcore.Horizontal || splits[0].Ratio < 0.69 || splits[0].Ratio > 0.71 {
		t.Fatalf("dragged splits = %+v", splits)
	}
	for index := range state.sessions {
		geometry := state.layoutForSession(state.sessions[index].ID)
		cols, rows := state.sessions[index].term.screen.Size()
		if cols != geometry.cols || rows != geometry.rows {
			t.Fatalf("session %d screen=%dx%d geometry=%dx%d", index, cols, rows, geometry.cols, geometry.rows)
		}
	}

	restored := newTestState(t, options)
	restoredSplits := restored.PaneSplits(nil)
	if len(restoredSplits) != 1 || restoredSplits[0].Ratio != splits[0].Ratio {
		t.Fatalf("restored splits = %+v, want %+v", restoredSplits, splits)
	}
}

func TestNestedWorkspaceDividerPreservesEveryLeafMinimumSize(t *testing.T) {
	tests := []struct {
		name string
		axis layoutcore.Axis
		size gfx.Size
	}{
		{name: "columns", axis: layoutcore.Horizontal, size: gfx.Size{Width: 1400, Height: 900}},
		{name: "rows", axis: layoutcore.Vertical, size: gfx.Size{Width: 1000, Height: 900}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			openHost(state)
			openHostInSplit(t, state, 2, test.axis)
			openHostInSplit(t, state, 3, test.axis)
			for index := range state.sessions {
				state.sessions[index].term.live = true
			}
			state.Resize(test.size)
			var canvas gfx.Canvas
			state.Paint(&canvas, test.size)
			layout, _ := state.deck.Layout(state.deck.ActiveWorkspace())
			rootIndex := -1
			for index, split := range state.paneSplits {
				node, _ := layout.Node(split.NodeID)
				if node.Parent == 0 {
					rootIndex = index
					break
				}
			}
			if rootIndex < 0 {
				t.Fatal("root splitter is missing")
			}
			id := hitPaneDividerList.At(rootIndex)
			divider, ok := hitByID(&canvas, id)
			if !ok {
				t.Fatal("root splitter hit is missing")
			}
			downX, downY := divider.Bounds.X+divider.Bounds.Width/2, divider.Bounds.Y+divider.Bounds.Height/2
			moveX, moveY := downX, downY
			frame := state.workspacePixelBounds(test.size)
			if test.axis == layoutcore.Horizontal {
				moveX = frame.X + frame.Width + 100
			} else {
				moveY = frame.Y + frame.Height + 100
			}
			canvas.DeliverPointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: id, X: downX, Y: downY, Viewport: test.size}, test.size, state.Paint)
			canvas.DeliverPointer(gfx.PointerEvent{Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary, Target: id, Captured: true, X: moveX, Y: moveY, Viewport: test.size}, test.size, state.Paint)
			canvas.DeliverPointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, Target: id, Captured: true, X: moveX, Y: moveY, Viewport: test.size}, test.size, state.Paint)
			for _, pane := range state.Panes(nil) {
				bounds := pixelBounds(frame, pane.Bounds)
				if bounds.Width+0.01 < minPaneWidth || bounds.Height+0.01 < minPaneHeight {
					t.Fatalf("pane %d became unusable: %+v", pane.ID, bounds)
				}
			}
			if state.splitActivePane(test.axis) {
				t.Fatal("a minimum-sized pane was split again")
			}
		})
	}
}

func TestWorkspaceDividerDragDoesNotResizeBackgroundWorkspace(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.sessions = []Session{
		{ID: 1, Title: "One", Address: "one", term: newTerminal(80, 24)},
		{ID: 2, Title: "Two", Address: "two", term: newTerminal(80, 24)},
		{ID: 3, Title: "Three", Address: "three", term: newTerminal(80, 24)},
	}
	for index := range state.sessions {
		state.sessions[index].term.live = true
		state.sessions[index].term.shell = &fakeShell{}
	}
	firstWorkspace, firstPane, _ := state.deck.Create("First")
	if err := state.deck.Bind(firstWorkspace, firstPane, 1); err != nil {
		t.Fatal(err)
	}
	secondPane, err := state.deck.Split(firstWorkspace, firstPane, layoutcore.Horizontal)
	if err != nil {
		t.Fatal(err)
	}
	if err := state.deck.Bind(firstWorkspace, secondPane, 2); err != nil {
		t.Fatal(err)
	}
	backgroundWorkspace, backgroundPane, _ := state.deck.Create("Background")
	if err := state.deck.Bind(backgroundWorkspace, backgroundPane, 3); err != nil {
		t.Fatal(err)
	}
	if err := state.deck.SetContext(backgroundWorkspace, layoutcore.ContextState{Kind: layoutcore.ContextSFTP, Open: true, Width: 400}); err != nil {
		t.Fatal(err)
	}
	state.deck.ActivateWorkspace(firstWorkspace)
	state.deck.ActivatePane(firstWorkspace, firstPane)
	state.syncActiveSession()
	state.activeSection = sectionTerminal

	size := gfx.Size{Width: 1200, Height: 800}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	state.Resize(size)
	backgroundCols, backgroundRows := state.sessions[2].term.screen.Size()
	backgroundShell := state.sessions[2].term.shell.(*fakeShell)
	backgroundResizes := len(backgroundShell.resizes)
	canvas.Reset()
	state.Paint(&canvas, size)
	divider, ok := hitByID(&canvas, hitPaneDividerList.At(0))
	if !ok {
		t.Fatal("active workspace divider missing")
	}
	y := divider.Bounds.Y + divider.Bounds.Height/2
	frame := state.workspacePixelBounds(size)
	dragX := frame.X + 0.5 + (frame.Width-1)*0.65
	canvas.DeliverPointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: hitPaneDividerList.At(0), X: divider.Bounds.X + 2, Y: y, Viewport: size}, size, state.Paint)
	canvas.DeliverPointer(gfx.PointerEvent{Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary, Target: hitPaneDividerList.At(0), Captured: true, X: dragX, Y: y, Viewport: size}, size, state.Paint)
	if cols, rows := state.sessions[2].term.screen.Size(); cols != backgroundCols || rows != backgroundRows || len(backgroundShell.resizes) != backgroundResizes {
		t.Fatalf("background workspace resized from %dx%d/%d to %dx%d/%d", backgroundCols, backgroundRows, backgroundResizes, cols, rows, len(backgroundShell.resizes))
	}
}

func TestTerminalOutputReusesCachedWorkspaceGeometry(t *testing.T) {
	state := threeVisiblePaneState(t)
	size := gfx.Size{Width: 1400, Height: 900}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	builds := state.workspaceViewBuilds
	state.sessions[0].term.screen.Write([]byte("output"))
	canvas.Reset()
	state.Paint(&canvas, size)
	if state.workspaceViewBuilds != builds {
		t.Fatalf("terminal output rebuilt workspace geometry: %d -> %d", builds, state.workspaceViewBuilds)
	}
}

func threeVisiblePaneState(t testing.TB) *State {
	t.Helper()
	state := newTestState(t, testOptions(t))
	openHost(state)
	openHostInSplit(t, state, 2, layoutcore.Horizontal)
	openHostInSplit(t, state, 3, layoutcore.Vertical)
	for index := range state.sessions {
		state.sessions[index].term.live = true
	}
	state.fitTerminals()
	return state
}

func openHostInSplit(t testing.TB, state *State, hostID uint32, axis layoutcore.Axis) {
	t.Helper()
	if !state.splitActivePane(axis) {
		t.Fatal("could not create an empty split pane")
	}
	state.chooseHostSection()
	state.Click(hitHostList.At(int(hostID)))
	openHost(state)
}

func assertTextInsidePane(t testing.TB, state *State, canvas *gfx.Canvas, size gfx.Size, sessionID uint32, value string) {
	t.Helper()
	pane, ok := state.paneForSession(sessionID)
	if !ok {
		t.Fatalf("session %d has no pane", sessionID)
	}
	bounds := pixelBounds(state.workspacePixelBounds(size), pane.Bounds)
	found := false
	for _, text := range canvas.Texts() {
		if text.Value != value {
			continue
		}
		found = true
		if text.Bounds.X >= bounds.X && text.Bounds.Y >= bounds.Y && text.Bounds.X < bounds.X+bounds.Width && text.Bounds.Y < bounds.Y+bounds.Height {
			return
		}
	}
	if found {
		t.Fatalf("text %q is painted, but not inside pane %+v", value, bounds)
	}
	t.Fatalf("text %q is not painted", value)
}

// A pane becomes the active one when it is pressed. Hovering it, moving over it
// or wheeling over it does not take the focus from the pane the user is in.
func TestPanesActivateOnPressNotOnHover(t *testing.T) {
	state := newTestState(t, testOptions(t))
	openHost(state)
	openHostInSplit(t, state, 2, layoutcore.Horizontal)
	for index := range state.sessions {
		state.sessions[index].term.live = true
	}
	size := gfx.Size{Width: 1200, Height: 800}
	state.Resize(size)
	state.Paint(&gfx.Canvas{}, size)
	active := state.activeSessionID
	var other *Session
	for index := range state.sessions {
		if state.sessions[index].ID != active {
			other = &state.sessions[index]
		}
	}
	target := terminalTestHit(state, other)
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerMove, Target: target, X: 20, Y: 80, Viewport: size})
	state.Scroll(gfx.ScrollEvent{Target: target, X: 20, Y: 80, DeltaY: 40, Viewport: size})
	if state.activeSessionID != active {
		t.Fatalf("hover or wheel moved the active pane to %d", state.activeSessionID)
	}
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: target, X: 20, Y: 80, Viewport: size})
	if state.activeSessionID != other.ID {
		t.Fatalf("pressing the pane left %d active, want %d", state.activeSessionID, other.ID)
	}
}

// Splitting an empty pane has no host to repeat: the new pane stays empty for
// the user to choose one.
func TestSplittingAnEmptyPaneLeavesTheNewPaneEmpty(t *testing.T) {
	state := newTestState(t, testOptions(t))
	openHost(state)
	state.Click(hitPaneSplitHorizontal)
	state.Click(hitPaneClose)
	openEmptyTab(state)
	state.Click(hitPaneSplitHorizontal)
	panes := state.Panes(nil)
	if len(panes) != 2 || panes[0].SessionID != 0 || panes[1].SessionID != 0 {
		t.Fatalf("panes = %+v", panes)
	}
}

// A split opens a second shell on a host that is already working, so its pane
// shows the terminal straight away rather than the connection page; the page
// comes back when the connection needs the user or fails.
func TestSplitPaneConnectsBehindItsTerminal(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	connect(t, state, world)
	state.Click(hitPaneSplitHorizontal)
	if len(world.conns) != 2 {
		t.Fatalf("the split dialed %d connections, want a second", len(world.conns))
	}
	opened, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || opened.phase != sshconn.PhaseConnecting {
		t.Fatalf("split session = %+v, %v", opened, ok)
	}
	if state.showsProgress(opened) {
		t.Fatal("a pane of a split shows the progress page")
	}

	fake := world.conns[1]
	fake.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseHostKeyPrompt })
	state.Wake()
	if !state.showsProgress(opened) {
		t.Fatal("a connection waiting for the user must show its page")
	}

	openHost(state)
	tab, _ := state.sessionByIDPointer(state.activeSessionID)
	if !state.showsProgress(tab) {
		t.Fatal("a new tab lost its progress page")
	}
}

// The terminal panes are components of the workbench page now, not pages of
// their own. A press, a key and typed text in either pane must reach that pane's
// terminal through the page, not through a per-session page or a mount.
func TestSplitPaneEventsGoThroughTheWorkbenchPage(t *testing.T) {
	state := newTestState(t, testOptions(t))
	openHost(state)
	openHostInSplit(t, state, 2, layoutcore.Horizontal)
	if len(state.sessions) < 2 {
		t.Fatalf("split created only %d sessions", len(state.sessions))
	}
	size := gfx.Size{Width: 1200, Height: 800}
	state.Resize(size)
	shells := make([]*fakeShell, len(state.sessions))
	for index := range state.sessions {
		shells[index] = &fakeShell{}
		state.sessions[index].term.shell = shells[index]
		state.sessions[index].term.live = true
	}
	second := &state.sessions[1]
	if !state.ActivatePane(second.ID) {
		t.Fatal("activate the second pane")
	}

	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	page := state.chrome.windowPage
	if page == nil {
		t.Fatal("the workbench page was not created")
	}
	for index := range state.sessions {
		session := &state.sessions[index]
		hit := terminalTestHit(state, session)
		if !windowPageOwns(hit) {
			t.Fatalf("session %d terminal is not in the workbench page: %v", session.ID, hit)
		}
		if _, ok := hitByID(&canvas, hit); !ok {
			t.Fatalf("session %d terminal was not painted", session.ID)
		}
	}

	hit := terminalTestHit(state, second)
	geometry := state.layoutForSession(second.ID)
	result := state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: hit, ClickCount: 1,
		X: geometry.left + state.cellWidth*1.5, Y: geometry.top + state.cellHeight*0.5, Viewport: size,
	})
	if !result.Handled || !second.term.selection.dragging {
		t.Fatalf("press through the page = %+v, dragging=%v", result, second.term.selection.dragging)
	}
	state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, Target: hit, Captured: true,
		X: geometry.left + state.cellWidth*1.5, Y: geometry.top + state.cellHeight*0.5, Viewport: size,
	})

	input := state.TerminalInput(app.TextInputContext{ID: hit, Terminal: true})
	if input == nil || input.OnEvent == nil {
		t.Fatal("the page gave the terminal no text surface")
	}
	if _, err := input.OnEvent(app.TextEvent{Kind: app.TextInsert, Text: "x"}); err != nil {
		t.Fatal(err)
	}
	if got := shells[1].typed(); got != "x" {
		t.Fatalf("typed text reached %q, want the second pane's shell", got)
	}
	if result := windowKeyRoutes(state, gfx.KeyEvent{Target: hit, Key: gfx.KeyEnter}); !result.Handled {
		t.Fatalf("key through the page = %+v", result)
	}
	if got := shells[1].typed(); got != "x\r" {
		t.Fatalf("key reached %q, want the second pane's shell", got)
	}
}

// The docked files panel is a component of the workbench page now: its List's
// rows are the page's identities, not a mount of a panel page. A click, a key
// and typed text must reach it through the page and the window's own ids.
func TestDockedFilesPanelEventsGoThroughTheWorkbenchPage(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	size := gfx.Size{Width: 1400, Height: 900}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	page := state.chrome.windowPage
	if page == nil {
		t.Fatal("the workbench page was not created")
	}
	view := session.files
	folder := view.active()
	row := sftpRowIndex(t, view, "notes.txt")
	rowID := sftpListRowID(t, folder, row)
	if !windowPageOwns(rowID) || !state.contextPanelOwns(rowID) {
		t.Fatalf("the files list row is not in the workbench page: %v", rowID)
	}
	hit, ok := hitByID(&canvas, rowID)
	if !ok {
		t.Fatal("the files list row was not painted")
	}

	result := state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 1,
		Target: rowID, X: hit.Bounds.X + hit.Bounds.Width/2, Y: hit.Bounds.Y + hit.Bounds.Height/2, Viewport: size,
	})
	if !result.Handled || !folder.rows[row].selected {
		t.Fatalf("press through the page = %+v, selected=%v", result, folder.rows[row].selected)
	}

	if result := windowKeyRoutes(state, gfx.KeyEvent{Key: gfx.KeyUp, Target: rowID}); !result.Handled {
		t.Fatalf("key through the page = %+v", result)
	}
	if folder.list.Selected() != 0 {
		t.Fatalf("arrow moved the List to row %d, want 0", folder.list.Selected())
	}

	state.Click(hitSFTPFilterToggle)
	state.Paint(&canvas, size)
	if !state.contextPanelHit(hitSFTPFilter) {
		t.Fatal("the filter is not part of the docked panel")
	}
	input := state.SFTPInput(app.TextInputContext{ID: hitSFTPFilter})
	if input == nil || input.OnEvent == nil {
		t.Fatal("the docked filter has no native text input")
	}
	if _, err := input.OnEvent(app.TextEvent{Kind: app.TextInsert, Text: "note"}); err != nil {
		t.Fatal(err)
	}
	if got := folder.filterInputEditor().String(); got != "note" {
		t.Fatalf("typed filter = %q, want note", got)
	}
}

func TestWorkspacePaneSplitterDrawsOnTheDeckSeam(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	openHost(state)
	openHostInSplit(t, state, 2, layoutcore.Horizontal)
	size := gfx.Size{Width: 1000, Height: 700}
	state.Resize(size)
	canvas, _ := paintAt(state, size)
	hit := panelHit(t, canvas, hitPaneDividerList.At(0))
	split := state.PaneSplits(nil)[0]
	bounds := pixelBounds(state.workspacePixelBounds(size), split.Bounds)
	want := bounds.X + (bounds.Width-1)*split.Ratio + 0.5
	center := hit.Bounds.X + hit.Bounds.Width/2
	if center < want-0.01 || center > want+0.01 {
		t.Fatalf("divider centre %v, want the seam at %v", center, want)
	}
	if pos := state.paneSplitters[0].state.Pos; pos < (bounds.Width-1)*split.Ratio-0.01 || pos > (bounds.Width-1)*split.Ratio+0.01 {
		t.Fatalf("splitter position %v, want %v of the pane's extent", pos, (bounds.Width-1)*split.Ratio)
	}
}

func TestTabbedWorkspacePaneTabsKeepOneWidth(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	workspaceID := launchTemporaryWorkspace(t, state, 0, 1)
	state.managedWorkspaceLayouts[workspaceID] = layoutcore.LayoutSpec{Kind: layoutcore.LayoutTabs}
	if len(state.sessions) < 2 {
		t.Fatalf("tabbed workspace has %d sessions", len(state.sessions))
	}
	short, long := "A", strings.Repeat("A long pane title ", 4)
	state.sessions[0].Title = short
	state.sessions[1].Title = long
	canvas, _ := paintAt(state, gfx.Size{Width: 1400, Height: 900})
	var widths []float32
	for _, hit := range canvas.Hits() {
		if hit.Role == gfx.RoleTab && (hit.Label == short || hit.Label == long) {
			widths = append(widths, hit.Bounds.Width)
		}
	}
	if len(widths) != 2 {
		t.Fatalf("pane tab hits = %d, want 2", len(widths))
	}
	if widths[0] != widths[1] {
		t.Fatalf("pane tabs have different widths: %v", widths)
	}
	if widths[0] < 120 || widths[0] > 160 {
		t.Fatalf("pane tab width %v, want one 160px page share", widths[0])
	}
}

func TestContextPanelMaxWidthMatchesMonitor(t *testing.T) {
	if layoutcore.MaxContextWidth != layoutcore.MaxMonitorWidth {
		t.Fatalf("MaxContextWidth = %v, want %v (MaxMonitorWidth)", layoutcore.MaxContextWidth, layoutcore.MaxMonitorWidth)
	}
	state := threeVisiblePaneState(t)
	workspaceID := state.deck.ActiveWorkspace()
	if err := state.deck.SetContext(workspaceID, layoutcore.ContextState{
		Kind:  layoutcore.ContextSFTP,
		Open:  true,
		Width: layoutcore.DefaultContextWidth,
	}); err != nil {
		t.Fatal(err)
	}
	size := gfx.Size{Width: 1800, Height: 900}
	state.Resize(size)
	var canvas gfx.Canvas
	state.Paint(&canvas, size)

	base := state.baseWorkspacePixelBounds(size)
	state.dragContextDivider(gfx.PointerEvent{Viewport: size, X: base.X + 900})
	context, ok := state.deck.Context(workspaceID)
	if !ok {
		t.Fatal("missing workspace context")
	}
	if context.Width != layoutcore.MaxMonitorWidth {
		t.Fatalf("dragged file sidebar width = %v, want %v", context.Width, layoutcore.MaxMonitorWidth)
	}
}

func TestWorkspacePaneSplitterResizesWithKeyboard(t *testing.T) {
	tests := []struct {
		name      string
		axis      layoutcore.Axis
		growKey   gfx.Key
		shrinkKey gfx.Key
	}{
		{name: "horizontal", axis: layoutcore.Horizontal, growKey: gfx.KeyRight, shrinkKey: gfx.KeyLeft},
		{name: "vertical", axis: layoutcore.Vertical, growKey: gfx.KeyDown, shrinkKey: gfx.KeyUp},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, options := newWorld(t)
			state := newTestState(t, options)
			openHost(state)
			openHostInSplit(t, state, 2, test.axis)
			for index := range state.sessions {
				state.sessions[index].term.live = true
			}
			size := gfx.Size{Width: 1200, Height: 800}
			advance := slowLink(state)
			var invalidator app.Invalidator
			view, err := headless.Open(state.WindowConfig(app.Config{
				Title: "Motty", Width: int(size.Width), Height: int(size.Height), Tree: Tree(),
				Paint: state.Paint, OnKey: state.Key, OnPointer: state.Pointer, OnScroll: state.Scroll, OnResize: state.Resize,
				Invalidator: &invalidator,
			}), nil, headless.Options{Scale: 1})
			if err != nil {
				t.Fatal(err)
			}
			defer view.Close()
			driver := view.Driver()

			for _, h := range view.Snapshot().Hits {
				if h.ID == hitAIToggle {
					if err := driver.Click(h.Bounds.X+h.Bounds.Width/2, h.Bounds.Y+h.Bounds.Height/2); err != nil {
						t.Fatal(err)
					}
					break
				}
			}
			if h, ok := hitByIDSnapshot(view.Snapshot().Hits, hitAIInput); ok {
				if err := driver.Click(h.Bounds.X+h.Bounds.Width/2, h.Bounds.Y+h.Bounds.Height/2); err != nil {
					t.Fatal(err)
				}
			}
			dividerID := hitPaneDividerList.At(0)
			focused := false
			for range 20 {
				if err := driver.Key(gfx.KeyTab, gfx.ModifierShift); err != nil {
					t.Fatal(err)
				}
				if view.Snapshot().Focused == dividerID {
					focused = true
					break
				}
			}
			if !focused {
				t.Fatalf("Shift+Tab never focused pane divider %v (last focus %v)", dividerID, view.Snapshot().Focused)
			}

			before := state.PaneSplits(nil)[0].Ratio

			for range 2 {
				if err := driver.KeyDown(test.growKey, ""); err != nil {
					t.Fatal(err)
				}
			}
			afterGrow := state.PaneSplits(nil)[0].Ratio
			if afterGrow <= before {
				t.Fatalf("grow key did not increase ratio: before=%v after=%v", before, afterGrow)
			}
			if saved := newTestState(t, options).PaneSplits(nil)[0].Ratio; saved != before {
				t.Fatalf("a held key already saved ratio %v, want it saved once the keys rest (still %v)", saved, before)
			}
			advance(paneRatioSaveDelay)
			invalidator.Invalidate()
			if err := driver.Pump(); err != nil {
				t.Fatal(err)
			}
			if saved := newTestState(t, options).PaneSplits(nil)[0].Ratio; saved != afterGrow {
				t.Fatalf("the rested keys saved ratio %v, want %v", saved, afterGrow)
			}
			if got := view.Snapshot().Focused; got != dividerID {
				t.Fatalf("focus left divider during keyboard resize: got %v, want %v", got, dividerID)
			}

			if err := driver.Key(test.shrinkKey, 0); err != nil {
				t.Fatal(err)
			}
			afterShrink := state.PaneSplits(nil)[0].Ratio
			if afterShrink >= afterGrow {
				t.Fatalf("shrink key did not decrease ratio: afterGrow=%v afterShrink=%v", afterGrow, afterShrink)
			}

			if err := driver.Key(gfx.KeyEnd, 0); err != nil {
				t.Fatal(err)
			}
			afterEnd := state.PaneSplits(nil)[0].Ratio
			if afterEnd <= afterGrow {
				t.Fatalf("End key did not move splitter to max: afterGrow=%v afterEnd=%v", afterGrow, afterEnd)
			}

			if err := driver.Key(gfx.KeyHome, 0); err != nil {
				t.Fatal(err)
			}
			afterHome := state.PaneSplits(nil)[0].Ratio
			if afterHome >= before {
				t.Fatalf("Home key did not move splitter to min: before=%v afterHome=%v", before, afterHome)
			}

			hit, ok := hitByIDSnapshot(view.Snapshot().Hits, dividerID)
			if !ok {
				t.Fatal("divider hit missing after keyboard resize")
			}
			split := state.PaneSplits(nil)[0]
			bounds := pixelBounds(state.workspacePixelBounds(size), split.Bounds)
			if test.axis == layoutcore.Horizontal {
				want := bounds.X + (bounds.Width-1)*split.Ratio + 0.5
				center := hit.Bounds.X + hit.Bounds.Width/2
				if center < want-0.5 || center > want+0.5 {
					t.Fatalf("horizontal divider centre %v, want seam %v", center, want)
				}
			} else {
				want := bounds.Y + (bounds.Height-1)*split.Ratio + 0.5
				center := hit.Bounds.Y + hit.Bounds.Height/2
				if center < want-0.5 || center > want+0.5 {
					t.Fatalf("vertical divider centre %v, want seam %v", center, want)
				}
			}
			for index := range state.sessions {
				geometry := state.layoutForSession(state.sessions[index].ID)
				cols, rows := state.sessions[index].term.screen.Size()
				if cols != geometry.cols || rows != geometry.rows {
					t.Fatalf("session %d screen=%dx%d geometry=%dx%d", index, cols, rows, geometry.cols, geometry.rows)
				}
			}

			advance(paneRatioSaveDelay)
			invalidator.Invalidate()
			if err := driver.Pump(); err != nil {
				t.Fatal(err)
			}
			restored := newTestState(t, options)
			restoredSplits := restored.PaneSplits(nil)
			if len(restoredSplits) != 1 || restoredSplits[0].Ratio != split.Ratio {
				t.Fatalf("restored splits = %+v, want ratio %v", restoredSplits, split.Ratio)
			}
		})
	}
}

func TestWorkspacePaneSplitterStaysOnSeamWhenCompressed(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	openHost(state)
	openHostInSplit(t, state, 2, layoutcore.Horizontal)

	state.setAIPanelOpen(true)
	size := gfx.Size{Width: 1200, Height: 800}
	state.Resize(size)
	canvas, _ := paintAt(state, size)
	aiDivider := panelHit(t, canvas, hitAIDivider)
	x, y := aiDivider.Bounds.X+aiDivider.Bounds.Width/2, aiDivider.Bounds.Y+100
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Target: hitAIDivider, X: x, Y: y, Viewport: size, Captured: true, Button: gfx.PointerButtonPrimary})
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerMove, Target: hitAIDivider, X: -500, Y: y, Viewport: size, Captured: true, Button: gfx.PointerButtonPrimary})
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerUp, Target: hitAIDivider, X: -500, Y: y, Viewport: size, Captured: true, Button: gfx.PointerButtonPrimary})
	canvas, _ = paintAt(state, size)

	split := state.PaneSplits(nil)[0]
	bounds := pixelBounds(state.workspacePixelBounds(size), split.Bounds)
	if bounds.Width >= minPaneWidth*2+1 {
		t.Fatalf("test setup did not compress workspace below 2*minPaneWidth+1: width=%v", bounds.Width)
	}
	hit := panelHit(t, canvas, hitPaneDividerList.At(0))
	want := bounds.X + (bounds.Width-1)*split.Ratio + 0.5
	center := hit.Bounds.X + hit.Bounds.Width/2
	if center < want-0.5 || center > want+0.5 {
		t.Fatalf("compressed divider centre %v detached from deck seam %v (workspace width=%v)", center, want, bounds.Width)
	}

	if err := state.SetPaneRatio(split.NodeID, 0.25); err != nil {
		t.Fatal(err)
	}
	state.setAIPanelOpen(false)
	narrow := gfx.Size{Width: 640, Height: 800}
	state.Resize(narrow)
	canvas, _ = paintAt(state, narrow)
	split = state.PaneSplits(nil)[0]
	bounds = pixelBounds(state.workspacePixelBounds(narrow), split.Bounds)
	hit = panelHit(t, canvas, hitPaneDividerList.At(0))
	want = bounds.X + (bounds.Width-1)*split.Ratio + 0.5
	center = hit.Bounds.X + hit.Bounds.Width/2
	if center < want-0.5 || center > want+0.5 {
		t.Fatalf("asymmetric divider centre %v detached from deck seam %v (workspace width=%v, ratio=%v)", center, want, bounds.Width, split.Ratio)
	}
}
