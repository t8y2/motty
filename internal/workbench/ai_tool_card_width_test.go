package workbench

import (
	"fmt"
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/ai/llm"
	"motty/internal/ai/tools"
)

func TestAIToolCardsFollowConversationWidth(t *testing.T) {
	state, _ := panelState(t, nil)
	outsideTolerance := func(got, want float32) bool {
		delta := got - want
		return delta < -1 || delta > 1
	}
	cases := []aiItem{
		{kind: aiTool, status: aiToolDone, call: llm.ToolCall{Name: tools.NameSFTPWrite, Arguments: `{"path":"/a"}`}, result: "ok"},
		{kind: aiTool, status: aiToolDone, call: llm.ToolCall{Name: tools.NameSFTPWrite, Arguments: `{"path":"/a/much/longer/file"}`}, result: strings.Repeat("long output with extra detail ", 4)},
		{kind: aiTool, status: aiToolDone, call: llm.ToolCall{Name: tools.NameSFTPRead, Arguments: `{"path":"/b"}`}, result: "a short result"},
		{kind: aiTool, status: aiToolRunning, call: llm.ToolCall{Name: tools.NameTerminalRead}},
	}
	for _, width := range []float32{280, 480, 640} {
		for _, expanded := range []bool{false, true} {
			t.Run(fmt.Sprintf("width=%v/expanded=%v", width, expanded), func(t *testing.T) {
				var list ui.ListState
				canvas := new(gfx.Canvas)
				canvas.SetTree(&tree)
				page := ui.NewPage(ui.PageConfig{Tree: &tree, Root: shellPageRoot, Theme: &state.theme})
				cell, cellHeight := canvas.MonoCellSize(aiSizes.mono, state.terminalFontFace)
				views := make([]aiRowView, len(cases))
				for i := range cases {
					views[i].expanded = expanded
					state.aiBuild(canvas, &views[i], &cases[i], width-2*aiPad, cell, cellHeight, aiToolTitle(state.messages.AIPanel, cases[i].call.Name))
				}
				page.Draw(canvas, gfx.Rect{Width: width, Height: 550}, func() {
					ui.List(&list, len(cases), func(row ui.ListRow) {
						i := row.Index
						root := row.Element.PadSides(aiGap, aiPad, aiGap, aiPad)
						state.declareAIRow(root, aiRowFrame{}, i, &views[i], &cases[i])
					}).Fill()
				})
				cards := 0
				for _, rect := range canvas.Rectangles() {
					if rect.Color != state.pal.line || rect.Radius != radius.control || rect.Bounds.Height < aiToolHeader {
						continue
					}
					cards++
					if outsideTolerance(rect.Bounds.X, aiPad) || outsideTolerance(rect.Bounds.Width, width-2*aiPad) {
						t.Errorf("card %d: x=%v width=%v, want x=%v width=%v", cards, rect.Bounds.X, rect.Bounds.Width, aiPad, width-2*aiPad)
					}
				}
				if cards != len(cases) {
					t.Fatalf("found %d rendered cards, want %d", cards, len(cases))
				}
			})
		}
	}
}
