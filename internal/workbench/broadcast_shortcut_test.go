package workbench

import (
	"fmt"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/keymap"
	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"
)

func TestOrdinaryTabsShowAndStopTheActiveBroadcast(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	var tabs []layoutcore.WorkspaceID
	for _, name := range []string{"web", "db", "cache"} {
		state.newHostSession(testWorkspaceHost(name, name+".example.com"))
		tabs = append(tabs, state.deck.ActiveWorkspace())
		finishWorkspaceConnection(t, state, world.conns[len(world.conns)-1])
	}
	state.Click(hitBroadcast)
	state.Click(hitBroadcastMenuPanes.At(int(state.activeSessionID))) // leave the cache out
	state.Click(hitBroadcastMenuGo)
	if !state.broadcastAll || state.broadcastMenu.open {
		t.Fatal("could not start a broadcast to the two selected terminals")
	}
	label := fmt.Sprintf(state.messages.WorkspaceHeaderBroadcastingFmt, 2)
	size := gfx.Size{Width: MinimumWindowWidth, Height: MinimumWindowHeight}
	for _, tab := range tabs {
		state.activateWorkspace(tab)
		canvas, texts := paintAt(state, size)
		if !hasText(texts, label) {
			t.Fatalf("ordinary tab %v does not show %q after closing the picker", tab, label)
		}
		hit := panelHit(t, canvas, hitWorkspaceHeaderBroadcast)
		if hit.Bounds.Y+hit.Bounds.Height > windowBarHeight || hit.Bounds.X < 0 ||
			hit.Bounds.X+hit.Bounds.Width > size.Width || hit.Disabled || !hit.Checked ||
			hit.Label != state.messages.Tools.BroadcastStop || hit.Description != label {
			t.Fatalf("unexpected broadcast control in the title bar: %+v", hit)
		}
	}
	view, err := headless.Open(state.WindowConfig(app.Config{Width: MinimumWindowWidth, Height: MinimumWindowHeight,
		Tree: Tree(), Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key, OnResize: state.Resize,
		TextInput: state.TerminalInput}), nil, headless.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	hit, ok := hitByIDSnapshot(view.Snapshot().Hits, hitWorkspaceHeaderBroadcast)
	if !ok {
		t.Fatal("broadcast switch missing from the window")
	}
	if err := view.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if _, texts := paintAt(state, size); state.broadcastOn() || hasText(texts, label) {
		t.Fatal("stopping from the title bar did not clear the broadcast and its indicator")
	}
}

// The broadcast key is the command palette's and the toolbar button's toggle on
// a chord: in a split tab it starts and stops the broadcast, and in a tab that
// cannot broadcast it says why instead of failing silently.
func TestBroadcastShortcutTogglesTheTabsBroadcast(t *testing.T) {
	state, first, second, firstID, secondID := twoPanes(t)
	chord := state.shortcuts.chords.Chord(shortcutBroadcast)
	if !chord.Valid() {
		t.Fatal("broadcast has no default shortcut")
	}

	if result := pressChord(state, chord); !result.Handled || !state.broadcasting(firstID) || !state.broadcasting(secondID) {
		t.Fatalf("shortcut did not start the broadcast: result=%+v broadcast=%v", result, state.broadcastTabs)
	}
	insertText(state, secondID, "ls")
	if first.typed() != "ls" || second.typed() != "ls" {
		t.Fatalf("while broadcasting: first %q, second %q", first.typed(), second.typed())
	}

	if result := pressChord(state, chord); !result.Handled || state.broadcastOn() || state.status != state.messages.Tools.StatusBroadcastOff {
		t.Fatalf("shortcut did not stop the broadcast: result=%+v broadcast=%v status=%q", result, state.broadcastTabs, state.status)
	}
}

func TestBroadcastShortcutInATabWithOnePaneSaysWhyItCannotStart(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	world.connectFirst(t, state)
	state.activeSection = sectionTerminal

	pressChord(state, state.shortcuts.chords.Chord(shortcutBroadcast))
	if state.broadcastOn() || state.status != state.messages.Tools.StatusBroadcastNeedsSplit {
		t.Fatalf("broadcast=%v status=%q", state.broadcastTabs, state.status)
	}
}

// Away from the terminal there is no tab in view to broadcast to, so the press
// is not taken and stays with the page that has the keyboard.
func TestBroadcastShortcutLeavesOtherPagesAlone(t *testing.T) {
	state, _, _, _, _ := twoPanes(t)
	showShortcutSettings(state)
	if result := pressChord(state, state.shortcuts.chords.Chord(shortcutBroadcast)); result.Handled || state.broadcastOn() {
		t.Fatalf("shortcut acted outside the terminal: result=%+v broadcast=%v", result, state.broadcastTabs)
	}
}

// The chord is rebindable and clearable like any built-in one: a cleared
// broadcast key is no longer taken, so the terminal program receives it, and a
// user's existing binding on the new default is never replaced.
func TestBroadcastShortcutCanBeReboundClearedAndNeverTakesAUsersChord(t *testing.T) {
	options := freshOptions(t)
	state := newTestState(t, options)
	showShortcutSettings(state)
	state.Click(hitShortcutRowList.At(int(shortcutBroadcast - 1)))
	if state.modal != modalShortcutCapture || state.shortcutCapture != shortcutBroadcast {
		t.Fatal("the broadcast settings row did not open shortcut capture")
	}
	custom := keymap.Chord{Modifiers: keymap.Primary | gfx.ModifierAlt, Char: 'x'}
	pressChord(state, custom)
	restored := newTestState(t, options)
	if restored.shortcuts.chords.Chord(shortcutBroadcast) != custom {
		t.Fatal("the custom broadcast shortcut was not persisted")
	}
	if got := restored.shortcuts.actionFor(defaultShortcuts().chords.Chord(shortcutBroadcast)); got != shortcutNone {
		t.Fatalf("the old default still runs %v after rebinding", got)
	}

	restored.openShortcutCapture(shortcutBroadcast)
	restored.Click(hitShortcutCaptureDelete)
	restored = newTestState(t, options)
	chord := defaultShortcuts().chords.Chord(shortcutBroadcast)
	if restored.shortcuts.chords.Chord(shortcutBroadcast).Valid() {
		t.Fatal("a cleared broadcast shortcut returned after restarting")
	}
	restored.activeSection = sectionTerminal
	if result := pressChord(restored, chord); result.Handled {
		t.Fatal("a cleared broadcast shortcut still took the key from the terminal")
	}

	taken := restoreShortcuts([]savedShortcut{
		{Action: "find", Key: string(chord.Char), Modifiers: uint8(chord.Modifiers)},
	})
	if taken.chords.Chord(shortcutFind) != chord || taken.chords.Chord(shortcutBroadcast).Valid() {
		t.Fatal("the new default replaced a chord the user had already bound")
	}
}

// A broadcast to all tabs is for servers that were opened one tab each: typing
// into any of them reaches every connected terminal, and it survives moving
// between the tabs, which a broadcast of one tab does not.
func TestBroadcastToAllTabsReachesEveryTabAndSurvivesSwitchingTabs(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	var ids []layoutcore.WorkspaceID
	var sessions [][]Session
	for _, host := range []Host{testWorkspaceHost("web", "web.example.com"), testWorkspaceHost("db", "db.example.com")} {
		workspaceID, launched, err := state.launchWorkspace(WorkspaceLaunchPlan{Hosts: []Host{host}, Layout: layoutcore.GridSpec(1)}, host.Label)
		if err != nil {
			t.Fatal(err)
		}
		ids, sessions = append(ids, workspaceID), append(sessions, launched)
	}
	for index := range world.conns {
		world.conns[index].set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	}
	state.Wake()
	for _, launched := range sessions {
		session, _ := state.sessionByIDPointer(launched[0].ID)
		session.term.live = true
	}
	web, db := world.conns[0].shell(t), world.conns[1].shell(t)
	state.activateWorkspace(ids[1])
	state.activeSection = sectionTerminal

	if result := pressChord(state, state.shortcuts.chords.Chord(shortcutBroadcastAll)); !result.Handled || !state.broadcastAll {
		t.Fatalf("shortcut did not start the broadcast: result=%+v status=%q", result, state.status)
	}
	insertText(state, sessions[1][0].ID, "uptime")
	if web.typed() != "uptime" || db.typed() != "uptime" {
		t.Fatalf("typed into one tab: web %q, db %q", web.typed(), db.typed())
	}

	state.activateWorkspace(ids[0])
	insertText(state, sessions[0][0].ID, "!")
	if !state.broadcastAll || web.typed() != "uptime!" || db.typed() != "uptime!" {
		t.Fatalf("after switching tabs: on=%v web %q, db %q", state.broadcastAll, web.typed(), db.typed())
	}

	state.Click(hitBroadcastTab)
	insertText(state, sessions[0][0].ID, "x")
	if state.broadcastAll || db.typed() != "uptime!" {
		t.Fatalf("after stopping: on=%v db %q", state.broadcastAll, db.typed())
	}
}

// Anything that changes who a keystroke would reach ends the broadcast, as it
// does for one tab.
func TestBroadcastToAllTabsStopsWhenAConnectionStarts(t *testing.T) {
	state, _, _, firstID, _ := twoPanes(t)
	state.toggleBroadcastAll()
	if !state.broadcastAll {
		t.Fatalf("broadcast did not start: %q", state.status)
	}
	session, _ := state.sessionByIDPointer(firstID)
	state.startConnectionMode(session, session.host, false)
	if state.broadcastAll {
		t.Fatal("broadcast kept running while a connection restarted")
	}
}

// The toolbar's broadcast button opens a list of panes to tick, and the
// broadcast reaches only the ticked ones.
func TestBroadcastButtonLetsTheUserPickPanes(t *testing.T) {
	state, _, _, firstID, secondID := twoPanes(t)
	state.Click(hitBroadcast)
	if !state.broadcastMenu.open || state.broadcastOn() {
		t.Fatalf("button: menu open=%v, broadcast on=%v; want the list and no broadcast yet", state.broadcastMenu.open, state.broadcastOn())
	}
	state.Click(hitBroadcastMenuSwitch)
	if state.broadcastMenu.open {
		t.Fatal("starting left the list open")
	}
	if !state.broadcastOn() || !state.broadcasting(firstID) || !state.broadcasting(secondID) {
		t.Fatalf("start over the ticked panes: status %q", state.status)
	}
	state.Click(hitBroadcast)
	state.Click(hitBroadcastMenuGo)
	if state.broadcastOn() {
		t.Fatal("stop left the broadcast on")
	}
}

// A pane left unticked in the list is not broadcast to.
func TestBroadcastReachesOnlyTheTickedPanes(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	var ids []layoutcore.WorkspaceID
	var first []Session
	for index, host := range []Host{testWorkspaceHost("web", "web.example.com"), testWorkspaceHost("db", "db.example.com"), testWorkspaceHost("cache", "cache.example.com")} {
		workspaceID, launched, err := state.launchWorkspace(WorkspaceLaunchPlan{Hosts: []Host{host}, Layout: layoutcore.GridSpec(1)}, host.Label)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, workspaceID)
		if index == 0 {
			first = launched
		}
	}
	for index := range world.conns {
		world.conns[index].set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	}
	state.Wake()
	for index := range state.sessions {
		state.sessions[index].term.live = true
	}
	web, db, cache := world.conns[0].shell(t), world.conns[1].shell(t), world.conns[2].shell(t)
	state.activateWorkspace(ids[0])
	state.activeSection = sectionTerminal

	cacheSession := uint32(state.deck.Panes(ids[2], nil)[0].SessionID)
	state.Click(hitBroadcast)
	state.Click(hitBroadcastMenuPanes.At(int(cacheSession))) // untick the third pane
	state.Click(hitBroadcastMenuGo)
	insertText(state, first[0].ID, "ls")
	if web.typed() != "ls" || db.typed() != "ls" || cache.typed() != "" {
		t.Fatalf("web %q, db %q, cache %q; want the unticked pane left alone", web.typed(), db.typed(), cache.typed())
	}
	// Typing into an unticked pane must not broadcast to the ticked ones either.
	insertText(state, cacheSession, "id")
	if web.typed() != "ls" || db.typed() != "ls" || cache.typed() != "id" {
		t.Fatalf("typing into unticked pane leaked: web %q, db %q, cache %q", web.typed(), db.typed(), cache.typed())
	}

	// "This tab" ticks only its pane, "All tabs" every pane of the window.
	state.Click(hitBroadcast)
	state.Click(hitBroadcastMenuGo) // stop
	state.Click(hitBroadcast)
	state.Click(hitBroadcastMenuCurrent)
	if len(state.broadcastMenu.picked) != 1 || state.broadcastMenu.picked[0] != first[0].ID {
		t.Fatalf("this tab picked %v", state.broadcastMenu.picked)
	}
	state.Click(hitBroadcastMenuAll)
	if len(state.broadcastMenu.picked) != len(state.sessions) {
		t.Fatalf("all tabs picked %v", state.broadcastMenu.picked)
	}
}

