package workbench

import (
	"fmt"
	"math"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	"motty/internal/desktop"
)

// The display menu of a remote desktop's bar chooses which part of a desktop
// the server draws as one picture the tab shows. A server that names its
// screens (VNC's ExtendedDesktopSize pseudo-encoding) is offered each of them;
// one that does not, such as macOS Screen Sharing, which merges every display
// into one picture, lets the user draw the region that is one display on the
// picture. The choice is saved with the host.

// syncScreens keeps the screens the server last named and shows the one the
// host chose whenever the server says where it is.
func (view *desktopView) syncScreens() {
	source, ok := view.session.(desktop.ScreenSource)
	if !ok {
		return
	}
	screens, version := source.Screens()
	if version == view.screensVersion {
		return
	}
	view.screens, view.screensVersion = screens, version
	if view.screenID == 0 {
		return
	}
	rect := desktop.Rect{}
	found := false
	for _, screen := range screens {
		if screen.ID == view.screenID {
			rect, found = screen.Rect, true
			break
		}
	}
	// A screen the server no longer names shows the whole desktop until it does.
	if selector, ok := view.session.(desktop.ScreenSelector); ok {
		target := view.screenID
		if !found {
			target = 0
		}
		_ = selector.SelectScreen(target)
		return
	}
	if viewer, ok := view.session.(desktop.RegionViewer); ok && viewer.ViewRegion() != rect {
		_ = viewer.SetViewRegion(rect)
	}
}

// restoreDesktopViewRegion puts the saved display choice of the host's session
// on its desktop: a region at once, a screen the server named when it names
// its screens (see syncScreens).
func (state *State) restoreDesktopViewRegion(session *Session) {
	view := session.desk
	viewer, ok := view.session.(desktop.RegionViewer)
	if !ok {
		return
	}
	view.screenID = session.host.DesktopScreen
	if region := session.host.DesktopRegion; view.screenID == 0 && !region.Empty() {
		_ = viewer.SetViewRegion(region)
	}
}

// showsDisplays reports whether the desktop has displays to choose between: a
// server that names one screen has nothing to choose, one that names several
// has, and one that names none may draw several into its picture.
func (view *desktopView) showsDisplays() bool {
	if _, ok := view.session.(desktop.RegionViewer); !ok {
		return false
	}
	return len(view.screens) != 1
}

// declareDesktopDisplayMenu declares the menu under the bar's displays button.
func (state *State) declareDesktopDisplayMenu(session *Session, view *desktopView, anchor ui.Box) {
	if !view.screenMenu {
		return
	}
	viewer, ok := view.session.(desktop.RegionViewer)
	if !ok {
		return
	}
	view.syncScreens()
	m := state.messages.Desktop
	current := viewer.ViewRegion()
	selector, selectable := view.session.(desktop.ScreenSelector)
	shown := uint32(0)
	if selectable {
		shown = selector.ShownScreen()
	}
	ui.PopupLayer(dialogLayer)
	ui.Menu(anchor, &view.screenMenu, func(menu *ui.MenuItems) {
		menu.WidthRange(240, 240)
		if menu.Item(m.DisplayAll).Chosen(current.Empty() && shown == 0).Clicked() {
			ui.After(func() { state.setDesktopDisplay(session, 0, desktop.Rect{}) })
		}
		if len(view.screens) == 0 {
			menu.Separator()
			if menu.Item(m.DisplayPick).Clicked() {
				ui.After(func() { state.startDesktopPick(session) })
			}
			return
		}
		menu.Separator()
		for index, screen := range view.screens {
			chosen := current == screen.Rect
			if selectable {
				chosen = shown == screen.ID
			}
			if menu.Item(fmt.Sprintf(m.DisplayFmt, index+1)).Chosen(chosen).Clicked() {
				ui.After(func() { state.setDesktopDisplay(session, screen.ID, screen.Rect) })
			}
		}
	})
}

