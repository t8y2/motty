package workbench

// commandsSort is how the command bar orders its groups and the chips in them.
// Ungrouped commands always close the list. It is a display preference, saved
// with the drawer so the order survives a restart.
type commandsSort uint8

const (
	// Creation order uses the original record positions, independent of manual moves.
	commandsSortCreated commandsSort = iota
	// commandsSortName orders groups and the commands in them by name,
	// case-insensitively.
	commandsSortName
	// commandsSortGroup orders the groups by name and leaves the commands in each
	// in the list order.
	commandsSortGroup
	commandsSortCustom
)

// settingsCommandsSortChoices is the order the picker offers them in.
var settingsCommandsSortChoices = [...]commandsSort{commandsSortCreated, commandsSortName, commandsSortGroup, commandsSortCustom}

func (sort commandsSort) String() string {
	switch sort {
	case commandsSortCustom:
		return "custom"
	case commandsSortName:
		return "name"
	case commandsSortGroup:
		return "group"
	}
	return "created"
}

func commandsSortFromString(value string) commandsSort {
	switch value {
	case "custom":
		return commandsSortCustom
	case "name":
		return commandsSortName
	case "group":
		return commandsSortGroup
	}
	return commandsSortCreated
}

func (state *State) settingsCommandsSortLabel(sort commandsSort) string {
	m := state.messages.Tools
	switch sort {
	case commandsSortName:
		return m.CommandsSortName
	case commandsSortCustom:
		return m.CommandsSortCustom
	case commandsSortGroup:
		return m.CommandsSortGroup
	}
	return m.CommandsSortCreated
}
