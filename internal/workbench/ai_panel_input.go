package workbench

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/ai/agent"
	"motty/internal/ai/reasoning"
	"motty/internal/ai/risk"
	"motty/internal/ai/store"
	"motty/internal/ai/tools"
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
	aiEditTopPad           = float32(10) // above the text of an edited question
	aiEditPadX             = float32(10) // at the sides of the edit notice and actions
	aiEditBottomPad        = float32(8)  // under the edit actions
	aiEditNoticeGap        = float32(8)  // between the edit notice and its actions
	aiEditIcon             = float32(14)
	aiEditIconGap          = float32(6)
	aiEditButtonHeight     = float32(28)
	aiEditNoticeLines      = 6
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
	close, history, newChat          ui.Box
	list, messageContent, navigation ui.Box
	approvalDetails                  ui.Box
	box, modelChip, scopeChip        ui.Box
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
	s.composerBarHeight, s.editFooterHeight = aiComposerBar, 0
	topInset := aiComposerTarget
	if panel.editRow > 0 {
		state.aiSyncMentions()
		noticeWidth := max(boxWidth-2*aiEditPadX-aiEditIcon-aiEditIconGap, 1)
		lines := canvas.WrapLines(nil, state.messages.AIPanel.EditNotice, aiSizes.small, gfx.WeightRegular, noticeWidth, aiEditNoticeLines)
		s.editFooterHeight = float32(max(len(lines), 1))*aiSizes.smallLine + aiEditNoticeGap + aiEditButtonHeight + aiEditBottomPad
		s.composerBarHeight = s.editFooterHeight + aiComposerBar - (aiSendSize + 8)
		topInset = aiEditTopPad
	}
	rows := max(panel.inputLayout.RowCount(canvas, theme, ai.input.String(), boxWidth, false), 2) // two rows to begin with
	if panel.editRow == 0 {
		state.aiSyncMentions()
	}
	state.aiLayoutChips(canvas, width)
	if len(ai.approvals) > 0 {
		state.aiLayoutApprovalSummary(canvas, ai.approvals[0], width)
	}
	height := float32(min(rows, aiAutoRows))*lineHeight + aiComposerPad + s.composerBarHeight + topInset
	if limit := panel.rect.Height * 0.6; limit > height {
		height = min(max(height, ai.composerHeight), limit)
	}
	return height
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
	bottom := ui.Column()
	extrasHeight := float32(0)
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

// declareAIComposerRow declares the compact single row along the bottom of the
// message box: + quick actions and unified mode/permission trigger on the left;
// unified model + reasoning pill and Send/Stop on the right.
func (state *State) declareAIComposerRow(body *aiBody) {
	ai := &state.ai
	if ai.panel.editRow > 0 {
		state.declareAIEditFooter()
		return
	}
	running := ai.run != nil
	hasModel := state.aiHasModel()
	disabled := !running && (!state.aiCanSend() || !hasModel)

	ui.Row().Height(aiSendSize+8).PadSides(0, 10, 6, 10).Gap(4).Items(ui.Center).Children(func() {
		state.declareAIComposerAddButton()
		body.scopeChip = state.declareAIAutoScopeChip()
		ui.Spacer()
		if hasModel {
			body.modelChip = state.declareAIModelChip()
		}
		state.declareAISendButton(running, disabled)
	})
}

// declareAIEditFooter declares what sits under the text while a sent question
// is being edited: what sending will replace, and Cancel or Send.
func (state *State) declareAIEditFooter() {
	panel, pal := &state.ai.panel, state.pal
	m := state.messages.AIPanel
	height := panel.pageScratch.editFooterHeight
	disabled := !state.aiCanSend()
	ui.Column().FillWidth().Height(height).Shrink(0).PadSides(0, aiEditPadX, aiEditBottomPad, aiEditPadX).
		Gap(aiEditNoticeGap).Justify(ui.End).Children(func() {
		ui.Row().FillWidth().Items(ui.Start).Gap(aiEditIconGap).Children(func() {
			ui.Icon(lucideIcons[iconInfo]).Size(aiEditIcon, aiEditIcon).Color(pal.muted).Shrink(0).MarginSides(2, 0, 0, 0)
			ui.Wrap(m.EditNotice).FontSize(aiSizes.small).Weight(gfx.WeightRegular).Color(pal.muted).LineHeight(aiSizes.smallLine).Grow(1)
		})
		ui.Row().FillWidth().Justify(ui.End).Gap(8).Children(func() {
			ui.Button(state.messages.Cancel).XSmall().Secondary().Shrink(0).Height(aiEditButtonHeight).
				Hit(hitAIEditCancel, state.messages.Cancel)
			ui.Button(m.Send).XSmall().Primary().Shrink(0).Height(aiEditButtonHeight).
				Hit(hitAIEditSend, m.Send).Disabled(disabled)
		})
	})
}

// declareAIComposerAddButton declares the left + button that opens the quick
// menu for attaching files, uploading to SSH hosts, and inserting @ mentions.
func (state *State) declareAIComposerAddButton() {
	pal, m := state.pal, state.messages.AIPanel
	panel := &state.ai.panel
	foreground := pal.muted
	var fill gfx.Color
	if canvas := ui.Canvas(); canvas != nil && (canvas.Pressed() == hitAIComposerAdd || canvas.Hovered() == hitAIComposerAdd) || panel.addMenu {
		fill, foreground = pal.surfaceSoft, pal.text
	}
	ui.Column().Size(aiSendSize-2, aiSendSize-2).Shrink(0).Center().Background(fill).Radius((aiSendSize-2)/2).
		HitWith(hitAIComposerAdd, m.ComposerAdd, gfx.HitOptions{Role: gfx.RoleButton, Hint: m.ComposerAdd, Expanded: panel.addMenu}).Children(func() {
		ui.Icon(lucideIcons[iconPlus]).Size(15, 15).Color(foreground)
		if panel.addMenu {
			state.declareAIComposerAddMenu(aiChipMenuAnchor(hitAIComposerAdd, m.ComposerAdd))
		}
	})
}

