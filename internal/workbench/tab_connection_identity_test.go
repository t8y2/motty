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
	state.numberDuplicateTabs = true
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
		if wantHint := sessionHandle(want.session.ID) + ":" + want.title + "\n" + want.session.Address; hit.Hint != wantHint {
			t.Fatalf("tab hint = %q, want %q", hit.Hint, wantHint)
		}
	}
}

func TestRenamingATabToAnExistingNameKeepsIt(t *testing.T) {
	state := newTestState(t, testOptions(t))
	t.Cleanup(state.Close)
	state.numberDuplicateTabs = true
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
	if first.Title != "work" || second.Title != "work" {
		t.Fatalf("renamed titles = %q, %q, want %q twice", first.Title, second.Title, "work")
	}
	if first.Mention == second.Mention {
		t.Fatalf("the renamed tabs share the @ name %q", first.Mention)
	}
}

func TestAITargetOptionsMatchReorderedTabNumbers(t *testing.T) {
	state := targetTestWorld(t, quietModel{"ok"})
	state.setTabNumbers(true)
	workspace, _, _ := state.deck.PaneForSession(layoutcore.SessionID(state.sessions[1].ID))
	if err := state.deck.MoveWorkspace(workspace, 0); err != nil {
		t.Fatal(err)
	}
	state.rebuildTabOptions()
	state.openSettings()
	state.settingsTabAnchor = windowTab{kind: windowTabStart}
	canvas, _ := paintedTexts(state)
	numbers := make(map[layoutcore.WorkspaceID]string)
	for _, tab := range state.chrome.bar.tabs {
		if tab.workspace.ID != 0 {
			numbers[tab.workspace.ID] = paintedTabNumber(canvas, tab)
		}
	}
	if numbers[workspace] != "2" {
		t.Fatalf("moved tab number = %q, want 2 after Settings", numbers[workspace])
	}
	options := state.aiTargetOptions()
	if len(options) != 3 || options[1].ID != hitAITargets.At(int(state.sessions[1].ID)) ||
		options[2].ID != hitAITargets.At(int(state.sessions[0].ID)) {
		t.Fatal("the connection list did not follow the reordered tabs")
	}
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
		owner, _, _ := state.deck.PaneForSession(layoutcore.SessionID(session.ID))
		want := numbers[owner] + ":" + session.Title
		if option.Label != want {
			t.Fatalf("connection %d label = %q, want %q", session.ID, option.Label, want)
		}
		found++
	}
	if found != len(state.sessions) {
		t.Fatalf("listed %d connections, want %d", found, len(state.sessions))
	}
}

func TestAITargetTriggerFollowsTabPositionWithoutChangingConnection(t *testing.T) {
	state := targetTestWorld(t, quietModel{"ok"})
	session := &state.sessions[0]
	state.renameSession(session, "claude")
	state.aiChooseOnlyTarget(hitAITargets.At(int(session.ID)))
	state.ai.open = true
	_, texts := paintAt(state, panelWide)
	if !hasText(texts, "1:claude") {
		t.Fatal("the target trigger does not show the first tab number")
	}
	workspace, _, _ := state.deck.PaneForSession(layoutcore.SessionID(session.ID))
	if err := state.deck.MoveWorkspace(workspace, 1); err != nil {
		t.Fatal(err)
	}
	state.rebuildTabOptions()
	_, texts = paintAt(state, panelWide)
	if !hasText(texts, "2:claude") || state.aiTarget().ID != sessionHandle(session.ID) {
		t.Fatal("moving the tab did not update the trigger while keeping its connection")
	}
}

func TestAITargetCaptionKeepsTheTabNumberWhenElided(t *testing.T) {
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

func TestRestoredDuplicateTabNamesArePreserved(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	state.numberDuplicateTabs = true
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
	for _, session := range restored.sessions {
		workspace, _, ok := restored.deck.PaneForSession(layoutcore.SessionID(session.ID))
		if !ok {
			t.Fatalf("restored session %d has no tab", session.ID)
		}
		hit := tabHit(t, restored, workspace)
		if hit.Label != session.Title {
			t.Fatalf("restored tab label = %q, want session title %q", hit.Label, session.Title)
		}
	}
	if restored.sessions[0].Title != "claude" || restored.sessions[1].Title != "claude" {
		t.Fatalf("restored titles = %q, %q, want %q twice", restored.sessions[0].Title, restored.sessions[1].Title, "claude")
	}
}
