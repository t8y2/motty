package workbench

import (
	"testing"

	layoutcore "motty/internal/workspace"
)

func TestSessionNamesMatchTabsAndMentions(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	state.numberDuplicateTabs = true
	host := state.hosts[0]
	mentions := []string{host.Label, host.Label + "-2", host.Label + "-3"}
	for index, mention := range mentions {
		session := state.newHostSession(host)
		if session == nil || session.Title != mentions[index] {
			t.Fatalf("session %d = %+v, want the numbered name %s", index, session, mentions[index])
		}
		if session.Mention != mention {
			t.Fatalf("session %d @ name = %q, want %q", index, session.Mention, mention)
		}
		workspace, _, _ := state.deck.PaneForSession(layoutcore.SessionID(session.ID))
		tab, _ := state.workspaceTab(workspace)
		if state.workspaceTabs[tab].Title != mentions[index] {
			t.Fatalf("tab and session differ: %q / %q", state.workspaceTabs[tab].Title, mentions[index])
		}
	}
	names := state.mentionNames(nil)
	if len(names) != 3 {
		t.Fatalf("mention count = %d", len(names))
	}
	for index, name := range names {
		if name.title != state.sessions[index].Title || name.name != mentions[index] {
			t.Fatalf("mention %d = %+v, want %q @%s", index, name, state.sessions[index].Title, mentions[index])
		}
	}
	last := state.sessions[2].ID
	state.closeSession(state.sessions[0].ID)
	if session, _ := state.sessionByIDPointer(last); session.Title != host.Label+"-3" || session.Mention != host.Label+"-3" {
		t.Fatal("closing a sibling changed a session's name or @ name")
	}
}

func TestOpeningTheSameHostKeepsTitlesAndRenameAllowsDuplicates(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	host := state.hosts[0]
	firstID := state.newHostSession(host).ID
	secondID := state.newHostSession(host).ID
	first, _ := state.sessionByIDPointer(firstID)
	second, _ := state.sessionByIDPointer(secondID)
	if first.Title != host.Label || second.Title != host.Label {
		t.Fatalf("auto titles = %q, %q, want %q twice", first.Title, second.Title, host.Label)
	}
	if first.Mention == second.Mention {
		t.Fatalf("sessions with the same title share the @ name %q", first.Mention)
	}
	state.renameSession(second, "renamed")
	state.renameSession(first, "renamed")
	if first.Title != "renamed" || second.Title != "renamed" {
		t.Fatalf("explicit renames = %q, %q, want duplicate names", first.Title, second.Title)
	}
	if first.Mention == second.Mention {
		t.Fatalf("duplicate titles share the @ name %q", first.Mention)
	}
}

func TestDuplicateTabNumberSettingOnlyAffectsNewNames(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	host := state.hosts[0]
	firstID := state.newHostSession(host).ID
	secondID := state.newHostSession(host).ID
	state.Click(hitSettings)
	state.Click(hitSettingsNumberDuplicateTabs)
	if !state.numberDuplicateTabs {
		t.Fatal("duplicate tab numbering did not turn on")
	}
	first, _ := state.sessionByIDPointer(firstID)
	second, _ := state.sessionByIDPointer(secondID)
	if first.Title != host.Label || second.Title != host.Label {
		t.Fatal("enabling numbering renamed existing tabs")
	}
	thirdID := state.newHostSession(host).ID
	third, _ := state.sessionByIDPointer(thirdID)
	if third.Title != host.Label+"-2" {
		t.Fatalf("new title = %q, want %q", third.Title, host.Label+"-2")
	}
	state.closeSession(firstID)
	third, _ = state.sessionByIDPointer(thirdID)
	if third.Title != host.Label+"-2" {
		t.Fatal("closing a sibling renamed the numbered tab")
	}
	restored := newTestState(t, options)
	t.Cleanup(restored.Close)
	if !restored.numberDuplicateTabs {
		t.Fatal("duplicate tab numbering did not persist")
	}
	restored.Click(hitSettings)
	restored.Click(hitSettingsNumberDuplicateTabs)
	for _, session := range restored.sessions {
		if session.Title != host.Label && session.Title != host.Label+"-2" {
			t.Fatalf("restored or disabling numbering changed a title: %q", session.Title)
		}
	}
	if next := restored.newHostSession(host); next.Title != host.Label {
		t.Fatalf("new title after disabling numbering = %q", next.Title)
	}
}

func TestDuplicateTabNumberingDoesNotUseMentionNormalization(t *testing.T) {
	state := State{numberDuplicateTabs: true, sessions: []Session{{ID: 1, Title: "Prod DB", Mention: "Prod-DB"}}}
	if title := state.autoSessionTitle("Prod-DB"); title != "Prod-DB" {
		t.Fatalf("a distinct title was numbered because its mention collides: %q", title)
	}
}

func TestSessionNameCollisionRenameAndRestore(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	first := state.newHostSession(state.hosts[0]).ID
	second := state.newHostSession(state.hosts[0]).ID
	a, _ := state.sessionByIDPointer(first)
	b, _ := state.sessionByIDPointer(second)
	state.renameSession(a, "Prod DB")
	state.renameSession(b, "Prod-DB") // @ token normalization must also be unique
	if b.Title != "Prod-DB" || b.Mention != "Prod-DB-2" {
		t.Fatalf("normalized collision = %q @%q", b.Title, b.Mention)
	}
	workspace, _, _ := state.deck.PaneForSession(layoutcore.SessionID(second))
	state.rebuildTabOptions()
	state.beginTabInline(workspace)
	state.tabInline.editor.Insert("Prod DB")
	state.commitTabInline()
	if b.Title != "Prod DB" || b.Mention != "Prod-DB-2" {
		t.Fatalf("tab rename or mention changed: %q @%q", b.Title, b.Mention)
	}
	state.save()
	restored := newTestState(t, options)
	t.Cleanup(restored.Close)
	if len(restored.sessions) != 2 || restored.sessions[0].Title != "Prod DB" || restored.sessions[1].Title != "Prod DB" {
		t.Fatalf("restored names = %+v", restored.sessions)
	}
	if restored.sessions[0].Mention != "Prod-DB" || restored.sessions[1].Mention != "Prod-DB-2" {
		t.Fatalf("restored mentions = %+v", restored.sessions)
	}
	for _, session := range restored.sessions {
		workspace, _, _ := restored.deck.PaneForSession(layoutcore.SessionID(session.ID))
		tab, _ := restored.workspaceTab(workspace)
		if restored.workspaceTabs[tab].Title != session.Title {
			t.Fatal("restored tab differs from session")
		}
	}
}

func TestMentionNormalizedCollisionsRemainUnambiguous(t *testing.T) {
	var state State
	for index, title := range []string{"Prod DB", "Prod-DB", "Prod DB.", "Prod DB:"} {
		session := Session{ID: uint32(index + 1), Title: title, term: &terminal{}}
		session.Mention = state.uniqueMentionName(session.Title, session.ID)
		state.sessions = append(state.sessions, session)
	}
	names := state.mentionNames(nil)
	for _, name := range names {
		ids := findMentions("@"+name.name+" ", names)
		if len(ids) != 1 || ids[0] != name.session {
			t.Fatalf("mention %q resolves to %v, want %v", name.name, ids, name.session)
		}
	}
}