func (state *State) declareAIComposerAddMenu(anchor ui.Box) {
	panel, m := &state.ai.panel, state.messages.AIPanel
	canvas, theme := ui.Canvas(), ui.PageTheme()
	isAsk := state.ai.mode == agent.ModeAsk
	uploadDesc := m.UploadDesc
	if isAsk {
		uploadDesc = m.UploadNeedsAgent
	}
	items := [...]components.ContextMenuItem{
		{Label: m.Attach, Description: m.AttachDesc},
		{Label: m.Upload, Description: uploadDesc, Disabled: isAsk},
		{Label: m.ComposerMention, Description: m.ComposerMentionDesc},
	}
	width := float32(224)
	if canvas != nil {
		for _, item := range items {
			width = max(width, components.ContextMenuItemWidth(canvas, *theme, item)+24)
		}
	}
	width = min(width, 288)
	ui.PopupLayer(dialogLayer)
	panel.menusShown = true
	ui.Menu(anchor, &panel.addMenu, func(menu *ui.MenuItems) {
		menu.Above()
		menu.WidthRange(width, width)
		if menu.Item(m.Attach).Description(m.AttachDesc).Icon(lucideIcons[iconPaperclip]).Clicked() {
			state.aiPickAttachments()
		}
		if menu.Item(m.Upload).Description(uploadDesc).Icon(lucideIcons[iconUpload]).Disabled(isAsk).Clicked() {
			state.aiPickUploads()
		}
		if menu.Item(m.ComposerMention).Description(m.ComposerMentionDesc).Icon(lucideIcons[iconTerminal]).Clicked() {
			state.aiInsertComposerMention()
		}
	})
}

