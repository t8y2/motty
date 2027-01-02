package workbench

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"motty/internal/localshell"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
)

var (
	startupHostsHits            = tree.Feature("startup-hosts")
	hitStartupHostsClose        = tree.ID(startupHostsHits, "close")
	hitStartupHostsQuery        = tree.ID(startupHostsHits, "query")
	hitStartupHostsSelectedOnly = tree.ID(startupHostsHits, "selected-only")
	hitStartupHostsLocal        = tree.ID(startupHostsHits, "local-default")
	hitStartupHostsPendingShell = tree.ID(startupHostsHits, "local-pending-shell")
	hitStartupHostsMissingShell = tree.ID(startupHostsHits, "local-missing-shell")
	hitStartupHostsShells       = tree.Sub(startupHostsHits, tree.Name("shell"))
	hitStartupHostsList         = tree.Sub(startupHostsHits, tree.Name("host"))
)

const (
	startupHostHeaderHeight = 24
	startupHostCardHeight   = 36
	startupHostFocusTries   = 3
)

type startupHostNavEntry struct {
	host     Host
	row, col int
}

type startupHostsDialogUI struct {
	query                       text.Editor
	queryField                  ui.Field
	selectedOnly                bool
	list                        ui.ListState
	rows                        []dashboardPickerRow
	navHosts                    []startupHostNavEntry
	navByID                     map[uint32]int
	activeHostID                uint32
	pendingFocusHostID          uint32
	pendingFocusTries           uint8
	focusSelectedOnly           bool
	key                         dashboardPickerKey
	chosen                      map[string]bool
	shellPaths                  []string
	selectedCount, shown, total int
}

func startupShellWSLDistro(program string) (string, bool) {
	if len(program) < len("wsl:") || !strings.EqualFold(program[:len("wsl:")], "wsl:") {
		return "", false
	}
	return localshell.WSLDistro("wsl:" + program[len("wsl:"):])
}

func startupShellFallbackLabel(program string) string {
	if distro, ok := startupShellWSLDistro(program); ok {
		return localshell.WSLName(distro)
	}
	return filepath.Base(program)
}

func startupShellKey(program string) string {
	if program == "" {
		return ""
	}
	if distro, wsl := startupShellWSLDistro(program); wsl {
		return localshell.WSLShell(strings.ToLower(distro))
	}
	return localStartupKey(program)
}

func sameStartupShell(a, b string) bool {
	return a != "" && b != "" && startupShellKey(a) == startupShellKey(b)
}

// A WSL refresh can reorder the choices between a press and its click.
// Keep each path's hit slot until the dialog closes.
func (view *startupHostsDialogUI) shellSlot(shellPath string) int {
	for slot, path := range view.shellPaths {
		if sameStartupShell(path, shellPath) {
			return slot
		}
	}
	view.shellPaths = append(view.shellPaths, shellPath)
	return len(view.shellPaths) - 1
}

func (state *State) reconcileStartupHostsDialog() {
	if state.modal == modalStartupHosts && (!state.startupEnabled || !state.startupHostsSettingVisible()) {
		state.closeModal()
	}
}

func (state *State) openStartupHostsDialog() {
	state.refreshLocalShells()
	state.startupHostsDialog = startupHostsDialogUI{}
	state.modal = modalStartupHosts
	view := &state.startupHostsDialog
	view.queryField.Bind(state.startupHostsEditor(hitStartupHostsQuery))
	// Each card, not the row containing it, owns the option and its focus.
	view.list.Passive = true
	view.list.Header = func(index int) bool {
		return index >= 0 && index < len(view.rows) && view.rows[index].header != ""
	}
}

func (state *State) startupHostsEditor(hit gfx.ID) *text.Editor {
	if state.modal != modalStartupHosts || hit != hitStartupHostsQuery || !state.startupEnabled || !state.startupHostsSettingVisible() {
		return nil
	}
	query := &state.startupHostsDialog.query
	query.Restrict(sftpFilterRune, 256)
	return query
}

