package workbench

import (
	"math"
	"strings"

	"github.com/vivaui/viva/base"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"github.com/vivaui/viva/ui"
	markdownview "github.com/vivaui/viva/ui/markdown"
)

const (
	fileMarkdownSplitMinWidth = float32(640)
	fileMarkdownScrollBarSize = float32(6)
)

var (
	hitDocumentMarkdownModes  = tree.Sub(documentHits, tree.Name("markdown-mode"))
	hitDocumentMarkdownScroll = tree.ID(documentHits, "markdown-scroll")
)

// fileMarkdownMode is how a Markdown file window shows its document. Preview
// is the zero value, so a newly opened Markdown file renders by default.
type fileMarkdownMode uint8

const (
	fileMarkdownPreview fileMarkdownMode = iota
	fileMarkdownSource
	fileMarkdownSplit
)

// fileMarkdownState belongs to one fileDocument. The page control owns the
// parsed document and layout caches; this state owns the choices and geometry
// that outlive one paint.
type fileMarkdownState struct {
	mode fileMarkdownMode
	view markdownview.State

	source    string
	selection ui.TextSelection

	previewBounds  gfx.Rect
	scrollGeometry base.ScrollAreaGeometry
	scrollDragging bool
	scrollGrab     float32
	scrollHovered  bool

	// target is the page control's focus identity. Links are parts of that
	// control, so it is kept separately when the pointer is on ordinary text.
	target      gfx.ID
	linkPressed bool
	linkIndex   int

	focusPending bool

	// mermaid draws the document's mermaid blocks; mermaidVersion is its
	// version the preview was last laid out with, and mermaidDone lays the
	// preview out again when a diagram is ready. pixelScale is the display
	// scale the preview was last painted at.
	mermaid        mermaidDiagrams
	mermaidVersion uint64
	mermaidDone    func()
	pixelScale     float32
}

func (d *fileDocument) hasMarkdownView() bool {
	return d != nil && d.note == nil && d.image == nil && d.ready && isMarkdownName(d.name)
}

func (d *fileDocument) effectiveMarkdownMode(width float32) fileMarkdownMode {
	mode := d.markdown.mode
	if mode != fileMarkdownSource && mode != fileMarkdownSplit {
		mode = fileMarkdownPreview
	}
	if mode == fileMarkdownSplit && width < fileMarkdownSplitMinWidth {
		return fileMarkdownSource
	}
	return mode
}

// resetMarkdown clears the state that belongs to a source this window no
// longer shows. The current source and style are set again when declared.
func (d *fileDocument) resetMarkdown() {
	m := &d.markdown
	m.source = ""
	m.selection.Clear()
	m.view.Selection = base.TextRange{}
	m.view.Offset = 0
	m.previewBounds = gfx.Rect{}
	m.scrollGeometry = base.ScrollAreaGeometry{}
	m.scrollDragging = false
	m.scrollGrab = 0
	m.scrollHovered = false
	m.linkPressed = false
	m.linkIndex = 0
}

// prepareMarkdown fills the page control's model and installs its stable input
// callbacks. The UI calls it immediately before declaring the view.
func (d *fileDocument) prepareMarkdown() {
	m := &d.markdown
	source := d.editor.String()
	if source != m.source {
		m.source = source
		m.selection.Clear()
		m.mermaid.sourceChanged(source)
	}
	m.view.Source = source
	if m.mermaidDone == nil {
		m.mermaidDone = func() {
			d.markdown.view.Relayout()
			d.invalidateWindows()
		}
	}
	scale := m.pixelScale
	if scale <= 0 {
		scale = d.owner.pixelScale
	}
	codeImage := m.mermaid.prepare(d.owner, "", scale, m.mermaidDone)
	if m.mermaid.version != m.mermaidVersion {
		m.mermaidVersion = m.mermaid.version
		m.view.Relayout()
	}
	m.view.Style = components.MarkdownStyle{
		Size:       d.owner.terminalFontSize,
		LineHeight: max(20, d.owner.terminalFontSize+7),
		MonoFace:   d.owner.terminalFontFace,
		CodeInset:  28,
		Highlight:  highlightCode,
		CodeImage:  codeImage,
	}
	look := components.MarkdownLookFor(d.owner.Theme())
	look.Code = d.owner.previewColors
	m.view.Look = look
	m.view.Selection = m.selection.In(0)
	if m.view.Pointer == nil {
		m.view.Pointer = d.markdownPointer
	}
	if m.view.Key == nil {
		m.view.Key = d.markdownKey
	}
	if m.view.Scroll == nil {
		m.view.Scroll = d.markdownScroll
	}
}

