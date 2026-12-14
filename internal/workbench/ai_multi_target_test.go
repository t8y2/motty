package workbench

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/ai/agent"
	"motty/internal/ai/gate"
	"motty/internal/ai/llm"
	"motty/internal/ai/store"
	"motty/internal/ai/tools"
	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"
)

// multiTargetWorld has three connected terminals: the first is a tab of its
// own, the second and third are the two panes of one split tab.
func multiTargetWorld(t *testing.T, model llm.Provider) *State {
	t.Helper()
	world, options := newWorld(t)
	options.Invalidate = func() {}
	options.AIStorePath = filepath.Join(t.TempDir(), "ai.db")
	options.AIProvider = func(store.Provider) llm.Provider { return model }
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	live := func() {
		fake := world.conns[len(world.conns)-1]
		fake.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
		state.Wake()
		fake.shell(t).say("\x1b[0m")
		state.Wake()
	}
	for index := 0; index < 2; index++ {
		state.activeSection = sectionHosts
		state.selectedHostID = state.hosts[index].ID
		connect(t, state, world)
		live()
	}
	if !state.splitActivePane(2) {
		t.Fatal("could not split the second tab")
	}
	state.chooseHostSection()
	state.Click(hitHostList.At(int(state.hosts[0].ID)))
	state.selectedHostID = state.hosts[0].ID
	connect(t, state, world)
	live()
	withModel(t, state)
	if len(state.sessions) != 3 {
		t.Fatalf("sessions = %d, want 3", len(state.sessions))
	}
	return state
}

func TestTickingConnectionsSendsEveryOneTheirTextWithTheQuestion(t *testing.T) {
	model := &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }}
	state := multiTargetWorld(t, model)
	first, second, third := &state.sessions[0], &state.sessions[1], &state.sessions[2]
	first.term.write([]byte("MARK_FIRST"))
	second.term.write([]byte("MARK_SECOND"))
	third.term.write([]byte("MARK_THIRD"))

	state.aiChooseOnlyTarget(hitAITargets.At(int(first.ID)))
	state.aiChooseTarget(hitAITargets.At(int(second.ID)))
	if state.aiTarget().ID != sessionHandle(first.ID) || len(state.ai.extras) != 1 {
		t.Fatalf("default %q with %d more, want the first tick to stay the default", state.aiTarget().ID, len(state.ai.extras))
	}
	ask(state, "compare them", agent.ModeAsk)
	pumpUntil(t, state, "answer", func() bool { return state.ai.run == nil })

	sent := model.requests[0]
	var user string
	for _, message := range sent.Messages {
		if message.Role == llm.RoleUser {
			user += message.Text
		}
	}
	for _, want := range []string{"MARK_FIRST", "MARK_SECOND"} {
		if !strings.Contains(user, want) {
			t.Errorf("the question did not carry %s: %q", want, user)
		}
	}
	if strings.Contains(user, "MARK_THIRD") {
		t.Error("an unticked terminal's text was sent")
	}
	if !strings.Contains(sent.System, "session "+sessionHandle(second.ID)) {
		t.Errorf("the model was not told about the second connection: %q", sent.System)
	}
	if got := state.ai.items[0]; got.kind != aiTargetChange || !strings.Contains(got.text, first.Title) || !strings.Contains(got.text, second.Title) {
		t.Errorf("the separator names %q, want both connections", got.text)
	}
}

