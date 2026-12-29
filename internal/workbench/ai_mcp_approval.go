package workbench

import "github.com/vivaui/viva/app"

// mcpQuietApprovalSetting makes a question from an external agent a system
// notification while Motty is in the background, not a window over the user's
// work.
const mcpQuietApprovalSetting = "ai.mcp.approval_notify"

// inBackground reports whether the user is working somewhere else: the window
// has no keyboard focus, is minimized or is hidden in the tray.
func (state *State) inBackground() bool {
	return state.windowInactive || state.WindowMinimized() || state.windowVisible != nil && !state.windowVisible()
}

// raiseForApproval brings the window that will ask the user forward, or tells
// the user that a question waits there. It runs on the window's thread, before
// the question is added.
func (window *hubWindow) raiseForApproval() {
	if window.show == nil {
		return
	}
	state := window.state
	// A window whose assistant was never opened has not read its settings.
	_, _ = state.aiStore()
	if state.ai.settings.mcpQuietApproval && state.inBackground() {
		if state.externalApprovalWaiting() {
			return // already told, and the questions wait together
		}
		// The text names no command: it can show on a locked screen.
		messages := state.messages.AISettings
		if state.options.Notify(app.Notification{
			Title: productText(messages.MCPApprovalWaiting),
			Body:  productText(messages.MCPApprovalWaitingBody),
		}) == nil {
			return
		}
		// Without a notification service the question would go unseen.
	}
	window.show()
}

func (state *State) externalApprovalWaiting() bool {
	waiting := false
	state.ai.eachConversation(func(c *aiConversation) {
		for _, approval := range c.approvals {
			waiting = waiting || approval.external
		}
	})
	return waiting
}
