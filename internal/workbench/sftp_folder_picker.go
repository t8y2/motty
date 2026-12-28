package workbench

import (
	"path"
	"sort"
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/sftpclient"
)

// sftpFolderPicker is the destination browser a Move dialog opens. Its listing
// comes from the panel's worker under a private ListID space, so browsing a
// destination never moves the panel's own navigation, selection or listing
// cache.
type sftpFolderPicker struct {
	returnTo     sftpDialogKind
	path         string
	crumbs       []sftpCrumb
	rows         []sftpclient.Entry
	rowsRevision uint64
	list         ui.ListState
	// rowsScope is the identity scope the List named its rows in, for the
	// keyboard and for tests; it is captured as the rows are declared.
	rowsScope gfx.Scope
	// request numbers this picker's listings; listID is request in the picker's
	// ID space. Older or abandoned results are consumed by their ID and ignored.
	request uint64
	listID  uint64
	loading bool
	err     string
	// focusList asks the next paint that shows rows to put the keyboard on the
	// first one, so the picker opens ready to browse. selectFirst chooses that
	// row once the List knows how many rows it has.
	focusList   bool
	selectFirst bool
}

const (
	// sftpFolderDialogWidth is the width every file dialog uses.
	sftpFolderDialogWidth = 520
	// The picker's body: a path row and the folder list under it. Loading,
	// empty and error states take the list's own room, so the dialog keeps one
	// height throughout.
	sftpFolderPickerPathHeight = 32
	sftpFolderPickerListHeight = 240
)

// sftpFolderPickerBodyHeight is the pinned body height of the picker.
func sftpFolderPickerBodyHeight() float32 {
	return sftpFolderPickerPathHeight + 8 + sftpFolderPickerListHeight
}

// declareSFTPFolderPickerBody lays out the destination browser: the folder it
// is showing, its subfolders, and the line that explains an empty or failed
// listing.
func (state *State) declareSFTPFolderPickerBody(view *sftpView) {
	picker := &view.picker
	ui.Column().Fill().Gap(8).Children(func() {
		state.declareSFTPFolderPickerPath(view)
		if len(picker.rows) > 0 {
			label := state.messages.SFTPPickFolderTitle
			input := struct {
				Listing         uint64
				Encoding, Label string
			}{picker.rowsRevision, view.filenameEncoding, label}
			ui.MemoOn(input, func() {
				ui.List(&picker.list, len(picker.rows), func(row ui.ListRow) {
					state.declareSFTPFolderPickerRow(view, row)
				}).Fill().Scrollbars().Label(label)
			}).Grow(1).Basis(0).MinHeight(0).FillWidth()
			if picker.selectFirst {
				// Select after the declaration: before it the List has no rows
				// and would clear the choice instead of making row 0 current.
				picker.selectFirst = false
				picker.list.Select(0)
				picker.list.ScrollTo(0, ui.ListStart)
			}
			if picker.focusList {
				picker.focusList = false
				if id := picker.list.RowID(0); !id.IsZero() {
					ui.Canvas().RequestFocusOnce(id)
				}
			}
			if index, ok := picker.list.Submitted(); ok {
				state.after(func() { state.enterSFTPFolderPicker(view, index) })
			}
		} else {
			state.declareSFTPFolderPickerNotice(view)
		}
	})
}

// declareSFTPFolderPickerPath declares the Up button and the breadcrumbs of the
// folder on show. Only the crumbs that fit are drawn; the rest fold into an
// ellipsis at the head of the row.
func (state *State) declareSFTPFolderPickerPath(view *sftpView) {
	picker := &view.picker
	m := state.messages
	theme := ui.PageTheme()
	atRoot := picker.path == "/" || picker.path == ""
	width := float32(sftpFolderDialogWidth)
	if body := dialogContentRect(ui.Canvas(), *theme, view.dialogViewport, sftpFolderDialogWidth, "", sftpFolderPickerBodyHeight()).Body; body.Width > 0 {
		width = body.Width
	}
	const size, separator = float32(13), float32(22)
	// Room for the Up button and the gap after it.
	width -= 28 + 6
	first := 0
	total := float32(0)
	for index := len(picker.crumbs) - 1; index >= 0; index-- {
		label := view.displayFilename(picker.crumbs[index].label)
		next := total + ui.Canvas().TextWidth(label, size) + separator
		if index < len(picker.crumbs)-1 && next > width-2*separator {
			first = index + 1
			break
		}
		total = next
	}
	ui.Row().Height(sftpFolderPickerPathHeight).Shrink(0).FillWidth().Gap(6).Items(ui.Center).Clip().Children(func() {
		upLabel := m.SFTPPickFolderUp
		ui.Button(upLabel).Icon(lucideIcons[iconArrowUp]).IconOnly().Ghost().Size(28, 28).
			Hit(hitSFTPPickerUp, upLabel).Shrink(0).Disabled(atRoot)
		ui.Row().Grow(1).Gap(6).Items(ui.Center).Clip().Children(func() {
			if first > 0 {
				ui.Icon(lucideIcons[iconEllipsis]).Size(16, 16).Shrink(0).Color(theme.MutedForeground)
			}
			for index := first; index < len(picker.crumbs); index++ {
				if index > first || first > 0 {
					ui.Icon(lucideIcons[iconChevronRight]).Size(size, size).Shrink(0).Color(theme.MutedForeground)
				}
				label := view.displayFilename(picker.crumbs[index].label)
				if index == len(picker.crumbs)-1 {
					ui.Text(label).FontSize(size).Color(theme.Foreground).Ellipsis()
					continue
				}
				ui.Text(label).FontSize(size).Color(theme.MutedForeground).Ellipsis().
					HitWith(hitSFTPPickerCrumbs.At(index), label, gfx.HitOptions{Role: gfx.RoleLink})
			}
		})
	})
}

