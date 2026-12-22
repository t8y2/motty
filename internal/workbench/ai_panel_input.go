package workbench

import (
	"fmt"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/ai/agent"
	"motty/internal/ai/risk"
	"motty/internal/ai/store"
)

const (
	aiAutoRows           = 8 // the most rows the box grows to by itself
	aiMaxReasons         = 4
	aiApprovalPad        = float32(10)
	aiApprovalMinDetails = float32(48) // leave a usable scroll viewport above the actions
	// aiApprovalDetailsShare bounds the room a pending question's details take
	// from the panel's height ahead of the message box and the history.
	aiApprovalDetailsShare = float32(0.55)
	aiApprovalHeader       = aiApprovalPad + 24
	aiApprovalCardPad      = aiApprovalPad - 1 // the card's own padding at its sides and foot
	aiConfirmLabel         = float32(18)       // the confirmation instruction line
	aiConfirmGap           = float32(2)        // between that line and its field
	aiConfirmField         = float32(32)       // the confirmation field
	aiConfirmFoot          = float32(8)        // the card's foot margin under the field
	aiButtonHeight         = float32(30)
	aiSendSize             = float32(28)
	aiComposerBar          = float32(48) // the row under the text: the model chip and Send
	aiComposerTarget       = float32(32) // the compact target selector above the text
	aiComposerMargin       = float32(8)  // between the box and the panel's edges
	aiComposerLineGap      = float32(7)  // between the rows of the box's text
	aiComposerPad          = float32(8)  // the box's padding above and below the text
	aiBottomTopPad         = float32(7)  // the bottom's padding above the approval card
	aiBottomPadding        = float32(12)
	aiMentionRow           = float32(28)
)

// aiApprovalMinimum is the least height the approval card needs: its title row,
// a details viewport that can be read, its action row and, for a request that
// needs the confirmation word, that line and its field. declareAIBottom
// reserves it before the history is laid out, and declareAIApproval builds the
// card from the same sizes so the reservation cannot drift from what it paints.
func aiApprovalMinimum(needsText bool) float32 {
	height := aiApprovalHeader + aiApprovalCardPad + aiApprovalMinDetails + aiButtonHeight + 2 // border
	if needsText {
		height += aiConfirmLabel + aiConfirmGap + aiConfirmField + aiConfirmFoot
	}
	return height
}

// aiComposerMinimum is the least height of the message box: the target row, one
// editable line inside the box's padding, and the action row under it.
func aiComposerMinimum(barHeight, fontSizeM float32) float32 {
	return aiComposerTarget + fontSizeM + aiComposerLineGap + aiComposerPad + barHeight
}

// aiApprovalLayout keeps the wrapped command and the scroll area for the
// question at the front of the approval queue.
type aiApprovalLayout struct {
	summary  []string
	summaryH float32
	// detailsH is the height of everything the details area holds: the
	// command, the target, the reasons and the safer way. room is what the
	// bottom reserved for that area this frame (see aiApprovalDetailsRoom).
	detailsH, room float32
	// roomExpanded is what the details would get with expanded set, so the
	// size button is offered only when expanding gives them more.
	roomExpanded float32
	// expanded lifts the share bound for the question on show: its details
	// take all the room the card's rows and the message box's minimum leave.
	expanded bool
	wrapped  []string
	request  *aiApproval
	key      int
	bounds   gfx.Rect
	scroll   *ui.ScrollState
}

// aiApprovalDetailsRoom is the height the pending question's details are
// given. The user decides by reading them, not by typing, so they come ahead
// of the message box the user may have dragged tall and of the history, which
// scrolls anyway: as much as the details need, up to aiApprovalDetailsShare of
// the panel, and never less than aiApprovalMinDetails. spare is what is left
// once the card's fixed rows and the message box's minimum are reserved.
func aiApprovalDetailsRoom(need, panelHeight, spare float32, expanded bool) float32 {
	share := aiApprovalDetailsShare
	if expanded {
		share = 1
	}
	room := min(need, panelHeight*share, spare)
	return max(room, aiApprovalMinDetails)
}

// aiBody holds where the panel's hand-painted parts went once its layout was
// done: the controls and fields that are not flex elements. The composer chips
// and the message box are page elements; their boxes are kept so the menus can
// hang above the chips and the native editor can paint into the box.
type aiBody struct {
	close, history, newChat                  ui.Box
	list, messageContent, navigation         ui.Box
	approvalDetails                          ui.Box
	box, modelChip, scopeChip, reasoningChip ui.Box
}

// aiPrepareBottom measures what the declaration of the bottom needs to know
// before it is declared, and returns the height of the message box. The box grows
// with the text, up to a few rows, and scrolls beyond that; the text is wrapped
// and laid out by the box itself (components.TextareaLayout).
func (state *State) aiPrepareBottom(canvas *gfx.Canvas, width float32) (boxHeight float32) {
	ai, panel := &state.ai, &state.ai.panel
	theme := state.Theme()
	lineHeight := theme.Metrics.FontSizeM + aiComposerLineGap
	boxWidth := width + 2*aiPad - 2*aiComposerMargin
	s := &panel.pageScratch
	s.composerBarHeight = aiComposerBar
	s.wrapComposerOptions = state.aiComposerRowMinWidth(canvas) > boxWidth
	if s.wrapComposerOptions {
		s.composerBarHeight += aiSendSize + 4
	}
	rows := max(panel.inputLayout.RowCount(canvas, theme, ai.input.String(), boxWidth, false), 2) // two rows to begin with
	state.aiSyncMentions()
	state.aiLayoutChips(canvas, width)
	if len(ai.approvals) > 0 {
		state.aiLayoutApprovalSummary(canvas, ai.approvals[0], width)
	}
	height := float32(min(rows, aiAutoRows))*lineHeight + aiComposerPad + s.composerBarHeight + aiComposerTarget
	if limit := panel.rect.Height * 0.6; limit > height {
		height = min(max(height, ai.composerHeight), limit)
	}
	return height
}

