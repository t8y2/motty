package workbench

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/charset"
	"motty/internal/sftpclient"
)

var (
	filePropertiesHits       = tree.Feature("file-properties")
	hitFilePropertiesDismiss = tree.ID(filePropertiesHits, "dismiss")
	hitFilePropertiesClose   = tree.ID(filePropertiesHits, "close")

	hitSFTPCopyName               = tree.ID(sftpHits, "copy-name")
	hitSFTPCopyPath               = tree.ID(sftpHits, "copy-path")
	hitSFTPCopyCurrentPath        = tree.ID(sftpHits, "copy-current-path")
	hitSFTPGoToLink               = tree.ID(sftpHits, "go-to-link")
	hitSFTPProperties             = tree.ID(sftpHits, "properties")
	hitSFTPCalculateDirectorySize = tree.ID(sftpHits, "calculate-directory-size")
	hitSFTPCopyFiles              = tree.ID(sftpHits, "copy-files")
	hitSFTPCutFiles               = tree.ID(sftpHits, "cut-files")
	hitSFTPPasteFiles             = tree.ID(sftpHits, "paste-files")
)

const filePropertiesRowHeight float32 = 34

// sftpFileProperties keeps the listing entry the dialog describes. The entries
// already carry the metadata transferred with the folder listing, so opening the
// dialog needs no connection or filesystem round trip.
type sftpFileProperties struct {
	open       bool
	folder     string
	local      bool
	entry      sftpclient.Entry
	encoding   string
	folderSize string
	cancelSize context.CancelFunc
	selection  sftpSelectionProperties
}

// sftpSelectionProperties describes a dialog opened on more than one row: what
// the selection holds and, once the server has answered, how big it is.
type sftpSelectionProperties struct {
	items, folders, files int
	size                  int64
	total                 string
}

// addSize folds one measured folder into the selection's running total and
// reports whether that folder was only partly read.
func (selection *sftpSelectionProperties) addSize(result sftpSizeResult) bool {
	if result.size < 0 {
		return true
	}
	selection.size += result.size
	return result.incomplete
}

func (properties *sftpFileProperties) close() {
	if properties.cancelSize != nil {
		properties.cancelSize()
	}
	*properties = sftpFileProperties{}
}

func canCalculateSFTPFolderSize(view *sftpView) bool {
	count, entry := selectedSFTP(view)
	return count == 1 && entry.Mode.Type() == os.ModeDir && (view.local || view.openFiles != nil)
}

func (folder *sftpFolder) stopSizeCalculation() {
	if folder.cancelSize != nil {
		folder.cancelSize()
		folder.cancelSize = nil
	}
}

func (state *State) calculateSFTPDirectorySize(view *sftpView) {
	folder, local := view.active(), view.local
	if folder.path == "" || !local && view.openFiles == nil {
		return
	}
	folder.stopSizeCalculation()
	roots := make(map[string]string)
	for _, row := range folder.allRows {
		if row.entry.Mode.Type() == os.ModeDir {
			root := path.Join(folder.path, row.entry.Name)
			if local {
				root = filepath.Join(folder.path, row.entry.Name)
			}
			roots[row.entry.Name] = root
		}
	}
	if len(roots) == 0 {
		return
	}
	for _, rows := range [][]sftpRow{folder.allRows, folder.rows} {
		for index := range rows {
			if _, ok := roots[rows[index].entry.Name]; ok {
				rows[index].cells[2] = state.messages.SFTPWindow.CalculatingSize
			}
		}
	}
	folder.cancelSize = state.calculateSFTPSizes(view, local, roots, func(results map[string]sftpSizeResult) {
		for _, rows := range [][]sftpRow{folder.allRows, folder.rows} {
			for index := range rows {
				if result, ok := results[rows[index].entry.Name]; ok && rows[index].entry.Mode.Type() == os.ModeDir {
					rows[index].entry.Size, rows[index].cells[2] = result.size, result.text
				}
			}
		}
	})
}

func (state *State) calculateSFTPFolderSize(view *sftpView, properties *sftpFileProperties) {
	name := properties.entry.Name
	root := path.Join(properties.folder, name)
	if properties.local {
		root = filepath.Join(properties.folder, name)
	}
	properties.folderSize = state.messages.SFTPWindow.CalculatingSize
	properties.cancelSize = state.calculateSFTPSizes(view, properties.local, map[string]string{name: root}, func(results map[string]sftpSizeResult) {
		properties.folderSize = results[name].text
	})
}

type sftpPropertyRow struct {
	label, value string
}

