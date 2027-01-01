package workbench

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"motty/internal/ai/agent"
	"motty/internal/ai/gate"
	"motty/internal/ai/llm"

	"github.com/vivaui/viva/gfx"
)

func hostMemorySetting(t *testing.T, state *State, catalogID string) (string, bool) {
	t.Helper()
	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	raw, ok, err := db.Setting(hostMemoryKey(catalogID))
	if err != nil {
		t.Fatal(err)
	}
	return raw, ok
}

func decodeHostMemory(t *testing.T, raw string) hostMemoryRecord {
	t.Helper()
	var rec hostMemoryRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		t.Fatalf("setting %q: %v", raw, err)
	}
	return rec
}

func savedSessionCatalogID(t *testing.T, state *State) string {
	t.Helper()
	if len(state.sessions) == 0 {
		t.Fatal("no session")
	}
	id := state.sessions[0].savedCatalogID()
	if id == "" {
		t.Fatal("session has no catalog ID")
	}
	return id
}

func TestHostMemorySaveClearAndJSON(t *testing.T) {
	state, _ := panelState(t, nil)
	id := savedSessionCatalogID(t, state)

	if err := state.saveHostMemoryText(id, "  debian 12, nginx on :443  "); err != "" {
		t.Fatal(err)
	}
	raw, ok := hostMemorySetting(t, state, id)
	if !ok {
		t.Fatal("saved setting missing")
	}
	rec := decodeHostMemory(t, raw)
	if rec.Text != "debian 12, nginx on :443" || rec.UpdatedUnix == 0 {
		t.Fatalf("record = %+v", rec)
	}
	if state.loadHostMemory(id) != rec.Text {
		t.Fatalf("load = %q", state.loadHostMemory(id))
	}

	if err := state.saveHostMemoryText(id, "   "); err != "" {
		t.Fatal(err)
	}
	raw, ok = hostMemorySetting(t, state, id)
	if !ok || strings.TrimSpace(raw) != "" {
		t.Fatalf("clear left %q ok=%v", raw, ok)
	}
	if got := state.loadHostMemory(id); got != "" {
		t.Fatalf("cleared load = %q", got)
	}
}

func TestHostMemoryRejectsOverRuneLimit(t *testing.T) {
	state, _ := panelState(t, nil)
	id := savedSessionCatalogID(t, state)
	over := strings.Repeat("a", maxHostMemoryRunes+1)
	err := state.saveHostMemoryText(id, over)
	if err == "" || !strings.Contains(err, "1024") {
		t.Fatalf("over-limit error = %q", err)
	}
	if raw, ok := hostMemorySetting(t, state, id); ok && raw != "" {
		t.Fatalf("rejected save wrote %q", raw)
	}

	exact := strings.Repeat("b", maxHostMemoryRunes)
	if err := state.saveHostMemoryText(id, exact); err != "" {
		t.Fatal(err)
	}
	if state.loadHostMemory(id) != exact {
		t.Fatal("exact cap was not stored")
	}
}

func TestHostMemoryFormRejectsOverRuneLimit(t *testing.T) {
	state, _ := panelState(t, nil)
	state.openHostMemoryEditor("")
	if state.modal != modalForm {
		t.Fatal("Host memory did not open a form")
	}
	state.form.set(0, strings.Repeat("x", maxHostMemoryRunes+1))
	state.Click(hitFormSubmit)
	if state.modal != modalForm || state.form.dialogError == "" {
		t.Fatalf("over-limit submit closed the form: modal=%v err=%q", state.modal, state.form.dialogError)
	}
	id := savedSessionCatalogID(t, state)
	if raw, ok := hostMemorySetting(t, state, id); ok && raw != "" {
		t.Fatalf("form reject wrote %q", raw)
	}
}

func TestHostMemoryRedactOnSave(t *testing.T) {
	state, _ := panelState(t, nil)
	id := savedSessionCatalogID(t, state)
	if err := state.saveHostMemoryText(id, "login with password=secret"); err != "" {
		t.Fatal(err)
	}
	raw, _ := hostMemorySetting(t, state, id)
	if strings.Contains(raw, "secret") {
		t.Fatalf("save stored a secret: %s", raw)
	}
	if !strings.Contains(raw, "***") {
		t.Fatalf("save did not redact: %s", raw)
	}
	if got := state.loadHostMemory(id); strings.Contains(got, "secret") || !strings.Contains(got, "***") {
		t.Fatalf("loaded %q", got)
	}
}

