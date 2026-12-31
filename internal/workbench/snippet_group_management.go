package workbench

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/configstore"
	"motty/internal/workbench/icons"
)

// Groups are named by the snippets in them, so managing one is managing every
// snippet that carries the name: renaming rewrites the name on all of them, and
// deleting it leaves their commands on the page as ungrouped ones. The Snippets
// page opens this manager from the button beside its group filter.

var (
	hitSnippetGroups = tree.ID(snippetsHits, "snippet-groups")

	hitSnippetGroupsClose        = tree.ID(snippetsHits, "snippet-groups-close")
	hitSnippetGroupsDone         = tree.ID(snippetsHits, "snippet-groups-done")
	hitSnippetGroupRenameList    = tree.Sub(snippetsHits, tree.Name("snippet-group-rename"))
	hitSnippetGroupDeleteList    = tree.Sub(snippetsHits, tree.Name("snippet-group-delete"))
	hitSnippetGroupRenameField   = tree.ID(snippetsHits, "snippet-group-rename-field")
	hitSnippetGroupRenameSubmit  = tree.ID(snippetsHits, "snippet-group-rename-submit")
	hitSnippetGroupRenameCancel  = tree.ID(snippetsHits, "snippet-group-rename-cancel")
	hitSnippetGroupRenameClose   = tree.ID(snippetsHits, "snippet-group-rename-close")
	hitSnippetGroupDeleteKeep    = tree.ID(snippetsHits, "snippet-group-delete-keep")
	hitSnippetGroupDeletePurge   = tree.ID(snippetsHits, "snippet-group-delete-purge")
	hitSnippetGroupDeleteConfirm = tree.ID(snippetsHits, "snippet-group-delete-confirm")
	hitSnippetGroupDeleteCancel  = tree.ID(snippetsHits, "snippet-group-delete-cancel")
	hitSnippetGroupDeleteClose   = tree.ID(snippetsHits, "snippet-group-delete-close")
	hitSnippetGroupDeleteDismiss = tree.ID(snippetsHits, "snippet-group-delete-dismiss")

	hitSnippetGroupColors = tree.Sub(snippetsHits, tree.Name("snippet-group-colors"))
)

type snippetGroupsUI struct {
	// target is the group the rename or delete dialog asks about.
	target string
	// creating switches modalSnippetGroupRename into a create-group dialog.
	creating bool
	// deleteSnippets makes modalSnippetGroupDelete also delete every snippet
	// under target instead of ungrouping them.
	deleteSnippets bool
	// parent is the selected parent group path when creating or renaming a group
	// ("" means top-level).
	parent        string
	parentField   ui.FormFieldState
	parentChoices []string
	editor        text.Editor
	field         dialogField
	error         string
	// returning reopens the manager after the edit or delete dialog closes.
	returning bool
	// color is the color the dialog gives the group; colorValue and colorPicker
	// stage the custom color picked in it.
	color       string
	colorValue  gfx.Color
	colorPicker ui.ColorPickerState
	colorField  ui.FormFieldState
	// bounds is the manager's scroll area, for the wheel.
	bounds gfx.Rect
}

type snippetMoveGroupModal struct {
	sourceFolder string
	recordID     string
	targetGroup  string
	targetField  ui.FormFieldState
	choices      []string
}

func (state *State) openSnippetGroupsManager() {
	state.snippetGroups = snippetGroupsUI{}
	state.modal = modalSnippetGroups
}

// clickSnippetGroups runs a press in the group manager.
func (state *State) clickSnippetGroups(id gfx.ID) {
	form := &state.snippets
	switch {
	case id == hitSnippetGroupsClose, id == hitSnippetGroupsDone:
		state.closeModal()
	case id.Scope() == hitSnippetGroupRenameList:
		if index, ok := id.In(hitSnippetGroupRenameList); ok && index >= 0 && index < len(form.groups) {
			state.openSnippetGroupRename(form.groups[index])
		}
	case id.Scope() == hitSnippetGroupDeleteList:
		if index, ok := id.In(hitSnippetGroupDeleteList); ok && index >= 0 && index < len(form.groups) {
			state.openSnippetGroupDelete(form.groups[index])
		}
	}
}

func (state *State) openSnippetGroupRename(group string) {
	state.openSnippetGroupRenameMode(group, true)
}

func (state *State) openSnippetGroupRenameDirect(group string) {
	state.openSnippetGroupRenameMode(group, false)
}

