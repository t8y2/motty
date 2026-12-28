package workbench

import (
	"slices"
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"motty/internal/term"
)

func TestQuickSaveDraftNeverSends(t *testing.T) {
	state, peer, shell := twoLivePanes(t)
	state.toggleBroadcast()
	state.commands.shown = true
	s := state.composerSession()
	state.loadCommandDraft(s, "  df -h /\nfree -h ")
	driver := paneDriver(t, state, gfx.Size{Width: 1040, Height: 640})
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	click := func(id gfx.ID) {
		t.Helper()
		check(driver.Paint())
		b := hitOf(t, driver, id).Bounds
		check(driver.Click(b.X+b.Width/2, b.Y+b.Height/2))
		check(driver.Paint())
	}
	before, other := shell.typed(), peer.typed()
	click(hitComposeSave)
	d := &state.snippets.quickSaveDialog
	if state.modal != modalQuickSave || d.name.Text() != "df -h /" || d.command.Text() != s.term.commandDraft.Text() {
		t.Fatalf("modal %d, name %q, command %q", state.modal, d.name.Text(), d.command.Text())
	}
	check(driver.Key(gfx.KeyEscape, 0))
	check(driver.Paint())
	if state.modal != modalNone || len(state.snippets.list) != 0 || d.command.Text() != "" {
		t.Fatal("cancel retained a draft or created a command")
	}
	click(hitComposeSave)
	check(driver.Type("主机概览"))
	d.group = "Ops / Linux"
	d.run = false
	click(hitQuickConfirm)
	if state.modal != modalNone || len(state.snippets.list) != 1 {
		t.Fatalf("save failed: %q", d.problem)
	}
	got := state.snippets.list[0]
	if got.Name != "主机概览" || got.Command != "  df -h /\nfree -h " || got.Group != "Ops/Linux" || got.BoundHost != "" || got.Run {
		t.Fatalf("saved %+v", got)
	}
	if s.term.commandDraft.Text() != got.Command || shell.typed() != before || peer.typed() != other {
		t.Fatal("save changed the source or sent input")
	}
	check(driver.Type("!"))
	if !strings.Contains(s.term.commandDraft.Text(), "!") || shell.typed() != before || peer.typed() != other {
		t.Fatal("focus did not return to the draft")
	}
	again := newTestState(t, state.options)
	if len(again.snippets.list) != 1 || again.snippets.list[0].Command != got.Command || again.snippets.list[0].Group != "Ops/Linux" {
		t.Fatalf("reopened %+v", again.snippets.list)
	}
}

func TestQuickSaveSelectionRetry(t *testing.T) {
	state, _, _, shell := liveSession(t)
	s := state.composerSession()
	before := shell.typed()
	shell.say("echo first\r\necho next")
	state.Wake()
	screen := s.term.screen
	s.term.selection.selectRange(screen.PointAt(term.Position{}), screen.PointAt(term.Position{Row: 1, Column: 9}))
	state.openTerminalMenu(s)
	state.terminalMenu.open = false
	state.chooseTerminalMenu(hitTerminalMenuQuickSave)
	d := &state.snippets.quickSaveDialog
	if state.modal != modalQuickSave || d.command.Text() != "echo first\necho next" || d.name.Text() != "echo first" {
		t.Fatalf("selection: %q; name %q", d.command.Text(), d.name.Text())
	}
	d.name.SetText(" ")
	state.clickQuickSaveDialog(hitQuickConfirm)
	if d.problem != state.messages.Tools.SnippetErrorName {
		t.Fatalf("validation %q", d.problem)
	}
	d.name.SetText("检查")
	d.command.SetText(" \n")
	state.clickQuickSaveDialog(hitQuickConfirm)
	if d.problem != state.messages.Tools.SnippetErrorCommand {
		t.Fatalf("validation %q", d.problem)
	}
	d.command.SetText("echo first\r\necho next\x03")
	d.group = "Ops"
	state.pauseSave++
	state.clickQuickSaveDialog(hitQuickConfirm)
	state.pauseSave--
	if len(state.snippets.list) != 0 || state.modal != modalQuickSave || d.problem == "" || d.name.Text() != "检查" || state.hasCommandGroup("Ops") {
		t.Fatal("failed save lost input or left an unpersisted entry")
	}
	state.clickQuickSaveDialog(hitQuickConfirm)
	if len(state.snippets.list) != 1 || state.snippets.list[0].Command != "echo first\necho next" || shell.typed() != before {
		t.Fatalf("retry %+v, shell %q", state.snippets.list, shell.typed())
	}
	s.term.draftField().SetText("pwd")
	s.term.commandDraft.GetEditor().SetMarkedText("候选", text.Range{})
	state.openQuickSave(s, s.term.commandDraft.Text(), true)
	if state.modal != modalNone {
		t.Fatal("opened with uncommitted input")
	}
}

