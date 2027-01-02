package workbench

import (
	"fmt"
	"slices"
	"strings"

	"github.com/vivaui/viva/ui"
	"motty/internal/i18n"
)

var (
	hitDashboardSelectedOnly = tree.ID(dashboardHits, "selected-only")
	hitDashboardGroupList    = tree.Sub(dashboardHits, tree.Name("group-option"))
)

type dashboardPickerGroup struct {
	name    string
	total   int
	hosts   []Host
	missing []int
}

// dashboardPickerRow is one row of the virtual host list: a group header, or up
// to a row's worth of the group's cards, either saved hosts or selections that
// no longer name an eligible host (their places in the selection).
type dashboardPickerRow struct {
	header  string // the group's title, when the row heads a section
	hosts   []Host
	missing []int
}

// dashboardPickerKey is everything the picker's rows are made of. The picker
// compares it on each paint and rebuilds its rows only when it changed, so an
// unchanged repaint over a catalog of thousands groups and filters nothing.
type dashboardPickerKey struct {
	hosts, selection uint64 // fingerprints of the fields read from each host, and of the selection
	count, selected  int
	query, group     string
	groupFilter      bool
	selectedOnly     bool
	columns          int
	language         i18n.Language
}

// filter reports whether two keys show different hosts by the user's choice of
// filter, which takes the list back to its top; a change of selection or of the
// catalog keeps the place.
func (key dashboardPickerKey) filter(other dashboardPickerKey) bool {
	return key.query != other.query || key.group != other.group || key.groupFilter != other.groupFilter || key.selectedOnly != other.selectedOnly
}

// dashboardPicker is the host picker's virtual list and the rows it shows. The
// list declares only the rows on screen, so a catalog of thousands of hosts
// lays out and paints a screenful of cards rather than all of them. A group's
// header stays at the top of the list while its cards scroll under it, so the
// user always sees which group the cards on screen belong to.
type dashboardPicker struct {
	list     ui.ListState
	listInit bool
	rows     []dashboardPickerRow
	key      dashboardPickerKey
	ready    bool
	// chosen holds the selection as a set, for the cards' checks.
	chosen map[string]bool
	// total and shown count the hosts in the picker and those the filters
	// leave; matches and matchesChosen count the saved hosts the filters
	// leave and how many of them are selected, for the select-all checkbox.
	total, shown, matches, matchesChosen int
}

// pickerHash is an FNV-1a fingerprint.
type pickerHash uint64

func newPickerHash() pickerHash { return 14695981039346656037 }

func (hash *pickerHash) text(value string) {
	for i := 0; i < len(value); i++ {
		*hash = (*hash ^ pickerHash(value[i])) * 1099511628211
	}
	// 0xff never occurs in UTF-8, so it ends one string unambiguously.
	*hash = (*hash ^ 0xff) * 1099511628211
}

func (hash *pickerHash) number(value uint32) {
	for shift := 0; shift < 32; shift += 8 {
		*hash = (*hash ^ pickerHash(byte(value>>shift))) * 1099511628211
	}
}

// dashboardPickerKey fingerprints the fields of each host the picker groups,
// filters and draws by, the selection and the filters.
func (s *State) dashboardPickerKey(columns int) dashboardPickerKey {
	e := &s.dashboard.editor
	hosts := newPickerHash()
	hashHost := func(h *Host) {
		eligible := uint32(0)
		if dashboardHostEligible(*h) {
			eligible = 1
		}
		hosts.number(h.ID)
		hosts.number(eligible)
		hosts.text(h.CatalogID)
		hosts.text(h.Label)
		hosts.text(h.Address)
		hosts.text(h.User)
		hosts.text(h.Group)
		hosts.text(h.Tags)
		hosts.text(h.Color)
	}
	// This computer's label carries the machine's name, so a hostname or
	// language change must rebuild the rows as a host edit does.
	local := s.dashboardLocalHost()
	hashHost(&local)
	for index := range s.hosts {
		hashHost(&s.hosts[index])
	}
	selection := newPickerHash()
	for _, id := range e.selected {
		selection.text(id)
	}
	return dashboardPickerKey{
		hosts: uint64(hosts), selection: uint64(selection),
		count: len(s.hosts) + 1, selected: len(e.selected),
		query:        strings.ToLower(strings.TrimSpace(e.query.String())),
		group:        e.group,
		groupFilter:  e.groupFilter,
		selectedOnly: e.selectedOnly,
		columns:      columns,
		language:     s.language,
	}
}