func (state *State) openSnippetGroupCreate(parent string) {
	form := &state.snippetGroups
	form.target, form.creating, form.error, form.returning = "", true, "", false
	form.parent = cleanSnippetGroup(parent)
	form.parentField = ui.FormFieldState{}
	form.field = dialogField{}
	form.editor = text.Editor{}
	form.color = state.snippets.nextSnippetGroupColor()
	form.colorValue = hostAccent(form.color)
	form.colorPicker = ui.ColorPickerState{}
	form.colorField = ui.FormFieldState{}
	state.modal = modalSnippetGroupRename
}

func (state *State) openSnippetGroupRenameMode(group string, returning bool) {
	form := &state.snippetGroups
	form.target, form.creating, form.error, form.returning = group, false, "", returning
	form.parent = snippetGroupParent(group)
	form.parentField = ui.FormFieldState{}
	form.field = dialogField{}
	form.editor = text.Editor{}
	form.editor.Insert(snippetGroupLeaf(group))
	form.editor.SetSelection(text.Range{End: form.editor.RuneCount()})
	form.color = state.snippets.groupColor(group)
	if form.color == "" {
		form.color = state.snippets.nextSnippetGroupColor()
	}
	form.colorValue = hostAccent(form.color)
	form.colorPicker = ui.ColorPickerState{}
	form.colorField = ui.FormFieldState{}
	state.modal = modalSnippetGroupRename
}

func (state *State) openSnippetGroupDelete(group string) {
	state.openSnippetGroupDeleteMode(group, true)
}

func (state *State) openSnippetGroupDeleteDirect(group string) {
	state.openSnippetGroupDeleteMode(group, false)
}

func (state *State) openSnippetGroupDeleteMode(group string, returning bool) {
	form := &state.snippetGroups
	form.target, form.deleteSnippets, form.error, form.returning = group, false, "", returning
	state.modal = modalSnippetGroupDelete
}

// clickSnippetGroupDialog runs the rename or delete dialog.
func (state *State) clickSnippetGroupDialog(id gfx.ID) {
	form := &state.snippetGroups
	if state.modal == modalSnippetGroupRename {
		switch id {
		case hitSnippetGroupRenameCancel, hitSnippetGroupRenameClose:
			state.closeModal()
		case hitSnippetGroupRenameSubmit:
			state.submitSnippetGroupRename()
		}
		return
	}
	switch id {
	case hitSnippetGroupDeleteKeep:
		form.deleteSnippets = false
	case hitSnippetGroupDeletePurge:
		form.deleteSnippets = true
	case hitSnippetGroupDeleteCancel, hitSnippetGroupDeleteClose, hitSnippetGroupDeleteDismiss:
		state.closeModal()
	case hitSnippetGroupDeleteConfirm:
		if form.deleteSnippets {
			state.flushInlineSnippetSave()
			state.deleteSnippetGroupWithSnippets(form.target)
		} else {
			state.deleteSnippetGroup(form.target)
		}
		state.closeModal()
	}
}

// submitSnippetGroupRename creates or renames the group the dialog asks about;
// a name that cannot be saved keeps the dialog open with the reason.
func (state *State) submitSnippetGroupRename() {
	form := &state.snippetGroups
	if _, composing := form.editor.Composition(); composing {
		return
	}
	raw := strings.TrimSpace(form.editor.String())
	if form.parent != "" && strings.Contains(raw, "/") {
		form.error = state.messages.Tools.SnippetGroupRenameInvalid
		return
	}
	fullPath := raw
	if form.parent != "" && raw != "" {
		fullPath = form.parent + "/" + raw
	}
	color, _ := normalizeHostColor(form.color)
	if form.creating {
		if !state.createSnippetGroup(fullPath, color) {
			return
		}
		state.closeModal()
		return
	}
	if !state.renameSnippetGroup(form.target, fullPath, color) {
		return
	}
	state.closeModal()
}

// createSnippetGroup adds a new explicit (possibly empty) snippet group path so
// it appears immediately in the Snippets directory tree and persists on disk.
func (state *State) createSnippetGroup(name, color string) bool {
	form, manager, m := &state.snippets, &state.snippetGroups, state.messages.Tools
	normalized := normalizeSnippetGroupPath(name)
	if !validSnippetGroup(normalized) {
		manager.error = m.SnippetGroupRenameInvalid
		return false
	}
	for _, existing := range form.groups {
		if sameSnippetGroup(existing, normalized) {
			manager.error = m.SnippetGroupConflict
			return false
		}
	}
	if normalizedColor, ok := normalizeHostColor(color); ok && normalizedColor != "" {
		form.setGroupColor(normalized, normalizedColor)
	}
	form.customGroups = append(form.customGroups, normalized)
	form.selectedFolder = normalized
	state.snippetTreeExpandAncestors(normalized)
	manager.error = ""
	state.refreshSnippets()
	state.save()
	return true
}