// Clicking radio or checkbox rows in the toolbar's broadcast popover must leave
// the popover open so the user can change the selection before starting.
func TestHeadlessBroadcastMenuStaysOpenWhilePickingPanes(t *testing.T) {
	world, options := newWorld(t)
	var invalidator app.Invalidator
	options.Invalidate = invalidator.Invalidate
	state := newTestState(t, options)
	var ids []layoutcore.WorkspaceID
	var sessions [][]Session
	for _, host := range []Host{
		testWorkspaceHost("web", "web.example.com"),
		testWorkspaceHost("db", "db.example.com"),
		testWorkspaceHost("cache", "cache.example.com"),
	} {
		workspaceID, launched, err := state.launchWorkspace(WorkspaceLaunchPlan{Hosts: []Host{host}, Layout: layoutcore.GridSpec(1)}, host.Label)
		if err != nil {
			t.Fatal(err)
		}
		ids, sessions = append(ids, workspaceID), append(sessions, launched)
	}
	for index := range world.conns {
		world.conns[index].set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	}
	state.Wake()
	for _, launched := range sessions {
		session, _ := state.sessionByIDPointer(launched[0].ID)
		session.term.live = true
	}
	web, db, cache := world.conns[0].shell(t), world.conns[1].shell(t), world.conns[2].shell(t)
	state.activateWorkspace(ids[0])
	state.activeSection = sectionTerminal

	view, err := headless.Open(app.Config{
		Title: "broadcast menu", Width: 1400, Height: 900, Tree: Tree(),
		Paint: state.Paint, TextInput: func(context app.TextInputContext) *app.TextInput {
			if context.Terminal {
				return state.TerminalInput(context)
			}
			return nil
		},
		OnPointer: state.Pointer, OnKey: state.Key, OnShortcut: state.Shortcut,
		OnResize: state.Resize, Invalidator: &invalidator, OnWake: state.Wake,
	}, nil, headless.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()

	clickID := func(id gfx.ID) {
		t.Helper()
		hit, ok := hitByIDSnapshot(view.Snapshot().Hits, id)
		if !ok || hit.Block || hit.Disabled {
			t.Fatalf("control %d is not clickable: %+v", id, hit)
		}
		if err := view.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := view.Wait(100 * time.Millisecond); err != nil {
			t.Fatal(err)
		}
	}
	clickMenuItem := func(label string) gfx.Hit {
		t.Helper()
		hits := view.Snapshot().Hits
		for index := len(hits) - 1; index >= 0; index-- {
			hit := hits[index]
			if hit.Role != gfx.RoleMenuItem || hit.Label != label || hit.Block || hit.Disabled {
				continue
			}
			if err := view.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
				t.Fatal(err)
			}
			if err := view.Wait(100 * time.Millisecond); err != nil {
				t.Fatal(err)
			}
			return hit
		}
		t.Fatalf("no painted menu item named %q", label)
		return gfx.Hit{}
	}

	m := state.messages.Tools
	clickSwitch := func(label string) {
		t.Helper()
		hits := view.Snapshot().Hits
		for index := len(hits) - 1; index >= 0; index-- {
			hit := hits[index]
			if hit.Role != gfx.RoleSwitch || hit.Label != label || hit.Block || hit.Disabled {
				continue
			}
			if err := view.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
				t.Fatal(err)
			}
			if err := view.Wait(100 * time.Millisecond); err != nil {
				t.Fatal(err)
			}
			return
		}
		t.Fatalf("no switch named %q", label)
	}
	cacheSession, _ := state.sessionByIDPointer(sessions[2][0].ID)
	clickID(hitBroadcast)
	if !state.broadcastMenu.open || len(state.broadcastMenu.picked) != len(state.sessions) {
		t.Fatalf("open: open=%v picked=%v", state.broadcastMenu.open, state.broadcastMenu.picked)
	}

	clickMenuItem(m.BroadcastScopeTab)
	if !state.broadcastMenu.open {
		t.Fatal("clicking This tab closed the broadcast menu")
	}
	if len(state.broadcastMenu.picked) != 1 || state.broadcastMenu.picked[0] != sessions[0][0].ID {
		t.Fatalf("after clicking This tab: picked=%v", state.broadcastMenu.picked)
	}

	clickMenuItem(m.BroadcastScopeAll)
	if !state.broadcastMenu.open {
		t.Fatal("clicking All tabs closed the broadcast menu")
	}
	if len(state.broadcastMenu.picked) != len(state.sessions) {
		t.Fatalf("after clicking All tabs: picked=%v", state.broadcastMenu.picked)
	}

	clickMenuItem(state.broadcastPaneLabel(cacheSession))
	if !state.broadcastMenu.open {
		t.Fatal("unticking a pane checkbox closed the broadcast menu")
	}
	if len(state.broadcastMenu.picked) != 2 || state.broadcasting(sessions[2][0].ID) {
		t.Fatalf("after unticking the third pane: picked=%v", state.broadcastMenu.picked)
	}

	clickSwitch(m.BroadcastTip)
	if state.broadcastMenu.open || !state.broadcastOn() {
		t.Fatalf("after the broadcast switch: open=%v broadcastOn=%v", state.broadcastMenu.open, state.broadcastOn())
	}

	insertText(state, sessions[0][0].ID, "ls")
	if web.typed() != "ls" || db.typed() != "ls" || cache.typed() != "" {
		t.Fatalf("after starting over picked panes: web=%q db=%q cache=%q", web.typed(), db.typed(), cache.typed())
	}
}

