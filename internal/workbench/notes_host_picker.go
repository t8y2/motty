package workbench

import (
	"math"
	"slices"
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/i18n"
	"motty/internal/workbench/icons"
)

var hitNoteGroupSelect = tree.Sub(notesHits, tree.Name("host-picker-group-select"))

var hitNoteHostGroups = tree.Sub(notesHits, tree.Name("host-picker-group"))

func (s *State) notePopupSize(n *notesUI) (float32, float32) {
	viewport := ui.PageBounds()
	return notePopupExtent(n.view.documentBounds.Width, viewport.Width, viewport.Height, n.view.popup == "hosts")
}

// notePopupExtent is the size of a notes picker over a document docWidth wide in
// a window windowWidth by windowHeight.
func notePopupExtent(docWidth, windowWidth, windowHeight float32, hosts bool) (float32, float32) {
	width := docWidth / 2
	if hosts {
		width = docWidth
	}
	return min(max(width, 340), max(1, windowWidth-24)), windowHeight * .6
}

// noteHostPickerRow is one row of the picker's virtual list: a group's header,
// or a run of the group's host cards laid side by side.
type noteHostPickerRow struct {
	group      bool
	key, label string
	expanded   bool
	// lead is the space above a header that separates it from the group before.
	lead  float32
	inset float32
	// cards are the hosts of a run, each cardWidth wide.
	cards     []noteHostPickerCard
	cardWidth float32
}

type noteHostPickerCard struct{ key, label string }

const (
	noteHostGroupHeight = 28 // the header's own height
	noteHostGroupPitch  = 32 // the header and the gap below it
	noteHostGroupLead   = 12 // the gap above every header but the first
	noteHostCardHeight  = 40
	noteHostCardPitch   = 48 // a row of cards and the gap below it
)

// height is the room the row takes in the list, as the list measures it.
func (row noteHostPickerRow) height() float32 {
	if row.group {
		return row.lead + noteHostGroupPitch
	}
	return noteHostCardPitch
}

// noteHostPickerKey is everything the picker's rows are made of. The picker
// compares it on each paint and rebuilds its rows only when it changed, so an
// unchanged repaint over a catalog of thousands of hosts filters and sorts
// nothing.
type noteHostPickerKey struct {
	hosts, groups, collapsed uint64
	hostCount, groupCount    int
	query                    string
	width                    uint32
	language                 i18n.Language
}

// noteHostPicker is the host picker's virtual list and the rows it shows.
type noteHostPicker struct {
	list     ui.ListState
	listInit bool
	rows     []noteHostPickerRow
	height   float32
	key      noteHostPickerKey
	ready    bool
}

func (s *State) noteHostPickerKey(width float32, query string) noteHostPickerKey {
	hosts := newPickerHash()
	for index := range s.hosts {
		h := &s.hosts[index]
		hosts.text(h.CatalogID)
		hosts.text(h.Label)
		hosts.text(h.Address)
		hosts.text(h.User)
		hosts.text(h.Group)
	}
	groups := newPickerHash()
	for index := range s.hostGroups {
		g := &s.hostGroups[index]
		groups.text(g.Name)
		groups.text(g.Label)
		groups.number(uint32(g.Order))
		flags := uint32(0)
		if g.Explicit {
			flags |= 1
		}
		if g.Pinned {
			flags |= 2
		}
		groups.number(flags)
	}
	// The collapsed set is a map: each entry is hashed on its own and the
	// results added, so the order the map is read in does not matter.
	var collapsed uint64
	for path, closed := range s.noteContent().view.hostPickerCollapsed {
		if closed {
			entry := newPickerHash()
			entry.text(path)
			collapsed += uint64(entry)
		}
	}
	return noteHostPickerKey{
		hosts: uint64(hosts), groups: uint64(groups), collapsed: collapsed,
		hostCount: len(s.hosts), groupCount: len(s.hostGroups),
		query: strings.ToLower(strings.TrimSpace(query)), width: math.Float32bits(width), language: s.language,
	}
}

// ensureNoteHostPicker rebuilds the picker's rows when what they are made of
// changed since the last paint, and reports whether a change of the query or
// of the width did, which takes the list back to its top.
func (s *State) ensureNoteHostPicker(width float32, query string) (*noteHostPicker, bool) {
	p := &s.noteContent().view.hostPicker
	key := s.noteHostPickerKey(width, query)
	if p.ready && p.key == key {
		return p, false
	}
	top := p.ready && p.key.query != key.query
	p.rows = s.layoutNoteHostPicker(p.rows[:0], width, query)
	p.height = 28
	if len(p.rows) > 0 {
		p.height = 0
		for _, row := range p.rows {
			p.height += row.height()
		}
	}
	// Building drops the collapse of groups that are gone, which the key sees.
	p.key, p.ready = s.noteHostPickerKey(width, query), true
	return p, top
}