// declareMarkdownContent lays out the part of the document area the chosen
// mode uses. The source editor paints itself after the page is laid out;
// markdown.View paints during page drawing.
func (d *fileDocument) declareMarkdownContent(mode fileMarkdownMode) {
	d.ui.sourceBox, d.ui.markdownBox = ui.Box{}, ui.Box{}
	d.prepareMarkdown()
	theme, m := d.owner.Theme(), d.owner.messages.FileWindow
	switch mode {
	case fileMarkdownPreview:
		d.ui.markdownBox = markdownview.View(m.MarkdownPreview, &d.markdown.view).
			FillWidth().FillHeight().Pad(12)
	case fileMarkdownSplit:
		ui.Row().FillWidth().FillHeight().Gap(1).Children(func() {
			d.ui.sourceBox = ui.Slot().Grow(1).Basis(0).FillHeight()
			ui.Slot().Width(1).FillHeight().Background(theme.Border)
			d.ui.markdownBox = markdownview.View(m.MarkdownPreview, &d.markdown.view).
				Grow(1).Basis(0).FillHeight().Pad(12)
		})
	default:
		d.ui.sourceBox = ui.Slot().FillWidth().FillHeight()
	}
	if d.ui.sourceBox.Valid() {
		d.declareCodeMenu(d.ui.sourceBox)
	}
}

// declareMarkdownModeSwitch declares the Markdown view choices in the footer.
func (d *fileDocument) declareMarkdownModeSwitch() {
	if !d.hasMarkdownView() {
		return
	}
	m := d.owner.messages.FileWindow
	group := &d.ui.markdownModes
	group.Reset()
	choices := [...]struct {
		mode fileMarkdownMode
		icon gfx.Icon
		text string
	}{
		{fileMarkdownSource, lucideIcons[iconCodeXml], m.Source},
		{fileMarkdownSplit, lucideIcons[iconColumns2], m.Split},
		{fileMarkdownPreview, lucideIcons[iconEye], m.Preview},
	}
	for i, choice := range choices {
		group.Item(hitDocumentMarkdownModes.At(i), choice.text).Icon(choice.icon).IconOnly().Outline()
		if d.markdown.mode == choice.mode {
			group.Selected(i)
		}
	}
	group.View(m.ViewMode).Size(96, 28).Shrink(0)
}

// clickMarkdown handles the view choices before the ordinary code-editor
// controls. It reports whether id belonged to the Markdown controls.
func (d *fileDocument) clickMarkdown(id gfx.ID) bool {
	index, ok := id.In(hitDocumentMarkdownModes)
	if !ok || !d.hasMarkdownView() {
		return false
	}
	d.markdown.mode = [...]fileMarkdownMode{
		fileMarkdownSource, fileMarkdownSplit, fileMarkdownPreview,
	}[min(max(index, 0), 2)]
	d.markdown.focusPending = true
	if d.markdown.mode == fileMarkdownPreview {
		d.edit.findOpen = false
		d.edit.goOpen = false
	}
	d.invalidateWindows()
	return true
}

func (d *fileDocument) markdownScrollMaximum() float32 {
	if d.markdown.scrollGeometry.MaxOffsetY > 0 {
		return d.markdown.scrollGeometry.MaxOffsetY
	}
	return max(0, d.markdown.view.Height()-d.markdown.previewBounds.Height)
}

func (d *fileDocument) setMarkdownOffset(offset float32) bool {
	offset = max(0, min(offset, d.markdownScrollMaximum()))
	if offset == d.markdown.view.Offset {
		return false
	}
	d.markdown.view.Offset = offset
	return true
}

