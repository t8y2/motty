package workbench

import (
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
)

// monitorScroll is the scroll region of a hand-painted monitor panel: its
// viewport and the height of what is inside it.
type monitorScroll struct {
	body    gfx.Rect
	content float32
}

// monitorScrollGeometry is the region's geometry: where it shows and how far it
// can move.
type monitorScrollGeometry struct {
	Viewport        gfx.Rect
	MaxOffsetY      float32
	MaxOffsetX      float32
	HorizontalTrack gfx.Rect
	HorizontalThumb gfx.Rect
}

func (state *State) monitorScrollArea(p *monitorView) monitorScroll {
	b := state.monitorRect
	topChrome := monitorControlsHeight
	if w := state.moduleWindows.detachedOwner; w == nil || w.panel != sidePanelMonitor {
		topChrome += infoBarHeight
	}
	b.Y += topChrome
	b.Height = max(0, b.Height-topChrome-24)
	return monitorScroll{body: b, content: p.contentHeight}
}

func (scroll monitorScroll) Geometry() monitorScrollGeometry {
	return monitorScrollGeometry{Viewport: scroll.body, MaxOffsetY: max(scroll.content-scroll.body.Height, 0)}
}

// ScrollForKey moves offset as the key asks, reporting the offset and whether
// the key did anything.
func (scroll monitorScroll) ScrollForKey(offset float32, key gfx.Key, step float32) (float32, bool) {
	maxOffset := max(scroll.content-scroll.body.Height, 0)
	next := offset
	switch key {
	case gfx.KeyDown:
		next += step
	case gfx.KeyUp:
		next -= step
	case gfx.KeyPageDown:
		next += scroll.body.Height
	case gfx.KeyPageUp:
		next -= scroll.body.Height
	case gfx.KeyHome:
		next = 0
	case gfx.KeyEnd:
		next = maxOffset
	default:
		return offset, false
	}
	next = min(max(next, 0), maxOffset)
	return next, next != offset
}

// scrollMonitor moves the docked panel's body by the wheel.
func (state *State) scrollMonitor(e gfx.ScrollEvent) (gfx.EventResult, bool) {
	if state.sidePanelDetached(sidePanelMonitor) && !state.moduleWindows.detachedInput {
		return gfx.EventResult{}, false
	}
	if state.activeSection != sectionTerminal || !state.monitorShown(state.activePanelWorkspace()) || !pointInRect(e.X, e.Y, state.monitorRect) {
		return gfx.EventResult{}, false
	}
	s := state.contextSession()
	if s == nil || s.stats == nil {
		return gfx.EventResult{Handled: true}, true
	}
	p := &s.stats.panel
	geometry := state.monitorScrollArea(p).Geometry()
	step := e.DeltaY
	if e.Pages != 0 {
		step = e.StepYIn(1, geometry.Viewport.Height)
	}
	next := min(max(p.scroll+step, 0), geometry.MaxOffsetY)
	changed := next != p.scroll
	p.scroll = next
	return gfx.EventResult{Handled: true, Repaint: changed}, true
}

func (state *State) monitorPointer(e gfx.PointerEvent) (gfx.EventResult, bool) {
	if state.sidePanelDetached(sidePanelMonitor) && !state.moduleWindows.detachedInput {
		return gfx.EventResult{}, false
	}
	if state.modalBlocksPanel() || state.activeSection != sectionTerminal || !state.monitorShown(state.activePanelWorkspace()) {
		return gfx.EventResult{}, false
	}
	// A secondary press on a process row opens that process's actions, as the
	// tools tab's table did.
	if e.Kind == gfx.PointerDown && e.Button == gfx.PointerButtonSecondary &&
		state.openMonitorProcessMenu(e.Target, gfx.Point{X: e.X, Y: e.Y}) {
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	return gfx.EventResult{}, false
}

func (state *State) monitorKey(e gfx.KeyEvent) (gfx.EventResult, bool) {
	if state.sidePanelDetached(sidePanelMonitor) && !state.moduleWindows.detachedInput {
		return gfx.EventResult{}, false
	}
	if state.modalBlocksPanel() || state.activeSection != sectionTerminal || e.Release {
		return gfx.EventResult{}, false
	}
	if !state.monitorShown(state.activePanelWorkspace()) {
		return gfx.EventResult{}, false
	}
	if state.monitorMenu && state.monitorMenuSession != state.activeSessionID {
		state.monitorMenu = false
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	if !state.monitorMenu && e.Target == hitMonitorInterval && e.Key == gfx.KeyDown {
		state.monitorMenu = true
		state.monitorMenuSession = state.activeSessionID
		return gfx.EventResult{Handled: true, Repaint: true, Focus: hitMonitorEvery1, FocusVisible: true}, true
	}
	if e.Target == hitMonitorOverview || e.Target == hitMonitorDiskPage || e.Target == hitMonitorNetworkPage || e.Target == hitMonitorProcessPage {
		opts := state.monitorPageOptions()
		next, ok := components.TabsKeyDown(e.Target, opts[:], components.TabsHorizontal, components.DirectionLTR, e.Key)
		if ok {
			return gfx.EventResult{Handled: true, Repaint: true, Focus: next, FocusVisible: true}, true
		}
	}
	if state.monitorMenu && e.Key == gfx.KeyEscape {
		state.monitorMenu = false
		return gfx.EventResult{Handled: true, Repaint: true, Focus: hitMonitorInterval}, true
	}
	if e.Target != hitMonitorScroll {
		return gfx.EventResult{}, false
	}
	s := state.contextSession()
	if s == nil || s.stats == nil {
		return gfx.EventResult{}, false
	}
	p := &s.stats.panel
	if next, ok := state.monitorScrollArea(p).ScrollForKey(p.scroll, e.Key, 28); ok {
		p.scroll = next
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	return gfx.EventResult{}, false
}
