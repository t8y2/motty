package workbench

import (
	"strconv"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

func (state *State) paintApplicationTransparency(page *settingsPage) {
	if state.appearanceMode != appearanceCustom {
		return
	}
	slider := &state.applicationThemeUI.transparency
	label := state.messages.Themes.InterfaceBackgroundTransparency
	description := state.messages.Themes.InterfaceTransparencyDescription
	page.lineFor(gfx.ID{}, label, description, 182, func() {
		ui.Row().Grow(1).Gap(8).Items(ui.Center).Children(func() {
			wasDragging := slider.Dragging()
			control := ui.Slider(slider).Range(0, 100).Step(1).Label(label).Hit(hitApplicationTransparency, label).Grow(1).Shrink(1)
			slider.ID = hitApplicationTransparency
			changed := control.Changed()
			transparency := int(slider.Value)
			if transparency != state.applicationTransparency() {
				opacity := 100 - transparency
				state.applicationTheme.Opacity = &opacity
				if transparency == 0 {
					state.applicationTheme.Opacity = nil
				}
				state.refreshInterfaceTransparency()
				state.invalidateInterfaceWindows()
			}
			if !slider.Dragging() && (wasDragging || changed) {
				state.save()
			}
			ui.Text(strconv.Itoa(transparency) + "%").FontSize(metrics.FontSizeS).Color(state.pal.muted).Width(36).Shrink(0).TextEnd()
		})
	})
}

func (state *State) applicationTransparency() int {
	if state.appearanceMode != appearanceCustom {
		return 0
	}
	if opacity := state.applicationTheme.Opacity; opacity != nil {
		return 100 - min(max(*opacity, 0), 100)
	}
	return 0
}

func (state *State) refreshInterfaceTransparency() {
	if state.appearanceMode == appearanceCustom {
		state.pal = state.applicationTheme.palette()
	}
	state.applyInterfaceSurfaceOpacity()
}

// interfaceNativeTransparencyActive reports desktop composition behind the window.
func (state *State) interfaceNativeTransparencyActive() bool {
	return state.options.TerminalTransparency && state.windowComposited.Load() && !state.appLocked()
}

// effectiveInterfaceTransparency is the transparency surfaces may actually use:
// an in-canvas background picture is already behind them and needs no desktop
// composition, otherwise the host and window must really composite over desktop.
// The lock screen always forces opaque surfaces.
func (state *State) effectiveInterfaceTransparency() int {
	if state.appLocked() {
		return 0
	}
	if state.showsBackground() || state.interfaceNativeTransparencyActive() {
		return state.applicationTransparency()
	}
	return 0
}

func (state *State) interfaceOpacityFraction() float32 {
	return 1 - float32(state.effectiveInterfaceTransparency())/100
}

// interfaceCompositionWanted is the raw request for native window composition,
// which must stay active to bring a composited window up from opaque.
func (state *State) interfaceCompositionWanted() bool {
	return state.applicationTransparency() > 0 && !state.appLocked()
}

func (state *State) syncInterfaceTransparency() {
	if state.appliedInterfaceTransparency != state.effectiveInterfaceTransparency() {
		state.refreshInterfaceTransparency()
	}
}

func (state *State) applyInterfaceSurfaceOpacity() {
	state.appliedInterfaceTransparency = state.effectiveInterfaceTransparency()
	if fraction := state.interfaceOpacityFraction(); fraction < 1 {
		for _, color := range []*gfx.Color{
			&state.pal.shell, &state.pal.workspace, &state.pal.surface,
			&state.pal.surfaceSoft, &state.pal.surfaceHot, &state.pal.tab,
			&state.pal.tabHover, &state.pal.tabActive, &state.pal.tabCloseHot,
			&state.pal.line, &state.pal.windowStroke, &state.pal.accentSoft,
		} {
			color.Alpha *= fraction
		}
	}
	state.rebuildInterfaceTheme()
}

func (state *State) rebuildInterfaceTheme() {
	theme := state.pal.theme()
	if fraction := state.interfaceOpacityFraction(); fraction < 1 {
		// Dialogs, command palette, menus and popovers keep their original opaque
		// popover surface; only window/interface chrome surfaces scale alpha.
		if state.appearanceMode == appearanceCustom {
			theme.Popover = state.applicationTheme.palette().surface
		}
		if state.pal.dark && !state.pal.customApplicationColors {
			theme.Input.Alpha *= fraction
		}
		background := state.pal.workspace
		background.Alpha = 1
		theme.Tooltip = gfx.TooltipStyle{Background: theme.Foreground, Text: background}
	}
	state.theme = theme
}

func (state *State) invalidateInterfaceWindows() {
	state.invalidateContentWindows()
	for _, window := range state.protectedChildren {
		window.Invalidate()
	}
	if state.options.Invalidate != nil {
		state.options.Invalidate()
	}
}

func (state *State) windowBlurStyle(mainWindow bool) app.BlurStyle {
	// Precedence on a main window: terminal blur owns native blur while the
	// terminal ground shows the desktop; interface blur otherwise covers a
	// translucent interface ground. Child windows only use interface blur.
	radius := 0
	if mainWindow && state.desktopTransparency() > 0 && state.terminalBlur.Value > 0 {
		radius = int(state.terminalBlur.Value)
	} else if state.interfaceNativeTransparencyActive() && state.applicationTransparency() > 0 && state.interfaceBlur.Value > 0 {
		// Native blur is only meaningful where the desktop really shows through.
		radius = int(state.interfaceBlur.Value)
	}
	return app.BlurStyle{Radius: radius, Dark: state.pal.dark}
}

func (state *State) contentWindowAppearance(config app.Config) app.Config {
	if config.WindowMode != app.WindowCustomTitlebar {
		return config
	}
	if state.options.DynamicWindowTransparency {
		config.WindowTransparency = func() bool { return state.interfaceCompositionWanted() }
	} else if state.options.TerminalTransparency {
		config.Transparent = true
		config.ClearColor = app.Color{}
	}
	if state.options.WindowBlur {
		config.WindowBlur = func() app.BlurStyle { return state.windowBlurStyle(false) }
	}
	return config
}
