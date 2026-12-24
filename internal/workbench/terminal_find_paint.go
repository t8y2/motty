package workbench

import (
	"math"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/term"
	"motty/internal/workbench/icons"
)

const (
	terminalFindButtonSize    = float32(24)
	terminalFindMinWidth      = float32(360)
	terminalFindQueryMinWidth = float32(80)
	terminalFindCountWidth    = float32(64)
	terminalFindCountPad      = float32(12)
	// terminalFindButtonCount is the buttons at the field's end: case, whole
	// word, regexp, history, settings, previous, next and close.
	terminalFindButtonCount = 8
	// terminalFindButtonsWidth is what the buttons at the field's right end
	// take, with their gaps and the field's inset.
	terminalFindButtonsWidth = terminalFindButtonCount*terminalFindButtonSize + terminalFindButtonCount*2 + 8
)

// terminalFindCountSlotWidth returns the width needed to display count without
// clipping, keeping terminalFindCountWidth as the minimum width so short counts
// do not shift the field layout. When fieldWidth is positive, the slot is
// capped so the query input keeps at least terminalFindQueryMinWidth.
func terminalFindCountSlotWidth(canvas *gfx.Canvas, count string, fieldWidth float32) float32 {
	if count == "" || canvas == nil {
		return terminalFindCountWidth
	}
	measured := float32(math.Ceil(float64(canvas.TextWidthWeight(count, metrics.FontSizeS, gfx.WeightMedium))))
	wanted := max(terminalFindCountWidth, measured+terminalFindCountPad)
	if fieldWidth <= 0 {
		return wanted
	}
	maxWidth := max(terminalFindCountWidth, fieldWidth-terminalFindButtonsWidth-terminalFindQueryMinWidth)
	return min(wanted, maxWidth)
}

// terminalFindControlsWidth is what the controls at the field's right end take,
// including the dynamic match count slot, buttons, gaps, and inset.
func terminalFindControlsWidth(countWidth float32) float32 {
	return countWidth + terminalFindButtonsWidth
}

// findBarSlots are the places of the find field and its count, which
// declareFindBar lays out and paintFindBarSlots fills.
type findBarSlots struct {
	field, count, settings, history ui.Box
	countWidth                      float32
}

// declareFindBar declares the bar of a pane whose search is open: one field
// across the row, with the magnifier inside its start and the match count, the
// option toggles, the history, settings, previous, next and close buttons inside
// its end.
func (state *State) declareFindBar(session *Session, barWidth float32) (slots findBarSlots) {
	find := &session.term.find
	disabled := len(find.matches) == 0
	maximized := state.deck.PaneMaximized(state.deck.ActiveWorkspace())
	fieldWidth := barWidth
	if maximized && fieldWidth > 0 {
		fieldWidth = max(0, fieldWidth-30)
	}
	// The last pixel row is the bar's divider, which would cover the
	// field's bottom border.
	ui.Row().Fill().PadSides(0, 0, 1, 0).Children(func() {
		ui.Stack().Grow(1).MinWidth(terminalFindMinWidth).FillHeight().Children(func() {
			slots.field = ui.Slot().Fill().Draw(session.term.findDraw)
			ui.Row().Absolute().Top(0).Bottom(0).Right(4).Items(ui.Center).Children(func() {
				slots.countWidth = terminalFindCountSlotWidth(ui.Canvas(), find.count, fieldWidth)
				slots.count = ui.Slot().Size(slots.countWidth, 22).Shrink(0).MarginSides(0, 2, 0, 0)
				state.declareFindToggle(hitTerminalFindCase, "Aa", state.messages.TerminalFindMatchCase, find.options.MatchCase).MarginSides(0, 2, 0, 0)
				state.declareFindToggle(hitTerminalFindWord, "W", state.messages.TerminalFindWholeWord, find.options.WholeWord).MarginSides(0, 2, 0, 0)
				state.declareFindToggle(hitTerminalFindRegexp, ".*", state.messages.TerminalFindRegexp, find.options.Regexp).MarginSides(0, 2, 0, 0)
				slots.history = state.declareFindButton(hitTerminalFindHistory, icons.History, state.messages.TerminalFindHistory, len(state.terminalFindHistory) == 0).MarginSides(0, 2, 0, 0)
				slots.settings = state.declareFindButton(hitTerminalFindSettings, icons.Settings, state.messages.FindSettings.Title, false).MarginSides(0, 2, 0, 0)
				state.declareFindButton(hitTerminalFindPrevious, icons.ArrowUp, state.messages.TerminalFindPrevious, disabled).MarginSides(0, 2, 0, 0)
				state.declareFindButton(hitTerminalFindNext, icons.ArrowDown, state.messages.TerminalFindNext, disabled).MarginSides(0, 2, 0, 0)
				state.declareFindButton(hitTerminalFindClose, icons.X, state.messages.TerminalFindClose, false)
			})
		})
		if maximized {
			state.declareSessionMaximizeButton(session)
		}
	})
	state.declareFindSettingsPopover(slots.settings)
	state.declareFindHistoryMenu(slots.history)
	return slots
}

