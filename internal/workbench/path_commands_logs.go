package workbench

import (
	"errors"
	"slices"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
)

// The Log Paths tab manages the log files every host keeps, which is the same
// list the server-logs panel reads: each host's RemoteLogPaths. A row is one
// (name, path) pair, shared by every host that carries it: the pair is the
// identity, so a path kept under two hosts is one row whose scope names both.

func (state *State) declarePathLogsTab(bounds gfx.Rect, view *pathCommandsSectionUI) {
	page, m := &state.pathCommands, state.messages.Tools
	tab := &page.logs
	tab.kind = pathTabLogPaths
	tab.rows = state.pathLogRows(tab.rows[:0])
	tab.arrange(state)
	if len(tab.rows) == 0 {
		tab.checked.Clear()
		view.empty = state.reserveEmptyPage(bounds, m.PathLogsEmpty, m.PathLogsEmptySub, m.PathLogsAdd, hitPathCommandsAdd, iconFile, true)
		return
	}
	state.declarePathTab(tab, bounds, pathTabSpec{
		titles:     [3]string{m.PathCommandsColName, m.PathCommandsColPath, m.PathCommandsColScope},
		filterable: [3]bool{false, false, true},
		widths:     [2]float32{200, 320},
		flexMin:    pathCommandCommandMin,
		countFmt:   m.PathLogsCountFmt,
		divider:    hitPathLogColDivider,
	})
}

// pathLogRows gathers the hosts' log paths into one row per name and path. rows
// is the tab's own slice, so a repaint reuses its memory.
func (state *State) pathLogRows(rows []pathTabRow) []pathTabRow {
	find := func(name, path string) int {
		for at := range rows {
			if rows[at].name == name && rows[at].path == path {
				return at
			}
		}
		return -1
	}
	// A path saved for every server is one row whose empty scope means global.
	global := make(map[[2]string]bool, len(state.globalLogPaths))
	for _, entry := range state.globalLogPaths {
		global[[2]string{entry.Name, entry.Path}] = true
		if find(entry.Name, entry.Path) < 0 {
			rows = append(rows, pathTabRow{name: entry.Name, path: entry.Path})
		}
	}
	for index := range state.hosts {
		host := &state.hosts[index]
		for _, entry := range host.RemoteLogPaths {
			if global[[2]string{entry.Name, entry.Path}] {
				// The global row already covers this path.
				continue
			}
			at := find(entry.Name, entry.Path)
			if at < 0 {
				rows = append(rows, pathTabRow{name: entry.Name, path: entry.Path})
				at = len(rows) - 1
			}
			if host.CatalogID != "" && !slices.Contains(rows[at].scope, host.CatalogID) {
				rows[at].scope = append(rows[at].scope, host.CatalogID)
			}
		}
	}
	for index := range rows {
		row := &rows[index]
		row.cells[0], row.cells[1], row.cells[2] = row.name, row.path, state.pathCommandScopeLabel(row.scope)
	}
	return rows
}

// pathLogEdit is the log path editor's state. It edits a copy; nothing reaches
// the hosts until Save.
type pathLogEdit struct {
	editing bool
	// original is the pair being edited, which its new name and path replace on
	// every host that carries it.
	original remoteLogPath

	name   dialogField
	nameEd text.Editor

	path   dialogField
	pathEd text.Editor

	pathScopeField

	error string
}

func (state *State) openPathLogEdit(row pathTabRow) {
	edit := &state.pathCommands.logEdit
	*edit = pathLogEdit{}
	if row.path != "" {
		edit.editing = true
		edit.original = remoteLogPath{Name: row.name, Path: row.path}
		edit.nameEd.Insert(row.name)
		edit.pathEd.Insert(row.path)
		edit.scope = append([]string(nil), row.scope...)
	}
	state.modal = modalPathLogEdit
}

func (state *State) declarePathLogEditDialog() {
	if state.modal != modalPathLogEdit {
		return
	}
	edit, m, pal := &state.pathCommands.logEdit, state.messages.Tools, state.pal
	title := m.PathLogsNewTitle
	if edit.editing {
		title = m.PathLogsEditTitle
	}
	viewport := dialogViewport()
	height := min(float32(620), max(float32(380), viewport.Height-60))
	dialog := ui.Dialog(ui.DialogSpec{
		Title: title, Width: 520, Height: height,
		Layer: dialogLayer, Scope: dialogScope,
		DismissID: hitPathLogDismiss, CloseID: hitPathLogClose,
		InitialFocusID: hitPathLogName,
	})
	dialog.Body(func() {
		ui.Scroll().Fill().Scrollbars().Children(func() {
			ui.Column().FillWidth().PadSides(16, 16, 8, 16).Gap(dialogRowGap).Children(func() {
				edit.name.declare(state, &edit.nameEd, dialogFieldSpec{
					ID: hitPathLogName, Label: m.PathCommandsColName, Placeholder: m.PathLogsNamePlaceholder,
					Height: dialogRowHeight(ui.PageTheme()), Invalid: edit.error == m.PathLogsInvalid,
				})
				edit.path.declare(state, &edit.pathEd, dialogFieldSpec{
					ID: hitPathLogPath, Label: m.PathCommandsColPath, Placeholder: m.PathLogsPathPlaceholder,
					Height: dialogRowHeight(ui.PageTheme()), Invalid: edit.error == m.PathLogsInvalid,
				})
				state.declarePathScopeField(&edit.pathScopeField)
				if edit.error != "" {
					ui.Text(edit.error).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.danger).LineHeight(18).MarginSides(4, 0, 0, 0)
				}
			})
		})
	})
	dialog.Footer(func() {
		state.dialogActionFooter(
			components.ButtonAction{ID: hitPathLogCancel, Label: state.messages.Cancel, Variant: components.ButtonSecondary},
			components.ButtonAction{ID: hitPathLogSave, Label: m.SnippetSave, Variant: components.ButtonDefault},
		)
	})
}

