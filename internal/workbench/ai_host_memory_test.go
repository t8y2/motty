package workbench

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"motty/internal/ai/agent"
	"motty/internal/ai/gate"
	"motty/internal/ai/llm"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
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

func openPinnedDetachedHostMemoryView(t *testing.T, application *app.Application, host *remoteWindowHost) (*State, *detachedPanelWindow, *headless.Session, string, *int) {
	t.Helper()
	host.acceptTopmost = true
	state, _, _ := newModuleWindowTestState(t, application)
	t.Cleanup(state.Close)
	withModel(t, state)
	raiseCalls := 0
	state.options.Raise = func() { raiseCalls++ }
	addReadyTargetSession(t, state, 701, "pinned-host", "10.0.7.1")
	const catalogID = "host_pinned_assistant"
	state.hosts[len(state.hosts)-1].CatalogID = catalogID
	state.sessions[len(state.sessions)-1].host.CatalogID = catalogID
	state.ai.items = []aiItem{{kind: aiAssistant, text: "nginx listens on :8443"}}
	state.setAIPanelOpen(true)
	if !state.detachSidePanelAt(sidePanelAssistant, nil) {
		t.Fatal("assistant panel did not detach")
	}
	win := state.moduleWindows.panels[sidePanelAssistant]
	if win == nil || win.closed {
		t.Fatal("detached assistant window was not recorded")
	}
	view, err := headless.Open(win.config(480, 760, nil), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatalf("headless.Open detached assistant: %v", err)
	}
	t.Cleanup(view.Close)
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	pin, ok := detachedHitByID(view, detachedPanelPinIDs[sidePanelAssistant])
	if !ok || pin.Bounds.Width <= 0 {
		t.Fatal("detached assistant titlebar has no pin button")
	}
	if err := view.Click(pin.Bounds.X+pin.Bounds.Width/2, pin.Bounds.Y+pin.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	if !win.pinned() {
		t.Fatal("detached assistant window did not pin")
	}
	return state, win, view, catalogID, &raiseCalls
}

func clickDetachedHit(t *testing.T, view *headless.Session, id gfx.ID) {
	t.Helper()
	hit, ok := detachedHitByID(view, id)
	if !ok || hit.Bounds.Width <= 0 {
		t.Fatalf("detached window missing hit %v", id)
	}
	if err := view.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
}

func clickDetachedMenuLabel(t *testing.T, view *headless.Session, label string) {
	t.Helper()
	hit, ok := snapshotMenuHit(view, label)
	if !ok || hit.Bounds.Width <= 0 {
		t.Fatalf("detached menu missing item %q", label)
	}
	if err := view.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
}

func openDetachedAIMenu(t *testing.T, view *headless.Session, state *State) {
	t.Helper()
	row, ok := detachedHitByID(view, hitAIAnswerText.At(0))
	if !ok || row.Bounds.Width <= 0 {
		t.Fatal("detached assistant missing message row")
	}
	if err := view.RightClick(row.Bounds.X+row.Bounds.Width/2, row.Bounds.Y+row.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	if !state.ai.panel.contextMenu.open {
		t.Fatal("right-click in detached assistant did not open context menu")
	}
}

func TestHostMemoryPinnedDetachedAssistantEditor(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, win, view, catalogID, raiseCalls := openPinnedDetachedHostMemoryView(t, application, host)

		assertOwnedByDetached := func(label string) {
			t.Helper()
			if !win.formOpen || win.form.title != state.messages.AIPanel.HostMemory {
				t.Fatalf("%s: detached formOpen=%v title=%q", label, win.formOpen, win.form.title)
			}
			if state.modal != modalNone {
				t.Fatalf("%s: leaked onto main workbench modal=%v", label, state.modal)
			}
			if *raiseCalls != 0 {
				t.Fatalf("%s: raised main window %d times", label, *raiseCalls)
			}
			mainCanvas, _ := paintAt(state, panelWide)
			if _, ok := hitByID(mainCanvas, hitFormFieldList.At(0)); ok {
				t.Fatalf("%s: form field painted on main workbench", label)
			}
			if _, ok := hitByID(mainCanvas, hitFormSubmit); ok {
				t.Fatalf("%s: form submit painted on main workbench", label)
			}
			if _, ok := detachedHitByID(view, hitFormFieldList.At(0)); !ok {
				t.Fatalf("%s: form field missing from detached window", label)
			}
			if _, ok := detachedHitByID(view, hitFormSubmit); !ok {
				t.Fatalf("%s: form submit missing from detached window", label)
			}
			if !win.pinned() {
				t.Fatalf("%s: detached window lost pin state", label)
			}
		}

		// 1. Open from title-bar button on pinned detached window, type multiline text,
		// Tab to Save, and submit with Enter.
		clickDetachedHit(t, view, hitAIHostMemory)
		assertOwnedByDetached("titlebar")
		if got := view.Snapshot().Focused; got != hitFormFieldList.At(0) {
			t.Fatalf("initial focus = %v, want %v", got, hitFormFieldList.At(0))
		}
		if err := view.Type("debian 12"); err != nil {
			t.Fatal(err)
		}
		if err := view.Keys("enter"); err != nil {
			t.Fatal(err)
		}
		if err := view.Type("uses nftables"); err != nil {
			t.Fatal(err)
		}
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
		if !win.formOpen {
			t.Fatal("Enter inside multiline host memory field closed the form")
		}
		if got := win.form.value(0); got != "debian 12\nuses nftables" {
			t.Fatalf("detached editor text = %q, want %q", got, "debian 12\nuses nftables")
		}
		if got := state.ai.input.String(); got != "" {
			t.Fatalf("typing leaked into assistant composer: %q", got)
		}

		// Tab from textarea -> Cancel -> Save, then press Enter to submit.
		if err := view.Keys("tab"); err != nil {
			t.Fatal(err)
		}
		if got := view.Snapshot().Focused; got != hitFormCancel {
			t.Fatalf("focus after first Tab = %v, want Cancel (%v)", got, hitFormCancel)
		}
		if err := view.Keys("tab"); err != nil {
			t.Fatal(err)
		}
		if got := view.Snapshot().Focused; got != hitFormSubmit {
			t.Fatalf("focus after second Tab = %v, want Save (%v)", got, hitFormSubmit)
		}
		if err := view.Keys("enter"); err != nil {
			t.Fatal(err)
		}
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
		if win.formOpen || state.modal != modalNone {
			t.Fatalf("Enter on Save did not dismiss form: detached=%v modal=%v", win.formOpen, state.modal)
		}
		if got := state.loadHostMemory(catalogID); got != "debian 12\nuses nftables" {
			t.Fatalf("saved host memory = %q, want %q", got, "debian 12\nuses nftables")
		}

		// 2. Open from context menu "Host memory", edit text, and dismiss with Escape.
		openDetachedAIMenu(t, view, state)
		clickDetachedMenuLabel(t, view, state.messages.AIPanel.HostMemory)
		assertOwnedByDetached("context menu Host memory")
		if got := view.Snapshot().Focused; got != hitFormFieldList.At(0) {
			t.Fatalf("context menu initial focus = %v, want %v", got, hitFormFieldList.At(0))
		}
		if err := view.Type(" discard"); err != nil {
			t.Fatal(err)
		}
		if err := view.Keys("escape"); err != nil {
			t.Fatal(err)
		}
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
		if win.formOpen || state.modal != modalNone {
			t.Fatalf("Escape did not dismiss detached form: detached=%v modal=%v", win.formOpen, state.modal)
		}
		if got := state.loadHostMemory(catalogID); got != "debian 12\nuses nftables" {
			t.Fatalf("Escape persisted changes: %q", got)
		}

		// 3. Open from context menu "Save to host memory" and dismiss with Cancel.
		openDetachedAIMenu(t, view, state)
		clickDetachedMenuLabel(t, view, state.messages.AIPanel.MenuSaveHostMemory)
		assertOwnedByDetached("context menu Save to host memory")
		wantAppended := "debian 12\nuses nftables\nnginx listens on :8443"
		if got := win.form.value(0); got != wantAppended {
			t.Fatalf("Save to host memory draft = %q, want %q", got, wantAppended)
		}
		clickDetachedHit(t, view, hitFormCancel)
		if win.formOpen || state.modal != modalNone {
			t.Fatalf("Cancel did not dismiss detached form: detached=%v modal=%v", win.formOpen, state.modal)
		}
		if got := state.loadHostMemory(catalogID); got != "debian 12\nuses nftables" {
			t.Fatalf("Cancel persisted appended text: %q", got)
		}

		// 4. Open from context menu "Save to host memory" and submit with Save button.
		openDetachedAIMenu(t, view, state)
		clickDetachedMenuLabel(t, view, state.messages.AIPanel.MenuSaveHostMemory)
		assertOwnedByDetached("context menu Save to host memory submit")
		clickDetachedHit(t, view, hitFormSubmit)
		if win.formOpen || state.modal != modalNone {
			t.Fatalf("Save button did not dismiss detached form: detached=%v modal=%v", win.formOpen, state.modal)
		}
		if got := state.loadHostMemory(catalogID); got != wantAppended {
			t.Fatalf("saved host memory = %q, want %q", got, wantAppended)
		}
	})
}