func TestAIMultiTargetRequiresExplicitRoutingForPickerSelection(t *testing.T) {
	var firstID, secondID, referenceID string
	model := &scriptedModel{turn: func(index int, _ llm.Request) []llm.Event {
		switch index {
		case 0:
			return toolTurn("terminal_read", `{}`)
		case 1:
			return toolTurn("list_sessions", `{}`)
		case 2, 3:
			id := []string{firstID, secondID}[index-2]
			return toolTurn("terminal_read", fmt.Sprintf(`{"session":%q}`, "session:"+id))
		default:
			return textTurn("done")
		}
	}}
	state := multiTargetWorld(t, model)
	first, second, reference := &state.sessions[0], &state.sessions[1], &state.sessions[2]
	firstID, secondID, referenceID = sessionHandle(first.ID), sessionHandle(second.ID), sessionHandle(reference.ID)
	first.term.write([]byte("FIRST_PICKED_OUTPUT"))
	second.term.write([]byte("SECOND_PICKED_OUTPUT"))
	state.aiChooseOnlyTarget(hitAITargets.At(int(second.ID)))
	state.aiChooseTarget(hitAITargets.At(int(first.ID)))
	ask(state, "Read the selected terminals. For context only: @"+sessionMentionName(reference), agent.ModeAgent)
	pumpUntil(t, state, "reads on both selected terminals", func() bool { return state.ai.run == nil })
	if len(model.requests) != 5 {
		t.Fatalf("got %d model turns, want the rejected read, listing, two explicit reads and answer", len(model.requests))
	}
	if want := fmt.Sprintf(`selected_session_ids=[%q,%q]`, "session:"+secondID, "session:"+firstID); !strings.Contains(model.requests[0].System, want) {
		t.Fatalf("the model did not receive the exact picker selection %s", want)
	}
	var results []string
	for _, message := range model.requests[4].Messages {
		if message.Role == llm.RoleTool {
			results = append(results, message.Text)
		}
	}
	if len(results) != 4 || !strings.Contains(results[0], "multiple picker sessions are selected") ||
		!strings.Contains(results[2], "FIRST_PICKED_OUTPUT") || !strings.Contains(results[3], "SECOND_PICKED_OUTPUT") {
		t.Fatalf("unexpected tool results: %q", results)
	}
	for _, line := range strings.Split(results[1], "\n") {
		if strings.HasPrefix(line, referenceID+":") && !strings.Contains(line, "selected_in_picker") && strings.Count(results[1], "selected_in_picker=true") == 2 {
			return
		}
	}
	t.Fatalf("list_sessions did not distinguish the two selections from the @reference: %q", results[1])
}

func TestAIMultiTargetRoutesByCurrentVisibleTabNumber(t *testing.T) {
	for _, scenario := range []struct {
		name                  string
		move, closeFirst      bool
		firstPane, secondPane string
	}{
		{name: "split", firstPane: "2.1", secondPane: "2.2"},
		{name: "dragged", move: true, firstPane: "1.1", secondPane: "1.2"},
		{name: "closed preceding tab", closeFirst: true, firstPane: "1.1", secondPane: "1.2"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			mapping := func(number string) *regexp.Regexp {
				return regexp.MustCompile(`\[visible_tab_number="` + regexp.QuoteMeta(number) + `" session_id="([0-9]+)"\]`)
			}
			// Resolve the requested pane from list_sessions, as the real model
			// would, and pass its handle to a read-only terminal tool.
			model := &scriptedModel{turn: func(index int, request llm.Request) []llm.Event {
				switch index {
				case 0:
					return toolTurn("list_sessions", `{}`)
				case 1:
					for _, message := range request.Messages {
						if match := mapping(scenario.secondPane).FindStringSubmatch(message.Text); message.Role == llm.RoleTool && match != nil {
							return []llm.Event{{Kind: llm.EventToolCall, ToolCall: &llm.ToolCall{
								ID: "read-pane", Name: "terminal_read", Arguments: fmt.Sprintf(`{"session":%q}`, "tab:"+scenario.secondPane),
							}}}
						}
					}
				}
				return textTurn("done")
			}}
			state := multiTargetWorld(t, model)
			firstID, secondID, thirdID := state.sessions[0].ID, state.sessions[1].ID, state.sessions[2].ID
			firstTab, _, _ := state.deck.PaneForSession(layoutcore.SessionID(firstID))
			splitTab, _, _ := state.deck.PaneForSession(layoutcore.SessionID(secondID))
			state.sessions[1].term.write([]byte("DEFAULT_PANE_ONLY"))
			state.sessions[2].term.write([]byte("REQUESTED_PANE_ONLY"))
			state.aiSetSelected([]uint32{secondID, thirdID, firstID})
			if scenario.move {
				if err := state.deck.MoveWorkspace(splitTab, 0); err != nil {
					t.Fatal(err)
				}
				state.rebuildTabOptions()
			}
			if scenario.closeFirst {
				state.closeWorkspaceNow(firstTab)
			}
			ask(state, "Read pane "+scenario.secondPane, agent.ModeAgent)
			pumpUntil(t, state, "numbered terminal read", func() bool { return state.ai.run == nil })
			if len(model.requests) != 3 {
				t.Fatalf("got %d model turns, want listing, read and answer", len(model.requests))
			}
			system := model.requests[0].System
			for number, id := range map[string]uint32{scenario.firstPane: secondID, scenario.secondPane: thirdID} {
				if match := mapping(number).FindStringSubmatch(system); len(match) != 2 || match[1] != sessionHandle(id) {
					t.Errorf("system mapping for %s = %v, want session %d", number, match, id)
				}
			}
			if scenario.closeFirst && strings.Contains(system, fmt.Sprintf(`session_id=%q]`, sessionHandle(firstID))) {
				t.Error("closed session is still in the current mapping")
			}
			for _, message := range model.requests[2].Messages {
				if message.Role == llm.RoleTool && strings.Contains(message.Text, "REQUESTED_PANE_ONLY") && !strings.Contains(message.Text, "DEFAULT_PANE_ONLY") {
					return
				}
			}
			t.Fatal("the tool did not read the requested pane")
		})
	}
}

