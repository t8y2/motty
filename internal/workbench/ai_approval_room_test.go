package workbench

import (
	"fmt"
	"strings"
	"testing"

	"motty/internal/ai/risk"
)

// approvalRoomState is a panel whose history and message box both compete with
// a pending question for the panel's height: a long conversation, a message
// box the user dragged tall, and a command of the given number of lines.
func approvalRoomState(t *testing.T, lines int) (*State, *aiApproval) {
	t.Helper()
	state, _ := panelState(t, nil)
	withModel(t, state)
	for range 30 {
		state.ai.items = append(state.ai.items,
			aiItem{kind: aiUser, text: "a question with enough words in it that it wraps over more than one line"},
			aiItem{kind: aiAssistant, text: "an answer with enough words in it that it wraps over more than one line of the panel"})
	}
	state.ai.composerHeight = 320
	approval := approvalFixture(state, risk.High, false)
	command := make([]string, 0, lines)
	for i := range lines {
		command = append(command, fmt.Sprintf("echo step-%02d", i))
	}
	approval.request.Summary = strings.Join(command, "\n")
	return state, approval
}

// #2328: the user decides on a question by reading its command, not by typing,
// so while one is pending the command is given the room it needs, up to a
// bound, ahead of the message box the user once dragged tall and ahead of the
// history, which scrolls anyway. The box gets its height back afterwards.
func TestApprovalDetailsTakeRoomAheadOfTheMessageBox(t *testing.T) {
	state, _ := approvalRoomState(t, 20)
	paintAt(state, panelWide)
	panel := &state.ai.panel
	details := panel.approvalLay.bounds
	need := panel.approvalLay.summaryH
	limit := panel.rect.Height * aiApprovalDetailsShare
	if want := min(need, limit); details.Height+1 < want {
		t.Fatalf("approval details are %v high, want at least %v (command %v, bound %v); message box %v",
			details.Height, want, need, limit, panel.boxHeight)
	}
	minimum := aiComposerMinimum(panel.pageScratch.composerBarHeight, state.Theme().Metrics.FontSizeM)
	if panel.boxHeight+1 < minimum {
		t.Fatalf("message box squeezed below its minimum: %v < %v", panel.boxHeight, minimum)
	}
	if state.ai.composerHeight != 320 {
		t.Fatalf("the approval changed the preferred message box height to %v", state.ai.composerHeight)
	}

	state.ai.approvals = nil
	paintAt(state, panelWide)
	if panel.boxHeight+1 < 320 {
		t.Fatalf("the message box did not get its height back: %v", panel.boxHeight)
	}
}

// A short command keeps a card that fits it: the room is what the command
// needs, not the bound.
func TestApprovalDetailsOfAShortCommandStayShort(t *testing.T) {
	state, _ := approvalRoomState(t, 1)
	paintAt(state, panelWide)
	panel := &state.ai.panel
	if limit := panel.rect.Height * aiApprovalDetailsShare; panel.approvalLay.bounds.Height >= limit-1 {
		t.Fatalf("a one-line command took the whole bound: %v of %v", panel.approvalLay.bounds.Height, limit)
	}
	if panel.approvalLay.scroll != nil && panel.approvalLay.scroll.Max() > 0 {
		t.Fatalf("a short command should not scroll: max %v", panel.approvalLay.scroll.Max())
	}
}
