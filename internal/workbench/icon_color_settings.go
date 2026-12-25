package workbench

// paintIconColorSetting is the color of the application's icon: a card for each
// color, showing the icon in it.
func (state *State) paintIconColorSetting(page *settingsPage) {
	m := state.messages
	color := state.iconColor
	page.editing("icon_color")
	settingsPictureRow(page, hitSettingsPictureIcon, m.SettingsIconColor, m.SettingsIconColorDescription, &color, settingsIconColorChoices[:], state.iconColorLabel,
		settingsPictureCard, state.pictureIcon, func() {
			if state.setIconColor(color) {
				state.save()
			}
		})
}

var settingsIconColorChoices = [...]iconColor{iconMint, iconBlue, iconRed, iconViolet, iconOrange, iconGraphite}
