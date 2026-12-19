package workbench

import (
	"strconv"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

func (state *State) paintApplicationOpacity(page *settingsPage) {
	if state.appearanceMode != appearanceCustom {
		return
	}
	slider := &state.applicationThemeUI.opacity
	label := state.messages.Themes.InterfaceBackgroundOpacity
	description := state.messages.Themes.InterfaceOpacityDescription
	page.editing("application_theme")
	page.lineFor(gfx.ID{}, label, description, 182, func() {
		ui.Row().Grow(1).Gap(8).Items(ui.Center).Children(func() {
			wasDragging := slider.Dragging()
			control := ui.Slider(slider).Range(0, 100).Step(1).Label(label).Hit(hitApplicationOpacity, label).Grow(1).Shrink(1)
			slider.ID = hitApplicationOpacity
			changed := control.Changed()
			opacity := int(slider.Value)
			if opacity != state.applicationOpacity() {
				state.applicationTheme.Opacity = &opacity
				if opacity == 100 {
					state.applicationTheme.Opacity = nil
				}
			}
			if !slider.Dragging() && (wasDragging || changed) {
				state.save()
			}
			ui.Text(strconv.Itoa(opacity) + "%").FontSize(metrics.FontSizeS).Color(state.pal.muted).Width(36).Shrink(0).TextEnd()
		})
	})
}

func (state *State) applicationOpacity() int {
	if state.appearanceMode != appearanceCustom {
		return 100
	}
	if opacity := state.applicationTheme.Opacity; opacity != nil {
		return min(max(*opacity, 0), 100)
	}
	return 100
}

func (state *State) applicationGround(color gfx.Color) gfx.Color {
	if state.terminalTransparent() || state.showsBackground() {
		color.Alpha *= float32(state.applicationOpacity()) / 100
	}
	return state.wallpaperSurface(color)
}