func (state *State) clickPathLogEditDialog(id gfx.ID) {
	edit := &state.pathCommands.logEdit
	switch id {
	case hitPathLogClose, hitPathLogCancel, hitPathLogDismiss:
		state.closeModal()
	case hitPathLogSave:
		state.savePathLog()
	default:
		if id.Scope() == hitPathCommandScopeChip {
			edit.pathScopeField.remove(id)
		}
	}
}

// savePathLog writes the editor's row back to the hosts that carry it. The pair
// it replaces leaves every host first, so renaming or moving a path never leaves
// the old one behind.
func (state *State) savePathLog() {
	edit, m := &state.pathCommands.logEdit, state.messages.Tools
	entry := remoteLogPath{Name: cleanSnippetText(edit.nameEd.String(), maxSnippetName), Path: strings.TrimSpace(edit.pathEd.String())}
	if !entry.valid() {
		edit.error = m.PathLogsInvalid
		return
	}
	// A server still in the combobox is a choice the user selected; save it.
	edit.pick()
	scope := sanitizePathScope(edit.scope)
	var remove []remoteLogPath
	if edit.editing {
		remove = append(remove, edit.original)
	}
	if len(scope) == 0 {
		// Global: one entry for every server, kept once rather than on each host.
		// Check the global list's capacity before touching anything, so a full
		// list cannot leave the old entry removed and the new one unsaved.
		if !slices.Contains(state.globalLogPaths, entry) && len(state.globalLogPaths) >= maxRemoteLogPaths {
			edit.error = m.PathLogsLimit
			return
		}
		if err := state.writePathLogs(remove, nil, nil); err != nil {
			edit.error = err.Error()
			return
		}
		for _, drop := range remove {
			state.globalLogPaths = removeLogPath(state.globalLogPaths, drop)
		}
		if !slices.Contains(state.globalLogPaths, entry) {
			state.globalLogPaths = append(state.globalLogPaths, entry)
		}
	} else {
		// The old pair leaves every host and the new one goes to the chosen
		// hosts in one call: writePathLogs validates every target's room after
		// the removal, so a full target leaves both the hosts and the global
		// list exactly as they were.
		if err := state.writePathLogs(remove, []remoteLogPath{entry}, scope); err != nil {
			edit.error = err.Error()
			return
		}
		for _, drop := range remove {
			state.globalLogPaths = removeLogPath(state.globalLogPaths, drop)
		}
	}
	state.pathCommands.logs.checked.Clear()
	state.closeModal()
	state.save()
}

// deletePathLogs drops the rows from every host that carries them.
func (state *State) deletePathLogs(rows []pathTabRow) {
	remove := make([]remoteLogPath, 0, len(rows))
	for _, row := range rows {
		remove = append(remove, remoteLogPath{Name: row.name, Path: row.path})
	}
	if err := state.writePathLogs(remove, nil, nil); err != nil {
		state.status = err.Error()
		return
	}
	for _, entry := range remove {
		state.globalLogPaths = removeLogPath(state.globalLogPaths, entry)
	}
	state.pathCommands.logs.checked.Clear()
	state.save()
}

// writePathLogs removes each path of remove from every host that carries it, then
// adds each path of add to the hosts the targets name, skipping a host that
// already keeps that name and path. Nothing is written when a host is full: the
// error comes back before any host changed.
func (state *State) writePathLogs(remove, add []remoteLogPath, targets []string) error {
	m := state.messages.Tools
	everyHost := len(targets) == 0
	chosen := make(map[string]bool, len(targets))
	for _, id := range targets {
		chosen[id] = true
	}
	touched := make(map[int][]remoteLogPath, len(state.hosts))
	for index := range state.hosts {
		host := state.hosts[index]
		paths, changed := slices.Clone(host.RemoteLogPaths), false
		for _, drop := range remove {
			if at := slices.Index(paths, drop); at >= 0 {
				paths = slices.Delete(paths, at, at+1)
				changed = true
			}
		}
		if everyHost || chosen[host.CatalogID] {
			for _, entry := range add {
				if slices.Contains(paths, entry) {
					continue
				}
				if len(paths) >= maxRemoteLogPaths {
					return errors.New(m.PathLogsLimit)
				}
				paths = append(paths, entry)
				changed = true
			}
		}
		if changed {
			touched[index] = paths
		}
	}
	for index, paths := range touched {
		previous := state.hosts[index]
		updated := previous
		updated.RemoteLogPaths = paths
		state.replaceHost(index, previous, updated)
	}
	if len(touched) > 0 {
		state.hostDataChanged()
	}
	return nil
}

// removeLogPath drops one saved path from the slice, leaving the others.
func removeLogPath(paths []remoteLogPath, drop remoteLogPath) []remoteLogPath {
	if drop == (remoteLogPath{}) {
		return paths
	}
	return slices.DeleteFunc(paths, func(entry remoteLogPath) bool { return entry == drop })
}
