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

type startupHostsDialogUI struct {
	query                       text.Editor
	queryField                  ui.Field
	selectedOnly                bool
	list                        ui.ListState
	rows                        []dashboardPickerRow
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
	view.list.Label = func(index int) string {
		if index < 0 || index >= len(view.rows) {
			return ""
		}
		row := view.rows[index]
		if row.header != "" {
			return row.header
		}
		return row.hosts[0].Label
	}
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
		host, ok := state.hostByID(uint32(item(id)))
		if !ok || host.CatalogID == "" {
			return true
		}
		// The saved order includes hosts outside the current filter.
		if state.startupHostSelected(host) {
			state.startupHosts = slices.DeleteFunc(state.startupHosts, func(candidate string) bool { return candidate == host.CatalogID })
		} else {
			state.startupHosts = cleanStartupHosts(append(state.startupHosts, host.CatalogID))
		}
	default:
		return false
	}
	state.save()
	return true
}

func (state *State) startupHostsScroll(event gfx.ScrollEvent) gfx.EventResult {
	if state.modal != modalStartupHosts {
		return gfx.EventResult{}
	}
	if !state.startupEnabled || !state.startupHostsSettingVisible() {
		state.closeModal()
		return gfx.EventResult{Handled: true, Repaint: true}
	}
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
	if event.Release || event.Key != gfx.KeyEscape {
		return gfx.EventResult{}
	}
	view := &state.startupHostsDialog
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
// A checkbox changes the counts and cards, but keeps the user at the same row.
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
	for _, name := range names {
		group := byName[name]
		if len(group.hosts) == 0 {
			continue
		}
		rows = append(rows, dashboardPickerRow{
			header: fmt.Sprintf("%s  %d / %d", state.dashboardGroupLabel(group.name), len(group.hosts), group.total),
		})
		for i := 0; i < len(group.hosts); i += columns {
			rows = append(rows, dashboardPickerRow{hosts: group.hosts[i:min(i+columns, len(group.hosts))]})
		}
	}
	view.rows = rows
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
		if len(view.rows) == 0 {
			empty := m.HostPickerNoMatches
			if view.total == 0 {
				empty = m.HostsEmpty
			}
			ui.Text(empty).FontSize(12).Color(state.pal.muted).Grow(1).Basis(0).MinHeight(0)
			return
		}
		ui.List(&view.list, len(view.rows), func(row ui.ListRow) {
			state.declareStartupHostRow(row, cardW)
		}).Grow(1).Basis(0).MinHeight(0).Scrollbars().ScrollbarSize(catalogBarGutter).Label(m.SettingsStartupRow)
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

func (state *State) declareStartupHostRow(row ui.ListRow, cardW float32) {
	view := &state.startupHostsDialog
	if row.Index < 0 || row.Index >= len(view.rows) {
		return
	}
	entry := view.rows[row.Index]
	if entry.header != "" {
		row.Element.Height(24).PadX(2).Gap(6).Items(ui.Center).Background(ui.PageTheme().Popover).Children(func() {
			ui.Icon(lucideIcons[iconFolderOpen]).Size(14, 14).Color(state.pal.muted).Shrink(0)
			ui.Text(entry.header).FontSize(12).Color(state.pal.muted).Weight(gfx.WeightMedium).Ellipsis().Grow(1)
		})
		return
	}
	row.Element.Height(40).Items(ui.Center).Gap(8).Children(func() {
		for _, host := range entry.hosts {
			state.declareDashboardHostChoice(host, hitStartupHostsList.At(int(host.ID)), view.chosen[host.CatalogID], false, cardW)
		}
	})
}
