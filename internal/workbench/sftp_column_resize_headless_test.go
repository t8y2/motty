//go:build darwin || linux || windows

package workbench

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/keymap"
	"motty/internal/i18n"
	"motty/internal/workspace"
)

func openSFTPColumnPreview(t *testing.T, state *State) *headless.Session {
	t.Helper()
	view, err := headless.Open(state.WindowConfig(app.Config{
		Title: "Motty SFTP columns", Width: 1400, Height: 900, Tree: Tree(),
		Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key, OnShortcut: state.Shortcut, OnScroll: state.Scroll, OnResize: state.Resize,
		TextInput: func(context app.TextInputContext) *app.TextInput {
			if input := state.SFTPInput(context); input != nil {
				return input
			}
			if editor := state.EditorFor(context.ID); editor != nil {
				return &app.TextInput{Editor: editor}
			}
			return nil
		},
	}), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(view.Close)
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	return view
}

func clickSFTPListBackground(t *testing.T, view *headless.Session) {
	t.Helper()
	background, ok := hitByIDSnapshot(view.Snapshot().Hits, hitSFTPListBackground)
	if !ok {
		t.Fatal("file list background is not painted")
	}
	x := background.Bounds.X + background.Bounds.Width/2
	// The bottom strip belongs to the list's scrollbars once extra columns
	// overflow; click the empty area below the two fixture rows instead.
	y := background.Bounds.Y + background.Bounds.Height/2
	if err := view.Driver().Click(x, y); err != nil {
		t.Fatal(err)
	}
	if focused := view.Snapshot().Focused; focused != hitSFTPListBackground {
		t.Fatalf("clicking list blank space focused %v, want list background", focused)
	}
}

func TestSFTPSelectAllFromListBackground(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := openSFTPColumnPreview(t, state)
	clickSFTPListBackground(t, view)

	if handled, err := view.Driver().ShortcutChord(keymap.Primary, 'a'); !handled || err != nil {
		t.Fatalf("Primary+A from list background: handled=%v err=%v", handled, err)
	}
	folder := session.files.active()
	if got, want := folder.selection.Len(), len(folder.shownRows()); got != want {
		t.Fatalf("Primary+A from list background selected %d of %d rows", got, want)
	}
}

func TestSFTPCustomFindBindingOverridesListSelectAll(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	folder := session.files.active()
	view := openSFTPColumnPreview(t, state)
	clickSFTPListBackground(t, view)
	folder.selectRow(0, 0)
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}

	if !state.shortcuts.unbind(shortcutSelectAll) {
		t.Fatal("could not unbind Select All for the custom binding")
	}
	custom := keymap.Chord{Modifiers: keymap.Primary, Char: 'a'}
	if _, ok := state.shortcuts.bind(shortcutFind, custom); !ok {
		t.Fatal("could not bind Primary+A to Find")
	}
	if handled, err := view.Driver().ShortcutChord(keymap.Primary, 'a'); !handled || err != nil {
		t.Fatalf("custom Find binding from list background: handled=%v err=%v", handled, err)
	}
	if !folder.filterOpen {
		t.Fatal("Primary+A did not run the custom Find binding")
	}
	if got := folder.selection.Len(); got != 1 {
		t.Fatalf("custom Find binding changed the file selection to %d rows", got)
	}
}