// aiComposerRowMinWidth accounts for the chips' minimum sizes, fixed buttons,
// padding and gaps. Extra options move above the action row when it cannot fit.
func (state *State) aiComposerRowMinWidth(canvas *gfx.Canvas) float32 {
	ai, m := &state.ai, state.messages.AIPanel
	_, hasModel := state.aiModelText()
	_, _, hasReasoning := state.aiCurrentModelReasoning()
	if !hasModel || !hasReasoning && ai.mode == agent.ModeAsk {
		return 0
	}
	mode := m.ModeAsk
	if ai.mode != agent.ModeAsk {
		mode = m.ModeAgent
	}
	width := float32(24+3*5+20) + 2*aiSendSize + canvas.TextWidthWeight(mode, metrics.FontSizeS, gfx.WeightMedium)
	width += 29
	width += 56 + 5 // model chip
	if hasReasoning {
		width += 50 + 5
	}
	if ai.mode == agent.ModeAgent {
		width += aiSendSize + 5 // upload
		width += 52 + 5 + canvas.TextWidthWeight(state.aiScopeName(state.aiAutoUpTo()), metrics.FontSizeS, gfx.WeightMedium)
	}
	return width
}

// aiByteOffset is the byte offset of the n-th character of value.
func aiByteOffset(value string, n int) int {
	for offset := range value {
		if n == 0 {
			return offset
		}
		n--
	}
	return len(value)
}

// declareAIBottom declares what sits under the messages, from the top down: the
// notice, the pinned question, the sessions an @ can name and the message box.
// The divider above is the first pixel of the 8 pixels between it and them.
//
// The box is a stack of the native editor and the row under it, so the editor
// keeps its surface and text input while the chips, the attach and upload
// buttons and Send are ordinary page elements painted over it.
func (state *State) declareAIBottom(body *aiBody, boxHeight float32) {
	ai, panel, pal := &state.ai, &state.ai.panel, state.pal
	state.declareUsagePanel()
	if ai.meter.dismissed != ai.input.String() {
		ai.meter.dismissed = ""
	}
	bottom := ui.Column()
	extrasHeight := float32(0)
	if ai.compacting() {
		extrasHeight += 32
	}
	if n := len(ai.commands()); n > 0 {
		extrasHeight += float32(n*aiCommandHeight + 18)
	}
	if text := state.aiNoticeText(); text != "" {
		lines := ui.Canvas().WrapLines(nil, text, aiSizes.small, gfx.WeightRegular, max(panel.rect.Width-2*aiPad-20, 1), 6)
		extrasHeight += 12 + float32(len(lines))*aiSizes.smallLine + 8
	}
	if len(panel.mentions) > 0 {
		extrasHeight += 6 + float32(len(panel.mentions))*aiMentionRow + 8
	}
	if panel.chipRows > 0 {
		extrasHeight += float32(panel.chipRows)*(aiChipHeight+aiChipGap) - aiChipGap + 8
	}
	extrasHeight = min(extrasHeight, 96)
	if len(ai.approvals) > 0 {
		// Reserve fixed controls and bounded extras so history cannot squeeze them out.
		approvalMin := aiApprovalMinimum(ai.approvals[0].request.NeedsText)
		reserved := 2*aiComposerMargin + aiBottomTopPad + approvalMin
		available := panel.rect.Height - aiTitleRow - 1 // divider
		if panel.pageScratch.showSetup {
			available -= panel.pageScratch.setupReservation(panel.rect.Width)
		}
		// Bound extras to preserve fixed composer rows and the last editable line.
		composerMin := aiComposerMinimum(panel.pageScratch.composerBarHeight, state.Theme().Metrics.FontSizeM)
		// The details grow past their minimum before the message box keeps
		// more than its own minimum; the box's preferred height is untouched.
		layout := &panel.approvalLay
		spare := available - reserved - composerMin + aiApprovalMinDetails
		layout.room = aiApprovalDetailsRoom(layout.detailsH, panel.rect.Height, spare, layout.expanded)
		layout.roomExpanded = aiApprovalDetailsRoom(layout.detailsH, panel.rect.Height, spare, true)
		reserved += layout.room - aiApprovalMinDetails
		extrasHeight = min(extrasHeight, max(available-reserved-composerMin, 0))
		reserved += extrasHeight
		// Temporarily shrink dragged boxes for approvals without changing the user's preferred height.
		boxHeight = min(boxHeight, max(available-reserved, 0))
		if layout.detailsH > layout.room+1 {
			// The details still scroll: the question is what is being read, so
			// the box keeps only its last editable line until it is answered.
			boxHeight = min(boxHeight, composerMin)
		}
		bottom.Shrink(1).MinHeight(boxHeight + reserved)
	}
	bottom.Children(func() {
		aboveComposer := ui.Column().PadSides(aiBottomTopPad, aiPad, 0, aiPad).Gap(8)
		if len(ai.approvals) > 0 {
			aboveComposer.Shrink(1)
		}
		aboveComposer.Children(func() {
			if len(ai.approvals) > 0 {
				state.declareAIApproval(body, panel.rect.Height)
			}
			extras := func() {
				state.declareCommands()
				if ai.compacting() {
					ui.Row().Height(24).Gap(8).FillWidth().Items(ui.Center).Children(func() {
						ui.Column().Grow(1).Height(1).Background(pal.line)
						ui.Spinner().Size(14, 14)
						ui.Text(state.compactText(4)).Color(pal.muted).FontSize(aiSizes.small)
						ui.Column().Grow(1).Height(1).Background(pal.line)
					})
				}
				if text := state.aiNoticeText(); text != "" {
					ui.Column().PadSides(6, 10, 6, 10).Background(withAlpha(pal.danger, 0.12)).Radius(radius.control).Children(func() {
						ui.Paragraph(text, 6).FontSize(aiSizes.small).Weight(gfx.WeightRegular).Color(pal.danger).LineHeight(aiSizes.smallLine)
					})
				}
				if len(panel.mentions) > 0 {
					ui.Column().Pad(3).Border(1, pal.line).Background(pal.surface).Radius(radius.popup).Children(func() {
						for index, name := range panel.mentions {
							state.declareAIMention(index, name)
						}
					})
				}
				if panel.chipRows > 0 {
					state.declareAIChips()
				}
			}
			if len(ai.approvals) > 0 || ai.composerHeight > 0 {
				// Omit extras when their budget cannot cover the gap and a positive viewport.
				if extrasHeight > 8 {
					ui.Scroll().Height(extrasHeight - 8).Shrink(0).Scrollbars().Children(func() {
						ui.Column().Gap(8).Children(extras)
					})
				}
			} else {
				extras()
			}
		})
		ui.Stack().Height(boxHeight).MarginSides(aiComposerMargin, aiComposerMargin, aiComposerMargin, aiComposerMargin).Children(func() {
			// The native editor is painted by its Draw, under the row declared
			// after it: the text is the editor's, the controls over it are the
			// page's.
			body.box = ui.Slot().Fill().Draw(panel.composerDraw)
			ui.Column().Fill().Justify(ui.End).Children(func() {
				state.declareAIComposerRow(body)
			})
		})
	})
}

