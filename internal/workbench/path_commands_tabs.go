package workbench

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// The Folder Favorites and Log Paths tabs of the Paths & Commands page work the
// same way: a table of rows gathered from data the rest of the program already
// keeps, with a checkbox in front, a sort and a value filter on the header, a
// menu on every row, widths its dividers drag, and an editor for adding and
// editing a row. This file is that table; each tab's own file says where its
// rows come from and how the editor writes them back.

// pathTabRow is one painted row: the three cells the table shows, and the values
// that find the rows behind the page again.
type pathTabRow struct {
	cells [3]string
	// local marks a favorites row kept on this computer. name and path name a log
	// path row, and scope is the hosts a remote row belongs to.
	local bool
	name  string
	path  string
	scope []string
}

// copyPathTabRow copies a row's scope, so a row kept in a menu still names the
// hosts it was painted with once the table rebuilds its rows.
func copyPathTabRow(row pathTabRow) pathTabRow {
	row.scope = append([]string(nil), row.scope...)
	return row
}

// pathTab is one data tab of the page: the rows rebuilt from the data behind it,
// the order the sort and the filters leave them in, the ticks, and the layout and
// menu state the tab keeps between paints.
type pathTab struct {
	kind uint8 // pathTabFavorites or pathTabLogPaths

	rows   []pathTabRow
	order  []int
	source pathTabSource
	table  ui.TableState
	// checked holds the ticks of the painted rows.
	checked ui.Selection
	columns [3]components.TableColumn

	// filters are the values each column keeps, empty for every value; only the
	// columns with a filter button read it.
	filters    [3]map[string]bool
	filterOpen bool
	filterCol  int
	filterAt   gfx.Point
	filterVals []string

	// colWidths are the drag-adjusted widths of the two fixed columns; the third
	// column fills what the table has left, and the table scrolls sideways when
	// that would fall below its minimum, so a narrow window clips no column.
	colWidths  [2]float32
	drawWidths [3]float32
	flexW      float32
	colInit    bool
	colResize  pathCommandColumnResize

	rowMenu    bool
	rowMenuAt  gfx.Point
	rowMenuRow pathTabRow
}

// pathTabSource reads a tab's cells through the painted order, so a sort never
// reaches the rows behind the page.
type pathTabSource struct {
	tab *pathTab
}

func (source *pathTabSource) Len() int {
	if source.tab == nil {
		return 0
	}
	return len(source.tab.order)
}

func (source *pathTabSource) Cell(row, column int) string {
	if source.tab == nil {
		return ""
	}
	if cells, ok := source.tab.cell(row, column); ok {
		return cells
	}
	return ""
}

// cell is the text of one painted cell.
func (tab *pathTab) cell(row, column int) (string, bool) {
	if row < 0 || row >= len(tab.order) || column < 0 || column >= 3 {
		return "", false
	}
	index := tab.order[row]
	if index < 0 || index >= len(tab.rows) {
		return "", false
	}
	return tab.rows[index].cells[column], true
}

// rowAt is the row a painted row stands for.
func (tab *pathTab) rowAt(row int) pathTabRow {
	if row < 0 || row >= len(tab.order) {
		return pathTabRow{}
	}
	index := tab.order[row]
	if index < 0 || index >= len(tab.rows) {
		return pathTabRow{}
	}
	return copyPathTabRow(tab.rows[index])
}

// arrange rebuilds the painted order from the rows just gathered: the rows the
// column filters keep, sorted the way the header asks.
func (tab *pathTab) arrange(state *State) {
	order := tab.order[:0]
	for index := range tab.rows {
		if tab.passes(state, tab.rows[index]) {
			order = append(order, index)
		}
	}
	column, descending, sorted := tab.table.Sort()
	if sorted && column >= 0 && column < 3 {
		sort.SliceStable(order, func(a, b int) bool {
			left, right := tab.rows[order[a]].cells[column], tab.rows[order[b]].cells[column]
			cmp := strings.Compare(strings.ToLower(left), strings.ToLower(right))
			if descending {
				cmp = -cmp
			}
			return cmp < 0
		})
	}
	tab.order = order
}

