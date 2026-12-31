package workbench

import (
	"context"
	"fmt"
	"strings"

	"motty/internal/ai/store"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/text/find"
	"github.com/vivaui/viva/ui"
)

var (
	hitAIHistorySearch = tree.ID(aiPanelHits, "history-search")
	hitAIFind          = tree.ID(aiPanelHits, "find")
	hitAIFindField     = tree.ID(aiPanelHits, "find-field")
	hitAIFindPrevious  = tree.ID(aiPanelHits, "find-previous")
	hitAIFindNext      = tree.ID(aiPanelHits, "find-next")
	hitAIFindClose     = tree.ID(aiPanelHits, "find-close")
)

type aiSearchInput struct {
	field  ui.Field
	editor text.Editor
	key    func(gfx.KeyEvent) gfx.EventResult
}

func (s *State) declareAISearchInput(input *aiSearchInput, id gfx.ID, label string) ui.Box {
	if input.key == nil {
		input.field.Bind(&input.editor)
		input.key = s.aiSearchKey
	}
	return ui.TextField(&input.field, label, label, ui.WithID(id)).Icon(lucideIcons[iconSearch]).Height(28).Grow(1).MinWidth(0).OnKey(input.key)
}

type aiHistorySearch struct {
	input  aiSearchInput
	query  string
	cancel context.CancelFunc
}

func (p *aiPanel) leaveHistory() {
	p.history = false
	h := &p.historySearch
	if h.cancel != nil {
		h.cancel()
	}
	*h = aiHistorySearch{}
}

// Live turns can contain messages that have not been journalled yet.
func (c *aiConversation) matchesHistory(title, query string) bool {
	needle := strings.ToLower(query)
	if strings.Contains(strings.ToLower(title), needle) {
		return true
	}
	for i := range c.items {
		item := &c.items[i]
		var body string
		switch item.kind {
		case aiUser, aiAssistant:
			body = item.text
		case aiTool:
			body = item.result
		}
		if strings.Contains(strings.ToLower(body), needle) {
			return true
		}
	}
	return false
}

func (s *State) setAIHistory(saved []store.Conversation, query string) {
	ai, p := &s.ai, &s.ai.panel
	p.historyTop = 0
	p.historyList = ui.ListState{}
	ai.conversations = ai.historyEntries(saved, query)
	p.historyDates = p.historyDates[:0]
	for _, row := range ai.conversations {
		p.historyDates = append(p.historyDates, row.Updated.Local().Format("2006-01-02 15:04"))
	}
}