func (state *State) clickStartupHostsDialog(id gfx.ID) bool {
	if state.modal != modalStartupHosts {
		return false
	}
	if !state.startupEnabled || !state.startupHostsSettingVisible() {
		state.closeModal()
		return true
	}
	view := &state.startupHostsDialog
	view.clearPendingFocus()
	switch {
	case id == hitStartupHostsClose:
		state.closeModal()
		return true
	case id == hitSettingsStartupEnable:
		return state.clickStartupHosts(id)
	case id == hitStartupHostsSelectedOnly:
		view.selectedOnly = !view.selectedOnly
		return true
	case id == hitStartupHostsLocal:
		state.startupLocal = !state.startupLocal
		if state.startupLocal {
			state.startupShell = ""
		}
	case id.Scope() == hitStartupHostsShells:
		slot := item(id)
		if slot < 0 || slot >= len(view.shellPaths) {
			return true
		}
		targetPath := view.shellPaths[slot]
		index := slices.IndexFunc(state.localShellMenu.choices, func(choice localshell.Choice) bool {
			return sameStartupShell(choice.Path, targetPath)
		})
		if index < 0 {
			return true
		}
		choice := state.localShellMenu.choices[index]
		if sameStartupShell(choice.Path, state.startupShell) {
			state.startupShell = ""
		} else {
			state.startupShell, state.startupLocal = choice.Path, false
		}
	case id == hitStartupHostsMissingShell || id == hitStartupHostsPendingShell:
		state.startupShell = ""
	case id.Scope() == hitStartupHostsList:
		state.toggleStartupHost(uint32(item(id)))
		return true
	default:
		return false
	}
	state.save()
	return true
}

func (view *startupHostsDialogUI) clearPendingFocus() {
	view.pendingFocusHostID, view.pendingFocusTries = 0, 0
	view.focusSelectedOnly = false
}

func (state *State) toggleStartupHost(id uint32) gfx.EventResult {
	result := gfx.EventResult{Handled: true, Repaint: true}
	host, ok := state.hostByID(id)
	if !ok || host.CatalogID == "" {
		return result
	}
	view := &state.startupHostsDialog
	view.activeHostID = host.ID
	view.clearPendingFocus()
	// The saved order includes hosts outside the current filter.
	removing := state.startupHostSelected(host)
	if removing {
		state.startupHosts = slices.DeleteFunc(state.startupHosts, func(candidate string) bool { return candidate == host.CatalogID })
	} else {
		state.startupHosts = cleanStartupHosts(append(state.startupHosts, host.CatalogID))
	}
	state.save()
	index, shown := view.navByID[id]
	if !view.selectedOnly || !removing || !shown {
		return result
	}
	// A click or accessibility press has no key result. Keep the same
	// destination for the repaint that follows any of these activations.
	state.ensureStartupHostRows(view.key.columns)
	if len(view.navHosts) == 0 {
		view.focusSelectedOnly = true
		result.Focus, result.FocusVisible = hitStartupHostsSelectedOnly, true
		return result
	}
	return view.focusHost(view.navHosts[min(index, len(view.navHosts)-1)])
}

