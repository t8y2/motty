package workbench

import (
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// The label stays available on hover and as the radio's accessible name.
func (state *State) paintIconColorSetting(page *settingsPage) {
	m, pal := state.messages, state.pal
	const pitch = float32(31)
	view := &state.settings
	view.pictures = append(view.pictures, settingsPictureGroup{scope: hitSettingsPictureIcon, count: len(settingsIconColorChoices)})
	page.lineSlot(gfx.ID{}, m.SettingsIconColor, "", pitch*float32(len(settingsIconColorChoices)), true, func() {
		ui.Flow().FillWidth().Justify(ui.End).Children(func() {
			for i, option := range settingsIconColorChoices {
				id := hitSettingsPictureIcon.At(i)
				name := state.iconColorLabel(option)
				selected := state.iconColor == option
				target := ui.Column().Size(pitch, pitch).Center()
				target.Children(func() {
					outline := ui.Column().Size(28, 28).Radius(14).Center()
					if selected || page.canvas().Hovered() == id {
						ink := pal.muted
						if selected {
							ink = pal.accent
						}
						outline.Ring(1, ink)
					}
					if page.canvas().FocusVisible() == id {
						target.Radius(16).Ring(2, pal.focus)
					}
					outline.Children(func() {
						dot := ui.Column().Size(23, 23).Radius(12).Center().Background(pictureRGB(iconSwatch[option]))
						if selected {
							dot.Children(func() { ui.Icon(lucideIcons[iconCheck]).Size(15, 15).Color(pictureLight) })
						}
					})
				})
				if page.pictureOption(target, id, name, selected) && state.setIconColor(option) {
					state.save()
				}
			}
		})
	})
}

var settingsIconColorChoices = [...]iconColor{iconMint, iconBlue, iconRed, iconViolet, iconOrange, iconGraphite}
var iconSwatch = [...]uint32{iconMint: 0x16B890, iconBlue: 0x3478F6, iconRed: 0xE25045, iconViolet: 0x915FE0, iconOrange: 0xF28E2D, iconGraphite: 0x737E8E}
