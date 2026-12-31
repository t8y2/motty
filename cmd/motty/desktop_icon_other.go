//go:build darwin || linux

package main

import "github.com/vivaui/viva/app"

func desktopWindowIcon(icon app.WindowIcon) app.WindowIcon { return icon }
func desktopTaskbarRelaunchName() string                   { return "" }
func desktopWindowClass() string                           { return "" }
func flushDesktopShortcuts()                               {}
