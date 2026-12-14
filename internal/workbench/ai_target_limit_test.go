package workbench

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/internal/ai/agent"
	"motty/internal/ai/gate"
	"motty/internal/ai/llm"
	"motty/internal/ai/store"
	layoutcore "motty/internal/workspace"
)

func setAITargetLimit(t *testing.T, state *State, value string) {
	t.Helper()
	state.Click(hitAISetTargetLimitValue)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 3200})
	input := state.WindowConfig(app.Config{}).TextInput(app.TextInputContext{ID: hitAISetTargetLimitValue})
	if input == nil {
		t.Fatal("the connection limit has no page editor")
	}
	input.Editor.Insert(value)
	state.Key(gfx.KeyEvent{Target: hitAISetTargetLimitValue, Key: gfx.KeyEnter})
}

func TestAITargetLimitSettingPersistsAndValidates(t *testing.T) {
	world := newSettingsWorld(t, newLister())
	state := world.state
	if got := state.aiTargetLimit(); got != 7 {
		t.Fatalf("legacy default = %d, want 7", got)
	}
	state.Click(hitAISetTargetLimitPlus)
	if got := state.aiTargetLimit(); got != 8 {
		t.Fatalf("incremented limit = %d, want 8", got)
	}
	state.Click(hitAISetTargetLimitMinus)
	setAITargetLimit(t, state, "12")
	if got := settingValue(t, world.db(t), "ai.max_targets"); got != "12" {
		t.Fatalf("stored limit = %q, want 12", got)
	}
	if got := world.open(t).aiTargetLimit(); got != 12 {
		t.Fatalf("restarted limit = %d, want 12", got)
	}
	for _, tc := range []struct {
		input string
		want  int
	}{{"99", aiTargetsMax}, {"0", aiTargetsMin}, {"", aiTargetsMin}} {
		setAITargetLimit(t, state, tc.input)
		if got := state.aiTargetLimit(); got != tc.want {
			t.Errorf("typed %q: limit = %d, want %d", tc.input, got, tc.want)
		}
	}
	state.Click(hitAISetTargetLimitMinus)
	if got := state.aiTargetLimit(); got != aiTargetsMin {
		t.Fatalf("minimum was decremented: %d", got)
	}
	state.Click(hitAISetTargetLimitValue)
	state.ai.cfg.targetLimitEdit.input.Insert("25")
	state.Key(gfx.KeyEvent{Target: hitAISetTargetLimitValue, Key: gfx.KeyEscape})
	if got := state.aiTargetLimit(); got != aiTargetsMin {
		t.Fatal("Escape committed the limit draft")
	}
	for _, invalid := range []string{"", "0", "-1", "65", "999999999999999999999999", "invalid"} {
		if !state.aiPut("ai.max_targets", invalid) {
			t.Fatal("could not write a stored-value fixture")
		}
		if got := state.aiTargetLimit(); got != defaultAITargetLimit {
			t.Errorf("stored %q: limit = %d, want the default", invalid, got)
		}
	}
}

func targetLimitWorkspace(t *testing.T, model llm.Provider) (*State, layoutcore.WorkspaceID, []uint32) {
	t.Helper()
	hosts := make([]Host, layoutcore.DefaultMaxPanes)
	for index := range hosts {
		hosts[index] = testWorkspaceHost(fmt.Sprintf("limit-host-%02d", index), fmt.Sprintf("server-%02d.example.com", index))
	}
	state, workspace, sessions := launchWorkspaceWithConnections(t, hosts)
	state.options.AIProvider = func(store.Provider) llm.Provider { return model }
	withModel(t, state)
	ids := make([]uint32, len(sessions))
	for index, launched := range sessions {
		ids[index] = launched.ID
		session, _ := state.sessionByIDPointer(launched.ID)
		session.term.write([]byte(fmt.Sprintf("CONTEXT_MARKER_%02d", index)))
	}
	return state, workspace, ids
}

