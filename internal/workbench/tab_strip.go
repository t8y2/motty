package workbench

import (
	"slices"

	"github.com/vivaui/viva/gfx"
	layoutcore "motty/internal/workspace"
)

// tabStrip keeps the tab list's scroll offset along its layout axis. Nothing
// animates and nothing runs on a timer.
type tabStrip struct {
	area     gfx.Rect // where the tabs are painted, as of the last paint
	vertical bool
	origin   float32 // where the first tab starts when not scrolled
	pitch    float32 // distance from one tab to the next
	tabWidth float32
	widths   []float32 // per-tab widths when the horizontal strip is content-sized
	offset   float32   // how far the tabs are scrolled along the layout axis
	max      float32   // the furthest offset; zero when every tab fits
	// lead is the height of the rows that scroll with the tabs but come before
	// the first of them: the navigation rail's pages, when the list is declared
	// under them. The offset then ranges from -lead there, with the pages in
	// view, to max.
	lead     float32
	revealed layoutcore.WorkspaceID
	// revealedIndex is the active tab's position in the combined top strip of
	// workspace, file-manager and settings tabs.
	revealedIndex    int
	hasRevealedIndex bool
	revealPicked     bool // wait for the new section's toolbar width before revealing a menu choice
}

// layout fits the offset to this paint's room and returns it. The active tab is
// scrolled into view when it becomes active, and kept visible across geometry
// changes. A wheel gesture that moves it out again is not undone on a repaint.
// Under a lead, the rows are part of a list that shows the pages above them
// first: arriving there or a new geometry keeps the rows where they are, as
// revealing the active tab would push the pages out of view.
func (strip *tabStrip) layout(area gfx.Rect, content float32, tabs []layoutcore.WorkspaceInfo, pitch, width float32, active layoutcore.WorkspaceID) float32 {
	activeIndex := -1
	if active != 0 {
		for index, tab := range tabs {
			if tab.ID == active {
				activeIndex = index
				break
			}
		}
	}
	return strip.layoutIndex(area, content, len(tabs), activeIndex, pitch, width, nil)
}

func tabStripTabPosition(widths []float32, index int, pitch, width float32) (start, actualWidth float32) {
	start, actualWidth = float32(index)*pitch, width
	if index < 0 || index >= len(widths) {
		return start, actualWidth
	}
	start = float32(index) * barGap
	for _, previous := range widths[:index] {
		start += previous
	}
	return start, widths[index]
}

// layoutIndex is layout for a strip whose workspace and runtime tabs share one
// scroll position. activeIndex is -1 when no tab is active. widths is nil for a
// uniform strip, or contains each horizontal tab's content-sized width.
func (strip *tabStrip) layoutIndex(area gfx.Rect, content float32, count, activeIndex int, pitch, width float32, widths []float32) float32 {
	extent, previousExtent, origin := area.Width, strip.area.Width, area.X
	if strip.vertical {
		extent, previousExtent, origin = area.Height, strip.area.Height, area.Y
	}
	strip.max = max(content-barGap-extent, -strip.lead)
	geometryChanged := extent != previousExtent || pitch != strip.pitch || width != strip.tabWidth || !slices.Equal(strip.widths, widths)
	switched := activeIndex >= 0 && strip.hasRevealedIndex && activeIndex != strip.revealedIndex
	revealChanged := activeIndex >= 0 && (!strip.hasRevealedIndex || activeIndex != strip.revealedIndex)
	if activeIndex >= 0 && activeIndex < count && (revealChanged || geometryChanged) {
		previousStart, previousWidth := tabStripTabPosition(strip.widths, activeIndex, strip.pitch, strip.tabWidth)
		previouslyVisible := strip.hasRevealedIndex && previousStart >= strip.offset && previousStart+previousWidth <= strip.offset+previousExtent
		switch {
		case strip.lead > 0 && !switched:
			// The pages above keep their place; only a change of the active tab reveals it.
		case !revealChanged && geometryChanged && !previouslyVisible:
			// A deliberate wheel scroll away from the active tab survives a repaint.
		default:
			start, activeWidth := tabStripTabPosition(widths, activeIndex, pitch, width)
			if start < strip.offset {
				strip.offset = start
			} else if start+activeWidth > strip.offset+extent {
				strip.offset = start + activeWidth - extent
			}
		}
	}
	strip.area, strip.origin, strip.pitch, strip.tabWidth = area, origin, pitch, width
	strip.widths = append(strip.widths[:0], widths...)
	strip.revealedIndex, strip.hasRevealedIndex = activeIndex, activeIndex >= 0
	strip.offset = strip.clamp(strip.offset)
	if strip.revealPicked {
		strip.revealPicked = false
		if activeIndex >= 0 && activeIndex < count && !strip.vertical {
			strip.revealPickedTab(activeIndex)
		}
	}
	return strip.offset
}

// clamp keeps an offset between the first of the lead, or the first tab, and
// the last tab's end.
func (strip *tabStrip) clamp(offset float32) float32 {
	return min(max(offset, -strip.lead), strip.max)
}

// scroll moves the tabs by a wheel or trackpad gesture over the strip. A mouse
// wheel scrolls vertically, so that counts as horizontal here.
func (strip *tabStrip) scroll(event gfx.ScrollEvent) (gfx.EventResult, bool) {
	if strip.max <= 0 && strip.lead <= 0 || !pointInRect(event.X, event.Y, strip.area) {
		return gfx.EventResult{}, false
	}
	extent := strip.area.Width
	if strip.vertical {
		extent = strip.area.Height
	}
	delta := event.DeltaX
	if strip.vertical {
		delta = event.DeltaY
	}
	if event.Pages != 0 {
		if strip.vertical {
			delta = event.StepYIn(1, extent)
		} else {
			delta = event.StepXIn(1, extent)
		}
	}
	if delta == 0 {
		if strip.vertical {
			delta = event.StepXIn(1, extent)
		} else {
			delta = event.StepYIn(1, extent)
		}
	}
	if !strip.scrollBy(delta) {
		return gfx.EventResult{Handled: true}, true
	}
	return gfx.EventResult{Handled: true, Repaint: true}, true
}

// scrollBy moves the tabs by delta along the layout axis, kept between the
// first of the lead (or of the tabs) and the last tab's end, and reports whether
// they moved.
func (strip *tabStrip) scrollBy(delta float32) bool {
	moved := strip.clamp(strip.offset + delta)
	if moved == strip.offset {
		return false
	}
	strip.offset = moved
	return true
}
