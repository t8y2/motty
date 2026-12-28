package workbench

import (
	"fmt"
	"slices"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/i18n"
)

// The hosts open to agents are chosen in a dialog of their own, opened by the
// Select hosts button beside the mode choice. It borrows the monitor panel
// creator's grouped cards and color tints; each card is a checkbox: checking or
// unchecking a host opens or closes it to agents at once and saves, replacing
// a bulk mode with the per-host choice. The dialog is a page control, so the
// page owns its focus, hits, scrolling and keyboard; the list virtualizes its
// rows so a catalog of thousands paints only what is on screen.

var (
	hitAgentHostsClose = tree.ID(aiSettingsHits, "agent-hosts-close")
	hitAgentHostsQuery = tree.ID(aiSettingsHits, "agent-hosts-query")
	hitAgentHostsList  = tree.Sub(aiSettingsHits, tree.Name("agent-host-option"))
)

// agentHostRow is one virtual row: a group header, or up to a row's worth of
// host cards.
type agentHostRow struct {
	header string
	hosts  []Host
}

// agentHostRowsKey is everything the rows are made of. Rows rebuild only when
// one of these changes; a change of the query, width or language returns the
// list to its top, while opening or closing a host keeps the place.
type agentHostRowsKey struct {
	hosts, selection uint64
	count, selected  int
	query            string
	columns          int
	language         i18n.Language
}

func (key agentHostRowsKey) filter(other agentHostRowsKey) bool {
	return key.query != other.query || key.columns != other.columns || key.language != other.language
}

type agentHostsViewUI struct {
	query      text.Editor
	queryField ui.Field
	queryBound bool
	list       ui.ListState
	listInit   bool
	rows       []agentHostRow
	rowsKey    agentHostRowsKey
	rowsReady  bool
	total      int
	shown      int
	open       int
}

func (state *State) openAgentHostsView() {
	state.ai.cfg.agentHostsView = agentHostsViewUI{}
	state.modal = modalAgentHosts
}

func (state *State) agentHostsEditor(hit gfx.ID) *text.Editor {
	if state.modal == modalAgentHosts && hit == hitAgentHostsQuery {
		state.ai.cfg.agentHostsView.query.Restrict(sftpFilterRune, 256)
		return &state.ai.cfg.agentHostsView.query
	}
	return nil
}

func (state *State) clickAgentHosts(id gfx.ID) bool {
	if state.modal != modalAgentHosts {
		return false
	}
	switch {
	case id == hitAgentHostsClose:
		state.closeModal()
		return true
	case id.Scope() == hitAgentHostsList:
		if host, ok := state.hostByID(uint32(item(id))); ok && host.supportsAgent() {
			state.toggleAgentHostAccess(host)
		}
		return true
	}
	return false
}

// agentHostsScroll gives the wheel to the page's own list in the dialog, as the
// dashboard does: the page hands it to the scroll area under the pointer.
func (state *State) agentHostsScroll(event gfx.ScrollEvent) gfx.EventResult {
	if state.modal != modalAgentHosts {
		return gfx.EventResult{}
	}
	result := state.windowPage().Wheel(event)
	result.Handled = true
	return result
}

func (state *State) agentHostsKey(event gfx.KeyEvent) gfx.EventResult {
	if state.modal != modalAgentHosts || event.Release {
		return gfx.EventResult{}
	}
	view := &state.ai.cfg.agentHostsView
	if event.Key == gfx.KeyEscape {
		if _, composing := view.query.Composition(); composing && event.Target == hitAgentHostsQuery {
			return gfx.EventResult{Handled: true}
		}
		if event.Target == hitAgentHostsQuery && view.query.RuneCount() > 0 {
			view.query = *text.NewEditor("")
			return gfx.EventResult{Handled: true, Repaint: true, Focus: hitAgentHostsQuery}
		}
		state.closeModal()
		return gfx.EventResult{Handled: true, Repaint: true, Focus: hitAISetAgentHostsView, FocusVisible: true}
	}
	return gfx.EventResult{}
}

