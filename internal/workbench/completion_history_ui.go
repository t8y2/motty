package workbench

import (
	"strings"

	"github.com/vivaui/viva/gfx"
	"motty/internal/completion"
)

// A delete hit identifies a particular history entry, even if the list
// moves or refilters between press and click.
type completionHistoryRemove struct {
	id      gfx.ID
	index   int
	host    string
	command string
}

func (state *State) completionHistoryRemoveAt(row, index int, candidate *completion.Candidate) gfx.ID {
	c := &state.completion
	remove := &c.list.historyRemoves[row]
	if !candidate.FromHistory {
		*remove = completionHistoryRemove{}
		return gfx.ID{}
	}
	if remove.id.IsZero() || remove.index != index || remove.host != candidate.HistoryHost || remove.command != candidate.Text {
		c.nextHistoryRemoveID++
		*remove = completionHistoryRemove{
			id:      hitCompletionRemove.At(c.nextHistoryRemoveID),
			index:   index,
			host:    candidate.HistoryHost,
			command: candidate.Text,
		}
	}
	return remove.id
}

func (state *State) clickCompletionHistoryRemove(id gfx.ID) {
	list := &state.completion.list
	if !list.active || state.activeSection != sectionTerminal || state.modal != modalNone ||
		state.activeSessionID != list.sessionID || state.completionSession() == nil || state.historyClearing() {
		return
	}
	for row, remove := range list.historyRemoves {
		if remove.id != id {
			continue
		}
		if remove.index == list.top+row && remove.index < len(list.candidates) {
			candidate := list.candidates[remove.index]
			if candidate.FromHistory && candidate.HistoryHost == remove.host && candidate.Text == remove.command {
				state.deleteHistoryCommand(remove.host, remove.command)
			}
		}
		return
	}
}

func (state *State) paintCompletionHistoryRemove(canvas *gfx.Canvas, id gfx.ID, row gfx.Rect, host string, selected bool) {
	m := state.messages.Completion
	label := m.RemoveHistoryHost
	if host == "" {
		label = m.RemoveHistoryAll
	}
	bounds := gfx.Rect{
		X: row.X + row.Width - completionTextEnd - completionRemoveSize,
		Y: row.Y + (row.Height-completionRemoveSize)/2, Width: completionRemoveSize, Height: completionRemoveSize,
	}
	color := state.pal.muted
	if selected {
		color = state.pal.onAccent
	}
	if canvas.Hovered() == id {
		canvas.Rounded(bounds, radius.control, withAlpha(color, 0.15))
	}
	canvas.HitWithOptions(id, bounds, label, gfx.HitOptions{
		Role: gfx.RoleButton, Cursor: gfx.PointerCursorHand, Hint: label, SkipTab: true, SkipFocus: true,
	})
	inset := (completionRemoveSize - completionIconSize) / 2
	icon := gfx.Rect{X: bounds.X + inset, Y: bounds.Y + inset, Width: completionIconSize, Height: completionIconSize}
	canvas.DrawIcon(lucideIcons[iconTrash], icon, color)
}

func completionMatchLength(candidate *completion.Candidate, line string) int {
	// Catalog rows show a single token and Insert is the unmatched tail of it.
	if candidate.FromCatalog {
		return len(candidate.Text) - len(candidate.Insert)
	}
	if strings.HasPrefix(candidate.Text, line) {
		return len(line)
	}
	return 0
}

// Use the shaped label for the highlight, including when it displays only
// parts of the typed prefix around an ellipsis.
func paintCompletionMatch(canvas *gfx.Canvas, command, label string, matched int, bounds gfx.Rect, style gfx.TextStyle) {
	if matched <= 0 || label == "" {
		return
	}
	var scratch [4]gfx.TextSpan
	spans := scratch[:0]
	if label == command {
		spans = canvas.TextSelectionStyle(spans, label, style, 0, matched)
	} else {
		const ellipsis = "…"
		for cut, r := range label {
			if r != '…' || !strings.HasPrefix(command, label[:cut]) || !strings.HasSuffix(command, label[cut+len(ellipsis):]) {
				continue
			}
			if cut > 0 {
				spans = canvas.TextSelectionStyle(spans, label, style, 0, min(cut, matched))
			}
			suffix := cut + len(ellipsis)
			if end := matched - (len(command) - len(label)); end > suffix {
				spans = canvas.TextSelectionStyle(spans, label, style, suffix, end)
			}
			break
		}
	}
	left := canvas.LabelOrigin(label, bounds, style, gfx.AlignStart)
	for _, span := range spans {
		x1, x2 := max(bounds.X, left+span.X), min(bounds.X+bounds.Width, left+span.X+span.Width)
		if x2 > x1 {
			canvas.Rounded(gfx.Rect{X: x1, Y: bounds.Y, Width: x2 - x1, Height: bounds.Height}, radius.control, withAlpha(style.Color, 0.22))
		}
	}
}