// markdownPointer follows selection, links and ordinary text presses. The
// wrapper routes events aimed at the view or any link part here.
func (d *fileDocument) markdownPointer(event gfx.PointerEvent) gfx.EventResult {
	m := &d.markdown
	if d.closed || !d.hasMarkdownView() {
		return gfx.EventResult{}
	}
	if index, link := m.view.LinkIndex(event.Target); link {
		switch event.Kind {
		case gfx.PointerDown:
			if event.Button == gfx.PointerButtonPrimary || event.Button == gfx.PointerButtonNone {
				m.linkPressed, m.linkIndex = true, index
				m.selection.EndDrag()
				return gfx.EventResult{Handled: true}
			}
		case gfx.PointerUp:
			if m.linkPressed && index == m.linkIndex {
				if url := m.view.Link(index); url != "" && d.owner.options.OpenURL != nil {
					_ = d.owner.options.OpenURL(url)
				}
			}
			m.linkPressed = false
			return gfx.EventResult{Handled: true}
		}
		return gfx.EventResult{}
	}
	if event.Kind == gfx.PointerDown && event.Button == gfx.PointerButtonSecondary {
		return gfx.EventResult{}
	}
	if event.Kind == gfx.PointerDown || event.Kind == gfx.PointerMove || event.Kind == gfx.PointerUp {
		m.target = event.Target
	}
	if event.Kind == gfx.PointerUp {
		m.linkPressed = false
	}
	result := m.selection.PointerWithText(event, func(point gfx.Point) (ui.TextPoint, bool) {
		offset, ok := m.view.OffsetAt(point)
		return ui.TextPoint{Offset: offset}, ok
	}, func(int) string { return m.view.PlainText() })
	if result.Changed {
		m.view.Selection = m.selection.In(0)
	}
	outcome := gfx.EventResult{Handled: result.Handled, Repaint: result.Changed}
	if event.Kind == gfx.PointerDown && result.Handled {
		outcome.Focus = event.Target
	}
	return outcome
}

func (d *fileDocument) markdownScroll(event gfx.ScrollEvent) gfx.EventResult {
	if !d.hasMarkdownView() {
		return gfx.EventResult{}
	}
	step := event.DeltaY
	if event.Pages != 0 {
		step = event.StepYIn(1, d.markdown.previewBounds.Height)
	}
	changed := d.setMarkdownOffset(d.markdown.view.Offset + step)
	return gfx.EventResult{Handled: true, Repaint: changed}
}

// markdownKey handles keys routed by the page control. Clipboard and select
// all chords are repeated here because they can also arrive through OnShortcut.
func (d *fileDocument) markdownKey(event gfx.KeyEvent) gfx.EventResult {
	if d.closed || !d.hasMarkdownView() {
		return gfx.EventResult{}
	}
	d.markdown.target = event.Target
	if result, handled := d.markdownEditShortcut(event); handled {
		return result
	}
	if event.Release {
		return gfx.EventResult{}
	}
	if index, ok := d.markdown.view.LinkIndex(event.Target); ok &&
		(event.Key == gfx.KeyEnter || event.Key == gfx.KeySpace) {
		if url := d.markdown.view.Link(index); url != "" && d.owner.options.OpenURL != nil {
			_ = d.owner.options.OpenURL(url)
		}
		return gfx.EventResult{Handled: true}
	}
	step := max(20, d.owner.terminalFontSize*1.5)
	page := max(40, d.markdown.previewBounds.Height-step*2)
	offset := d.markdown.view.Offset
	switch event.Key {
	case gfx.KeyEscape:
		d.markdown.selection.Clear()
		d.markdown.view.Selection = base.TextRange{}
		return gfx.EventResult{Handled: true, Repaint: true}
	case gfx.KeyUp:
		offset -= step
	case gfx.KeyDown:
		offset += step
	case gfx.KeyPageUp:
		offset -= page
	case gfx.KeyPageDown:
		offset += page
	case gfx.KeyHome:
		offset = 0
	case gfx.KeyEnd:
		offset = math.MaxFloat32
	default:
		return gfx.EventResult{}
	}
	return gfx.EventResult{Handled: true, Repaint: d.setMarkdownOffset(offset)}
}

