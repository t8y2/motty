//go:build darwin || linux || windows

package workbench

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
)

func captureSFTPSelectedRenameSettings(t *testing.T, directory string) {
	t.Helper()
	if directory == "" {
		return
	}
	state := newTestState(t, freshOptions(t))
	state.openSettings()
	state.selectSettingsCategory(settingsGeneral)
	preview, err := headless.Open(state.WindowConfig(app.Config{
		Title: "Selected file rename settings", Width: 1400, Height: 850, Tree: Tree(),
		Paint: state.Paint, OnKey: state.Key, OnPointer: state.Pointer,
		OnShortcut: state.Shortcut, OnResize: state.Resize, OnWake: state.Wake,
	}), nil, headless.Options{Scale: 1.5})
	if err != nil {
		t.Fatal(err)
	}
	defer preview.Close()
	if err := preview.Rest(); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(directory, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := preview.Screenshot(filepath.Join(directory, "sftp-selected-rename-setting-default.png")); err != nil {
		t.Fatal(err)
	}
}

func TestSFTPSelectedClickRenamesThroughTheFileLists(t *testing.T) {
	captureSFTPSelectedRenameSettings(t, os.Getenv("MOTTY_SFTP_SELECTED_RENAME_SCREENSHOTS"))
	for _, mode := range []string{"sidebar", "window", "tab"} {
		for _, local := range []bool{false, true} {
			side := "remote"
			if local {
				side = "local"
			}
			t.Run(mode+"/"+side, func(t *testing.T) {
				var state *State
				var session *Session
				var window *sftpWindow
				var preview *headless.Session
				switch mode {
				case "sidebar":
					state, session, _, _ = openTestSFTP(t)
				case "window":
					var host *sftpNativeHost
					state, window, _, host, _ = dualSFTPFixture(t, 1.5)
					preview = host.windows[0].view
				case "tab":
					state, _, window, _, _ = openSFTPTabFixture(t)
				}
				var view *sftpView
				if window != nil {
					view = window.view
				} else {
					view = session.files
				}
				name, directory := "notes.txt", "docs"
				if local {
					name, directory = "report.txt", "photos"
					dir := localFixture(t)
					if window == nil {
						openLocalPane(t, state, session, dir)
					} else if err := state.listLocal(view, dir); err != nil {
						t.Fatal(err)
					}
				}
				if preview == nil {
					var err error
					preview, err = headless.Open(state.WindowConfig(app.Config{
						Title: "Click to rename", Width: 1400, Height: 850, Tree: Tree(),
						Paint: state.Paint, OnKey: state.Key, OnPointer: state.Pointer,
						OnShortcut: state.Shortcut, OnResize: state.Resize, OnWake: state.Wake,
						TextInput: func(context app.TextInputContext) *app.TextInput {
							if mode == "tab" {
								return state.SFTPTabInput(context)
							}
							return state.SFTPInput(context)
						},
					}), nil, headless.Options{Scale: 1.5})
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { preview.Close() })
				}
				folder := &view.sftpFolder
				if local {
					folder = &view.lfolder
				}
				rowID := func(name string) gfx.ID {
					t.Helper()
					if window != nil {
						return dualRow(t, window, local, name)
					}
					return sftpListRowID(t, folder, sftpRowNameIndex(folder.rows, name))
				}
				rest := func() {
					t.Helper()
					if err := preview.Rest(); err != nil {
						t.Fatal(err)
					}
				}
				screenshot := func(name string) {
					t.Helper()
					directory := os.Getenv("MOTTY_SFTP_SELECTED_RENAME_SCREENSHOTS")
					if directory == "" || mode != "sidebar" || local {
						return
					}
					if err := os.MkdirAll(directory, 0o755); err != nil {
						t.Fatal(err)
					}
					if err := preview.Screenshot(filepath.Join(directory, name)); err != nil {
						t.Fatal(err)
					}
				}
				key := func(key gfx.Key) {
					t.Helper()
					if err := preview.Driver().Key(key, 0); err != nil {
						t.Fatal(err)
					}
				}
				wait := func(done func() bool) {
					t.Helper()
					if window == nil {
						waitSFTP(t, state, session, func(*sftpView) bool { return done() })
						rest()
					} else {
						dualWait(t, state, window, preview, done)
					}
				}
				folder.clearSelection()
				rest()
				dualClickID(t, preview, rowID(name))
				if view.rename != nil || !folder.rows[sftpRowNameIndex(folder.rows, name)].selected {
					t.Fatal("the first click should only select the file")
				}
				if state.sftpRenameSelectedOnClick {
					t.Fatal("clicking a selected file to rename should be disabled by default")
				}
				selectedRow := dualHit(t, preview, rowID(name))
				click := gfx.PointerEvent{Button: gfx.PointerButtonPrimary, ClickCount: 1, Target: rowID(name), X: selectedRow.X + 60, Y: selectedRow.Y + selectedRow.Height/2}
				click.Kind = gfx.PointerDown
				state.Pointer(click)
				click.Kind = gfx.PointerUp
				state.Pointer(click)
				if view.rename != nil {
					t.Fatal("clicking a selected file opened the rename field while the setting was off")
				}
				// Double-click still opens a directory while click-to-rename is off.
				// Keep this navigation in the remote sidebar case so the other
				// surfaces retain the local folder's initial selection state.
				if mode == "sidebar" && !local {
					currentPath := folder.path
					folder.clearSelection()
					rest()
					directoryRow := dualHit(t, preview, rowID(directory))
					if err := preview.DoubleClick(directoryRow.X+60, directoryRow.Y+directoryRow.Height/2); err != nil {
						t.Fatal(err)
					}
					destination := joinSFTPPath(false, currentPath, directory)
					wait(func() bool { return !view.busy && folder.path == destination })
					if view.rename != nil {
						t.Fatal("double-clicking a directory opened its rename field")
					}
					state.navigateSFTPDirectory(view, currentPath)
					wait(func() bool { return !view.busy && folder.path == currentPath })
				}
				folder.clearSelection()
				rest()
				section := state.activeSection
				state.activeSection = sectionSettings
				state.Click(hitSettingsSFTPRenameSelectedOnClick)
				state.activeSection = section
				rest()
				if !state.sftpRenameSelectedOnClick {
					t.Fatal("the setting did not enable selected-file click-to-rename")
				}
				// A modified click adjusts the selection; clicking one member of
				// a multi-selection must not turn it into a rename.
				dualClickID(t, preview, rowID(name))
				if err := preview.KeyDown("shift"); err != nil {
					t.Fatal(err)
				}
				dualClickID(t, preview, rowID(directory))
				if err := preview.KeyUp("shift"); err != nil {
					t.Fatal(err)
				}
				if view.rename != nil || selectedSFTPCount(view) < 2 {
					t.Fatalf("Shift-click did not keep a selection of multiple entries: count=%d rename=%+v active=%v local=%v selected=%d path=%q", selectedSFTPCount(view), view.rename, state.activeSection, view.local, folder.selected, folder.path)
				}
				dualClickID(t, preview, rowID(name))
				if view.rename != nil {
					t.Fatal("clicking a multi-selection opened the rename field")
				}
				folder.selectRow(sftpRowNameIndex(folder.rows, name), 0)
				rest()
				if err := preview.KeyDown(sftpWindowPrimaryModifier()); err != nil {
					t.Fatal(err)
				}
				dualClickID(t, preview, rowID(name))
				if err := preview.KeyUp(sftpWindowPrimaryModifier()); err != nil {
					t.Fatal(err)
				}
				if view.rename != nil || folder.rows[sftpRowNameIndex(folder.rows, name)].selected {
					t.Fatal("the primary modifier did not deselect the file")
				}
				dualClickID(t, preview, rowID(name))
				row := dualHit(t, preview, rowID(name))
				x, y := row.X+60, row.Y+row.Height/2
				if err := preview.Press(x, y); err != nil {
					t.Fatal(err)
				}
				if err := preview.Move(x+24, y); err != nil {
					t.Fatal(err)
				}
				if window == nil && !view.panelDrag.state.Dragging() || window != nil && !window.drag.active {
					t.Fatal("the selected file did not start dragging")
				}
				// Returning to the press point still completes a drag, not a click.
				if err := preview.Move(x, y); err != nil {
					t.Fatal(err)
				}
				if err := preview.Release(x, y); err != nil {
					t.Fatal(err)
				}
				if view.rename != nil {
					t.Fatal("releasing a drag opened the rename field")
				}
				if err := preview.Press(x, y); err != nil {
					t.Fatal(err)
				}
				if view.rename != nil {
					t.Fatal("a press should leave the selected file available for dragging")
				}
				if err := preview.Release(x, y); err != nil {
					t.Fatal(err)
				}
				rest()
				if view.rename == nil || view.rename.original != name || view.rename.local != local || preview.Snapshot().Focused != hitSFTPInlineRename {
					t.Fatalf("clicking the selected file did not focus its name: edit=%+v focus=%v", view.rename, preview.Snapshot().Focused)
				}
				screenshot("sftp-selected-rename-inline-editor.png")
				if err := preview.Type("renamed"); err != nil {
					t.Fatal(err)
				}
				if view.rename.editor.String() != "renamed.txt" {
					t.Fatalf("typing did not preserve the extension: %q", view.rename.editor.String())
				}
				key(gfx.KeyEnter)
				wait(func() bool { return !view.busy && !view.localBusy && sftpRowNameIndex(folder.rows, "renamed.txt") >= 0 })
				if local {
					if _, err := os.Stat(filepath.Join(folder.path, "renamed.txt")); err != nil {
						t.Fatal(err)
					}
				}
				dualClickID(t, preview, rowID("renamed.txt"))
				rest()
				if view.rename == nil {
					t.Fatal("the renamed file cannot be edited again")
				}
				field := dualHit(t, preview, hitSFTPInlineRename)
				if err := preview.DoubleClick(field.X+20, field.Y+field.Height/2); err != nil {
					t.Fatal(err)
				}
				if view.rename == nil || view.busy {
					t.Fatal("a new double click inside the editor should select text")
				}
				key(gfx.KeyEscape)
				if view.rename != nil {
					t.Fatal("Escape kept the rename field open")
				}

				// The first release of a double click on an already selected row
				// may expose the name field under the second press. It still opens
				// the directory, using the OS's double-click count.
				dualClickID(t, preview, rowID(directory))
				row = dualHit(t, preview, rowID(directory))
				destination := joinSFTPPath(local, folder.path, directory)
				if err := preview.DoubleClick(row.X+60, row.Y+row.Height/2); err != nil {
					t.Fatal(err)
				}
				wait(func() bool { return !view.busy && folder.path == destination })
				if view.rename != nil {
					t.Fatal("double-clicking a selected directory left a rename draft")
				}
			})
		}
	}
}
