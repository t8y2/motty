package workbench

import (
	"slices"
	"testing"

	"motty/internal/i18n"
	"motty/internal/term"
	layoutcore "motty/internal/workspace"
)

func TestWindowTitleFollowsActiveTab(t *testing.T) {
	state := &State{activeSection: sectionTerminal}
	first, firstPane, err := state.deck.Create("Ubuntu")
	if err != nil {
		t.Fatal(err)
	}
	second, secondPane, err := state.deck.Create("Server")
	if err != nil {
		t.Fatal(err)
	}
	state.sessions = []Session{
		{ID: 1, HostID: localHostID, term: newTerminal(80, 24)},
		{ID: 2, term: newTerminal(80, 24)},
	}
	for _, binding := range []struct {
		tab     layoutcore.WorkspaceID
		pane    layoutcore.PaneID
		session layoutcore.SessionID
	}{{first, firstPane, 1}, {second, secondPane, 2}} {
		if err := state.deck.Bind(binding.tab, binding.pane, binding.session); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want string) {
		t.Helper()
		if got := state.WindowTitle("Motty"); got != want {
			t.Fatalf("title = %q, want %q", got, want)
		}
	}
	check("Server - Motty")
	state.deck.ActivateWorkspace(first)
	check("Ubuntu - Motty")
	state.sessions[0].foreground.agent = agentCodex
	check("Codex - Motty")
	state.tabTitleMode = tabTitleTerminal
	state.sessions[0].term.screen.Write([]byte("\x1b]2;project-a\x07"))
	check("project-a - Motty")
	state.sessions[1].term.screen.Write([]byte("\x1b]2;background\x07"))
	check("project-a - Motty")
	state.tabTitleMode = tabTitleDirectory
	state.sessions[0].term.reportedDirectory = term.Cwd{Path: "/home/dev/project"}
	state.sessions[0].term.reportedHome = "/home/dev"
	check("~/project - Motty")
	if err := state.deck.Rename(first, "My workspace"); err != nil {
		t.Fatal(err)
	}
	if err := state.deck.SetNamed(first, true); err != nil {
		t.Fatal(err)
	}
	check("My workspace - Motty")
	state.activeSection = sectionSettings
	check("Motty")
	state.activeSection = sectionTerminal
	state.elevated = true
	state.messages = i18n.For(i18n.English)
	check("My workspace - Motty (" + state.messages.Administrator + ")")
	state.appProtection = &applicationProtection{}
	state.appProtection.locked.Store(true)
	check("Motty (" + state.messages.Administrator + ")")
}

func TestWindowTitleUpdatesOnWakeAndTabClick(t *testing.T) {
	state, _, _, shell := liveSession(t)
	state.tabTitleMode = tabTitleTerminal
	var titles []string
	state.SetWindowTitleControl("Motty", func(title string) error {
		titles = append(titles, title)
		return nil
	})
	first := state.deck.ActiveWorkspace()
	shell.say("\x1b]2;first project\x07")
	state.Wake()
	state.Wake()
	second, _, err := state.deck.Create("Other")
	if err != nil {
		t.Fatal(err)
	}
	state.Wake()
	state.Click(hitTabList.At(int(first)))
	state.Click(hitTabList.At(int(second)))
	want := []string{titles[0], "first project - Motty", "Other - Motty", "first project - Motty", "Other - Motty"}
	if !slices.Equal(titles, want) {
		t.Fatalf("native titles = %q, want %q", titles, want)
	}
}

func TestWindowTitleFollowsActivePaneAndResetsWhenEmpty(t *testing.T) {
	state := &State{activeSection: sectionTerminal, tabTitleMode: tabTitleTerminal}
	tab, first, err := state.deck.Create("Local")
	if err != nil {
		t.Fatal(err)
	}
	second, err := state.deck.Split(tab, first, layoutcore.Horizontal)
	if err != nil {
		t.Fatal(err)
	}
	state.sessions = []Session{
		{ID: 1, term: newTerminal(80, 24)},
		{ID: 2, term: newTerminal(80, 24)},
	}
	if err := state.deck.Bind(tab, first, 1); err != nil {
		t.Fatal(err)
	}
	if err := state.deck.Bind(tab, second, 2); err != nil {
		t.Fatal(err)
	}
	state.sessions[0].term.screen.Write([]byte("\x1b]2;first\x07"))
	state.sessions[1].term.screen.Write([]byte("\x1b]2;second\x07"))
	state.deck.ActivatePane(tab, first)
	if got := state.WindowTitle("Motty"); got != "first - Motty" {
		t.Fatal(got)
	}
	state.deck.ActivatePane(tab, second)
	if got := state.WindowTitle("Motty"); got != "second - Motty" {
		t.Fatal(got)
	}
	if _, err := state.deck.RemoveWorkspace(tab, nil); err != nil {
		t.Fatal(err)
	}
	if got := state.WindowTitle("Motty"); got != "Motty" {
		t.Fatal(got)
	}
}