// renameSnippetGroup gives every snippet in from (and its descendants) the new
// path under to, keeping the group filter and the page on the renamed group. A
// name another group already has is refused, so two groups never merge by
// accident.
func (state *State) renameSnippetGroup(from, to, color string) bool {
	form, manager, m := &state.snippets, &state.snippetGroups, state.messages.Tools
	to = normalizeSnippetGroupPath(to)
	if !validSnippetGroup(to) {
		manager.error = m.SnippetGroupRenameInvalid
		return false
	}
	if !sameSnippetGroup(to, from) && snippetGroupWithin(to, from) {
		manager.error = m.SnippetGroupRenameInvalid
		return false
	}
	fromAt := -1
	for index, group := range form.groups {
		if sameSnippetGroup(group, from) {
			fromAt = index
			break
		}
	}
	if fromAt < 0 {
		manager.error = m.SnippetGroupMissing
		return false
	}
	for _, group := range form.groups {
		if !snippetGroupWithin(group, from) {
			continue
		}
		remapped := remapSnippetGroupPath(group, from, to)
		if !validSnippetGroup(remapped) {
			manager.error = m.SnippetGroupRenameInvalid
			return false
		}
		for _, existing := range form.groups {
			if snippetGroupWithin(existing, from) {
				continue
			}
			if sameSnippetGroup(existing, remapped) {
				manager.error = m.SnippetGroupConflict
				return false
			}
		}
	}
	for index := range form.list {
		if snippetGroupWithin(form.list[index].Group, from) {
			form.list[index].Group = remapSnippetGroupPath(form.list[index].Group, from, to)
		}
	}
	for index := range form.customGroups {
		if snippetGroupWithin(form.customGroups[index], from) {
			form.customGroups[index] = remapSnippetGroupPath(form.customGroups[index], from, to)
		}
	}
	for index, group := range form.groups {
		if snippetGroupWithin(group, from) {
			form.groups[index] = remapSnippetGroupPath(group, from, to)
		}
	}
	remapSnippetGroupColors(form.groupColors, from, to)
	if normalizedColor, ok := normalizeHostColor(color); ok && normalizedColor != "" {
		form.setGroupColor(to, normalizedColor)
	}
	if form.filter.group != "" && snippetGroupWithin(form.filter.group, from) {
		form.filter.group = remapSnippetGroupPath(form.filter.group, from, to)
	}
	remapCommandGroupMap(state.commands.hiddenGroups, from, to)
	for id, group := range state.commands.hostGroups {
		if snippetGroupWithin(group, from) {
			state.commands.hostGroups[id] = remapSnippetGroupPath(group, from, to)
		}
	}
	remapCommandGroupMap(state.commands.collapsedGroups, from, to)
	remapCommandGroupMap(state.snippets.treeCollapsedGroups, from, to)
	for index, key := range state.commandPalette.expandedGroups {
		if snippetGroupWithin(key, from) {
			state.commandPalette.expandedGroups[index] = strings.ToLower(remapSnippetGroupPath(key, from, to))
		}
	}
	if state.snippets.selectedFolder != "" && snippetGroupWithin(state.snippets.selectedFolder, from) {
		state.snippets.selectedFolder = remapSnippetGroupPath(state.snippets.selectedFolder, from, to)
	}
	if form.inline.draft && snippetGroupWithin(form.inline.loadedSnap.Group, from) {
		form.inline.loadedSnap.Group = remapSnippetGroupPath(form.inline.loadedSnap.Group, from, to)
	}
	manager.error = ""
	state.refreshSnippets()
	if form.inline.draft {
		state.refreshInlineGroupOptions(form.inline.loadedSnap.Group)
		state.refreshInlineMeta(form.inline.loadedSnap)
	}
	if err := state.saveWithResult(); err != nil {
		state.showActionFailure(state.messages.Tools.SnippetsTitle, err, state.messages.ActionFeedback.ChangeSaveFailed)
		return true
	}
	if from == to {
		state.status = fmt.Sprintf(m.StatusGroupUpdatedFmt, to)
	} else {
		state.status = fmt.Sprintf(m.StatusGroupRenamedFmt, from, to)
	}
	return true
}