func TestAITargetLimitAllowsMoreThanSevenThroughEveryPicker(t *testing.T) {
	state, workspace, ids := targetLimitWorkspace(t, quietModel{"ok"})
	state.aiSetTargetLimit(10)
	state.aiSetSelected(nil)
	for _, id := range ids {
		state.aiChooseTarget(hitAITargets.At(int(id)))
	}
	if got := state.aiSelectedIDs(); !slices.Equal(got, ids[:10]) {
		t.Fatalf("individual selection = %v, want %v", got, ids[:10])
	}
	if want := fmt.Sprintf(state.messages.AIPanel.TargetLimitFmt, 10); state.ai.notice != want {
		t.Fatalf("limit notice = %q, want %q", state.ai.notice, want)
	}
	state.aiSetSelected(nil)
	state.aiChooseTarget(hitAITargetTabs.At(int(workspace)))
	if got := state.aiSelectedIDs(); !slices.Equal(got, ids[:10]) {
		t.Fatalf("workspace selection = %v, want %v", got, ids[:10])
	}
	state.aiSetSelected(nil)
	state.aiChooseOnlyTarget(hitAITargetTabs.At(int(workspace)))
	if got := state.aiSelectedIDs(); !slices.Equal(got, ids[:10]) {
		t.Fatalf("single workspace choice = %v, want %v", got, ids[:10])
	}
	state.aiSetTargetLimit(3)
	if got := state.aiSelectedIDs(); !slices.Equal(got, ids[:3]) || len(state.ai.extras) != 2 {
		t.Fatalf("reduced selection = %v with %d raw extras", got, len(state.ai.extras))
	}
	state.aiSetTargetLimit(10)
	if got := state.aiSelectedIDs(); !slices.Equal(got, ids[:3]) {
		t.Fatalf("increasing the limit resurrected trimmed choices: %v", got)
	}
}

func TestAITargetLimitBoundsBothRequestBindingsAndTerminalContext(t *testing.T) {
	model := &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }}
	state, _, ids := targetLimitWorkspace(t, model)
	state.aiSetTargetLimit(10)
	state.aiSetSelected(ids[:3])
	var question strings.Builder
	// Repeat already-selected hosts, then mention more than the remaining room.
	for _, id := range ids {
		session, _ := state.sessionByIDPointer(id)
		fmt.Fprintf(&question, "@%s ", sessionMentionName(session))
	}
	references := state.aiRequestReferences(question.String())
	if len(references) != 9 {
		t.Fatalf("references = %d, want nine besides the default", len(references))
	}
	for index, reference := range references {
		if reference.ID != sessionHandle(ids[index+1]) {
			t.Fatalf("reference %d = %q, want %d", index, reference.ID, ids[index+1])
		}
	}
	backend, err := state.aiTargetBackend(state.aiTarget(), references...)
	if err != nil {
		t.Fatal(err)
	}
	defer backend.closeAll()
	if len(backend.bindings) != 10 {
		t.Fatalf("bound %d connections, want ten", len(backend.bindings))
	}
	if _, err := backend.session(sessionHandle(ids[10])); err == nil {
		t.Fatal("an overflow mention acquired a tool binding")
	}
	ask(state, question.String(), agent.ModeAsk)
	pumpUntil(t, state, "the answer", func() bool { return state.ai.run == nil })
	request := model.requests[0]
	var sent string
	for _, message := range request.Messages {
		if message.Role == llm.RoleUser {
			sent += message.Text
		}
	}
	for index := range ids {
		marker := fmt.Sprintf("CONTEXT_MARKER_%02d", index)
		want := 0
		if index < 10 {
			want = 1
		}
		if got := strings.Count(sent, marker); got != want {
			t.Errorf("context %s occurs %d times", marker, got)
		}
	}
	state.aiSetTargetLimit(1)
	if refs := state.aiRequestReferences(question.String()); len(refs) != 0 {
		t.Fatalf("a one-connection limit kept %d extra references", len(refs))
	}
	state.aiSetSelected(nil)
	if refs := state.aiRequestReferences(question.String()); len(refs) != 1 || refs[0].ID != sessionHandle(ids[0]) {
		t.Fatalf("no default should leave one mention slot: %+v", refs)
	}
}