func TestSFTPBackgroundMenuLocateTerminalFromRightClick(t *testing.T) {
	state, session, fake, _ := openTestSFTP(t)
	state.setLanguage(i18n.Chinese)
	shell := fake.shell(t)
	shell.say("tester@prod:~$ ")
	state.Wake()
	preview := openSFTPColumnPreview(t, state)
	list, ok := hitByIDSnapshot(preview.Snapshot().Hits, hitSFTPListBackground)
	if !ok {
		t.Fatal("file list background is not painted")
	}
	if err := preview.RightClick(list.Bounds.X+100, 400); err != nil {
		t.Fatal(err)
	}
	if err := preview.Rest(); err != nil {
		t.Fatal(err)
	}
	row, ok := snapshotMenuHit(preview, state.messages.Tools.FilesLocateTerminal)
	if !ok || row.Disabled {
		t.Fatalf("remote list context menu did not offer locate: %+v, present %v", row, ok)
	}
	if filename := os.Getenv("MOTTY_SFTP_MENU_SCREENSHOT"); filename != "" {
		if err := preview.Screenshot(filename); err != nil {
			t.Fatal(err)
		}
	}
	session.term.send([]byte("unfinished"))
	before := folderSyncInput(shell)
	if err := preview.Click(row.Bounds.X+row.Bounds.Width/2, row.Bounds.Y+row.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if state.sftpMenu.open || session.files.terminalPath != "" {
		t.Fatalf("unsafe prompt should close the menu and skip locate: menu=%v target=%q", state.sftpMenu.open, session.files.terminalPath)
	}
	if got := folderSyncInput(shell); got != before {
		t.Fatalf("unsafe prompt received %q, before %q", got, before)
	}
}

func TestSFTPPanelDetailHeadersFitLargeText(t *testing.T) {
	for _, lang := range []i18n.Language{i18n.English, i18n.Russian} {
		for _, width := range []float32{workspace.DefaultContextWidth, 540, workspace.MaxContextWidth} {
			t.Run(fmt.Sprintf("%s/%g", lang, width), func(t *testing.T) {
				state, session, _, _ := openTestSFTP(t)
				state.setLanguage(lang)
				defer state.setInterfaceTextSize(state.interfaceTextSize)
				state.setInterfaceTextSize(interfaceTextSizeMax)
				setSFTPTestPanelWidth(t, state, width)
				view := openSFTPColumnPreview(t, state)
				panel := &state.chrome.sftpPanel
				widths := panel.columnWidths
				for _, key := range []sftpColumnKey{sftpColumnOwner, sftpColumnGroup, sftpColumnPermissions} {
					label := state.sftpColumnHeaderLabel(key)
					for _, suffix := range []string{"", " ↑", " ↓"} {
						if suffix != "" {
							state.Click(hitSFTPColumnList.At(int(key)))
						}
						// Scroll past Name to expose the automatic detail columns.
						session.files.active().scrollX = widths[sftpColumnName]
						if err := view.Frame(); err != nil {
							t.Fatal(err)
						}
						if err := view.Expect("text", label+suffix); err != nil {
							t.Error(err)
						}
						if panel.columnWidths != widths {
							t.Fatalf("sorting by %q changed widths from %v to %v", label, widths, panel.columnWidths)
						}
					}
				}
			})
		}
	}
}

func TestSFTPPanelNameDividerResizesAndFitsWhileOverflowing(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	long := strings.Repeat("long-segment-", 6) + "report.tar.gz"
	remote.mu.Lock()
	remote.entries["/home/test"] = append(remote.entries["/home/test"],
		workbenchFileInfo{name: long, size: 1, mode: 0o644, when: time.Unix(1_700_000_300, 0)})
	remote.mu.Unlock()
	state.Click(hitSFTPRefresh)
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && len(view.rows) == 3 })
	state.sftpColumns = restoreSFTPColumnPreferences("name,size,modified,owner,group,permissions")

	view := openSFTPColumnPreview(t, state)
	panel := &state.chrome.sftpPanel
	beforeWidths := panel.columnWidths
	if beforeWidths[sftpColumnName] != sftpColumnMinName || state.sftpColumnTotalWidth(beforeWidths, 0) <= panel.columnArea.Width {
		t.Fatalf("precondition failed: widths=%+v total=%v area=%v", beforeWidths, state.sftpColumnTotalWidth(beforeWidths, 0), panel.columnArea.Width)
	}

	divider, ok := hitByIDSnapshot(view.Snapshot().Hits, hitSFTPPanelColumnDivider.At(0))
	if !ok {
		t.Fatal("the name divider was not painted")
	}
	x, y := divider.Bounds.X+divider.Bounds.Width/2, divider.Bounds.Y+divider.Bounds.Height/2
	if err := view.Driver().Press(x, y, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if err := view.Driver().Move(x+80, y); err != nil {
		t.Fatal(err)
	}
	if err := view.Driver().Release(x+80, y, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	dragged := panel.columnWidths
	if dragged[sftpColumnName] < beforeWidths[sftpColumnName]+78 || dragged[sftpColumnName] > beforeWidths[sftpColumnName]+82 {
		t.Fatalf("dragging name divider right while overflowing left name=%v, want about %v", dragged[sftpColumnName], beforeWidths[sftpColumnName]+80)
	}
	if dragged[sftpColumnSize] != beforeWidths[sftpColumnSize] {
		t.Fatalf("size changed during overflow drag: got %v, want %v", dragged[sftpColumnSize], beforeWidths[sftpColumnSize])
	}

	// Double-clicking the Name divider should fit the long filename and persist
	// across subsequent repaints.
	divider, ok = hitByIDSnapshot(view.Snapshot().Hits, hitSFTPPanelColumnDivider.At(0))
	if !ok {
		t.Fatal("the name divider disappeared after dragging")
	}
	x, y = divider.Bounds.X+divider.Bounds.Width/2, divider.Bounds.Y+divider.Bounds.Height/2
	if err := view.DoubleClick(x, y); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	// Trigger another repaint after the fit frame to ensure the width persists.
	if err := view.Move(x+1, y); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	fitted := panel.columnWidths
	if fitted[sftpColumnName] <= dragged[sftpColumnName] {
		t.Fatalf("double-clicking name divider did not fit long filename: got %v, want > %v", fitted[sftpColumnName], dragged[sftpColumnName])
	}
	if fitted[sftpColumnSize] != beforeWidths[sftpColumnSize] {
		t.Fatalf("size changed during overflow double-click fit: got %v, want %v", fitted[sftpColumnSize], beforeWidths[sftpColumnSize])
	}
}

func TestSFTPColumnNarrowedDateRetainsTime(t *testing.T) {
	state, w, _, host, _ := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	state.sftpColumns = restoreSFTPColumnPreferences("name,modified,size")
	if err := view.Driver().Resize(1440, 720); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	full := w.testRemoteView().rows[0].columnText(sftpColumnModified)
	if !slices.Contains(view.Texts(), full) {
		t.Fatalf("missing unmodified date %q", full)
	}
	fitted := w.ui.columnWidths[1][sftpColumnModified]
	divider, ok := hitByIDSnapshot(view.Snapshot().Hits, sftpWindowColumnDividers.At(int(sftpColumnCount-1)+1))
	if !ok {
		t.Fatal("missing divider between Modified and Size")
	}
	x, y := divider.Bounds.X+divider.Bounds.Width/2, divider.Bounds.Y+divider.Bounds.Height/2
	if err := view.Driver().Press(x, y, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	x -= fitted * 0.2
	if err := view.Driver().Move(x, y); err != nil {
		t.Fatal(err)
	}
	if err := view.Driver().Release(x, y, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	dragged := w.ui.columnWidths[1][sftpColumnModified]
	if !slices.Contains(view.Texts(), full[5:]) {
		t.Fatalf("narrowed date column should show %q", full[5:])
	}
	captureSFTPReviewFrame(t, view, "sftp-modified-dragged.png")

	toggleSize := hitSFTPColumnSettingsToggles.At(int(sftpColumnSize))
	state.clickSFTPColumnSettings(toggleSize)
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	captureSFTPReviewFrame(t, view, "sftp-modified-fixed.png")
	if w.ui.panes[1].columnsResizable() {
		t.Fatal("Name and Modified should have no resize handles")
	}
	if got := w.ui.columnWidths[1][sftpColumnModified]; got != fitted || !slices.Contains(view.Texts(), full) {
		t.Errorf("after hiding Size, Modified width = %v, want %v to show %q", got, fitted, full)
	}
	state.clickSFTPColumnSettings(toggleSize)
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	if got := w.ui.columnWidths[1][sftpColumnModified]; got != dragged || !slices.Contains(view.Texts(), full[5:]) {
		t.Errorf("after restoring Size, Modified width = %v, want dragged width %v", got, dragged)
	}
}

func TestSFTPColumnFixedPanelIgnoresPendingFit(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	setSFTPTestPanelWidth(t, state, workspace.MaxContextWidth)
	state.sftpColumns = restoreSFTPColumnPreferences("name,modified")
	view := openSFTPColumnPreview(t, state)
	panel := &state.chrome.sftpPanel
	fitted := panel.columnWidths
	// A double click can be queued just before the layout loses its handles.
	session.files.columnFitPending, session.files.columnFitDivider = true, 0
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	if session.files.columnFitPending || state.sftpColumnWidthsChosen || panel.columnWidths != fitted {
		t.Fatalf("pending fit changed fixed panel widths from %v to %v", fitted, panel.columnWidths)
	}
}

func TestSFTPWindowResolvesColumnsPerPane(t *testing.T) {
	state, w, _, host, _ := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	if err := view.Driver().Resize(1440, 720); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	for _, key := range []sftpColumnKey{sftpColumnOwner, sftpColumnGroup, sftpColumnPermissions} {
		if _, ok := hitByIDSnapshot(view.Snapshot().Hits, sftpWindowSortHits[0].At(int(key))); ok {
			t.Fatalf("local pane shows auto-filled column %v", key)
		}
		if _, ok := hitByIDSnapshot(view.Snapshot().Hits, sftpWindowSortHits[1].At(int(key))); !ok {
			t.Fatalf("remote pane is missing auto-filled column %v", key)
		}
	}
	texts := view.Texts()
	if !slices.Contains(texts, "drwxr-xr-x") {
		t.Fatal("symbolic directory permissions are truncated or missing")
	}
	for _, row := range w.testRemoteView().rows {
		modified := row.columnText(sftpColumnModified)
		if !slices.Contains(texts, modified) {
			t.Fatalf("full modified timestamp %q is truncated or missing", modified)
		}
		permissions := row.columnText(sftpColumnPermissions)
		if !slices.Contains(texts, permissions) {
			t.Fatalf("symbolic permissions %q are truncated or missing", permissions)
		}
	}
	w.click(sftpWindowSortHits[1].At(int(sftpColumnOwner)))
	if tab := w.visibleTabOn(1); tab.sort.column != int(sftpColumnOwner) {
		t.Fatalf("sorted by %v, want Owner", tab.sort.column)
	}
	captureSFTPReviewFrame(t, view, "independent-sftp-window.png")

	for key := sftpColumnSize; key < sftpColumnCount; key++ {
		state.clickSFTPColumnSettings(hitSFTPColumnSettingsToggles.At(int(key)))
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	for side, pane := range w.ui.panes {
		if pane.columns.visibleOptional() != 0 {
			t.Fatalf("pane %d shows columns %s after setting Name only", side, pane.columns)
		}
	}
}

func TestSFTPWindowNameDividerResizesAndFitsWhileOverflowing(t *testing.T) {
	state, w, remote, host, _ := dualSFTPFixture(t, 1)
	long := strings.Repeat("long-segment-", 6) + "archive.tar.gz"
	remote.mu.Lock()
	remote.entries["/home/test"] = append(remote.entries["/home/test"],
		workbenchFileInfo{name: long, size: 1, mode: 0o644, when: time.Unix(1_700_000_300, 0)})
	remote.mu.Unlock()
	w.navigate(false, "/home/test")
	view := host.windows[0].view
	dualWait(t, state, w, view, func() bool { return len(w.testRemoteView().rows) == 3 })
	state.sftpColumns = restoreSFTPColumnPreferences("name,size,modified,owner,group,permissions")
	if err := view.Driver().Resize(900, 600); err != nil {
		t.Fatal(err)
	}
	w.invalidate()
	if err := view.Driver().Pump(); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}

	const remoteSide = 1
	beforeWidths := w.ui.columnWidths[remoteSide]
	if beforeWidths[sftpColumnName] != sftpColumnMinName || state.sftpColumnTotalWidth(beforeWidths, sftpColumnNameGap) <= w.ui.columnArea[remoteSide].Width {
		t.Fatalf("precondition failed: widths=%+v total=%v area=%v", beforeWidths, state.sftpColumnTotalWidth(beforeWidths, sftpColumnNameGap), w.ui.columnArea[remoteSide].Width)
	}

	dividerID := sftpWindowColumnDividers.At(remoteSide*int(sftpColumnCount-1) + 0)
	divider, ok := hitByIDSnapshot(view.Snapshot().Hits, dividerID)
	if !ok {
		t.Fatal("the window name divider was not painted")
	}
	x, y := divider.Bounds.X+divider.Bounds.Width/2, divider.Bounds.Y+divider.Bounds.Height/2
	if err := view.Driver().Press(x, y, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if err := view.Driver().Move(x+70, y); err != nil {
		t.Fatal(err)
	}
	if err := view.Driver().Release(x+70, y, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	dragged := w.ui.columnWidths[remoteSide]
	if dragged[sftpColumnName] < beforeWidths[sftpColumnName]+68 || dragged[sftpColumnName] > beforeWidths[sftpColumnName]+72 {
		t.Fatalf("dragging window name divider right left name=%v, want about %v", dragged[sftpColumnName], beforeWidths[sftpColumnName]+70)
	}
	if dragged[sftpColumnSize] != beforeWidths[sftpColumnSize] {
		t.Fatalf("window size changed during overflow drag: got %v, want %v", dragged[sftpColumnSize], beforeWidths[sftpColumnSize])
	}

	divider, ok = hitByIDSnapshot(view.Snapshot().Hits, dividerID)
	if !ok {
		t.Fatal("the window name divider disappeared after dragging")
	}
	x, y = divider.Bounds.X+divider.Bounds.Width/2, divider.Bounds.Y+divider.Bounds.Height/2
	if err := view.DoubleClick(x, y); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	// Trigger another repaint after the fit frame to ensure the width persists.
	if err := view.Move(x+1, y); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	fitted := w.ui.columnWidths[remoteSide]
	if fitted[sftpColumnName] <= dragged[sftpColumnName] {
		t.Fatalf("double-clicking window name divider did not fit long filename: got %v, want > %v", fitted[sftpColumnName], dragged[sftpColumnName])
	}
	if fitted[sftpColumnSize] != beforeWidths[sftpColumnSize] {
		t.Fatalf("window size changed during overflow double-click fit: got %v, want %v", fitted[sftpColumnSize], beforeWidths[sftpColumnSize])
	}
}