// passes reports whether a row survives the filters: a column with values chosen
// keeps only the rows whose cell is one of them.
func (tab *pathTab) passes(state *State, row pathTabRow) bool {
	for column, chosen := range tab.filters {
		if len(chosen) == 0 {
			continue
		}
		// Column 2 is the scope: it keeps a row that carries any chosen server,
		// however many servers the row also names, rather than matching the
		// joined label as one value.
		if column == 2 {
			if !state.pathTabScopeMatches(row, chosen) {
				return false
			}
			continue
		}
		if !chosen[row.cells[column]] {
			return false
		}
	}
	return true
}

// pathTabScopeMatches reports whether the scope filter keeps a row: a chosen
// server it carries, the local label for a folder on this computer, or the
// global label when it names no server.
func (state *State) pathTabScopeMatches(row pathTabRow, chosen map[string]bool) bool {
	if row.local {
		return chosen[state.messages.Tools.PathFavoritesScopeLocal]
	}
	if len(row.scope) == 0 {
		return chosen[state.pathCommandScopeLabel(nil)]
	}
	for _, id := range row.scope {
		if chosen[state.pathCommandScopeLabel([]string{id})] {
			return true
		}
	}
	return false
}

// checkedRows maps the ticked painted rows to the rows behind them.
func pathTabCheckedRows(tab *pathTab) []pathTabRow {
	var out []pathTabRow
	for row := range tab.checked.All() {
		if row >= 0 && row < len(tab.order) {
			if index := tab.order[row]; index >= 0 && index < len(tab.rows) {
				out = append(out, copyPathTabRow(tab.rows[index]))
			}
		}
	}
	return out
}

// pathTabSpec is what a tab's table says about itself: its headings, which
// headings offer a filter, its columns' starting widths, and the line of text
// under it that counts its rows.
type pathTabSpec struct {
	titles     [3]string
	filterable [3]bool
	widths     [2]float32
	flexMin    float32
	countFmt   string
	divider    gfx.Scope
}

// The room a table takes from the section it fills: the checkbox column in front
// of the data, the body's padding and border, and the least width a column keeps
// when a narrow window compresses the chosen widths.
const (
	pathTabLeadColumn = float32(40)
	pathTabBodySides  = float32(36)
	pathTabMinColumn  = float32(64)
)

// declarePathTab declares a data tab's table: the columns with the last one
// filling what is left, the header's sort and filter presses, the row menu, the
// dividers a drag resizes, and the count under it.
func (state *State) declarePathTab(c ui.C, tab *pathTab, bounds gfx.Rect, spec pathTabSpec) {
	if !tab.colInit {
		tab.colWidths = spec.widths
		tab.colInit = true
	}
	tab.source.tab = tab
	tab.layoutColumns(bounds.Width, spec.flexMin)
	tab.columns = [3]components.TableColumn{
		{Title: spec.titles[0], Width: tab.drawWidths[0], Sortable: true},
		{Title: spec.titles[1], Width: tab.drawWidths[1], Sortable: true, Filterable: spec.filterable[1], Filtered: len(tab.filters[1]) > 0},
		{Title: spec.titles[2], Width: tab.drawWidths[2], Sortable: true, Filterable: spec.filterable[2], Filtered: len(tab.filters[2]) > 0},
	}
	divider := spec.divider
	table := ui.Table(c, &tab.table, ui.TableSpec{
		Rows:    hitPathCommandsRowList,
		Columns: tab.columns[:],
		Checked: &tab.checked,
		Source:  &tab.source,
	}).Grow(1).Shrink(1).DrawOver(func(d *ui.DrawContext) { state.paintPathTabColumnResize(d, tab, divider) })
	if column, ok := table.HeaderClicked(); ok {
		tab.table.SortBy(column)
		tab.checked.Clear()
		tab.arrange(state)
	}
	if column, ok := table.FilterClicked(); ok {
		state.openPathTabFilter(tab, column)
	}
	state.declarePathTabRowMenu(c, tab)
	state.declarePathTabFilterMenu(c, tab)
	state.pathCommandsRowPointer(c.Canvas())

	ui.Divider(c).Background(state.pal.line)
	ui.Row(c).Height(50).PadSides(8, 0, 0, 0).Gap(4).Items(ui.Start).Children(func() {
		ui.Text(c, fmt.Sprintf(spec.countFmt, len(tab.order))).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(state.pal.faint).LineHeight(22).Shrink(0)
	})
}

