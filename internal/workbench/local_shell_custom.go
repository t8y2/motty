package workbench

import (
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/vivaui/viva/gfx"
	"motty/internal/localshell"
	"motty/internal/workbench/icons"
)

// localCustomShell is a local shell the user added because Motty does not
// detect it: a program on this computer and the name the menus show for it.
// Its launch arguments, environment variables and command after start live in
// the same per-program settings as a detected shell's, under its path.
type localCustomShell struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Icon string `json:"icon,omitempty"` // hostIcon.String(); empty follows the program
}

// maxLocalShellNameRunes is the longest name a custom shell may be given.
const maxLocalShellNameRunes = 80

func validLocalCustomShellName(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > maxLocalShellNameRunes {
		return false
	}
	return !strings.ContainsFunc(name, func(r rune) bool { return r < 0x20 || r == 0x7f })
}

// cleanLocalCustomShells keeps the entries that could have come from the
// dialog: a valid name, an absolute program that is not a WSL distribution,
// and no program listed twice. An entry whose program is gone is kept; it may
// be installed again, and the tab that starts it says what is missing.
func cleanLocalCustomShells(shells []localCustomShell) []localCustomShell {
	var kept []localCustomShell
	seen := make(map[string]bool)
	for _, shell := range shells {
		shell.Name = strings.TrimSpace(shell.Name)
		shell.Path = strings.TrimSpace(shell.Path)
		if !validLocalCustomShellName(shell.Name) || !validLocalShell(shell.Path) {
			continue
		}
		if _, wsl := localshell.WSLDistro(shell.Path); wsl {
			continue
		}
		shell.Path = filepath.Clean(shell.Path)
		key := localStartupKey(shell.Path)
		if seen[key] {
			continue
		}
		seen[key] = true
		icon, ok := parseHostIcon(shell.Icon)
		shell.Icon = ""
		if ok && icon != hostIconAuto {
			shell.Icon = icon.String()
		}
		kept = append(kept, shell)
	}
	return kept
}

// shellPathTaken reports whether program is already a choice in the shell
// lists. own is the path of the custom entry being edited, whose place the new
// path may keep, or empty.
func (state *State) shellPathTaken(program, own string) bool {
	key := localStartupKey(strings.TrimSpace(program))
	ownKey := ""
	if own != "" {
		ownKey = localStartupKey(own)
	}
	for _, choice := range state.localShellMenu.choices {
		candidate := localStartupKey(choice.Path)
		if candidate == key && candidate != ownKey {
			return true
		}
	}
	return false
}

// shellNameTaken reports whether name is another shell's display name. own is
// the path of the custom entry being edited, whose own name it may keep.
func (state *State) shellNameTaken(name, own string) bool {
	ownKey := ""
	if own != "" {
		ownKey = localStartupKey(own)
	}
	for _, choice := range state.localShellMenu.choices {
		if ownKey != "" && localStartupKey(choice.Path) == ownKey {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(choice.Name), strings.TrimSpace(name)) {
			return true
		}
	}
	return false
}

// localShellDetected reports whether the computer's own discovery lists
// program.
func (state *State) localShellDetected(program string) bool {
	key := localStartupKey(program)
	return slices.ContainsFunc(state.localShellMenu.shells, func(choice localshell.Choice) bool {
		return localStartupKey(choice.Path) == key
	}) || slices.ContainsFunc(state.localShellMenu.distros, func(choice localshell.Choice) bool {
		return localStartupKey(choice.Path) == key
	})
}

// localCustomShellFor is the custom shell whose program is program, when the
// lists show it as a custom shell rather than as a detected one.
func (state *State) localCustomShellFor(program string) (localCustomShell, bool) {
	index, ok := state.customShellIndex(program)
	if !ok {
		return localCustomShell{}, false
	}
	return state.localCustomShells[index], true
}

