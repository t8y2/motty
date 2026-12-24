package workbench

import (
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
)

var (
	hostGroupActionHits   = tree.Feature("host-group-actions")
	hitHostGroupMore      = tree.Sub(hostGroupActionHits, tree.Name("more"))
	hitGroupActionDismiss = tree.ID(hostGroupActionHits, "dismiss")
	hitGroupRename        = tree.ID(hostGroupActionHits, "rename")
	hitGroupNewChild      = tree.ID(hostGroupActionHits, "new-child")
	hitGroupNewHost       = tree.ID(hostGroupActionHits, "new-host")
	hitGroupPaste         = tree.ID(hostGroupActionHits, "paste")
	hitGroupOpenAll       = tree.ID(hostGroupActionHits, "open-all")
)

type hostGroupOperation uint8

const (
	hostGroupMoveHosts hostGroupOperation = iota
	hostGroupRename
	hostGroupCreateChild
	hostGroupCreateRoot
	hostGroupRelocate
	hostGroupDelete
)

type hostGroupActions struct {
	fromPanel  bool
	open       bool
	path       string
	at         gfx.Point
	op         hostGroupOperation
	rows       []gfx.Rect
	ungroup    bool
	parentOpen bool
	// parentChoice and parentChoices are the move dialog's destination select;
	// parentField is its form field.
	parentChoice  string
	parentChoices []string
	parentField   ui.FormFieldState
	// page declares the move/rename dialog's body, with view kept so a paint
	// makes no new method value; slot is where the field is laid out.
	page *ui.Page
	view func()
	slot ui.Box
	// input is the dialog's text field over the group editor, when the operation names a group.
	input dialogField
}

func hostGroupParent(path string) string {
	if at := strings.LastIndex(path, "/"); at >= 0 {
		return path[:at]
	}
	return ""
}

func joinHostGroup(parent, name string) string {
	if parent == "" {
		return name
	}
	return parent + "/" + name
}

func validHostGroupSegment(name string) bool {
	return validHostGroup(name) && !strings.Contains(name, "/") && name != "." && name != ".."
}

// hostGroupsManaged reports whether a group's actions are on screen: the hosts
// page, or the session manager beside the terminals. The menu and its dialogs
// are shared, so both places may use them.
func (state *State) hostGroupsManaged() bool {
	return state.activeSection == sectionHosts || state.hostsPanelVisible()
}

// createHostRootGroup makes a group at the top level, as the empty part of the
// session manager asks. A root group has no parent to be checked against.
func (state *State) createHostRootGroup(name string) bool {
	name = strings.TrimSpace(name)
	if !validHostGroupSegment(name) {
		state.dialogError = state.messages.HostGroupActions.InvalidName
		return false
	}
	for _, group := range state.hostGroups {
		if strings.EqualFold(group.Name, name) {
			state.dialogError = state.messages.HostGroupActions.Conflict
			return false
		}
	}
	state.hostGroups = append(state.hostGroups, hostGroup{Name: name, Expanded: true, Explicit: true})
	state.hostGroupDataChanged()
	state.save()
	return true
}

func (state *State) openHostGroupActions(path string, at gfx.Point) {
	state.groupActions.fromPanel = false
	state.hostMenu.open = false
	state.hostBlankMenu.open = false
	state.hostGroupMenu, state.hostFilterMenu, state.importMenu = false, false, false
	state.groupActions.open, state.groupActions.path, state.groupActions.at = true, path, at
}

// clickHostGroupActions opens the actions of a group from the button of its row.
func (state *State) clickHostGroupActions(id gfx.ID) bool {
	a := &state.groupActions
	if id.Scope() != hitHostGroupMore {
		return false
	}
	if state.activeSection != sectionHosts || state.modal != modalNone {
		return false
	}
	index := item(id)
	if index < 0 || index >= len(state.hostGroups) {
		return true
	}
	row := gfx.Rect{}
	if index < len(a.rows) {
		row = a.rows[index]
	}
	at := gfx.Point{X: state.hostsBounds.X + 30, Y: state.hostsBounds.Y + state.hostsToolbarHeight(state.hostsBounds.Width)}
	if row.Width > 0 {
		at = gfx.Point{X: row.X + row.Width - 32, Y: row.Y + row.Height}
	}
	state.openHostGroupActions(state.hostGroups[index].Name, at)
	return true
}

