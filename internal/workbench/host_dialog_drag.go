package workbench

import (
	"time"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// hitHostDialogDrag is the non-focusable title bar region that drags the
// New/Edit/Copy Host dialog within the window.
var hitHostDialogDrag = tree.ID(dialogHits, "host-dialog-drag")

// hostDialogEdgeMargin matches Viva's dialog margin so a dragged dialog always
// stays reachable inside the viewport.
const hostDialogEdgeMargin = float32(16)

// hostDialogDrag tracks the user's offset and active pointer drag for the
// New/Edit/Copy Host dialog. It resets when the editor resets on reopen.
type hostDialogDrag struct {
	offsetX, offsetY float32
	dragging         bool
	grabX, grabY     float32
	startX, startY   float32
	viewport         gfx.Rect
	size             gfx.Size
}

func (d *hostDialogDrag) reset() {
	*d = hostDialogDrag{}
}

// clampHostDialogOffset keeps the dialog rectangle within the viewport margins.
// When the viewport is smaller than the dialog plus margins on an axis, the
// offset falls back to zero (centered).
func clampHostDialogOffset(viewport gfx.Rect, size gfx.Size, offsetX, offsetY float32) (float32, float32) {
	baseX := viewport.X + (viewport.Width-size.Width)/2
	baseY := viewport.Y + (viewport.Height-size.Height)/2
	minX := viewport.X + hostDialogEdgeMargin - baseX
	maxX := viewport.X + viewport.Width - hostDialogEdgeMargin - size.Width - baseX
	minY := viewport.Y + hostDialogEdgeMargin - baseY
	maxY := viewport.Y + viewport.Height - hostDialogEdgeMargin - size.Height - baseY
	if minX > maxX {
		offsetX = 0
	} else {
		offsetX = max(minX, min(offsetX, maxX))
	}
	if minY > maxY {
		offsetY = 0
	} else {
		offsetY = max(minY, min(offsetY, maxY))
	}
	return offsetX, offsetY
}

// hostDialogRect returns the clamped bounds for the host dialog surface.
func (d *hostDialogDrag) rect(viewport gfx.Rect, size gfx.Size) gfx.Rect {
	ox, oy := clampHostDialogOffset(viewport, size, d.offsetX, d.offsetY)
	return gfx.Rect{
		X:      viewport.X + (viewport.Width-size.Width)/2 + ox,
		Y:      viewport.Y + (viewport.Height-size.Height)/2 + oy,
		Width:  size.Width,
		Height: size.Height,
	}
}

// hostDialogDragPointer handles pointer drags started on the host dialog's
// title bar, leaving the dialog body, controls, and close button untouched.
func (state *State) hostDialogDragPointer(event gfx.PointerEvent) (gfx.EventResult, bool) {
	drag := &state.editor.drag
	if state.modal != modalNewHost {
		drag.dragging = false
		return gfx.EventResult{}, false
	}
	if event.Target != hitHostDialogDrag && !drag.dragging {
		return gfx.EventResult{}, false
	}
	switch event.Kind {
	case gfx.PointerDown:
		if event.Button != gfx.PointerButtonPrimary && event.Button != gfx.PointerButtonNone {
			return gfx.EventResult{}, false
		}
		drag.dragging = true
		drag.grabX, drag.grabY = event.X, event.Y
		drag.startX, drag.startY = drag.offsetX, drag.offsetY
		return gfx.EventResult{Handled: true, Repaint: true}, true
	case gfx.PointerMove, gfx.PointerUp:
		if !drag.dragging || (event.Kind == gfx.PointerMove && !event.Captured) {
			return gfx.EventResult{}, false
		}
		nx := drag.startX + (event.X - drag.grabX)
		ny := drag.startY + (event.Y - drag.grabY)
		drag.offsetX, drag.offsetY = clampHostDialogOffset(drag.viewport, drag.size, nx, ny)
		if event.Kind == gfx.PointerUp {
			drag.dragging = false
		}
		return gfx.EventResult{Handled: true, Repaint: true}, true
	case gfx.PointerExit:
		if !drag.dragging {
			return gfx.EventResult{}, false
		}
		drag.dragging = false
		return gfx.EventResult{Handled: true, Repaint: true}, true
	default:
		return gfx.EventResult{}, false
	}
}

// declareDraggableHostDialog renders the host dialog inside a full-viewport
// overlay so the surface can be moved from its title bar while preserving the
// same visual chrome, layer, focus trap, initial focus, and Escape target as
// ui.Dialog.
func (state *State) declareDraggableHostDialog(title string, width, height float32, initialFocusID gfx.ID, body, footer func()) {
	viewport := dialogViewport()
	theme := *ui.PageTheme()
	metrics := theme.Metrics
	if width <= 0 {
		width = 448
	}
	width = max(min(width, viewport.Width-2*hostDialogEdgeMargin), 0)
	height = max(min(height, viewport.Height-2*hostDialogEdgeMargin), 0)
	size := gfx.Size{Width: width, Height: height}

	drag := &state.editor.drag
	drag.viewport = viewport
	drag.size = size
	drag.offsetX, drag.offsetY = clampHostDialogOffset(viewport, size, drag.offsetX, drag.offsetY)

	baseLayout := components.BeginDialog(ui.Canvas(), theme, viewport, components.DialogOptions{
		ContentSize: size,
	}).Layout("")
	padding := baseLayout.Header.X - baseLayout.Content.X
	headerHeight := baseLayout.Header.Height
	footerHeight := baseLayout.Footer.Height
	above := baseLayout.Body.Y - (baseLayout.Header.Y + baseLayout.Header.Height)
	below := baseLayout.Footer.Y - (baseLayout.Body.Y + baseLayout.Body.Height)
	gap := metrics.GapItem

	content := drag.rect(viewport, size)
	closeSize := metrics.ControlHeight
	closeRect := gfx.Rect{
		X:      content.X + content.Width - metrics.PadSurface - closeSize,
		Y:      content.Y + metrics.PadSurface,
		Width:  closeSize,
		Height: closeSize,
	}
	titleRect := gfx.Rect{
		X:      content.X + padding,
		Y:      content.Y + padding,
		Width:  max(closeRect.X-(content.X+padding)-gap, 0),
		Height: headerHeight,
	}
	// Cover the full top band up to the close button so dragging feels forgiving.
	dragRect := gfx.Rect{
		X:      content.X,
		Y:      content.Y,
		Width:  max(closeRect.X-content.X, 0),
		Height: padding + headerHeight,
	}

	// Keep popups opened by selects and menus inside this dialog above the dialog layer.
	ui.PopupLayer(dialogLayer + 2)
	root := ui.Overlay(ui.OverlaySpec{Bounds: viewport})
	root.Draw(func(d *ui.DrawContext) {
		canvas := d.Canvas
		canvas.PushLayer(dialogLayer)
		canvas.PushFocusScope(dialogScope)

		var presence gfx.Presence
		if theme.Transition.Duration > 0 {
			presence = gfx.Presence{Motion: gfx.Motion{Duration: 100 * time.Millisecond, Easing: gfx.EaseCSS}, Fade: true}
		}
		backdrop := gfx.Color{Alpha: 0.40}
		if theme.Background.Red < 0.5 {
			backdrop = gfx.Color{Alpha: 0.50}
		}
		scrimPivot := gfx.Point{X: viewport.X + viewport.Width/2, Y: viewport.Y + viewport.Height/2}
		canvas.BeginPresence(hitDialogClose, 0, presence, scrimPivot)
		canvas.Fill(viewport, backdrop)
		canvas.EndPresence()
		canvas.Block(viewport)

		pivot := gfx.Point{X: content.X + content.Width/2, Y: content.Y + content.Height/2}
		canvas.BeginPresence(hitDialogClose, 1, presence, pivot)

		look := components.DialogRecipe(theme)
		canvas.RoundedBorder(content, look.Radius, 1, look.Border, look.Fill)
		canvas.Block(content)

		cursor := gfx.PointerCursorGrab
		if drag.dragging {
			cursor = gfx.PointerCursorGrabbing
		}
		canvas.HitWithOptions(hitHostDialogDrag, dragRect, title, gfx.HitOptions{
			SkipFocus: true,
			Cursor:    cursor,
		})
		canvas.Label(title, titleRect, gfx.TextStyle{
			Size:   metrics.FontSizeM + 2,
			Weight: gfx.WeightMedium,
			Color:  theme.PopoverForeground,
		})

		fg := theme.MutedForeground
		if canvas.Hovered() == hitDialogClose || canvas.Focused() == hitDialogClose {
			side := min(max(float32(20), metrics.ControlHeight*0.75), min(closeRect.Width, closeRect.Height))
			fillRect := gfx.Rect{
				X:      closeRect.X + (closeRect.Width-side)/2,
				Y:      closeRect.Y + (closeRect.Height-side)/2,
				Width:  side,
				Height: side,
			}
			canvas.Rounded(fillRect, metrics.RadiusItem(), theme.Accent)
			fg = theme.AccentForeground
		}
		iconBounds := gfx.Rect{
			X:      closeRect.X + (closeRect.Width-16)/2,
			Y:      closeRect.Y + (closeRect.Height-16)/2,
			Width:  16,
			Height: 16,
		}
		canvas.DrawIcon(lucideIcons[iconClose], iconBounds, fg)
		canvas.HitWithOptions(hitDialogClose, closeRect, "Close dialog", gfx.HitOptions{
			Role: gfx.RoleButton,
		})
	})
	root.DrawOver(func(d *ui.DrawContext) {
		canvas := d.Canvas
		canvas.EndPresence()
		canvas.TrapFocus(dialogScope)
		if !initialFocusID.IsZero() {
			visible := false
			hits := canvas.Hits()
			for i := len(hits) - 1; i >= 0; i-- {
				hit := &hits[i]
				if hit.ID == initialFocusID && hit.Scope == canvas.FocusScope() && hit.Focusable && !hit.IsLabel {
					visible = hit.Role == gfx.RoleButton && !hit.Disabled
					break
				}
			}
			canvas.SetInitialFocusWithVisibility(initialFocusID, visible)
		}
		canvas.SetEscapeTarget(hitDialogClose)
		canvas.PopFocusScope()
		canvas.PopLayer()
	})
	root.Children(func() {
		ui.Column().Absolute().Left(content.X).Top(content.Y).Width(content.Width).Height(content.Height).Pad(padding).Children(func() {
			ui.Slot().Height(headerHeight)
			ui.Column().Grow(1).Shrink(1).MarginTop(above).MarginBottom(below).Children(body)
			ui.Row().Height(footerHeight).Gap(gap).Justify(ui.End).Items(ui.Center).Children(footer)
		})
	})
}