// ensureDashboardPicker rebuilds the picker's rows, counts and selection set
// when what they are made of changed since the last paint. A change of filter
// returns the list to its top.
func (s *State) ensureDashboardPicker(columns int) {
	e := &s.dashboard.editor
	p := &e.picker
	key := s.dashboardPickerKey(columns)
	if p.ready && p.key == key {
		return
	}
	if p.ready && p.key.filter(key) {
		e.scroll = 0
	}
	groups, total, shown := s.dashboardPickerGroups()
	if p.chosen == nil {
		p.chosen = make(map[string]bool, len(e.selected))
	}
	clear(p.chosen)
	for _, id := range e.selected {
		p.chosen[id] = true
	}
	p.matches, p.matchesChosen = 0, 0
	rows := p.rows[:0]
	for _, group := range groups {
		rows = append(rows, dashboardPickerRow{
			header: fmt.Sprintf("%s  %d / %d", s.dashboardGroupLabel(group.name), len(group.hosts)+len(group.missing), group.total),
		})
		for i := 0; i < len(group.hosts); i += columns {
			rows = append(rows, dashboardPickerRow{hosts: group.hosts[i:min(i+columns, len(group.hosts))]})
		}
		for i := 0; i < len(group.missing); i += columns {
			rows = append(rows, dashboardPickerRow{missing: group.missing[i:min(i+columns, len(group.missing))]})
		}
		for _, host := range group.hosts {
			p.matches++
			if p.chosen[host.CatalogID] {
				p.matchesChosen++
			}
		}
	}
	p.rows, p.total, p.shown = rows, total, shown
	p.key, p.ready = key, true
}

// Filtering changes only the displayed catalog; the selection and its order
// remain shared with the order tab, including hosts outside the active filter.
func (s *State) dashboardPickerGroups() ([]dashboardPickerGroup, int, int) {
	e := &s.dashboard.editor
	query := strings.ToLower(strings.TrimSpace(e.query.String()))
	byName := make(map[string]*dashboardPickerGroup)
	total, shown := 0, 0
	selected := make(map[string]bool, len(e.selected))
	known := make(map[string]bool, len(s.hosts)+1)
	for _, id := range e.selected {
		selected[id] = true
	}
	addHost := func(h Host) {
		known[h.CatalogID] = dashboardHostEligible(h)
		if !dashboardHostEligible(h) {
			return
		}
		name := strings.TrimSpace(h.Group)
		group := byName[name]
		if group == nil {
			group = &dashboardPickerGroup{name: name}
			byName[name] = group
		}
		group.total++
		total++
		if e.groupFilter && name != e.group {
			return
		}
		if e.selectedOnly && !selected[h.CatalogID] {
			return
		}
		if query != "" && !strings.Contains(strings.ToLower(h.Label+" "+h.Address+" "+h.User+" "+h.Group+" "+h.Tags), query) {
			return
		}
		group.hosts = append(group.hosts, h)
		shown++
	}
	addHost(s.dashboardLocalHost())
	for _, h := range s.hosts {
		addHost(h)
	}
	e.groups = e.groups[:0]
	for name := range byName {
		e.groups = append(e.groups, name)
	}
	slices.Sort(e.groups)
	groups := make([]dashboardPickerGroup, 0, len(e.groups)+1)
	for _, name := range e.groups {
		if g := byName[name]; len(g.hosts) > 0 {
			groups = append(groups, *g)
		}
	}
	missing := dashboardPickerGroup{name: s.messages.Dashboard.UnavailableHosts}
	for i, id := range e.selected {
		if known[id] {
			continue
		}
		total++
		missing.total++
		searchText := s.messages.Dashboard.Missing + " " + s.messages.Dashboard.UnavailableHosts + " " + id
		if host, exists := s.dashboardHost(id); exists {
			searchText += " " + host.Label + " " + host.Address + " " + host.User + " " + host.Group + " " + host.Tags
		}
		if !e.groupFilter && (query == "" || strings.Contains(strings.ToLower(searchText), query)) {
			missing.missing = append(missing.missing, i)
			shown++
		}
	}
	if len(missing.missing) > 0 {
		groups = append(groups, missing)
	}
	return groups, total, shown
}

func dashboardPickerColumns(width float32) int {
	return max(1, min(3, int((width+8)/218)))
}

func (s *State) dashboardGroupLabel(name string) string {
	if name == "" {
		return s.messages.Dashboard.Ungrouped
	}
	return name
}