func TestAIToolRoutingAfterTabReorderAndReopen(t *testing.T) {
	state := targetTestWorld(t, quietModel{"ok"})
	firstID, secondID := state.sessions[0].ID, state.sessions[1].ID
	firstHost := state.sessions[0].host
	firstTab, _, _ := state.deck.PaneForSession(layoutcore.SessionID(firstID))
	secondTab, _, _ := state.deck.PaneForSession(layoutcore.SessionID(secondID))
	state.aiSetSelected([]uint32{firstID, secondID})
	if err := state.deck.MoveWorkspace(secondTab, 0); err != nil {
		t.Fatal(err)
	}
	state.rebuildTabOptions()
	routing := func() gate.Gate {
		visualTabs := state.visualWorkspaceTabs()
		target, extras := state.aiTarget(), state.aiExtraTargets()
		target.TabNumber = state.aiSessionTabNumber(target, visualTabs)
		for index, extra := range extras {
			extras[index].TabNumber = state.aiSessionTabNumber(extra, visualTabs)
		}
		return gate.Gate{Target: &target, References: extras, TabNumberRouting: true}
	}
	before := routing()
	if id, err := before.ResolveSession("tab:1"); err != nil || id != sessionHandle(secondID) {
		t.Fatalf("tab 1 after reordering resolved to %q: %v", id, err)
	}
	if id, err := before.ResolveSession("1"); err == nil {
		t.Fatalf("ambiguous bare number resolved to %q", id)
	}
	state.closeWorkspaceNow(firstTab)
	reopened := state.newHostSession(firstHost)
	if reopened == nil || reopened.ID == firstID || state.aiTarget().ID != sessionHandle(secondID) {
		t.Fatal("reopening changed the surviving selection or reused the old session ID")
	}
	if id, err := routing().ResolveSession("tab:2"); err == nil {
		t.Fatalf("reopened tab was implicitly selected as %q", id)
	}
	state.aiSetSelected([]uint32{secondID, reopened.ID})
	after := routing()
	if id, err := after.ResolveSession("tab:2"); err != nil || id != sessionHandle(reopened.ID) {
		t.Fatalf("reselected tab 2 resolved to %q: %v", id, err)
	}
	if id, err := after.ResolveSession("session:" + sessionHandle(firstID)); err == nil {
		t.Fatalf("closed session handle resolved to %q", id)
	}
}