// customShellIndex is the place of program in the saved custom shells. A
// program the computer's discovery now lists is not a custom shell: the
// detected entry owns its path.
func (state *State) customShellIndex(program string) (int, bool) {
	if program == "" || state.localShellDetected(program) {
		return -1, false
	}
	key := localStartupKey(program)
	for index, shell := range state.localCustomShells {
		if localStartupKey(shell.Path) == key {
			return index, true
		}
	}
	return -1, false
}

// isCustomShellChoice reports whether choice in the shell list is one of the
// user's own shells.
func (state *State) isCustomShellChoice(choice localshell.Choice) bool {
	_, ok := state.customShellIndex(choice.Path)
	return ok
}

// rebuildLocalShellMenu composes the shell choices: the detected shells, the
// user's custom shells, then the WSL distributions when they have been named.
// A custom shell whose program the computer now detects is left to the
// detected entry, so one program never appears twice.
func (state *State) rebuildLocalShellMenu() {
	menu := &state.localShellMenu
	choices := slices.Clone(menu.shells)
	for _, shell := range state.localCustomShells {
		duplicate := slices.ContainsFunc(choices, func(choice localshell.Choice) bool {
			return localStartupKey(choice.Path) == localStartupKey(shell.Path)
		})
		if !duplicate {
			choices = append(choices, localshell.Choice{Name: shell.Name, Path: shell.Path})
		}
	}
	menu.choices = append(choices, menu.distros...)
	if state.vaultSSHAgentEnabled {
		state.rebuildVaultSSHAgentShells()
	}
}

// localCustomShellIcon is the chosen icon of a custom shell, or hostIconAuto
// when it follows its program.
func (state *State) localCustomShellIcon(program string) hostIcon {
	if shell, ok := state.localCustomShellFor(program); ok {
		if icon, valid := parseHostIcon(shell.Icon); valid {
			return icon
		}
	}
	return hostIconAuto
}

// paintLocalCustomShellIcon draws the icon the user chose for a custom shell,
// in the same forms a host icon takes: a system's badge or a line glyph on the
// accent square.
func (state *State) paintLocalCustomShellIcon(canvas *gfx.Canvas, icon hostIcon, bounds gfx.Rect, background gfx.Color) {
	if system, ok := icon.system(); ok {
		paintSystemBadge(canvas, system, bounds, state.pal)
		return
	}
	canvas.Rounded(bounds, bounds.Width*0.24, state.hostBadgeFill(background))
	paintIcon(canvas, hostIconKind(icon), insetRect(bounds, 0.24), state.pal.accent)
}

// hostIconKind is the line glyph of a host icon that is not a system badge.
func hostIconKind(icon hostIcon) uint8 {
	switch icon {
	case hostIconTerminal:
		return iconTerminal
	case hostIconSerial:
		return iconSerial
	case hostIconGlobe:
		return iconGlobe
	case hostIconKey:
		return iconKey
	case hostIconDesktop:
		return iconDesktop
	}
	return iconHosts
}

// localShellIconArt is an icon's art for the icon select of a custom shell.
// Automatic shows what the program would wear by itself.
func (state *State) localShellIconArt(program string, icon hostIcon) gfx.Icon {
	if icon != hostIconAuto {
		return state.hostIconArt(icon, 0, 0)
	}
	if glyph, ok := localShellGlyph(program); ok {
		return glyph
	}
	if distro, ok := localshell.WSLDistro(program); ok {
		if art, ok := wslDistroBadgeArt(distro, state.pal.dark); ok {
			return composeBadgeIcon(art)
		}
	}
	if art, ok := systemBadgeArt(localSystem(), state.pal.dark); ok {
		return composeBadgeIcon(art)
	}
	return icons.Terminal
}

// customShellProgramPlaceholder is the example the Program field shows.
func customShellProgramPlaceholder() string {
	if filepath.Separator == '\\' {
		return `C:\msys64\msys2_shell.cmd`
	}
	return "/usr/local/bin/zsh"
}
