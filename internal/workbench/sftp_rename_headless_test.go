//go:build darwin || linux || windows

package workbench

import (
	"errors"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/sftpclient"
)

func TestSFTPInlineRenameThroughTheFileLists(t *testing.T) {
	for _, mode := range []string{"sidebar", "window", "tab"} {
		t.Run(mode, func(t *testing.T) {
			var state *State
			var view *sftpView
			var remote *workbenchSFTPRemote
			var window *sftpWindow
			var session *Session
			var preview *headless.Session
			switch mode {
			case "sidebar":
				state, session, _, remote = openTestSFTP(t)
				view = session.files
			case "window":
				var host *sftpNativeHost
				state, window, remote, host, _ = dualSFTPFixture(t, 1.5)
				view, preview = window.view, host.windows[0].view
			case "tab":
				state, _, window, remote, _ = openSFTPTabFixture(t)
				view = window.view
			}
			if preview == nil {
				var err error
				preview, err = headless.Open(state.WindowConfig(app.Config{
					Title: "Inline rename", Width: 1400, Height: 850, Tree: Tree(),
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
				defer preview.Close()
			}
			key := func(key gfx.Key) {
				t.Helper()
				if err := preview.Driver().Key(key, 0); err != nil {
					t.Fatal(err)
				}
			}
			rest := func() {
				t.Helper()
				if err := preview.Rest(); err != nil {
					t.Fatal(err)
				}
			}
			local := false
			rowID := func(name string) gfx.ID {
				t.Helper()
				if window != nil {
					return dualRow(t, window, local, name)
				}
				folder := view.active()
				return sftpListRowID(t, folder, sftpRowNameIndex(folder.rows, name))
			}
			begin := func(name string) {
				t.Helper()
				if err := preview.Driver().Paint(); err != nil {
					t.Fatal(err)
				}
				dualClickID(t, preview, rowID(name))
				key(gfx.KeyF2)
				rest()
				if view.dialog != sftpDialogNone || view.rename == nil || preview.Snapshot().Focused != hitSFTPInlineRename {
					t.Fatalf("did not focus the inline editor: focus=%v edit=%t", preview.Snapshot().Focused, view.rename != nil)
				}
				field, row := dualHit(t, preview, hitSFTPInlineRename), dualHit(t, preview, rowID(name))
				if field.X <= row.X || field.Y < row.Y || field.Y+field.Height > row.Y+row.Height {
					t.Fatalf("input is outside the file name row: %v within %v", field, row)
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
			rest()

			begin("notes.txt")
			if err := preview.Type("改名"); err != nil {
				t.Fatal(err)
			}
			if got := view.rename.editor.String(); got != "改名.txt" {
				t.Fatalf("typing should replace only the name stem: %q", got)
			}
			key(gfx.KeyEscape)
			if view.rename != nil || view.busy || sftpRowNameIndex(view.rows, "notes.txt") < 0 {
				t.Fatal("Escape did not discard the edit")
			}

			begin("notes.txt")
			key(gfx.KeyEnd)
			if err := preview.Type(strings.Repeat("-long", 32) + "-末尾"); err != nil {
				t.Fatal(err)
			}
			nameLine := func() (gfx.Text, float32) {
				t.Helper()
				rest()
				snapshot := preview.Snapshot()
				for i, line := range snapshot.Texts {
					if line.Value == view.rename.editor.String() {
						return line, snapshot.TextWidths[i]
					}
				}
				t.Fatal("rename text was not painted")
				return gfx.Text{}, 0
			}
			field := dualHit(t, preview, hitSFTPInlineRename)
			line, width := nameLine()
			tail := line.Bounds.X + width
			right := field.X + field.Width
			if !line.HasClip || line.Bounds.X >= field.X || tail > right+0.5 || tail < right-2 {
				t.Fatalf("end of the filename is not visible: origin=%v end=%v field=%+v", line.Bounds.X, tail, field)
			}
			// Coordinate-based text placement in the headless runtime uses the
			// same published text bounds the desktop uses for mouse selection.
			x, y := field.X+field.Width/2, field.Y+field.Height/2
			if err := preview.Driver().TouchDown(1, x, y); err != nil {
				t.Fatal(err)
			}
			if err := preview.Driver().TouchUp(1, x, y); err != nil {
				t.Fatal(err)
			}
			if caret, length := view.rename.editor.Caret(), view.rename.editor.RuneCount(); caret <= length/2 || caret >= length {
				t.Fatalf("press in the scrolled name placed caret at %d in %d runes", caret, length)
			}
			key(gfx.KeyHome)
			line, _ = nameLine()
			if line.Bounds.X != field.X {
				t.Fatalf("Home did not reveal the start of the filename: origin=%v field=%+v", line.Bounds.X, field)
			}
			key(gfx.KeyEscape)

			begin("notes.txt")
			if err := preview.Type("discard"); err != nil {
				t.Fatal(err)
			}
			dualClickID(t, preview, rowID("docs"))
			rest()
			if view.rename != nil || view.busy {
				t.Fatal("clicking another row submitted or kept an inactive draft")
			}

			begin("notes.txt")
			remote.mu.Lock()
			remote.renameErrAt = map[string]error{"/home/test/notes.txt": errors.New("rename refused by server")}
			remote.mu.Unlock()
			if err := preview.Type("denied"); err != nil {
				t.Fatal(err)
			}
			key(gfx.KeyEnter)
			wait(func() bool { return !view.busy && strings.Contains(view.errorText, "rename refused by server") })
			if sftpRowNameIndex(view.rows, "notes.txt") < 0 {
				t.Fatal("server error removed the original row")
			}

			begin("notes.txt")
			remote.mu.Lock()
			remote.renameErrAt = nil
			remote.putEntryLocked("/home/test", workbenchFileInfo{name: "middle.txt"})
			remote.mu.Unlock()
			if err := preview.Compose("改名"); err != nil {
				t.Fatal(err)
			}
			key(gfx.KeyEnter)
			if view.rename == nil || view.busy {
				t.Fatal("Enter submitted the name before the input method committed it")
			}
			view.rename.editor.Unmark()
			if got := view.rename.editor.String(); got != "改名.txt" {
				t.Fatalf("input method changed the extension or left the old stem: %q", got)
			}
			key(gfx.KeyEnter)
			wait(func() bool { return !view.busy && sftpRowNameIndex(view.rows, "改名.txt") >= 0 })
			if count, entry := selectedSFTP(view); count != 1 || entry.Name != "改名.txt" {
				t.Fatalf("the renamed file was not kept selected: %d, %q", count, entry.Name)
			}
			if view.operation != sftpclient.OperationList || view.rename != nil {
				t.Fatal("rename did not refresh the list and end the edit")
			}
			toasts := state.fileNotices.items
			if window != nil {
				toasts = window.notices.items
			}
			if len(toasts) < 2 || toasts[len(toasts)-2].kind != components.ToastError ||
				toasts[len(toasts)-1].kind != components.ToastSuccess {
				t.Fatalf("expected a failure followed by a success toast: %+v", toasts)
			}

			section := state.activeSection
			state.activeSection = sectionSettings
			state.Click(hitSettingsSFTPRenameOnClick)
			state.activeSection = section
			begin("改名.txt")
			if err := preview.Compose("composing"); err != nil {
				t.Fatal(err)
			}
			dualClickID(t, preview, rowID("docs"))
			rest()
			if view.rename == nil || view.busy || preview.Snapshot().Focused != hitSFTPInlineRename {
				t.Fatal("clicking outside submitted or discarded an unfinished composition")
			}
			view.rename.editor.Unmark()
			key(gfx.KeyEscape)
			begin("改名.txt")
			if err := preview.Type("clicked"); err != nil {
				t.Fatal(err)
			}
			dualClickID(t, preview, rowID("docs"))
			wait(func() bool { return !view.busy })
			if sftpRowNameIndex(view.rows, "clicked.txt") < 0 || sftpRowNameIndex(view.rows, "改名.txt") >= 0 {
				t.Fatal("clicking outside with click-to-confirm enabled did not rename the file")
			}
			if count, selected := selectedSFTP(view); count != 1 || selected.Name != "docs" {
				t.Fatalf("remote rename replaced the clicked selection with %d items, %q", count, selected.Name)
			}
			begin("clicked.txt")
			if err := preview.Type("zzz"); err != nil {
				t.Fatal(err)
			}
			before := sftpRowNameIndex(view.rows, "middle.txt")
			dualClickID(t, preview, rowID("middle.txt"))
			wait(func() bool { return !view.busy && sftpRowNameIndex(view.rows, "zzz.txt") >= 0 })
			if count, selected := selectedSFTP(view); count != 1 || selected.Name != "middle.txt" || sftpRowNameIndex(view.rows, "middle.txt") == before {
				t.Fatal("remote rename lost the clicked file when sorting moved it")
			}

			local = true
			dir := localFixture(t)
			if window == nil {
				openLocalPane(t, state, session, dir)
			} else {
				if err := state.listLocal(view, dir); err != nil {
					t.Fatal(err)
				}
			}
			begin("report.txt")
			if err := preview.Type("zzz"); err != nil {
				t.Fatal(err)
			}
			// Renaming report.txt to zzz.txt moves Zeta.txt into the previous
			// row. The click still names Zeta.txt after the list is sorted.
			before = sftpRowNameIndex(view.lfolder.rows, "Zeta.txt")
			dualClickID(t, preview, rowID("Zeta.txt"))
			rest()
			if sftpRowNameIndex(view.lfolder.rows, "Zeta.txt") == before || !localRowSelected(view, "Zeta.txt") || localRowSelected(view, "zzz.txt") {
				t.Fatal("local rename selected the new occupant of the clicked row")
			}
		})
	}
}
