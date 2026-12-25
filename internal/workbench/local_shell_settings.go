package workbench

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/localshell"
)

var (
	hitSettingsLocalShell = tree.ID(settingsHits, "settings-local-shell")
	hitSettingsShellEyes  = tree.Sub(settingsHits, tree.Name("settings-shell-eye"))
	hitSettingsShellEdit  = tree.Sub(settingsHits, tree.Name("settings-shell-edit"))
)

type localShellSelect struct {
	choices []localshell.Choice // detected shells, the user's custom shells, then WSL distributions
	// startup is the shell whose startup command the settings page edits. It is
	// the page's own selection, not the default shell choice above it.
	startup          localshell.Choice
	shells           []localshell.Choice
	distros          []localshell.Choice
	defaultWSLDistro string
	loaded           bool
	open             bool
	discover         func() []localshell.Choice // nil uses the Windows discovery
	// discoverWSL lists the WSL distributions; nil asks wsl.exe. It starts a
	// process, so it runs on its own goroutine and answers through listing.
	discoverWSL func(context.Context) []localshell.Choice
	listing     chan []localshell.Choice // the answer being waited for, else nil
}

// wslListTimeout is how long wsl.exe gets to name the installed distributions.
const wslListTimeout = 10 * time.Second

// localShellsSupported is whether this computer lists its shells for the user
// to choose from. All platforms do: Windows has pwsh/cmd, Unix has zsh/bash/sh.
var localShellsSupported = true

// localShellControlWidth is the room the default shell trigger takes: wide
// enough for a shell name and its arrow, narrower than a row's choice control.
const localShellControlWidth = float32(220)

func localShellSettingVisible() bool { return localShellsSupported }

func (state *State) refreshLocalShells() {
	menu := &state.localShellMenu
	discover := menu.discover
	if discover == nil {
		discover = localshell.InstalledWindowsShells
	}
	menu.shells, menu.loaded = discover(), true
	state.rebuildLocalShellMenu()
	state.listWSLDistros()
}

// defaultShellChoice is the shell the shell setting shows as the default: the
// detected one marked Default, or the first found, so what the setting displays
// is what a terminal without a choice of its own runs.
func (state *State) defaultShellChoice() localshell.Choice {
	for _, choice := range state.localShellMenu.choices {
		if choice.Default {
			return choice
		}
	}
	if len(state.localShellMenu.choices) > 0 {
		return state.localShellMenu.choices[0]
	}
	return localshell.Choice{}
}

// resolveLocalShell names the program a local terminal runs: the tab's own
// shell, the settings' default, then this machine's detected default. Without
// the last step a shell that was never picked would fall to a PATH lookup,
// which can land on another program than the setting shows.
func (state *State) resolveLocalShell(host Host) string {
	if host.localShell != "" {
		return host.localShell
	}
	if state.localShell != "" {
		return state.localShell
	}
	if !state.localShellMenu.loaded {
		state.refreshLocalShells()
	}
	return state.defaultShellChoice().Path
}

// listWSLDistros asks for the installed distributions without waiting: the
// shells are found by looking at files, but naming distributions takes wsl.exe,
// which may take a moment, or start WSL. Their entries join the list when the
// answer is adopted by the next paint.
func (state *State) listWSLDistros() {
	menu := &state.localShellMenu
	menu.defaultWSLDistro = localshell.DefaultWSLDistro()
	if menu.listing != nil {
		return
	}
	discover := menu.discoverWSL
	if discover == nil {
		discover = localshell.InstalledWSL
	}
	listing, invalidate := make(chan []localshell.Choice, 1), state.options.Invalidate
	menu.listing = listing
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), wslListTimeout)
		defer cancel()
		listing <- discover(ctx)
		if invalidate != nil {
			invalidate()
		}
	}()
}

// adoptWSLDistros takes the distributions that were asked for, if they have
// been named.
func (state *State) adoptWSLDistros() {
	menu := &state.localShellMenu
	if menu.listing == nil {
		return
	}
	select {
	case distros := <-menu.listing:
		menu.listing = nil
		if !slices.Equal(distros, menu.distros) {
			menu.distros = distros
			state.rebuildLocalShellMenu()
			if state.commandPalette.connect {
				state.refreshOpenHostPalette()
			}
		}
	default:
	}
}