// declareAIComposerRow declares the row along the bottom of the message box:
// the mode, the model and the other chips at the left, attach, upload and Send
// at the right. Extra options sit above it when the panel is narrow.
func (state *State) declareAIComposerRow(body *aiBody) {
	ai := &state.ai
	running := ai.run != nil || ai.meter.job != nil
	_, hasModel := state.aiModelText()
	disabled := !running && (!state.aiCanSend() || !hasModel)
	_, _, hasReasoning := state.aiCurrentModelReasoning()
	wrap := ai.panel.pageScratch.wrapComposerOptions
	if wrap {
		ui.Row().Height(aiSendSize+4).PadSides(0, 12, 8, 12).Gap(5).Items(ui.Center).Children(func() {
			if hasReasoning {
				body.reasoningChip = state.declareAIReasoningChip()
			}
			if ai.mode == agent.ModeAgent {
				body.scopeChip = state.declareAIAutoScopeChip()
			}
			ui.Spacer()
		})
	}
	ui.Row().Height(aiSendSize+8).PadSides(0, 12, 6, 12).Gap(5).Items(ui.Center).Children(func() {
		state.declareAIModePill()
		if hasModel {
			body.modelChip = state.declareAIModelChip()
			if hasReasoning && !wrap {
				body.reasoningChip = state.declareAIReasoningChip()
			}
			if ai.mode == agent.ModeAgent && !wrap {
				body.scopeChip = state.declareAIAutoScopeChip()
			}
		}
		ui.Spacer()
		if hasModel && !ai.panel.history && (len(ai.items) > 0 || running) {
			state.declareUsageRing()
		}
		state.declareAIAttachButton()
		if ai.mode == agent.ModeAgent {
			state.declareAIUploadButton()
		}
		state.declareAISendButton(running, disabled)
	})
}

// declareAISendButton declares Send, or Stop while a request is running, as the
// round button in the corner of the box. The focus ring is two pixels outside
// the button.
func (state *State) declareAISendButton(running, disabled bool) {
	pal, m := state.pal, state.messages.AIPanel
	canvas := ui.Canvas()
	fill, foreground := pal.accent, pal.onAccent
	icon, label := iconArrowUp, m.Send
	if running {
		icon, label = iconRecordStop, m.Stop
	}
	switch {
	case disabled:
		fill, foreground = pal.surfaceHot, pal.faint
	case canvas != nil && (canvas.Pressed() == hitAISend || canvas.Hovered() == hitAISend):
		fill = pal.accentHot
	}
	ui.Stack().Size(aiSendSize, aiSendSize).Shrink(0).Children(func() {
		if !disabled && canvas != nil && canvas.FocusVisible() == hitAISend {
			ui.Column().Fill().Margin(-2).Background(withAlpha(pal.focus, 0.5)).Radius(aiSendSize/2 + 2)
		}
		ui.Column().Fill().Center().Background(fill).Radius(aiSendSize/2).
			HitWith(hitAISend, label, gfx.HitOptions{Role: gfx.RoleButton, Disabled: disabled, Hint: label}).Children(func() {
			if running {
				// Stop is a solid square; the lucide stop glyph is a circle in a
				// circle, twice round inside this round button.
				ui.Column().Size(10, 10).Background(foreground).Radius(2)
			} else {
				arrow := lucideIcons[icon]
				arrow.Stroke = 3 // the glyph's 2 reads thin on a filled button
				ui.Icon(arrow).Size(16, 16).Color(foreground)
			}
		})
	})
}

// paintAIComposerTextarea paints the message box's surface, text and text hit
// into the page element that reserves it. It runs while the page is painted,
// before the chips declared after it, so the native editing surface stays under
// the row and keeps the whole box as its pointer target.
func (state *State) paintAIComposerTextarea(d *ui.DrawContext) {
	ai, panel, m := &state.ai, &state.ai.panel, state.messages.AIPanel
	theme := state.Theme()
	value := ai.input.String()
	focused := d.Canvas.Focused() == hitAIInput
	selection, composition := ai.input.Selection(), ai.input.Composition
	placeholder := m.InputPlaceholder
	if ai.mode == agent.ModeAsk {
		placeholder = m.InputPlaceholderAsk
	}
	snapshot := components.TextareaSnapshot{
		ID: hitAIInput, Label: m.InputLabel, Value: value, Placeholder: placeholder,
		Focused: focused, HideEditorText: true, ShowCaret: selection.Start == selection.End,
		Layout: &panel.inputLayout, InsetTop: aiComposerTarget, InsetBottom: panel.pageScratch.composerBarHeight - 8,
		SelectionStart: aiByteOffset(value, selection.Start), SelectionEnd: aiByteOffset(value, selection.End),
		Caret: aiByteOffset(value, ai.input.Caret()),
	}
	if marked, composing := composition(); composing {
		snapshot.CompositionStart = aiByteOffset(value, marked.Start)
		snapshot.CompositionEnd = aiByteOffset(value, marked.End)
	}
	components.PaintTextarea(d.Canvas, theme, d.Rect, snapshot)
}

