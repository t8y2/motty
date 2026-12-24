package workbench

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"motty/internal/ai/gate"
	"motty/internal/ai/llm"
	"motty/internal/ai/risk"
	"motty/internal/ai/store"
	"motty/internal/sshconn"

	"github.com/vivaui/viva/gfx"
)

var (
	panelWide   = gfx.Size{Width: 1400, Height: 900}
	panelNarrow = gfx.Size{Width: 800, Height: 600}
)

// quietModel answers every request with one line of text.
type quietModel struct{ answer string }

func (model quietModel) Stream(context.Context, llm.Request) (<-chan llm.Event, error) {
	out := make(chan llm.Event, 2)
	out <- llm.Event{Kind: llm.EventText, Text: model.answer}
	out <- llm.Event{Kind: llm.EventDone}
	close(out)
	return out, nil
}

// Models returns an empty model list for this test provider.
func (quietModel) Models(context.Context) ([]llm.ModelInfo, error) { return nil, nil }

// panelState is a window with one live session and the assistant pointed at a
// temporary database, painted once at the wide size. It has no model yet.
func panelState(t testing.TB, model llm.Provider) (*State, *fakeShell) {
	t.Helper()
	world, options := newWorld(t)
	options.Invalidate = func() {}
	options.AIStorePath = filepath.Join(t.TempDir(), "ai.db")
	if model != nil {
		options.AIProvider = func(store.Provider) llm.Provider { return model }
	}
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	fake := connect(t, state, world)
	fake.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseConnected })
	state.Wake()
	shell := fake.shell(t)
	shell.say("\x1b[0m")
	state.Wake()
	state.Paint(&gfx.Canvas{}, panelWide)
	return state, shell
}

func TestAIDefaultModelPickerSearchesByProviderAndPersists(t *testing.T) {
	state, _ := panelState(t, quietModel{})
	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"alpha", "beta"} {
		if err := db.SaveProvider(store.Provider{ID: id, Name: id, Kind: store.KindOpenAI, Enabled: true}); err != nil {
			t.Fatal(err)
		}
		models := []store.Model{{Name: "chat", Enabled: true}}
		selected := "chat"
		if id == "alpha" {
			// alpha starts on a different model so overwriting every
			// provider's selection would show up as a changed value here.
			models = append([]store.Model{{Name: "alpha-chat", Enabled: true}}, models...)
			selected = "alpha-chat"
		}
		if err := db.SaveModels(id, models); err != nil {
			t.Fatal(err)
		}
		if err := db.SetProviderModel(id, selected); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.SetPreferredProvider("alpha"); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsAssistant)
	driver := paneDriver(t, state, panelWide)
	clickPaintedHit(t, driver, hitAIDefaultModelSelect)
	if err := driver.Type("beta"); err != nil {
		t.Fatal(err)
	}
	if err := driver.Key(gfx.KeyEnter, 0); err != nil {
		t.Fatal(err)
	}
	provider, selections, err := db.ModelSelections()
	if err != nil || provider != "beta" || selections["alpha"] != "alpha-chat" || selections["beta"] != "chat" {
		t.Fatalf("provider = %q, selections = %v, error = %v", provider, selections, err)
	}
	clickPaintedHit(t, driver, hitAIDefaultModelSelect)
	if err := driver.Type("alpha"); err != nil {
		t.Fatal(err)
	}
	for _, hit := range driver.Snapshot().Hits {
		if hit.Role == gfx.RoleOption && !hit.IsLabel && hit.Label == "chat" {
			clickPaintedHit(t, driver, hit.ID)
			break
		}
	}
	provider, selections, err = db.ModelSelections()
	if err != nil || provider != "alpha" || selections["alpha"] != "chat" || selections["beta"] != "chat" {
		t.Fatalf("provider after click = %q, selections = %v, error = %v", provider, selections, err)
	}
	clickPaintedHit(t, driver, hitAIDefaultModelSelect)
	if err := driver.Type("no-such-model"); err != nil {
		t.Fatal(err)
	}
	if err := driver.Key(gfx.KeyEnter, 0); err != nil {
		t.Fatal(err)
	}
	provider, selections, err = db.ModelSelections()
	if err != nil || provider != "alpha" || selections["alpha"] != "chat" || selections["beta"] != "chat" {
		t.Fatalf("provider after unmatched search = %q, selections = %v, error = %v", provider, selections, err)
	}
}

