package workbench

import (
	"strconv"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	layoutcore "motty/internal/workspace"
)

var (
	hitSettingsTabNumbers          = tree.ID(settingsHits, "tab-numbers")
	hitSettingsTabIPSuffix         = tree.ID(settingsHits, "tab-ip-suffix")
	hitSettingsNumberDuplicateTabs = tree.ID(settingsHits, "number-duplicate-tabs")
	hitSettingsTabNumbersPrimary   = tree.ID(settingsHits, "tab-numbers-primary")
	hitSettingsTabNumbersAlt       = tree.ID(settingsHits, "tab-numbers-alt")
	hitSettingsTabNumbersShift     = tree.ID(settingsHits, "tab-numbers-shift")
)

const (
	// tabNumberMinExtra is the room a number takes from the narrowest tab: two
	// digits (a ten-tab bar is ordinary) and the gap that keeps them off the name.
	tabNumberMinExtra = float32(20)
	// tabNumberGap separates a tab's number from the name it indexes.
	tabNumberGap = float32(6)
)

// tabNumberOptions are the keys a number shortcut may be pressed with: the
// platform's primary modifier, Alt, and the primary one with Shift. Shift alone
// is left out: a shifted digit reaches the application as the digit's symbol
// ("!" for Shift+1), so such a binding would either never match or take that
// symbol away from the terminal.
func (state *State) tabNumberOptions() [3]components.SegmentOption {
	primary, shifted := "Ctrl", "Ctrl+Shift"
	if primaryModifier == gfx.ModifierMeta {
		primary, shifted = "Cmd", "Cmd+Shift"
	}
	return [...]components.SegmentOption{
		{ID: hitSettingsTabNumbersPrimary, Label: primary},
		{ID: hitSettingsTabNumbersAlt, Label: "Alt"},
		{ID: hitSettingsTabNumbersShift, Label: shifted},
	}
}

// tabNumberChoice is the modifier family the digit row is bound to as the page's
// Choice offers it. Its zero value is a chord bound elsewhere: no option is then
// selected until one is chosen.
type tabNumberChoice uint8

const (
	tabNumberNone tabNumberChoice = iota
	tabNumberPrimary
	tabNumberAlt
	tabNumberShift
)

var tabNumberChoices = [...]tabNumberChoice{tabNumberPrimary, tabNumberAlt, tabNumberShift}

func (state *State) tabNumberChoice() tabNumberChoice {
	switch state.tabNumberModifierID() {
	case hitSettingsTabNumbersPrimary:
		return tabNumberPrimary
	case hitSettingsTabNumbersAlt:
		return tabNumberAlt
	case hitSettingsTabNumbersShift:
		return tabNumberShift
	}
	return tabNumberNone
}

func (state *State) tabNumberChoiceLabel(choice tabNumberChoice) string {
	options := state.tabNumberOptions()
	switch choice {
	case tabNumberPrimary:
		return options[0].Label
	case tabNumberAlt:
		return options[1].Label
	case tabNumberShift:
		return options[2].Label
	}
	return ""
}

func (choice tabNumberChoice) id() gfx.ID {
	switch choice {
	case tabNumberPrimary:
		return hitSettingsTabNumbersPrimary
	case tabNumberAlt:
		return hitSettingsTabNumbersAlt
	case tabNumberShift:
		return hitSettingsTabNumbersShift
	}
	return gfx.ID{}
}

// tabNumberModifiers is the modifier set of one of those options.
func tabNumberModifiers(id gfx.ID) (gfx.Modifiers, bool) {
	primary := primaryModifier
	switch id {
	case hitSettingsTabNumbersPrimary:
		return primary, true
	case hitSettingsTabNumbersAlt:
		return gfx.ModifierAlt, true
	case hitSettingsTabNumbersShift:
		return primary | gfx.ModifierShift, true
	}
	return 0, false
}

// tabNumberModifierID is the option the number family is bound to. A chord the
// user bound to some other combination on the shortcuts page has none: the
// settings row then shows no choice until one is pressed.
func (state *State) tabNumberModifierID() gfx.ID {
	chord := state.shortcuts.chords.Chord(shortcutTabNumber)
	for _, option := range state.tabNumberOptions() {
		if modifiers, _ := tabNumberModifiers(option.ID); modifiers == chord.Modifiers {
			return option.ID
		}
	}
	return gfx.ID{}
}

// setTabNumberModifier rebinds the whole digit row to one of the options. A
// chord another action owns leaves the row as it was.
func (state *State) setTabNumberModifier(id gfx.ID) bool {
	modifiers, ok := tabNumberModifiers(id)
	if !ok {
		return false
	}
	chord := keymap.Chord{Modifiers: modifiers, Char: '1'}
	if state.shortcuts.chords.Chord(shortcutTabNumber) == chord {
		return false
	}
	// The row claims every digit: one another action, a snippet or the
	// global toggle holds leaves it where it was.
	for digit := byte('1'); digit <= '9'; digit++ {
		if state.tabNumberDigitTaken(keymap.Chord{Modifiers: modifiers, Char: digit}) {
			return false
		}
	}
	if _, bound := state.shortcuts.bind(shortcutTabNumber, chord); !bound {
		return false
	}
	return true
}

// setTabNumbers shows or hides the number each tab carries. The number
// shortcuts stay bound either way: a tab holds its place in the bar with or
// without the badge naming it.
func (state *State) setTabNumbers(shown bool) bool {
	if state.tabNumbers == shown {
		return false
	}
	state.tabNumbers = shown
	// The narrowest tab keeps room for the number, so the bar's geometry is
	// measured again.
	state.chrome.geometry.valid = false
	return true
}

// tabNumber is a tab's number as text, or nothing for a tab number shortcuts do
// not reach.
func tabNumber(number int) string {
	if number <= 0 {
		return ""
	}
	return strconv.Itoa(number)
}

// workspaceTabNumber follows the horizontal bar's full order and the vertical
// strip's workspace order, including tabs in collapsed groups.
func (state *State) workspaceTabNumber(workspace layoutcore.WorkspaceID, visualTabs []layoutcore.WorkspaceInfo) string {
	if state.windowTabOrientation() != tabsVertical {
		return tabNumber(state.windowTabIndex(windowTab{kind: windowTabWorkspace, id: uint32(workspace)}) + 1)
	}
	for index, tab := range visualTabs {
		if tab.ID == workspace {
			return tabNumber(index + 1)
		}
	}
	return ""
}

// tabNumberColor is the tab's text color with less ink: the number names the
// name, it does not compete with it.
func tabNumberColor(foreground gfx.Color) gfx.Color {
	foreground.Alpha *= .6
	return foreground
}

// tabNumberDigitTaken says something other than the tab numbers runs on the
// chord.
func (state *State) tabNumberDigitTaken(chord keymap.Chord) bool {
	if action := state.shortcuts.chords.Lookup(chord); action != shortcutNone && action != shortcutTabNumber {
		return true
	}
	if state.snippetFor(chord, -1) >= 0 {
		return true
	}
	return state.globalToggleChoice.Valid() && chord == state.globalToggleChoice
}
