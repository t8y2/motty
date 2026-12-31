package workbench

import (
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

const (
	aiMessageNavigationMarkerHeight        = float32(3)
	aiMessageNavigationMarkerWidth         = float32(12)
	aiMessageNavigationSelectedMarkerWidth = float32(20)
	aiMessageNavigationHoverMarkerWidth    = float32(26)
	aiMessageNavigationWaveRadius          = 2.5 * aiMessageNavigationTickSpacing
	aiMessageNavigationLaneWidth           = float32(28)
	aiMessageNavigationTickSpacing         = float32(10)
	aiMessageNavigationRailMaxHeight       = float32(420)
	aiMessageNavigationRailEdgeInset       = float32(32)
	aiMessageNavigationFadeHeight          = float32(24)
	aiMessageNavigationTooltipMax          = float32(240)
	aiMessageNavigationTooltipGap          = float32(8)
	aiMessageNavigationPreviewLimit        = 512
)

var aiMessageNavigationPreviewMotion = gfx.Motion{Duration: 140 * time.Millisecond, Easing: gfx.EaseOut}

// aiMessageNavigationWaveWidth keeps the hit target and tick pitch fixed. Only
// the painted length changes; the smoothstep falloff joins the resting width
// without a jump when a tick enters or leaves the pointer’s neighborhood.
func aiMessageNavigationWaveWidth(distance float32) float32 {
	weight := max(1-float32(math.Abs(float64(distance)))/aiMessageNavigationWaveRadius, 0)
	weight *= weight * (3 - 2*weight)
	return aiMessageNavigationMarkerWidth + weight*(aiMessageNavigationHoverMarkerWidth-aiMessageNavigationMarkerWidth)
}

// ensureAIMessageNavigation refreshes the user-message index and its plain-text
// previews only when the conversation's row structure changes.
func (state *State) ensureAIMessageNavigation() {
	ai, panel := &state.ai, &state.ai.panel
	if panel.navCacheValid && panel.navConv == ai.conv && panel.navRevision == ai.itemsRevision && panel.navItemCount == len(ai.items) {
		return
	}
	if !panel.navCacheValid || panel.navConv != ai.conv {
		panel.navScrollOffset = 0
	}
	preserveTargets := panel.navCacheValid && panel.navConv == ai.conv && len(ai.items) >= panel.navItemCount
	hoverRow, keyboardRow := -1, -1
	if preserveTargets && panel.navHovering && panel.navHoverIndex >= 0 && panel.navHoverIndex < len(panel.navRows) {
		hoverRow = panel.navRows[panel.navHoverIndex]
	}
	if preserveTargets && panel.navKeyboardSet && panel.navKeyboardIndex >= 0 && panel.navKeyboardIndex < len(panel.navRows) {
		keyboardRow = panel.navRows[panel.navKeyboardIndex]
	}
	panel.navRows = panel.navRows[:0]
	panel.navPreviews = panel.navPreviews[:0]
	for row := range ai.items {
		item := &ai.items[row]
		if item.kind != aiUser {
			continue
		}
		preview := aiMessageNavigationShortText(item.text)
		panel.navRows = append(panel.navRows, row)
		panel.navPreviews = append(panel.navPreviews, preview)
	}
	if len(panel.navRows) == 0 {
		panel.navScrollOffset = 0
	}
	panel.navConv, panel.navRevision, panel.navItemCount = ai.conv, ai.itemsRevision, len(ai.items)
	panel.navCacheValid = true
	panel.navHovering, panel.navKeyboardSet = false, false
	panel.navHoverIndex, panel.navKeyboardIndex = -1, -1
	panel.navTouchIndex, panel.navTouchSet = -1, false
	for index, row := range panel.navRows {
		if row == hoverRow {
			panel.navHoverIndex, panel.navHovering = index, true
		}
		if row == keyboardRow {
			panel.navKeyboardIndex, panel.navKeyboardSet = index, true
		}
	}
	panel.navTooltipBounds = gfx.Rect{}
}

func aiMessageNavigationShortText(value string) string {
	truncated := len(value) > aiMessageNavigationPreviewLimit
	if truncated {
		value = value[:aiMessageNavigationPreviewLimit]
		for !utf8.ValidString(value) {
			value = value[:len(value)-1]
		}
	}
	preview := strings.Join(strings.Fields(value), " ")
	if truncated {
		preview += "…"
	}
	return preview
}

func aiMessageNavigationBounds(geometry components.MessageScrollerGeometry, gutterWidth float32) gfx.Rect {
	height := min(geometry.Track.Height, aiMessageNavigationRailMaxHeight)
	if geometry.Track.Height > aiMessageNavigationRailEdgeInset*2 {
		height = min(height, geometry.Track.Height-aiMessageNavigationRailEdgeInset*2)
	}
	return gfx.Rect{
		X:      geometry.Track.X - gutterWidth,
		Y:      geometry.Track.Y + (geometry.Track.Height-height)/2,
		Width:  gutterWidth,
		Height: height,
	}
}

func aiMessageNavigationContentHeight(count int) float32 {
	if count <= 0 {
		return 0
	}
	return float32(count) * aiMessageNavigationTickSpacing
}

func aiMessageNavigationMaxOffset(count int, viewportHeight float32) float32 {
	return max(aiMessageNavigationContentHeight(count)-viewportHeight, 0)
}

func (state *State) aiMessageNavigationTickY(index int, geometry components.MessageScrollerGeometry) float32 {
	panel := &state.ai.panel
	if index < 0 || index >= len(panel.navRows) || geometry.Content.Height <= 0 {
		return geometry.Track.Y
	}
	viewport := panel.navBounds
	if viewport.Height <= 0 {
		viewport = aiMessageNavigationBounds(geometry, aiMessageNavigationLaneWidth)
	}
	if viewport.Height <= 0 {
		return geometry.Track.Y
	}
	contentHeight := aiMessageNavigationContentHeight(len(panel.navRows))
	maxOffset := aiMessageNavigationMaxOffset(len(panel.navRows), viewport.Height)
	offset := min(max(panel.navScrollOffset, 0), maxOffset)
	contentTop := max((viewport.Height-contentHeight)/2, 0)
	return viewport.Y + contentTop + aiMessageNavigationTickSpacing/2 +
		float32(index)*aiMessageNavigationTickSpacing - offset
}

func (state *State) aiMessageNavigationReveal(index int, always bool) {
	panel := &state.ai.panel
	if index < 0 || index >= len(panel.navRows) || panel.navBounds.Height <= 0 {
		return
	}
	maxOffset := aiMessageNavigationMaxOffset(len(panel.navRows), panel.navBounds.Height)
	if maxOffset <= 0 {
		panel.navScrollOffset = 0
		return
	}
	panel.navScrollOffset = min(max(panel.navScrollOffset, 0), maxOffset)
	center := aiMessageNavigationTickSpacing/2 + float32(index)*aiMessageNavigationTickSpacing
	fade := min(aiMessageNavigationFadeHeight, panel.navBounds.Height/2)
	if !always && center >= panel.navScrollOffset+fade &&
		center <= panel.navScrollOffset+panel.navBounds.Height-fade {
		return
	}
	panel.navScrollOffset = min(max(center-panel.navBounds.Height/2, 0), maxOffset)
}

func (state *State) aiMessageNavigationActiveIndex(geometry components.MessageScrollerGeometry) int {
	panel := &state.ai.panel
	if len(panel.navRows) == 0 {
		return -1
	}
	// At the live edge, row offsets can lag the scroller's final geometry while
	// the last answer/status row is being measured. The newest question is the
	// active one once the conversation itself has reached its end.
	if geometry.MaxOffset > 0 && geometry.Offset >= geometry.MaxOffset-0.5 {
		return len(panel.navRows) - 1
	}
	active := 0
	for index, row := range panel.navRows {
		if panel.messageList.RowOffset(row) > geometry.Offset+0.5 {
			break
		}
		active = index
	}
	return active
}

func (state *State) aiMessageNavigationIndexAt(y float32) int {
	state.ensureAIMessageNavigation()
	panel := &state.ai.panel
	if len(panel.navRows) == 0 || panel.navBounds.Height <= 0 {
		return -1
	}
	contentHeight := aiMessageNavigationContentHeight(len(panel.navRows))
	maxOffset := aiMessageNavigationMaxOffset(len(panel.navRows), panel.navBounds.Height)
	offset := min(max(panel.navScrollOffset, 0), maxOffset)
	contentTop := max((panel.navBounds.Height-contentHeight)/2, 0)
	position := (y - panel.navBounds.Y + offset - contentTop - aiMessageNavigationTickSpacing/2) /
		aiMessageNavigationTickSpacing
	if position <= 0 {
		return 0
	}
	if position >= float32(len(panel.navRows)-1) {
		return len(panel.navRows) - 1
	}
	return int(position + 0.5)
}

func (state *State) aiMessageNavigationPreview(index int) string {
	panel := &state.ai.panel
	if index < 0 || index >= len(panel.navRows) || index >= len(panel.navPreviews) {
		return ""
	}
	if preview := panel.navPreviews[index]; preview != "" {
		return preview
	}
	if len(state.ai.items[panel.navRows[index]].attachments) > 0 {
		return state.messages.AIPanel.MessageNavigationAttachment
	}
	return state.messages.AIPanel.MessageNavigationEmpty
}

func (state *State) aiMessageNavigationReply(index int) string {
	panel := &state.ai.panel
	if index < 0 || index >= len(panel.navRows) {
		return ""
	}
	answer := ""
	for row := panel.navRows[index] + 1; row < len(state.ai.items); row++ {
		item := &state.ai.items[row]
		if item.kind == aiUser {
			break
		}
		if item.kind == aiAssistant && strings.TrimSpace(item.text) != "" {
			answer = item.text
		}
	}
	return aiMessageNavigationShortText(answer)
}

func (state *State) aiMessageNavigationClickIndex() int {
	state.ensureAIMessageNavigation()
	panel := &state.ai.panel
	if panel.navTouchSet {
		index := panel.navTouchIndex
		panel.navTouchIndex, panel.navTouchSet = -1, false
		if index >= 0 && index < len(panel.navRows) {
			return index
		}
	}
	if panel.navHovering && panel.navHoverIndex >= 0 && panel.navHoverIndex < len(panel.navRows) {
		return panel.navHoverIndex
	}
	if panel.navKeyboardSet && panel.navKeyboardIndex >= 0 && panel.navKeyboardIndex < len(panel.navRows) {
		return panel.navKeyboardIndex
	}
	return state.aiMessageNavigationActiveIndex(panel.scrollbar.geometry)
}

// updateAIMessageNavigationLane measures only enough rows at the full width
// to know whether they fit. This projection does not change list heights,
// offsets, or the user-visible row views. Commit a changed lane on the next
// layout so the existing width-change path can restore the scroll anchor.
func (state *State) updateAIMessageNavigationLane(canvas *gfx.Canvas, room gfx.Rect) {
	panel := &state.ai.panel
	lane := float32(0)
	width := max(room.Width-2*aiPad, 0)
	if len(panel.navRows) > 0 && width > aiMessageNavigationLaneWidth && room.Height > 0 &&
		state.aiMessagesOverflowAtFullWidth(canvas, width, room.Height) {
		lane = aiMessageNavigationLaneWidth
	}
	if panel.navLane != lane {
		panel.navLane = lane
		canvas.RequestFrame()
	}
}

func (state *State) aiMessagesOverflowAtFullWidth(canvas *gfx.Canvas, width, viewport float32) bool {
	ai, panel := &state.ai, &state.ai.panel
	height := aiGap // the gap above the first message
	for index := range ai.items {
		item, row := &ai.items[index], &panel.rows[index]
		title, actions := state.aiMessageRowLabels(index, item)
		if !row.current(item, width, panel.cell, title) || row.actions != actions {
			for len(panel.navFullRows) <= index {
				panel.navFullRows = append(panel.navFullRows, aiRowView{})
			}
			probe := &panel.navFullRows[index]
			if probe.kind != item.kind {
				probe.valid = false
				probe.kind = item.kind
			}
			probe.expanded = row.expanded
			if !probe.current(item, width, panel.cell, title) || probe.actions != actions {
				state.aiBuild(canvas, probe, item, width, panel.cell, panel.cellHeight, title)
				probe.actions = actions
				if actions {
					probe.height += aiAnswerAction
				}
			}
			row = probe
		}
		height += row.height + aiGap
		if height > viewport+0.5 {
			return true
		}
	}
	if panel.statusLabel != "" {
		status, usage := state.aiRunStatusText()
		var lines [8]string
		bodyWidth := max(width-20, 1)
		n := len(canvas.WrapLines(lines[:0], status, aiSizes.small, gfx.WeightRegular, bodyWidth, 4))
		height += max(float32(n)*aiSizes.smallLine, 14) + aiGap
		if usage != "" {
			n = len(canvas.WrapLines(lines[:0], usage, aiSizes.small, gfx.WeightRegular, bodyWidth, 8))
			height += 4 + float32(n)*aiSizes.smallLine
		}
	}
	return height > viewport+0.5
}

func (state *State) paintAIMessageNavigation(canvas *gfx.Canvas, bounds gfx.Rect, geometry components.MessageScrollerGeometry) {
	state.ensureAIMessageNavigation()
	panel, pal := &state.ai.panel, state.pal
	if !panel.body.navigation.Valid() || len(panel.navRows) == 0 || geometry.MaxOffset <= 0 || geometry.Track.Height <= 0 || geometry.Content.Height <= 0 {
		panel.navBounds, panel.navTooltipBounds = gfx.Rect{}, gfx.Rect{}
		panel.navHovering = false
		panel.navHoverIndex, panel.navKeyboardIndex = -1, -1
		panel.navKeyboardSet = false
		panel.navTouchIndex, panel.navTouchSet = -1, false
		return
	}

	// Use the reserved width from this paint, not next frame's lane decision.
	// Align the rail alongside the existing scrollbar, outside the row content.
	navBounds := aiMessageNavigationBounds(geometry, panel.body.navigation.Rect().Width)
	if navBounds.Height <= 0 {
		panel.navBounds, panel.navTooltipBounds = gfx.Rect{}, gfx.Rect{}
		return
	}
	panel.navBounds = navBounds
	active := state.aiMessageNavigationActiveIndex(geometry)
	selected := active
	focused := canvas.FocusVisible() == hitAIMessageNavigation
	if focused {
		if !panel.navKeyboardSet {
			panel.navKeyboardIndex, panel.navKeyboardSet = active, true
		}
		if panel.navKeyboardIndex >= 0 && panel.navKeyboardIndex < len(panel.navRows) {
			selected = panel.navKeyboardIndex
		}
	} else {
		panel.navKeyboardSet = false
	}
	if panel.navHovering && panel.navHoverIndex >= 0 && panel.navHoverIndex < len(panel.navRows) {
		selected = panel.navHoverIndex
	}
	if focused && !panel.navHovering {
		state.aiMessageNavigationReveal(selected, true)
	} else if !panel.navHovering {
		if active == len(panel.navRows)-1 && geometry.MaxOffset > 0 && geometry.Offset >= geometry.MaxOffset-0.5 {
			// Keep the newest question at the bottom of the rail when the reader
			// is at the conversation's live edge.
			panel.navScrollOffset = aiMessageNavigationMaxOffset(len(panel.navRows), navBounds.Height)
		} else {
			state.aiMessageNavigationReveal(active, false)
		}
	}
	maxOffset := aiMessageNavigationMaxOffset(len(panel.navRows), navBounds.Height)
	panel.navScrollOffset = min(max(panel.navScrollOffset, 0), maxOffset)
	if selected < 0 {
		panel.navTooltipBounds = gfx.Rect{}
		return
	}

	firstIndex, lastIndex := 0, len(panel.navRows)-1
	if maxOffset > 0 {
		firstIndex = max(int(panel.navScrollOffset/aiMessageNavigationTickSpacing)-2, 0)
		lastIndex = min(int((panel.navScrollOffset+navBounds.Height)/aiMessageNavigationTickSpacing)+2, lastIndex)
	}
	topFade := panel.navScrollOffset > 1
	bottomFade := panel.navScrollOffset < maxOffset-1
	fadeHeight := min(aiMessageNavigationFadeHeight, navBounds.Height/2)
	wave := panel.navHovering && pointInRect(panel.pointer.X, panel.pointer.Y, navBounds)
	waveY := panel.pointer.Y
	if wave {
		// A short, centered rail can have blank space above or below its ticks.
		// Match click targeting by keeping the wave at the nearest end there.
		waveY = min(max(waveY, state.aiMessageNavigationTickY(0, geometry)),
			state.aiMessageNavigationTickY(len(panel.navRows)-1, geometry))
	}
	canvas.Clip(navBounds)
	for index := firstIndex; index <= lastIndex; index++ {
		y := state.aiMessageNavigationTickY(index, geometry)
		alpha := float32(1)
		if fadeHeight > 0 && topFade && y < navBounds.Y+fadeHeight {
			alpha = min(alpha, max((y-navBounds.Y)/fadeHeight, 0))
		}
		if fadeHeight > 0 && bottomFade && y > navBounds.Y+navBounds.Height-fadeHeight {
			alpha = min(alpha, max((navBounds.Y+navBounds.Height-y)/fadeHeight, 0))
		}
		markerWidth := aiMessageNavigationMarkerWidth
		if wave {
			markerWidth = aiMessageNavigationWaveWidth(y - waveY)
		} else if index == selected {
			markerWidth = aiMessageNavigationSelectedMarkerWidth
		}
		marker := gfx.Rect{
			X:     navBounds.X + navBounds.Width - markerWidth,
			Y:     y - aiMessageNavigationMarkerHeight/2,
			Width: markerWidth, Height: aiMessageNavigationMarkerHeight,
		}
		color := withAlpha(pal.muted, 0.72*alpha)
		if index == selected {
			color = withAlpha(pal.accent, alpha)
		}
		if focused && index == selected {
			focus := marker
			focus.X -= 2
			focus.Y -= 2
			focus.Width += 4
			focus.Height += 4
			canvas.RoundedBorder(focus, 4, 1, withAlpha(pal.focus, alpha), gfx.Color{})
		}
		canvas.Rounded(marker, marker.Height/2, color)
	}
	canvas.Unclip()

	messages := state.messages.AIPanel
	value := fmt.Sprintf(messages.MessageNavigationValueFmt, selected+1, len(panel.navRows))
	questionPreview := state.aiMessageNavigationPreview(selected)
	replyPreview := state.aiMessageNavigationReply(selected)
	description := questionPreview
	if replyPreview != "" {
		if description != "" {
			description += ". "
		}
		description += replyPreview
	}
	if hint := messages.MessageNavigationHint; hint != "" {
		if description != "" {
			description += ". "
		}
		description += hint
	}
	// Hint paints a hover tooltip; keep the keyboard guidance accessible through
	// Description without adding a visual popup over the conversation.
	canvas.HitWithOptions(hitAIMessageNavigation, navBounds, messages.MessageNavigationLabel, gfx.HitOptions{
		Role: gfx.RoleSlider, Cursor: gfx.PointerCursorHand, Value: value, Description: description,
		Range: gfx.ValueRange{
			Min: 0, Max: float64(len(panel.navRows) - 1), Now: float64(selected), Step: 1, Set: true,
		},
	})

	if !panel.navHovering && !focused {
		panel.navTooltipBounds = gfx.Rect{}
		return
	}
	questionStyle := gfx.TextStyle{Size: aiSizes.small, Weight: gfx.WeightRegular, Color: pal.text}
	replyStyle := gfx.TextStyle{Size: aiSizes.small, Weight: gfx.WeightRegular, Color: pal.muted}
	maxWidth := min(aiMessageNavigationTooltipMax, navBounds.X-bounds.X-2*aiMessageNavigationTooltipGap)
	if maxWidth < 96 {
		panel.navTooltipBounds = gfx.Rect{}
		return
	}
	textWidth := max(maxWidth-20, 1)
	// Pointer sweeps and glide frames reuse the same measured text until either
	// preview, available width, font metrics, or text size changes.
	font := canvas.FontGeneration()
	if panel.navQuestionText != questionPreview || panel.navReplyText != replyPreview ||
		panel.navLinesWidth != textWidth || panel.navLinesFont != font || panel.navLinesSize != aiSizes.small {
		panel.navQuestionLines = canvas.WrapLinesStyle(panel.navQuestionLines[:0], questionPreview, questionStyle, textWidth, 1, &panel.navQuestionEllipsis)
		if replyPreview == "" {
			panel.navReplyLines = panel.navReplyLines[:0]
		} else {
			panel.navReplyLines = canvas.WrapLinesStyle(panel.navReplyLines[:0], replyPreview, replyStyle, textWidth, 2, &panel.navReplyEllipsis)
		}
		panel.navQuestionText, panel.navReplyText = questionPreview, replyPreview
		panel.navLinesWidth, panel.navLinesFont, panel.navLinesSize = textWidth, font, aiSizes.small
	}
	if len(panel.navQuestionLines) == 0 {
		panel.navTooltipBounds = gfx.Rect{}
		return
	}
	lineHeight := aiSizes.smallLine
	replyGap := float32(2)
	tooltipHeight := float32(16) + float32(len(panel.navQuestionLines)+len(panel.navReplyLines))*lineHeight
	if len(panel.navReplyLines) > 0 {
		tooltipHeight += replyGap
	}
	if tooltipHeight > bounds.Height-8 {
		panel.navTooltipBounds = gfx.Rect{}
		return
	}
	tickY := state.aiMessageNavigationTickY(selected, geometry)
	tooltip := gfx.Rect{
		X: navBounds.X - maxWidth - aiMessageNavigationTooltipGap,
		Y: tickY - tooltipHeight/2, Width: maxWidth, Height: tooltipHeight,
	}
	tooltip.X = max(tooltip.X, bounds.X+4)
	tooltip.Y = min(max(tooltip.Y, bounds.Y+4), bounds.Y+bounds.Height-tooltip.Height-4)
	// Keep one preview in flight. The same pose moves the card and its hit
	// rectangle, and Viva handles interrupted motion and reduced motion.
	canvas.BeginGlide(hitAIMessageNavigationTooltip, 0, gfx.Point{Y: tooltip.Y}, aiMessageNavigationPreviewMotion)
	canvas.RoundedBorder(tooltip, 8, 1, pal.line, pal.surface)
	for index, line := range panel.navQuestionLines {
		canvas.Label(line, gfx.Rect{
			X: tooltip.X + 10, Y: tooltip.Y + 8 + float32(index)*lineHeight,
			Width: tooltip.Width - 20, Height: lineHeight,
		}, questionStyle)
	}
	replyTop := tooltip.Y + 8 + float32(len(panel.navQuestionLines))*lineHeight + replyGap
	for index, line := range panel.navReplyLines {
		canvas.Label(line, gfx.Rect{
			X: tooltip.X + 10, Y: replyTop + float32(index)*lineHeight,
			Width: tooltip.Width - 20, Height: lineHeight,
		}, replyStyle)
	}
	canvas.HitWithOptions(hitAIMessageNavigationTooltip, tooltip, "", gfx.HitOptions{Presentational: true})
	canvas.EndPose()
	if shown, ok := canvas.GlideShown(hitAIMessageNavigationTooltip); ok {
		tooltip.Y = shown.Y
	}
	panel.navTooltipBounds = tooltip
}

// jumpAIMessage places the selected user row at the top of the conversation and
// pauses the panel's automatic follow until the reader reaches the end again.
func (state *State) jumpAIMessage(row int) gfx.EventResult {
	panel := &state.ai.panel
	if panel.listing || row < 0 || row >= len(state.ai.items) || state.ai.items[row].kind != aiUser {
		return gfx.EventResult{Handled: true}
	}
	state.revealAIMessage(row)
	return gfx.EventResult{Handled: true, Repaint: true}
}

func (state *State) revealAIMessage(row int) {
	panel := &state.ai.panel
	panel.messageList.ScrollTo(row, ui.ListStart)
	panel.followSuppressed = true
	panel.scrollToEnd, panel.restoreMessage = false, false
	panel.resizeAnchor, panel.resizeAnchorFrac = 0, 0
	if panel.messageScroll != nil {
		panel.messageScroll.Follow(false)
	}
}

func (state *State) aiMessageNavigationKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if event.Target != hitAIMessageNavigation || state.ai.panel.listing {
		return gfx.EventResult{}, false
	}
	state.ensureAIMessageNavigation()
	panel := &state.ai.panel
	if len(panel.navRows) == 0 {
		return gfx.EventResult{}, false
	}
	index := panel.navKeyboardIndex
	if !panel.navKeyboardSet || index < 0 || index >= len(panel.navRows) {
		index = state.aiMessageNavigationActiveIndex(panel.scrollbar.geometry)
	}
	switch event.Key {
	case gfx.KeyUp, gfx.KeyLeft:
		index = max(index-1, 0)
	case gfx.KeyDown, gfx.KeyRight:
		index = min(index+1, len(panel.navRows)-1)
	case gfx.KeyHome:
		index = 0
	case gfx.KeyEnd:
		index = len(panel.navRows) - 1
	case gfx.KeyEnter, gfx.KeySpace:
		panel.navKeyboardIndex, panel.navKeyboardSet = index, true
		panel.navHovering = false
		state.aiMessageNavigationReveal(index, true)
		return state.jumpAIMessage(panel.navRows[index]), true
	default:
		return gfx.EventResult{}, false
	}
	panel.navKeyboardIndex, panel.navKeyboardSet = index, true
	panel.navHovering = false
	state.aiMessageNavigationReveal(index, true)
	return state.jumpAIMessage(panel.navRows[index]), true
}