func TestBroadcastMenuReflectsSingleTabBroadcast(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	var ids []layoutcore.WorkspaceID
	for _, host := range []Host{testWorkspaceHost("web", "web.example.com"), testWorkspaceHost("db", "db.example.com")} {
		workspaceID, _, err := state.launchWorkspace(WorkspaceLaunchPlan{Hosts: []Host{host}, Layout: layoutcore.GridSpec(1)}, host.Label)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, workspaceID)
	}
	for index := range world.conns {
		world.conns[index].set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	}
	state.Wake()
	for index := range state.sessions {
		state.sessions[index].term.live = true
	}
	state.activateWorkspace(ids[0])
	state.activeSection = sectionTerminal
	state.setTabBroadcast(ids[0], true)

	state.Click(hitBroadcast)
	pane := uint32(state.deck.Panes(ids[0], nil)[0].SessionID)
	if len(state.broadcastMenu.picked) != 1 || state.broadcastMenu.picked[0] != pane {
		t.Fatalf("single-tab broadcast menu picked=%v, want [%d]", state.broadcastMenu.picked, pane)
	}
}

// A split tab is broadcast to pane by pane: the picker lists its panes, and the
// ones left unticked keep what is typed to themselves (issue #2143).
func TestBroadcastPicksPanesOfASplitTab(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	_, sessions, err := state.launchWorkspace(WorkspaceLaunchPlan{
		Hosts: []Host{
			testWorkspaceHost("kylin102", "10.0.1.102"),
			testWorkspaceHost("kylin100", "10.0.1.100"),
			testWorkspaceHost("other", "10.133.133.14"),
		},
		Layout: layoutcore.GridSpec(3),
	}, "split")
	if err != nil {
		t.Fatal(err)
	}
	for index := range world.conns {
		world.conns[index].set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	}
	state.Wake()
	for index := range state.sessions {
		state.sessions[index].term.live = true
	}
	state.activeSection = sectionTerminal

	state.Click(hitBroadcast)
	if got := len(state.broadcastMenu.picked); got != 3 {
		t.Fatalf("the picker listed %d panes of the split tab, want 3", got)
	}
	state.Click(hitBroadcastMenuPanes.At(int(sessions[1].ID)))
	state.Click(hitBroadcastMenuGo)
	if !state.broadcastOn() {
		t.Fatalf("the broadcast did not start: %q", state.status)
	}

	insertText(state, sessions[0].ID, "uptime")
	for index, launched := range sessions {
		session, _ := state.sessionByIDPointer(launched.ID)
		want := "uptime"
		if index == 1 {
			want = ""
		}
		if got := session.term.shell.(*fakeShell).typed(); got != want {
			t.Fatalf("pane %d received %q, want %q", index, got, want)
		}
	}
}