// withModel chooses a default model, as the settings section does.
func withModel(t testing.TB, state *State) {
	t.Helper()
	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SaveProvider(store.Provider{ID: "p", Name: "Work", Kind: store.KindOpenAI, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := db.SetDefaultModel("p", "gpt-x"); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
}

func paintAt(state *State, size gfx.Size) (*gfx.Canvas, []string) {
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	var texts []string
	for _, text := range canvas.Texts() {
		texts = append(texts, text.Value)
	}
	return &canvas, texts
}

// clickAIPanelPage delivers a click on one of the panel's page-declared title
// controls in the event pass of a paint, where the page reads it, and runs the
// actions the page deferred, as the runtime does after an event pass.
func clickAIPanelPage(t testing.TB, state *State, id gfx.ID) {
	t.Helper()
	clickAIPanelPageAt(t, state, panelWide, id)
}

func clickAIPanelPageAt(t testing.TB, state *State, size gfx.Size, id gfx.ID) {
	t.Helper()
	var canvas gfx.Canvas
	canvas.BeginEventPass(id, gfx.ClickInfo{})
	state.Paint(&canvas, size)
	canvas.EndEventPass()
	canvas.RunAfterPaint()
}

// aiDrawerDismiss is the hit that dismisses the open assistant drawer: the
// page's Drawer paints its backdrop over the window.
func aiDrawerDismiss(canvas *gfx.Canvas) (gfx.Hit, bool) {
	for _, hit := range canvas.Hits() {
		if hit.Backdrop {
			return hit, true
		}
	}
	return gfx.Hit{}, false
}

func panelHit(t testing.TB, canvas *gfx.Canvas, id gfx.ID) gfx.Hit {
	t.Helper()
	hit, ok := hitByID(canvas, id)
	if !ok {
		t.Fatalf("hit %d is not painted", id)
	}
	return hit
}

// aiMenuRowNamed finds a row of an open assistant menu by its label: the menu
// rows are the painted hits with the menu item role.
func aiMenuRowNamed(canvas *gfx.Canvas, label string) (gfx.Hit, bool) {
	for _, hit := range canvas.Hits() {
		if hit.Role == gfx.RoleMenuItem && hit.Label == label {
			return hit, true
		}
	}
	return gfx.Hit{}, false
}

func aiMenuRow(t testing.TB, canvas *gfx.Canvas, label string) gfx.Hit {
	t.Helper()
	hit, ok := aiMenuRowNamed(canvas, label)
	if !ok {
		t.Fatalf("no assistant menu row %q is painted", label)
	}
	return hit
}

// aiMenuBackdrop is the hit that dismisses the open menu: the whole window.
func aiMenuBackdrop(canvas *gfx.Canvas) (gfx.Hit, bool) {
	for _, hit := range canvas.Hits() {
		if hit.Backdrop {
			return hit, true
		}
	}
	return gfx.Hit{}, false
}

// clickMenuItem delivers a click on an open menu's row in an event pass, where
// the menu's declaration reads it, and runs the actions deferred after it.
func clickMenuItem(t testing.TB, state *State, hit gfx.Hit) {
	t.Helper()
	clickMenuItemByID(t, state, hit.ID)
}

func clickMenuItemByID(t testing.TB, state *State, id gfx.ID) {
	t.Helper()
	if id.IsZero() {
		t.Fatal("a menu row or escape target is not painted")
	}
	var canvas gfx.Canvas
	canvas.BeginEventPass(id, gfx.ClickInfo{})
	state.Paint(&canvas, panelWide)
	canvas.EndEventPass()
	canvas.RunAfterPaint()
}

// clickAIMenuRow opens the painted row named label in an event pass.
func clickAIMenuRow(t testing.TB, state *State, label string) {
	t.Helper()
	canvas, _ := paintAt(state, panelWide)
	clickMenuItem(t, state, aiMenuRow(t, canvas, label))
}

func terminalColumns(state *State) int {
	cols, _ := state.sessions[0].term.screen.Size()
	return cols
}

func hasText(texts []string, part string) bool {
	for _, text := range texts {
		if strings.Contains(text, part) {
			return true
		}
	}
	return false
}

func conversationFixture(state *State) {
	state.ai.items = []aiItem{
		{kind: aiUser, text: "why is nginx down?"},
		{kind: aiReasoning, text: "The user wants the service state."},
		{kind: aiAssistant, text: "Let me check.\n\n```sh\nsystemctl status nginx\n```\n\nDone."},
		{kind: aiTool, call: llm.ToolCall{ID: "1", Name: "terminal_exec", Arguments: `{"command":"systemctl status nginx"}`}, status: aiToolRunning, risk: risk.Low},
		{kind: aiTool, call: llm.ToolCall{ID: "2", Name: "terminal_exec", Arguments: `{"command":"sudo systemctl restart nginx"}`}, status: aiToolWaiting, risk: risk.Medium},
		{kind: aiTool, call: llm.ToolCall{ID: "3", Name: "terminal_exec", Arguments: `{"command":"cat /etc/hostname"}`}, status: aiToolDone, risk: risk.Low, result: "web-1\nsecond line of output"},
		{kind: aiTool, call: llm.ToolCall{ID: "4", Name: "terminal_exec", Arguments: `{"command":"rm -rf build"}`}, status: aiToolFailed, risk: risk.High, result: "rm: build: Permission denied"},
		{kind: aiTool, call: llm.ToolCall{ID: "5", Name: "sftp_remove", Arguments: `{"path":"/var/log/old.log"}`}, status: aiToolDenied},
		{kind: aiNotice, text: "the model said no"},
	}
}

func approvalFixture(state *State, level risk.Level, needsText bool) *aiApproval {
	approval := &aiApproval{reply: make(chan aiAnswer, 1), request: gate.Request{
		Tool: "terminal_exec", Summary: "rm -rf /", NeedsText: needsText, Confirm: "erase",
		Assessment: risk.Assessment{Level: level, Reasons: []string{"deletes everything", "cannot be undone"}, Safer: "ls /"},
	}}
	state.ai.approvals = append(state.ai.approvals, approval)
	state.setAIPanelVisibility(true)
	return approval
}

// pumpWindow runs the window thread's wake-ups until the condition holds.
func pumpWindow(t *testing.T, state *State, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !done() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out; items: %+v", state.ai.items)
		}
		state.Wake()
		time.Sleep(2 * time.Millisecond)
	}
}

func nextFrameAfterPaint(state *State) (time.Duration, bool) {
	canvas, _ := paintAt(state, panelWide)
	return canvas.NextFrame()
}