// declareAIMention declares one session the @ before the caret can name.
func (state *State) declareAIMention(index int, name mentionName) {
	panel, pal := &state.ai.panel, state.pal
	id := hitAIMentions.At(index)
	var background gfx.Color
	if canvas := ui.Canvas(); canvas != nil && (panel.mentionIndex == index || canvas.FocusVisible() == id) {
		background = pal.surfaceHot
	}
	label := "@" + name.name
	ui.Row().Height(aiMentionRow).FillWidth().PadX(8).Gap(10).Items(ui.Center).Background(background).Radius(radius.item).
		HitWith(id, label, gfx.HitOptions{Role: gfx.RoleButton, Hint: name.detail, Selected: panel.mentionIndex == index, SkipTab: true}).Children(func() {
		ui.Text(label).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.text).LineHeight(18).Ellipsis().Grow(1)
		ui.Text(name.detail).FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(16).MaxWidth(120).Ellipsis()
	})
}

// aiNoticeText is the line above the message box: why the last send did
// nothing, or that the database is unusable. Not having a model is not a
// notice; the setup card says it.
func (state *State) aiNoticeText() string {
	ai, panel := &state.ai, &state.ai.panel
	if ai.notice != "" && ai.notice != errNoAIModel.Error() {
		return ai.notice
	}
	if ai.storeErr != nil {
		if panel.storeNotice == "" || panel.storeNoticeFor != ai.storeErr {
			panel.storeNoticeFor = ai.storeErr
			panel.storeNotice = fmt.Sprintf(state.messages.AIPanel.NoticeStoreError, ai.storeErr)
		}
		return panel.storeNotice
	}
	return ""
}

// aiLayoutApprovalSummary wraps every line of the pinned question's command
// in the terminal's font, which sets the height of the box it is painted in.
// The details area scrolls, so the whole command is laid out and read in
// full before the user decides on it.
func (state *State) aiLayoutApprovalSummary(canvas *gfx.Canvas, approval *aiApproval, width float32) {
	layout := &state.ai.panel.approvalLay
	if layout.request != approval {
		layout.request = approval
		layout.key++
		layout.expanded = false
	}
	cell, cellHeight := canvas.MonoCellSize(aiSizes.mono, state.terminalFontFace)
	// A command never wraps into more lines than it has bytes, so len+1 never truncates.
	layout.summary, _ = aiMonoWrap(layout.summary[:0], approval.request.Summary, max(int((width-2*aiApprovalPad-12)/cell), 8), len(approval.request.Summary)+1)
	layout.summaryH = aiBlockHeight(len(layout.summary), cellHeight, aiBoxPad)
	layout.detailsH = layout.summaryH + 8 + state.aiApprovalNotesHeight(canvas, approval, width-2*aiApprovalPad-12)
}

// aiApprovalNotesHeight measures what declareAIApprovalDetails puts under the
// command, with the same fonts, line heights, margins and line limits, so the
// room reserved for the details matches what they paint.
func (state *State) aiApprovalNotesHeight(canvas *gfx.Canvas, approval *aiApproval, width float32) float32 {
	layout := &state.ai.panel.approvalLay
	request := &approval.request
	assessment := &request.Assessment
	width = max(width, 1)
	lines := func(value string, size, weight, width float32, limit int) float32 {
		layout.wrapped = canvas.WrapLines(layout.wrapped[:0], value, size, weight, max(width, 1), limit)
		return float32(max(len(layout.wrapped), 1))
	}
	height := float32(0)
	if request.SessionLabel != "" {
		target := state.messages.AIPanel.Target + ": " + request.SessionLabel
		height += lines(target, aiSizes.small, gfx.WeightRegular, width, 0)*aiSizes.smallLine + 8
	}
	if len(assessment.Reasons) > 0 {
		for index, reason := range assessment.Reasons {
			if index == aiMaxReasons {
				break
			}
			height += lines(reason, aiSizes.approval, gfx.WeightRegular, width-12, 2) * aiSizes.approvalLine
		}
		height += 4
	}
	if assessment.Safer != "" {
		height += aiSizes.approvalLine + lines(assessment.Safer, aiSizes.approval, gfx.WeightRegular, width, 2)*aiSizes.approvalLine + 4
	}
	return height
}

