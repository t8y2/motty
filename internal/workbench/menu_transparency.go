package workbench

import (
	"math"

	"github.com/vivaui/viva/base"
	"github.com/vivaui/viva/gfx"
)

// installMenuSurfaceTransparency wraps Viva's menu, select and combobox list
// painters so their floating panels use one translucent popover fill at the
// interface opacity fraction over the window content already painted below
// them, without RoundedBorder's border-color backing rectangle. At fraction 1
// (or outside State.Paint, or on locked/unsupported windows) they are untouched.
func installMenuSurfaceTransparency() {
	originalMenu := base.PaintMenu
	base.PaintMenu = func(m *base.MenuItems, surface *gfx.Canvas, palette *base.Theme, bounds base.Rect, layer uint16) {
		before := len(surface.Rectangles())
		originalMenu(m, surface, palette, bounds, layer)
		scaleMenuSurfacePair(surface, palette, before)
	}

	originalSelect := base.PaintSelect
	base.PaintSelect = func(f *base.Frame, n *base.Node) {
		before := len(f.Surface.Rectangles())
		originalSelect(f, n)
		scaleMenuSurfacePair(f.Surface, &f.Palette, before)
	}

	originalComboList := base.PaintComboList
	if originalComboList != nil {
		base.PaintComboList = func(s *base.ComboState, d *base.DrawContext) {
			before := len(d.Canvas.Rectangles())
			originalComboList(s, d)
			scaleMenuSurfacePair(d.Canvas, d.Theme, before)
		}
	}
}

func scaleMenuSurfacePair(canvas *gfx.Canvas, palette *gfx.Theme, before int) {
	if canvas == nil || palette == nil {
		return
	}
	state := currentDialogPaintState()
	if state == nil {
		return
	}
	fraction := state.interfaceOpacityFraction()
	if fraction >= 1 {
		return
	}
	rects := canvas.Rectangles()
	rad := palette.Metrics.RadiusPopup()
	for i := before; i+1 < len(rects); i++ {
		a, b := rects[i], rects[i+1]
		// paintPopupSurface -> RoundedBorder emits the full border-color backing
		// rectangle followed by the 1px-inset fill rectangle, both on menu's layer.
		if a.Layer != b.Layer || a.Radius < rad-0.01 || a.Radius > rad+0.01 {
			continue
		}
		if !samePopupRGB(a.Color, palette.Border) || !samePopupRGB(b.Color, palette.Popover) {
			continue
		}
		if b.Bounds.Width >= a.Bounds.Width || b.Bounds.Height >= a.Bounds.Height {
			continue
		}
		if b.Bounds.X < a.Bounds.X-0.5 || b.Bounds.Y < a.Bounds.Y-0.5 ||
			b.Bounds.X+b.Bounds.Width > a.Bounds.X+a.Bounds.Width+0.5 ||
			b.Bounds.Y+b.Bounds.Height > a.Bounds.Y+a.Bounds.Height+0.5 {
			continue
		}
		borderColor := a.Color
		fillColor := b.Color
		fillColor.Alpha *= fraction
		// Outer rectangle becomes the single full-bounds fill in place (keeping
		// its Order and Layer below all menu rows); inner rectangle is cleared.
		rects[i].Color = fillColor
		rects[i+1].Color = gfx.Color{}
		// Outline is appended after rows; keep it on the panel's own layer so it
		// is not buried beneath the panel rectangle. a.Bounds and borderColor are
		// read after original's EndPresence already applied this frame's presence
		// transform and fade to panel rects, so the outline lands on the same
		// entrance position and opacity.
		canvas.PushLayer(a.Layer)
		canvas.RoundedOutline(a.Bounds, a.Radius, 1, borderColor)
		canvas.PopLayer()
		return
	}
}

func samePopupRGB(a, b gfx.Color) bool {
	return math.Abs(float64(a.Red-b.Red)) < 0.005 &&
		math.Abs(float64(a.Green-b.Green)) < 0.005 &&
		math.Abs(float64(a.Blue-b.Blue)) < 0.005
}
