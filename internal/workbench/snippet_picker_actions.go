package workbench

import (
	"strings"

	"github.com/vivaui/viva/gfx"
)

func (state *State) openSnippetPickerMenuOn(canvas *gfx.Canvas, id gfx.ID, entry commandPaletteEntry) {
	if !state.commandPalette.snippets || state.snippetSend.target == sendChosen {
		return
	}
	event, ok := canvas.PointerOn(id)
	if !ok || event.Kind != gfx.PointerDown || event.Button != gfx.PointerButtonSecondary {
		return
	}
	if state.openSnippetPickerRowMenu(entry, gfx.Point{X: event.X, Y: event.Y}) {
		canvas.Consume()
	}
}

func (state *State) openSnippetPickerRowMenu(entry commandPaletteEntry, at gfx.Point) bool {
	if entry.foldKey != "" {
		for _, group := range state.snippets.groups {
			if strings.ToLower(group) == entry.foldKey {
				state.snippetMenu.open = false
				state.snippets.folderMenu = snippetFolderMenu{open: true, fromPicker: true,
					canMove: len(state.snippetFolderMoveChoices(group)) > 0, group: group, at: at}
				return true
			}
		}
		return false
	}
	index, ok := entry.target.In(hitSnippetSendList)
	if !ok {
		return false
	}
	state.snippets.folderMenu.open = false
	state.snippetMenu = snippetMenu{open: true, fromPicker: true, index: index,
		name: state.snippets.list[index].Name, at: at}
	return true
}

func (state *State) snippetFolderMoveChoices(source string) []string {
	var choices []string
	if state.snippetFolderMoveTarget(source, "") != "" {
		choices = append(choices, "")
	}
	for _, parent := range state.snippets.groups {
		if state.snippetFolderMoveTarget(source, parent) != "" {
			choices = append(choices, parent)
		}
	}
	return choices
}

func (state *State) openPickerFolderMove(key string) {
	for _, source := range state.snippets.groups {
		if !sameSnippetGroup(source, key) {
			continue
		}
		choices := state.snippetFolderMoveChoices(source)
		if len(choices) > 0 {
			state.snippets.moveModal = snippetMoveGroupModal{sourceFolder: source, choices: choices, targetGroup: choices[0]}
			state.commandPalette.returnToPicker = true
			state.modal = modalSnippetMoveGroup
		}
		return
	}
}