// declareAIApproval declares the pinned question (a border is inside the padding,
// hence one pixel less of it): what is asked, how risky it is,
// the command, why, a safer way, the word that confirms it, and the answer.
func (state *State) declareAIApproval(body *aiBody, maxDetailsHeight float32) {
	ai, panel, pal := &state.ai, &state.ai.panel, state.pal
	m := state.messages.AIPanel
	approval := ai.approvals[0]
	request := &approval.request
	assessment := &request.Assessment
	foreground, fill := state.aiRiskColors(assessment.Level)
	title := m.ApprovalTitle
	if approval.escalation {
		foreground, fill = pal.accent, pal.accentSoft
		title = m.EscalationTitle
	}

	ui.Column().FillWidth().Shrink(1).PadSides(0, aiApprovalCardPad, aiApprovalCardPad, aiApprovalCardPad).Background(pal.surface).Border(1, withAlpha(foreground, 0.7)).Radius(radius.popup).Children(func() {
		ui.Row().Height(aiApprovalHeader).Items(ui.Start).Children(func() {
			ui.Text(title).FontSize(metrics.FontSizeM).Bold().Color(pal.text).LineHeight(20).Grow(1).MarginSides(8, 0, 0, 0)
			state.declareAIApprovalTools(approval)
			if !approval.escalation {
				ui.Row().Height(16).PadX(6).Center().Shrink(0).MarginSides(10, 0, 0, 0).Background(fill).Radius(radius.control).Children(func() {
					ui.Text(state.aiRiskText(assessment.Level)).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(foreground).LineHeight(14)
				})
			}
		})
		// Let long details scroll while the confirmation field and actions stay in view.
		ui.KeyInt(panel.approvalLay.key)
		body.approvalDetails = ui.Scroll().MinHeight(panel.approvalLay.room).MaxHeight(max(maxDetailsHeight, panel.approvalLay.room)).Scrollbars().Children(func() {
			state.declareAIApprovalDetails(approval)
		})
		if request.NeedsText {
			if panel.confirmFor != approval || panel.confirmFormat != m.ConfirmFmt {
				panel.confirmFor, panel.confirmFormat = approval, m.ConfirmFmt
				panel.confirmText = fmt.Sprintf(m.ConfirmFmt, request.Confirm)
			}
			ui.Column().MarginSides(0, 0, aiConfirmFoot, 0).Children(func() {
				ui.Text(panel.confirmText).FontSize(aiSizes.small).Weight(gfx.WeightMedium).Color(pal.text).LineHeight(aiConfirmLabel).MarginSides(0, 0, aiConfirmGap, 0)
				if !panel.confirmBound {
					panel.confirmField.Bind(&ai.confirm)
					panel.confirmBound = true
				}
				ui.TextField(&panel.confirmField, m.ConfirmField, request.Confirm, ui.WithID(hitAIConfirm)).Height(aiConfirmField)
			})
		}
		ui.Row().Height(aiButtonHeight).Gap(8).Items(ui.Center).Children(func() {
			// More questions behind this one.
			if more := len(ai.approvals) - 1; more > 0 {
				if panel.moreCount != more || panel.moreFormat != m.ApprovalMoreFmt {
					panel.moreCount, panel.moreFormat = more, m.ApprovalMoreFmt
					panel.moreText = fmt.Sprintf(m.ApprovalMoreFmt, more)
				}
				ui.Text(panel.moreText).FontSize(metrics.FontSizeS).Color(pal.muted).Ellipsis().Grow(1)
			} else {
				ui.Spacer()
			}
			approveLabel, declineLabel := m.Approve, m.Decline
			if approval.escalation {
				approveLabel, declineLabel = m.EscalationApprove, m.EscalationDecline
			}
			allowed := !request.NeedsText || strings.TrimSpace(ai.confirm.String()) == request.Confirm
			ui.Button(declineLabel).Small().Outline().Hit(hitAIDecline, declineLabel).MinWidth(92).Height(aiButtonHeight).Shrink(0)
			approve := ui.Button(approveLabel).Primary().Small().Hit(hitAIApprove, approveLabel).MinWidth(92).Height(aiButtonHeight).Shrink(0).Disabled(!allowed)
			if !approval.escalation && request.Assessment.Level >= risk.High {
				approve.Danger()
			}
		})
	})
}

// declareAIApprovalTools declares the card's own buttons beside its title: copy
// the command, so it can be read or checked elsewhere, and give the details all
// the room the panel can spare. The size button is offered only while
// expanding would give the details more room, or to give that room back.
func (state *State) declareAIApprovalTools(approval *aiApproval) {
	panel, m := &state.ai.panel, state.messages.AIPanel
	layout := &panel.approvalLay
	ui.Row().Height(20).Gap(2).Shrink(0).MarginSides(6, 0, 0, 0).Items(ui.Center).Children(func() {
		icon := iconCopy
		if panel.copied == approval.request.Summary {
			if left := aiCopiedFor - (state.now() - panel.copiedAt); left > 0 {
				icon = iconCheck
				if canvas := ui.Canvas(); canvas != nil {
					canvas.RequestFrameIn(left)
				}
			}
		}
		state.declareIconButton(hitAIApprovalCopy, icon, m.ApprovalCopy, false, iconButtonQuiet).Size(20, 20)
		if layout.expanded || layout.roomExpanded > layout.room+1 {
			size, hint := iconChevronsExpand, m.ApprovalExpand
			if layout.expanded {
				size, hint = iconChevronsCollapse, m.ApprovalCollapse
			}
			state.declareIconButtonWithOptions(hitAIApprovalSize, size, hint, false, iconButtonQuiet, 0, gfx.HitOptions{Expanded: layout.expanded}).Size(20, 20)
		}
		if !state.aiPanelVisible() && state.fullscreenDesktop() == nil {
			state.declareIconButton(hitAIApprovalOpenPanel, iconBot, m.Title, false, iconButtonQuiet).Size(20, 20)
		}
	})
}

func (state *State) declareAIApprovalDetails(approval *aiApproval) {
	panel, pal, m := &state.ai.panel, state.pal, state.messages.AIPanel
	request := &approval.request
	assessment := &request.Assessment
	ui.Column().Height(panel.approvalLay.summaryH).MarginSides(0, 0, 8, 0).Pad(aiBoxPad).Background(pal.terminal).Radius(radius.item).Children(func() {
		for _, line := range panel.approvalLay.summary {
			ui.Text(line).FontSize(aiSizes.mono).MonoFace(state.terminalFontFace).Color(pal.text)
		}
	})
	if request.SessionLabel != "" {
		ui.Text(m.Target+": "+request.SessionLabel).MaxLines(0).FontSize(aiSizes.small).Color(pal.text).LineHeight(aiSizes.smallLine).MarginSides(0, 0, 8, 0)
	}
	if len(assessment.Reasons) > 0 {
		ui.Column().MarginSides(0, 0, 4, 0).Children(func() {
			for index, reason := range assessment.Reasons {
				if index == aiMaxReasons {
					break
				}
				ui.Row().Items(ui.Start).Children(func() {
					ui.Text("•").FontSize(aiSizes.approval).Color(pal.muted).LineHeight(aiSizes.approvalLine).Width(12)
					ui.Paragraph(reason, 2).FontSize(aiSizes.approval).Weight(gfx.WeightRegular).Color(pal.muted).LineHeight(aiSizes.approvalLine).Grow(1)
				})
			}
		})
	}
	if assessment.Safer != "" {
		ui.Column().MarginSides(0, 0, 4, 0).Children(func() {
			ui.Text(m.ApprovalSafer).FontSize(aiSizes.approval).Weight(gfx.WeightMedium).Color(pal.text).LineHeight(aiSizes.approvalLine)
			ui.Paragraph(assessment.Safer, 2).FontSize(aiSizes.approval).Weight(gfx.WeightRegular).Color(pal.muted).LineHeight(aiSizes.approvalLine)
		})
	}
}