func TestHostMemoryRedactOnInjectAndCorruptJSON(t *testing.T) {
	state, _ := panelState(t, nil)
	id := savedSessionCatalogID(t, state)
	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetSetting(hostMemoryKey(id), `{"text":"token=supersecret","updated_unix":1}`); err != nil {
		t.Fatal(err)
	}
	info := gate.SessionInfo{HostID: id}
	note := state.aiHostMemoryNote(info)
	if strings.Contains(note, "supersecret") {
		t.Fatalf("inject leaked a secret: %s", note)
	}
	if !strings.Contains(note, hostMemoryFactsLabel(info)) || !strings.Contains(note, "***") {
		t.Fatalf("inject = %q", note)
	}

	for _, raw := range []string{`{`, `[]`, `"plain"`, `{"text":1}`, `not-json`} {
		if err := db.SetSetting(hostMemoryKey(id), raw); err != nil {
			t.Fatal(err)
		}
		if got := state.loadHostMemory(id); got != "" {
			t.Fatalf("corrupt %q loaded %q", raw, got)
		}
		if got := state.aiHostMemoryNote(gate.SessionInfo{HostID: id}); got != "" {
			t.Fatalf("corrupt %q injected %q", raw, got)
		}
	}
}

func TestAIHostMemoryNoteTargetMentionsAndAdHoc(t *testing.T) {
	state, _ := panelState(t, nil)
	if err := state.saveHostMemoryText("host_alpha", "alpha uses bookworm"); err != "" {
		t.Fatal(err)
	}
	if err := state.saveHostMemoryText("host_beta", "beta is the replica"); err != "" {
		t.Fatal(err)
	}

	target := gate.SessionInfo{ID: "s1", HostID: "host_alpha", HostName: "alpha", Title: "alpha"}
	mention := gate.SessionInfo{ID: "s2", HostID: "host_beta", HostName: "beta", Title: "beta"}
	other := gate.SessionInfo{ID: "s3", HostID: "host_other", Title: "other"}
	adhoc := gate.SessionInfo{ID: "s4", Title: "typed"}

	note := state.aiHostMemoryNote(target, mention)
	want := hostMemoryPrompt(target, "alpha uses bookworm") + hostMemoryPrompt(mention, "beta is the replica")
	if note != want {
		t.Fatalf("labeled note:\n got %q\nwant %q", note, want)
	}
	if hostMemoryFactsLabel(target) == hostMemoryFactsLabel(mention) {
		t.Fatalf("headers collide: %q", hostMemoryFactsLabel(target))
	}
	if strings.Count(note, hostMemoryFactsPrefix) != 2 {
		t.Fatalf("want one block per host, got %q", note)
	}

	if got := state.aiHostMemoryNote(other); got != "" {
		t.Fatalf("other host injected %q", got)
	}
	if got := state.aiHostMemoryNote(adhoc); got != "" {
		t.Fatalf("ad-hoc injected %q", got)
	}
	if got := state.aiHostMemoryNote(gate.SessionInfo{}); got != "" {
		t.Fatalf("empty target injected %q", got)
	}

	if err := state.saveHostMemoryText("host_alpha", ""); err != "" {
		t.Fatal(err)
	}
	cleared := state.aiHostMemoryNote(target, mention)
	if cleared != hostMemoryPrompt(mention, "beta is the replica") {
		t.Fatalf("clear did not drop only alpha: %q", cleared)
	}
	if strings.Contains(cleared, hostMemoryFactsLabel(target)) || strings.Contains(cleared, "this saved host") {
		t.Fatalf("empty target still labeled as the facts host: %q", cleared)
	}
}

func TestAIHostMemoryNoteDistinguishesReferencedHost(t *testing.T) {
	state, _ := panelState(t, nil)
	if err := state.saveHostMemoryText("host_beta", "beta is the replica"); err != "" {
		t.Fatal(err)
	}
	target := gate.SessionInfo{ID: "s1", HostID: "host_alpha", HostName: "Alpha"}
	mention := gate.SessionInfo{ID: "s2", HostID: "host_beta", HostName: "Beta"}

	onlyMention := state.aiHostMemoryNote(target, mention)
	if onlyMention != hostMemoryPrompt(mention, "beta is the replica") {
		t.Fatalf("referenced-only note:\n got %q\nwant %q", onlyMention, hostMemoryPrompt(mention, "beta is the replica"))
	}
	if strings.Contains(onlyMention, `host_id="host_alpha"`) || strings.Contains(onlyMention, `host_name="Alpha"`) {
		t.Fatalf("empty target identity leaked into referenced facts: %q", onlyMention)
	}

	if err := state.saveHostMemoryText("host_alpha", "alpha uses bookworm"); err != "" {
		t.Fatal(err)
	}
	both := state.aiHostMemoryNote(target, mention)
	if both != hostMemoryPrompt(target, "alpha uses bookworm")+hostMemoryPrompt(mention, "beta is the replica") {
		t.Fatalf("both-host note:\n got %q\nwant %q", both, hostMemoryPrompt(target, "alpha uses bookworm")+hostMemoryPrompt(mention, "beta is the replica"))
	}

	namelessTarget := gate.SessionInfo{HostID: "host_alpha"}
	namelessMention := gate.SessionInfo{HostID: "host_beta"}
	nameless := state.aiHostMemoryNote(namelessTarget, namelessMention)
	if hostMemoryFactsLabel(namelessTarget) == hostMemoryFactsLabel(namelessMention) {
		t.Fatal("labels collided without host names")
	}
	if nameless != hostMemoryPrompt(namelessTarget, "alpha uses bookworm")+hostMemoryPrompt(namelessMention, "beta is the replica") {
		t.Fatalf("nameless note:\n got %q\nwant %q", nameless, hostMemoryPrompt(namelessTarget, "alpha uses bookworm")+hostMemoryPrompt(namelessMention, "beta is the replica"))
	}
}