// setDesktopDisplay shows the whole desktop (a zero screen and region), one
// screen the server named, or a region of the desktop, and saves the choice
// with the host.
func (state *State) setDesktopDisplay(session *Session, screenID uint32, rect desktop.Rect) {
	view := session.desk
	var err error
	if selector, ok := view.session.(desktop.ScreenSelector); ok && (screenID != 0 || rect.Empty()) {
		err = selector.SelectScreen(screenID)
	} else if viewer, ok := view.session.(desktop.RegionViewer); ok {
		err = viewer.SetViewRegion(rect)
	} else {
		return
	}
	if err != nil {
		state.showActionFailure(state.messages.Desktop.Display, err, err.Error())
		return
	}
	view.screenID = screenID
	view.picking, view.pickDragging = false, false
	host := session.host
	host.DesktopScreen, host.DesktopRegion = screenID, rect
	if screenID != 0 {
		// A screen is saved by the id the server keeps for it, not by where it
		// was when it was chosen.
		host.DesktopRegion = desktop.Rect{}
	}
	if index := state.hostIndex(session.HostID); index >= 0 {
		state.replaceHost(index, state.hosts[index], hostWithDisplay(state.hosts[index], host))
		state.save()
	} else {
		session.host = host
	}
}

// hostWithDisplay is saved with the display choice of chosen: nothing else of
// the saved host is taken from the session's copy.
func hostWithDisplay(saved, chosen Host) Host {
	saved.DesktopScreen, saved.DesktopRegion = chosen.DesktopScreen, chosen.DesktopRegion
	return saved
}

// startDesktopPick starts choosing the region to show on the whole desktop's
// picture: whatever was shown before comes back when the pick is cancelled.
func (state *State) startDesktopPick(session *Session) {
	view := session.desk
	viewer, ok := view.session.(desktop.RegionViewer)
	if !ok || view.ended {
		return
	}
	view.pickPrevious, view.pickPreviousScreen = viewer.ViewRegion(), view.screenID
	if !view.pickPrevious.Empty() && viewer.SetViewRegion(desktop.Rect{}) == nil {
		view.screenID = 0
	}
	view.picking, view.pickDragging = true, false
}

// cancelDesktopPick leaves the pick and shows what was shown before.
func (state *State) cancelDesktopPick(session *Session) {
	view := session.desk
	if !view.picking {
		return
	}
	view.picking, view.pickDragging = false, false
	if viewer, ok := view.session.(desktop.RegionViewer); ok {
		_ = viewer.SetViewRegion(view.pickPrevious)
	}
	view.screenID = view.pickPreviousScreen
}

// desktopPickPointer handles the pointer while the user draws the region to
// show: the drag is the region, and nothing reaches the remote desktop until
// it ends.
func (state *State) desktopPickPointer(session *Session, event gfx.PointerEvent) gfx.EventResult {
	view := session.desk
	if event.Kind == gfx.PointerExit && !view.pickDragging {
		return gfx.EventResult{}
	}
	area := state.desktopGeometryAtSize(session, event.Viewport).area
	point := gfx.Point{
		X: min(max(event.X, area.X), area.X+area.Width),
		Y: min(max(event.Y, area.Y), area.Y+area.Height),
	}
	switch event.Kind {
	case gfx.PointerDown:
		if event.Button == gfx.PointerButtonPrimary {
			view.pickDragging = true
			view.pickFrom, view.pickTo = point, point
			return gfx.EventResult{Handled: true, Repaint: true}
		}
	case gfx.PointerMove:
		if view.pickDragging {
			view.pickTo = point
			return gfx.EventResult{Handled: true, Repaint: true}
		}
	case gfx.PointerUp:
		if view.pickDragging && event.Button == gfx.PointerButtonPrimary {
			view.pickTo = point
			view.pickDragging = false
			rect := view.pickRect(area)
			if rect.Width < desktopPickMinimum || rect.Height < desktopPickMinimum {
				// A click or a slip: nothing was chosen, the pick goes on.
				return gfx.EventResult{Handled: true, Repaint: true}
			}
			state.setDesktopDisplay(session, 0, rect)
			return gfx.EventResult{Handled: true, Repaint: true}
		}
	}
	return gfx.EventResult{Handled: true}
}