// paintAIBottom paints into the slots of the bottom the parts that are not page
// elements, in the order the keyboard visits them: the pinned question's field
// and buttons. The message box, the chips and Send are declared by the page; this
// only keeps the geometry the wheel, the target selector and the menus read.
func (state *State) paintAIBottom(canvas *gfx.Canvas, body *aiBody) {
	ai, panel := &state.ai, &state.ai.panel
	if len(ai.approvals) > 0 {
		panel.approvalLay.bounds = body.approvalDetails.Rect()
		panel.approvalLay.scroll = body.approvalDetails.ScrollState()
	}

	// The message box, with the model chip and Send inside it.
	box := body.box.Rect()
	panel.targetBounds = gfx.Rect{X: box.X + 8, Y: box.Y + 6, Width: max(box.Width-16, 0), Height: 24}
	panel.composer = box
	panel.boxHeight = box.Height
}

// declareAIReasoningChip declares the pill in the message box that shows and controls
// the reasoning effort of the current model.
func (state *State) declareAIReasoningChip() ui.Box {
	pal, m := state.pal, state.messages.AIPanel
	effort := state.aiEffectiveReasoningEffort()
	label := state.aiReasoningEffortLabel(effort)
	displayText := m.ReasoningEffort + ": " + label
	hint := m.ReasoningEffortHint + "\n" + displayText

	fill := pal.surfaceSoft
	if canvas := ui.Canvas(); canvas != nil && (canvas.Pressed() == hitAIReasoningChip || canvas.Hovered() == hitAIReasoningChip) || state.ai.panel.reasoningMenu {
		fill = pal.surfaceHot
	}
	return ui.Row().Height(aiSendSize-4).PadX(9).Gap(5).Shrink(1).MinWidth(50).Items(ui.Center).Background(fill).Radius((aiSendSize-4)/2).
		HitWith(hitAIReasoningChip, displayText, gfx.HitOptions{Role: gfx.RoleButton, Expanded: state.ai.panel.reasoningMenu, Hint: hint}).Children(func() {
		ui.Icon(lucideIcons[iconSliders]).Size(12, 12).Color(pal.muted).Shrink(0)
		ui.Text(displayText).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.muted).Ellipsis().Shrink(1)
		ui.Icon(lucideIcons[iconChevronDown]).Size(12, 12).Color(pal.muted).Shrink(0).MarginSides(0, 0, 0, 2)
		if state.ai.panel.reasoningMenu {
			state.declareAIReasoningMenu(aiChipMenuAnchor(hitAIReasoningChip, displayText))
		}
	})
}

// declareAIModePill declares the switch between Ask and Agent in the message box:
// a pill naming the mode, which a click turns into the other. Agent, the mode that
// runs commands, is the one painted in the accent.
func (state *State) declareAIModePill() {
	pal, m := state.pal, state.messages.AIPanel
	label, hint := m.ModeAsk, m.ModeHintAsk
	fill, foreground := pal.surfaceSoft, pal.muted
	if state.ai.mode != agent.ModeAsk {
		label, hint = m.ModeAgent, m.ModeHintAgent
		fill, foreground = pal.accentSoft, pal.accent
	}
	if canvas := ui.Canvas(); canvas != nil {
		if canvas.Pressed() == hitAIMode {
			fill = pal.surfaceHot
		} else if canvas.Hovered() == hitAIMode && state.ai.mode == agent.ModeAsk {
			fill = pal.surfaceHot
		}
	}
	ui.Row().Height(aiSendSize-4).PadX(10).Shrink(0).Items(ui.Center).Background(fill).Radius((aiSendSize-4)/2).
		HitWith(hitAIMode, label, gfx.HitOptions{Role: gfx.RoleButton, Value: label, Hint: hint}).Children(func() {
		ui.Text(label).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(foreground)
	})
}

// aiCurrentModelLabel formats the panel's selected model for display.
func (state *State) aiCurrentModelLabel() string {
	provider, ok := state.aiProviderByID(state.ai.modelProvider)
	if !ok {
		return state.ai.modelName
	}
	model := state.aiCurrentModel()
	if model == nil {
		model = &store.Model{Name: state.ai.modelName}
	}
	return state.aiModelLabel(store.IsCLIKind(provider.Kind), *model)
}

// declareAIModelChip declares the pill in the message box that names the model and
// opens the list of the others.
func (state *State) declareAIModelChip() ui.Box {
	pal := state.pal
	fill := pal.surfaceSoft
	if canvas := ui.Canvas(); canvas != nil && (canvas.Pressed() == hitAIModelChip || canvas.Hovered() == hitAIModelChip) || state.ai.panel.modelMenu {
		fill = pal.surfaceHot
	}
	label := state.aiCurrentModelLabel()
	accessible := fmt.Sprintf(state.messages.AIPanel.ModelChooseFmt, label)
	return ui.Row().Height(aiSendSize-4).PadX(9).Gap(5).Shrink(1).MinWidth(56).Items(ui.Center).Background(fill).Radius((aiSendSize-4)/2).
		HitWith(hitAIModelChip, accessible, gfx.HitOptions{Role: gfx.RoleButton, Expanded: state.ai.panel.modelMenu}).Children(func() {
		chipIcon, known := state.aiSelectedProviderIcon()
		if !known {
			chipIcon = lucideIcons[iconSliders]
		}
		ui.Icon(chipIcon).Size(13, 13).Color(pal.muted).Shrink(0)
		ui.Text(label).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.muted).Ellipsis().EllipsisTooltip(true).Shrink(1)
		ui.Icon(lucideIcons[iconChevronDown]).Size(12, 12).Color(pal.muted).Shrink(0).MarginSides(0, 0, 0, 2)
		if state.ai.panel.modelMenu {
			state.declareAIModelMenu(aiChipMenuAnchor(hitAIModelChip, accessible))
		}
	})
}