// reportSnippetSaveFailure tells the user on the Snippets page, which does not
// display state.status, that a shared change did not reach the store.
func (state *State) reportSnippetSaveFailure(err error) {
	state.showActionFailure(state.messages.Tools.SnippetsTitle, err, state.messages.ActionFeedback.ChangeSaveFailed)
}

// deleteSnippetGroup clears the group from its snippets (and any descendants):
// the commands stay on the page as ungrouped ones. A filter on the deleted
// group or a descendant shows everything again, as it does for a group that is
// gone for any other reason.
func (state *State) deleteSnippetGroup(group string) {
	form, m := &state.snippets, state.messages.Tools
	count := 0
	for index := range form.list {
		if snippetGroupWithin(form.list[index].Group, group) {
			form.list[index].Group = ""
			count++
		}
	}
	removedCustom := false
	kept := form.customGroups[:0]
	for _, custom := range form.customGroups {
		if snippetGroupWithin(custom, group) {
			removedCustom = true
			continue
		}
		kept = append(kept, custom)
	}
	form.customGroups = kept
	if count == 0 && !removedCustom {
		return
	}
	if form.filter.group != "" && snippetGroupWithin(form.filter.group, group) {
		form.filter = snippetFilter{}
	}
	deleteCommandGroupMap(state.commands.hiddenGroups, group)
	deleteCommandGroupMap(state.commands.collapsedGroups, group)
	deleteCommandGroupMap(state.snippets.treeCollapsedGroups, group)
	state.commandPalette.expandedGroups = slices.DeleteFunc(state.commandPalette.expandedGroups, func(key string) bool {
		return snippetGroupWithin(key, group)
	})
	deleteSnippetGroupColors(form.groupColors, group)
	if state.snippets.selectedFolder != "" && snippetGroupWithin(state.snippets.selectedFolder, group) {
		state.snippets.selectedFolder = ""
	}
	if form.inline.draft && snippetGroupWithin(form.inline.loadedSnap.Group, group) {
		form.inline.loadedSnap.Group = ""
	}
	state.refreshSnippets()
	if form.inline.draft {
		state.refreshInlineGroupOptions(form.inline.loadedSnap.Group)
		state.refreshInlineMeta(form.inline.loadedSnap)
	}
	state.save()
	state.status = fmt.Sprintf(m.StatusGroupDeletedFmt, group, count)
}

// deleteSnippetGroupWithSnippets removes group, its descendant groups, and
// every snippet contained within that subtree.
func (state *State) deleteSnippetGroupWithSnippets(group string) {
	form, m := &state.snippets, state.messages.Tools
	count := 0
	keptList := form.list[:0]
	for _, entry := range form.list {
		if snippetGroupWithin(entry.Group, group) {
			count++
			continue
		}
		keptList = append(keptList, entry)
	}
	form.list = keptList
	removedCustom := false
	keptGroups := form.customGroups[:0]
	for _, custom := range form.customGroups {
		if snippetGroupWithin(custom, group) {
			removedCustom = true
			continue
		}
		keptGroups = append(keptGroups, custom)
	}
	form.customGroups = keptGroups
	if count == 0 && !removedCustom {
		return
	}
	if form.filter.group != "" && snippetGroupWithin(form.filter.group, group) {
		form.filter = snippetFilter{}
	}
	deleteCommandGroupMap(state.commands.hiddenGroups, group)
	deleteCommandGroupMap(state.commands.collapsedGroups, group)
	deleteCommandGroupMap(state.snippets.treeCollapsedGroups, group)
	state.commandPalette.expandedGroups = slices.DeleteFunc(state.commandPalette.expandedGroups, func(key string) bool {
		return snippetGroupWithin(key, group)
	})
	deleteSnippetGroupColors(form.groupColors, group)
	if state.snippets.selectedFolder != "" && snippetGroupWithin(state.snippets.selectedFolder, group) {
		state.snippets.selectedFolder = ""
	}
	if form.inline.draft && snippetGroupWithin(form.inline.loadedSnap.Group, group) {
		form.inline.loadedSnap.Group = ""
	}
	form.resetSnippetPreview()
	state.refreshSnippets()
	state.selectFirstVisibleSnippet()
	if form.inline.draft {
		state.refreshInlineGroupOptions(form.inline.loadedSnap.Group)
		state.refreshInlineMeta(form.inline.loadedSnap)
	}
	state.save()
	state.status = fmt.Sprintf(m.StatusGroupPurgedFmt, group, count)
}