// declareSFTPFolderPickerRow declares one subfolder. A click chooses it, and a
// double click or Enter submits it to the List, which the body turns into
// navigation after the paint.
func (state *State) declareSFTPFolderPickerRow(view *sftpView, row ui.ListRow) {
	picker := &view.picker
	if picker.rowsScope != row.ID.Scope() {
		picker.rowsScope = row.ID.Scope()
	}
	name := view.displayFilename(picker.rows[row.Index].Name)
	row.Element.Height(32).Radius(cornerPx(4)).PadX(8).Gap(8).Items(ui.Center).Label(name)
	if row.Current() {
		row.Element.Background(state.pal.accentSoft)
	}
	row.Element.Children(func() {
		ui.Icon(lucideIcons[iconFolderOpen]).Size(16, 16).Shrink(0).Color(state.pal.muted)
		ui.Text(name).FontSize(ui.PageTheme().Metrics.FontSizeM).Color(state.pal.text).Ellipsis().Grow(1)
	})
}

// declareSFTPFolderPickerNotice fills the list's room while there is nothing
// to list: the read in progress, an empty folder, or why the read failed.
func (state *State) declareSFTPFolderPickerNotice(view *sftpView) {
	picker := &view.picker
	theme := ui.PageTheme()
	status, color := state.messages.SFTPPickFolderEmpty, state.pal.muted
	switch {
	case picker.err != "":
		status, color = picker.err, state.pal.danger
	case picker.loading:
		status = state.messages.SFTPLoading
	}
	ui.Column().Grow(1).Basis(0).MinHeight(0).FillWidth().
		Justify(ui.Center).Items(ui.Center).PadSides(12, 12, 0, 0).Children(func() {
		ui.Text(status).FontSize(theme.Metrics.FontSizeS).Color(color).Ellipsis()
	})
}

// sftpFolderPickerRequestBit separates picker listings from the panel's own
// (small, shared navigationID) request numbers. The directory tree keeps
// 1<<63, so the picker takes the next bit.
const sftpFolderPickerRequestBit = 1 << 62

// sftpFolderPickerStart is the folder a Browse press opens: the folder the
// field names, resolved exactly as the dialog's submit resolves it, else the
// panel's folder.
func (state *State) sftpFolderPickerStart(view *sftpView) string {
	start := view.path
	if typed := view.dialogEditor.String(); typed != "" {
		if raw, err := view.remotePathFromInput(typed); err == nil {
			start = sftpRemotePath(view.path, raw)
		}
	}
	return path.Clean(start)
}

// openSFTPFolderPicker swaps the Move dialog for the destination browser. It
// keeps the dialog's editor, selected entries and error untouched: canceling
// the browser must return to exactly what the user had.
func (state *State) openSFTPFolderPicker(view *sftpView) {
	if view.dialog != sftpDialogMove || view.worker == nil {
		return
	}
	picker := &view.picker
	picker.returnTo = view.dialog
	picker.path = state.sftpFolderPickerStart(view)
	picker.crumbs = prepareSFTPCrumbs(picker.crumbs[:0], picker.path)
	picker.rows = picker.rows[:0]
	picker.list = ui.ListState{}
	picker.rowsScope = 0
	picker.loading = false
	picker.err = ""
	picker.focusList = true
	picker.selectFirst = false
	view.dialog = sftpDialogPickFolder
	state.listSFTPFolderPicker(view)
}

// listSFTPFolderPicker asks the panel's worker for the picker's folder. The
// request does not touch view.busy or view.navigation: the panel stays as it is
// behind the dialog.
func (state *State) listSFTPFolderPicker(view *sftpView) {
	picker := &view.picker
	picker.request++
	picker.listID = sftpFolderPickerRequestBit | picker.request
	picker.loading = true
	picker.err = ""
	if view.worker == nil || !view.worker.ListWithID(picker.path, picker.listID) {
		picker.loading = false
		picker.err = state.messages.SFTPUnavailable
	}
}