func (state *State) aiInsertComposerMention() {
	ai, panel := &state.ai, &state.ai.panel
	current := ai.input.String()
	prefix := "@"
	if current != "" && !strings.HasSuffix(current, " ") && !strings.HasSuffix(current, "\n") {
		prefix = " @"
	}
	ai.input.Insert(prefix)
	panel.mentionDismissed = false
	state.aiSyncMentions()
	if canvas := ui.Canvas(); canvas != nil {
		canvas.RequestFocusOnce(hitAIInput)
	}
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
	label, topInset := m.InputLabel, aiComposerTarget
	if panel.editRow > 0 {
		label, topInset = m.EditMessage, aiEditTopPad
	}
	placeholder := m.InputPlaceholder
	if ai.mode == agent.ModeAsk {
		placeholder = m.InputPlaceholderAsk
	}
	snapshot := components.TextareaSnapshot{
		ID: hitAIInput, Label: label, Value: value, Placeholder: placeholder,
		Focused: focused, HideEditorText: true, ShowCaret: selection.Start == selection.End,
		Layout: &panel.inputLayout, InsetTop: topInset, InsetBottom: panel.pageScratch.composerBarHeight - 8,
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
	foreground, fill := pal.accent, pal.accentSoft
	title := m.ApprovalTitle
	switch {
	case approval.escalation:
		title = m.EscalationTitle
	case request.Tool == tools.NameSettingsSet:
		title = m.ToolSettingsSet
	default:
		foreground, fill = state.aiRiskColors(assessment.Level)
	}

	ui.Column().FillWidth().Shrink(1).PadSides(0, aiApprovalCardPad, aiApprovalCardPad, aiApprovalCardPad).Background(pal.surface).Border(1, withAlpha(foreground, 0.7)).Radius(radius.popup).Children(func() {
		ui.Row().Height(aiApprovalHeader).Items(ui.Start).Children(func() {
			ui.Text(title).FontSize(metrics.FontSizeM).Bold().Color(pal.text).LineHeight(20).Grow(1).MarginSides(8, 0, 0, 0)
			state.declareAIApprovalTools(approval)
			if !approval.escalation && request.Tool != tools.NameSettingsSet {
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
	if panel.editRow > 0 {
		panel.targetBounds = gfx.Rect{}
	} else {
		panel.targetBounds = gfx.Rect{X: box.X + 8, Y: box.Y + 6, Width: max(box.Width-16, 0), Height: 24}
	}
	panel.composer = box
	panel.boxHeight = box.Height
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

// declareAIModelChip declares the unified pill on the right of the composer
// showing the provider icon, model name, and optional reasoning effort suffix.
// Clicking it opens the compact popover with the particle reasoning slider and
// in-place searchable model picker.
func (state *State) declareAIModelChip() ui.Box {
	pal := state.pal
	panel := &state.ai.panel
	fill := pal.surfaceSoft
	if canvas := ui.Canvas(); canvas != nil && (canvas.Pressed() == hitAIModelChip || canvas.Hovered() == hitAIModelChip) || panel.modelMenu {
		fill = pal.surfaceHot
	}
	label := state.aiCurrentModelLabel()
	_, levels, hasReasoning := state.aiCurrentModelReasoning()
	hasReasoning = hasReasoning && len(levels) > 0
	effort := ""
	effortLabel := ""
	if hasReasoning {
		effort = state.aiEffectiveReasoningEffort()
		effortLabel = state.aiReasoningEffortLabel(effort)
	}
	accessible := fmt.Sprintf(state.messages.AIPanel.ModelChooseFmt, label)
	borderColor := gfx.Color{}
	if panel.modelMenu {
		borderColor = withAlpha(aiEffortAccentColor(pal), 0.45)
	}
	chip := ui.Row().Height(aiSendSize-2).PadSides(0, 9, 0, 8).Gap(5).Shrink(1).MinWidth(56).MaxWidth(220).Items(ui.Center).
		Background(fill).Radius((aiSendSize-2)/2).
		HitWith(hitAIModelChip, accessible, gfx.HitOptions{Role: gfx.RoleButton, Expanded: panel.modelMenu})
	if borderColor.Alpha > 0 {
		chip.Border(1, borderColor)
	}
	box := chip.Children(func() {
		chipIcon, known := state.aiSelectedProviderIcon()
		if !known {
			chipIcon = lucideIcons[iconPlug]
		}
		ui.Icon(chipIcon).Size(13, 13).Color(pal.muted).Shrink(0)
		ui.Text(label).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.text).Ellipsis().EllipsisTooltip(true).Shrink(1)
		if hasReasoning && effortLabel != "" {
			effortColor := aiEffortAccentColor(pal)
			if effort == reasoning.LevelNone {
				effortColor = pal.muted
			}
			ui.Text(effortLabel).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(effortColor).Shrink(0)
		}
	})
	if panel.modelMenu {
		state.declareAIModelPopover(box)
	}
	return state.routeChip(box)
}

// declareAIAutoScopeChip declares the unified mode & execution autonomy button
// beside +. It consolidates Ask mode and Agent risk scopes onto one axis so
// narrow panels stay single-row and clean.
func (state *State) declareAIAutoScopeChip() ui.Box {
	pal, m := state.pal, state.messages.AIPanel
	panel := &state.ai.panel
	isAsk := state.ai.mode == agent.ModeAsk
	level := state.aiAutoUpTo()

	var label string
	var iconColor, textColor gfx.Color
	var icon uint8
	switch {
	case isAsk:
		label = m.ModeAskOnly
		iconColor, textColor = pal.muted, pal.muted
		icon = iconEye
	case level >= risk.High:
		label = state.aiScopeName(level)
		iconColor, textColor = pal.warning, pal.warning
		icon = iconAlert
	case level == risk.Medium:
		label = state.aiScopeName(level)
		iconColor, textColor = aiEffortAccentColor(pal), aiEffortAccentColor(pal)
		icon = iconShield
	default:
		label = state.aiScopeName(level)
		iconColor, textColor = pal.success, pal.text
		icon = iconCircleCheck
	}
	display := label
	showMode := !isAsk && panel.rect.Width >= 430
	if showMode {
		display = m.ModeAgent + " (" + label + ")"
	}

	var fill gfx.Color
	hovered := false
	if canvas := ui.Canvas(); canvas != nil && (canvas.Pressed() == hitAIAutoScope || canvas.Hovered() == hitAIAutoScope) {
		hovered = true
	}
	if hovered || panel.autoMenu {
		if !isAsk && level >= risk.High {
			fill = withAlpha(pal.warning, 0.14)
		} else {
			fill = pal.surfaceSoft
		}
	}
	box := ui.Row().Height(aiSendSize-2).PadX(8).Gap(4).Shrink(0).Items(ui.Center).Background(fill).Radius((aiSendSize-2)/2).
		HitWith(hitAIAutoScope, display, gfx.HitOptions{Role: gfx.RoleButton, Hint: m.AutoScopeHint, Expanded: panel.autoMenu}).Children(func() {
		ui.Icon(lucideIcons[icon]).Size(13, 13).Color(iconColor).Shrink(0)
		if showMode {
			ui.Text(m.ModeAgent).FontSize(metrics.FontSizeS).Color(pal.muted).Shrink(0)
		}
		ui.Text(label).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(textColor).Ellipsis()
	})
	if panel.autoMenu {
		state.declareAIAutoScopeMenu(box)
	}
	return box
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
	name, label  string
	current      bool
	hasReasoning bool
}

// aiModelPickerRowRef is a row of the model picker's list: a provider's
// header, with modelIndex -1, or one of its models. matches is how many of the
// provider's models a header stands for, and current marks a header whose
// provider holds the conversation's model.
type aiModelPickerRowRef struct {
	providerIndex int
	modelIndex    int
	matches       int
	current       bool
	collapsed     bool
	y, h          float32
}

func (ref aiModelPickerRowRef) header() bool { return ref.modelIndex < 0 }

func aiModelPopoverHit(id gfx.ID) bool {
	if id.IsZero() {
		return false
	}
	switch id {
	case hitAIModelPopover, hitAIModelPopoverDismiss,
		hitAIReasoningReset, hitAIModelPickerOpen, hitAIModelPickerBack,
		hitAIModelPickerSearch, hitAIModelPickerSettings,
		hitRouteOriginal, hitRouteBack, hitRouteRestore, hitRouteHistory, hitRouteLock:
		return true
	}
	return id.Scope() == hitAIModelPickerRow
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
			_, _, hasReasoning, _, _ := state.aiModelReasoningInfo(&model)
			entry.models = append(entry.models, aiMenuModel{name: model.Name, label: label, current: current, hasReasoning: hasReasoning})
		}
		if selected && !listed {
			m := store.Model{Name: ai.modelName}
			label := state.aiModelLabel(isCLI, m)
			_, _, hasReasoning, _, _ := state.aiModelReasoningInfo(&m)
			entry.models = append(entry.models, aiMenuModel{name: ai.modelName, label: label, current: true, hasReasoning: hasReasoning})
		}
		if len(entry.models) > 0 {
			list = append(list, entry)
		}
	}
	return list
}

const (
	aiModelPopoverWidth       = float32(244)
	aiModelPickerPopoverWidth = float32(272)
)

// declareAIModelPopover renders the compact floating card
// above the model pill: centered effort title + clickable model trigger +
// top-right reset + capsule particle slider, with in-place drill-down to a
// searchable grouped model list.
func (state *State) declareAIModelPopover(anchor ui.Box) {
	panel := &state.ai.panel
	_, levels, hasReasoning := state.aiCurrentModelReasoning()
	hasReasoning = hasReasoning && len(levels) > 0
	if !hasReasoning {
		panel.modelPickerView = true
	}
	if panel.reasoningSliderDraw == nil {
		panel.reasoningSliderDraw = state.drawAIReasoningSlider
	}
	width := aiModelPopoverWidth
	if panel.modelPickerView {
		width = aiModelPickerPopoverWidth
	}
	ui.PopupLayer(dialogLayer)
	panel.menusShown = true
	spec := ui.PopoverSpec{
		Scope:               hitAIModelPopover,
		DismissID:           hitAIModelPopoverDismiss,
		ConsumeOutsidePress: true,
		KeepOpenOnAnchor:    true,
		Side:                components.PopoverTop,
		Align:               ui.End,
		Offset:              6,
		Width:               width,
		Padding:             10,
	}
	if ui.Popover(anchor, &panel.modelMenu, spec, func() {
		if panel.routeOriginalView && state.ai.routes.session.Kind != "" {
			state.declareRouteOriginalView()
		} else if hasReasoning && !panel.modelPickerView {
			state.declareAIReasoningPopoverView(levels)
		} else {
			state.declareAIModelPickerPopoverView(hasReasoning)
		}
	}) {
		panel.modelMenu = false
		panel.modelPickerView = false
		panel.reasoningSlider.Reset()
	}
}

func (state *State) declareAIReasoningPopoverView(levels []string) {
	pal, m := state.pal, state.messages.AIPanel
	panel := &state.ai.panel
	effort := state.aiEffectiveReasoningEffort()
	effortLabel := state.aiReasoningEffortLabel(effort)
	modelLabel := state.aiCurrentModelLabel()

	// Check whether current effort equals the model's default so Reset dims
	// when there is nothing to revert.
	_, defEffort, _, _, _ := state.aiModelReasoningInfo(state.aiCurrentModel())
	isDefault := panel.reasoningEffort == "" || (defEffort != "" && effort == defEffort)

	titleColor := aiEffortAccentColor(pal)
	if effort == reasoning.LevelNone {
		titleColor = pal.muted
	}

	ui.Column().FillWidth().Gap(9).Children(func() {
		ui.Stack().FillWidth().Children(func() {
			// Centered effort title + clickable model switcher (no left bolt).
			ui.Column().FillWidth().PadX(24).Items(ui.Center).Gap(1).Children(func() {
				ui.Text(effortLabel).FontSize(metrics.FontSizeM + 1).Bold().Color(titleColor).LineHeight(18)
				var triggerFill gfx.Color
				triggerColor := pal.muted
				if canvas := ui.Canvas(); canvas != nil && (canvas.Hovered() == hitAIModelPickerOpen || canvas.Pressed() == hitAIModelPickerOpen) {
					triggerFill, triggerColor = pal.surfaceSoft, pal.text
				}
				ui.Row().PadSides(1, 6, 1, 6).Gap(2).Items(ui.Center).Background(triggerFill).Radius(6).MaxWidth(184).
					HitWith(hitAIModelPickerOpen, modelLabel, gfx.HitOptions{Role: gfx.RoleButton, Hint: fmt.Sprintf(m.ModelChooseFmt, modelLabel)}).Children(func() {
					ui.Text(modelLabel).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(triggerColor).Ellipsis().Shrink(1)
					ui.Icon(lucideIcons[iconChevronRight]).Size(12, 12).Color(triggerColor).Shrink(0)
				})
			})
			// Quiet top-right reset button.
			ui.Row().FillWidth().FillHeight().Justify(ui.End).Items(ui.Center).Children(func() {
				var resetFill gfx.Color
				resetColor := pal.muted
				if isDefault {
					resetColor = withAlpha(pal.muted, 0.35)
				} else if canvas := ui.Canvas(); canvas != nil && (canvas.Hovered() == hitAIReasoningReset || canvas.Pressed() == hitAIReasoningReset) {
					resetFill, resetColor = pal.surfaceSoft, pal.text
				}
				ui.Column().Size(24, 24).Center().Background(resetFill).Radius(12).
					HitWith(hitAIReasoningReset, m.ReasoningReset, gfx.HitOptions{Role: gfx.RoleButton, Disabled: isDefault, Hint: m.ReasoningReset}).Children(func() {
					ui.Icon(lucideIcons[iconRefresh]).Size(13, 13).Color(resetColor)
				})
			})
		})

		// Reuse Viva's ui.SliderBase for dragging, keyboard stepping, and
		// slider accessibility; Draw paints only the capsule particle look.
		maxVal := float32(max(len(levels)-1, 0))
		slider := ui.SliderBase(&panel.reasoningSliderState).
			FillWidth().
			MarginSides(0, aiSliderBaseSideMargin, 0, aiSliderBaseSideMargin).
			Height(aiSliderHeight).
			Range(0, maxVal).
			Step(1).
			Label(m.ReasoningEffort).
			Draw(panel.reasoningSliderDraw)
		if panel.reasoningSliderFocus {
			panel.reasoningSliderFocus = false
			slider.RequestFocus()
		}
		if slider.Changed() {
			nextIdx := min(max(int(panel.reasoningSliderState.Value+0.5), 0), len(levels)-1)
			if levels[nextIdx] != effort {
				panel.reasoningEffort = levels[nextIdx]
				panel.reasoningSlider.Burst()
			}
		}
	})
}

func (state *State) aiSyncReasoningSliderValue() {
	panel := &state.ai.panel
	_, levels, ok := state.aiCurrentModelReasoning()
	if !ok || len(levels) == 0 {
		panel.reasoningSliderState.Value = 0
		return
	}
	idx := slices.Index(levels, state.aiEffectiveReasoningEffort())
	if idx < 0 {
		idx = 0
	}
	panel.reasoningSliderState.Value = float32(idx)
}

func (state *State) drawAIReasoningSlider(d *ui.DrawContext) {
	panel := &state.ai.panel
	_, levels, ok := state.aiCurrentModelReasoning()
	if !ok || len(levels) == 0 {
		return
	}
	idx := min(max(int(panel.reasoningSliderState.Value+0.5), 0), len(levels)-1)
	paintAIReasoningSlider(
		d.Canvas,
		state.pal,
		panel.reasoningSliderState.ID,
		d.Rect,
		len(levels),
		idx,
		panel.reasoningSliderState.Dragging(),
		&panel.reasoningSlider,
	)
}

func (state *State) declareAIModelPickerPopoverView(hasBack bool) {
	pal, m := state.pal, state.messages.AIPanel
	panel := &state.ai.panel
	if !panel.modelSearchBound {
		panel.modelSearchField.Bind(&panel.modelSearch)
		panel.modelSearchKey = state.aiModelSearchFieldKey
		panel.modelSearchBound = true
	}
	providers := state.aiMenuProviders()
	query := strings.ToLower(strings.TrimSpace(panel.modelSearch.String()))
	newQuery := query != panel.modelPickerQuery
	if newQuery {
		if query == "" {
			// The search is over: what it folded is the user's folding now,
			// and a new search may open those providers again.
			clear(panel.modelPickerSearchFolded)
		}
		panel.modelPickerQuery = query
		panel.modelPickerIndex = 0
		if panel.modelPickerScroll != nil {
			panel.modelPickerScroll.ScrollTo(0)
		}
	}

	// Build filtered row list first so keyboard highlight index is exact before painting.
	currentRowIdx := state.aiBuildModelPickerRows(providers, query)
	if newQuery && query != "" {
		// Enter takes the first match, not the header above it.
		for i, ref := range panel.modelPickerRows {
			if !ref.header() {
				panel.modelPickerIndex = i
				break
			}
		}
	}
	if len(panel.modelPickerRows) == 0 {
		panel.modelPickerIndex = -1
	} else if panel.modelPickerIndex < 0 {
		if currentRowIdx >= 0 {
			panel.modelPickerIndex = currentRowIdx
		} else {
			panel.modelPickerIndex = 0
		}
	} else if panel.modelPickerIndex >= len(panel.modelPickerRows) {
		panel.modelPickerIndex = len(panel.modelPickerRows) - 1
	}

	ui.Column().FillWidth().Gap(6).Children(func() {
		ui.Row().FillWidth().Gap(5).Items(ui.Center).Children(func() {
			if hasBack {
				var backFill gfx.Color
				backColor := pal.muted
				if canvas := ui.Canvas(); canvas != nil && (canvas.Hovered() == hitAIModelPickerBack || canvas.Pressed() == hitAIModelPickerBack || canvas.Focused() == hitAIModelPickerBack) {
					backFill, backColor = pal.surfaceSoft, pal.text
				}
				ui.Column().Size(24, 24).Shrink(0).Center().Background(backFill).Radius(6).
					HitWith(hitAIModelPickerBack, m.ModelPickerBack, gfx.HitOptions{Role: gfx.RoleButton, Hint: m.ModelPickerBack}).Children(func() {
					ui.Icon(lucideIcons[iconChevronLeft]).Size(14, 14).Color(backColor)
				})
			}
			search := ui.TextField(&panel.modelSearchField, m.ModelSearchPH, m.ModelSearchPH, ui.WithID(hitAIModelPickerSearch)).Height(26).Grow(1).OnKey(panel.modelSearchKey)
			if panel.modelPickerFocus {
				panel.modelPickerFocus = false
				search.RequestFocus()
			}
		})

		ui.Column().FillWidth().Height(1).Background(pal.line)

		scrollBox := ui.Scroll().FillWidth().MaxHeight(220).Scrollbars().Children(func() {
			// Reserve 12px on the right so the overlay scrollbar never covers
			// the trailing reasoning tag or checkmark.
			ui.Column().FillWidth().PadSides(0, 12, 0, 0).Gap(aiModelPickerRowGap).Children(func() {
				for rowIndex, ref := range panel.modelPickerRows {
					provider := &providers[ref.providerIndex]
					rowID := hitAIModelPickerRow.At(rowIndex)
					hovered := false
					focused := false
					if canvas := ui.Canvas(); canvas != nil {
						hovered = canvas.Hovered() == rowID || canvas.Pressed() == rowID
						if canvas.Focused() == hitAIModelPickerSearch {
							focused = rowIndex == panel.modelPickerIndex
						} else {
							focused = canvas.Focused() == rowID
						}
					}
					if ref.header() {
						state.declareAIModelPickerHeader(rowID, provider, ref, focused || hovered)
						continue
					}
					model := &provider.models[ref.modelIndex]
					var rowFill gfx.Color
					labelColor := pal.text
					metaColor := pal.faint
					switch {
					case model.current && (focused || hovered):
						rowFill = withAlpha(aiEffortAccentColor(pal), 0.22)
						labelColor = aiEffortAccentColor(pal)
						metaColor = aiEffortAccentColor(pal)
					case model.current:
						rowFill = withAlpha(aiEffortAccentColor(pal), 0.14)
						labelColor = aiEffortAccentColor(pal)
						metaColor = aiEffortAccentColor(pal)
					case focused || hovered:
						rowFill = pal.surfaceSoft
					}
					badge := m.ModelStandardTag
					if model.hasReasoning {
						badge = m.ModelReasoningTag
					}
					ui.Row().FillWidth().Height(aiModelPickerModelH).PadX(7).Gap(6).Items(ui.Center).Background(rowFill).Radius(7).
						HitWith(rowID, model.label, gfx.HitOptions{Role: gfx.RoleButton, Selected: model.current}).Children(func() {
						ui.Text(model.label).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(labelColor).Ellipsis().EllipsisTooltip(true).Grow(1)
						ui.Text(badge).FontSize(metrics.FontSizeS - 1).Color(metaColor).Shrink(0)
						if model.current {
							ui.Icon(lucideIcons[iconCheck]).Size(12, 12).Color(labelColor).Shrink(0)
						}
					})
				}
			})
		})
		panel.modelPickerScroll = scrollBox.ScrollState()

		ui.Column().FillWidth().Height(1).Background(pal.line)

		state.modelPickerAction(hitAIModelPickerSettings, m.ModelSettings, lucideIcons[iconSettings], false, false)
		state.declareRoutePickerActions()
	})
}

const (
	aiModelPickerHeaderH = float32(24)
	aiModelPickerModelH  = float32(26)
	aiModelPickerRowGap  = float32(1)
)

// aiBuildModelPickerRows fills the picker's rows for providers and the search
// query: each provider with a match gets its header, followed by its matching
// models unless it is folded. A search shows the models of a folded provider
// that has a match and opens it for good, unless the user folded it during
// this search. It returns the row of the conversation's model, or -1.
func (state *State) aiBuildModelPickerRows(providers []aiMenuProvider, query string) int {
	panel := &state.ai.panel
	panel.modelPickerRows = panel.modelPickerRows[:0]
	current := -1
	y := float32(0)
	for pIdx := range providers {
		provider := &providers[pIdx]
		pMatch := query == "" || strings.Contains(strings.ToLower(provider.name), query)
		header := len(panel.modelPickerRows)
		matches, holdsCurrent := 0, false
		for mIdx := range provider.models {
			model := &provider.models[mIdx]
			if !pMatch && !strings.Contains(strings.ToLower(model.label), query) && !strings.Contains(strings.ToLower(model.name), query) {
				continue
			}
			matches++
			holdsCurrent = holdsCurrent || model.current
		}
		if matches == 0 {
			continue
		}
		collapsed := panel.modelPickerCollapsed[provider.id]
		if collapsed && query != "" && !panel.modelPickerSearchFolded[provider.id] {
			delete(panel.modelPickerCollapsed, provider.id)
			collapsed = false
		}
		panel.modelPickerRows = append(panel.modelPickerRows, aiModelPickerRowRef{
			providerIndex: pIdx, modelIndex: -1, matches: matches, current: holdsCurrent, collapsed: collapsed,
			y: y, h: aiModelPickerHeaderH,
		})
		y += aiModelPickerHeaderH + aiModelPickerRowGap
		if collapsed {
			if holdsCurrent && current < 0 {
				current = header
			}
			continue
		}
		for mIdx := range provider.models {
			model := &provider.models[mIdx]
			if !pMatch && !strings.Contains(strings.ToLower(model.label), query) && !strings.Contains(strings.ToLower(model.name), query) {
				continue
			}
			if model.current && current < 0 {
				current = len(panel.modelPickerRows)
			}
			panel.modelPickerRows = append(panel.modelPickerRows, aiModelPickerRowRef{
				providerIndex: pIdx, modelIndex: mIdx, y: y, h: aiModelPickerModelH,
			})
			y += aiModelPickerModelH + aiModelPickerRowGap
		}
	}
	return current
}

// declareAIModelPickerHeader declares a provider's header in the picker: a
// button that folds and opens its models, with their count.
func (state *State) declareAIModelPickerHeader(id gfx.ID, provider *aiMenuProvider, ref aiModelPickerRowRef, highlighted bool) {
	pal, m := state.pal, state.messages.AIPanel
	var fill gfx.Color
	color := pal.faint
	if highlighted {
		fill, color = pal.surfaceSoft, pal.text
	}
	nameColor := color
	if ref.collapsed && ref.current {
		// The conversation's model is folded away: say where it is.
		nameColor = aiEffortAccentColor(pal)
	}
	chevron := iconChevronDown
	hint := fmt.Sprintf(m.ModelPickerCollapseFmt, provider.name)
	if ref.collapsed {
		chevron = iconChevronRight
		hint = fmt.Sprintf(m.ModelPickerExpandFmt, provider.name)
	}
	ui.Row().FillWidth().Height(aiModelPickerHeaderH).PadSides(2, 7, 2, 3).Gap(4).Items(ui.Center).Background(fill).Radius(6).
		HitWith(id, provider.name, gfx.HitOptions{Role: gfx.RoleButton, Expandable: true, Expanded: !ref.collapsed, Hint: hint}).Children(func() {
		ui.Icon(lucideIcons[chevron]).Size(12, 12).Color(color).Shrink(0)
		ui.Icon(provider.icon).Size(12, 12).Color(color).Shrink(0)
		ui.Text(provider.name).FontSize(metrics.FontSizeS - 1).Weight(gfx.WeightMedium).Color(nameColor).Ellipsis().Grow(1)
		ui.Text(strconv.Itoa(ref.matches)).FontSize(metrics.FontSizeS - 1).Color(color).Shrink(0)
	})
}

// aiToggleModelPickerGroup folds or opens the models of the provider whose
// header is row, keeping the header highlighted.
func (state *State) aiToggleModelPickerGroup(row int) {
	panel := &state.ai.panel
	if row < 0 || row >= len(panel.modelPickerRows) || !panel.modelPickerRows[row].header() {
		return
	}
	state.aiSetModelPickerGroup(row, !panel.modelPickerRows[row].collapsed)
}

// aiSetModelPickerGroup folds or opens the provider whose header is row, and
// lays the rows out again at once, so the keys that follow move through what
// the next paint shows.
func (state *State) aiSetModelPickerGroup(row int, collapsed bool) {
	panel := &state.ai.panel
	ref := panel.modelPickerRows[row]
	providers := state.aiMenuProviders()
	if ref.providerIndex >= len(providers) {
		return
	}
	id := providers[ref.providerIndex].id
	if collapsed {
		if panel.modelPickerCollapsed == nil {
			panel.modelPickerCollapsed = map[string]bool{}
		}
		panel.modelPickerCollapsed[id] = true
		if panel.modelPickerQuery != "" {
			if panel.modelPickerSearchFolded == nil {
				panel.modelPickerSearchFolded = map[string]bool{}
			}
			panel.modelPickerSearchFolded[id] = true
		}
	} else {
		delete(panel.modelPickerCollapsed, id)
		delete(panel.modelPickerSearchFolded, id)
	}
	state.aiBuildModelPickerRows(providers, panel.modelPickerQuery)
	panel.modelPickerIndex = state.aiModelPickerHeaderRow(ref.providerIndex)
	state.aiModelPickerEnsureVisible(panel.modelPickerIndex)
}

// aiModelPickerHeaderRow is the row of the header of the provider at
// providerIndex, or 0 when the list has none.
func (state *State) aiModelPickerHeaderRow(providerIndex int) int {
	for i, ref := range state.ai.panel.modelPickerRows {
		if ref.header() && ref.providerIndex == providerIndex {
			return i
		}
	}
	return 0
}

// aiModelPickerFoldKey handles Left and Right on a row: Left folds a header's
// provider, or moves from a model to its provider's header, and Right opens a
// folded header. It reports whether the key did something.
func (state *State) aiModelPickerFoldKey(row int, key gfx.Key) bool {
	panel := &state.ai.panel
	if row < 0 || row >= len(panel.modelPickerRows) {
		return false
	}
	ref := panel.modelPickerRows[row]
	switch {
	case key == gfx.KeyLeft && ref.header() && !ref.collapsed:
		state.aiSetModelPickerGroup(row, true)
	case key == gfx.KeyRight && ref.header() && ref.collapsed:
		state.aiSetModelPickerGroup(row, false)
	case key == gfx.KeyLeft && !ref.header():
		panel.modelPickerIndex = state.aiModelPickerHeaderRow(ref.providerIndex)
		state.aiModelPickerEnsureVisible(panel.modelPickerIndex)
	default:
		return false
	}
	return true
}

func (state *State) aiModelSearchFieldKey(event gfx.KeyEvent) gfx.EventResult {
	if result, handled := state.aiModelPickerKey(event); handled {
		return result
	}
	return gfx.EventResult{}
}

func (state *State) aiModelPickerKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	panel := &state.ai.panel
	count := len(panel.modelPickerRows)
	if event.Release {
		// The window route also delivers the release of each key: acting on
		// it would move the highlight twice, and fold and open a header in
		// one press.
		switch event.Key {
		case gfx.KeyDown, gfx.KeyUp, gfx.KeyEnter:
			return gfx.EventResult{Handled: true}, true
		}
		return gfx.EventResult{}, false
	}
	switch event.Key {
	case gfx.KeyDown, gfx.KeyUp:
		if count == 0 {
			return gfx.EventResult{Handled: true}, true
		}
		if panel.modelPickerIndex < 0 {
			panel.modelPickerIndex = 0
		} else if event.Key == gfx.KeyDown {
			panel.modelPickerIndex = (panel.modelPickerIndex + 1) % count
		} else {
			panel.modelPickerIndex = (panel.modelPickerIndex - 1 + count) % count
		}
		state.aiModelPickerEnsureVisible(panel.modelPickerIndex)
		return gfx.EventResult{Handled: true, Repaint: true}, true
	case gfx.KeyEnter:
		if event.Repeat {
			// Holding Enter on a header would fold and open it with each
			// repeat; one press acts once.
			return gfx.EventResult{Handled: true}, true
		}
		if count > 0 && panel.modelPickerIndex >= 0 && panel.modelPickerIndex < count {
			state.aiChooseModelFromPicker(panel.modelPickerIndex)
			return gfx.EventResult{Handled: true, Repaint: true}, true
		}
	}
	return gfx.EventResult{}, false
}

func (state *State) aiModelPickerRowArrowKey(rowIdx int, key gfx.Key) gfx.EventResult {
	panel := &state.ai.panel
	count := len(panel.modelPickerRows)
	if count == 0 {
		return gfx.EventResult{Handled: true}
	}
	if key == gfx.KeyLeft || key == gfx.KeyRight {
		if !state.aiModelPickerFoldKey(rowIdx, key) {
			return gfx.EventResult{Handled: true}
		}
		next := panel.modelPickerIndex
		return gfx.EventResult{Handled: true, Repaint: true, Focus: hitAIModelPickerRow.At(next), FocusVisible: true}
	}
	next := rowIdx
	if key == gfx.KeyDown {
		next = (rowIdx + 1) % count
	} else {
		next = (rowIdx - 1 + count) % count
	}
	panel.modelPickerIndex = next
	state.aiModelPickerEnsureVisible(next)
	return gfx.EventResult{Handled: true, Repaint: true, Focus: hitAIModelPickerRow.At(next), FocusVisible: true}
}

func (state *State) aiModelPickerEnsureVisible(index int) {
	panel := &state.ai.panel
	if panel.modelPickerScroll == nil || index < 0 || index >= len(panel.modelPickerRows) {
		return
	}
	row := panel.modelPickerRows[index]
	s := panel.modelPickerScroll
	if row.y < s.Offset {
		s.ScrollTo(row.y)
	} else if s.Viewport > 0 && row.y+row.h > s.Offset+s.Viewport {
		s.ScrollTo(row.y + row.h - s.Viewport)
	}
}

func (state *State) aiCurrentAutoIndex() int {
	if state.ai.mode == agent.ModeAsk {
		return 0
	}
	switch state.aiAutoUpTo() {
	case risk.Low:
		return 1
	case risk.Medium:
		return 2
	default:
		return 3
	}
}

func aiAutoChoiceIndex(id gfx.ID) (int, bool) {
	switch id {
	case hitAIAutoChoiceAsk:
		return 0, true
	case hitAIAutoChoiceLow:
		return 1, true
	case hitAIAutoChoiceMedium:
		return 2, true
	case hitAIAutoChoiceHigh:
		return 3, true
	}
	return -1, false
}

func (state *State) aiAutoPopoverKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if event.Release || state.modal != modalNone ||
		state.sidePanelDetached(sidePanelAssistant) && !state.moduleWindows.detachedInput ||
		event.Target != hitAIAutoScope && !aiAutoPopoverHit(event.Target) {
		return gfx.EventResult{}, false
	}
	panel := &state.ai.panel
	m := state.messages.AIPanel
	items := [...]components.MenuScrollItem{
		{ID: hitAIAutoChoiceAsk, Label: m.ModeAskOnly},
		{ID: hitAIAutoChoiceLow, Label: m.RiskLow},
		{ID: hitAIAutoChoiceMedium, Label: m.RiskMedium},
		{ID: hitAIAutoChoiceHigh, Label: m.RiskHigh},
	}
	// Use the same navigation and timed prefix matching as ui.Menu while the
	// popover keeps Tab/Shift+Tab traversal between these controls.
	menu := components.MenuScroll{Items: items[:]}
	if event.Modifiers&^gfx.ModifierShift == 0 {
		if value := event.Text; value != "" || event.Key == gfx.KeySpace {
			if value == "" {
				value = " "
			}
			now := time.Unix(0, 0).Add(state.now())
			continuesQuery := value == " " && panel.autoTypeahead.Typing(now)
			if id, ok := panel.autoTypeahead.Type(value, now, &menu, event.Target); ok {
				panel.autoIndex, _ = aiAutoChoiceIndex(id)
				return gfx.EventResult{Handled: true, Repaint: true, Focus: id, FocusVisible: true}, true
			}
			if continuesQuery {
				return gfx.EventResult{Handled: true}, true
			}
		}
	}
	if id, ok := menu.Navigate(event.Key, event.Target, true); ok {
		panel.autoIndex, _ = aiAutoChoiceIndex(id)
		return gfx.EventResult{Handled: true, Repaint: true, Focus: id, FocusVisible: true}, true
	}
	if (event.Key == gfx.KeyEnter || event.Key == gfx.KeySpace) && event.Modifiers == 0 && !event.Repeat {
		if idx, ok := aiAutoChoiceIndex(event.Target); ok {
			panel.autoIndex = idx
			state.aiPanelClick(event.Target)
			return gfx.EventResult{Handled: true, Repaint: true, Focus: hitAIAutoScope}, true
		}
	}
	return gfx.EventResult{}, false
}

func (state *State) aiChooseModelFromPicker(rowIndex int) {
	panel := &state.ai.panel
	if rowIndex < 0 || rowIndex >= len(panel.modelPickerRows) {
		return
	}
	ref := panel.modelPickerRows[rowIndex]
	if ref.header() {
		state.aiToggleModelPickerGroup(rowIndex)
		return
	}
	state.aiChooseModel(ref.providerIndex, ref.modelIndex)
	_, levels, hasReasoning := state.aiCurrentModelReasoning()
	if hasReasoning && len(levels) > 0 {
		panel.modelMenu = true
		panel.modelPickerView = false
		panel.modelSearch = text.Editor{}
		panel.reasoningSlider.Reset()
		panel.reasoningSliderFocus = true
		state.aiSyncReasoningSliderValue()
		panel.reasoningSlider.Burst()
	} else {
		panel.modelMenu = false
		panel.modelPickerView = false
		panel.reasoningEffort = ""
	}
}

// openAIModelSettings shows the settings page that switches models on and
// chooses the default, so the shortcut beside the providers reaches it without
// closing the assistant first.
func (state *State) openAIModelSettings() {
	state.openSettingsCategory(settingsAssistant)
	state.selectSettingsTab(settingsTabAIProviders)
}

func aiAutoPopoverHit(id gfx.ID) bool {
	if id.IsZero() {
		return false
	}
	switch id {
	case hitAIAutoPopover, hitAIAutoPopoverDismiss,
		hitAIAutoChoiceAsk, hitAIAutoChoiceLow, hitAIAutoChoiceMedium, hitAIAutoChoiceHigh:
		return true
	}
	return false
}

func (state *State) aiChooseAgentScope(level risk.Level) {
	state.ai.panel.autoMenu = false
	if state.ai.mode != agent.ModeAgent {
		state.dropEscalationApprovals()
		state.setAIMode(agent.ModeAgent)
	}
	state.aiSetAutoUpTo(level)
}

// declareAIAutoScopeMenu declares the compact color-coded mode & execution
// autonomy popover: Ask-only on top, followed by the Agent risk scopes with
// distinct icons and semantic tinting.
func (state *State) declareAIAutoScopeMenu(anchor ui.Box) {
	pal, m := state.pal, state.messages.AIPanel
	panel := &state.ai.panel
	scopes := state.aiScopes()
	isAsk := state.ai.mode == agent.ModeAsk
	level := state.aiAutoUpTo()

	ui.PopupLayer(dialogLayer)
	panel.menusShown = true
	spec := ui.PopoverSpec{
		Scope:               hitAIAutoPopover,
		DismissID:           hitAIAutoPopoverDismiss,
		ConsumeOutsidePress: true,
		KeepOpenOnAnchor:    true,
		Side:                components.PopoverTop,
		Align:               ui.Start,
		Offset:              6,
		Width:               264,
		Padding:             5,
	}
	if ui.Popover(anchor, &panel.autoMenu, spec, func() {
		ui.Column().FillWidth().Gap(2).Children(func() {
			state.declareAIAutoChoiceRow(hitAIAutoChoiceAsk, 0, iconEye, m.ModeAskOnly, m.ModeAskDesc, pal.muted, pal.text, isAsk, false)
			ui.Column().FillWidth().Height(1).MarginSides(2, 6, 2, 6).Background(pal.line)
			for i, scope := range scopes {
				var rowID gfx.ID
				var icon uint8
				var accent, titleColor gfx.Color
				var warn bool
				switch scope.level {
				case risk.Low:
					rowID, icon = hitAIAutoChoiceLow, iconCircleCheck
					accent, titleColor = pal.success, pal.text
				case risk.Medium:
					rowID, icon = hitAIAutoChoiceMedium, iconShield
					accent, titleColor = aiEffortAccentColor(pal), pal.text
				default:
					rowID, icon = hitAIAutoChoiceHigh, iconAlert
					accent, titleColor = pal.warning, pal.warning
					warn = true
				}
				selected := !isAsk && level == scope.level
				if selected && !warn {
					titleColor = accent
				}
				state.declareAIAutoChoiceRow(rowID, i+1, icon, scope.name, scope.description, accent, titleColor, selected, warn)
			}
		})
	}) {
		panel.autoMenu = false
	}
}

func (state *State) declareAIAutoChoiceRow(id gfx.ID, idx int, icon uint8, title, desc string, accent, titleColor gfx.Color, selected, warn bool) {
	pal := state.pal
	hovered := false
	focused := false
	if canvas := ui.Canvas(); canvas != nil {
		hovered = canvas.Hovered() == id || canvas.Pressed() == id
		if _, onChoice := aiAutoChoiceIndex(canvas.Focused()); onChoice {
			focused = canvas.Focused() == id
		} else {
			focused = state.ai.panel.autoIndex == idx
		}
	}
	var fill gfx.Color
	switch {
	case selected && warn:
		fill = withAlpha(pal.warning, 0.14)
	case selected:
		fill = withAlpha(accent, 0.12)
	case (hovered || focused) && warn:
		fill = withAlpha(pal.warning, 0.10)
	case hovered || focused:
		fill = pal.surfaceSoft
	}
	row := ui.Row().FillWidth().PadSides(5, 8, 5, 8).Gap(8).Items(ui.Center).Background(fill).Radius(7).
		HitWith(id, title, gfx.HitOptions{Role: gfx.RoleMenuItem, Selected: selected, Hint: desc})
	if state.ai.panel.autoFocus && focused {
		state.ai.panel.autoFocus = false
		row.RequestFocus()
	}
	row.Children(func() {
		ui.Icon(lucideIcons[icon]).Size(14, 14).Color(accent).Shrink(0)
		ui.Column().Grow(1).Basis(0).MinWidth(0).Gap(1).Children(func() {
			ui.Text(title).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(titleColor).LineHeight(15)
			ui.Wrap(desc).FillWidth().FontSize(metrics.FontSizeS - 1).Color(pal.muted).LineHeight(14)
		})
		if selected {
			ui.Icon(lucideIcons[iconCheck]).Size(13, 13).Color(accent).Shrink(0)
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
	if state.ai.routes.session.Kind != "" || state.ai.routes.pending != nil || state.ai.routes.Policy.Fail != 0 || state.ai.routes.Policy.Schedule != 0 {
		state.routeManual()
	}
}
