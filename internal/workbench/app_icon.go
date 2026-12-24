package workbench

import (
	"sync"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/app/iconpng"
	"motty/assets"
)

var appIcon = sync.OnceValue(func() app.WindowIcon {
	icon, err := iconpng.DecodeFit(assets.Icon, 512)
	if err != nil {
		panic("workbench: the embedded icon is unusable: " + err.Error())
	}
	return icon
})

// AppIcon is the default logo for the window's taskbar button, Alt+Tab and Dock.
// A workbench's WindowIcon applies its saved color choice.
func AppIcon() app.WindowIcon { return appIcon() }

// TrayIcon is the logo as a status-area icon, in the form the platform expects:
// the mark alone as a template that macOS tints to its menu bar, and the
// colored mark alone on a transparent canvas on Windows and Linux, because the
// bar draws it tiny and beside icons that carry no tile.
func TrayIcon() app.StatusIcon { return appIcon().StatusIcon(64) }