func captureSFTPProperties(view *sftpView, folder *sftpFolder, local bool) (sftpFileProperties, bool) {
	if folder == nil {
		return sftpFileProperties{}, false
	}
	var selected []sftpclient.Entry
	// A context menu opened from a directory-tree row acts on that row, which
	// the folder's (hidden) selection does not carry: the menu's entry stands
	// alone, so the dialog always describes one entry.
	if view != nil && view.menuEntrySet {
		selected = append(selected, view.menuEntry.entry)
	} else {
		for index := range folder.rows {
			if folder.rows[index].selected {
				selected = append(selected, folder.rows[index].entry)
			}
		}
	}
	if len(selected) == 0 {
		return sftpFileProperties{}, false
	}
	properties := sftpFileProperties{open: true, folder: view.menuEntryDirectory(local, folder.path), local: local, encoding: folder.filenameEncoding}
	if len(selected) == 1 {
		properties.entry = selected[0]
		return properties, true
	}
	// A set of rows has no single name, path or modification time; it has
	// counts and a total, and only the files in it are already measured.
	properties.selection.items = len(selected)
	for _, entry := range selected {
		// A link that points at a folder is not counted as one, here or in the
		// measuring below: find does not follow a link as a root where the
		// local walk does, so counting it would total differently on either
		// side without saying so.
		if entry.Mode.Type() == os.ModeDir {
			properties.selection.folders++
			continue
		}
		properties.selection.files++
		// A link's own few bytes are not the size of what it names, and the
		// walk counts only regular files, so summing them would not agree.
		if entry.Mode.IsRegular() {
			properties.selection.size += entry.Size
		}
	}
	if properties.selection.folders == 0 {
		properties.selection.total = formatBytes(properties.selection.size)
	}
	return properties, true
}

func (state *State) openSFTPProperties(view *sftpView, folder *sftpFolder, local bool) bool {
	properties, ok := captureSFTPProperties(view, folder, local)
	if !ok {
		return false
	}
	state.fileProperties.close()
	state.fileProperties = properties
	state.modal = modalFileProperties
	return true
}

// calculateSFTPPropertiesSize fills in the size the dialog reports: the folder
// a single selected entry names, or the total of the whole selection, whose
// folders the server has to walk.
func (state *State) calculateSFTPPropertiesSize(view *sftpView, folder *sftpFolder, properties *sftpFileProperties) {
	if properties.selection.items == 0 {
		if canCalculateSFTPFolderSize(view) {
			state.calculateSFTPFolderSize(view, properties)
		}
		return
	}
	if properties.selection.folders == 0 || folder == nil {
		return
	}
	if !properties.local && view.openFiles == nil {
		// Nothing can walk the server's folders — a connection that closed
		// under the window, or one that is not ours to open — and the dialog
		// would sit on "calculating" for ever. Say the size is unknown.
		properties.selection.total = state.messages.SFTPWindow.PropertiesUnknown
		return
	}
	join := func(dir, name string) string { return path.Join(dir, name) }
	if properties.local {
		join = func(dir, name string) string { return filepath.Join(dir, name) }
	}
	roots := make(map[string]string)
	for index := range folder.rows {
		row := &folder.rows[index]
		if row.selected && row.entry.Mode.Type() == os.ModeDir {
			roots[row.entry.Name] = join(folder.path, row.entry.Name)
		}
	}
	if len(roots) == 0 {
		return
	}
	// Results arrive one folder at a time and in no fixed order, so the partial
	// marking has to outlive a single delivery: a folder that could not be read
	// keeps the total marked as short even after a readable one follows it.
	incomplete := false
	properties.cancelSize = state.calculateSFTPSizes(view, properties.local, roots, func(results map[string]sftpSizeResult) {
		for _, result := range results {
			// The partial flag has to survive later deliveries, which is why it
			// is folded rather than assigned.
			incomplete = properties.selection.addSize(result) || incomplete
		}
		properties.selection.total = formatBytes(properties.selection.size)
		if incomplete {
			properties.selection.total = fmt.Sprintf(state.messages.SFTPWindow.FolderSizePartialFmt, properties.selection.total)
		}
	})
}

func (state *State) copySFTPCurrentPath(view *sftpView) {
	folder := view.active()
	if folder.path == "" {
		return
	}
	if err := state.copySFTPText(folder.displayFilename(folder.path)); err != nil {
		state.fileOpenNotice(view.detached, state.messages.SFTPWindow.Title, err.Error(), components.ToastError)
	}
}

func (state *State) copySFTPText(text string) error {
	if err := state.options.SetClipboardText(text); err != nil {
		return err
	}
	state.setSFTPRemoteClipboard(sftpClipboard{})
	return nil
}