func (state *State) localShellSelected() int {
	for index, choice := range state.localShellMenu.choices {
		if state.localShell == "" && choice.Default || strings.EqualFold(choice.Path, state.localShell) {
			return index
		}
	}
	return -1
}

// cleanShellPaths keeps the saved hidden shells in order, without empties or
// duplicates. Nothing is dropped against what this computer detects: a shell
// that is away may come back.
func cleanShellPaths(paths []string) []string {
	kept := make([]string, 0, len(paths))
	for _, path := range paths {
		if path != "" && !slices.ContainsFunc(kept, func(kept string) bool { return strings.EqualFold(kept, path) }) {
			kept = append(kept, path)
		}
	}
	return kept
}

// shellHidden is whether the pickers leave this shell out. The default shell
// always stays: it is the Local Terminal entry itself, and hiding it would
// leave a computer with one shell nothing to open.
func (state *State) shellHidden(choice localshell.Choice) bool {
	if choice.Path == "" {
		return false
	}
	if index := state.localShellSelected(); index >= 0 && strings.EqualFold(state.localShellMenu.choices[index].Path, choice.Path) {
		return false
	}
	return slices.ContainsFunc(state.hiddenShells, func(path string) bool { return strings.EqualFold(path, choice.Path) })
}

// visibleShellCount is how many shells the pickers would offer.
func (state *State) visibleShellCount() int {
	count := 0
	for _, choice := range state.localShellMenu.choices {
		if !state.shellHidden(choice) {
			count++
		}
	}
	return count
}

// hideShell records a shell among the hidden ones and saves. Showing it again
// takes the entry back out. The default shell refuses: it is the Local
// Terminal entry itself.
func (state *State) hideShell(shell string, hidden bool) {
	if shell == "" {
		return
	}
	if index := state.localShellSelected(); index >= 0 && strings.EqualFold(state.localShellMenu.choices[index].Path, shell) {
		return
	}
	kept := cleanShellPaths(state.hiddenShells)
	if hidden {
		if !slices.ContainsFunc(kept, func(kept string) bool { return strings.EqualFold(kept, shell) }) {
			kept = append(kept, shell)
		}
	} else {
		kept = slices.DeleteFunc(kept, func(kept string) bool { return strings.EqualFold(kept, shell) })
	}
	state.hiddenShells = kept
	state.save()
}

