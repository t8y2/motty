package workbench

import (
	"sync"
	"time"

	"github.com/vivaui/viva/base"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

var (
	dialogPaintInstallOnce sync.Once
	dialogPaintStack       = struct {
		sync.Mutex
		states []*State
	}{}
)

func init() { installDialogTransparency() }

// installDialogTransparency wraps base.PaintDialog so every ui.Dialog in the
// workbench shares one translucent surface recipe when interface transparency
// is active. Dialog layout, body/footer declarations, focus groups and
// Dismissed() handling stay Viva's original ones.
func installDialogTransparency() {
	dialogPaintInstallOnce.Do(func() {
		// Ensure Viva's lazy sync.Once painter installation has already run so
		// the first ui.Dialog declaration cannot overwrite our hook.
		ui.InstallPainters()
		original := base.PaintDialog
		base.PaintDialog = func(f *base.Frame, n *base.Node) {
			state := currentDialogPaintState()
			fraction := float32(1)
			if state != nil {
				fraction = state.interfaceOpacityFraction()
			}
			if state == nil || fraction >= 1 {
				original(f, n)
				return
			}
			state.paintInterfaceDialog(f, n, fraction)
		}
		installMenuSurfaceTransparency()
	})
}

// pushDialogPaintState scopes dialog painting to the window currently being
// painted so dialogs inside it read that window's composition state without
// retaining closed windows or their canvases globally. Pages painted outside
// State.Paint find an empty stack and keep Viva's original PaintDialog.
func pushDialogPaintState(state *State) func() {
	dialogPaintStack.Lock()
	dialogPaintStack.states = append(dialogPaintStack.states, state)
	dialogPaintStack.Unlock()
	return func() {
		dialogPaintStack.Lock()
		dialogPaintStack.states = dialogPaintStack.states[:len(dialogPaintStack.states)-1]
		dialogPaintStack.Unlock()
	}
}

func currentDialogPaintState() *State {
	dialogPaintStack.Lock()
	defer dialogPaintStack.Unlock()
	if len(dialogPaintStack.states) == 0 {
		return nil
	}
	return dialogPaintStack.states[len(dialogPaintStack.states)-1]
}

var dialogCloseIcon = gfx.Icon{
	ViewBox: 24, Stroke: 2, Cap: gfx.CapRound, Join: gfx.JoinRound,
	Commands: []gfx.PathCommand{
		gfx.MoveTo(18, 6), gfx.LineTo(6, 18), gfx.MoveTo(6, 6), gfx.LineTo(18, 18),
	},
}

// paintInterfaceDialog paints a ui.Dialog over the already-painted window
// content below it. It never cuts holes in that content and paints no scrim
// under the card: what shows through the card is the layer below the dialog,
// tinted once by the unscaled popover surface at alpha fraction. Native window
// blur on the window applies interface background blur as configured.
func (state *State) paintInterfaceDialog(f *base.Frame, n *base.Node, fraction float32) {
	decl := &base.WidgetsOf(f).GetDialogs()[n.Aux]
	spec := decl.GetSpec()
	layer := decl.GetLayer()
	canvas := f.Surface
	theme := f.Palette
	metrics := theme.Metrics
	viewport := n.Rect
	disabled := n.Flags&base.FlagDisabled != 0

	layout := components.BeginDialog(canvas, theme, viewport, components.DialogOptions{
		Layer: layer, Scope: spec.Scope, DismissID: spec.DismissID, CloseID: spec.CloseID,
		InitialFocusID: spec.InitialFocusID, ContentSize: gfx.Size{Width: f.Nodes[n.First].Rect.Width, Height: f.Nodes[n.First].Rect.Height},
		Header: spec.Header,
	}).Layout(spec.Description)
	content := layout.Content
	radiusSurface := metrics.RadiusSurface

	center := func(r gfx.Rect) gfx.Point { return gfx.Point{X: r.X + r.Width/2, Y: r.Y + r.Height/2} }
	scrimMotion := gfx.Presence{}
	if theme.Transition.Duration > 0 {
		scrimMotion = gfx.Presence{Motion: gfx.Motion{Duration: 100 * time.Millisecond, Easing: gfx.EaseCSS}, Fade: true}
	}
	key := spec.DismissID
	if key.IsZero() {
		key = spec.CloseID
	}
	if key.IsZero() {
		key = spec.Scope
	}

	canvas.PushLayer(layer)
	if !spec.Scope.IsZero() {
		canvas.PushFocusScope(spec.Scope)
	}

	// Backdrop presence group (slot 0 = Viva's overlayBackdropPart), closed before
	// the surface group so scrim and card fade with Viva's own motion timing.
	canvas.BeginPresence(key, 0, scrimMotion, center(viewport))
	// Scrim outside the card only: under the card the window layer stays clean.
	scrim := gfx.Color{Alpha: 0.50}
	if theme.Background.Red >= 0.5 {
		scrim.Alpha = 0.40
	}
	x1, y1 := content.X, content.Y
	x2, y2 := content.X+content.Width, content.Y+content.Height
	for _, r := range []gfx.Rect{
		{X: viewport.X, Y: viewport.Y, Width: viewport.Width, Height: max(y1-viewport.Y, 0)},
		{X: viewport.X, Y: y2, Width: viewport.Width, Height: max(viewport.Y+viewport.Height-y2, 0)},
		{X: viewport.X, Y: y1, Width: max(x1-viewport.X, 0), Height: max(y2-y1, 0)},
		{X: x2, Y: y1, Width: max(viewport.X+viewport.Width-x2, 0), Height: max(y2-y1, 0)},
	} {
		if r.Width > 0 && r.Height > 0 {
			canvas.Fill(r, scrim)
		}
	}
	// Fill the four corner pockets between the card's bounding box and its
	// rounded corners with the same scrim so un-scrimmed wedges do not stick out.
	if rad := min(radiusSurface, content.Width/2, content.Height/2); rad > 0 {
		viewBox := gfx.Rect{Width: viewport.Width, Height: viewport.Height}
		corners := [4][4]float32{
			{content.X, content.Y, 1, 1},
			{content.X + content.Width, content.Y, -1, 1},
			{content.X, content.Y + content.Height, 1, -1},
			{content.X + content.Width, content.Y + content.Height, -1, -1},
		}
		var builder gfx.PathBuilder
		for _, c := range corners {
			builder.Reset()
			shellCornerPocket(&builder, rad, c[0], c[1], c[2], c[3])
			path := builder.Path(viewport.Width, viewport.Height)
			canvas.DrawPath(path, viewBox, gfx.PathStyle{Fill: scrim, FillRule: gfx.PathFillNonZero})
		}
	}
	canvas.EndPresence()
	if !spec.DismissID.IsZero() {
		canvas.HitWithOptions(spec.DismissID, viewport, "Dismiss dialog", gfx.HitOptions{
			Role: gfx.RoleButton, Disabled: disabled, SkipFocus: true, Backdrop: true,
		})
	}

	// Surface presence group (slot 1 = Viva's overlaySurfacePart) stays open across
	// children and closes before focus/Escape setup, matching dialog.End.
	canvas.BeginPresence(key, 1, scrimMotion, center(content))
	// theme.Popover is the unscaled popover color; scale its alpha once by the
	// interface opacity fraction and draw the outline without a backing rect.
	fill := theme.Popover
	if state.appearanceMode == appearanceCustom {
		fill = state.applicationTheme.palette().surface
	}
	fill.Alpha *= fraction
	if fill.Alpha > 0 {
		canvas.Rounded(content, radiusSurface, fill)
	}
	if theme.Border.Alpha > 0 {
		canvas.RoundedOutline(content, radiusSurface, 1, theme.Border)
	}
	canvas.Block(content)

	header := spec.Header.Resolve(metrics)
	canvas.Label(spec.Title, gfx.Rect{X: layout.Header.X, Y: layout.Header.Y, Width: layout.Header.Width, Height: header.TitleHeight}, gfx.TextStyle{
		Size: header.TitleSize, Weight: gfx.WeightMedium, Color: theme.PopoverForeground,
	})
	if spec.Description != "" {
		lines := canvas.WrapLines(nil, spec.Description, metrics.FontSizeM, gfx.WeightRegular, layout.Header.Width, 8)
		lineHeight := metrics.FontSizeM + 7
		style := gfx.TextStyle{Size: metrics.FontSizeM, Weight: gfx.WeightRegular, Color: theme.MutedForeground}
		for index, line := range lines {
			row := gfx.Rect{X: layout.Header.X, Y: layout.Header.Y + header.TitleHeight + header.TitleGap + float32(index)*lineHeight, Width: layout.Header.Width, Height: lineHeight}
			canvas.Label(line, row, style)
		}
	}

	if !spec.NoClose {
		bounds := layout.Close
		foreground := theme.MutedForeground
		if !disabled && (canvas.Hovered() == spec.CloseID || canvas.Focused() == spec.CloseID) {
			closeSide := max(float32(20), metrics.ControlHeight*0.75)
			closeSide = min(closeSide, min(bounds.Width, bounds.Height))
			fillBounds := gfx.Rect{X: bounds.X + (bounds.Width-closeSide)/2, Y: bounds.Y + (bounds.Height-closeSide)/2, Width: closeSide, Height: closeSide}
			canvas.Rounded(fillBounds, metrics.RadiusItem(), theme.Accent)
			foreground = theme.AccentForeground
		}
		if disabled {
			foreground.Alpha *= 0.50
		}
		canvas.DrawIcon(dialogCloseIcon, gfx.Rect{X: bounds.X + (bounds.Width-16)/2, Y: bounds.Y + (bounds.Height-16)/2, Width: 16, Height: 16}, foreground)
		if !spec.CloseID.IsZero() {
			canvas.HitWithOptions(spec.CloseID, bounds, "Close dialog", gfx.HitOptions{
				Role: gfx.RoleButton, Disabled: disabled,
			})
		}
	}

	savedLayer := base.WidgetsOf(f).GetLayer()
	base.WidgetsOf(f).SetLayer(layer)
	for c := n.First; c >= 0; c = f.Nodes[c].Next {
		f.PaintChild(c)
	}
	base.WidgetsOf(f).SetLayer(savedLayer)
	canvas.EndPresence()

	if !spec.Scope.IsZero() {
		canvas.TrapFocus(spec.Scope)
		if !disabled && !spec.InitialFocusID.IsZero() {
			canvas.SetInitialFocusWithVisibility(spec.InitialFocusID, dialogInitialFocusVisible(canvas, spec.InitialFocusID))
		}
	}
	escapeTarget := spec.DismissID
	if escapeTarget.IsZero() {
		escapeTarget = spec.CloseID
	}
	if disabled {
		escapeTarget = gfx.ID{}
	}
	canvas.SetEscapeTarget(escapeTarget)
	if !spec.Scope.IsZero() {
		canvas.PopFocusScope()
	}
	canvas.PopLayer()
}

func dialogInitialFocusVisible(canvas *gfx.Canvas, id gfx.ID) bool {
	hits := canvas.Hits()
	for i := len(hits) - 1; i >= 0; i-- {
		hit := &hits[i]
		if hit.ID == id && hit.Scope == canvas.FocusScope() && hit.Focusable && !hit.IsLabel {
			return hit.Role == gfx.RoleButton && !hit.Disabled
		}
	}
	return false
}