func remapCommandGroupMap(entries map[string]bool, from, to string) {
	if len(entries) == 0 {
		return
	}
	var updated map[string]bool
	for key, set := range entries {
		if !set || key == "" || !snippetGroupWithin(key, from) {
			continue
		}
		if updated == nil {
			updated = make(map[string]bool)
		}
		updated[strings.ToLower(remapSnippetGroupPath(key, from, to))] = true
		delete(entries, key)
	}
	for key, set := range updated {
		entries[key] = set
	}
}

func deleteCommandGroupMap(entries map[string]bool, group string) {
	for key := range entries {
		if key != "" && snippetGroupWithin(key, group) {
			delete(entries, key)
		}
	}
}

// remapSnippetGroupColors moves the colors of the from subtree onto to, as the
// group paths themselves move.
func remapSnippetGroupColors(colors map[string]string, from, to string) {
	if len(colors) == 0 {
		return
	}
	moved := make(map[string]string)
	for key, color := range colors {
		if !snippetGroupWithin(key, from) {
			continue
		}
		moved[strings.ToLower(remapSnippetGroupPath(key, from, to))] = color
		delete(colors, key)
	}
	for key, color := range moved {
		colors[key] = color
	}
}

// deleteSnippetGroupColors drops the colors of a group and its descendants.
func deleteSnippetGroupColors(colors map[string]string, group string) {
	for key := range colors {
		if snippetGroupWithin(key, group) {
			delete(colors, key)
		}
	}
}

// snippetGroupCount is how many snippets the group at name lists, counted when
// the groups were last refreshed.
func (state *State) snippetGroupCount(name string) int {
	for _, group := range state.snippets.groups {
		if sameSnippetGroup(group, name) {
			return state.snippets.groupCounts[group]
		}
	}
	return 0
}

// declareSnippetGroupsDialog lists the groups with the two things a page cannot
// do from the tree alone: edit one (its name and color), and delete one.
func (state *State) declareSnippetGroupsDialog() {
	manager, form, m := &state.snippetGroups, &state.snippets, state.messages.Tools
	count := len(form.groups)
	viewport := dialogViewport()
	body := float32(max(1, min(count, 7))) * 56
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), viewport, 560, m.SnippetGroupsDescription, body)
	dialog := ui.Dialog(ui.DialogSpec{
		Title: m.SnippetGroupsManage, Description: m.SnippetGroupsDescription,
		Width: 560, Height: height, Layer: dialogLayer,
		Scope: dialogScope, CloseID: hitSnippetGroupsClose, InitialFocusID: hitSnippetGroupsDone,
	})
	dialog.Body(func() {
		ui.Column().Fill().Children(func() {
			list := ui.Scroll().FillWidth().Grow(1).Basis(0).PadSides(0, 12, 0, 0).
				AlwaysScrollbars().ScrollbarSize(10).Label(m.SnippetGroupsTitle)
			list.Children(func() {
				if count == 0 {
					ui.Text(m.SnippetGroupEmpty).FontSize(metrics.FontSizeM).Color(state.pal.muted).Margin(16)
					return
				}
				for index := range count {
					state.declareSnippetGroupManagerRow(index)
				}
			})
			list.DrawOver(func(d *ui.DrawContext) { manager.bounds = d.Rect })
		})
	})
	dialog.Footer(func() {
		state.dialogActionFooter(components.ButtonAction{ID: hitSnippetGroupsDone, Label: m.SnippetGroupsClose, Variant: components.ButtonSecondary})
	})
}

// declareSnippetGroupManagerRow is one group in the manager: its name, how many
// commands it holds, and the two actions.
func (state *State) declareSnippetGroupManagerRow(index int) {
	form, m := &state.snippets, state.messages.Tools
	group := form.groups[index]
	padLeft := float32(10 + min(int(snippetGroupDepth(group)), 6)*16)
	ui.Row().FillWidth().Height(56).Shrink(0).Items(ui.Center).Gap(12).PadSides(0, 14, 0, padLeft).Children(func() {
		ui.Icon(lucideIcons[iconFolderOpen]).Size(16, 16).Color(state.snippetGroupInk(group)).Shrink(0)
		ui.Column().Grow(1).Basis(0).Gap(2).Children(func() {
			ui.Text(group).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(state.pal.text).MaxLines(1).Ellipsis()
			ui.Text(fmt.Sprintf(m.SnippetGroupCountFmt, state.snippetGroupCount(group))).
				FontSize(metrics.FontSizeS).Color(state.pal.muted).MaxLines(1)
		})
		state.declareIconButton(hitSnippetGroupRenameList.At(index), iconPencil, m.SnippetGroupEdit+": "+group, false, iconButtonQuiet).Size(32, 32)
		state.declareIconButton(hitSnippetGroupDeleteList.At(index), iconTrash, m.SnippetGroupDelete+": "+group, false, iconButtonQuiet).Size(32, 32)
	})
}