func (d *fileDocument) markdownEditShortcut(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if event.Release {
		return gfx.EventResult{}, false
	}
	m := &d.markdown
	chord, ok := keymap.FromEvent(event)
	if ok && d.owner.shortcuts.actionFor(chord) == shortcutCopy {
		if event.Repeat {
			return gfx.EventResult{Handled: true}, true
		}
		m.view.Selection = m.selection.In(0)
		if value := m.view.SelectedText(); value != "" && d.owner.options.SetClipboardText != nil {
			_ = d.owner.options.SetClipboardText(value)
		}
		return gfx.EventResult{Handled: true}, true
	}
	selectAll := strings.EqualFold(event.Text, "a") &&
		event.Modifiers&(gfx.ModifierControl|gfx.ModifierMeta) != 0
	if selectAll {
		if event.Repeat {
			return gfx.EventResult{Handled: true}, true
		}
		m.selection.Select(ui.TextPoint{}, ui.TextPoint{Offset: m.view.TextLen()})
		m.view.Selection = m.selection.In(0)
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	return gfx.EventResult{}, false
}

// markdownShortcut handles chords before the editor's clipboard route. The
// cached target excludes footer controls that happen to have focus.
func (d *fileDocument) markdownShortcut(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if !d.hasMarkdownView() || event.Target.IsZero() {
		return gfx.EventResult{}, false
	}
	_, onLink := d.markdown.view.LinkIndex(event.Target)
	if event.Target != d.markdown.target && !onLink {
		return gfx.EventResult{}, false
	}
	return d.markdownEditShortcut(event)
}

// markdownScrollbarPointer drags the caller-owned bar beside the rendered
// document. The page control owns wheel scrolling; this owns the bar.
func (d *fileDocument) markdownScrollbarPointer(event gfx.PointerEvent) (gfx.EventResult, bool) {
	if !d.hasMarkdownView() || d.markdown.scrollGeometry.MaxOffsetY <= 0 {
		return gfx.EventResult{}, false
	}
	m, geometry := &d.markdown, d.markdown.scrollGeometry
	over := pointInRect(event.X, event.Y, geometry.VerticalTrack)
	hoverChanged := m.scrollHovered != over
	if over {
		m.scrollHovered = true
	} else if event.Kind != gfx.PointerMove || !m.scrollDragging {
		m.scrollHovered = false
	}
	switch event.Kind {
	case gfx.PointerDown:
		if !over && event.Target != hitDocumentMarkdownScroll {
			return gfx.EventResult{Repaint: hoverChanged}, hoverChanged
		}
		thumb := geometry.VerticalThumb
		if pointInRect(event.X, event.Y, thumb) {
			m.scrollGrab = event.Y - thumb.Y
		} else {
			m.scrollGrab = thumb.Height / 2
		}
		m.scrollDragging = true
		d.setMarkdownOffset(geometry.VerticalOffsetForThumb(event.Y - m.scrollGrab))
		return gfx.EventResult{Handled: true, Repaint: true}, true
	case gfx.PointerMove:
		if !m.scrollDragging {
			return gfx.EventResult{Repaint: hoverChanged}, hoverChanged
		}
		d.setMarkdownOffset(geometry.VerticalOffsetForThumb(event.Y - m.scrollGrab))
		return gfx.EventResult{Handled: true, Repaint: true}, true
	case gfx.PointerUp, gfx.PointerExit:
		if !m.scrollDragging {
			return gfx.EventResult{Repaint: hoverChanged}, hoverChanged
		}
		m.scrollDragging = false
		if event.Kind == gfx.PointerExit {
			m.scrollHovered = false
		}
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	return gfx.EventResult{Repaint: hoverChanged}, hoverChanged
}

// finishMarkdownPaint records geometry after page layout and paints the
// scrollbar over the rendered document. It also discovers the page control's
// identity so a mode switch can restore focus to the preview.
func (d *fileDocument) finishMarkdownPaint(canvas *gfx.Canvas) {
	if !d.hasMarkdownView() || !d.ui.markdownBox.Valid() {
		return
	}
	m := &d.markdown
	if scale := canvas.PixelScale(); scale > 0 && scale != m.pixelScale && len(m.mermaid.diagrams) > 0 {
		m.pixelScale = scale
		d.invalidateWindows()
	}
	scrollBounds := d.ui.markdownBox.Rect()
	m.previewBounds = scrollBounds
	for _, hit := range canvas.Hits() {
		if hit.Label == d.owner.messages.FileWindow.MarkdownPreview && !hit.ID.IsZero() {
			m.target = hit.ID
			m.previewBounds = hit.Bounds
			break
		}
	}
	m.scrollGeometry = base.LayoutScrollArea(
		scrollBounds,
		gfx.Size{Width: scrollBounds.Width, Height: max(1, m.view.Height())},
		base.ScrollAreaLayout{OffsetY: m.view.Offset, BarSize: fileMarkdownScrollBarSize},
	)
	m.view.Offset = m.scrollGeometry.OffsetY
	paintScrollbarBar(canvas, d.owner.Theme(), m.scrollGeometry, true,
		hitDocumentMarkdownScroll, d.owner.messages.FileWindow.ScrollMarkdown, "", true, m.scrollHovered)
	if m.focusPending {
		m.focusPending = false
		if d.effectiveMarkdownMode(m.previewBounds.Width) == fileMarkdownPreview && !m.target.IsZero() {
			canvas.RequestFocus(m.target)
		} else if d.ui.sourceBox.Valid() {
			canvas.RequestFocus(hitDocumentInput)
		}
	}
}