// Filter in the store before applying its result limit. Never block the window
// on a scan of message bodies, or apply a late result to a reopened history.
func (s *State) searchAIHistory(query string) {
	ai := &s.ai
	h := &ai.panel.historySearch
	if h.cancel != nil {
		h.cancel()
		h.cancel = nil
	}
	h.query = query
	st := ai.store
	if st == nil {
		s.setAIHistory(nil, query)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	ai.conversations = nil
	invalidate := s.options.Invalidate
	go func() {
		rows, err := st.ConversationsContext(ctx, query, aiMaxHistory)
		if ctx.Err() != nil {
			return
		}
		s.aiPostWithInvalidator(func(s *State) {
			if ctx.Err() != nil {
				return
			}
			cancel()
			s.ai.panel.historySearch.cancel = nil
			if !s.ai.panel.history || s.ai.store != st {
				return
			}
			if err != nil {
				s.ai.notice = err.Error()
			}
			s.setAIHistory(rows, query)
		}, invalidate)
	}()
}

func (s *State) declareAIHistorySearch() {
	h := &s.ai.panel.historySearch
	m := s.messages.AIPanel
	ui.Row().Height(44).Shrink(0).PadX(aiPad).Gap(8).Items(ui.Center).Children(func() {
		field := s.declareAISearchInput(&h.input, hitAIHistorySearch, m.HistorySearch)
		if h.input.editor.RuneCount() > 0 && field.Action(lucideIcons[iconClose], s.messages.SearchClear).ActionClicked() {
			h.input.field.SetText("")
			field.RequestFocus()
		}
		if query := strings.TrimSpace(h.input.editor.CommittedString()); query != h.query {
			s.searchAIHistory(query)
		}
		if s.ai.store != nil {
			ui.Button(m.HistoryExportAll).Small().Height(28).Shrink(0).Hit(hitAIHistoryExportAll, m.HistoryExportAll)
		}
	})
}

type aiFindMatch struct {
	surface int
	span    find.Match
}

type aiMessageFind struct {
	open      bool
	input     aiSearchInput
	query     *find.Query
	matches   []aiFindMatch
	scratch   []find.Match
	current   int
	truncated bool
	reveal    bool
}

func (f *aiMessageFind) active() (aiFindMatch, bool) {
	if f.current >= len(f.matches) {
		return aiFindMatch{}, false
	}
	return f.matches[f.current], true
}

func (s *State) openAISearch() {
	p := &s.ai.panel
	if p.history {
		p.focusTarget = hitAIHistorySearch
		p.historySearch.input.editor.SetSelection(text.Range{End: p.historySearch.input.editor.RuneCount()})
	} else if len(s.ai.items) > 0 {
		p.find.open = true
		p.focusTarget = hitAIFindField
		p.find.input.editor.SetSelection(text.Range{End: p.find.input.editor.RuneCount()})
	}
}

func (s *State) closeAIFind() {
	p := &s.ai.panel
	p.find = aiMessageFind{}
	p.focusTarget = hitAIInput
}

func (s *State) stepAIFind(delta int) {
	f := &s.ai.panel.find
	if n := len(f.matches); n > 0 {
		f.current = (f.current + delta + n) % n
		f.reveal = true
	}
	s.ai.panel.focusTarget = hitAIFindField
}

func (s *State) aiSearchKey(event gfx.KeyEvent) gfx.EventResult {
	p := &s.ai.panel
	editor := s.aiPanelEditor(event.Target)
	if editor == nil {
		return gfx.EventResult{}
	}
	if _, composing := editor.Composition(); composing {
		return gfx.EventResult{}
	}
	handled := gfx.EventResult{Handled: true, Repaint: true}
	switch event.Key {
	case gfx.KeyEscape:
		if !event.Repeat {
			if p.history {
				s.toggleAIHistory()
				handled.Focus = hitAIInput
			} else {
				s.closeAIFind()
			}
		}
	case gfx.KeyEnter:
		if p.history {
			if !event.Repeat && p.historySearch.cancel == nil && len(s.ai.conversations) > 0 {
				s.aiPanelClick(hitAIHistoryOpen.At(0))
			}
		} else if event.Modifiers&gfx.ModifierShift != 0 {
			s.stepAIFind(-1)
		} else {
			s.stepAIFind(1)
		}
	default:
		return gfx.EventResult{}
	}
	return handled
}

func (s *State) declareAIFindButton(size float32) {
	p := &s.ai.panel
	if !p.history && len(s.ai.items) > 0 && !p.find.open {
		s.declareIconButton(hitAIFind, iconSearch, s.messages.AIPanel.FindConversation, false, iconButtonQuiet).Size(size, size)
	}
}

func (s *State) declareAIFind() {
	p, m := &s.ai.panel, s.messages
	f := &p.find
	ui.Row().Height(44).Shrink(0).PadX(aiPad).Gap(4).Items(ui.Center).Children(func() {
		s.declareAISearchInput(&f.input, hitAIFindField, m.AIPanel.FindConversation)
		s.updateAIFind(f.input.editor.CommittedString())
		disabled := len(f.matches) == 0
		if f.query != nil {
			label := m.TerminalFindNoMatches
			if !disabled {
				format := m.TerminalFindCountFmt
				if f.truncated {
					format = m.TerminalFindTruncatedFmt
				}
				label = fmt.Sprintf(format, f.current+1, len(f.matches))
			}
			ui.Text(label).Color(s.pal.muted).FontSize(aiSizes.small).Shrink(0)
		}
		s.declareIconButton(hitAIFindPrevious, iconChevronUp, m.TerminalFindPrevious, disabled, iconButtonQuiet).Size(24, 24)
		s.declareIconButton(hitAIFindNext, iconChevronDown, m.TerminalFindNext, disabled, iconButtonQuiet).Size(24, 24)
		s.declareIconButton(hitAIFindClose, iconClose, m.TerminalFindClose, false, iconButtonQuiet).Size(24, 24)
	})
	if match, ok := f.active(); ok && f.reveal {
		row, _ := aiTextSurfaceRow(match.surface)
		first, last := p.messageList.Visible()
		if row < first || row > last || p.scrollToEnd || p.restoreMessage {
			s.revealAIMessage(row)
		}
	}
}

// Search the same byte offsets as selection and copy, excluding Markdown
// syntax and link destinations. A streaming reply invalidates only its suffix.
func (s *State) updateAIFind(pattern string) {
	p := &s.ai.panel
	f := &p.find
	previous, hadMatch := f.active()
	changed := f.query == nil || f.query.Pattern() != pattern
	if changed {
		f.matches = f.matches[:0]
		f.current, f.reveal = 0, false
		f.query = nil
		if pattern == "" {
			return
		}
		query, err := find.Compile(pattern, find.Options{})
		if err != nil {
			return
		}
		f.query = query
	}
	first := len(p.rows)
	if changed {
		first = 0
	}
	for row := range p.rows {
		if s.ensureAIMessageRow(row) {
			first = min(first, row)
		}
	}
	start := aiTextSurface(first, aiTextPrimary)
	cut := len(f.matches)
	for cut > 0 && f.matches[cut-1].surface >= start {
		cut--
	}
	if first == len(p.rows) && cut == len(f.matches) {
		return
	}
	if cut == find.DefaultLimit && f.truncated {
		// The changed suffix may have held the only result past the limit.
		start, cut = 0, 0
	}
	f.matches = f.matches[:cut]
	f.truncated = false
	for surface := start; surface < p.textSurfaces(); surface++ {
		value := p.textOf(surface)
		if value == "" {
			continue
		}
		row, part := aiTextSurfaceRow(surface)
		if v := &p.rows[row]; v.kind != aiAssistant {
			// The final ellipsis in a capped block has no source bytes.
			lines := v.plain[part].lines
			if len(lines) == 0 {
				continue
			}
			value = value[:lines[len(lines)-1].end]
		}
		left := find.DefaultLimit - len(f.matches)
		f.scratch, _ = f.query.Matches(f.scratch[:0], value, left+1)
		f.truncated = len(f.scratch) > left
		if f.truncated {
			f.scratch = f.scratch[:left]
		}
		for _, span := range f.scratch {
			f.matches = append(f.matches, aiFindMatch{surface, span})
		}
		if f.truncated {
			break
		}
	}
	if f.current >= len(f.matches) {
		f.current = 0
	}
	active, ok := f.active()
	f.reveal = ok && (f.reveal || changed || !hadMatch || active != previous)
}

func (f *aiMessageFind) highlight(surface int) ui.TextRange {
	if match, ok := f.active(); ok && match.surface == surface {
		return ui.TextRange{Anchor: match.span.Start, Focus: match.span.End}
	}
	return ui.TextRange{}
}

// The list first realizes the target row. Once painted, the text layout can
// locate an occurrence even several screens down in a single reply.
func (p *aiPanel) revealAIFind(canvas *gfx.Canvas, area gfx.Rect) {
	f := &p.find
	f.reveal = false
	match, ok := f.active()
	if !ok {
		return
	}
	row, part := aiTextSurfaceRow(match.surface)
	if row < p.textFirst || row > p.textLast {
		return
	}
	view := &p.rows[row]
	var y, height float32
	if view.kind == aiAssistant {
		rect, ok := view.md.CaretAt(match.span.Start)
		if !ok {
			return
		}
		y, height = rect.Y, rect.Height
	} else {
		v := &view.plain[part]
		for i, line := range v.lines {
			if line.end > match.span.Start {
				y, height = v.rect.Y+float32(i)*v.lineHeight, v.lineHeight
				break
			}
		}
	}
	bottom := area.Bottom()
	if g := p.scrollbar.geometry; g.CanEnd {
		bottom = min(bottom, g.EndButton.Y)
	}
	if height > 0 && (y < area.Y || y+height > bottom) {
		p.messageScroll.ScrollTo(p.messageScroll.Offset + y - area.Y - area.Height/3)
		canvas.RequestFrame()
	}
}