// layoutNoteHostPicker appends the rows of the picker to rows, built from the
// full catalog, independently of the hosts page's visible rows.
func (s *State) layoutNoteHostPicker(rows []noteHostPickerRow, width float32, query string) []noteHostPickerRow {
	groups := map[string]hostGroup{}
	for _, g := range s.hostGroups {
		groups[g.Name] = g
	}
	for path := range groups {
		for strings.Contains(path, "/") {
			path = hostGroupParent(path)
			if _, ok := groups[path]; !ok {
				groups[path] = hostGroup{Name: path}
			}
		}
	}
	// The matched hosts by the group they sit in, and every group that holds a
	// matched host, directly or below it, found once for all of them.
	byGroup := map[string][]Host{}
	holds := map[string]bool{}
	query = strings.ToLower(strings.TrimSpace(query))
	for _, h := range s.hosts {
		path := strings.TrimSpace(h.Group)
		if _, ok := groups[path]; !ok {
			groups[path] = hostGroup{Name: path}
		}
		for strings.Contains(path, "/") {
			path = hostGroupParent(path)
			if _, ok := groups[path]; !ok {
				groups[path] = hostGroup{Name: path}
			}
		}
		if query != "" && !strings.Contains(strings.ToLower(h.Label+" "+h.Address+" "+h.User+" "+strings.TrimSpace(h.Group)), query) {
			continue
		}
		own := strings.TrimSpace(h.Group)
		byGroup[own] = append(byGroup[own], h)
		holds[own] = true
		for ancestor := own; strings.Contains(ancestor, "/"); {
			ancestor = hostGroupParent(ancestor)
			holds[ancestor] = true
		}
	}
	// Drop state for removed groups so a later group at that path starts open.
	for path := range s.noteContent().view.hostPickerCollapsed {
		if _, exists := groups[path]; !exists {
			delete(s.noteContent().view.hostPickerCollapsed, path)
		}
	}
	visible := map[string]bool{}
	for path, g := range groups {
		if path != "" && g.Explicit && (query == "" || strings.Contains(strings.ToLower(path), query)) {
			visible[path] = true
			for parent := path; strings.Contains(parent, "/"); {
				parent = hostGroupParent(parent)
				visible[parent] = true
			}
		}
	}
	paths := []string{}
	for path := range groups {
		if visible[path] || holds[path] {
			paths = append(paths, path)
		}
	}
	collator := s.hostNameCollator()
	slices.SortFunc(paths, func(a, b string) int {
		if a == b {
			return 0
		}
		if orderedHostGroupLess(collator, a, b, groups) {
			return -1
		}
		return 1
	})
	first := true
	for _, path := range paths {
		hidden := false
		parent := path
		for strings.Contains(parent, "/") {
			parent = hostGroupParent(parent)
			if query == "" && s.noteContent().view.hostPickerCollapsed[parent] {
				hidden = true
				break
			}
		}
		if hidden {
			continue
		}
		depth := min(strings.Count(path, "/"), 12)
		inset := min(float32(depth)*12, max(0, width-180))
		expanded := query != "" || !s.noteContent().view.hostPickerCollapsed[path]
		label := s.hostGroupLabel(groups[path])
		if path != "" {
			label = hostGroupLeaf(path)
		}
		lead := float32(0)
		if !first {
			lead = noteHostGroupLead
		}
		first = false
		rows = append(rows, noteHostPickerRow{group: true, key: path, label: label, expanded: expanded, lead: lead, inset: inset})
		if !expanded {
			continue
		}
		direct := byGroup[path]
		columns := max(1, int((width-inset+8)/188))
		cardWidth := (width - inset - float32(columns-1)*8) / float32(columns)
		for from := 0; from < len(direct); from += columns {
			run := direct[from:min(from+columns, len(direct))]
			cards := make([]noteHostPickerCard, len(run))
			for i, h := range run {
				cards[i] = noteHostPickerCard{key: h.CatalogID, label: noteHostLabel(noteHostFor(h))}
			}
			rows = append(rows, noteHostPickerRow{key: path, inset: inset, cards: cards, cardWidth: cardWidth})
		}
	}
	return rows
}

