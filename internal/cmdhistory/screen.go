package cmdhistory

import (
	"strings"

	"motty/internal/term"
)

// Screen is what the recorder reads of a terminal: the cursor and the text of
// rows. Columns are cell columns, so a double-width character counts twice.
type Screen interface {
	// Cursor is the cursor's column and its row in the visible screen.
	Cursor() (x, y int)
	// Alt reports the alternate screen, where full-screen programs run.
	Alt() bool
	// Scrolled reports a view that is not the live screen.
	Scrolled() bool
	// Wrapped reports that row y continues on row y+1 (the line was too long).
	Wrapped(y int) bool
	// Span is the text of columns [from, to) of row y; to < 0 means the end of
	// the row, without the cell a wide character that did not fit left unwritten
	// before the wrap. With trim, blanks and the grey suggestion text some shells
	// draw after the cursor are dropped from its end.
	Span(y, from, to int, trim bool) string
	// ShellSuggestion reports whether the tail at the given cursor is drawn
	// in the foreground color reported by the owning shell.
	ShellSuggestion(y, x int, rightPrompt string) bool
}

// UnboundedScreen is implemented by a live emulator whose retained line can be
// read beyond the finite reproduction window used by the default screen view.
// It is intentionally distinct from Screen: no existing inline-only caller
// starts treating the entire scrollback as an input buffer.
type UnboundedScreen interface {
	Screen
	SpanUnbounded(y, from, to int, trim bool) string
	WrappedUnbounded(y int) bool
}

// TermScreen reads the emulator the application draws.
type TermScreen struct{ Term *term.Terminal }

func (s TermScreen) Cursor() (x, y int) {
	cursor := s.Term.Cursor()
	return cursor.X, cursor.Y
}

func (s TermScreen) Alt() bool      { return s.Term.Modes().AltScreen }
func (s TermScreen) Scrolled() bool { return s.Term.ViewOffset() != 0 }

func (s TermScreen) Wrapped(y int) bool {
	if _, rows := s.Term.Size(); y < 0 || y >= rows {
		return false
	}
	return s.Term.Row(y).Wrapped
}

// A negative row reads the emulator's retained history. The ring may hold
// fewer lines than the walk asks for, or none at all, so a row older than the
// oldest retained line is empty, not a panic: the draft walk stops there.
func (s TermScreen) unboundedRowValid(y int) bool {
	if y >= 0 {
		return true
	}
	return y >= -s.Term.Scrollback() && s.Term.Scrollback() > 0
}

func (s TermScreen) WrappedUnbounded(y int) bool {
	if !s.unboundedRowValid(y) {
		return false
	}
	return s.Term.Row(y).Wrapped
}

func (s TermScreen) SpanUnbounded(y, from, to int, trim bool) string {
	if !s.unboundedRowValid(y) {
		return ""
	}
	return visibleSpan(s.Term.Row(y), from, to, trim)
}

func (s TermScreen) Span(y, from, to int, trim bool) string {
	if _, rows := s.Term.Size(); y < 0 || y >= rows {
		return ""
	}
	return visibleSpan(s.Term.Row(y), from, to, trim)
}

func visibleSpan(row term.Row, from, to int, trim bool) string {
	cells := row.Cells
	if to < 0 || to > len(cells) {
		to = len(cells)
	}
	from = max(from, 0)
	if to == len(cells) && row.Wrapped {
		// A space the program wrote is in its cell; an unwritten one is padding.
		for to > from && cells[to-1].R == 0 && cells[to-1].Attr&term.WideTail == 0 {
			to--
		}
	}
	if trim {
		for to > from && (cells[to-1].R == 0 || cells[to-1].R == ' ' || term.GreySuggestion(cells[to-1])) {
			to--
		}
	}
	if from >= to {
		return ""
	}
	var out strings.Builder
	marks := row.Marks
	for column := from; column < to; column++ {
		cell := cells[column]
		if cell.Attr&term.WideTail != 0 {
			continue
		}
		switch {
		case cell.R == 0 || cell.Attr&term.Hidden != 0:
			out.WriteByte(' ')
		default:
			out.WriteRune(cell.R)
		}
		for _, mark := range marks {
			if int(mark.Col) == column && cell.Attr&term.Hidden == 0 {
				out.WriteRune(mark.R)
			}
		}
	}
	return out.String()
}

func (s TermScreen) ShellSuggestion(y, x int, rightPrompt string) bool {
	color := s.Term.ShellSuggestionColor()
	if color == 0 {
		return false
	}
	_, rows := s.Term.Size()
	for row := y; row < rows && row-y < maxRows; row++ {
		cells := s.Term.Row(row).Cells
		start := x
		for x < len(cells) && cells[x].FG == color && (cells[x].R != 0 || cells[x].Attr&term.WideTail != 0) {
			x++
		}
		if x == start {
			return false
		}
		rest := strings.TrimSpace(s.Span(row, x, -1, true))
		if !s.Wrapped(row) {
			return rest == "" || row == y && rest == rightPrompt
		}
		if rest != "" {
			return false
		}
		x = 0
	}
	return false
}