// Choosing "This tab" in the toolbar broadcast popover must create a tab-scoped
// broadcast so two split tabs can keep independent broadcasts across tab switches
// without leaking indicators or overwriting each other.
func TestBroadcastMenuThisTabStaysScopedAndSurvivesTabSwitches(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)

	ws1, s1, err := state.launchWorkspace(WorkspaceLaunchPlan{
		Hosts:  []Host{testWorkspaceHost("test-a", "10.0.0.1"), testWorkspaceHost("test-b", "10.0.0.2")},
		Layout: layoutcore.GridSpec(2),
	}, "test")
	if err != nil {
		t.Fatal(err)
	}
	ws2, s2, err := state.launchWorkspace(WorkspaceLaunchPlan{
		Hosts:  []Host{testWorkspaceHost("ali-a", "10.0.0.3"), testWorkspaceHost("ali-b", "10.0.0.4")},
		Layout: layoutcore.GridSpec(2),
	}, "aliyun")
	if err != nil {
		t.Fatal(err)
	}
	for index := range world.conns {
		world.conns[index].set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	}
	state.Wake()
	for index := range state.sessions {
		state.sessions[index].term.live = true
	}

	// Start "This tab" broadcast on ws1 via the toolbar popover.
	if !state.activateWorkspace(ws1) {
		t.Fatal("activate ws1")
	}
	state.activeSection = sectionTerminal
	state.Click(hitBroadcast)
	state.Click(hitBroadcastMenuCurrent)
	state.Click(hitBroadcastMenuSwitch)
	if state.broadcastAll || !state.tabBroadcasting(ws1) || !state.broadcasting(s1[0].ID) || !state.broadcasting(s1[1].ID) {
		t.Fatalf("ws1 this-tab menu did not start tab broadcast: all=%v tabs=%v", state.broadcastAll, state.broadcastTabs)
	}

	// Switch to ws2: ws2 must not show ws1's broadcast, and starting "This tab" on ws2 keeps ws1's broadcast.
	if !state.activateWorkspace(ws2) {
		t.Fatal("activate ws2")
	}
	if state.broadcastOn() || state.activeBroadcastLabel() != "" {
		t.Fatalf("ws2 showed ws1 broadcast: on=%v label=%q", state.broadcastOn(), state.activeBroadcastLabel())
	}
	state.Click(hitBroadcast)
	state.Click(hitBroadcastMenuCurrent)
	state.Click(hitBroadcastMenuSwitch)
	if state.broadcastAll || !state.tabBroadcasting(ws1) || !state.tabBroadcasting(ws2) {
		t.Fatalf("starting ws2 this-tab broadcast broke ws1: all=%v tabs=%v", state.broadcastAll, state.broadcastTabs)
	}

	// Switch back to ws1: ws1 must still be broadcasting to both of its panes.
	if !state.activateWorkspace(ws1) {
		t.Fatal("return to ws1")
	}
	if !state.broadcastOn() || !state.broadcasting(s1[0].ID) || !state.broadcasting(s1[1].ID) {
		t.Fatalf("ws1 lost broadcast after returning from ws2: all=%v tabs=%v", state.broadcastAll, state.broadcastTabs)
	}
	insertText(state, s1[0].ID, "cd ..")
	p1a, _ := state.sessionByIDPointer(s1[0].ID)
	p1b, _ := state.sessionByIDPointer(s1[1].ID)
	p2a, _ := state.sessionByIDPointer(s2[0].ID)
	p2b, _ := state.sessionByIDPointer(s2[1].ID)
	if p1a.term.shell.(*fakeShell).typed() != "cd .." || p1b.term.shell.(*fakeShell).typed() != "cd .." {
		t.Fatalf("ws1 broadcast after return: a=%q b=%q", p1a.term.shell.(*fakeShell).typed(), p1b.term.shell.(*fakeShell).typed())
	}
	if p2a.term.shell.(*fakeShell).typed() != "" || p2b.term.shell.(*fakeShell).typed() != "" {
		t.Fatalf("ws1 broadcast leaked into ws2: a=%q b=%q", p2a.term.shell.(*fakeShell).typed(), p2b.term.shell.(*fakeShell).typed())
	}
}
