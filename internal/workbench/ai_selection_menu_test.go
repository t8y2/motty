package workbench

import (
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/text"
	"motty/internal/ai/agent"
	"motty/internal/term"
)

func TestAISelectionMenu(t *testing.T) {
	for _, name := range []string{"docked", "drawer"} {
		t.Run(name, func(t *testing.T) {
			state, _ := panelState(t, nil)
			state.ai.items = []aiItem{{kind: aiAssistant, text: "before selected after"}}
			state.setAIPanelOpen(true)
			view := openWorkbenchHeadless(t, state)
			if name == "drawer" {
				if err := view.Resize(int(panelNarrow.Width), int(panelNarrow.Height)); err != nil {
					t.Fatal(err)
				}
			}
			checkAISelectionMenu(t, state, view)
		})
	}
}

func TestDetachedAISelectionMenu(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, _ *remoteWindowHost) {
		state, _, _ := newModuleWindowTestState(t, application)
		state.ai.items = []aiItem{{kind: aiUser, text: "before selected after"}}
		state.setAIPanelOpen(true)
		if !state.detachSidePanelAt(sidePanelAssistant, nil) {
			t.Fatal("could not detach assistant")
		}
		win := state.moduleWindows.panels[sidePanelAssistant]
		view, err := headless.Open(win.config(480, 760, nil), nil, headless.Options{Scale: 1})
		if err != nil {
			t.Fatal(err)
		}
		defer view.Close()
		checkAISelectionMenu(t, state, view)
	})
}

func checkAISelectionMenu(t *testing.T, state *State, view *headless.Session) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var clipboard string
	state.options.SetClipboardText = func(s string) error { clipboard = s; return nil }
	state.ai.input.Insert("草稿")
	state.ai.input.SetSelection(text.Range{End: 2})
	must(view.Frame())
	must(view.Rest())
	r := findPaintedText(t, view, "before selected after")
	x, y := r.X+r.Width/2, r.Y+r.Height/2
	must(view.DoubleClick(x, y))
	must(view.Rest())
	if got, _ := state.ai.panel.aiTextSelectionText(); got != "selected" {
		t.Fatalf("double click selected %q", got)
	}
	menu := func(label string) {
		t.Helper()
		must(view.RightClick(x, y))
		must(view.Rest())
		row, ok := snapshotMenuHit(view, label)
		if !ok {
			t.Fatalf("missing menu item %q", label)
		}
		clickRectCenter(t, view, row.Bounds)
		must(view.Rest())
	}
	must(view.RightClick(x, y))
	must(view.Rest())
	must(view.Keys("Escape"))
	must(view.Rest())
	if state.ai.panel.contextMenu.open || !state.ai.panel.hasAITextSelection() {
		t.Fatal("Escape should dismiss the menu and keep the selection")
	}
	menu(state.messages.MenuCopy)
	if clipboard != "selected" || state.ai.input.String() != "草稿" {
		t.Fatal("copy changed the draft or missed the selection")
	}
	clipboard = "unrelated"
	menu(state.messages.AIPanel.MenuAddSelection)
	if got := state.ai.input.String(); got != "草稿\n\nselected" || clipboard != "unrelated" || state.ai.run != nil {
		t.Fatalf("draft %q, clipboard %q", got, clipboard)
	}
	if view.Snapshot().Focused != hitAIInput {
		t.Fatalf("focus did not reach composer: %v", view.Snapshot().Focused)
	}
	if !state.ai.input.Undo() || state.ai.input.String() != "草稿" {
		t.Fatal("undo did not restore the draft")
	}
}

func TestTerminalSelectionToAI(t *testing.T) {
	state, shell := panelState(t, nil)
	view := openWorkbenchHeadless(t, state)
	shell.say("\x1b[2J\x1b[Hstart   output  end")
	state.Wake()
	session := &state.sessions[0]
	screen := session.term.screen
	session.term.selection.selectRange(screen.PointAt(term.Position{Column: 6}), screen.PointAt(term.Position{Column: 13}))
	state.setAIMode(agent.ModeAgent)
	state.openTerminalMenu(session)
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	clickRectCenter(t, view, dualHitLabel(t, view, state.messages.AIPanel.MenuAddSelection))
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if state.ai.input.String() != "  output" || state.ai.mode != agent.ModeAgent || !state.aiPanelVisible() || state.ai.run != nil || view.Snapshot().Focused != hitAIInput {
		t.Fatalf("draft %q, mode %v, open %t, focus %v", state.ai.input.String(), state.ai.mode, state.aiPanelVisible(), view.Snapshot().Focused)
	}
}

func TestAISelectionRespectsAttachmentBudget(t *testing.T) {
	state, _ := panelState(t, nil)
	state.ai.attaching = 1
	value := strings.Repeat("输出", aiLongTextChars)
	state.addAISelection(value)
	if len(state.ai.attachments) != 1 || state.ai.attachments[0].file.Text != value || state.ai.attaching != 1 {
		t.Fatal("long selection lost text or released another attachment's pending slot")
	}
	state.ai.attaching = aiMaxAttachments - 1
	state.addAISelection(value)
	if len(state.ai.attachments) != 1 || state.ai.notice == "" || state.ai.input.String() != "" {
		t.Fatal("full attachment queue did not reject another selection")
	}
}