// layoutColumns works out the width of every column for this paint: the chosen
// widths while the last column can still fill the table, and the fixed columns
// compressed in proportion when the window is too narrow for them, so no column
// spills past the window. colWidths keeps the chosen widths, so widening the
// window restores them.
func (tab *pathTab) layoutColumns(sectionWidth, flexMin float32) {
	available := sectionWidth - pathTabBodySides - pathTabLeadColumn
	fixed := tab.colWidths[0] + tab.colWidths[1]
	flex := available - fixed
	if flex < flexMin {
		scale := float32(1)
		if fixed > 0 {
			scale = (available - flexMin) / fixed
		}
		scale = max(0, min(1, scale))
		for index := range tab.colWidths {
			tab.drawWidths[index] = max(pathTabMinColumn, tab.colWidths[index]*scale)
		}
		flex = max(flexMin, available-tab.drawWidths[0]-tab.drawWidths[1])
	} else {
		for index := range tab.colWidths {
			tab.drawWidths[index] = tab.colWidths[index]
		}
	}
	tab.drawWidths[2] = flex
	tab.flexW = flex
}

// ---- the row menu ----

// declarePathTabRowMenu declares the menu of the row a secondary press named.
func (state *State) declarePathTabRowMenu(c ui.C, tab *pathTab) {
	if !tab.rowMenu {
		return
	}
	if state.modal != modalNone || state.activeSection != sectionPathCommands || state.pathCommands.activeTab() != tab {
		tab.rowMenu = false
		return
	}
	m := state.messages.Tools
	var rows menuRows
	rows.add(components.ContextMenuItem{ID: hitPathCommandMenuEdit, Label: m.SnippetEdit, Icon: lucideIcons[iconPencil]})
	rows.separate()
	rows.add(components.ContextMenuItem{ID: hitPathCommandMenuDelete, Label: m.SnippetDelete, Icon: lucideIcons[iconTrash], Variant: components.ContextMenuItemDestructive})
	state.declareRowsMenu(c, &tab.rowMenu, tab.rowMenuAt, hitPathCommandRowMenuDismiss, &rows, func(id gfx.ID) {
		state.choosePathTabRowMenu(tab, id)
	})
}

func (state *State) choosePathTabRowMenu(tab *pathTab, id gfx.ID) {
	switch id {
	case hitPathCommandMenuEdit:
		state.openPathTabEdit(tab, tab.rowMenuRow)
	case hitPathCommandMenuDelete:
		state.openPathTabDelete(tab, []pathTabRow{tab.rowMenuRow})
	}
}

// openPathTabEdit opens the editor of the row, or the one that adds a row when
// the row is empty: each tab owns the dialog and the data it writes.
func (state *State) openPathTabEdit(tab *pathTab, row pathTabRow) {
	switch tab.kind {
	case pathTabLogPaths:
		state.openPathLogEdit(row)
	default:
		state.openPathFavoriteEdit(row)
	}
}