func (state *State) paintLocalShellSetting(page *settingsPage) {
	if !localShellSettingVisible() {
		return
	}
	m, menu := state.messages, &state.localShellMenu
	state.adoptWSLDistros()
	selected := state.localShellSelected()
	value, hint := m.SettingsLocalShellEmpty, ""
	if selected >= 0 {
		value, hint = menu.choices[selected].Name, menu.choices[selected].Path
	} else if state.localShell != "" {
		value, hint = filepath.Base(state.localShell), state.localShell
		if distro, ok := localshell.WSLDistro(state.localShell); ok {
			value = localshell.WSLName(distro) // chosen, but not listed yet
		}
	}
	controlWidth := min(localShellControlWidth, max(page.width-60, 0))

	page.editing("local_shell")
	page.lineWith(m.SettingsLocalShell, m.SettingsLocalShellDescription, controlWidth, func() {
		// The trigger is a combobox, not a button: a button control declares
		// its own role and ignores HitWith's options, which loses the value and
		// the expanded state assistive technology reads. The container carries
		// the combobox, and a zero-ID BeginButton paints the button look on it
		// without adding a hit of its own.
		controlHeight := components.BeginButton(nil, *ui.PageTheme(), gfx.ID{}, gfx.Rect{}).BoundsHeight()
		trigger := ui.Row().Width(controlWidth).Height(controlHeight).Shrink(0).
			HitWith(hitSettingsLocalShell, m.SettingsLocalShell, gfx.HitOptions{
				Role: gfx.RoleCombobox, Value: value, Hint: hint, Expanded: menu.open,
			})
		trigger.Draw(func(d *ui.DrawContext) {
			components.BeginButton(d.Canvas, *d.Theme, gfx.ID{}, d.Rect).
				WithIcon(lucideIcons[iconChevronDown]).
				WithState(components.ButtonState{
					Hovered: d.State.Hovered, Pressed: d.State.Pressed, Focused: d.State.FocusVisible,
				}).Height(d.Rect.Height).Default(value)
		})
		if !menu.open {
			return
		}
		ui.PopupLayer(popupLayer)
		ui.Menu(trigger, &menu.open, func(items *ui.MenuItems) {
			items.RowHeight(contextMenuRow)
			for index, choice := range menu.choices {
				id := hitSettingsShellEyes.At(index)
				custom := state.isCustomShellChoice(choice)
				trailing := float32(30)
				if custom {
					trailing = 60 // the edit gear, then the eye
				}
				item := items.Item(choice.Name).Icon(lucideIcons[iconTerminal]).Chosen(index == selected).
					// A hidden shell cannot become the default: the row is inert and only its eye answers.
					Disabled(state.shellHidden(choice)).
					Trailing(trailing, func(canvas *gfx.Canvas, slot gfx.Rect, _ gfx.Theme) {
						if custom {
							state.paintLocalStartupGear(canvas, hitSettingsShellEdit.At(index), gfx.Rect{X: slot.X, Y: slot.Y, Width: 30, Height: slot.Height})
							slot = gfx.Rect{X: slot.X + 30, Y: slot.Y, Width: 30, Height: slot.Height}
						}
						state.paintShellEye(canvas, id, slot)
					})
				if item.Clicked() {
					program := choice.Path
					ui.After(func() {
						if state.localShell != program {
							state.localShell = program
							state.save()
						}
					})
				}
			}
			if len(menu.choices) > 0 {
				items.Separator()
			}
			if items.Item(m.SettingsLocalCustomShellAdd).Icon(lucideIcons[iconPlus]).Clicked() {
				ui.After(func() {
					menu.open = false
					state.openNewCustomShellDialog()
				})
			}
		})
	})
	state.paintLocalStartupSetting(page)
}

// paintShellEye paints the trailing eye of a shell row: open where the pickers
// offer the shell, closed and red where they leave it out. A press toggles it;
// the default shell has none, since it is the Local Terminal entry itself.
func (state *State) paintShellEye(canvas *gfx.Canvas, id gfx.ID, slot gfx.Rect) {
	index, ok := id.In(hitSettingsShellEyes)
	if !ok || index < 0 || index >= len(state.localShellMenu.choices) {
		return
	}
	if index == state.localShellSelected() {
		return
	}
	hidden := state.shellHidden(state.localShellMenu.choices[index])
	kind, style := iconEye, iconButtonQuiet
	hint := state.messages.ShellEyeHide
	if hidden {
		kind, style = iconEyeOff, iconButtonDanger
		hint = state.messages.ShellEyeShow
	}
	state.paintIconButton(canvas, id, kind, gfx.Rect{X: slot.X + (slot.Width-24)/2, Y: slot.Y + (slot.Height-22)/2, Width: 24, Height: 22},
		hint, false, style, state.pal.surface)
}

func (state *State) clickLocalShell(id gfx.ID) bool {
	if !localShellSettingVisible() || state.settingsCategory != settingsTerminal {
		return false
	}
	state.adoptWSLDistros()
	menu := &state.localShellMenu
	switch id {
	case hitSettingsLocalShell:
		if !menu.open {
			state.refreshLocalShells()
		}
		menu.open = !menu.open
		return true
	case hitSettingsLocalStartupOpen:
		state.openLocalStartupCommandDialog(state.localShellSettingChoice())
		return true
	}
	if index, ok := id.In(hitSettingsShellEdit); ok && index >= 0 && index < len(menu.choices) {
		choice := menu.choices[index]
		if state.isCustomShellChoice(choice) {
			menu.open = false
			state.openLocalStartupCommandDialog(choice)
			return true
		}
	}
	if index, ok := id.In(hitSettingsShellEyes); ok && index >= 0 && index < len(menu.choices) {
		choice := menu.choices[index]
		state.hideShell(choice.Path, !state.shellHidden(choice))
		return true
	}
	return false
}