// declareSnippetGroupColor declares the color row of the group dialog: the
// palette's swatches and the picker that stages a custom color. It is the row
// the connection editor has, over the same palette, so a group is colored the
// way a host is.
func (state *State) declareSnippetGroupColor() {
	form, m := &state.snippetGroups, state.messages
	labels := [...]string{m.ColorGreen, m.ColorYellow, m.ColorOrange, m.ColorRed, m.ColorBlue, m.ColorPurple}
	palette := hostColors[1:]
	ui.FormField(&form.colorField, m.FieldColor).FillWidth().Height(dialogRowHeight(ui.PageTheme())).Children(func() {
		ui.Row().Fill().Items(ui.Center).Gap(3).Children(func() {
			for index, color := range palette {
				swatch := ui.ColorSwatch(hostAccent(color), strings.EqualFold(form.color, color), labels[index]).
					Hit(hitSnippetGroupColors.At(index), labels[index]).Size(32, 32)
				if swatch.Clicked() {
					form.color = color
					form.colorValue = hostAccent(color)
				}
			}
			ui.ColorPicker(&form.colorPicker, &form.colorValue, m.FieldColor).RoundTrigger().TriggerIcon(&icons.Pipette).
				NoColor(hostAccent(form.color).Alpha == 0).
				PanelLabels(components.ColorPickerLabels{
					Color: m.ColorPickerChoose, Saturation: m.ColorPickerSV, Hue: m.ColorPickerHue,
					Hex: m.FieldColorCustom, Clear: m.ColorPickerClear, Cancel: m.Cancel, Apply: m.ColorPickerApply,
				})
			if form.colorPicker.Applied() && form.colorValue.Alpha > 0 {
				var buf [9]byte
				form.color = strings.ToLower(string(components.ColorPickerValue{}.WithColor(form.colorValue).AppendHex(buf[:0], false)))
			}
		})
	})
}

// scrollSnippetGroups keeps the wheel over the manager's list on that list, and
// stops it from reaching the page behind the dialog.
func (state *State) scrollSnippetGroups(event gfx.ScrollEvent) gfx.EventResult {
	result := gfx.EventResult{Handled: true}
	if pointInRect(event.X, event.Y, state.snippetGroups.bounds) {
		result = state.windowPage().RouteWheel(event)
		result.Handled = true
	}
	return result
}

func (state *State) snippetGroupBreadcrumb(path string) string {
	if path == "" {
		return state.messages.Tools.SnippetGroupParentRoot
	}
	return strings.ReplaceAll(path, "/", "  ›  ")
}