func TestAIEscalationRetryKeepsOriginalTabAndConnection(t *testing.T) {
	for _, scenario := range []struct {
		name      string
		reconnect bool
	}{
		{name: "reorder"},
		{name: "reorder and reconnect", reconnect: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			model := &scriptedModel{turn: func(index int, _ llm.Request) []llm.Event {
				switch index {
				case 0:
					return toolTurn(tools.NameRequestAgentMode, `{"reason":"check hostname","command":"hostname"}`)
				case 1:
					return toolTurn(tools.NameTerminalExec, `{"session":"tab:1","command":"hostname"}`)
				default:
					return textTurn("done")
				}
			}}
			state := targetTestWorld(t, model)
			first, second := &state.sessions[0], &state.sessions[1]
			shellA, shellB := first.term.shell.(*fakeShell), second.term.shell.(*fakeShell)
			answerExec(shellA)
			answerExec(shellB)
			state.aiSetSelected([]uint32{first.ID, second.ID})
			ask(state, "Run hostname on tab 1", agent.ModeAsk)
			pumpUntil(t, state, "the switch confirmation", func() bool {
				return state.ai.run == nil && len(state.ai.approvals) == 1
			})
			if approval := state.ai.approvals[0]; !approval.escalation || approval.request.Session != sessionHandle(first.ID) {
				t.Fatalf("unexpected switch confirmation: %+v", approval)
			}

			secondTab, _, _ := state.deck.PaneForSession(layoutcore.SessionID(second.ID))
			if err := state.deck.MoveWorkspace(secondTab, 0); err != nil {
				t.Fatal(err)
			}
			state.rebuildTabOptions()
			if number := state.aiConnectionNumber(second.ID, state.visualWorkspaceTabs()); number != "1" {
				t.Fatalf("second connection moved to tab %q, want tab 1", number)
			}
			if scenario.reconnect {
				first.term.shell = shellB
				defer func() { first.term.shell = shellA }()
			}

			state.aiAnswerApproval(true)
			pumpUntil(t, state, "the retried command and answer", func() bool {
				return state.ai.run == nil
			})
			if len(model.requests) != 3 {
				t.Fatalf("got %d model turns, want escalation, command and answer", len(model.requests))
			}
			if got := strings.Contains(shellA.typed(), "hostname"); got == scenario.reconnect {
				t.Errorf("original shell executed hostname = %t, want %t", got, !scenario.reconnect)
			}
			if strings.Contains(shellB.typed(), "hostname") {
				t.Error("the switch confirmation let hostname run on the other shell")
			}
		})
	}
}

func TestUntickingTheDefaultPromotesTheNextAndNoneClears(t *testing.T) {
	state := multiTargetWorld(t, quietModel{"ok"})
	first, second := &state.sessions[0], &state.sessions[1]
	state.aiChooseOnlyTarget(hitAITargets.At(int(first.ID)))
	state.aiChooseTarget(hitAITargets.At(int(second.ID)))
	state.aiChooseTarget(hitAITargets.At(int(first.ID)))
	if state.aiTarget().ID != sessionHandle(second.ID) || len(state.ai.extras) != 0 {
		t.Fatalf("after unticking the default, target = %q with %d more", state.aiTarget().ID, len(state.ai.extras))
	}
	state.aiChooseTarget(hitAITargets.At(int(first.ID)))
	state.aiChooseTarget(hitAITargets.At(0))
	if state.aiTarget().ID != "" || len(state.ai.extras) != 0 || state.ai.panel.targetOpen {
		t.Fatal("choosing no connection kept some selected")
	}
}

func TestATabRowTicksEveryTerminalOfASplitTabAndNothingElse(t *testing.T) {
	state := multiTargetWorld(t, quietModel{"ok"})
	first, second := &state.sessions[0], &state.sessions[1]
	workspace, _, ok := state.deck.PaneForSession(layoutcore.SessionID(second.ID))
	if !ok {
		t.Fatal("the second terminal has no tab")
	}
	if _, _, same := state.deck.PaneForSession(layoutcore.SessionID(first.ID)); !same {
		t.Fatal("the first terminal has no tab")
	}
	options := state.aiTargetOptions()
	wantOrder := []gfx.ID{hitAITargets.At(0), hitAITargets.At(int(first.ID)), hitAITargetTabs.At(int(workspace)),
		hitAITargets.At(int(second.ID)), hitAITargets.At(int(state.sessions[2].ID))}
	if len(options) != len(wantOrder) {
		t.Fatalf("listed %d options, want %d", len(options), len(wantOrder))
	}
	var rows int
	for index, option := range options {
		if option.ID != wantOrder[index] {
			t.Fatalf("option %d (%q) does not follow the tab and pane order", index, option.Label)
		}
		if _, isTab := option.ID.In(hitAITargetTabs); isTab {
			if !strings.HasPrefix(option.Label, "2:") {
				t.Fatalf("whole-tab label = %q, want tab number 2", option.Label)
			}
			rows++
		}
		if option.ID == hitAITargets.At(int(second.ID)) && !strings.HasPrefix(option.Label, "2.1:") {
			t.Fatalf("first pane label = %q, want 2.1", option.Label)
		}
		if option.ID == hitAITargets.At(int(state.sessions[2].ID)) && !strings.HasPrefix(option.Label, "2.2:") {
			t.Fatalf("second pane label = %q, want 2.2", option.Label)
		}
	}
	if rows != 1 {
		t.Fatalf("%d whole-tab rows, want one for the only split tab", rows)
	}

	state.aiChooseOnlyTarget(hitAITargets.At(int(first.ID)))
	state.aiChooseTarget(hitAITargetTabs.At(int(workspace)))
	ids := state.aiSelectedIDs()
	if len(ids) != 3 || ids[0] != first.ID {
		t.Fatalf("selected %v, want the first terminal then both panes", ids)
	}
	state.aiChooseTarget(hitAITargetTabs.At(int(workspace)))
	ids = state.aiSelectedIDs()
	if len(ids) != 1 || ids[0] != first.ID {
		t.Fatalf("selected %v after unticking the tab, want only the first terminal", ids)
	}
}