// agentHostsGroups buckets every eligible host by its catalog group, in name order,
// keeping only the names the query matches. total counts all eligible hosts; shown
// counts the ones the filter leaves; open counts those open to agents.
func (state *State) agentHostsGroups() ([]dashboardPickerGroup, int, int, int) {
	view := &state.ai.cfg.agentHostsView
	query := strings.ToLower(strings.TrimSpace(view.query.String()))
	byName := make(map[string]*dashboardPickerGroup)
	total, shown, open := 0, 0, 0
	for index := range state.hosts {
		host := state.hosts[index]
		if !host.supportsAgent() {
			continue
		}
		total++
		if state.agentHosts[host.CatalogID] {
			open++
		}
		name := strings.TrimSpace(host.Group)
		group := byName[name]
		if group == nil {
			group = &dashboardPickerGroup{name: name}
			byName[name] = group
		}
		group.total++
		if query != "" && !strings.Contains(strings.ToLower(host.Label+" "+state.hostProtocolTagLabel(host)+" "+host.Address+" "+host.User+" "+host.Group+" "+host.Tags), query) {
			continue
		}
		group.hosts = append(group.hosts, host)
		shown++
	}
	names := make([]string, 0, len(byName))
	for name := range byName {
		names = append(names, name)
	}
	slices.Sort(names)
	groups := make([]dashboardPickerGroup, 0, len(names))
	for _, name := range names {
		if group := byName[name]; len(group.hosts) > 0 {
			groups = append(groups, *group)
		}
	}
	return groups, total, shown, open
}

// agentHostRowsKey fingerprints the fields of each eligible host the list groups,
// filters and draws by, plus which hosts are open to agents.
func (state *State) agentHostRowsKey(columns int) agentHostRowsKey {
	view := &state.ai.cfg.agentHostsView
	hosts, selection := newPickerHash(), newPickerHash()
	count, open := 0, 0
	for index := range state.hosts {
		host := &state.hosts[index]
		if !host.supportsAgent() {
			continue
		}
		count++
		hosts.number(host.ID)
		hosts.text(host.CatalogID)
		hosts.number(uint32(host.Protocol))
		hosts.text(string(host.FTPMode))
		hosts.text(host.Label)
		hosts.text(host.Address)
		hosts.text(host.User)
		hosts.text(host.Group)
		hosts.text(host.Tags)
		hosts.text(host.Color)
		if state.agentHosts[host.CatalogID] {
			open++
			selection.text(host.CatalogID)
		}
	}
	return agentHostRowsKey{
		hosts: uint64(hosts), selection: uint64(selection),
		count: count, selected: open,
		query:    strings.ToLower(strings.TrimSpace(view.query.String())),
		columns:  columns,
		language: state.language,
	}
}

// ensureAgentHostRows rebuilds the virtual row model only when the hosts, the
// selection, the query or the column count changed, so an unchanged paint
// allocates nothing. A new model returns the list to the top only when a
// filter changed what it shows, not when a card was checked.
func (state *State) ensureAgentHostRows(columns int) {
	view := &state.ai.cfg.agentHostsView
	key := state.agentHostRowsKey(columns)
	if view.rowsReady && view.rowsKey == key {
		return
	}
	reset := !view.rowsReady || view.rowsKey.filter(key)
	groups, total, shown, open := state.agentHostsGroups()
	rows := make([]agentHostRow, 0, len(groups)+(total+columns-1)/columns)
	for _, group := range groups {
		rows = append(rows, agentHostRow{
			header: fmt.Sprintf("%s  %d / %d", state.dashboardGroupLabel(group.name), len(group.hosts), group.total),
		})
		for i := 0; i < len(group.hosts); i += columns {
			rows = append(rows, agentHostRow{hosts: group.hosts[i:min(i+columns, len(group.hosts))]})
		}
	}
	view.rows, view.total, view.shown, view.open = rows, total, shown, open
	view.rowsKey, view.rowsReady = key, true
	if reset {
		view.list.ScrollTo(0, ui.ListStart)
	}
}