func TestHostMemoryDetachedWindowCloseClearsOpenEditor(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, win, view, _, _ := openPinnedDetachedHostMemoryView(t, application, host)
		clickDetachedHit(t, view, hitAIHostMemory)
		if !win.formOpen || state.modal != modalNone {
			t.Fatalf("expected open detached form: detached=%v modal=%v", win.formOpen, state.modal)
		}

		win.onClosed()
		if win.formOpen || win.form.count != 0 {
			t.Fatalf("closing detached window left form state: open=%v count=%d", win.formOpen, win.form.count)
		}
		if state.modal != modalNone || state.form.count != 0 {
			t.Fatalf("closing detached window left main modal stuck: modal=%v count=%d", state.modal, state.form.count)
		}

		state.setAIPanelVisibility(true)
		mainCanvas, _ := paintAt(state, panelWide)
		if _, ok := hitByID(mainCanvas, hitFormFieldList.At(0)); ok {
			t.Fatal("reopening docked assistant showed a stuck form on the main window")
		}
	})
}

func TestHostMemoryDockedPathOpensOnMainWindow(t *testing.T) {
	state, _ := panelState(t, nil)
	id := savedSessionCatalogID(t, state)
	state.setAIPanelVisibility(true)
	state.ai.items = []aiItem{{kind: aiAssistant, text: "docked note"}}

	// Title-bar button opens on the main workbench window and Escape closes it.
	paintAt(state, panelWide)
	clickAIPanelPage(t, state, hitAIHostMemory)
	if state.modal != modalForm || state.form.title != state.messages.AIPanel.HostMemory {
		t.Fatalf("docked titlebar opened modal=%v title=%q", state.modal, state.form.title)
	}
	mainCanvas, _ := paintAt(state, panelWide)
	if _, ok := hitByID(mainCanvas, hitFormFieldList.At(0)); !ok {
		t.Fatal("docked form field missing from main workbench")
	}
	if _, ok := hitByID(mainCanvas, hitFormSubmit); !ok {
		t.Fatal("docked form submit missing from main workbench")
	}
	state.Key(gfx.KeyEvent{Key: gfx.KeyEscape, Target: hitFormFieldList.At(0)})
	if state.modal != modalNone {
		t.Fatalf("Escape did not dismiss docked form: modal=%v", state.modal)
	}

	// Context menu "Host memory" opens on the main window and Cancel closes it.
	openHostMemoryMenu(t, state)
	chooseMenu(t, state, hitAIMenuHostMemory)
	if state.modal != modalForm || state.form.title != state.messages.AIPanel.HostMemory {
		t.Fatalf("docked Host memory menu opened modal=%v title=%q", state.modal, state.form.title)
	}
	state.Click(hitFormCancel)
	if state.modal != modalNone {
		t.Fatalf("Cancel did not dismiss docked form: modal=%v", state.modal)
	}

	// Context menu "Save to host memory" opens on the main window and Save stores it.
	openHostMemoryMenu(t, state)
	chooseMenu(t, state, hitAIMenuSaveHostMemory)
	if state.modal != modalForm || state.form.value(0) != "docked note" {
		t.Fatalf("docked Save to host memory opened modal=%v value=%q", state.modal, state.form.value(0))
	}
	state.Click(hitFormSubmit)
	if state.modal != modalNone {
		t.Fatalf("Save did not close docked form: modal=%v", state.modal)
	}
	if got := state.loadHostMemory(id); got != "docked note" {
		t.Fatalf("docked Save stored %q, want %q", got, "docked note")
	}
}