// openPathTabDelete asks before deleting the rows.
func (state *State) openPathTabDelete(tab *pathTab, rows []pathTabRow) {
	if len(rows) == 0 {
		return
	}
	del := &state.pathCommands.deleteDlg
	del.tab, del.targets, del.count = tab.kind, nil, len(rows)
	del.rows = append([]pathTabRow(nil), rows...)
	state.modal = modalPathCommandDelete
}

// ---- header filters ----

// openPathTabFilter opens the value menu of a column, over its heading.
func (state *State) openPathTabFilter(tab *pathTab, column int) {
	if column < 0 || column >= 3 {
		return
	}
	tab.filterCol = column
	if tab.filters[column] == nil {
		tab.filters[column] = make(map[string]bool)
	}
	values := tab.filterVals[:0]
	add := func(value string) {
		if !slices.Contains(values, value) {
			values = append(values, value)
		}
	}
	for index := range tab.rows {
		row := tab.rows[index]
		if column != 2 {
			add(row.cells[column])
			continue
		}
		// The scope filter lists servers, not a row's joined label.
		switch {
		case row.local:
			add(state.messages.Tools.PathFavoritesScopeLocal)
		case len(row.scope) == 0:
			add(state.pathCommandScopeLabel(nil))
		default:
			for _, id := range row.scope {
				add(state.pathCommandScopeLabel([]string{id}))
			}
		}
	}
	sort.Strings(values)
	tab.filterVals = values
	if rect, ok := tab.table.HeaderRect(column); ok {
		// Anchor under the funnel at the end of the heading, not its left edge.
		tab.filterAt = gfx.Point{X: rect.X + rect.Width - pathFilterButtonInset, Y: rect.Y + rect.Height}
	} else {
		tab.filterAt = gfx.Point{X: 200, Y: 160}
	}
	tab.filterOpen = true
}

func (state *State) declarePathTabFilterMenu(c ui.C, tab *pathTab) {
	if !tab.filterOpen {
		return
	}
	if state.modal != modalNone || state.activeSection != sectionPathCommands || state.pathCommands.activeTab() != tab {
		tab.filterOpen = false
		return
	}
	m := state.messages.Tools
	var rows menuRows
	for index, value := range tab.filterVals {
		label := value
		if value == "" {
			label = m.PathCommandsFilterNone
		}
		mark := "    "
		if tab.filters[tab.filterCol][value] {
			mark = "✓ "
		}
		rows.addStay(components.ContextMenuItem{ID: hitPathCommandFilterList.At(index), Label: mark + label})
	}
	rows.separate()
	rows.add(components.ContextMenuItem{ID: hitPathCommandFilterClear, Label: m.PathCommandsFilterClear})
	state.declareRowsMenu(c, &tab.filterOpen, tab.filterAt, hitPathCommandFilterDismiss, &rows, func(id gfx.ID) {
		state.choosePathTabFilter(tab, id)
	})
}

func (state *State) choosePathTabFilter(tab *pathTab, id gfx.ID) {
	column := tab.filterCol
	if column < 0 || column >= 3 {
		return
	}
	switch {
	case id == hitPathCommandFilterClear:
		tab.filters[column] = nil
		tab.filterOpen = false
		tab.checked.Clear()
		tab.arrange(state)
	case id.Scope() == hitPathCommandFilterList:
		index := item(id)
		if index < 0 || index >= len(tab.filterVals) {
			return
		}
		value := tab.filterVals[index]
		if tab.filters[column] == nil {
			tab.filters[column] = make(map[string]bool)
		}
		if tab.filters[column][value] {
			delete(tab.filters[column], value)
		} else {
			tab.filters[column][value] = true
		}
		tab.checked.Clear()
		tab.arrange(state)
	}
}

// ---- draggable column widths ----

