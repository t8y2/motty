package workbench

import (
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
	layoutcore "motty/internal/workspace"
)

// tabHit paints the window and returns the hit of one workspace tab.
func tabHit(t *testing.T, state *State, workspace layoutcore.WorkspaceID) gfx.Hit {
	t.Helper()
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	hit, ok := hitByID(&canvas, hitTabList.At(int(workspace)))
	if !ok {
		t.Fatalf("the tab of workspace %d is not painted", workspace)
	}
	return hit
}

func TestSameHostTabsGetNumberedNamesAndHoverIDs(t *testing.T) {
	state := newTestState(t, testOptions(t))
	t.Cleanup(state.Close)
	host := state.hosts[0]
	first := state.newHostSession(host)
	if first == nil {
		t.Fatal("opening the host did not make a session")
	}
	firstID := first.ID
	second := state.newHostSession(host)
	if second == nil {
		t.Fatal("opening the host twice did not make a second session")
	}
	secondID := second.ID
	first, _ = state.sessionByIDPointer(firstID)
	second, _ = state.sessionByIDPointer(secondID)
	if first.Title != host.Label || second.Title != host.Label+"-2" {
		t.Fatalf("titles = %q, %q, want %q, %q", first.Title, second.Title, host.Label, host.Label+"-2")
	}
	for _, want := range []struct {
		session *Session
		title   string
	}{
		{first, host.Label},
		{second, host.Label + "-2"},
	} {
		workspace, _, ok := state.deck.PaneForSession(layoutcore.SessionID(want.session.ID))
		if !ok {
			t.Fatalf("session %d has no tab", want.session.ID)
		}
		hit := tabHit(t, state, workspace)
		if hit.Label != want.title {
			t.Fatalf("tab label = %q, want %q", hit.Label, want.title)
		}
		if wantHint := sessionHandle(want.session.ID) + ":" + want.title; hit.Hint != wantHint {
			t.Fatalf("tab hint = %q, want %q", hit.Hint, wantHint)
		}
	}
}

func TestRenamingATabToAnExistingNameNumbersIt(t *testing.T) {
	state := newTestState(t, testOptions(t))
	t.Cleanup(state.Close)
	host := state.hosts[0]
	first := state.newHostSession(host)
	if first == nil {
		t.Fatal("opening the host did not make a session")
	}
	firstID := first.ID
	second := state.newHostSession(host)
	if second == nil {
		t.Fatal("opening the host twice did not make a second session")
	}
	secondID := second.ID
	first, _ = state.sessionByIDPointer(firstID)
	second, _ = state.sessionByIDPointer(secondID)
	state.renameSession(second, "work")
	state.renameSession(first, "work")
	if first.Title != "work-2" || second.Title != "work" {
		t.Fatalf("renamed titles = %q, %q, want %q, %q", first.Title, second.Title, "work-2", "work")
	}
	if first.Mention == second.Mention {
		t.Fatalf("the renamed tabs share the @ name %q", first.Mention)
	}
}

func TestAITargetOptionsNameConnectionsBySessionID(t *testing.T) {
	state := targetTestWorld(t, quietModel{"ok"})
	options := state.aiTargetOptions()
	found := 0
	for _, option := range options {
		index, isConnection := option.ID.In(hitAITargets)
		if !isConnection || index == 0 {
			continue
		}
		session, ok := state.sessionByIDPointer(uint32(index))
		if !ok {
			continue
		}
		want := sessionHandle(session.ID) + ":" + session.Title
		if option.Label != want {
			t.Fatalf("connection %d label = %q, want %q", session.ID, option.Label, want)
		}
		found++
	}
	if found != len(state.sessions) {
		t.Fatalf("listed %d connections, want %d", found, len(state.sessions))
	}
}

func TestAITargetTriggerShowsTheConnectionID(t *testing.T) {
	state := targetTestWorld(t, quietModel{"ok"})
	session := &state.sessions[0]
	state.renameSession(session, "claude")
	state.aiChooseOnlyTarget(hitAITargets.At(int(session.ID)))
	state.ai.open = true
	_, texts := paintAt(state, panelWide)
	want := sessionHandle(session.ID) + ":claude"
	if !hasText(texts, want) {
		t.Fatalf("the target trigger does not show %q", want)
	}
}

func TestAITargetCaptionKeepsTheConnectionIDWhenElided(t *testing.T) {
	var panel aiPanel
	var canvas gfx.Canvas
	for _, value := range []string{
		"12:Production database in a very long region-2",
		"7:服务器连接名称很长需要区分会话-3",
	} {
		id, _, _ := strings.Cut(value, ":")
		caption := panel.targetCaption(&canvas, value, 13, 130)
		if !strings.HasPrefix(caption, id+":") || !strings.Contains(caption, "…") {
			t.Fatalf("long caption = %q, want the id %q and an ellipsis", caption, id)
		}
		if canvas.TextWidthWeight(caption, 13, gfx.WeightRegular) > 130 {
			t.Fatalf("long caption %q is wider than its room", caption)
		}
	}
}

func TestRestoredDuplicateTabNamesAreNumbered(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	host := state.hosts[0]
	first := state.newHostSession(host)
	if first == nil {
		t.Fatal("opening the host did not make a session")
	}
	firstID := first.ID
	second := state.newHostSession(host)
	if second == nil {
		t.Fatal("opening the host twice did not make a second session")
	}
	secondID := second.ID
	first, _ = state.sessionByIDPointer(firstID)
	second, _ = state.sessionByIDPointer(secondID)
	// A state saved before tab names were numbered may hold two identical names.
	for index, session := range []*Session{first, second} {
		session.Title = "claude"
		session.Mention = "claude"
		if index == 1 {
			session.Mention = "claude-2"
		}
		if workspace, _, ok := state.deck.PaneForSession(layoutcore.SessionID(session.ID)); ok {
			if err := state.deck.Rename(workspace, "claude"); err != nil {
				t.Fatal(err)
			}
		}
	}
	state.save()

	restored := newTestState(t, options)
	t.Cleanup(restored.Close)
	if len(restored.sessions) != 2 {
		t.Fatalf("restored %d sessions, want 2", len(restored.sessions))
	}
	seen := make(map[string]bool, len(restored.sessions))
	for _, session := range restored.sessions {
		if seen[session.Title] {
			t.Fatalf("restored duplicate title %q", session.Title)
		}
		seen[session.Title] = true
		workspace, _, ok := restored.deck.PaneForSession(layoutcore.SessionID(session.ID))
		if !ok {
			t.Fatalf("restored session %d has no tab", session.ID)
		}
		hit := tabHit(t, restored, workspace)
		if hit.Label != session.Title {
			t.Fatalf("restored tab label = %q, want session title %q", hit.Label, session.Title)
		}
	}
	if restored.sessions[0].Title != "claude" || restored.sessions[1].Title != "claude-2" {
		t.Fatalf("restored titles = %q, %q, want %q, %q", restored.sessions[0].Title, restored.sessions[1].Title, "claude", "claude-2")
	}
}
