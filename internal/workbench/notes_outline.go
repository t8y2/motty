package workbench

import (
	"strconv"
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/markdown"
	"github.com/vivaui/viva/ui"
	"motty/internal/workbench/icons"
)

var hitNoteOutline = tree.ID(notesHits, "outline")

type noteOutline struct {
	open     bool
	source   string
	headings []noteHeading
}

type noteHeading struct {
	label, level string
	offset       int
}

func (s *State) declareNoteOutlineButton(n *notesUI) {
	if n.sourceLanguage() != "markdown" {
		return
	}
	button := s.declareNoteToolbarButton(hitNoteOutline, s.noteText("Outline", "章节大纲", "Оглавление"), icons.ListTree, false)
	n.page.captureAnchor(n, hitNoteOutline, button)
}

// Build the menu once on open, from the same blocks as the preview. Keep the
// byte offsets so identically named headings remain distinct destinations.
func (n *notesUI) openNoteOutline() {
	if n.noteDraft == nil || n.selected == "" {
		return
	}
	v := &n.view
	v.menu, v.menuID = "outline", n.selected
	v.overlayFrom, v.returnFocus = hitNoteOutline, hitNoteOutline
	v.outline = noteOutline{open: true, source: n.body.String()}
	if n.doc.Source() != v.outline.source {
		n.doc.Parse(v.outline.source)
	}
	for i := range n.doc.Blocks {
		block := &n.doc.Blocks[i]
		if block.Kind != markdown.Heading {
			continue
		}
		var label strings.Builder
		for _, span := range n.doc.Spans(block) {
			label.WriteString(span.Text)
		}
		if title := strings.TrimSpace(label.String()); title != "" {
			v.outline.headings = append(v.outline.headings, noteHeading{
				label: title, level: "H" + strconv.Itoa(block.Level), offset: block.Start,
			})
		}
	}
}

func (s *State) declareNoteOutline(n *notesUI) {
	v := &n.view
	anchor, ok := n.page.anchorBox(n)
	// Another view can edit the shared draft while the menu is open.
	if !ok || v.menuID != n.selected || n.body.String() != v.outline.source {
		v.menu = ""
		return
	}
	ui.Menu(anchor, &v.outline.open, func(menu *ui.MenuItems) {
		menu.WidthRange(230, 360)
		if n.windowView {
			menu.Above()
		}
		if len(v.outline.headings) == 0 {
			menu.Item(s.noteText("No headings", "暂无标题", "Нет заголовков")).Disabled(true)
		}
		for _, h := range v.outline.headings {
			// Type-ahead matches the start of the label. Keep the level separate.
			row := menu.Item(h.label).Trailing(24, func(c *gfx.Canvas, b gfx.Rect, theme gfx.Theme) {
				c.LabelCenter(h.level, b, gfx.TextStyle{Size: theme.Metrics.FontSizeS, Color: theme.MutedForeground})
			})
			if row.Clicked() {
				id, source := v.menuID, v.outline.source
				s.after(func() {
					if n.selected == id && n.body.String() == source {
						s.jumpToNoteHeading(n, h.offset)
					}
				})
			}
		}
	})
	if !v.outline.open {
		v.menu = ""
	}
}

func (s *State) jumpToNoteHeading(n *notesUI, offset int) {
	if n.displayMode() == notePreview {
		if y, ok := n.rendered.YAtSource(n.body.String(), offset); ok {
			n.setPreviewScroll(y + 6)
		}
		return
	}
	if n.composing() || !s.activateNoteView(n) {
		return
	}
	n.body.MoveTo(n.body.RuneIndex(offset), false)
	n.captureNoteSelection()
	n.view.focus = hitNoteBody
	if y, ok := n.code.YAtOffset(offset); ok {
		n.code.SetScrollY(y)
	} else {
		n.code.Reveal(offset)
	}
}
