package workbench

import (
	"strings"

	"github.com/vivaui/viva/gfx"
)

var (
	hitDocumentOverview       = tree.ID(documentHits, "overview")
	hitDocumentOverviewToggle = tree.ID(documentHits, "overview-toggle")
)

type overviewLine struct {
	offset        int
	indent, width uint8
}

type documentOverview struct {
	value           string
	lines           []overviewLine
	count, tabWidth int

	track, thumb gfx.Rect
	grab         float32
	dragging     bool
}

// sample stores a bounded silhouette of the document. Scrolling only projects
// those samples into the editor's laid-out rows, including wrapping and folds.
func (m *documentOverview) sample(value string, lines, tabWidth int) {
	count := min(lines, 480)
	if m.value == value && m.count == count && m.tabWidth == tabWidth {
		return
	}
	m.value, m.count, m.tabWidth = value, count, tabWidth
	m.lines = m.lines[:0]
	if count == 0 {
		return
	}
	for i, line, offset := 0, 0, 0; i < count; i++ {
		target := i * lines / count
		for ; line < target; line++ {
			offset += strings.IndexByte(value[offset:], '\n') + 1
		}
		// Very long lines still take a fixed amount of work to measure.
		sample := value[offset:min(len(value), offset+192)]
		sample = sample[:lineEnd(sample)]
		width, indent := 0, 0
		for _, ch := range sample {
			switch ch {
			case '\t':
				width += tabWidth - width%tabWidth
			case ' ', '\r':
				width++
			default:
				if indent == 0 {
					indent = width + 1
				}
				width++
			}
			if width >= 70 {
				break
			}
		}
		if indent != 0 {
			m.lines = append(m.lines, overviewLine{offset, uint8(indent - 1), uint8(min(width, 70))})
		}
	}
}

func (d *fileDocument) paintDocumentOverview(canvas *gfx.Canvas, theme gfx.Theme, bounds gfx.Rect, value string) {
	m, editor := &d.ui.overview, &d.ui.code
	m.track, m.thumb = gfx.Rect{}, gfx.Rect{}
	if bounds.Width == 0 {
		m.dragging = false
		return
	}
	m.sample(value, editor.LineCount(), max(1, d.edit.options.TabWidth))
	canvas.Fill(bounds, theme.Muted.WithAlpha(.52))

	maxScroll := editor.MaxScrollY()
	// Use the editor box as the viewport size. The same track and thumb travel
	// drive both the displayed position and pointer navigation.
	totalHeight := maxScroll + bounds.Height
	scale := min(float32(.16), (bounds.Height-8)/totalHeight)
	m.track = gfx.Rect{X: bounds.X, Y: bounds.Y + 4, Width: bounds.Width, Height: totalHeight * scale}
	lastY := float32(-2)
	unit := (bounds.Width - 12) / 70
	ink := theme.MutedForeground.WithAlpha(.75)
	for _, line := range m.lines {
		top, ok := editor.YAtOffset(line.offset)
		y := top * scale
		if !ok || y-lastY < 1 {
			continue
		}
		canvas.Fill(gfx.Rect{
			X: bounds.X + 6 + float32(line.indent)*unit, Y: m.track.Y + y,
			Width: float32(line.width-line.indent) * unit, Height: 1,
		}, ink)
		lastY = y
	}
	if maxScroll <= 0 {
		m.dragging = false
		return
	}
	height := min(m.track.Height, max(10, bounds.Height*scale))
	travel := m.track.Height - height
	m.thumb = gfx.Rect{X: bounds.X, Y: m.track.Y + travel*editor.ScrollY()/maxScroll, Width: bounds.Width, Height: height}
	fill := theme.Selection.WithAlpha(.35)
	if m.dragging || canvas.Hovered() == hitDocumentOverview {
		fill = theme.Selection.WithAlpha(.52)
	}
	canvas.Fill(m.thumb, fill)
	canvas.HitWithOptions(hitDocumentOverview, m.track, d.owner.messages.CodeEditor.Overview,
		gfx.HitOptions{Role: gfx.RoleGroup, SkipFocus: true, Cursor: gfx.PointerCursorHand})
}

func (d *fileDocument) pointerDocumentOverview(event gfx.PointerEvent) gfx.EventResult {
	m := &d.ui.overview
	switch event.Kind {
	case gfx.PointerDown:
		if event.Target != hitDocumentOverview || event.Button != gfx.PointerButtonPrimary {
			return gfx.EventResult{}
		}
		m.dragging = true
		m.grab = m.thumb.Height / 2
		if event.Y >= m.thumb.Y && event.Y < m.thumb.Y+m.thumb.Height {
			m.grab = event.Y - m.thumb.Y
		}
	case gfx.PointerMove:
		if !m.dragging {
			return gfx.EventResult{}
		}
	default:
		if !m.dragging {
			return gfx.EventResult{}
		}
		m.dragging = false
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if travel := m.track.Height - m.thumb.Height; travel > 0 {
		fraction := (event.Y - m.grab - m.track.Y) / travel
		d.ui.code.SetScrollY(fraction * d.ui.code.MaxScrollY())
	}
	return gfx.EventResult{Handled: true, Repaint: true}
}
