//go:build !windows

package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/ai/agent"
	"motty/internal/ai/llm"
)

// A question the assistant raises while its sidebar is closed appears as a
// floating bottom-right approval card without forcing the sidebar open or
// closing an open monitor drawer. Explicitly opening the sidebar from that card
// still reconciles with the narrow monitor drawer so only one drawer shows.
func TestApprovalFloatingPopupKeepsNarrowMonitorUntilSidebarOpens(t *testing.T) {
	model := &scriptedModel{turn: func(index int, request llm.Request) []llm.Event {
		if index == 0 {
			return toolTurn("terminal_exec", `{"command":"touch created-by-assistant"}`)
		}
		return textTurn("finished")
	}}
	state, _ := assistantSession(t, model)
	id := state.deck.ActiveWorkspace()
	c, _ := state.deck.Context(id)
	c.MonitorOpen = true
	_ = state.deck.SetContext(id, c)
	state.Resize(gfx.Size{Width: 760, Height: 700})
	if !state.monitorShown(id) || !state.monitorDrawer(state.viewport) {
		t.Fatal("the monitor should be the narrow drawer")
	}

	ask(state, "make a file", agent.ModeAgent)
	pumpUntil(t, state, "the approval question", func() bool { return len(state.ai.approvals) == 1 })
	if state.aiPanelVisible() {
		t.Fatal("the question should not force open the assistant sidebar")
	}
	if !state.aiApprovalPopupVisible() {
		t.Fatal("the question should show the floating approval popup")
	}
	if !state.monitorShown(id) {
		t.Fatal("the floating approval popup should leave the monitor drawer open")
	}

	// Explicitly opening the sidebar from the popup still closes the narrow monitor drawer.
	state.Click(hitAIApprovalOpenPanel)
	if !state.aiPanelVisible() {
		t.Fatal("clicking the open-panel button should open the assistant sidebar")
	}
	if state.monitorShown(id) {
		t.Fatal("opening the assistant should close the narrow monitor drawer")
	}
	state.aiAnswerApproval(false)
	pumpUntil(t, state, "the run to end", func() bool { return state.ai.run == nil })
}
