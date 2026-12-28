package workbench

import (
	"maps"
	"strings"

	"github.com/vivaui/viva/ui"
)

func (state *State) snippetPickerTreeCanDrop(from, to int, where ui.TreeDrop) bool {
	palette := &state.commandPalette
	rows := palette.snippetTree.rows
	if !palette.usesSnippetTree() || palette.query != "" || from < 0 || to < 0 || from >= len(rows) || to >= len(rows) || from == to {
		return false
	}
	if (!rows[from].folder && rows[from].snippet < 0) || (!rows[to].folder && rows[to].snippet < 0) {
		return false
	}
	return state.canDropSnippetEntries(rows[from], rows[to], where)
}

func (state *State) snippetPickerTreeChanges() {
	palette := &state.commandPalette
	picker := &palette.snippetTree
	if row, ok := picker.state.Toggled(); ok {
		entry := picker.rows[row]
		state.foldSnippetGroup(entry.groupKey, !palette.groupExpanded(entry.groupKey))
		return
	}
	if row, ok := picker.state.Chosen(); ok {
		palette.selected = row
		// Finish dispatching the tree click before the selected command
		// moves focus to the draft or replaces this dialog.
		ui.After(func() { state.executeCommandPalette(row) })
		return
	}
	if move, ok := picker.state.Dropped(); ok && state.snippetPickerTreeCanDrop(move.From, move.To, move.Where) {
		state.dropSnippetPickerTree(move)
	}
}

// 复用目录树的数据操作，同时保留设置页自己的选择和展开状态。
func (state *State) dropSnippetPickerTree(move ui.TreeMove) {
	rows := state.commandPalette.snippetTree.rows
	state.moveSnippetPickerEntries(rows[move.From], rows[move.To], move.Where)
}

func (state *State) moveSnippetPickerEntries(src, dst snippetTreeEntry, where ui.TreeDrop) {
	palette, form := &state.commandPalette, &state.snippets
	selected, folder := "", form.selectedFolder
	if form.selected >= 0 && form.selected < len(form.list) {
		selected = form.list[form.selected].recordID
	}
	collapsed := maps.Clone(form.treeCollapsedGroups)
	group := src.group
	if src.folder && !reorderSnippetSiblings(src, dst, where) {
		parent := dst.group
		if where != ui.TreeDropInside {
			parent = snippetGroupParent(dst.group)
		}
		group = state.snippetFolderMoveTarget(src.group, parent)
		remapCommandGroupMap(collapsed, src.group, group)
		if snippetGroupWithin(folder, src.group) {
			folder = remapSnippetGroupPath(folder, src.group, group)
		}
	}
	sourceID := ""
	if !src.folder {
		sourceID = form.list[src.snippet].recordID
	}
	state.dropSnippetEntries(src, dst, where)
	if i := state.snippetIndexByRecordID(selected); i >= 0 {
		form.selected = i
	}
	form.selectedFolder, form.treeCollapsedGroups = folder, collapsed
	state.refreshSnippets()
	parent := snippetGroupParent(group)
	sourceIndex := state.snippetIndexByRecordID(sourceID)
	if sourceIndex >= 0 {
		parent = form.list[sourceIndex].Group
	}
	for ; parent != ""; parent = snippetGroupParent(parent) {
		key := strings.ToLower(parent)
		if !palette.groupExpanded(key) {
			palette.expandedGroups = append(palette.expandedGroups, key)
		}
	}
	state.rebuildCommandPalette()
	for row, index := range palette.visible {
		entry := palette.entries[index]
		idx, ok := entry.target.In(hitSnippetSendList)
		if (src.folder && sameSnippetGroup(entry.foldKey, group)) || (!src.folder && ok && idx == sourceIndex) {
			palette.selected = row
			break
		}
	}
	palette.follow()
}