func TestCommandHostGroupPersistence(t *testing.T) {
	state, _, _ := twoLivePanes(t)
	state.commands.shown = true
	s := state.composerSession()
	id := s.savedCatalogID()
	if id == "" || len(state.sessions) != 2 {
		t.Fatal("need two saved sessions")
	}
	state.snippets.list = []snippet{
		{Name: "pwd", Command: "pwd"},
		{Name: "ops", Command: "uptime", Group: "Ops"},
		{Name: "disk", Command: "df", Group: "Ops/Linux"},
		{Name: "cpu", Command: "top", Group: "Ops/Linux/Nested"},
		{Name: "ping", Command: "ping", Group: "Network"},
	}
	state.refreshSnippets()
	state.commands.hiddenGroups = map[string]bool{"ops": true}
	state.commands.collapsedGroups = map[string]bool{"ops": true}
	want := func(indices ...int) {
		t.Helper()
		if got := state.commandDisplayOrder(); !slices.Equal(got, indices) {
			t.Fatalf("order %v want %v, defaults %v", got, indices, state.commands.hostGroups)
		}
	}
	state.setCommandHostGroup(id, "Ops/Linux")
	for _, sort := range []commandsSort{commandsSortCustom, commandsSortCreated, commandsSortName} {
		state.commands.sort = sort
		want(2, 3)
		if sections := state.commandSections(); sections[0].ancestorCollapsed || sections[0].depth != 0 {
			t.Fatalf("selected subtree lost behind its hidden parent: %+v", sections)
		}
	}
	state.commands.sort = commandsSortCustom
	state.clickCommandsDrawer(hitCommandsGroupAll)
	want(4, 1, 2, 3, 0)
	state.clickCommandsDrawer(hitCommandsGroupNone)
	want()
	state.toggleCommandGroupVisible("Network")
	want(4)
	if len(state.commands.hiddenGroups) != 1 || !state.commands.hiddenGroups["ops"] {
		t.Fatal("temporary filter mutated global preferences")
	}
	first := &state.sessions[0]
	if !state.ActivatePane(first.ID) {
		t.Fatal("switch pane")
	}
	want(4, 0)
	if !state.ActivatePane(s.ID) {
		t.Fatal("switch back")
	}
	want(4)
	if !state.saveResult() {
		t.Fatal("save")
	}
	reopened := newTestState(t, state.options)
	if reopened.commands.hostGroups[id] != "Ops/Linux" || !reopened.commands.hiddenGroups["ops"] {
		t.Fatalf("reopen %v %v", reopened.commands.hostGroups, reopened.commands.hiddenGroups)
	}
	state.setCommandHostGroup(id, "Ops/Linux")
	want(2, 3)
	if !state.renameSnippetGroup("Ops", "Servers", "") {
		t.Fatal("rename")
	}
	if state.commands.hostGroups[id] != "Servers/Linux" {
		t.Fatal("lost default during rename")
	}
	want(2, 3)
	state.openQuickSave(s, "ls", false)
	if state.snippets.quickSaveDialog.group != "Servers/Linux" {
		t.Fatal("wrong suggested group")
	}
	state.closeModal()
	state.deleteSnippetGroup("Servers/Linux")
	if state.commands.hostGroups[id] != "" || state.activeCommandFilter() != nil {
		t.Fatal("deleted group still filters commands")
	}
	state.setCommandHostGroup(id, "Network")
	want(4)
	state.setCommandHostGroup(id, "")
	if state.activeCommandFilter() != nil || !state.commands.hiddenGroups["servers"] {
		t.Fatal("did not restore global filter")
	}
}

func TestCommandHostGroupDuplicateTab(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	state.hosts[0].ShareTabs = true
	world.connectFirst(t, state)
	source := state.deck.ActiveWorkspace()
	s, _ := state.tabSessionForWorkspace(source)
	id := s.savedCatalogID()
	state.snippets.list = []snippet{{Name: "pwd", Command: "pwd"}, {Name: "time", Command: "date", Group: "Ops"}}
	state.refreshSnippets()
	state.setCommandHostGroup(id, "Ops")
	state.toggleCommandGroupVisible("")
	if !state.commandGroupVisible("") || !state.duplicateTab(source) {
		t.Fatal("could not duplicate with temporary filter")
	}
	copyTab, ok := state.tabSessionForWorkspace(state.deck.ActiveWorkspace())
	if !ok || copyTab.savedCatalogID() != id || state.commandGroupVisible("") || !state.commandGroupVisible("Ops") {
		t.Fatal("new tab did not start at the host default")
	}
	waitUntil(t, state, "duplicate shell", func() bool { return copyTab.term.shell != nil })
	if !state.ActivatePane(s.ID) || !state.commandGroupVisible("") {
		t.Fatal("original tab lost temporary filter")
	}
	state.pauseSave++
	state.setCommandHostGroup(id, "")
	state.pauseSave--
	if state.commands.hostGroups[id] != "Ops" {
		t.Fatal("unsaved change replaced default")
	}
}

func TestQuickSaveRevealsOffscreenChip(t *testing.T) {
	for _, layout := range []struct {
		placement commandsPlacement
		rows      int
	}{
		{commandsPlacementSide, 1}, {commandsPlacementBottom, 1}, {commandsPlacementBottom, 2},
	} {
		state, _, _, shell := liveSession(t)
		state.commands.shown = true
		state.commands.placement = layout.placement
		state.commands.rows = layout.rows
		state.commands.sort = commandsSortCustom
		for range 40 {
			state.snippets.list = append(state.snippets.list, snippet{Name: "check disk", Command: "df -h", Group: "Ops"})
		}
		state.refreshSnippets()
		state.setCommandHostGroup(state.commandHostID(), "Ops")
		before := shell.typed()
		driver := paneDriver(t, state, gfx.Size{Width: 920, Height: 600})
		if err := driver.Paint(); err != nil {
			t.Fatal(err)
		}
		state.openQuickSave(state.composerSession(), "uptime", false)
		state.clickQuickSaveDialog(hitQuickConfirm)
		if err := driver.Paint(); err != nil {
			t.Fatal(err)
		}
		hitOf(t, driver, hitCommandsTag.At(40))
		if state.commands.offset <= 0 || state.commands.highlightID != state.snippets.list[40].recordID || shell.typed() != before {
			t.Fatalf("layout %+v did not reveal saved command", layout)
		}
		state.commands.offset = 0
		if err := driver.Paint(); err != nil {
			t.Fatal(err)
		}
		if state.commands.offset != 0 {
			t.Fatal("reveal kept stealing the scroll")
		}
	}
}