// drawFindField paints the field in its place in the tree, so the controls
// declared after it sit over its surface; the count and the settings anchor
// follow in paintFindBarSlots.
func (state *State) drawFindField(d *ui.DrawContext, sessionID uint32) {
	session, ok := state.sessionByIDPointer(sessionID)
	if !ok || session.term == nil || !session.term.find.open {
		return
	}
	value := session.term.find.editor.String()
	focused := d.Canvas.Focused() == hitTerminalFindField
	// The field is square: it fills the bar, whose own edges are square.
	theme := state.Theme()
	theme.Metrics.RadiusControl = 0
	components.PaintInputGroup(d.Canvas, theme, d.Rect, components.InputGroupSnapshot{
		ID:            hitTerminalFindField,
		Label:         state.messages.TerminalFindLabel,
		Value:         value,
		Placeholder:   state.messages.TerminalFindPlaceholder,
		Focused:       focused,
		Invalid:       session.term.find.invalid,
		NativeEditing: focused && value != "",
		InlineStart:   components.InputGroupSlot{Kind: components.InputGroupSlotIcon, Icon: icons.Search},
		// An empty addon only reserves the room the declared controls sit in.
		InlineEnd: components.InputGroupSlot{Kind: components.InputGroupSlotText, Width: terminalFindControlsWidth(findFieldCountWidth(d.Canvas, session.term))},
	})
}

func findFieldCountWidth(canvas *gfx.Canvas, t *terminal) float32 {
	if t.paintFind.countWidth > 0 {
		return t.paintFind.countWidth
	}
	return terminalFindCountSlotWidth(canvas, t.find.count, 0)
}

func (state *State) paintFindBarSlots(canvas *gfx.Canvas, session *Session, slots findBarSlots) {
	rect := slots.count.Rect()
	text := elide(canvas, session.term.find.count, metrics.FontSizeS, gfx.WeightMedium, max(0, rect.Width-terminalFindCountPad))
	canvas.LabelCenter(text, rect, gfx.TextStyle{Size: metrics.FontSizeS, Weight: gfx.WeightMedium, Color: state.pal.muted})
}

// declareFindButton declares one of the bar's icon buttons: quiet until the
// pointer is over it, dimmed when there is nothing to go to.
func (state *State) declareFindButton(id gfx.ID, icon gfx.Icon, label string, disabled bool) ui.Box {
	foreground := state.pal.muted
	button := ui.Row().Size(terminalFindButtonSize, terminalFindButtonSize).Shrink(0).Center().Radius(radius.item).
		HitWith(id, label, gfx.HitOptions{Role: gfx.RoleButton, Disabled: disabled, SkipFocus: true})
	if disabled {
		foreground.Alpha *= 0.45
	} else {
		button.Hover(ui.Look{}.Background(state.pal.surfaceHot))
	}
	return button.Children(func() {
		icon := ui.Icon(icon).Size(14, 14).Color(foreground)
		if !disabled {
			icon.StateFrom(button).Hover(ui.Look{}.Color(state.pal.text))
		}
	})
}

// declareFindToggle declares one option toggle of the bar: a short caption that
// reads as pressed when the option is on, as a code editor's find bar shows
// "Aa", "W" and ".*".
func (state *State) declareFindToggle(id gfx.ID, caption, label string, active bool) ui.Box {
	return state.declareOptionToggle(id, caption, label, active, state.pal.accent, state.pal.onAccent)
}

// declareFilterToggle declares one option toggle beside the file panel's
// filter: on, it takes the soft accent fill and accent ink of the panel's
// active toolbar switches rather than the find bar's solid accent block.
func (state *State) declareFilterToggle(id gfx.ID, caption, label string, active bool) ui.Box {
	return state.declareOptionToggle(id, caption, label, active, state.pal.accentSoft, state.pal.accent)
}

func (state *State) declareOptionToggle(id gfx.ID, caption, label string, active bool, activeFill, activeInk gfx.Color) ui.Box {
	fill := gfx.Color{}
	foreground := state.pal.muted
	if active {
		fill = activeFill
		foreground = activeInk
	}
	toggle := ui.Row().Size(terminalFindButtonSize, terminalFindButtonSize).Shrink(0).Center().Radius(radius.item).
		Background(fill).HitWith(id, label, gfx.HitOptions{Role: gfx.RoleButton, Checked: active, Selected: active, SkipFocus: true})
	if !active {
		toggle = toggle.Hover(ui.Look{}.Background(state.pal.surfaceHot))
	}
	return toggle.Children(func() {
		captionText := ui.Text(caption).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Mono().Color(foreground)
		if !active {
			captionText.StateFrom(toggle).Hover(ui.Look{}.Color(state.pal.text))
		}
	})
}

// declareFindHistoryMenu declares the drop-down of remembered queries under the
// history button. Choosing one puts it in the field and searches it, as typing
// it would.
func (state *State) declareFindHistoryMenu(anchor ui.Box) {
	if !state.findHistoryOpen {
		return
	}
	m := state.messages
	ui.Menu(anchor, &state.findHistoryOpen, func(menu *ui.MenuItems) {
		history := state.terminalFindHistory
		if len(history) == 0 {
			menu.Label(m.TerminalFindHistoryEmpty)
			return
		}
		for _, entry := range history {
			query := entry
			if menu.Item(query).Clicked() {
				ui.After(func() { state.applyFindHistory(query) })
			}
		}
	})
}

