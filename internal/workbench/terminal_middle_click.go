package workbench

// terminalMiddleClickAction controls what a middle click does in a terminal.
// The string values are persisted so older state files can be migrated without
// depending on the order of this enum.
type terminalMiddleClickAction string

const (
	terminalMiddleClickPaste terminalMiddleClickAction = "paste"
	terminalMiddleClickMenu  terminalMiddleClickAction = "menu"
	terminalMiddleClickOff   terminalMiddleClickAction = "off"
)

func (action terminalMiddleClickAction) String() string { return string(action) }

// terminalMiddleClickAction returns a usable runtime value even for a State
// assembled by a test or an old caller without running restoreShared first.
func (state *State) terminalMiddleClickAction() terminalMiddleClickAction {
	return parseTerminalMiddleClick(state.terminalMiddleClick.String(), false)
}

// parseTerminalMiddleClick reads the explicit value and migrates the legacy
// paste-off switch when the new field is absent.
func parseTerminalMiddleClick(value string, legacyOff bool) terminalMiddleClickAction {
	switch terminalMiddleClickAction(value) {
	case terminalMiddleClickPaste, terminalMiddleClickMenu, terminalMiddleClickOff:
		return terminalMiddleClickAction(value)
	case "":
		if legacyOff {
			return terminalMiddleClickOff
		}
	}
	return terminalMiddleClickPaste
}