func (state *State) declareAgentHostsDialog() {
	if state.modal != modalAgentHosts {
		return
	}
	view, m := &state.ai.cfg.agentHostsView, state.messages.AISettings
	dialog := ui.Dialog(ui.DialogSpec{
		Title: m.AgentHosts, Width: 780, Height: min(620, max(420, dialogViewport().Height-160)),
		Layer: dialogLayer, Scope: dialogScope, NoClose: true, CloseID: hitAgentHostsClose,
		InitialFocusID: hitAgentHostsQuery,
	})
	dialog.Body(func() {
		// The cards fill the body the dialog actually gives its content, less the
		// list's scrollbar lane, so the last column never runs under the edge.
		body := dialogContentRect(ui.Canvas(), *ui.PageTheme(), dialogViewport(), 780, "", 0).Body
		inner := max(body.Width-catalogBarGutter, 200)
		columns := dashboardPickerColumns(inner - 12)
		cardW := (inner - float32(columns-1)*8) / float32(columns)
		state.ensureAgentHostRows(columns)
		countText := fmt.Sprintf(m.AgentHostsCountFmt, view.open)
		if strings.TrimSpace(view.query.String()) != "" {
			countText = fmt.Sprintf(m.AgentHostsSearchCountFmt, view.shown, view.total)
		}
		ui.Row().Height(32).Shrink(0).FillWidth().Items(ui.Center).Children(func() {
			ui.Spacer()
			ui.Text(countText).FontSize(12).Color(state.pal.muted).Ellipsis()
		})
		if !view.queryBound {
			view.queryField.Bind(&view.query)
			view.queryBound = true
		}
		ui.TextField(&view.queryField, m.AgentHostsSearch, m.AgentHostsSearch, ui.WithID(hitAgentHostsQuery)).
			Icon(lucideIcons[iconSearch]).Height(34).FillWidth().Shrink(0)
		if len(view.rows) == 0 {
			empty := m.AgentHostsSearchEmpty
			if view.total == 0 {
				empty = m.AgentHostsEmpty
			}
			ui.Text(empty).FontSize(12).Color(state.pal.muted).Grow(1).Basis(0).MinHeight(0)
		} else {
			list := &view.list
			if !view.listInit {
				view.listInit = true
				list.Label = func(index int) string {
					if index < 0 || index >= len(view.rows) {
						return ""
					}
					if row := view.rows[index]; row.header != "" {
						return row.header
					} else if len(row.hosts) > 0 {
						return row.hosts[0].Label
					}
					return ""
				}
				list.Header = func(index int) bool {
					return index >= 0 && index < len(view.rows) && view.rows[index].header != ""
				}
			}
			ui.List(list, len(view.rows), func(row ui.ListRow) {
				state.declareAgentHostRow(row, cardW)
			}).Grow(1).Basis(0).MinHeight(0).Scrollbars().ScrollbarSize(catalogBarGutter).Label(m.AgentHosts)
		}
		ui.Text(m.AgentHostsSearchHint).FontSize(12).Color(state.pal.muted).Height(20).LineHeight(20).Shrink(0).Ellipsis()
	})
	dialog.Footer(func() {
		state.dialogActionFooter(components.ButtonAction{ID: hitAgentHostsClose, Label: m.AgentHostsClose, Variant: components.ButtonSecondary})
	})
}

func (state *State) declareAgentHostRow(row ui.ListRow, cardW float32) {
	view := &state.ai.cfg.agentHostsView
	if row.Index < 0 || row.Index >= len(view.rows) {
		return
	}
	entry := view.rows[row.Index]
	if entry.header != "" {
		// The header pins over its group's cards as they scroll under it, so it
		// is opaque.
		row.Element.Height(24).PadX(2).Gap(6).Items(ui.Center).Background(ui.PageTheme().Popover).Children(func() {
			ui.Icon(lucideIcons[iconFolderOpen]).Size(14, 14).Color(state.pal.muted).Shrink(0)
			ui.Text(entry.header).FontSize(12).Color(state.pal.muted).Weight(gfx.WeightMedium).Ellipsis().Grow(1)
		})
		return
	}
	row.Element.Height(40).Items(ui.Center).Children(func() {
		ui.Row().FillWidth().Gap(8).Children(func() {
			for _, host := range entry.hosts {
				state.declareAgentHostCard(host, cardW)
			}
		})
	})
}

// declareAgentHostCard declares the creator's host card as a page checkbox,
// as the dashboard picker does: checked while the host is open to agents.
func (state *State) declareAgentHostCard(host Host, width float32) {
	selected := state.agentHosts[host.CatalogID]
	label := host.Label
	if host.Protocol == protocolFTP {
		label = state.hostProtocolTagLabel(host) + " · " + label
	}
	background := state.pal.surface
	if selected {
		background = state.pal.accentSoft
	}
	row := ui.Row().Height(36).Shrink(0).Width(width).PadX(8).Gap(8).Items(ui.Center).
		Radius(radius.control).Border(1, state.pal.line).
		Background(tintHostSurface(background, host.Color, .10)).
		HitWith(hitAgentHostsList.At(int(host.ID)), label, gfx.HitOptions{Role: gfx.RoleCheckbox, Checked: selected})
	row.Children(func() {
		ui.Slot().Size(16, 16).Shrink(0).Draw(func(d *ui.DrawContext) {
			paintDashboardCardCheck(d.Canvas, d.Rect, selected)
		})
		ui.Text(label).FontSize(13).Weight(gfx.WeightMedium).Color(state.pal.text).Ellipsis().Grow(1)
	})
}