// pathTabResizeComponent describes a data tab's row of columns: the two fixed
// ones and the flexible one, with a divider in each gap.
func pathTabResizeComponent(canvas *gfx.Canvas, theme gfx.Theme, tab *pathTab) components.ColumnResize {
	resize := &tab.colResize
	return components.BeginColumnResize(canvas, theme, resize.bounds, resize.widths[:3]).
		Minimums(resize.minimums[:3]).Dividers(resize.ids[:2]).HandleSize(8)
}

// paintPathTabColumnResize paints the dividers between the tab's columns from
// where its header was laid out.
func (state *State) paintPathTabColumnResize(d *ui.DrawContext, tab *pathTab, divider gfx.Scope) {
	if state.pathCommands.activeTab() != tab || state.modal != modalNone || state.activeSection != sectionPathCommands {
		return
	}
	resize := &tab.colResize
	if !resize.setup {
		for index := 0; index < 2; index++ {
			resize.ids[index] = divider.At(index)
			resize.labels[index] = state.messages.Tools.FilesResizeColumn
		}
		resize.setup = true
	}
	first, ok := tab.table.HeaderRect(0)
	if !ok || first.Height <= 0 || first.Width <= 0 {
		return
	}
	total := float32(0)
	for index := 0; index < 3; index++ {
		resize.widths[index] = tab.drawWidths[index]
		resize.minimums[index] = min(pathTabMinColumn, tab.drawWidths[index])
		total += tab.drawWidths[index]
	}
	resize.bounds = gfx.Rect{X: first.X, Y: first.Y, Width: total, Height: first.Height}
	pathTabResizeComponent(d.Canvas, *d.Theme, tab).Paint(resize.columns[:3], resize.dividers[:2], resize.hits[:2], resize.labels[:2])
}

// pathTabColumnPointer gives a drag on a data tab's dividers to the tab, before
// any other handling sees the pointer.
func (state *State) pathTabColumnPointer(event gfx.PointerEvent) (gfx.EventResult, bool) {
	page := &state.pathCommands
	for _, tab := range []*pathTab{&page.favorites, &page.logs} {
		resize := &tab.colResize
		if resize.dragging {
			switch event.Kind {
			case gfx.PointerMove, gfx.PointerUp, gfx.PointerExit:
				if edit, ok := pathTabResizeComponent(nil, gfx.Theme{}, tab).Edit(resize.divider, event.X-resize.grab); ok {
					divider := resize.divider
					if divider < len(tab.colWidths)-1 {
						tab.colWidths[divider] = edit.Left
						tab.colWidths[divider+1] = edit.Right
					} else {
						// The last column fills what is left: resizing its left
						// divider sets only the fixed column before it.
						tab.colWidths[len(tab.colWidths)-1] = edit.Left
					}
					resize.widths[divider] = edit.Left
					resize.widths[divider+1] = edit.Right
					tab.drawWidths[divider] = edit.Left
					tab.drawWidths[divider+1] = edit.Right
				}
				if event.Kind == gfx.PointerUp || event.Kind == gfx.PointerExit {
					resize.dragging = false
				}
				return gfx.EventResult{Handled: true, Repaint: true}, true
			}
			return gfx.EventResult{}, false
		}
	}
	tab := page.activeTab()
	if tab == nil || state.activeSection != sectionPathCommands || state.modal != modalNone {
		return gfx.EventResult{}, false
	}
	divider, ok := event.Target.In(pathTabDividerHits(tab.kind))
	if !ok || divider < 0 || divider >= 2 {
		return gfx.EventResult{}, false
	}
	if event.Kind == gfx.PointerDown && event.Button == gfx.PointerButtonPrimary {
		tab.colResize.dragging = true
		tab.colResize.divider = divider
		tab.colResize.grab = event.X - tab.colResize.dividers[divider].X
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	return gfx.EventResult{}, false
}

// pathTabDividerHits is the identity base of a tab's column dividers.
func pathTabDividerHits(kind uint8) gfx.Scope {
	if kind == pathTabLogPaths {
		return hitPathLogColDivider
	}
	return hitPathFavoriteColDivider
}