func TestRenamingOneTerminalOfASplitTabRenamesOnlyThatTerminal(t *testing.T) {
	state := multiTargetWorld(t, quietModel{"ok"})
	second, third := &state.sessions[1], &state.sessions[2]
	tabTitle := func() string {
		workspace, _, _ := state.deck.PaneForSession(layoutcore.SessionID(second.ID))
		index, _ := state.workspaceTab(workspace)
		return state.workspaceTabs[index].Title
	}
	before := tabTitle()

	state.terminalMenu.pointer = gfx.Point{X: 600, Y: 300}
	state.openTerminalMenu(third)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if _, ok := menuHit(&canvas, state, hitTerminalMenuRename); !ok {
		t.Fatal("the menu of a split tab's terminal has no rename entry")
	}
	chooseMenu(t, state, hitTerminalMenuRename)
	if state.modal != modalRenameTab || state.tabRename.editor.String() != third.Title {
		t.Fatalf("modal %v with %q, want the dialog on the terminal's own name", state.modal, state.tabRename.editor.String())
	}
	state.tabRename.editor.Insert("web-logs")
	state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitTabRenameField})
	if third.Title != "web-logs" {
		t.Fatalf("terminal name = %q", third.Title)
	}
	if second.Title == "web-logs" || tabTitle() != before {
		t.Fatalf("the sibling terminal or the tab was renamed too: %q, tab %q", second.Title, tabTitle())
	}
	var names []string
	for _, name := range state.mentionNames(nil) {
		names = append(names, name.name)
	}
	if !slices.Contains(names, "web-logs") {
		t.Fatalf("@ mentions %v do not offer the new name", names)
	}
	restored := newTestState(t, state.options)
	found := false
	for _, session := range restored.sessions {
		found = found || session.Title == "web-logs"
	}
	if !found {
		t.Fatal("the terminal name did not survive a restart")
	}
}

func TestTheSelectorStopsAtTheConnectionLimitAndSaysWhy(t *testing.T) {
	state := multiTargetWorld(t, quietModel{"ok"})
	ready := 0
	for index := range state.sessions {
		if aiSessionInfo(&state.sessions[index]).Ready {
			ready++
		}
	}
	for ready < defaultAITargetLimit+1 {
		// Copies of a ready session stand in for more open connections.
		state.sessions = append(state.sessions, state.sessions[0])
		state.sessions[len(state.sessions)-1].ID = uint32(100 + ready)
		ready++
	}
	state.aiSetSelected(nil)
	for _, session := range state.sessions {
		state.aiChooseTarget(hitAITargets.At(int(session.ID)))
	}
	if got := len(state.aiSelectedIDs()); got != defaultAITargetLimit {
		t.Fatalf("selected %d connections, want it to stop at %d", got, defaultAITargetLimit)
	}
	if want := fmt.Sprintf(state.messages.AIPanel.TargetLimitFmt, defaultAITargetLimit); state.ai.notice != want {
		t.Fatalf("notice = %q, want %q", state.ai.notice, want)
	}
}