func (state *State) startupHostsScroll(event gfx.ScrollEvent) gfx.EventResult {
	if state.modal != modalStartupHosts {
		return gfx.EventResult{}
	}
	if !state.startupEnabled || !state.startupHostsSettingVisible() {
		state.closeModal()
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	state.startupHostsDialog.clearPendingFocus()
	result := state.windowPage().RouteWheel(event)
	result.Handled = true
	return result
}

func (state *State) startupHostsKey(event gfx.KeyEvent) gfx.EventResult {
	if state.modal != modalStartupHosts {
		return gfx.EventResult{}
	}
	if !state.startupEnabled || !state.startupHostsSettingVisible() {
		state.closeModal()
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if event.Release {
		return gfx.EventResult{}
	}
	view := &state.startupHostsDialog
	if event.Key != gfx.KeyEscape {
		target := event.Target
		if target.IsZero() {
			target = state.keyboardFocus
		}
		if event.Key == gfx.KeyTab || target.Scope() != hitStartupHostsList {
			view.clearPendingFocus()
			return gfx.EventResult{}
		}
		id := uint32(item(target))
		index, shown := view.navByID[id]
		if event.Key == gfx.KeyEnter || event.Key == gfx.KeySpace {
			// Viva would activate the option even with modifiers.
			if event.Repeat || event.Modifiers != 0 || !shown {
				return gfx.EventResult{Handled: true}
			}
			return state.toggleStartupHost(id)
		}
		if !shown || event.Modifiers&(gfx.ModifierControl|gfx.ModifierAlt|gfx.ModifierMeta) != 0 {
			return gfx.EventResult{}
		}
		return view.startupHostChoiceKey(event.Key, index)
	}
	if event.Target == hitStartupHostsQuery {
		if _, composing := view.query.Composition(); composing {
			return gfx.EventResult{Handled: true}
		}
		if view.query.RuneCount() > 0 {
			view.query = *text.NewEditor("")
			state.startupHostsEditor(hitStartupHostsQuery)
			return gfx.EventResult{Handled: true, Repaint: true, Focus: hitStartupHostsQuery}
		}
	}
	state.closeModal()
	return gfx.EventResult{Handled: true, Repaint: true, Focus: hitSettingsStartupHosts, FocusVisible: true}
}

func (view *startupHostsDialogUI) startupHostChoiceKey(key gfx.Key, index int) gfx.EventResult {
	current := view.navHosts[index]
	switch key {
	case gfx.KeyLeft:
		index = max(0, index-1)
	case gfx.KeyRight:
		index = min(index+1, len(view.navHosts)-1)
	case gfx.KeyHome:
		index = 0
	case gfx.KeyEnd:
		index = len(view.navHosts) - 1
	case gfx.KeyDown, gfx.KeyUp, gfx.KeyPageDown, gfx.KeyPageUp:
		step, direction := 1, 1
		if key == gfx.KeyPageDown || key == gfx.KeyPageUp {
			first, last := view.list.Visible()
			step = max(1, last-first)
		}
		if key == gfx.KeyUp || key == gfx.KeyPageUp {
			direction = -1
		}
		row := min(max(current.row+direction*step, view.navHosts[0].row), len(view.rows)-1)
		if view.rows[row].header != "" {
			row += direction
		}
		hosts := view.rows[row].hosts
		index = view.navByID[hosts[min(current.col, len(hosts)-1)].ID]
	default:
		return gfx.EventResult{}
	}
	return view.focusHost(view.navHosts[index])
}

func (view *startupHostsDialogUI) focusHost(target startupHostNavEntry) gfx.EventResult {
	view.activeHostID = target.host.ID
	view.pendingFocusHostID, view.pendingFocusTries = target.host.ID, startupHostFocusTries
	view.revealHostRow(target.row)
	return gfx.EventResult{Handled: true, Repaint: true, Focus: hitStartupHostsList.At(int(target.host.ID)), FocusVisible: true}
}

func (view *startupHostsDialogUI) revealHostRow(row int) {
	// ScrollIntoView uses the whole viewport. Leave the preceding row at
	// the top on an upward jump so the sticky group header covers only it.
	if row == view.navHosts[0].row {
		view.list.ScrollTo(0, ui.ListStart)
	} else if row == len(view.rows)-1 {
		// Pin the actual bottom, even before the last rows have been measured.
		view.list.ScrollToEnd()
	} else if scroll := view.list.GetList().Scroll; scroll != nil && view.list.RowOffset(row) < scroll.Offset+startupHostHeaderHeight {
		view.list.ScrollTo(row-1, ui.ListStart)
	} else {
		view.list.ScrollIntoView(row)
	}
}

func (state *State) startupHostsKeyForRows(columns int) dashboardPickerKey {
	view := &state.startupHostsDialog
	hosts, selection := newPickerHash(), newPickerHash()
	for index := range state.hosts {
		host := &state.hosts[index]
		hosts.number(host.ID)
		hosts.text(host.CatalogID)
		hosts.number(uint32(host.Protocol))
		hosts.number(uint32(host.Terminal))
		hosts.text(string(host.FTPMode))
		hosts.text(host.Label)
		hosts.text(host.Address)
		hosts.text(host.User)
		hosts.text(host.Group)
		hosts.text(host.Tags)
		hosts.text(host.Color)
	}
	for _, id := range state.startupHosts {
		selection.text(id)
	}
	return dashboardPickerKey{
		hosts: uint64(hosts), selection: uint64(selection),
		count: len(state.hosts), selected: len(state.startupHosts),
		query:        strings.ToLower(strings.TrimSpace(view.query.String())),
		selectedOnly: view.selectedOnly, columns: columns, language: state.language,
	}
}

// Rebuild the visible groups without changing the saved selection or its order.
// A selection changes the counts and cards, but keeps the user at the same row.
func (state *State) ensureStartupHostRows(columns int) {
	view := &state.startupHostsDialog
	key := state.startupHostsKeyForRows(columns)
	if view.key == key {
		return
	}
	if view.key.filter(key) || view.key.columns != key.columns || view.key.language != key.language {
		view.list.ScrollTo(0, ui.ListStart)
	}
	view.key = key
	view.chosen = make(map[string]bool, len(state.startupHosts))
	for _, id := range state.startupHosts {
		view.chosen[id] = true
	}
	view.total, view.shown, view.selectedCount = len(state.hosts), 0, 0
	byName := make(map[string]*dashboardPickerGroup)
	var names []string
	for _, host := range state.hosts {
		name := strings.TrimSpace(host.Group)
		group := byName[name]
		if group == nil {
			group = &dashboardPickerGroup{name: name}
			byName[name] = group
			names = append(names, name)
		}
		group.total++
		if view.chosen[host.CatalogID] {
			view.selectedCount++
		} else if view.selectedOnly {
			continue
		}
		if key.query != "" && !strings.Contains(strings.ToLower(host.Label+" "+state.hostProtocolTagLabel(host)+" "+host.Address+" "+host.User+" "+host.Group+" "+host.Tags), key.query) {
			continue
		}
		group.hosts = append(group.hosts, host)
		view.shown++
	}
	slices.Sort(names)
	rows := make([]dashboardPickerRow, 0, len(names)+(view.shown+columns-1)/columns)
	view.navHosts = make([]startupHostNavEntry, 0, view.shown)
	view.navByID = make(map[uint32]int, view.shown)
	for _, name := range names {
		group := byName[name]
		if len(group.hosts) == 0 {
			continue
		}
		rows = append(rows, dashboardPickerRow{
			header: fmt.Sprintf("%s  %d / %d", state.dashboardGroupLabel(group.name), len(group.hosts), group.total),
		})
		for i := 0; i < len(group.hosts); i += columns {
			hosts := group.hosts[i:min(i+columns, len(group.hosts))]
			for col, host := range hosts {
				view.navByID[host.ID] = len(view.navHosts)
				view.navHosts = append(view.navHosts, startupHostNavEntry{host: host, row: len(rows), col: col})
			}
			rows = append(rows, dashboardPickerRow{hosts: hosts})
		}
	}
	view.rows = rows
	if _, ok := view.navByID[view.activeHostID]; !ok {
		view.activeHostID = 0
		view.clearPendingFocus()
	}
}

func (state *State) declareStartupHostsDialog() {
	state.reconcileStartupHostsDialog()
	if state.modal != modalStartupHosts {
		return
	}
	view, m := &state.startupHostsDialog, state.messages
	dialog := ui.Dialog(ui.DialogSpec{
		Title: m.SettingsStartupRow, Width: 780, Height: min(620, max(420, dialogViewport().Height-160)),
		Layer: dialogLayer, Scope: dialogScope, NoClose: true, CloseID: hitStartupHostsClose,
		InitialFocusID: hitStartupHostsQuery,
	})
	dialog.Body(func() {
		state.adoptWSLDistros()
		state.declareStartupShells()
		ui.Row().FillWidth().Height(1).Background(state.pal.line).Shrink(0)
		body := dialogContentRect(ui.Canvas(), *ui.PageTheme(), dialogViewport(), 780, "", 0).Body
		inner := max(body.Width-catalogBarGutter, 200)
		columns := dashboardPickerColumns(inner - 12)
		cardW := (inner - float32(columns-1)*8) / float32(columns)
		state.ensureStartupHostRows(columns)
		ui.Row().Height(34).FillWidth().Gap(8).Items(ui.Center).Shrink(0).Children(func() {
			ui.TextField(&view.queryField, m.HostPickerSearch, m.HostPickerSearch, ui.WithID(hitStartupHostsQuery)).
				Icon(lucideIcons[iconSearch]).Height(34).Grow(1)
			button := ui.Button(m.Dashboard.SelectedOnly).Small().Shrink(0)
			if view.selectedOnly {
				button.Secondary()
			} else {
				button.Outline()
			}
			button.HitWith(hitStartupHostsSelectedOnly, m.Dashboard.SelectedOnly, gfx.HitOptions{Role: gfx.RoleCheckbox, Checked: view.selectedOnly})
			ui.Text(fmt.Sprintf(m.Dashboard.PickerCount, view.selectedCount, view.shown, view.total)).FontSize(12).Color(state.pal.muted).Shrink(0)
		})
		if view.focusSelectedOnly {
			ui.Canvas().RequestFocusOnce(hitStartupHostsSelectedOnly)
			view.focusSelectedOnly = false
		}
		if len(view.rows) == 0 {
			empty := m.HostPickerNoMatches
			if view.total == 0 {
				empty = m.HostsEmpty
			}
			ui.Text(empty).FontSize(12).Color(state.pal.muted).Grow(1).Basis(0).MinHeight(0)
			return
		}
		state.declareStartupHostList(cardW)
	})
	dialog.Footer(func() {
		state.dialogActionFooter(components.ButtonAction{ID: hitStartupHostsClose, Label: m.SettingsManageDone, Variant: components.ButtonSecondary})
	})
}

func (state *State) declareStartupShells() {
	view, m, pal := &state.startupHostsDialog, state.messages, state.pal
	ui.Column().FillWidth().Shrink(0).Children(func() {
		ui.Text(m.LocalTerminal).FontSize(12).Weight(gfx.WeightMedium).Color(pal.muted).Height(20)
		// Keep the host list usable at the minimum window height even when
		// custom shells and WSL distributions wrap past three lines.
		ui.Scroll().FillWidth().MaxHeight(3*28 + 2*6).Shrink(0).Scrollbars().Children(func() {
			ui.Flow().FillWidth().Gap(6).LineGap(6).Children(func() {
				state.declareStartupShellChip(hitStartupHostsLocal, m.LocalShellDefault, state.startupLocal, pal.text)
				missing := state.startupShell != ""
				for _, choice := range state.localShellMenu.choices {
					selected := sameStartupShell(choice.Path, state.startupShell)
					missing = missing && !selected
					state.declareStartupShellChip(hitStartupHostsShells.At(view.shellSlot(choice.Path)), choice.Name, selected, pal.text)
				}
				if missing {
					label := startupShellFallbackLabel(state.startupShell)
					if _, isWSL := startupShellWSLDistro(state.startupShell); isWSL && state.localShellMenu.listing != nil {
						state.declareStartupShellChip(hitStartupHostsPendingShell, label, true, pal.text)
					} else {
						state.declareStartupShellChip(hitStartupHostsMissingShell, label, true, pal.warning)
					}
				}
			})
		})
	})
}

func (state *State) declareStartupShellChip(id gfx.ID, label string, selected bool, textColor gfx.Color) {
	pal := state.pal
	background := pal.surface
	if selected {
		background = pal.accentSoft
	}
	ui.Row().Height(28).PadX(10).Gap(6).Items(ui.Center).Radius(radius.control).Border(1, pal.line).
		Background(background).HitWith(id, label, gfx.HitOptions{Role: gfx.RoleCheckbox, Checked: selected}).
		Children(func() {
			ui.Slot().Size(14, 14).Shrink(0).Draw(func(d *ui.DrawContext) {
				paintDashboardCardCheck(d.Canvas, d.Rect, selected)
			})
			ui.Text(label).FontSize(12).Weight(gfx.WeightMedium).Color(textColor)
		})
}

func (state *State) declareStartupHostList(cardW float32) {
	view := &state.startupHostsDialog
	canvas := ui.Canvas()
	focused := canvas.Focused()
	// An accessibility focus move has no pointer or Tab event. A different
	// live control taking focus supersedes the pending request, but the
	// removed option in a click's first repaint still needs its successor.
	if !canvas.Pressed().IsZero() || (!focused.IsZero() && focused.Scope() != hitStartupHostsList) {
		view.clearPendingFocus()
	}
	if index, ok := focused.In(hitStartupHostsList); ok {
		id := uint32(index)
		if _, shown := view.navByID[id]; shown && view.pendingFocusTries < startupHostFocusTries {
			if view.pendingFocusHostID != 0 && view.pendingFocusHostID != id {
				view.clearPendingFocus()
			}
			view.activeHostID = id
		}
	}
	ui.Column().Grow(1).Basis(0).MinHeight(0).Draw(func(d *ui.DrawContext) {
		d.Canvas.ContainerWithOptions(d.Rect, gfx.RoleListBox, state.messages.SettingsStartupRow, gfx.HitOptions{MultiSelectable: true})
	}).DrawOver(view.settleHostFocus).Children(func() {
		var tabHostID uint32
		ui.List(&view.list, len(view.rows), func(row ui.ListRow) {
			if tabHostID == 0 {
				tabHostID = view.tabHost()
			}
			state.declareStartupHostRow(row, cardW, tabHostID)
		}).Grow(1).Basis(0).MinHeight(0).Scrollbars().ScrollbarSize(catalogBarGutter)
	})
}

// Viva can announce the requested focus before the router has seen the
// new hits. Confirm it on a subsequent paint, after layout and clipping.
func (view *startupHostsDialogUI) settleHostFocus(d *ui.DrawContext) {
	if view.pendingFocusHostID == 0 {
		return
	}
	id := hitStartupHostsList.At(int(view.pendingFocusHostID))
	card, ok := d.Canvas.HitBounds(id)
	visible := ok && card.Height >= startupHostCardHeight && card.Y >= d.Rect.Y+startupHostHeaderHeight &&
		card.Y+card.Height <= d.Rect.Y+d.Rect.Height
	if view.pendingFocusTries == 0 || (view.pendingFocusTries < startupHostFocusTries && visible && d.Canvas.Focused() == id) {
		view.clearPendingFocus()
		return
	}
	view.pendingFocusTries--
	if !visible {
		index := view.navByID[view.pendingFocusHostID]
		view.revealHostRow(view.navHosts[index].row)
	}
	d.Canvas.RequestFocusOnce(id)
	d.Canvas.RequestFrame()
}

// Visible includes overscan and rows behind the pinned header.
func (view *startupHostsDialogUI) rowFullyVisible(row int) bool {
	scroll := view.list.GetList().Scroll
	top := view.list.RowOffset(row)
	return scroll == nil || (top >= scroll.Offset+startupHostHeaderHeight &&
		(scroll.Viewport <= 0 || top+view.list.RowHeightAt(row) <= scroll.Offset+scroll.Viewport))
}

func (view *startupHostsDialogUI) tabHost() uint32 {
	first, last := view.list.Visible()
	if index, ok := view.navByID[view.activeHostID]; ok {
		if row := view.navHosts[index].row; row >= first && row <= last && view.rowFullyVisible(row) {
			return view.activeHostID
		}
	}
	scroll := view.list.GetList().Scroll
	var fallback uint32
	for row := first; row <= last; row++ {
		hosts := view.rows[row].hosts
		if len(hosts) == 0 {
			continue
		}
		if view.rowFullyVisible(row) {
			return hosts[0].ID
		}
		top := view.list.RowOffset(row)
		if fallback == 0 && top+view.list.RowHeightAt(row) > scroll.Offset+startupHostHeaderHeight && top < scroll.Offset+scroll.Viewport {
			fallback = hosts[0].ID
		}
	}
	return fallback
}

func (state *State) declareStartupHostRow(row ui.ListRow, cardW float32, tabHostID uint32) {
	view := &state.startupHostsDialog
	if row.Index < 0 || row.Index >= len(view.rows) {
		return
	}
	entry := view.rows[row.Index]
	if entry.header != "" {
		row.Element.Height(startupHostHeaderHeight).PadX(2).Gap(6).Items(ui.Center).Background(ui.PageTheme().Popover).Children(func() {
			ui.Icon(lucideIcons[iconFolderOpen]).Size(14, 14).Color(state.pal.muted).Shrink(0)
			ui.Text(entry.header).FontSize(12).Color(state.pal.muted).Weight(gfx.WeightMedium).Ellipsis().Grow(1)
		})
		return
	}
	row.Element.Height(40).Items(ui.Center).Gap(8).Children(func() {
		for _, host := range entry.hosts {
			id := hitStartupHostsList.At(int(host.ID))
			state.declareStartupHostChoice(host, id, cardW, tabHostID)
		}
	})
}

func (state *State) declareStartupHostChoice(host Host, id gfx.ID, cardW float32, tabHostID uint32) {
	view := &state.startupHostsDialog
	selected := view.chosen[host.CatalogID]
	background := state.pal.surface
	if selected {
		background = state.pal.accentSoft
	}
	ui.Row().Height(startupHostCardHeight).Shrink(0).Width(cardW).PadX(8).Gap(8).Items(ui.Center).
		Radius(radius.control).Border(1, state.pal.line).
		Background(tintHostSurface(background, host.Color, .10)).
		Focus(ui.Look{}.Ring(metrics.FocusRing(), state.pal.focus)).
		HitWith(id, host.Label, gfx.HitOptions{
			Role: gfx.RoleOption, Selected: selected, SkipTab: host.ID != tabHostID,
			PosInSet: int32(view.navByID[host.ID] + 1), SetSize: int32(len(view.navHosts)),
		}).Children(func() {
		ui.Slot().Size(16, 16).Shrink(0).Draw(func(d *ui.DrawContext) {
			paintDashboardCardCheck(d.Canvas, d.Rect, selected)
		})
		ui.Text(host.Label).FontSize(13).Weight(gfx.WeightMedium).Color(state.pal.text).Ellipsis().Grow(1)
	})
}
