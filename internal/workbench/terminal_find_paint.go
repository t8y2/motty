package workbench

import (
	"time"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/term"
)

const (
	terminalFindButtonSize = float32(24)
	// terminalFindBarWidth is the width the floating find bar asks for inside a
	// terminal pane, and terminalFindBarMargin is how far it sits from the pane's
	// top and right edges.
	terminalFindBarWidth  = float32(440)
	terminalFindBarMargin = float32(12)
	terminalFindBarLayer  = uint16(100)
)

// paintTerminalFindBar paints the terminal's find bar as a floating surface in
// the pane's upper-right corner, above the grid, so opening it leaves the
// terminal's rows and columns untouched.
func (state *State) paintTerminalFindBar(canvas *gfx.Canvas, session *Session, paneTop float32) {
	t := session.term
	if t == nil || !t.find.open {
		return
	}
	find := &t.find
	area := t.paintGeometry.area
	if area.Width <= 0 || area.Height <= 0 {
		return
	}
	margin := terminalFindBarMargin
	inset := margin
	if area.Width <= 2*margin {
		inset = 0
	}
	width := min(area.Width-2*inset, terminalFindBarWidth)
	bounds := gfx.Rect{X: area.X + area.Width - inset - width, Y: area.Y + state.borderlessBarOverlap(paneTop) + margin, Width: width}
	m := state.messages
	snapshot := components.FindBarSnapshot{
		Find:        state.terminalFindFieldSnapshot(canvas, session),
		PreviousID:  hitTerminalFindPrevious,
		NextID:      hitTerminalFindNext,
		CloseID:     hitTerminalFindClose,
		MatchCaseID: hitTerminalFindCase, WholeWordID: hitTerminalFindWord, RegexpID: hitTerminalFindRegexp,
		FindInSelectionID:       hitTerminalFindSelection,
		MatchCase:               find.options.MatchCase,
		WholeWord:               find.options.WholeWord,
		Regexp:                  find.options.Regexp,
		FindInSelection:         find.inSelection,
		FindInSelectionDisabled: !terminalFindSelectionAvailable(t),
		Status:                  find.count,
		NoResults:               find.invalid || !find.scanning && find.query != "" && len(find.matches) == 0,
		Disabled:                !find.scanning && len(find.matches) == 0,
		Labels: components.FindBarLabels{
			Previous: m.TerminalFindPrevious, Next: m.TerminalFindNext, Close: m.TerminalFindClose,
			MatchCase: m.TerminalFindMatchCase, WholeWord: m.TerminalFindWholeWord, Regexp: m.TerminalFindRegexp,
			FindInSelection: m.TerminalFindInSelection,
		},
	}
	// Apply the entrance to both text and hit rectangles, including the
	// IME anchor. No snapshot of a query is retained or replayed on close.
	progress, _ := canvas.PlayOnce(t.controlID, findEnterSlot, true, interfaceMotion(canvas, 100*time.Millisecond).Duration)
	left := 1 - gfx.EaseOut.At(progress)
	canvas.BeginPose(t.controlID, findEnterSlot, gfx.Pose{Offset: gfx.Point{Y: -4 * left}, Fade: 0.75 * left}, gfx.Motion{}, gfx.Point{})
	canvas.PushLayer(terminalFindBarLayer)
	components.PaintFindBar(canvas, state.Theme(), bounds, snapshot)
	canvas.PopLayer()
	canvas.EndPose()
}

// terminalFindFieldSnapshot presents the find field's editor to Viva's find
// bar, with the same caret, selection, scroll and blink a code editor's find
// field has.
func (state *State) terminalFindFieldSnapshot(canvas *gfx.Canvas, session *Session) components.InputSnapshot {
	find := &session.term.find
	value := find.editor.String()
	focused := canvas.Focused() == hitTerminalFindField
	if !focused {
		find.blink.Rest()
	}
	selection := find.editor.Selection()
	snapshot := components.InputSnapshot{
		ID: hitTerminalFindField, Label: state.messages.TerminalFindLabel, Placeholder: state.messages.TerminalFindPlaceholder,
		Value: value, Focused: focused, Invalid: find.invalid, HideEditorText: true, NavigationKeys: false,
		ShowCaret:      focused && selection.Start == selection.End,
		Caret:          find.editor.ByteOffset(find.editor.Caret()),
		SelectionStart: find.editor.ByteOffset(selection.Start),
		SelectionEnd:   find.editor.ByteOffset(selection.End),
		Blink:          &find.blink,
		Scroll:         &find.scroll,
	}
	if marked, ok := find.editor.Composition(); ok {
		snapshot.CompositionStart, snapshot.CompositionEnd = find.editor.ByteOffset(marked.Start), find.editor.ByteOffset(marked.End)
	}
	return snapshot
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
func terminalFindRuns(dst []gfx.TextRun, entry *rowEntry, matches []term.SearchMatch, line, cols, first int, ink gfx.Color) ([]gfx.TextRun, int) {
	start, end := terminalFindRow(matches, line, first)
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
		for matchIndex < end && terminalFindSpan(matches[matchIndex], line, cols).to <= from {
			matchIndex++
		}
		if run.Cells <= 0 || run.Bytes != run.Cells || !asciiOnly(piece) {
			part := run
			if matchIndex < end {
				span := terminalFindSpan(matches[matchIndex], line, cols)
				if span.from < to && span.to > from {
					part.Color = ink
				}
			}
			dst = append(dst, part)
			continue
		}
		for from < to {
			for matchIndex < end && terminalFindSpan(matches[matchIndex], line, cols).to <= from {
				matchIndex++
			}
			cut, color := to, run.Color
			if matchIndex < end {
				span := terminalFindSpan(matches[matchIndex], line, cols)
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