func TestAITargetLimitDoesNotHideNewContextFromSteering(t *testing.T) {
	state := targetTestWorld(t, quietModel{"ok"})
	first, second := state.sessions[0].ID, state.sessions[1].ID
	state.aiSetSelected([]uint32{first})
	state.aiSetTargetLimit(1)
	run := &aiRun{target: state.aiTarget(), steerable: true}
	visualTabs := state.visualWorkspaceTabs()
	run.target.TabNumber = state.aiSessionTabNumber(run.target, visualTabs)
	if state.aiCanSteer(run, "check @"+sessionMentionName(&state.sessions[1])) {
		t.Fatal("the limit hid a new referenced host from the steering check")
	}
	run.references = []gate.SessionInfo{state.aiSessionInfo(&state.sessions[1])}
	run.references[0].TabNumber = state.aiSessionTabNumber(run.references[0], visualTabs)
	if !state.aiCanSteer(run, "check @"+sessionMentionName(&state.sessions[1])) || !runHasSession(run, sessionHandle(second)) {
		t.Fatal("an already-bound reference stopped accepting steers")
	}
	workspace, _, _ := state.deck.PaneForSession(layoutcore.SessionID(second))
	if err := state.deck.MoveWorkspace(workspace, 0); err != nil {
		t.Fatal(err)
	}
	state.rebuildTabOptions()
	if state.aiCanSteer(run, "check tab 1") {
		t.Fatal("a follow-up after tab reordering reused the old number mapping")
	}
}

func TestAITargetLimitKeepsExplicitDefaultMentionContextInAgentMode(t *testing.T) {
	model := &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }}
	state := targetTestWorld(t, model)
	state.aiSetTargetLimit(1)
	first := &state.sessions[0]
	first.term.write([]byte("EXPLICIT_DEFAULT_CONTEXT"))
	state.aiChooseOnlyTarget(hitAITargets.At(int(first.ID)))
	ask(state, "inspect @"+sessionMentionName(first), agent.ModeAgent)
	pumpUntil(t, state, "the answer", func() bool { return state.ai.run == nil })
	var sent string
	for _, message := range model.requests[0].Messages {
		if message.Role == llm.RoleUser {
			sent += message.Text
		}
	}
	if got := strings.Count(sent, "EXPLICIT_DEFAULT_CONTEXT"); got != 1 {
		t.Fatalf("explicit default context occurs %d times, want once", got)
	}
}

func TestAITargetLimitRefreshTrimsOtherWindowsWithoutChangingARun(t *testing.T) {
	windows, _ := assistantWindowsOnOneStore(t)
	origin, other := windows[0], windows[1]
	for index := 0; index < 10; index++ {
		other.sessions = append(other.sessions, Session{ID: uint32(index + 1), Title: strconv.Itoa(index), term: newTerminal(80, 24)})
	}
	setAITargetLimit(t, origin, "10")
	other.Wake()
	other.aiSetSelected([]uint32{1, 2, 3, 4, 5, 6, 7, 8, 9, 10})
	setAITargetLimit(t, origin, "3")
	other.Wake()
	if got := other.aiSelectedIDs(); !slices.Equal(got, []uint32{1, 2, 3}) || len(other.ai.extras) != 2 {
		t.Fatalf("other window retained old selection: %v", got)
	}

	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	model := &scriptedModel{turn: func(int, llm.Request) []llm.Event {
		close(started)
		<-release
		return textTurn("finished")
	}}
	state, _, ids := targetLimitWorkspace(t, model)
	state.aiSetTargetLimit(10)
	state.aiSetSelected(ids[:10])
	ask(state, "keep these hosts", agent.ModeAgent)
	pumpUntil(t, state, "the request", func() bool {
		select {
		case <-started:
			return true
		default:
			return false
		}
	})
	run := state.ai.run
	backend := run.backend
	before := slices.Clone(run.references)
	state.aiSetTargetLimit(1)
	if state.ai.run != run || run.backend != backend || len(backend.bindings) != 10 || !slices.Equal(run.references, before) || len(state.ai.extras) != 0 {
		t.Fatal("settings reload changed the active request or left extra selections")
	}
	for _, reference := range before {
		if !runHasSession(run, reference.ID) {
			t.Fatal("lowering the limit revoked an in-flight binding")
		}
		if _, err := backend.session(reference.ID); err != nil {
			t.Fatalf("lowering the limit revoked backend access to %s: %v", reference.ID, err)
		}
	}
	once.Do(func() { close(release) })
	pumpUntil(t, state, "the request to finish", func() bool { return state.ai.run == nil })
}