// hostGroupOpenHostIDs is the hosts the group menu's Open all reaches: the
// hosts under the group and its subgroups that the current view lets through.
func (state *State) hostGroupOpenHostIDs(path string, fromPanel bool) []uint32 {
	group := normalizeHostGroupPath(path)
	if fromPanel {
		return state.hostsPanelGroupIDs(group)
	}
	ids := make([]uint32, 0, len(state.hosts))
	for _, index := range state.visible {
		if index < 0 || index >= len(state.hosts) {
			continue
		}
		host := state.hosts[index]
		if !state.inHostFilter(host) || !hostGroupWithin(normalizeHostGroupPath(host.Group), group) {
			continue
		}
		ids = append(ids, host.ID)
	}
	return ids
}

// chooseHostGroupAction runs a choice of the menu, which closed with it.
func (state *State) chooseHostGroupAction(id gfx.ID) {
	a := &state.groupActions
	if !state.hostGroupsManaged() || state.modal != modalNone || state.hostGroupIndex(a.path) < 0 {
		return
	}
	switch id {
	case hitGroupOpenAll:
		ids := state.hostGroupOpenHostIDs(a.path, a.fromPanel)
		if len(ids) == 0 {
			return
		}
		state.openHostsInTabs(state.messages.HostGroupActions.OpenAll, ids)
	case hitGroupSelectDescendants:
		if a.fromPanel {
			state.selectHostsPanelGroup(a.path)
		}
	case hitGroupNewHost:
		state.openNewHostDialog()
		state.editor.group.Insert(a.path)
	case hitGroupPaste:
		state.pasteHostsInto(a.path)
	case hitGroupRename, hitGroupNewChild:
		if a.path == "" && id == hitGroupRename {
			return
		}
		a.op = hostGroupCreateChild
		state.hostGroupEditor = text.Editor{}
		if id == hitGroupRename {
			a.op = hostGroupRename
			state.hostGroupEditor.Insert(hostGroupLeaf(a.path))
		}
		state.dialogError = ""
		state.modal = modalMoveHostGroup
	case hitGroupMove, hitGroupDelete:
		if a.path == "" {
			return
		}
		a.op, a.ungroup, a.parentOpen = hostGroupRelocate, false, false
		state.hostGroupEditor = text.Editor{}
		state.hostGroupEditor.Insert(hostGroupParent(a.path))
		if id == hitGroupDelete {
			a.op = hostGroupDelete
		}
		state.dialogError = ""
		state.modal = modalMoveHostGroup
	case hitGroupPin:
		state.pinHostGroup(a.path)
	case hitGroupUp:
		state.reorderHostGroup(a.path, -1)
	case hitGroupDown:
		state.reorderHostGroup(a.path, 1)
	}
}

func (state *State) declareHostGroupActions() {
	a := &state.groupActions
	if !a.open {
		return
	}
	if !state.hostGroupsManaged() || state.modal != modalNone || state.hostGroupIndex(a.path) < 0 {
		a.open = false
		return
	}
	m := state.messages.HostGroupActions
	var rows menuRows
	rows.add(components.ContextMenuItem{
		ID:       hitGroupOpenAll,
		Label:    m.OpenAll,
		Icon:     lucideIcons[iconPlug],
		Disabled: len(state.hostGroupOpenHostIDs(a.path, a.fromPanel)) == 0,
	})
	if a.fromPanel {
		rows.add(components.ContextMenuItem{
			ID:       hitGroupSelectDescendants,
			Label:    state.messages.HostsPanel.SelectDescendants,
			Disabled: !state.hostsPanelGroupHasMatches(a.path),
		})
	}
	rows.separate()
	rows.add(components.ContextMenuItem{ID: hitGroupNewHost, Label: state.messages.NewHost, Icon: lucideIcons[iconPlus]})
	rows.add(components.ContextMenuItem{ID: hitGroupNewChild, Label: m.NewChild, Icon: lucideIcons[iconFolderOpen]})
	rows.add(components.ContextMenuItem{ID: hitGroupPaste, Label: state.messages.PasteHost, Icon: lucideIcons[iconCopy], Disabled: len(state.hostClipboard) == 0})
	rows.add(components.ContextMenuItem{ID: hitGroupRename, Label: m.Rename, Icon: lucideIcons[iconPencil], Disabled: a.path == ""})
	rows.add(components.ContextMenuItem{ID: hitGroupMove, Label: m.Move, Icon: lucideIcons[iconFolderOpen], Disabled: a.path == ""})
	rows.separate()
	pin := m.Pin
	if state.hostGroups[state.hostGroupIndex(a.path)].Pinned {
		pin = m.Unpin
	}
	rows.add(components.ContextMenuItem{ID: hitGroupPin, Label: pin, Icon: lucideIcons[iconStar], Disabled: a.path == ""})
	rows.add(components.ContextMenuItem{ID: hitGroupUp, Label: m.MoveUp, Icon: lucideIcons[iconArrowUp], Disabled: state.hostGroupOrderNeighbor(a.path, -1) < 0})
	rows.add(components.ContextMenuItem{ID: hitGroupDown, Label: m.MoveDown, Icon: lucideIcons[iconChevronDown], Disabled: state.hostGroupOrderNeighbor(a.path, 1) < 0})
	rows.separate()
	rows.add(components.ContextMenuItem{ID: hitGroupDelete, Label: m.Delete, Icon: lucideIcons[iconTrash], Disabled: a.path == "", Variant: components.ContextMenuItemDestructive})
	state.declareRowsMenu(&a.open, a.at, hitGroupActionDismiss, &rows, state.chooseHostGroupAction)
}

