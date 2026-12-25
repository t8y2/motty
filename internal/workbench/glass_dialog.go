package workbench

import (
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// paintGroundOutsideGlass fills outer with color, leaving the glass modal's
// cutout unpainted so the modal card's own ground is the only surface there.
// It uses disjoint rectangles around the cutout rather than a single EvenOdd
// path: the path triangulator's containment tree misclassifies a cutout contour
// that crosses outer's edge and fills the hole instead.
func paintGroundOutsideGlass(canvas *gfx.Canvas, outer gfx.Rect, outerRad float32, color gfx.Color, cutout gfx.Rect, cutoutRad float32) {
	if canvas == nil || color.Alpha <= 0 || outer.Width <= 0 || outer.Height <= 0 {
		return
	}
	overlapX0 := max(outer.X, cutout.X)
	overlapY0 := max(outer.Y, cutout.Y)
	overlapX1 := min(outer.X+outer.Width, cutout.X+cutout.Width)
	overlapY1 := min(outer.Y+outer.Height, cutout.Y+cutout.Height)
	if cutout.Width <= 0 || cutout.Height <= 0 || overlapX1 <= overlapX0 || overlapY1 <= overlapY0 {
		if outerRad > 0 {
			canvas.Rounded(outer, outerRad, color)
		} else {
			canvas.Fill(outer, color)
		}
		return
	}
	for _, r := range subtractShellRect([]gfx.Rect{outer}, cutout) {
		canvas.Fill(r, color)
	}
}

// glassGroundBox declares a ground container whose fill avoids the glass modal
// cutout while one is active, and keeps its plain background otherwise.
func (state *State) glassGroundBox(box ui.Box, color gfx.Color, radius float32) ui.Box {
	if !state.glassCutoutOn {
		return box.Background(color)
	}
	return box.Background(gfx.Color{}).Draw(func(d *ui.DrawContext) {
		paintGroundOutsideGlass(d.Canvas, d.Rect, radius, color, state.glassCutout, state.glassCutoutRad)
	})
}

// glassModalGroundCutout returns the card rectangle and corner radius of the
// glass modal currently open, so lower grounds leave that area unpainted.
func (state *State) glassModalGroundCutout(canvas *gfx.Canvas, size gfx.Size) (gfx.Rect, float32, bool) {
	switch state.modal {
	case modalCommandPalette:
		layout := state.commandPaletteDialogLayout(canvas, gfx.Rect{Width: size.Width, Height: size.Height})
		return layout.Content, state.Theme().Metrics.RadiusSurface, layout.Content.Width > 0 && layout.Content.Height > 0
	case modalLocalProxy:
		_, _, _, _, layout := state.localProxyDialogSpec(canvas, gfx.Rect{Width: size.Width, Height: size.Height})
		return layout.Content, state.Theme().Metrics.RadiusSurface, layout.Content.Width > 0 && layout.Content.Height > 0
	}
	return gfx.Rect{}, 0, false
}

type glassDialogOptions struct {
	title       string
	description string
	titleWidth  float32
	layout      components.DialogLayout
	dismissID   gfx.ID
	closeID     gfx.ID
	escapeID    gfx.ID
	// initialFocus, when non-zero, becomes the scope's initial focus target each
	// frame, matching components.Dialog's InitialFocusID behavior.
	initialFocus gfx.ID
	// under runs inside the card's Draw hook after its focus scope is pushed.
	under   func(*ui.DrawContext)
	body    func()
	footer  func()
	onClose func(id gfx.ID)
}

func glassInitialFocusVisible(canvas *gfx.Canvas, id gfx.ID) bool {
	hits := canvas.Hits()
	for i := len(hits) - 1; i >= 0; i-- {
		hit := &hits[i]
		if hit.ID == id && hit.Scope == canvas.FocusScope() && hit.Focusable && !hit.IsLabel {
			return hit.Role == gfx.RoleButton && !hit.Disabled
		}
	}
	return false
}

// declareGlassDialog declares a modal dialog on the overlay band with a single
// translucent popover ground (theme.Popover, already scaled by interface
// opacity) and a scrim that covers only the area outside the card. Combined with
// glassCutoutOn leaving lower grounds unpainted under the card, the card's own
// ground alpha matches the interface opacity fraction exactly.
func (state *State) declareGlassDialog(opts glassDialogOptions) {
	theme := state.Theme()
	metrics := theme.Metrics
	cardRect := opts.layout.Content
	padding := metrics.PadSurface + metrics.GapItem
	pageBounds := ui.PageBounds()
	ui.PopupLayer(dialogLayer)
	scrim := gfx.Color{Alpha: 0.5}
	if theme.Background.Red >= 0.5 {
		scrim.Alpha = 0.4
	}
	overlay := ui.Overlay(ui.OverlaySpec{Band: ui.Band(dialogLayer), Bounds: pageBounds})
	overlay.Children(func() {
		hitScrim := func(r gfx.Rect) {
			if r.Width <= 0 || r.Height <= 0 {
				return
			}
			ui.Column().Absolute().Left(r.X).Top(r.Y).Width(r.Width).Height(r.Height).
				Background(scrim).HitWith(opts.dismissID, "Dismiss dialog", gfx.HitOptions{
				Role: gfx.RoleButton, Disabled: false, SkipFocus: true, Backdrop: true,
			})
		}
		x1, y1 := cardRect.X, cardRect.Y
		x2, y2 := cardRect.X+cardRect.Width, cardRect.Y+cardRect.Height
		hitScrim(gfx.Rect{X: 0, Y: 0, Width: pageBounds.Width, Height: max(y1, 0)})
		hitScrim(gfx.Rect{X: 0, Y: y2, Width: pageBounds.Width, Height: max(pageBounds.Height-y2, 0)})
		hitScrim(gfx.Rect{X: 0, Y: y1, Width: max(x1, 0), Height: max(y2-y1, 0)})
		hitScrim(gfx.Rect{X: x2, Y: y1, Width: max(pageBounds.Width-x2, 0), Height: max(y2-y1, 0)})

		card := ui.Column().Absolute().Left(cardRect.X).Top(cardRect.Y).Width(cardRect.Width).Height(cardRect.Height).
			Pad(padding).Radius(metrics.RadiusSurface).Background(theme.Popover).Border(1, theme.Border).Shadow(gfx.ShadowMD)
		card.Draw(func(d *ui.DrawContext) {
			d.Canvas.Block(d.Rect)
			d.Canvas.PushFocusScope(dialogScope)
			if opts.under != nil {
				opts.under(d)
			}
		}).DrawOver(func(d *ui.DrawContext) {
			d.Canvas.TrapFocus(dialogScope)
			if !opts.initialFocus.IsZero() {
				d.Canvas.SetInitialFocusWithVisibility(opts.initialFocus, glassInitialFocusVisible(d.Canvas, opts.initialFocus))
			}
			if !opts.escapeID.IsZero() {
				d.Canvas.SetEscapeTarget(opts.escapeID)
			}
			d.Canvas.PopFocusScope()
		})
		card.Children(func() {
			titleHeight := metrics.FontSizeM + 3
			header := ui.Column().Height(opts.layout.Header.Height).Shrink(0)
			header.Children(func() {
				titleText := ui.Text(opts.title).FontSize(metrics.FontSizeM + 2).Weight(gfx.WeightMedium).
					Color(theme.PopoverForeground).LineHeight(titleHeight).Height(titleHeight).Ellipsis()
				if opts.titleWidth > 0 {
					titleText = titleText.Width(opts.titleWidth)
				}
				if opts.description != "" {
					ui.Spacer().Height(metrics.GapItem)
					ui.Wrap(opts.description).FontSize(metrics.FontSizeM).Color(theme.MutedForeground).
						LineHeight(metrics.FontSizeM + 7).FillWidth()
				}
			})
			above := opts.layout.Body.Y - (opts.layout.Header.Y + opts.layout.Header.Height)
			below := opts.layout.Footer.Y - (opts.layout.Body.Y + opts.layout.Body.Height)
			ui.Column().Grow(1).Shrink(1).MarginTop(above).MarginBottom(below).Children(opts.body)
			if opts.footer != nil {
				ui.Row().Height(opts.layout.Footer.Height).Shrink(0).Items(ui.Center).Justify(ui.End).Gap(metrics.GapItem).Children(opts.footer)
			}
			cardLeft, cardTop := cardRect.X+padding, cardRect.Y+padding
			closeBox := ui.Row().Absolute().
				Left(opts.layout.Close.X-cardLeft).Top(opts.layout.Close.Y-cardTop).
				Width(opts.layout.Close.Width).Height(opts.layout.Close.Height).
				Radius(radius.item).Items(ui.Center).Justify(ui.Center).
				Background(gfx.Color{}).
				HitWith(opts.closeID, "Close dialog", gfx.HitOptions{Role: gfx.RoleButton})
			closeBox.Children(func() {
				ui.Icon(lucideIcons[iconClose]).Size(16, 16).Color(theme.MutedForeground)
			})
		})
	})
	if opts.onClose != nil {
		if ui.Canvas().Clicked(opts.dismissID) {
			opts.onClose(opts.dismissID)
		} else if ui.Canvas().Clicked(opts.closeID) {
			opts.onClose(opts.closeID)
		}
	}
}
