package workbench

import (
	"path"
	"strings"

	"github.com/vivaui/viva/gfx"
	"motty/internal/localshell"
	"motty/internal/sshconn"
	"motty/internal/workbench/icons"
)

// A local terminal wears the mark of the shell it runs: PowerShell, CMD and
// each WSL distribution are different tools, and a row of them should read as
// such at a glance. A shell without a mark of its own wears this computer's
// system badge, the same one a remote machine of that kind would.

// localShellForIcon is the shell a local host runs: the one it was opened with,
// else the setting's default. A default that discovery has not named yet leaves
// the host its system badge; painting never starts discovery.
func (state *State) localShellForIcon(host Host) string {
	if host.localShell != "" {
		return host.localShell
	}
	if host.isLocalShell() && host.Address != "" {
		return host.Address
	}
	if host.isWSL() {
		distro := host.Address
		if distro == "" {
			distro = state.localShellMenu.defaultWSLDistro
		}
		if distro != "" {
			return localshell.WSLShell(distro)
		}
		return ""
	}
	if state.localShell != "" {
		return state.localShell
	}
	if state.localShellMenu.loaded {
		return state.defaultShellChoice().Path
	}
	return ""
}

// paintLocalShellIcon draws the mark of a local host. A shell with a mark of
// its own wears that; any other host wears this computer's system badge, or the
// generic terminal icon when the system is unknown, so a local macOS terminal
// is not left with a plain terminal icon while a remote macOS host shows the
// Apple mark.
func (state *State) paintLocalShellIcon(canvas *gfx.Canvas, host Host, bounds gfx.Rect, background gfx.Color) {
	shell := state.localShellForIcon(host)
	if distro, ok := localshell.WSLDistro(shell); ok {
		if art, ok := wslDistroBadgeArt(distro, state.pal.dark); ok {
			paintBadgeArt(canvas, art, bounds)
			return
		}
	}
	if host.isWSL() {
		paintSystemBadge(canvas, wslHostSystem(host.Address), bounds, state.pal)
		return
	}
	if icon := state.localCustomShellIcon(shell); icon != hostIconAuto {
		state.paintLocalCustomShellIcon(canvas, icon, bounds, background)
		return
	}
	if glyph, ok := localShellGlyph(shell); ok {
		// The Material glyphs carry their own colors, so the tint only applies
		// to a shape that has none.
		paintFilledIcon(canvas, glyph, insetRect(bounds, 0.12), gfx.Color{Alpha: 1})
		return
	}
	if host.System != sshconn.SystemUnknown {
		paintSystemBadge(canvas, host.System, bounds, state.pal)
		return
	}
	canvas.Rounded(bounds, bounds.Width*0.24, state.hostBadgeFill(background))
	paintIcon(canvas, iconTerminal, insetRect(bounds, 0.24), state.pal.accent)
}

// localShellGlyph is the colored mark of a Windows shell whose program name
// tells it apart. A shell without one falls back to the system badge.
func localShellGlyph(shell string) (gfx.Icon, bool) {
	name := strings.ToLower(path.Base(strings.ReplaceAll(shell, `\`, "/")))
	switch name {
	case "pwsh", "pwsh.exe", "powershell", "powershell.exe":
		return icons.MitPowershell, true
	case "cmd", "cmd.exe":
		return icons.MitConsole, true
	}
	return gfx.Icon{}, false
}