func (state *State) hostGroupRowEvents(canvas *gfx.Canvas, id gfx.ID, index int, bounds gfx.Rect) {
	state.groupActions.rows[index] = bounds
	state.openHostGroupActionsOn(canvas, id, index)
	button := gfx.Rect{X: bounds.X + bounds.Width - 34, Y: bounds.Y + (bounds.Height-28)/2, Width: 28, Height: 28}
	state.paintIconButton(canvas, hitHostGroupMore.At(index), iconEllipsis, button, state.messages.HostGroupActions.Actions, false, iconButtonQuiet, state.pal.workspace)
}

func (state *State) openHostGroupActionsOn(canvas *gfx.Canvas, id gfx.ID, index int) {
	event, ok := canvas.PointerOn(id)
	if ok && event.Kind == gfx.PointerDown && event.Button == gfx.PointerButtonSecondary && state.modal == modalNone && state.activeSection == sectionHosts {
		state.openHostGroupActions(state.hostGroups[index].Name, gfx.Point{X: event.X, Y: event.Y})
		canvas.Consume()
	}
}

func (state *State) renameHostGroup(path, name string) bool {
	name = strings.TrimSpace(name)
	if !validHostGroupSegment(name) {
		state.dialogError = state.messages.HostGroupActions.InvalidName
		return false
	}
	return state.remapHostGroup(path, joinHostGroup(hostGroupParent(path), name))
}

func (state *State) remapHostGroup(path, target string) bool {
	if path == "" || state.hostGroupIndex(path) < 0 {
		state.dialogError = state.messages.HostGroupActions.Missing
		return false
	}
	for _, group := range state.hostGroups {
		if !hostGroupWithin(group.Name, path) && strings.EqualFold(group.Name, target) {
			state.dialogError = state.messages.HostGroupActions.Conflict
			return false
		}
	}
	for index := range state.hosts {
		group := strings.TrimSpace(state.hosts[index].Group)
		if hostGroupWithin(group, path) {
			state.hosts[index].Group = target + strings.TrimPrefix(group, path)
		}
	}
	for index := range state.hostGroups {
		group := &state.hostGroups[index]
		if hostGroupWithin(group.Name, path) {
			group.Name = target + strings.TrimPrefix(group.Name, path)
		}
	}
	if state.hostFilterOn && hostGroupWithin(state.hostFilter, path) {
		state.hostFilter = target + strings.TrimPrefix(state.hostFilter, path)
	}
	state.queueNoteGroupChange(path, target, false)
	state.hostGroupDataChanged()
	state.save()
	return true
}

func (state *State) createHostChildGroup(parent, name string) bool {
	name = strings.TrimSpace(name)
	if !validHostGroupSegment(name) {
		state.dialogError = state.messages.HostGroupActions.InvalidName
		return false
	}
	if state.hostGroupIndex(parent) < 0 {
		state.dialogError = state.messages.HostGroupActions.Missing
		return false
	}
	path := joinHostGroup(parent, name)
	for _, group := range state.hostGroups {
		if strings.EqualFold(group.Name, path) {
			state.dialogError = state.messages.HostGroupActions.Conflict
			return false
		}
	}
	state.hostGroups = append(state.hostGroups, hostGroup{Name: path, Expanded: true, Explicit: true})
	for index := range state.hostGroups {
		if hostGroupWithin(path, state.hostGroups[index].Name) {
			state.hostGroups[index].Expanded = true
		}
	}
	state.hostGroupDataChanged()
	state.save()
	return true
}

func (state *State) hostGroupDataChanged() {
	filterOn, filter := state.hostFilterOn, state.hostFilter
	state.hostDataChanged()
	if filterOn && state.hostGroupIndex(filter) >= 0 {
		state.hostFilterOn, state.hostFilter = true, filter
		state.pruneHostSelections()
		state.rebuildHostTreeRows()
	}
}