// declareSnippetGroupRenameDialog declares the create or edit group dialog:
// creating offers a Parent group selector (rendered with breadcrumb separators)
// above the Group name input; editing shows the read-only parent breadcrumb
// when inside a parent group, edits only the leaf group name, and sets the color
// its folder is painted with.
func (state *State) declareSnippetGroupRenameDialog() {
	manager, form, m, pal := &state.snippetGroups, &state.snippets, state.messages.Tools, state.pal
	title, saveLabel := m.SnippetGroupEditTitle, state.messages.HostGroupActions.Save
	if manager.creating {
		saveLabel = state.messages.HostGroupActions.Create
		if manager.parent != "" {
			title = state.messages.HostGroupActions.NewChild
		} else {
			title = state.messages.NewGroup
		}
	}
	showParentSelect := manager.creating
	showParentReadOnly := !manager.creating && manager.parent != ""
	colorHeight := dialogRowHeight(ui.PageTheme()) + 10
	var bodyHeight float32 = 90 + colorHeight
	if showParentSelect {
		bodyHeight = 166 + colorHeight
	} else if showParentReadOnly {
		bodyHeight = 162 + colorHeight
	}
	viewport := dialogViewport()
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), viewport, 460, "", bodyHeight)
	dialog := ui.Dialog(ui.DialogSpec{
		Title: title, Width: 460, Height: height, Layer: dialogLayer,
		Scope: dialogScope, CloseID: hitSnippetGroupRenameClose, InitialFocusID: hitSnippetGroupRenameField,
	})
	dialog.Body(func() {
		ui.Column().Fill().Gap(10).Children(func() {
			if showParentSelect {
				choices := manager.parentChoices[:0]
				choices = append(choices, "")
				choices = append(choices, form.groups...)
				manager.parentChoices = choices
				ui.FormField(&manager.parentField, m.SnippetGroupParentField).FillWidth().Height(66).Children(func() {
					ui.Select(&manager.parent, manager.parentChoices, state.snippetGroupBreadcrumb).
						Label(m.SnippetGroupParentField).FillWidth().Height(36)
				})
			} else if showParentReadOnly {
				segments := strings.Split(manager.parent, "/")
				ui.Column().FillWidth().Height(62).Gap(6).Children(func() {
					ui.Text(m.SnippetGroupParentField).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(pal.text)
					ui.Row().FillWidth().Height(34).PadSides(0, 10, 0, 10).Gap(6).Items(ui.Center).
						Background(pal.surfaceSoft).Border(1, pal.line).Radius(radius.control).Children(func() {
						ui.Icon(icons.FolderSolid).Size(14, 14).Color(pal.muted).Shrink(0)
						for idx, seg := range segments {
							if idx > 0 {
								ui.Icon(lucideIcons[iconChevronRight]).Size(12, 12).Color(pal.faint).Shrink(0)
							}
							ui.Text(seg).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.muted).Ellipsis()
						}
					})
				})
			}
			manager.field.declare(state, &manager.editor, dialogFieldSpec{
				ID: hitSnippetGroupRenameField, Label: m.SnippetGroupRenameField,
				Placeholder: m.SnippetGroupNameHint, Error: manager.error, Height: 90,
			})
			state.declareSnippetGroupColor()
		})
	})
	dialog.Footer(func() {
		if dialogButton(state.messages.Cancel, components.ButtonSecondary, false).Clicked() {
			ui.After(func() { state.clickSnippetGroupDialog(hitSnippetGroupRenameCancel) })
		}
		if dialogButton(saveLabel, components.ButtonPrimary, false).Clicked() {
			ui.After(func() { state.clickSnippetGroupDialog(hitSnippetGroupRenameSubmit) })
		}
	})
}

// declareSnippetGroupDeleteDialog asks before deleting a group, letting the
// user choose whether to keep its commands ungrouped (default) or delete them
// together with the group.
func (state *State) declareSnippetGroupDeleteDialog() {
	manager, m := &state.snippetGroups, state.messages.Tools
	count := state.snippetGroupCount(manager.target)
	description := fmt.Sprintf(m.SnippetGroupDeleteBodyFmt, manager.target, count)
	if manager.deleteSnippets {
		description = fmt.Sprintf(m.SnippetGroupPurgeBodyFmt, manager.target, count)
	}
	viewport := dialogViewport()
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), viewport, 480, description, groupDeleteChoiceRows)
	dialog := ui.Dialog(ui.DialogSpec{
		Title: m.SnippetGroupDeleteTitle, Description: description,
		Width: 480, Height: height, Layer: dialogLayer,
		Scope: dialogScope, DismissID: hitSnippetGroupDeleteDismiss, CloseID: hitSnippetGroupDeleteClose,
		InitialFocusID: hitSnippetGroupDeleteKeep,
	})
	dialog.Body(func() {
		ui.Column().Fill().Children(func() {
			ui.RadioGroup().Fill().Children(func() {
				ui.Radio(&manager.deleteSnippets, false, m.SnippetGroupDeleteKeep, ui.WithID(hitSnippetGroupDeleteKeep)).Grow(1)
				ui.Radio(&manager.deleteSnippets, true, m.SnippetGroupDeletePurge, ui.WithID(hitSnippetGroupDeletePurge)).Grow(1)
			})
		})
	})
	dialog.Footer(func() {
		state.dialogActionFooter(components.ButtonAction{ID: hitSnippetGroupDeleteCancel, Label: state.messages.Cancel, Variant: components.ButtonSecondary},
			components.ButtonAction{ID: hitSnippetGroupDeleteConfirm, Label: m.SnippetGroupDeleteConfirm, Variant: components.ButtonDanger},
		)
	})
}

func (state *State) openSnippetMoveGroup(index int) {
	form := &state.snippets
	if index < 0 || index >= len(form.list) {
		return
	}
	id := form.list[index].recordID
	state.flushInlineSnippetSave()
	index = state.snippetIndexByRecordID(id)
	if index < 0 {
		state.reportSnippetSaveFailure(configstore.ErrConflict)
		return
	}
	form.moveModal = snippetMoveGroupModal{
		recordID:    id,
		targetGroup: form.list[index].Group,
	}
	state.modal = modalSnippetMoveGroup
}

