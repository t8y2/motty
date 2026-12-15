package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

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

// openThreeRowSFTP opens the test panel and gives its list a third row, which the
// shared fixture (two entries, relied on by other tests) does not have.
func openThreeRowSFTP(t testing.TB) (*State, *sftpView) {
	t.Helper()
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	extra := view.rows[1]
	view.rows = append(view.rows, extra)
	return state, view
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