func (state *State) copySFTPPaths(view *sftpView, folder *sftpFolder, local bool) error {
	if folder == nil {
		return nil
	}
	// A context menu opened from a directory-tree row acts on that row, which
	// the folder's (hidden) selection does not carry.
	if view != nil && view.menuEntrySet {
		return state.copySFTPEntryPaths(view.menuEntryDirectory(local, folder.path), local, view.menuEntry.entry.Name)
	}
	locations := make([]string, 0, len(folder.rows))
	for index := range folder.rows {
		row := &folder.rows[index]
		if !row.selected {
			continue
		}
		locations = append(locations, folder.displayFilename(sftpRowLocation(folder.path, row.entry.Name, local)))
	}
	return state.copySFTPText(strings.Join(locations, "\n"))
}

// copySFTPNames puts the selected entries' names, one per line, on the
// clipboard.
func (state *State) copySFTPNames(view *sftpView, folder *sftpFolder) error {
	if folder == nil {
		return nil
	}
	// A context menu opened from a directory-tree row acts on that row, which
	// the folder's (hidden) selection does not carry.
	if view != nil && view.menuEntrySet {
		return state.options.SetClipboardText(folder.displayFilename(view.menuEntry.entry.Name))
	}
	names := make([]string, 0, len(folder.rows))
	for index := range folder.rows {
		if row := &folder.rows[index]; row.selected {
			names = append(names, folder.displayFilename(row.entry.Name))
		}
	}
	return state.copySFTPText(strings.Join(names, "\n"))
}

// copySFTPEntryPaths copies entries' locations within directory.
func (state *State) copySFTPEntryPaths(directory string, local bool, names ...string) error {
	locations := make([]string, 0, len(names))
	for _, name := range names {
		locations = append(locations, sftpRowLocation(directory, name, local))
	}
	return state.options.SetClipboardText(strings.Join(locations, "\n"))
}

func sftpRowLocation(folder, name string, local bool) string {
	if local {
		return filepath.Join(folder, name)
	}
	return path.Join(folder, name)
}

func (state *State) sftpFilePropertiesRows(properties *sftpFileProperties) []sftpPropertyRow {
	if properties.selection.items > 0 {
		return state.sftpSelectionPropertiesRows(properties)
	}
	entry, m := properties.entry, state.messages.SFTPWindow
	location := path.Join(properties.folder, entry.Name)
	if properties.local {
		location = filepath.Join(properties.folder, entry.Name)
	}
	kind := m.PropertiesOther
	switch {
	case entry.IsLink():
		kind = m.PropertiesSymlink
	case entry.IsDir():
		kind = m.PropertiesFolder
	case entry.Mode.IsRegular():
		kind = m.PropertiesFile
	}
	size := m.PropertiesUnknown
	if !entry.IsDir() {
		size = formatBytes(entry.Size)
	} else if properties.folderSize != "" {
		size = properties.folderSize
	}
	modified := m.PropertiesUnknown
	if !entry.ModTime.IsZero() {
		modified = entry.ModTime.Local().Format("2006-01-02 15:04:05")
	}
	rows := []sftpPropertyRow{
		{label: m.PropertiesName, value: charset.DecodeFilename(entry.Name, properties.encoding)},
		{label: m.PropertiesPath, value: charset.DecodeFilename(location, properties.encoding)},
		{label: m.PropertiesType, value: kind},
		{label: m.PropertiesSize, value: size},
		{label: m.PropertiesModified, value: modified},
		{label: m.PropertiesPermissions, value: entry.Mode.String()},
	}
	if entry.HasOwner {
		rows = append(rows,
			sftpPropertyRow{label: m.PropertiesOwner, value: ownerPropertyValue(entry.Owner, entry.UID)},
			sftpPropertyRow{label: m.PropertiesGroup, value: ownerPropertyValue(entry.Group, entry.GID)},
		)
	}
	if entry.LinkTarget != "" {
		rows = append(rows, sftpPropertyRow{label: m.PropertiesLinkTarget, value: entry.LinkTarget})
	}
	return rows
}

// sftpSelectionPropertiesRows describes a selection: what it holds, where it
// sits, and how much room it takes, which the server is still measuring.
func (state *State) sftpSelectionPropertiesRows(properties *sftpFileProperties) []sftpPropertyRow {
	m, selection := state.messages.SFTPWindow, properties.selection
	total := selection.total
	if total == "" {
		total = m.CalculatingSize
	}
	return []sftpPropertyRow{
		{label: m.PropertiesPath, value: charset.DecodeFilename(properties.folder, properties.encoding)},
		{label: m.PropertiesItems, value: strconv.Itoa(selection.items)},
		{label: m.PropertiesFolder, value: strconv.Itoa(selection.folders)},
		{label: m.PropertiesFile, value: strconv.Itoa(selection.files)},
		{label: m.PropertiesTotalSize, value: total},
	}
}