// applySnippetMove puts one snippet in target and saves it.
func (state *State) applySnippetMove(index int, target string) error {
	form := &state.snippets
	form.list[index].Group = target
	form.selected = index
	form.selectedFolder = target
	state.snippetTreeExpandAncestors(target)
	form.resetSnippetPreview()
	state.refreshSnippets()
	return state.saveWithResult()
}

// moveSnippetWithRetry saves a move; when another window changed the store
// underneath it, the failed save has already reloaded the shared records, so
// the move is applied again to the same persisted snippet, if it still exists.
func (state *State) moveSnippetWithRetry(index int, target string) error {
	id := state.snippets.list[index].recordID
	err := state.applySnippetMove(index, target)
	if !errors.Is(err, configstore.ErrConflict) {
		return err
	}
	if at := state.snippetIndexByRecordID(id); at >= 0 {
		if state.snippets.list[at].Group == target {
			return nil
		}
		return state.applySnippetMove(at, target)
	}
	return err
}

func (state *State) moveSnippetToGroup(index int, targetGroup string) bool {
	form, m := &state.snippets, state.messages.Tools
	if index < 0 || index >= len(form.list) {
		return false
	}
	target := cleanSnippetGroup(targetGroup)
	if sameSnippetGroup(form.list[index].Group, target) && form.list[index].Group == target {
		return false
	}
	name := form.list[index].Name
	if err := state.moveSnippetWithRetry(index, target); err != nil {
		state.reportSnippetSaveFailure(err)
		return false
	}
	state.status = fmt.Sprintf(m.StatusSnippetMovedFmt, name)
	state.showActionInfo(state.messages.Tools.SnippetsTitle, state.status)
	return true
}

func (state *State) clickSnippetMoveGroupDialog(id gfx.ID) {
	modal := &state.snippets.moveModal
	switch id {
	case hitSnippetMoveGroupClose, hitSnippetMoveGroupCancel, hitSnippetMoveGroupDismiss:
		state.closeModal()
	case hitSnippetMoveGroupConfirm:
		if modal.sourceFolder != "" {
			source, parent := modal.sourceFolder, modal.targetGroup
			if state.snippetFolderMoveTarget(source, parent) == "" {
				return
			}
			state.closeModal()
			state.moveSnippetPickerEntries(snippetTreeEntry{folder: true, group: source}, snippetTreeEntry{folder: true, group: parent}, ui.TreeDropInside)
			return
		}
		index := state.snippetIndexByRecordID(modal.recordID)
		target := modal.targetGroup
		state.closeModal()
		if index < 0 {
			state.reportSnippetSaveFailure(configstore.ErrConflict)
			return
		}
		state.moveSnippetToGroup(index, target)
	}
}

func (state *State) snippetMoveGroupLabel(path string) string {
	if path == "" {
		return state.messages.Tools.SnippetMoveGroupRoot
	}
	return strings.ReplaceAll(path, "/", "  ›  ")
}

// declareSnippetMoveGroupDialog lets the user move a snippet to another group
// or to root (ungrouped) using a native Select control with keyboard navigation.
func (state *State) declareSnippetMoveGroupDialog() {
	form, m := &state.snippets, state.messages.Tools
	modal := &form.moveModal
	viewport := dialogViewport()
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), viewport, 460, "", 76)
	dialog := ui.Dialog(ui.DialogSpec{
		Title: m.SnippetMoveGroupTitle,
		Width: 460, Height: height, Layer: dialogLayer,
		Scope: dialogScope, DismissID: hitSnippetMoveGroupDismiss, CloseID: hitSnippetMoveGroupClose,
		InitialFocusID: hitSnippetMoveGroupConfirm,
	})
	dialog.Body(func() {
		if modal.sourceFolder == "" {
			modal.choices = append(append(modal.choices[:0], ""), form.groups...)
		}
		ui.Column().Fill().Children(func() {
			ui.FormField(&modal.targetField, m.SnippetMoveGroupField).FillWidth().Height(66).Children(func() {
				ui.Select(&modal.targetGroup, modal.choices, state.snippetMoveGroupLabel).
					Label(m.SnippetMoveGroupField).FillWidth().Height(36)
			})
		})
	})
	dialog.Footer(func() {
		state.dialogActionFooter(components.ButtonAction{ID: hitSnippetMoveGroupCancel, Label: state.messages.Cancel, Variant: components.ButtonSecondary},
			components.ButtonAction{ID: hitSnippetMoveGroupConfirm, Label: m.SnippetMoveGroupConfirm, Variant: components.ButtonPrimary},
		)
	})
}