// desktopPickMinimum is the smallest region, in remote pixels, a drag must
// cover to be taken for a display rather than a click.
const desktopPickMinimum = 16

// pickRect is the rectangle the drag covered, in remote picture pixels, clamped
// to the picture.
func (view *desktopView) pickRect(area gfx.Rect) desktop.Rect {
	origin, scale := view.place(area)
	if scale <= 0 {
		scale = 1
	}
	toPixel := func(value, start float32) int {
		return int(math.Floor(float64((value - start) / scale)))
	}
	left, right := min(view.pickFrom.X, view.pickTo.X), max(view.pickFrom.X, view.pickTo.X)
	top, bottom := min(view.pickFrom.Y, view.pickTo.Y), max(view.pickFrom.Y, view.pickTo.Y)
	x0, x1 := clampInt(toPixel(left, origin.X), 0, view.width), clampInt(toPixel(right, origin.X)+1, 0, view.width)
	y0, y1 := clampInt(toPixel(top, origin.Y), 0, view.height), clampInt(toPixel(bottom, origin.Y)+1, 0, view.height)
	return desktop.Rect{X: x0, Y: y0, Width: x1 - x0, Height: y1 - y0}
}

func clampInt(value, low, high int) int { return min(max(value, low), high) }

// paintDesktopPick draws the pick over the picture: the drag's region stays
// bright inside a border and the rest of the picture is dimmed; before the
// drag starts, a line says what to do.
func (state *State) paintDesktopPick(canvas *gfx.Canvas, view *desktopView, area gfx.Rect, origin gfx.Point, scale float32) {
	pal, m := state.pal, state.messages.Desktop
	shown := gfx.Rect{X: origin.X, Y: origin.Y, Width: float32(view.width) * scale, Height: float32(view.height) * scale}
	left, top := max(shown.X, area.X), max(shown.Y, area.Y)
	right, bottom := min(shown.X+shown.Width, area.X+area.Width), min(shown.Y+shown.Height, area.Y+area.Height)
	if right <= left || bottom <= top {
		return
	}
	if !view.pickDragging {
		style := gfx.TextStyle{Size: metrics.FontSizeS, Weight: gfx.WeightMedium, Color: pal.text}
		width := canvas.TextWidthWeight(m.DisplayPickHint, style.Size, style.Weight) + 24
		const bandHeight = 28
		x := (left + right) / 2
		y := top + 12
		if x-width/2 < left {
			x = left + width/2
		}
		band := gfx.Rect{X: x - width/2, Y: y, Width: width, Height: bandHeight}
		canvas.Rounded(band, radius.popup, withAlpha(pal.shell, 0.85))
		canvas.LabelCenter(m.DisplayPickHint, band, style)
		return
	}
	selection := gfx.Rect{
		X:      min(view.pickFrom.X, view.pickTo.X),
		Y:      min(view.pickFrom.Y, view.pickTo.Y),
		Width:  float32(math.Abs(float64(view.pickFrom.X - view.pickTo.X))),
		Height: float32(math.Abs(float64(view.pickFrom.Y - view.pickTo.Y))),
	}
	selection.X = min(max(selection.X, left), right)
	selection.Y = min(max(selection.Y, top), bottom)
	selection.Width = min(selection.Width, right-selection.X)
	selection.Height = min(selection.Height, bottom-selection.Y)
	dim := withAlpha(pal.shell, 0.55)
	canvas.Fill(gfx.Rect{X: left, Y: top, Width: right - left, Height: selection.Y - top}, dim)
	canvas.Fill(gfx.Rect{X: left, Y: selection.Y + selection.Height, Width: right - left, Height: bottom - (selection.Y + selection.Height)}, dim)
	canvas.Fill(gfx.Rect{X: left, Y: selection.Y, Width: selection.X - left, Height: selection.Height}, dim)
	canvas.Fill(gfx.Rect{X: selection.X + selection.Width, Y: selection.Y, Width: right - (selection.X + selection.Width), Height: selection.Height}, dim)
	if selection.Width > 0 && selection.Height > 0 {
		canvas.RoundedOutline(selection, 0, 2, pal.accent)
	}
}