// terminalFindRow walks the matches intersecting a row in buffer order.
func terminalFindRow(matches []term.SearchMatch, line, first int) (start, end int) {
	for first < len(matches) && matches[first].End.Line < line {
		first++
	}
	end = first
	for end < len(matches) && matches[end].Start.Line <= line {
		end++
	}
	return first, end
}

func terminalFindSpan(match term.SearchMatch, line, cols int) cellSpan {
	from, to := 0, cols
	if match.Start.Line == line {
		from = match.Start.Column
	}
	if match.End.Line == line {
		to = match.End.Column
	}
	return cellSpan{from: min(max(from, 0), cols), to: min(max(to, 0), cols)}
}

func (state *State) terminalFindBounds(geometry terminalGeometry, row int, span cellSpan) gfx.Rect {
	left := geometry.left + float32(span.from)*state.cellWidth
	right := geometry.left + float32(span.to)*state.cellWidth
	return gfx.Rect{X: left, Y: geometry.top + float32(row)*state.cellHeight, Width: right - left, Height: state.cellHeight}
}

// paintTerminalMatches fills the hits on one row, leaving the selection intact.
func (state *State) paintTerminalMatches(canvas *gfx.Canvas, matches []term.SearchMatch, activeIndex int, geometry terminalGeometry, row, line, first int, ink, background gfx.Color, omit cellSpan) int {
	start, end := terminalFindRow(matches, line, first)
	var fill, active cellSpan
	paint := func(span cellSpan) {
		if omit.from < omit.to && span.from < omit.to && span.to > omit.from {
			if span.from < omit.from {
				canvas.Fill(state.terminalFindBounds(geometry, row, cellSpan{from: span.from, to: omit.from}), background)
			}
			span.from = omit.to
		}
		if span.from < span.to {
			canvas.Fill(state.terminalFindBounds(geometry, row, span), background)
		}
	}
	for index := start; index < end; index++ {
		match := matches[index]
		if match.End.Line < line {
			continue
		}
		span := terminalFindSpan(match, line, geometry.cols)
		if span.to <= span.from {
			continue
		}
		if index == activeIndex {
			active = span
		}
		// Overlapping hits share one fill so their opacity does not stack.
		switch {
		case fill.to <= fill.from:
			fill = span
		case span.from < fill.to:
			fill.to = max(fill.to, span.to)
		default:
			paint(fill)
			fill = span
		}
	}
	if fill.to > fill.from {
		paint(fill)
	}
	if active.to > active.from {
		outline := ink
		if background.Alpha < 0.5 {
			outline = state.termPal.termFG
		}
		canvas.RoundedOutline(state.terminalFindBounds(geometry, row, active), 0, 1, outline)
	}
	return start
}

// terminalFindRuns splits only one-byte-per-cell ASCII runs, where each byte is
// one cell. Non-ASCII, wide, and combining-mark runs stay intact even when a
// stale or clamped match boundary lands inside their columns.
func terminalFindRuns(dst []gfx.TextRun, entry *rowEntry, find *terminalFind, line, cols, first int, ink gfx.Color) ([]gfx.TextRun, int) {
	start, end := terminalFindRow(find.matches, line, first)
	if start == end {
		return dst[:0], start
	}
	dst = dst[:0]
	matchIndex := start
	offset := 0
	for _, run := range entry.runs {
		runBytes := int(run.Bytes)
		piece := ""
		if runBytes >= 0 && offset+runBytes <= len(entry.text) {
			piece = entry.text[offset : offset+runBytes]
		}
		offset += runBytes
		from, to := int(run.Column), int(run.Column+run.Cells)
		for matchIndex < end && terminalFindSpan(find.matches[matchIndex], line, cols).to <= from {
			matchIndex++
		}
		if run.Cells <= 0 || run.Bytes != run.Cells || !asciiOnly(piece) {
			part := run
			if matchIndex < end {
				span := terminalFindSpan(find.matches[matchIndex], line, cols)
				if span.from < to && span.to > from {
					part.Color = ink
				}
			}
			dst = append(dst, part)
			continue
		}
		for from < to {
			for matchIndex < end && terminalFindSpan(find.matches[matchIndex], line, cols).to <= from {
				matchIndex++
			}
			cut, color := to, run.Color
			if matchIndex < end {
				span := terminalFindSpan(find.matches[matchIndex], line, cols)
				if span.from > from {
					cut = min(cut, span.from)
				} else {
					cut, color = min(cut, span.to), ink
				}
			}
			part := run
			if from != int(run.Column) || cut != to {
				part.Column, part.Cells = int32(from), int32(cut-from)
				part.Bytes = part.Cells
				part.Ligatures = part.Ligatures && part.Cells > 1
			}
			part.Color = color
			dst = append(dst, part)
			from = cut
		}
	}
	return dst, start
}