// declareAIAutoScopeChip declares the pill in the message box that names the
// approval scope of this conversation and opens the scopes to pick from. The chip
// carries the scope name alone: a prefix such as "Auto:" reads as a second,
// unexplained word, and the hint and the menu say what the name controls. Only
// Agent mode runs commands, so only it shows the chip. It stays live while a
// request runs: the request takes the new scope from its next action on.
func (state *State) declareAIAutoScopeChip() ui.Box {
	pal, m := state.pal, state.messages.AIPanel
	level := state.aiAutoUpTo()
	label := state.aiScopeName(level)
	foreground, icon := pal.muted, iconCircleCheck
	if level >= risk.High {
		foreground, icon = pal.warning, iconAlert
	}
	fill := pal.surfaceSoft
	if canvas := ui.Canvas(); canvas != nil && (canvas.Pressed() == hitAIAutoScope || canvas.Hovered() == hitAIAutoScope) || state.ai.panel.autoMenu {
		fill = pal.surfaceHot
	}
	return ui.Row().Height(aiSendSize-4).PadX(9).Gap(4).Shrink(0).Items(ui.Center).Background(fill).Radius((aiSendSize-4)/2).
		HitWith(hitAIAutoScope, label, gfx.HitOptions{Role: gfx.RoleButton, Hint: m.AutoScopeHint, Expanded: state.ai.panel.autoMenu}).Children(func() {
		ui.Icon(lucideIcons[icon]).Size(12, 12).Color(foreground).Shrink(0)
		ui.Text(label).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(foreground).Ellipsis()
		ui.Icon(lucideIcons[iconChevronDown]).Size(12, 12).Color(pal.muted).Shrink(0).MarginSides(0, 0, 0, 2)
		if state.ai.panel.autoMenu {
			state.declareAIAutoScopeMenu(aiChipMenuAnchor(hitAIAutoScope, label))
		}
	})
}

// aiChipMenuAnchor is where a chip's menu hangs: an invisible, zero-size element
// at the chip's top left, two pixels up, carrying the chip's identity so the
// menu's keys reach it and closing gives the focus back to it. ui.Menu leaves
// four pixels between a menu and its anchor, so the menu opens six above the
// chip.
func aiChipMenuAnchor(id gfx.ID, label string) ui.Box {
	return ui.Slot().Absolute().Left(0).Top(-2).Size(0, 0).
		HitWith(id, label, gfx.HitOptions{Role: gfx.RoleButton, SkipTab: true})
}

// aiScope is one row of the approval chip's menu.
type aiScope struct {
	level       risk.Level
	name        string
	description string
}

// aiScopes lists what the chip offers, riskiest last, with what each scope lets
// run without asking. Critical is never among them: it always asks for the typed
// word, whatever the scope.
func (state *State) aiScopes() [3]aiScope {
	m := state.messages.AIPanel
	return [3]aiScope{
		{level: risk.Low, name: m.RiskLow, description: m.AutoScopeLowDesc},
		{level: risk.Medium, name: m.RiskMedium, description: m.AutoScopeMediumDesc},
		{level: risk.High, name: m.RiskHigh, description: m.AutoScopeHighDesc},
	}
}

// aiScopeName is the chip's word for a level, from the same list the menu shows.
func (state *State) aiScopeName(level risk.Level) string {
	scopes := state.aiScopes()
	for _, scope := range scopes {
		if scope.level == level {
			return scope.name
		}
	}
	return scopes[len(scopes)-1].name
}

// aiSelectedProviderIcon is the mark of the provider this conversation asks.
func (state *State) aiSelectedProviderIcon() (gfx.Icon, bool) {
	for _, provider := range state.ai.providers {
		if provider.ID == state.ai.modelProvider {
			return aiProviderIcon(provider), true
		}
	}
	return gfx.Icon{}, false
}

// aiMenuProvider is a provider the chip's menu offers, with the models that were
// fetched or added for it.
type aiMenuProvider struct {
	id, name string
	icon     gfx.Icon
	models   []aiMenuModel
}

// aiMenuModel is a model the chip offers.
type aiMenuModel struct {
	name, label string
	current     bool
}

// aiMenuProviders lists the enabled providers and the models switched on in the
// settings, each with the conversation's current pick. A configured CLI default
// with no model row is listed alone, so the chip can still name it.
func (state *State) aiMenuProviders() []aiMenuProvider {
	ai := &state.ai
	var list []aiMenuProvider
	for _, provider := range ai.providers {
		if !provider.Enabled {
			continue
		}
		entry := aiMenuProvider{id: provider.ID, name: provider.Name, icon: aiProviderIcon(provider)}
		selected := ai.modelProvider == provider.ID && ai.modelName != ""
		providerModel := state.aiProviderModel(provider)
		listed := false
		isCLI := store.IsCLIKind(provider.Kind)
		for _, model := range ai.models {
			if model.ProviderID != provider.ID || len(entry.models) >= aiMenuModels {
				continue
			}
			if !model.Enabled && model.Name != providerModel {
				continue
			}
			current := selected && model.Name == ai.modelName
			listed = listed || current
			label := state.aiModelLabel(isCLI, model)
			entry.models = append(entry.models, aiMenuModel{name: model.Name, label: label, current: current})
		}
		if selected && !listed {
			label := state.aiModelLabel(isCLI, store.Model{Name: ai.modelName})
			entry.models = append(entry.models, aiMenuModel{name: ai.modelName, label: label, current: true})
		}
		if len(entry.models) > 0 {
			list = append(list, entry)
		}
	}
	return list
}

