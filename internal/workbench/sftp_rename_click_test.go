package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/sftpclient"
)

func TestSFTPSelectedClickDoesNotRenameAChangedListing(t *testing.T) {
	for _, change := range []string{"directory", "replacement", "selection", "busy", "search", "dialog", "side", "pointer-exit", "release-away"} {
		t.Run(change, func(t *testing.T) {
			state, session, _, _ := openTestSFTP(t)
			state.sftpRenameSelectedOnClick = true
			view := session.files
			paintedTexts(state)
			index := sftpRowNameIndex(view.rows, "notes.txt")
			view.selectRow(index, 0)
			event := gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 1, Target: view.listRowsScope.At(index), X: 100, Y: 100}
			state.sftpRenameClick(nil, event)
			switch change {
			case "directory":
				view.path = "/another-folder"
			case "replacement":
				state.updateSFTPRows(view, []sftpclient.Entry{{Name: "other.txt"}})
				view.selectRow(0, 0)
			case "selection":
				view.selectRow(sftpRowNameIndex(view.rows, "docs"), 0)
			case "busy":
				view.busy = true
			case "search":
				view.deep = true
				view.search = &sftpSearch{query: "notes", cancel: func() {}}
			case "dialog":
				view.dialog = sftpDialogCreateFile
			case "side":
				view.local = true
			case "pointer-exit":
				state.sftpRenameClick(nil, gfx.PointerEvent{Kind: gfx.PointerExit})
			case "release-away":
				event.X += 20
			}
			event.Kind = gfx.PointerUp
			state.sftpRenameClick(nil, event)
			if view.rename != nil {
				t.Fatal("the release started a rename after the original click was invalidated")
			}
		})
	}
}