func TestHostMemoryInjectCapsPerHost(t *testing.T) {
	state, _ := panelState(t, nil)
	over := strings.Repeat("z", maxHostMemoryRunes+50)
	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(hostMemoryRecord{Text: over, UpdatedUnix: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetSetting(hostMemoryKey("host_long"), string(raw)); err != nil {
		t.Fatal(err)
	}
	info := gate.SessionInfo{HostID: "host_long"}
	note := state.aiHostMemoryNote(info)
	body := strings.TrimPrefix(note, "\n\n"+hostMemoryFactsLabel(info)+"\n")
	if utf8.RuneCountInString(body) != maxHostMemoryRunes {
		t.Fatalf("injected runes = %d, want %d", utf8.RuneCountInString(body), maxHostMemoryRunes)
	}
}

func TestHostMemoryPromptEmpty(t *testing.T) {
	info := gate.SessionInfo{HostID: "host_x", HostName: "X"}
	if hostMemoryPrompt(info, "") != "" || hostMemoryPrompt(info, "  ") != "" {
		t.Fatal("empty prompt should be omitted")
	}
	got := hostMemoryPrompt(info, "uses nftables")
	if !strings.HasPrefix(got, "\n\n"+hostMemoryFactsLabel(info)+"\n") || !strings.Contains(got, "uses nftables") {
		t.Fatalf("prompt = %q", got)
	}
	if !strings.Contains(got, `host_id="host_x"`) || !strings.Contains(got, `host_name="X"`) {
		t.Fatalf("prompt missing identity: %q", got)
	}
	nameless := hostMemoryPrompt(gate.SessionInfo{HostID: "host_y"}, "uses nftables")
	if !strings.Contains(nameless, `host_id="host_y"`) || strings.Contains(nameless, "host_name=") {
		t.Fatalf("nameless prompt = %q", nameless)
	}
}

func openHostMemoryMenu(t *testing.T, state *State) {
	t.Helper()
	state.setAIPanelVisibility(true)
	if len(state.ai.items) == 0 {
		state.ai.items = []aiItem{{kind: aiAssistant, text: "alpha beta gamma"}}
	}
	paintAt(state, panelWide)
	at := hitCenter(t, func() *gfx.Canvas { c, _ := paintAt(state, panelWide); return c }(), hitAIAnswerText.At(0))
	if result := aiMenuRightClick(state, at, hitAIAnswerText.At(0)); !result.Handled || !state.ai.panel.contextMenu.open {
		t.Fatalf("right-click did not open menu: %+v open=%v", result, state.ai.panel.contextMenu.open)
	}
}

func TestAIHostMemoryMenuRequiresSavedHost(t *testing.T) {
	withHost, _ := panelState(t, nil)
	openHostMemoryMenu(t, withHost)
	canvas, _ := paintAt(withHost, panelWide)
	if item, ok := menuHit(canvas, withHost, hitAIMenuHostMemory); !ok || item.Disabled {
		t.Fatalf("Host memory with saved host = %+v ok=%v", item, ok)
	}
	if item, ok := menuHit(canvas, withHost, hitAIMenuSaveHostMemory); !ok || item.Disabled {
		t.Fatalf("Save to host memory with saved host = %+v ok=%v", item, ok)
	}

	adhoc, _ := panelState(t, nil)
	adhoc.sessions[0].HostID = 0
	openHostMemoryMenu(t, adhoc)
	canvas, _ = paintAt(adhoc, panelWide)
	if _, ok := menuHit(canvas, adhoc, hitAIMenuHostMemory); ok {
		t.Fatal("Host memory appeared without a saved-host target")
	}
	if _, ok := menuHit(canvas, adhoc, hitAIMenuSaveHostMemory); ok {
		t.Fatal("Save to host memory appeared without a saved-host target")
	}
	if _, ok := hitByID(canvas, hitAIHostMemory); ok {
		t.Fatal("title-bar Host memory appeared without a saved-host target")
	}
}

func TestHostMemoryTitleBarPresentWithSavedHost(t *testing.T) {
	state, _ := panelState(t, nil)
	state.setAIPanelVisibility(true)
	canvas, _ := paintAt(state, panelWide)
	if _, ok := hitByID(canvas, hitAIHostMemory); !ok {
		t.Fatal("title-bar Host memory missing for a saved host")
	}
	clickAIPanelPage(t, state, hitAIHostMemory)
	if state.modal != modalForm || state.form.title != state.messages.AIPanel.HostMemory {
		t.Fatalf("title-bar Host memory opened modal=%v title=%q", state.modal, state.form.title)
	}
}

func TestSaveToHostMemoryAppendsRedactedAndTruncates(t *testing.T) {
	state, _ := panelState(t, nil)
	id := savedSessionCatalogID(t, state)
	existing := strings.Repeat("n", maxHostMemoryRunes-10)
	if err := state.saveHostMemoryText(id, existing); err != "" {
		t.Fatal(err)
	}
	state.setAIPanelVisibility(true)
	state.ai.items = []aiItem{{kind: aiAssistant, text: "password=secret and a long tail " + strings.Repeat("m", 40)}}
	openHostMemoryMenu(t, state)
	chooseMenu(t, state, hitAIMenuSaveHostMemory)
	if state.modal != modalForm {
		t.Fatal("Save to host memory did not open the editor")
	}
	got := state.form.value(0)
	if strings.Contains(got, "secret") {
		t.Fatalf("appended a secret: %q", got)
	}
	if utf8.RuneCountInString(got) != maxHostMemoryRunes {
		t.Fatalf("appended runes = %d, want %d (%q)", utf8.RuneCountInString(got), maxHostMemoryRunes, got)
	}
	if state.form.dialogError != state.messages.AIPanel.HostMemoryTruncated {
		t.Fatalf("truncation notice = %q", state.form.dialogError)
	}
	if !strings.HasPrefix(got, existing) {
		t.Fatalf("existing memory was not kept: %q", got)
	}
}

func TestHostMemoryHeadlessNewConversationKeepsFacts(t *testing.T) {
	model := &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }}
	state, _ := assistantTestSession(t, model)
	id := savedSessionCatalogID(t, state)
	const fact = "this host prefers nftables"
	if err := state.saveHostMemoryText(id, fact); err != "" {
		t.Fatal(err)
	}

	state.setAIPanelVisibility(true)
	ask(state, "what firewall is in use?", agent.ModeAsk)
	pumpUntil(t, state, "first answer", func() bool {
		model.mu.Lock()
		n := len(model.requests)
		model.mu.Unlock()
		return state.ai.run == nil && n >= 1
	})

	model.mu.Lock()
	first := model.requests[0].System
	model.mu.Unlock()
	target := state.aiTarget()
	block := hostMemoryPrompt(target, fact)
	if !strings.Contains(first, block) {
		t.Fatalf("first system missing host memory block:\n%s", first)
	}
	if !strings.Contains(block, `host_id="`+id+`"`) {
		t.Fatalf("injected block missing catalog ID: %q", block)
	}
	factsAt := strings.Index(first, hostMemoryFactsLabel(target))
	if factsAt < 0 || !strings.Contains(first[:factsAt], "You are an SSH operations assistant") {
		t.Fatal("host memory was not appended after DefaultSystem")
	}

	state.aiNewConversation()
	ask(state, "say the firewall again", agent.ModeAsk)
	pumpUntil(t, state, "second answer", func() bool {
		model.mu.Lock()
		n := len(model.requests)
		model.mu.Unlock()
		return state.ai.run == nil && n >= 2
	})
	model.mu.Lock()
	second := model.requests[1].System
	model.mu.Unlock()
	if !strings.Contains(second, block) {
		t.Fatalf("new conversation dropped host memory:\n%s", second)
	}

	raw, ok := hostMemorySetting(t, state, id)
	if !ok {
		t.Fatal("stored setting missing after send")
	}
	if rec := decodeHostMemory(t, raw); rec.Text != fact {
		t.Fatalf("stored record = %+v", rec)
	}

	other := state.aiHostMemoryNote(gate.SessionInfo{HostID: "host_not_" + id})
	if other != "" {
		t.Fatalf("a different host received %q", other)
	}
}

func TestHostMemoryJoinTruncatesAtCap(t *testing.T) {
	existing := strings.Repeat("e", maxHostMemoryRunes-4)
	got, truncated := joinHostMemory(existing, "password=secret extra")
	if !truncated || utf8.RuneCountInString(got) != maxHostMemoryRunes {
		t.Fatalf("got %q truncated=%v runes=%d", got, truncated, utf8.RuneCountInString(got))
	}
	if strings.Contains(got, "secret") {
		t.Fatalf("join leaked a secret: %q", got)
	}
}