// acceptSFTPFolderPickerResult applies a picker listing. It reports whether the
// result was the picker's: a late result after cancel is consumed, so it never
// reaches the panel's navigation, cache or prefetch paths.
func (state *State) acceptSFTPFolderPickerResult(view *sftpView, result sftpclient.Result) bool {
	if result.Operation != sftpclient.OperationList || result.Background ||
		result.ListID&sftpFolderPickerRequestBit == 0 {
		return false
	}
	picker := &view.picker
	if view.dialog != sftpDialogPickFolder || result.ListID != picker.listID {
		return true
	}
	picker.loading = false
	picker.err = ""
	if result.Err != nil {
		picker.err = state.formatSFTPError(result.Err)
		return true
	}
	// A destination browser shows hidden folders: ~/.config and the like are
	// ordinary destinations. Links to folders count once the listing resolved
	// them; a broken link or a file is not a destination.
	rows := picker.rows[:0]
	for _, entry := range result.Entries {
		if entry.IsDir() && !entry.LinkBroken {
			rows = append(rows, entry)
		}
	}
	picker.rows = rows
	picker.rowsRevision++
	sort.SliceStable(picker.rows, func(i, j int) bool {
		left, right := strings.ToLower(picker.rows[i].Name), strings.ToLower(picker.rows[j].Name)
		if left == right {
			return picker.rows[i].Name < picker.rows[j].Name
		}
		return left < right
	})
	picker.list.Label = func(i int) string { return view.displayFilename(picker.rows[i].Name) }
	picker.selectFirst = len(picker.rows) > 0
	return true
}

// navigateSFTPFolderPicker shows another folder of the server. Navigation is
// ignored while a listing is in flight, so fast clicks cannot queue requests
// beyond the worker's bound.
func (state *State) navigateSFTPFolderPicker(view *sftpView, directory string) {
	picker := &view.picker
	if view.dialog != sftpDialogPickFolder || picker.loading {
		return
	}
	clean := path.Clean(directory)
	if clean == picker.path {
		return
	}
	picker.path = clean
	picker.crumbs = prepareSFTPCrumbs(picker.crumbs[:0], clean)
	state.listSFTPFolderPicker(view)
}

// enterSFTPFolderPicker opens one row's folder.
func (state *State) enterSFTPFolderPicker(view *sftpView, index int) {
	if index < 0 || index >= len(view.picker.rows) {
		return
	}
	state.navigateSFTPFolderPicker(view, path.Join(view.picker.path, view.picker.rows[index].Name))
}

// chooseSFTPFolder puts the folder on show into the Move dialog's field and
// returns to it.
func (state *State) chooseSFTPFolder(view *sftpView) {
	if view.dialog != sftpDialogPickFolder {
		return
	}
	value := view.displayFilename(view.picker.path)
	editor := &view.dialogEditor
	editor.SetSelection(text.Range{End: editor.RuneCount()})
	editor.Insert(value)
	view.dialogError = ""
	view.dialog = view.picker.returnTo
	state.closeSFTPFolderPicker(view)
}

// cancelSFTPFolder returns to the Move dialog without touching its field.
func (state *State) cancelSFTPFolder(view *sftpView) {
	if view.dialog != sftpDialogPickFolder {
		return
	}
	view.dialog = view.picker.returnTo
	state.closeSFTPFolderPicker(view)
}

// closeSFTPFolderPicker releases the browser's rows and selection. The request
// counter stays, so a result that arrives after closing still carries a picker
// ID and is consumed instead of reaching the panel.
func (state *State) closeSFTPFolderPicker(view *sftpView) {
	picker := &view.picker
	if view.worker != nil {
		view.worker.CancelListing(picker.listID)
	}
	picker.returnTo = sftpDialogNone
	picker.path = ""
	picker.crumbs = picker.crumbs[:0]
	picker.rows = picker.rows[:0]
	picker.list = ui.ListState{}
	picker.rowsScope = 0
	picker.listID = 0
	picker.loading = false
	picker.err = ""
	picker.focusList = false
	picker.selectFirst = false
}

// sftpFolderPickerKey handles the keys the page's List does not own: Escape
// returns to the Move dialog, Backspace and Alt+Up go to the parent folder, and
// Down on the Up button moves the keyboard into the list.
func (state *State) sftpFolderPickerKey(view *sftpView, event gfx.KeyEvent) (gfx.EventResult, bool) {
	if view.dialog != sftpDialogPickFolder || event.Release || event.Repeat {
		return gfx.EventResult{}, false
	}
	picker := &view.picker
	switch event.Key {
	case gfx.KeyEscape:
		state.cancelSFTPFolder(view)
		return gfx.EventResult{Handled: true, Repaint: true}, true
	case gfx.KeyBackspace:
		state.navigateSFTPFolderPicker(view, path.Dir(picker.path))
		return gfx.EventResult{Handled: true, Repaint: true}, true
	case gfx.KeyUp:
		if event.Modifiers == gfx.ModifierAlt {
			state.navigateSFTPFolderPicker(view, path.Dir(picker.path))
			return gfx.EventResult{Handled: true, Repaint: true}, true
		}
	case gfx.KeyDown:
		if event.Target == hitSFTPPickerUp {
			if id := picker.list.RowID(0); !id.IsZero() {
				return gfx.EventResult{Handled: true, Repaint: true, Focus: id, FocusVisible: true}, true
			}
			return gfx.EventResult{Handled: true}, true
		}
	}
	return gfx.EventResult{}, false
}