// declareNoteHostPopup declares the host picker over its trigger: the search,
// the group rows and the host cards, as page controls of the popover.
func (s *State) declareNoteHostPopup(n *notesUI) {
	v := &n.view
	p := &n.page
	theme := s.Theme()
	pad := theme.Metrics.PadSurface
	query := strings.ToLower(strings.TrimSpace(v.picker.String()))
	queryChanged := query != v.tagQuery
	if queryChanged {
		v.tagQuery = query
	}
	width, maxHeight := s.notePopupSize(n)
	picker, top := s.ensureNoteHostPicker(max(1, width-2*pad-12), query)
	contentHeight := min(maxHeight, 2*pad+38+picker.height)
	anchor, anchored := p.anchorBox(n)
	if !anchored {
		v.popup = ""
		return
	}
	open := true
	ui.Popover(anchor, &open, ui.PopoverSpec{
		Scope: hitNoteDismiss, DismissID: hitNoteDismiss, ConsumeOutsidePress: true,
		Side: s.notePopoverSide(), Align: ui.Start, Width: width, InitialFocusID: hitNotePicker,
	}, func() {
		ui.Column().Children(func() {
			p.picker.Bind(&v.picker)
			ui.TextField(&p.picker, s.noteText("Search hosts", "搜索主机", "Поиск хостов"), s.noteText("Search hosts", "搜索主机", "Поиск хостов"), ui.WithID(hitNotePicker)).
				Height(30).Grow(1)
		})
		listHeight := max(0, contentHeight-2*pad-38)
		if !picker.listInit {
			picker.listInit = true
			picker.list.Label = func(index int) string {
				if index < 0 || index >= len(picker.rows) {
					return ""
				}
				if row := picker.rows[index]; row.group || len(row.cards) == 0 {
					return row.label
				} else {
					return row.cards[0].label
				}
			}
			picker.list.NoTypeahead = true
		}
		if top || queryChanged {
			picker.list.ScrollTo(0, ui.ListStart)
		}
		ui.List(&picker.list, len(picker.rows), func(row ui.ListRow) {
			s.declareNoteHostPickerRow(row, picker, n)
		}).Height(listHeight).FillWidth().Scrollbars().Label(s.noteText("Hosts", "主机", "Хосты"))
		if len(picker.rows) == 0 {
			ui.Text(s.noteText("No hosts", "暂无主机", "Нет хостов")).FontSize(12).Color(s.pal.muted)
		}
	})
	if !open {
		v.popup = ""
	}
}

// declareNoteHostPickerRow declares one row of the picker: a group's header,
// or the cards of a run of the group's hosts.
func (s *State) declareNoteHostPickerRow(row ui.ListRow, picker *noteHostPicker, n *notesUI) {
	if row.Index < 0 || row.Index >= len(picker.rows) {
		return
	}
	entry := picker.rows[row.Index]
	theme := s.Theme()

	tags := noteWords(n.tags.String())
	if entry.group {
		// The row holds the gap above the header and below it, so the list
		// measures and scrolls by all of it.
		row.Element.Height(entry.height()).PadSides(entry.lead, 0, noteHostGroupPitch-noteHostGroupHeight, entry.inset).Children(func() {
			groupID := hitNoteHostGroups.At(s.noteTagToken(entry.key))
			ui.Row().FillWidth().Height(noteHostGroupHeight).Items(ui.Center).Radius(6).Background(s.pal.surfaceSoft).
				HitWith(groupID, entry.label, gfx.HitOptions{Role: gfx.RoleButton, Expanded: entry.expanded, Expandable: true}).
				Children(func() {
					icon := icons.ChevronRight
					if entry.expanded {
						icon = icons.ChevronDown
					}
					ui.Icon(icon).Size(16, 16).Color(s.pal.muted).MarginSides(0, 0, 0, 8).Shrink(0)
					ui.Text(entry.label).FontSize(16).Weight(gfx.WeightSemibold).Color(s.pal.text).Ellipsis().MarginSides(0, 6, 0, 8).Grow(1)
					if entry.key != "" {
						ui.Checkbox(s.pageFlag(noteHasGroup(tags, entry.key)), "").
							Hit(hitNoteGroupSelect.At(s.noteTagToken(entry.key)), entry.key).Size(16, 16).Shrink(0)
					}
				})
		})
		return
	}
	// The row holds the cards and the gap below them.
	row.Element.Height(entry.height()).PadSides(0, 0, noteHostCardPitch-noteHostCardHeight, entry.inset).Gap(8).Items(ui.Start).Children(func() {
		for _, card := range entry.cards {
			id := hitNoteHostRows.At(s.noteTagToken(card.key))
			selected := noteHasHost(tags, card.key)
			cardColor := theme.Card
			if selected {
				cardColor = theme.Secondary
			} else if ui.Canvas().Hovered() == id {
				cardColor = s.pal.surfaceSoft
			}
			ui.Row().Width(entry.cardWidth).Height(noteHostCardHeight).Shrink(0).Items(ui.Center).
				Radius(gfx.RadiusOutset(theme.Metrics.RadiusSurface, 4)).Background(cardColor).
				LabelFor(id).Children(func() {
				ui.Slot().Size(20, 20).Shrink(0).Draw(func(d *ui.DrawContext) {
					s.paintNoteHostIcon(d.Canvas, card.key, d.Rect, cardColor)
				})
				ui.Text(card.label).FontSize(theme.Metrics.FontSizeM).Weight(gfx.WeightMedium).Color(s.pal.text).
					Ellipsis().Grow(1).MarginSides(0, 8, 0, 8)
				ui.Checkbox(s.pageFlag(selected), "").Hit(id, card.label).Size(16, 16).Shrink(0).MarginSides(0, 10, 0, 0)
			})
		}
	})
}
