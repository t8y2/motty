package workbench

import "github.com/vivaui/viva/gfx"

// press delivers a primary press on a row as the runtime does, then the click on
// release when the press was not handled.
func pressSFTPRow(state *State, view *sftpView, index int, modifiers gfx.Modifiers) gfx.EventResult {
	target := contextID(hitSFTPEntryList.At(index - view.first))
	result := state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 1, Modifiers: modifiers, Target: target})
	if !result.Handled {
		state.Click(target)
	}
	return result
}

func selectedRows(view *sftpView) []int {
	var rows []int
	for index, row := range view.rows {
		if row.selected {
			rows = append(rows, index)
		}
	}
	return rows
}

func rightClickSFTPRow(state *State, view *sftpView, index int) gfx.EventResult {
	target := contextID(hitSFTPEntryList.At(index - view.first))
	return state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary, ClickCount: 1, Target: target})
}