// declareAIModelMenu declares the chip's menu, above it: the providers, and
// beside them the models of the one that is open. anchor is the chip itself, so
// the popup is placed after the layout of the box that opened it.
func (state *State) declareAIModelMenu(anchor ui.Box) {
	panel := &state.ai.panel
	providers := state.aiMenuProviders()
	if len(providers) == 0 {
		return
	}
	m := state.messages.AIPanel
	canvas, size := ui.Canvas(), ui.PageTheme().Metrics.FontSizeM
	textWidth := func(value string) float32 {
		if canvas == nil {
			return 0
		}
		return canvas.TextWidthWeight(value, size, gfx.WeightRegular)
	}
	var providersWidth float32
	for _, provider := range providers {
		providersWidth = max(providersWidth, textWidth(provider.name))
	}
	providersWidth = max(providersWidth, textWidth(m.ModelSettings))
	providersWidth += 24 // the mark before each name
	width := aiMenuWidth(providersWidth)
	// The menus are dialogs' peers: they must paint over a drawer's content.
	ui.PopupLayer(dialogLayer)
	panel.menusShown = true
	ui.Menu(anchor, &panel.modelMenu, func(menu *ui.MenuItems) {
		menu.Above()
		menu.WidthRange(width, width)
		for index := range providers {
			provider := &providers[index]
			var modelsWidth float32
			for _, model := range provider.models {
				modelsWidth = max(modelsWidth, textWidth(model.label))
			}
			modelsMenuWidth := aiMenuWidth(modelsWidth)
			menu.Sub(provider.name, func(to *ui.MenuItems) {
				to.WidthRange(modelsMenuWidth, modelsMenuWidth)
				for row := range provider.models {
					model := &provider.models[row]
					if to.Item(model.label).Chosen(model.current).Clicked() {
						state.aiChooseModel(index, row)
					}
				}
			}).Icon(provider.icon)
		}
		// The settings page at the providers' level: it is where a model is
		// switched on or made the default, which is not this menu's to change.
		if menu.Item(m.ModelSettings).Icon(lucideIcons[iconSettings]).Clicked() {
			panel.modelMenu = false
			state.after(state.openAIModelSettings)
		}
	})
}

// openAIModelSettings shows the settings page that switches models on and
// chooses the default, so the shortcut beside the providers reaches it without
// closing the assistant first.
func (state *State) openAIModelSettings() {
	state.openSettingsCategory(settingsAssistant)
	state.selectSettingsTab(settingsTabAIProviders)
}

// declareAIAutoScopeMenu declares the approval chip's menu, above it: the scopes
// and what each lets run without asking. An item's second line carries that.
func (state *State) declareAIAutoScopeMenu(anchor ui.Box) {
	panel := &state.ai.panel
	if state.ai.mode == agent.ModeAsk {
		return
	}
	if _, hasModel := state.aiModelText(); !hasModel {
		return
	}
	canvas, theme := ui.Canvas(), ui.PageTheme()
	scopes := state.aiScopes()
	var width float32
	for _, scope := range scopes {
		item := components.ContextMenuItem{Label: scope.name, Description: scope.description, Kind: components.ContextMenuRadio}
		if canvas != nil {
			width = max(width, components.ContextMenuItemWidth(canvas, *theme, item))
		}
	}
	width = max(width, aiMenuContextWidth)
	level := state.aiAutoUpTo()
	// The menus are dialogs' peers: they must paint over a drawer's content.
	ui.PopupLayer(dialogLayer)
	panel.menusShown = true
	ui.Menu(anchor, &panel.autoMenu, func(menu *ui.MenuItems) {
		menu.Above()
		menu.WidthRange(width, width)
		for _, scope := range scopes {
			if menu.Item(scope.name).Description(scope.description).Chosen(level == scope.level).Clicked() {
				state.aiSetAutoUpTo(scope.level)
			}
		}
	})
}

// declareAIReasoningMenu declares the reasoning chip's menu, above it: the
// levels the current model supports.
func (state *State) declareAIReasoningMenu(anchor ui.Box) {
	panel := &state.ai.panel
	_, levels, ok := state.aiCurrentModelReasoning()
	if !ok || len(levels) == 0 {
		return
	}
	canvas, theme := ui.Canvas(), ui.PageTheme()
	var width float32
	for _, level := range levels {
		item := components.ContextMenuItem{Label: state.aiReasoningEffortLabel(level), Kind: components.ContextMenuRadio}
		if canvas != nil {
			width = max(width, components.ContextMenuItemWidth(canvas, *theme, item))
		}
	}
	width = max(width, aiMenuContextWidth)
	current := state.aiEffectiveReasoningEffort()
	// The menus are dialogs' peers: they must paint over a drawer's content.
	ui.PopupLayer(dialogLayer)
	panel.menusShown = true
	ui.Menu(anchor, &panel.reasoningMenu, func(menu *ui.MenuItems) {
		menu.Above()
		menu.WidthRange(width, width)
		for _, level := range levels {
			if menu.Item(state.aiReasoningEffortLabel(level)).Chosen(current == level).Clicked() {
				panel.reasoningEffort = level
				state.updateAIMeter()
			}
		}
	})
}

// aiChooseModel makes the n-th model of provider providerIndex this
// conversation's model. It changes nothing in the store: the settings' default
// and enable switches belong to the settings page alone.
func (state *State) aiChooseModel(providerIndex, n int) {
	panel := &state.ai.panel
	panel.modelMenu = false
	providers := state.aiMenuProviders()
	if providerIndex < 0 || providerIndex >= len(providers) {
		return
	}
	provider := providers[providerIndex]
	if n < 0 || n >= len(provider.models) {
		return
	}
	model := provider.models[n].name
	if !state.aiModelAvailable(provider.id, model) {
		return
	}
	state.ai.modelProvider, state.ai.modelName = provider.id, model
	state.ai.modelPinned = true
	state.updateAIMeter()
}
