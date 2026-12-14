package workbench

import (
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

const (
	aiApprovalPopupWidth  = float32(380)
	aiApprovalPopupMargin = float32(16)
	aiApprovalPopupShare  = float32(0.36)
)

// aiApprovalPopupVisible reports whether pending approval questions should
// appear as a floating bottom-right card instead of inside the assistant
// sidebar. Fullscreen remote desktops do not render the sidebar, so pending
// approvals always use the floating card there.
func (state *State) aiApprovalPopupVisible() bool {
	if len(state.ai.approvals) == 0 {
		return false
	}
	return !state.aiPanelVisible() || state.fullscreenDesktop() != nil
}

// declareAIApprovalPopup declares a floating approval card in the bottom-right
// corner of the workspace when an approval arrives while the assistant sidebar
// is closed. It reuses the same approval card and controls as the sidebar
// without opening the sidebar or resizing terminals.
func (state *State) declareAIApprovalPopup() {
	if !state.aiApprovalPopupVisible() {
		return
	}
	ai, panel := &state.ai, &state.ai.panel
	size := gfx.Size{Width: ui.PageBounds().Width, Height: ui.PageBounds().Height}
	area := gfx.Rect{Width: size.Width, Height: size.Height}
	if state.fullscreenDesktop() == nil {
		area = state.toolbarDockFrame(size, state.terminalPage())
	}
	width := min(aiApprovalPopupWidth, max(area.Width-2*aiApprovalPopupMargin, 0))
	if width < 220 {
		width = min(aiApprovalPopupWidth, max(size.Width-2*aiApprovalPopupMargin, 0))
	}
	if width <= 0 {
		return
	}

	approval := ai.approvals[0]
	if canvas := ui.Canvas(); canvas != nil {
		state.aiLayoutApprovalSummary(canvas, approval, width)
	}
	layout := &panel.approvalLay
	minCardHeight := aiApprovalMinimum(approval.request.NeedsText)
	chromeHeight := minCardHeight - aiApprovalMinDetails
	maxHeight := max(area.Height-2*aiApprovalPopupMargin, minCardHeight)
	spare := max(maxHeight-chromeHeight, aiApprovalMinDetails)
	unexpandedMax := max(min(area.Height*aiApprovalPopupShare, spare), aiApprovalMinDetails)
	room := min(layout.detailsH, unexpandedMax)
	if layout.expanded {
		room = min(layout.detailsH, spare)
	}
	layout.room = max(room, aiApprovalMinDetails)
	layout.roomExpanded = max(min(layout.detailsH, spare), aiApprovalMinDetails)
	cardHeight := min(chromeHeight+layout.room, maxHeight)

	card := gfx.Rect{
		X:      area.X + area.Width - width - aiApprovalPopupMargin,
		Y:      area.Y + area.Height - cardHeight - aiApprovalPopupMargin,
		Width:  width,
		Height: cardHeight,
	}
	if minX := area.X + aiApprovalPopupMargin; card.X < minX {
		card.X = minX
	}
	if minY := area.Y + aiApprovalPopupMargin; card.Y < minY {
		card.Y = minY
	}
	panel.approvalPopupRect = card

	if panel.approvalPopupOver == nil {
		panel.approvalPopupOver = state.paintAIApprovalPopupOver
	}
	panel.body.approvalDetails = ui.Box{}

	ui.Part(aiPanelPart)
	ui.Key("approval-popup")
	ui.Overlay(ui.OverlaySpec{Band: ui.Band(aiApprovalPopupLayer), Bounds: card}).
		Radius(radius.popup).Shadow(gfx.ShadowMD).
		HitWith(hitAIApprovalPopup, state.messages.AIPanel.ApprovalTitle, gfx.HitOptions{Role: gfx.RoleGroup, SkipFocus: true, SkipTab: true}).
		DrawOver(panel.approvalPopupOver).
		Children(func() {
			state.declareAIApproval(&panel.body, panel.approvalLay.room)
		})
}

func (state *State) paintAIApprovalPopupOver(*ui.DrawContext) {
	panel := &state.ai.panel
	if len(state.ai.approvals) > 0 {
		panel.approvalLay.bounds = panel.body.approvalDetails.Rect()
		panel.approvalLay.scroll = panel.body.approvalDetails.ScrollState()
	}
}