// sftpPropertiesName is the line under the dialog's title: the entry's own name,
// or how many rows the dialog describes.
func (state *State) sftpPropertiesName(properties *sftpFileProperties) string {
	if properties.selection.items > 0 {
		return fmt.Sprintf(state.messages.SFTPWindow.PropertiesItemsFmt, properties.selection.items)
	}
	return charset.DecodeFilename(properties.entry.Name, properties.encoding)
}

func ownerPropertyValue(name string, id uint32) string {
	if name == "" {
		return strconv.FormatUint(uint64(id), 10)
	}
	return fmt.Sprintf("%s (%d)", name, id)
}

// declareFileProperties declares the properties dialog of the main window's
// docked file panel.
func (state *State) declareFileProperties(c ui.C) {
	state.declareSFTPFileProperties(c, dialogViewport(c), &state.fileProperties)
}

// declareSFTPFileProperties declares a file listing's properties dialog in the
// page of the window that owns it. viewport is the room the owning surface
// gives the dialog, as the paint path measured it.
func (state *State) declareSFTPFileProperties(c ui.C, viewport gfx.Rect, properties *sftpFileProperties) {
	if properties == nil || !properties.open {
		return
	}
	m := state.messages.SFTPWindow
	rows := state.sftpFilePropertiesRows(properties)
	contentWidth := min(float32(640), viewport.Width-32)
	name := state.sftpPropertiesName(properties)
	height := dialogContentHeight(c.Canvas(), *c.Theme(), viewport, contentWidth, name,
		float32(len(rows))*filePropertiesRowHeight)
	dialog := ui.Dialog(c, ui.DialogSpec{
		Title: m.PropertiesTitle, Description: name,
		Width: contentWidth, Height: height, Layer: dialogLayer,
		Scope: dialogScope, DismissID: hitFilePropertiesDismiss, CloseID: hitFilePropertiesClose, InitialFocusID: hitFilePropertiesClose,
	})
	dialog.Body(func() {
		ui.Column(c).Fill().PadSides(2, 4, 0, 4).Children(func() {
			for index, row := range rows {
				if index > 0 {
					ui.Slot(c).Height(1).Background(state.pal.line)
				}
				ui.Row(c).Height(filePropertiesRowHeight-1).PadSides(10, 8, 10, 8).Gap(16).Items(ui.Center).Children(func() {
					ui.Text(c, row.label).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(state.pal.muted).
						LineHeight(20).Width(92).Shrink(0).Ellipsis()
					ui.Text(c, row.value).FontSize(metrics.FontSizeM).Color(state.pal.text).
						LineHeight(20).Grow(1).Ellipsis()
				})
			}
		})
	})
	dialog.Footer(func() {
		state.dialogActionFooter(c, components.ButtonAction{ID: hitFilePropertiesClose, Label: state.messages.LabelWindowClose, Variant: components.ButtonSecondary})
	})
}

func (state *State) clickFileProperties(id gfx.ID) {
	if id != hitFilePropertiesDismiss && id != hitFilePropertiesClose {
		return
	}
	state.modal = modalNone
	state.fileProperties.close()
}

func (w *sftpWindow) clickFileProperties(id gfx.ID) bool {
	if !w.fileProperties.open {
		return false
	}
	if id == hitFilePropertiesDismiss || id == hitFilePropertiesClose {
		w.fileProperties.close()
	}
	return true
}

func (state *State) filePropertiesKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if state.modal != modalFileProperties {
		return gfx.EventResult{}, false
	}
	if event.Key == gfx.KeyEscape || event.Key == gfx.KeyEnter && event.Target == hitFilePropertiesClose {
		state.clickFileProperties(hitFilePropertiesClose)
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	return gfx.EventResult{}, false
}

func (w *sftpWindow) filePropertiesKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if !w.fileProperties.open {
		return gfx.EventResult{}, false
	}
	if event.Key == gfx.KeyEscape || event.Key == gfx.KeyEnter && event.Target == hitFilePropertiesClose {
		w.fileProperties.close()
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	return gfx.EventResult{Handled: true}, true
}

// modalFilePropertiesKey keeps a single-column properties dialog modal: only
// its own Enter target and Escape reach it. Everything else is consumed before
// file-list shortcuts can act on the row behind the dialog.
func (state *State) modalFilePropertiesKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if state.modal != modalFileProperties {
		return gfx.EventResult{}, false
	}
	if event.Key == gfx.KeyEscape && !event.Repeat ||
		event.Key == gfx.KeyEnter && event.Target == hitFilePropertiesClose {
		state.clickFileProperties(hitFilePropertiesClose)
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	return gfx.EventResult{Handled: true}, true
}
