package workbench

import (
	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/workbench/icons"
)

// The window bar every standalone content window declares for itself. The
// platform keeps the strip's two ends for its window buttons (the canvas's TitlebarInsets:
// macOS's traffic lights at the leading end, Viva's controls at the trailing
// end on Windows and Linux), so the text starts after the leading end and stops
// before the trailing one.
const (
	titlebarTextPad = float32(16) // room between the strip's text and the window edge
	titlebarGap     = float32(14) // room between the window's name and its context
)

// declareWindowTitlebar declares a custom-titlebar window's strip: the window's
// name at the leading end, the muted context it names after it, and the rest of
// the strip as the place the window is dragged from. Every standalone content
// window uses it, so all of them are titled, moved and kept clear of the
// platform's window buttons alike.
func declareWindowTitlebar(pal *palette, title, subtitle string) {
	leading, trailing := ui.TitlebarInsets()
	fontSize := ui.PageTheme().Metrics.FontSizeS
	ui.Row().Height(standaloneTitlebarHeight-1).Shrink(0).Background(pal.shell).
		PadSides(0, trailing+titlebarTextPad, 0, leading+titlebarTextPad).
		Items(ui.Center).MovesWindow().Children(func() {
		ui.Text(title).FontSize(fontSize).Weight(gfx.WeightMedium).Color(pal.text).
			Ellipsis().Shrink(1)
		if subtitle != "" {
			ui.Text(subtitle).FontSize(fontSize).Color(pal.muted).
				MarginLeft(titlebarGap).Ellipsis().Grow(1)
		}
	})
	ui.Divider().Height(1).FillWidth().Background(pal.line)
}

// detachedTitlebarSpec configures a standalone module window's custom titlebar:
// a draggable module chip on the left (for ghost-dragging back into the main
// window), a native move region in the middle, and one-click dock-back and
// pin-on-top buttons before the platform window controls on the right.
type detachedTitlebarSpec struct {
	icon         gfx.Icon
	title        string
	subtitle     string
	chipID       gfx.ID
	chipHint     string
	extraActions func()
	pinID        gfx.ID
	pinHint      string
	unpinHint    string
	pinned       bool
	onPin        func()
	dockID       gfx.ID
	dockHint     string
	dockDisabled bool
	onDock       func()
}

// standaloneBodyBounds is the area below a detached window's titlebar row and its
// 1px divider: body ground fills stop here so titlebar ground never stacks.
func standaloneBodyBounds(size gfx.Size) gfx.Rect {
	return gfx.Rect{
		X:      0,
		Y:      standaloneTitlebarHeight,
		Width:  size.Width,
		Height: max(size.Height-standaloneTitlebarHeight, 0),
	}
}

func declareDetachedTitlebar(pal *palette, spec detachedTitlebarSpec) {
	leading, trailing := ui.TitlebarInsets()
	fontSize := ui.PageTheme().Metrics.FontSizeS
	hoveredChip := !spec.chipID.IsZero() && ui.Canvas().Hovered() == spec.chipID
	chipBg := gfx.Color{}
	if hoveredChip {
		chipBg = pal.tabHover
	}
	ui.Row().Height(standaloneTitlebarHeight-1).Shrink(0).Background(pal.shell).
		PadSides(0, trailing+8, 0, leading+10).
		Gap(8).Items(ui.Center).Children(func() {
		chip := ui.Row().Height(24).Shrink(0).PadSides(0, 8, 0, 6).Gap(6).
			Items(ui.Center).Radius(radius.item).Background(chipBg)
		if !spec.chipID.IsZero() {
			chip.HitWith(spec.chipID, spec.title, gfx.HitOptions{
				Role:      gfx.RoleButton,
				SkipFocus: true,
				Hint:      spec.chipHint,
			})
		}
		chip.Children(func() {
			if len(spec.icon.Commands) > 0 || len(spec.icon.Layers) > 0 {
				ui.Icon(spec.icon).Size(13, 13).Color(pal.accent).Shrink(0)
			}
			ui.Text(spec.title).FontSize(fontSize).Weight(gfx.WeightMedium).Color(pal.text).
				Ellipsis().Shrink(1)
		})
		ui.Row().Grow(1).Shrink(1).MinWidth(0).FillHeight().Items(ui.Center).MovesWindow().Children(func() {
			if spec.subtitle != "" {
				ui.Text(spec.subtitle).FontSize(fontSize).Color(pal.muted).
					MarginLeft(4).Ellipsis().Grow(1).MinWidth(0)
			}
		})
		if spec.extraActions != nil {
			ui.Row().Shrink(0).Gap(4).Items(ui.Center).Children(spec.extraActions)
		}
		// The pin shares the dock button's Clicked() pattern: the click routes
		// here once, while w.click() keeps panel hit IDs away from the panels.
		if !spec.pinID.IsZero() {
			icon, hint := icons.Pin, spec.pinHint
			if spec.pinned {
				icon, hint = icons.PinOff, spec.unpinHint
			}
			btn := ui.Button(hint).Icon(icon).IconOnly().Ghost().
				Size(24, 24).Shrink(0).Hit(spec.pinID, hint).
				Tooltip(hint)
			if btn.Clicked() && spec.onPin != nil {
				onPin := spec.onPin
				ui.After(onPin)
			}
		}
		if !spec.dockID.IsZero() {
			btn := ui.Button(spec.dockHint).Icon(icons.PanelsTopLeft).IconOnly().Ghost().
				Size(24, 24).Shrink(0).Hit(spec.dockID, spec.dockHint).
				Tooltip(spec.dockHint).Disabled(spec.dockDisabled)
			if btn.Clicked() && spec.onDock != nil {
				onDock := spec.onDock
				ui.After(onDock)
			}
		}
	})
	ui.Divider().Height(1).FillWidth().Background(pal.line)
}

// windowClearColor is the color a custom-titlebar window is cleared with: the
// surface its page fills, so the edges and rounded corners the system exposes
// before a repaint match the content instead of the framework's default.
func windowClearColor(color gfx.Color) app.Color {
	return app.Color{Red: float64(color.Red), Green: float64(color.Green), Blue: float64(color.Blue), Alpha: 1}
}

// windowTitlebarInsets is how much of the main window's bar the window buttons
// cover, at its leading and trailing ends, as of the last paint.
func (state *State) windowTitlebarInsets() (leading, trailing float32) {
	return state.titlebarLeading, state.titlebarTrailing
}
