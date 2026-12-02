//go:build darwin || windows || linux

package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
)

// calculateRowID is the identity the transfer window's More menu carries for the
// folder-size action: the pane's action rows share one scope, so the menu names
// them by the slot the action holds in it.
func calculateRowID(side int) gfx.ID {
	return sftpWindowActions[side].At(sftpWindowActionIndex(hitSFTPCalculateDirectorySize))
}

// clickMoreMenuRow opens the pane's More menu and takes the row it shows for id,
// as a user does: the menu is declared in the repaint its opener asks for, so the
// row is only there once the page has painted it.
func clickMoreMenuRow(t *testing.T, w *sftpWindow, view *headless.Session, side int, id gfx.ID) {
	t.Helper()
	dualClickID(t, view, sftpWindowMore[side])
	label := w.headerMenuRowLabel(side, id)
	if label == "" {
		t.Fatalf("the pane %d More menu has no row for %s", side, tree.Text(id))
	}
	dualClickMenuLabel(t, view, label)
}

func TestTheTransferWindowMoreMenuCalculatesFolderSizes(t *testing.T) {
	for _, local := range []bool{true, false} {
		t.Run(map[bool]string{true: "local", false: "remote"}[local], func(t *testing.T) {
			state, w, _, host, _ := dualSFTPFixture(t, 1)
			view := host.windows[0].view
			folder := w.folder(local)
			index := -1
			for i := range folder.rows {
				if folder.rows[i].entry.IsDir() {
					index = i
					break
				}
			}
			if index < 0 {
				t.Fatalf("the %s pane lists no folder to size", folder.path)
			}
			side := sideIndex(local)
			clickMoreMenuRow(t, w, view, side, calculateRowID(side))
			if got := folder.rows[index].cells[2]; got != state.messages.SFTPWindow.CalculatingSize {
				t.Fatalf("the More menu's folder-size row did nothing: size column = %q", got)
			}
			// The sizes themselves arrive from whichever reader the pane has;
			// a local one lands in this process and fills in the row.
			if local {
				// An empty folder is a real answer of zero bytes, so the row
				// leaving the placeholder is what the run has to show.
				dualWait(t, state, w, view, func() bool {
					return folder.rows[index].cells[2] != state.messages.SFTPWindow.CalculatingSize
				})
				if got := folder.rows[index].cells[2]; got == state.messages.SFTPWindow.CalculatingSize {
					t.Fatalf("the local folder size never landed: %q", got)
				}
			}
		})
	}
}

// The More menu holds the actions the bar could not fit, so every row it shows is
// one a press must reach: a page menu takes the press for itself, and a row the
// page does not hand on closes the menu and does nothing.
func TestTheTransferWindowMoreMenuReachesTheActionsItCarries(t *testing.T) {
	cases := []struct {
		name string
		side int
		id   gfx.ID
		want func(w *sftpWindow) sftpDialogKind
	}{
		{"new file", 1, sftpWindowNewFile[1], func(*sftpWindow) sftpDialogKind { return sftpDialogCreateFile }},
		{"new folder", 1, sftpWindowNewFolder[1], func(*sftpWindow) sftpDialogKind { return sftpDialogCreateDirectory }},
		{"new link", 1, hitSFTPNewLink, func(*sftpWindow) sftpDialogKind { return sftpDialogSymlink }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, w, _, host, _ := dualSFTPFixture(t, 1)
			view := host.windows[0].view
			clickMoreMenuRow(t, w, view, tc.side, tc.id)
			if got, want := w.view.dialog, tc.want(w); got != want {
				t.Fatalf("the More menu's %s row opened dialog %v, want %v", tc.name, got, want)
			}
		})
	}
}

// Upload and Download only fit the menu of a pane narrower than the bar they
// would otherwise be on: the splitter gives one here.
func TestTheTransferWindowMoreMenuQueuesFromANarrowPane(t *testing.T) {
	t.Run("download", func(t *testing.T) {
		_, w, _, host, _ := dualSFTPFixture(t, 1)
		view := host.windows[0].view
		// The splitter keeps the first pane's width in pixels when it has no
		// share, so this is the width the panes lay out at.
		w.ui.split.Ratio, w.ui.split.Pos = 0, 820
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
		dualClickID(t, view, dualRow(t, w, false, "notes.txt"))
		clickMoreMenuRow(t, w, view, 1, hitSFTPWindowDownload)
		if !w.localRefresh {
			t.Fatal("the More menu's Download row queued nothing")
		}
	})
	t.Run("upload", func(t *testing.T) {
		_, w, _, host, _ := dualSFTPFixture(t, 1)
		view := host.windows[0].view
		w.ui.split.Ratio, w.ui.split.Pos = 0, 820
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
		w.view.status = ""
		dualClickID(t, view, dualRow(t, w, true, "中文上传.yml"))
		clickMoreMenuRow(t, w, view, 1, hitSFTPWindowUpload)
		if w.view.status == "" {
			t.Fatal("the More menu's Upload row queued nothing")
		}
	})
}

// A transfer started from a detached transfer window opens the main window's
// compact transfer center. That main-window popover (and any main-window modal)
// must not block the detached window's own More menu.
func TestTheTransferWindowMoreMenuOpensAfterADownload(t *testing.T) {
	for _, side := range []int{0, 1} {
		name := "local"
		if side == 1 {
			name = "remote"
		}
		t.Run(name, func(t *testing.T) {
			state, w, _, host, _ := dualSFTPFixture(t, 1)
			view := host.windows[0].view
			dualClickID(t, view, dualRow(t, w, false, "notes.txt"))
			dualClickID(t, view, hitSFTPWindowDownload)
			dualWait(t, state, w, view, func() bool {
				return !sftpTransfersActive(w.view.transfers) && !w.localRefresh
			})
			if !state.transfers.open {
				t.Fatal("expected the queued download to open the main window transfer center")
			}
			dualClickID(t, view, sftpWindowMore[side])
			if !w.folder(side == 0).headerMenuOpen {
				t.Fatalf("the pane %d More menu did not open after a download while main-window transfers.open=%v", side, state.transfers.open)
			}
		})
	}
	t.Run("main window modal", func(t *testing.T) {
		state, w, _, host, _ := dualSFTPFixture(t, 1)
		view := host.windows[0].view
		state.modal = modalToolbarSettings
		dualClickID(t, view, sftpWindowMore[1])
		if !w.folder(false).headerMenuOpen {
			t.Fatal("the detached transfer window More menu was blocked by a main-window modal")
		}
	})
}
