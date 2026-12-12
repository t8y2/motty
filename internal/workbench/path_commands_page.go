package workbench

import (
	"fmt"
	"sort"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
)

// The Paths & Commands page gathers the management of the things a session can
// reach for: the snippet commands, the folder favorites and the saved log paths,
// one per tab under the page's head as the Keychain page puts its keys and its
// identities. This step builds the Snippets tab; the other two are placeholders.
//
// Everything it edits is the same data the existing pages use: the snippet list
// in state.snippets.list. A snippet's scope is a list of the hosts it applies to;
// empty means every host (global), non-empty names the hosts it is offered to.

// hitPathCommands is the sidebar row's identity, a name of the shell feature like
// hitSnippets beside it.
var hitPathCommands = tree.ID(shellHits, "path-commands")

var pathCommandsHits = tree.Feature("path-commands-page")

var (
	hitPathCommandsAdd    = tree.ID(pathCommandsHits, "add")
	hitPathCommandsMove   = tree.ID(pathCommandsHits, "move")
	hitPathCommandsDelete = tree.ID(pathCommandsHits, "delete")

	hitPathCommandRowMenuDismiss = tree.ID(pathCommandsHits, "row-menu-dismiss")
	hitPathCommandMenuEdit       = tree.ID(pathCommandsHits, "row-menu-edit")
	hitPathCommandMenuMove       = tree.ID(pathCommandsHits, "row-menu-move")
	hitPathCommandMenuDelete     = tree.ID(pathCommandsHits, "row-menu-delete")

	// Edit dialog.
	hitPathCommandEditDismiss = tree.ID(pathCommandsHits, "edit-dismiss")
	hitPathCommandEditClose   = tree.ID(pathCommandsHits, "edit-close")
	hitPathCommandEditCancel  = tree.ID(pathCommandsHits, "edit-cancel")
	hitPathCommandEditSave    = tree.ID(pathCommandsHits, "edit-save")
	hitPathCommandName        = tree.ID(pathCommandsHits, "edit-name")
	hitPathCommandGroup       = tree.ID(pathCommandsHits, "edit-group")
	// The group is a SingleSelect picker: its trigger, clear, dismiss, scroll and
	// option rows are its own hits under one scope.
	hitPathGroupTrigger       = tree.ID(pathCommandsHits, "edit-group-trigger")
	hitPathGroupClear         = tree.ID(pathCommandsHits, "edit-group-clear")
	hitPathGroupDismiss       = tree.ID(pathCommandsHits, "edit-group-dismiss")
	hitPathGroupScroll        = tree.ID(pathCommandsHits, "edit-group-scroll")
	pathGroupPickerScope      = tree.ID(pathCommandsHits, "edit-group-scope")
	hitPathGroupChoices       = tree.Sub(pathCommandsHits, tree.Name("edit-group-option"))
	hitPathCommandCommand     = tree.ID(pathCommandsHits, "edit-command")
	hitPathCommandScopeAdd    = tree.ID(pathCommandsHits, "edit-scope-add")
	hitPathCommandRun         = tree.ID(pathCommandsHits, "edit-run")
	hitPathCommandLines       = tree.ID(pathCommandsHits, "edit-lines")
	hitPathCommandShortcut    = tree.ID(pathCommandsHits, "edit-shortcut")
	hitPathCommandShortcutOff = tree.ID(pathCommandsHits, "edit-shortcut-off")

	// Batch delete confirmation.
	hitPathCommandDeleteDismiss = tree.ID(pathCommandsHits, "delete-dismiss")
	hitPathCommandDeleteClose   = tree.ID(pathCommandsHits, "delete-close")
	hitPathCommandDeleteCancel  = tree.ID(pathCommandsHits, "delete-cancel")
	hitPathCommandDeleteConfirm = tree.ID(pathCommandsHits, "delete-confirm")

	// Batch move-to-group dialog.
	hitPathCommandMoveDismiss = tree.ID(pathCommandsHits, "move-dismiss")
	hitPathCommandMoveClose   = tree.ID(pathCommandsHits, "move-close")
	hitPathCommandMoveCancel  = tree.ID(pathCommandsHits, "move-cancel")
	hitPathCommandMoveConfirm = tree.ID(pathCommandsHits, "move-confirm")

	// Folder favorites editor.
	hitPathFavoriteDismiss = tree.ID(pathCommandsHits, "favorite-dismiss")
	hitPathFavoriteClose   = tree.ID(pathCommandsHits, "favorite-close")
	hitPathFavoriteCancel  = tree.ID(pathCommandsHits, "favorite-cancel")
	hitPathFavoriteSave    = tree.ID(pathCommandsHits, "favorite-save")
	hitPathFavoritePath    = tree.ID(pathCommandsHits, "favorite-path")
	hitPathFavoriteLocal   = tree.ID(pathCommandsHits, "favorite-local")
	hitPathFavoriteRemote  = tree.ID(pathCommandsHits, "favorite-remote")

	// Log path editor.
	hitPathLogDismiss = tree.ID(pathCommandsHits, "log-dismiss")
	hitPathLogClose   = tree.ID(pathCommandsHits, "log-close")
	hitPathLogCancel  = tree.ID(pathCommandsHits, "log-cancel")
	hitPathLogSave    = tree.ID(pathCommandsHits, "log-save")
	hitPathLogName    = tree.ID(pathCommandsHits, "log-name")
	hitPathLogPath    = tree.ID(pathCommandsHits, "log-path")
)

var (
	hitPathCommandsRowList  = tree.Sub(pathCommandsHits, tree.Name("rows"))
	hitPathCommandScopeChip = tree.Sub(pathCommandsHits, tree.Name("scope-chip"))

	// The add-server popup (a scrolling menu of hosts, chosen one stays open).
	hitPathCommandScopeAddHost    = tree.Sub(pathCommandsHits, tree.Name("scope-add-host"))
	hitPathCommandScopeAddDismiss = tree.ID(pathCommandsHits, "scope-add-dismiss")

	// Header filters: per-column value toggles and a clear row.
	hitPathCommandFilterList    = tree.Sub(pathCommandsHits, tree.Name("filter-value"))
	hitPathCommandFilterClear   = tree.ID(pathCommandsHits, "filter-clear")
	hitPathCommandFilterDismiss = tree.ID(pathCommandsHits, "filter-dismiss")

	// Draggable dividers between the first three (fixed-width) columns.
	hitPathCommandColDivider = tree.Sub(pathCommandsHits, tree.Name("col-divider"))

	// The two data tabs' dividers, between their fixed columns.
	hitPathFavoriteColDivider = tree.Sub(pathCommandsHits, tree.Name("favorite-col-divider"))
	hitPathLogColDivider      = tree.Sub(pathCommandsHits, tree.Name("log-col-divider"))
)

const (
	pathTabSnippets uint8 = iota
	pathTabFavorites
	pathTabLogPaths
)

var pathCommandsTabs = [...]uint8{pathTabSnippets, pathTabFavorites, pathTabLogPaths}

// pathCommandShortcutWidth is the width of the shortcut column between the scope
// and the flexible command column, and pathCommandCommandMin the least the
// command column takes before the table scrolls sideways instead.
const (
	pathCommandShortcutWidth = float32(120)
	pathCommandCommandMin    = float32(160)
	// pathFilterButtonInset keeps a header's filter menu under its funnel icon,
	// which sits at the end of the heading.
	pathFilterButtonInset = float32(28)
)

// pathCommandsSectionUI is what the page's declaration leaves for its paint.
type pathCommandsSectionUI struct {
	empty ui.Box
	draw  func(*ui.DrawContext)
}

// pathCommandTableSource reads the Snippets tab's table cells through order, which
// maps a painted row to its index in state.snippets.list so sorting never reaches
// the data behind the page.
type pathCommandTableSource struct {
	state *State
	order []int
}

func (source *pathCommandTableSource) Len() int { return len(source.order) }

func (source *pathCommandTableSource) Cell(row, column int) string {
	if row < 0 || row >= len(source.order) {
		return ""
	}
	index := source.order[row]
	list := source.state.snippets.list
	if index < 0 || index >= len(list) {
		return ""
	}
	entry := list[index]
	switch column {
	case 0:
		return entry.Name
	case 1:
		return entry.Group
	case 2:
		return source.state.pathCommandScopeLabel(entry.Scope)
	case 3:
		if entry.Shortcut.Valid() {
			return chordLabel(entry.Shortcut)
		}
		return ""
	case 4:
		return strings.ReplaceAll(entry.Command, "\n", " ↵ ")
	}
	return ""
}

// pathScopeField is the server multi-choice every editor of the page shares: the
// hosts a row applies to, drawn as chips with a remove button each, and the
// combobox that adds another. An empty scope means every host (global).
type pathScopeField struct {
	scope      []string
	scopeToken map[string]int
	addChoice  string
}

func (field *pathScopeField) tokenFor(id string) int {
	if field.scopeToken == nil {
		field.scopeToken = make(map[string]int)
	}
	if token, ok := field.scopeToken[id]; ok {
		return token
	}
	token := len(field.scopeToken)
	field.scopeToken[id] = token
	return token
}

// pick adds the server the combobox chose, once.
func (field *pathScopeField) pick() {
	if field.addChoice != "" {
		field.scope = append(field.scope, field.addChoice)
		field.addChoice = ""
	}
}

// remove drops the host whose chip's remove button was pressed.
func (field *pathScopeField) remove(id gfx.ID) {
	token := item(id)
	for catalogID, tok := range field.scopeToken {
		if tok != token {
			continue
		}
		for index, sel := range field.scope {
			if sel == catalogID {
				field.scope = append(field.scope[:index:index], field.scope[index+1:]...)
				break
			}
		}
		return
	}
}

func (field *pathScopeField) hostChoices(state *State) []string {
	chosen := make(map[string]bool, len(field.scope))
	for _, id := range field.scope {
		chosen[id] = true
	}
	choices := make([]string, 0, len(state.hosts))
	for index := range state.hosts {
		id := state.hosts[index].CatalogID
		if id == "" || chosen[id] {
			continue
		}
		choices = append(choices, id)
	}
	return choices
}

func (field *pathScopeField) hostName(state *State, id string) string {
	if label := state.hostLabelByCatalogID(id); label != "" {
		return label
	}
	return id
}

// pathCommandEdit is the snippet editor dialog's state. It edits a copy; nothing
// reaches the snippet list until Save.
type pathCommandEdit struct {
	editing bool
	index   int

	name   dialogField
	nameEd text.Editor

	// The group is a text field the user types in, with a menu of the groups that
	// exist to fill it: typing and saving never depend on a picker's value.
	groupField  ui.Field
	groupEd     text.Editor
	groupBound  bool
	groupMenu   bool
	groupAnchor ui.Box

	pathScopeField

	command dialogArea
	cmdEd   text.Editor

	run, lines   bool
	shortcut     keymap.Chord
	shortcutWarn string
	capturing    bool
	error        string
}

// pathCommandMove is the batch move-to-group dialog's state.
type pathCommandMove struct {
	targets []int
	group   string
	row     ui.FormFieldState
	choices []string
}

// pathCommandDelete is the delete confirmation's state. The rows were resolved
// when the dialog opened, so the confirmation still deletes what it named after
// the paint behind it changed the order: targets are snippet indexes, and the
// two data tabs name their own rows.
type pathCommandDelete struct {
	tab     uint8
	targets []int
	rows    []pathTabRow
	count   int
}

// pathCommandsUI is the Paths & Commands page's whole interactive state.
type pathCommandsUI struct {
	tab       uint8
	tabChoice uint8

	table   ui.TableState
	checked ui.Selection
	rows    pathCommandTableSource
	columns [5]components.TableColumn

	rowMenu        bool
	rowMenuAt      gfx.Point
	rowMenuSnippet int

	// colWidths are the drag-adjusted widths of the four fixed columns
	// (name/group/scope/shortcut). The command column fills what the table has
	// left, and the table scrolls sideways when that would fall below its
	// minimum, so a narrow window never clips a column.
	colWidths  [4]float32
	colInit    bool
	drawWidths [5]float32
	commandW   float32
	colResize  pathCommandColumnResize

	// Header filters: the allowed values per filtered column (empty = all),
	// and the open value menu's state.
	groupFilter map[string]bool
	scopeFilter map[string]bool
	filterOpen  bool
	filterCol   int
	filterAt    gfx.Point
	filterVals  []string

	// The other two tabs read and write the same state through tables of their
	// own, so the snippet tab's sort, filters and layout stay as they were.
	favorites pathTab
	logs      pathTab

	edit      pathCommandEdit
	move      pathCommandMove
	deleteDlg pathCommandDelete

	favoriteEdit pathFavoriteEdit
	logEdit      pathLogEdit
}

// activeTab names the data tab the page shows, or nil for the snippet tab, whose
// own table and dialogs are the page's original ones.
func (page *pathCommandsUI) activeTab() *pathTab {
	switch page.tab {
	case pathTabFavorites:
		return &page.favorites
	case pathTabLogPaths:
		return &page.logs
	}
	return nil
}

// pathCommandColumnResize holds what a divider drag needs between paints: the
// geometry the last paint laid out, and the columns' widths the drag edits.
type pathCommandColumnResize struct {
	dragging bool
	divider  int
	grab     float32
	bounds   gfx.Rect
	widths   [5]float32
	minimums [5]float32
	columns  [5]gfx.Rect
	dividers [4]gfx.Rect
	hits     [4]gfx.Rect
	ids      [4]gfx.ID
	labels   [4]string
	setup    bool
}

func (state *State) pathCommandScopeLabel(scope []string) string {
	if len(scope) == 0 {
		return state.messages.Tools.PathCommandsScopeGlobal
	}
	labels := make([]string, 0, len(scope))
	for _, id := range scope {
		label := state.hostLabelByCatalogID(id)
		if label == "" {
			label = id
		}
		labels = append(labels, label)
	}
	return strings.Join(labels, ", ")
}

// pathCommandGroupChoices lists every group, the way the snippets page's tree
// counts them: each command's group and its parent paths, plus the groups made
// on their own (which have no command yet). Deriving them from command groups
// alone would hide an empty group and a nested group's parent.
func (state *State) pathCommandGroupChoices() []string {
	canonical := make(map[string]string, len(state.snippets.list))
	groups := make([]string, 0, len(state.snippets.list))
	add := func(group string) {
		for path := group; path != ""; path = snippetGroupParent(path) {
			key := strings.ToLower(path)
			if _, ok := canonical[key]; ok {
				continue
			}
			canonical[key] = path
			groups = append(groups, path)
		}
	}
	for index := range state.snippets.list {
		add(state.snippets.list[index].Group)
	}
	for _, group := range state.snippets.customGroups {
		add(group)
	}
	sort.SliceStable(groups, func(i, j int) bool {
		a, b := groups[i], groups[j]
		if snippetGroupLess(a, b) {
			return true
		}
		if snippetGroupLess(b, a) {
			return false
		}
		return false
	})
	return groups
}

func (state *State) hostLabelByCatalogID(id string) string {
	for index := range state.hosts {
		if state.hosts[index].CatalogID == id {
			return state.hosts[index].Label
		}
	}
	return ""
}

// rebuildPathCommandOrder rebuilds the painted-row order from the current snippet
// list under the table's sort. It runs each paint before the table is declared so
// Source.Len and every cell match what is on screen.
func (state *State) rebuildPathCommandOrder() {
	page := &state.pathCommands
	page.rows.state = state
	list := state.snippets.list
	order := page.rows.order[:0]
	for index := range list {
		if state.pathCommandPassesFilter(list[index]) {
			order = append(order, index)
		}
	}
	column, descending, sorted := page.table.Sort()
	if sorted {
		sort.SliceStable(order, func(a, b int) bool {
			left, right := list[order[a]], list[order[b]]
			var cmp int
			switch column {
			case 0:
				cmp = strings.Compare(strings.ToLower(left.Name), strings.ToLower(right.Name))
			case 1:
				cmp = strings.Compare(strings.ToLower(left.Group), strings.ToLower(right.Group))
			case 2:
				cmp = strings.Compare(strings.ToLower(state.pathCommandScopeLabel(left.Scope)), strings.ToLower(state.pathCommandScopeLabel(right.Scope)))
			}
			if descending {
				cmp = -cmp
			}
			return cmp < 0
		})
	}
	page.rows.order = order
}

// pathCommandCheckedTargets maps the ticked painted rows to snippet indexes.
func (state *State) pathCommandCheckedTargets() []int {
	page := &state.pathCommands
	var out []int
	for row := range page.checked.All() {
		if row >= 0 && row < len(page.rows.order) {
			out = append(out, page.rows.order[row])
		}
	}
	return out
}

func (state *State) declarePathCommandsWorkspace() {
	m := state.messages.Tools
	page := &state.pathCommands
	page.rows.state = state
	bounds := state.catalogSectionBounds()
	view := &state.sectionBodies.pathCommands
	draw := view.draw
	*view = pathCommandsSectionUI{}
	if draw == nil {
		draw = func(d *ui.DrawContext) { state.paintPathCommandsWorkspace(d.Canvas) }
	}
	view.draw = draw

	canvas := ui.Canvas()
	condensed := bounds.Width < 620
	moveWidth, moveIcon := toolbarButtonLayout(canvas, m.PathCommandsMoveTitle, iconFolderOpen, iconFolderOpen, condensed)
	deleteWidth, deleteIcon := toolbarButtonLayout(canvas, m.SnippetDelete, 0, iconTrash, condensed)
	addLabel, addEnabled := m.PathCommandsAdd, true
	switch page.tab {
	case pathTabFavorites:
		addLabel, addEnabled = m.PathFavoritesAdd, true
	case pathTabLogPaths:
		addLabel, addEnabled = m.PathLogsAdd, true
	}
	addWidth, addIcon := toolbarButtonLayout(canvas, addLabel, iconPlus, iconPlus, condensed)

	body := ui.Column().Fill().PadSides(12, 18, 0, 18)
	body.Children(func() {
		ui.Row().Children(func() {
			ui.Column().Grow(1).PadSides(3, 0, 0, 0).Children(func() {
				state.declarePathCommandsTabs()
			})
			checked := 0
			if tab := page.activeTab(); tab != nil {
				checked = tab.checked.Len()
			} else {
				checked = page.checked.Len()
				state.declareButtonSized(hitPathCommandsMove, m.PathCommandsMoveTitle, moveIcon, false, false, checked > 0, toolbarFont, condensed).Size(moveWidth, toolbarHeight).MarginSides(0, 10, 0, 0).Shrink(0)
			}
			state.declareButtonSized(hitPathCommandsDelete, m.SnippetDelete, deleteIcon, false, false, checked > 0, toolbarFont, condensed).Size(deleteWidth, toolbarHeight).MarginSides(0, 10, 0, 0).Shrink(0)
			state.declareButtonSized(hitPathCommandsAdd, addLabel, addIcon, true, false, addEnabled, toolbarFont, condensed).Size(addWidth, toolbarHeight).MarginSides(0, 10, 0, 0).Shrink(0)
		})

		switch page.tab {
		case pathTabFavorites:
			state.declarePathFavoritesTab(bounds, view)
		case pathTabLogPaths:
			state.declarePathLogsTab(bounds, view)
		default:
			state.declarePathCommandSnippetsTab(bounds, view)
		}
	})
	body.Clip().DrawOver(view.draw)
}

func (state *State) paintPathCommandsWorkspace(canvas *gfx.Canvas) {
	page := &state.pathCommands
	view := &state.sectionBodies.pathCommands
	switch {
	case page.tab == pathTabSnippets && len(state.snippets.list) == 0:
		state.drawReservedEmptyPage(canvas, view.empty, iconSnippets)
	case page.tab == pathTabFavorites && len(page.favorites.rows) == 0:
		state.drawReservedEmptyPage(canvas, view.empty, iconStar)
	case page.tab == pathTabLogPaths && len(page.logs.rows) == 0:
		state.drawReservedEmptyPage(canvas, view.empty, iconFile)
	}
}

func (state *State) declarePathCommandsTabs() {
	page, m := &state.pathCommands, state.messages.Tools
	page.tabChoice = page.tab
	label := func(tab uint8) string {
		switch tab {
		case pathTabFavorites:
			return m.PathCommandsTabFavorites
		case pathTabLogPaths:
			return m.PathCommandsTabLogPaths
		default:
			return m.PathCommandsTabSnippets
		}
	}
	ui.Tabs(&page.tabChoice, pathCommandsTabs[:], label).Size(min(float32(320), state.catalogSectionBounds().Width*0.6), 34)
	if page.tabChoice != page.tab {
		page.tab = page.tabChoice
		// Every open menu and any drag belongs to the tab that is gone: the rows
		// it named are not the ones on screen any more.
		page.rowMenu, page.filterOpen = false, false
		for _, tab := range []*pathTab{&page.favorites, &page.logs} {
			tab.rowMenu, tab.filterOpen, tab.colResize.dragging = false, false, false
		}
	}
}

func (state *State) declarePathCommandSnippetsTab(bounds gfx.Rect, view *pathCommandsSectionUI) {
	page, m := &state.pathCommands, state.messages.Tools
	if len(state.snippets.list) == 0 {
		view.empty = state.reserveEmptyPage(bounds, m.SnippetEmpty, m.SnippetEmptySub, m.PathCommandsAdd, hitPathCommandsAdd, iconSnippets, true)
		return
	}
	if !page.colInit {
		page.colWidths = [4]float32{220, 150, 180, pathCommandShortcutWidth}
		page.colInit = true
	}
	state.rebuildPathCommandOrder()
	// The command column fills what the table has left, computed from the
	// section's own width so a window resize is reflected in the same paint.
	// When the window is too narrow for the chosen widths, the fixed columns
	// compress proportionally so every column stays inside the window.
	const (
		tableLeadCheckbox = float32(40) // the checkbox column in front of the data
		tableBodySides    = float32(36) // PadSides(12, 18) plus the workspace border
		minColumnWidth    = float32(64)
	)
	// availableColumns is the width left for the five data columns once the
	// checkbox column and the body padding are taken out.
	availableColumns := bounds.Width - tableBodySides - tableLeadCheckbox
	fixed := page.colWidths[0] + page.colWidths[1] + page.colWidths[2] + page.colWidths[3]
	command := availableColumns - fixed
	if command < pathCommandCommandMin {
		// Too narrow for the widths chosen: compress the fixed columns
		// proportionally so even the minimum command column fits, keeping every
		// column inside the window instead of spilling past it. colWidths keeps
		// the chosen widths, so widening the window restores them.
		scale := float32(1)
		if fixed > 0 {
			scale = (availableColumns - pathCommandCommandMin) / fixed
		}
		scale = max(0, min(1, scale))
		for index := 0; index < 4; index++ {
			page.drawWidths[index] = max(minColumnWidth, page.colWidths[index]*scale)
		}
		command = pathCommandCommandMin
	} else {
		for index := 0; index < 4; index++ {
			page.drawWidths[index] = page.colWidths[index]
		}
	}
	page.drawWidths[4] = command
	page.commandW = command
	page.columns = [5]components.TableColumn{
		{Title: m.PathCommandsColName, Width: page.drawWidths[0], Sortable: true},
		{Title: m.PathCommandsColGroup, Width: page.drawWidths[1], Sortable: true, Filterable: true, Filtered: len(page.groupFilter) > 0},
		{Title: m.PathCommandsColScope, Width: page.drawWidths[2], Sortable: true, Filterable: true, Filtered: len(page.scopeFilter) > 0},
		{Title: m.SnippetShortcut, Width: page.drawWidths[3]},
		{Title: m.PathCommandsColCommand, Width: page.drawWidths[4]},
	}
	page.table.Selection = &page.checked
	table := ui.Table(&page.table, ui.TableSpec{
		Rows:       hitPathCommandsRowList,
		Columns:    page.columns[:],
		Checkboxes: true,
		Source:     &page.rows,
	}).Grow(1).Shrink(1).DrawOver(state.paintPathCommandColumnResize)
	if column, ok := table.HeaderClicked(); ok {
		page.table.SortBy(column)
		page.checked.Clear()
		state.rebuildPathCommandOrder()
	}
	if column, ok := table.FilterClicked(); ok {
		state.openPathCommandFilter(column)
	}
	state.declarePathCommandsRowMenu()
	state.declarePathCommandFilterMenu()
	state.pathCommandsRowPointer(ui.Canvas())

	ui.Divider().Background(state.pal.line)
	ui.Row().Height(50).PadSides(8, 0, 0, 0).Gap(4).Items(ui.Start).Children(func() {
		ui.Text(fmt.Sprintf(m.PathCommandsCountFmt, len(page.rows.order))).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(state.pal.faint).LineHeight(22).Shrink(0)
	})
}

// pathCommandsRowPointer reads a press on a table row: a secondary press opens
// the row's menu, a double primary press edits the row. Every tab names its rows
// with hitPathCommandsRowList, and only the tab on screen declares them.
func (state *State) pathCommandsRowPointer(canvas *gfx.Canvas) {
	page := &state.pathCommands
	if state.modal != modalNone || state.activeSection != sectionPathCommands {
		return
	}
	index, event, ok := canvas.PointerIn(hitPathCommandsRowList)
	if !ok || event.Kind != gfx.PointerDown {
		return
	}
	if tab := page.activeTab(); tab != nil {
		if index < 0 || index >= len(tab.order) {
			return
		}
		row := tab.rowAt(index)
		switch {
		case event.Button == gfx.PointerButtonSecondary:
			tab.rowMenuRow = row
			tab.rowMenuAt = gfx.Point{X: event.X, Y: event.Y}
			tab.rowMenu = true
			canvas.Consume()
		case event.Button == gfx.PointerButtonPrimary && event.ClickCount == 2:
			state.openPathTabEdit(tab, row)
			canvas.Consume()
		}
		return
	}
	if page.tab != pathTabSnippets || index < 0 || index >= len(page.rows.order) {
		return
	}
	snippetIndex := page.rows.order[index]
	switch {
	case event.Button == gfx.PointerButtonSecondary:
		page.rowMenuSnippet = snippetIndex
		page.rowMenuAt = gfx.Point{X: event.X, Y: event.Y}
		page.rowMenu = true
		canvas.Consume()
	case event.Button == gfx.PointerButtonPrimary && event.ClickCount == 2:
		state.openPathCommandEdit(snippetIndex)
		canvas.Consume()
	}
}

func (state *State) declarePathCommandsRowMenu() {
	page := &state.pathCommands
	if !page.rowMenu {
		return
	}
	if state.modal != modalNone || state.activeSection != sectionPathCommands || page.tab != pathTabSnippets {
		page.rowMenu = false
		return
	}
	m := state.messages.Tools
	icon := func(kind uint8) gfx.Icon { return lucideIcons[kind] }
	var rows menuRows
	rows.add(components.ContextMenuItem{ID: hitPathCommandMenuEdit, Label: m.SnippetEdit, Icon: icon(iconPencil)})
	rows.add(components.ContextMenuItem{ID: hitPathCommandMenuMove, Label: m.PathCommandsMoveTitle, Icon: icon(iconFolderOpen)})
	rows.separate()
	rows.add(components.ContextMenuItem{ID: hitPathCommandMenuDelete, Label: m.SnippetDelete, Icon: icon(iconTrash), Variant: components.ContextMenuItemDestructive})
	state.declareRowsMenu(&page.rowMenu, page.rowMenuAt, hitPathCommandRowMenuDismiss, &rows, state.choosePathCommandRowMenu)
}

func (state *State) choosePathCommandRowMenu(id gfx.ID) {
	index := state.pathCommands.rowMenuSnippet
	switch id {
	case hitPathCommandMenuEdit:
		state.openPathCommandEdit(index)
	case hitPathCommandMenuMove:
		state.openPathCommandMove([]int{index})
	case hitPathCommandMenuDelete:
		state.openPathCommandDelete([]int{index})
	}
}

// clickPathCommandsPage handles the page's toolbar buttons and the table's own
// presses; the tabs are the Tabs control's, the rows the pointer hook's.
func (state *State) clickPathCommandsPage(id gfx.ID) bool {
	if state.activeSection != sectionPathCommands || state.modal != modalNone {
		return false
	}
	tab := state.pathCommands.activeTab()
	switch id {
	case hitPathCommandsAdd:
		if tab != nil {
			state.openPathTabEdit(tab, pathTabRow{})
		} else {
			state.openPathCommandEdit(-1)
		}
	case hitPathCommandsMove:
		state.openPathCommandMove(state.pathCommandCheckedTargets())
	case hitPathCommandsDelete:
		if tab != nil {
			state.openPathTabDelete(tab, pathTabCheckedRows(tab))
		} else {
			state.openPathCommandDelete(state.pathCommandCheckedTargets())
		}
	default:
		return false
	}
	return true
}

func (state *State) openPathCommandEdit(index int) {
	page := &state.pathCommands
	list := state.snippets.list
	if index >= len(list) {
		index = -1
	}
	edit := &page.edit
	*edit = pathCommandEdit{editing: index >= 0, index: index}
	group := ""
	if index >= 0 {
		entry := list[index]
		edit.nameEd.Insert(entry.Name)
		group = entry.Group
		edit.cmdEd.Insert(entry.Command)
		edit.scope = append([]string(nil), entry.Scope...)
		edit.run, edit.lines = entry.Run, entry.Lines
		edit.shortcut = entry.Shortcut
		if snippetShortcutReachesTerminal(entry.Shortcut) {
			edit.shortcutWarn = state.messages.Tools.SnippetShortcutWarn
		}
	}
	edit.groupEd.Insert(group)
	state.modal = modalPathCommandEdit
}

// declarePathGroupField declares the group: the text the user types, and a
// small menu of the groups that exist which fills it. Typing and saving never
// depend on a picker's value, so a group is never lost on the way out.
func (state *State) declarePathGroupField(edit *pathCommandEdit) {
	m := state.messages.Tools
	if !edit.groupBound {
		edit.groupField.Bind(&edit.groupEd)
		edit.groupBound = true
	}
	ui.Row().FillWidth().Items(ui.Center).Gap(6).Children(func() {
		ui.Text(m.PathCommandsColGroup).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(state.pal.text).Grow(1).LabelFor(hitPathCommandGroup)
		button := ui.Button("").Icon(lucideIcons[iconChevronDown]).IconOnly().Ghost().
			Size(26, 26).Shrink(0).Hit(hitPathGroupTrigger, m.PathCommandsColGroup)
		edit.groupAnchor = button
		ui.Menu(button, &edit.groupMenu, func(menu *ui.MenuItems) {
			groups := state.pathCommandGroupChoices()
			if len(groups) == 0 {
				menu.Item(m.PathCommandsFilterNone).Disabled(true)
				return
			}
			for _, group := range groups {
				group := group
				if menu.Item(group).Clicked() {
					edit.groupEd = text.Editor{}
					edit.groupEd.Insert(group)
					edit.groupMenu = false
				}
			}
		})
	})
	ui.TextField(&edit.groupField, m.PathCommandsColGroup, m.SnippetGroupNameHint, ui.WithID(hitPathCommandGroup)).
		FillWidth().Height(ui.PageTheme().Metrics.ControlHeight).Shrink(0)
}

func (state *State) declarePathCommandEditDialog() {
	if state.modal != modalPathCommandEdit {
		return
	}
	edit, m, pal := &state.pathCommands.edit, state.messages.Tools, state.pal
	title := m.PathCommandsNewTitle
	if edit.editing {
		title = m.PathCommandsEditTitle
	}
	viewport := dialogViewport()
	height := min(float32(680), max(float32(460), viewport.Height-60))
	dialog := ui.Dialog(ui.DialogSpec{
		Title: title, Width: 560, Height: height,
		Layer: dialogLayer, Scope: dialogScope,
		DismissID: hitPathCommandEditDismiss, CloseID: hitPathCommandEditClose,
		InitialFocusID: hitPathCommandName,
	})
	dialog.Body(func() {
		ui.Scroll().Fill().Scrollbars().Children(func() {
			ui.Column().FillWidth().PadSides(16, 16, 8, 16).Gap(dialogRowGap).Children(func() {
				edit.name.declare(state, &edit.nameEd, dialogFieldSpec{
					ID: hitPathCommandName, Label: m.SnippetName, Placeholder: m.SnippetNamePlaceholder,
					Height: dialogRowHeight(ui.PageTheme()), Invalid: edit.error == m.SnippetErrorName,
				})
				state.declarePathGroupField(edit)
				state.declarePathScopeField(&edit.pathScopeField)
				edit.command.declare(state, hitPathCommandCommand, &edit.cmdEd, m.SnippetCommand, m.SnippetCommandPlaceholder, 160, secretWords{})
				state.declareDialogCheck(hitPathCommandRun, m.SnippetRun, edit.run, dialogCheckGapAbove, 0)
				state.declareDialogCheck(hitPathCommandLines, m.SnippetLines, edit.lines, dialogCheckGapAbove, 0)
				ui.Row().Height(32).Shrink(0).FillWidth().Items(ui.Center).MarginSides(4, 0, 0, 2).Children(func() {
					ui.Text(m.SnippetShortcut).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(pal.text).LineHeight(20).Grow(1)
					ui.Row().Size(240, 32).Shrink(0).Justify(ui.End).Gap(8).Children(func() {
						label := state.pathCommandShortcutLabel(edit)
						ui.Button(label).Outline().Height(28).Hit(hitPathCommandShortcut, label)
						ui.Button(m.SnippetShortcutClear).Ghost().Height(28).
							Disabled(!edit.shortcut.Valid() && !edit.capturing).
							Hit(hitPathCommandShortcutOff, m.SnippetShortcutClear)
					})
				})
				if edit.shortcutWarn != "" {
					ui.Text(edit.shortcutWarn).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.warning).LineHeight(18).MarginSides(4, 0, 0, 0)
				}
				if edit.error != "" {
					ui.Text(edit.error).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(state.pal.danger).LineHeight(18).MarginSides(4, 0, 0, 0)
				}
			})
		})
	})
	dialog.Footer(func() {
		state.dialogActionFooter(
			components.ButtonAction{ID: hitPathCommandEditCancel, Label: state.messages.Cancel, Variant: components.ButtonSecondary},
			components.ButtonAction{ID: hitPathCommandEditSave, Label: m.SnippetSave, Variant: components.ButtonDefault},
		)
	})
}

// declarePathScopeField declares the server multi-choice of an editor: the
// chosen servers as chips that come off, the words that say an empty scope is
// every server, and the combobox that adds another.
func (state *State) declarePathScopeField(field *pathScopeField) {
	m, pal := state.messages.Tools, state.pal
	ui.Column().FillWidth().Shrink(0).Gap(6).Children(func() {
		ui.Text(m.PathCommandsScopeField).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(pal.text).LineHeight(metrics.FontSizeM + 4)
		if len(field.scope) == 0 {
			ui.Text(m.PathCommandsScopeGlobal).FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(20)
		} else {
			// A Flow wraps the chips onto as many lines as the many servers need,
			// instead of squeezing them onto one line nobody can read.
			ui.Flow().Gap(6).LineGap(6).FillWidth().Items(ui.Center).Children(func() {
				for _, id := range field.scope {
					label := field.hostName(state, id)
					ui.Row().Height(28).Shrink(0).Items(ui.Center).Gap(2).PadSides(0, 4, 0, 10).Radius(radius.control).Border(1, pal.line).Background(pal.surface).Children(func() {
						ui.Text(label).FontSize(metrics.FontSizeS).Color(pal.text)
						state.declareIconButton(hitPathCommandScopeChip.At(field.tokenFor(id)), iconClose, m.PathCommandsScopeRemove, false, iconButtonQuiet).Size(18, 18)
					})
				}
			})
		}
		before := field.addChoice
		ui.Combobox(&field.addChoice, field.hostChoices(state), func(id string) string { return field.hostName(state, id) }, m.PathCommandsScopeAdd).
			FillWidth().Height(34).Placeholder(m.PathCommandsScopeAdd).Empty(m.PathCommandsScopeNone)
		if field.addChoice != before {
			field.pick()
		}
	})
}

func (state *State) savePathCommandEdit() {
	edit, m := &state.pathCommands.edit, state.messages.Tools
	name := cleanSnippetText(edit.nameEd.String(), maxSnippetName)
	if name == "" {
		edit.error = m.SnippetErrorName
		return
	}
	command := cleanSnippetCommand(edit.cmdEd.String(), maxSnippetCommand)
	if command == "" {
		edit.error = m.SnippetErrorCommand
		return
	}
	group := cleanSnippetGroup(edit.groupEd.String())
	// A choice still in the combobox has not been picked into the scope yet if
	// the field has not repainted since; save what the user selected anyway.
	edit.pick()
	scope := sanitizePathScope(edit.scope)
	if edit.editing && edit.index >= 0 && edit.index < len(state.snippets.list) {
		entry := &state.snippets.list[edit.index]
		entry.Name, entry.Command, entry.Group, entry.Scope = name, command, group, scope
		entry.Run, entry.Lines = edit.run, edit.lines
		entry.Shortcut = edit.shortcut
	} else {
		state.snippets.list = append(state.snippets.list, snippet{
			Name: name, Command: command, Group: group, Scope: scope, Run: edit.run, Lines: edit.lines, Shortcut: edit.shortcut,
		})
	}
	state.pathCommands.checked.Clear()
	state.refreshSnippets()
	state.closeModal()
	state.save()
}

func (state *State) clickPathCommandEditDialog(id gfx.ID) {
	edit := &state.pathCommands.edit
	switch id {
	case hitPathCommandEditClose, hitPathCommandEditCancel, hitPathCommandEditDismiss:
		state.closeModal()
	case hitPathCommandEditSave:
		state.savePathCommandEdit()
	case hitPathCommandRun:
		edit.run = !edit.run
	case hitPathCommandLines:
		edit.lines = !edit.lines
	case hitPathCommandShortcut:
		edit.capturing = !edit.capturing
		edit.error = ""
	case hitPathCommandShortcutOff:
		edit.shortcut = keymap.Chord{}
		edit.capturing = false
		edit.shortcutWarn = ""
		edit.error = ""
	case hitPathGroupTrigger:
		edit.groupMenu = !edit.groupMenu
	default:
		if id.Scope() == hitPathCommandScopeChip {
			edit.pathScopeField.remove(id)
		}
	}
}

func (state *State) openPathCommandMove(targets []int) {
	if len(targets) == 0 {
		return
	}
	move := &state.pathCommands.move
	move.targets = append(move.targets[:0], targets...)
	move.group = ""
	state.modal = modalPathCommandMove
}

func (state *State) declarePathCommandMoveDialog() {
	if state.modal != modalPathCommandMove {
		return
	}
	move, m := &state.pathCommands.move, state.messages.Tools
	viewport := dialogViewport()
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), viewport, 460, "", 76)
	dialog := ui.Dialog(ui.DialogSpec{
		Title: m.PathCommandsMoveTitle, Width: 460, Height: height,
		Layer: dialogLayer, Scope: dialogScope,
		DismissID: hitPathCommandMoveDismiss, CloseID: hitPathCommandMoveClose,
		InitialFocusID: hitPathCommandMoveConfirm,
	})
	dialog.Body(func() {
		choices := move.choices[:0]
		choices = append(choices, "")
		choices = append(choices, state.snippets.groups...)
		move.choices = choices
		ui.Column().Fill().Children(func() {
			ui.FormField(&move.row, m.PathCommandsColGroup).FillWidth().Height(66).Children(func() {
				ui.Select(&move.group, move.choices, state.snippetMoveGroupLabel).Label(m.PathCommandsColGroup).FillWidth().Height(36)
			})
		})
	})
	dialog.Footer(func() {
		state.dialogActionFooter(
			components.ButtonAction{ID: hitPathCommandMoveCancel, Label: state.messages.Cancel, Variant: components.ButtonSecondary},
			components.ButtonAction{ID: hitPathCommandMoveConfirm, Label: m.SnippetMoveGroupConfirm, Variant: components.ButtonDefault},
		)
	})
}

func (state *State) clickPathCommandMoveDialog(id gfx.ID) {
	move := &state.pathCommands.move
	switch id {
	case hitPathCommandMoveClose, hitPathCommandMoveCancel, hitPathCommandMoveDismiss:
		state.closeModal()
	case hitPathCommandMoveConfirm:
		targets := append([]int(nil), move.targets...)
		group := cleanSnippetGroup(move.group)
		state.closeModal()
		for _, index := range targets {
			if index >= 0 && index < len(state.snippets.list) {
				state.snippets.list[index].Group = group
			}
		}
		state.pathCommands.checked.Clear()
		state.refreshSnippets()
		state.save()
	}
}

func (state *State) openPathCommandDelete(targets []int) {
	if len(targets) == 0 {
		return
	}
	del := &state.pathCommands.deleteDlg
	del.tab, del.rows, del.count = pathTabSnippets, nil, len(targets)
	del.targets = append(del.targets[:0], targets...)
	state.modal = modalPathCommandDelete
}

func (state *State) declarePathCommandDeleteDialog() {
	if state.modal != modalPathCommandDelete {
		return
	}
	del := &state.pathCommands.deleteDlg
	m := state.messages.Tools
	title, description := m.PathCommandsDeleteTitle, fmt.Sprintf(m.PathCommandsDeleteBodyFmt, del.count)
	switch del.tab {
	case pathTabFavorites:
		title, description = m.PathFavoritesDeleteTitle, fmt.Sprintf(m.PathFavoritesDeleteBodyFmt, del.count)
	case pathTabLogPaths:
		title, description = m.PathLogsDeleteTitle, fmt.Sprintf(m.PathLogsDeleteBodyFmt, del.count)
	}
	viewport := dialogViewport()
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), viewport, 460, description, 0)
	dialog := ui.Dialog(ui.DialogSpec{
		Title: title, Description: description,
		Width: 460, Height: height, Layer: dialogLayer, Scope: dialogScope,
		DismissID: hitPathCommandDeleteDismiss, CloseID: hitPathCommandDeleteClose,
		InitialFocusID: hitPathCommandDeleteCancel,
	})
	dialog.Footer(func() {
		state.dialogActionFooter(
			components.ButtonAction{ID: hitPathCommandDeleteCancel, Label: state.messages.Cancel, Variant: components.ButtonSecondary},
			components.ButtonAction{ID: hitPathCommandDeleteConfirm, Label: m.SnippetDeleteConfirm, Variant: components.ButtonDestructive},
		)
	})
}

func (state *State) clickPathCommandDeleteDialog(id gfx.ID) {
	del := &state.pathCommands.deleteDlg
	switch id {
	case hitPathCommandDeleteClose, hitPathCommandDeleteCancel, hitPathCommandDeleteDismiss:
		state.closeModal()
	case hitPathCommandDeleteConfirm:
		targets, rows, tab := append([]int(nil), del.targets...), del.rows, del.tab
		state.closeModal()
		switch tab {
		case pathTabFavorites:
			state.deletePathFavorites(rows)
		case pathTabLogPaths:
			state.deletePathLogs(rows)
		default:
			sort.Sort(sort.Reverse(sort.IntSlice(targets)))
			for _, index := range targets {
				if index >= 0 && index < len(state.snippets.list) {
					state.snippets.list = append(state.snippets.list[:index:index], state.snippets.list[index+1:]...)
				}
			}
			state.pathCommands.checked.Clear()
			state.refreshSnippets()
			state.save()
		}
	}
}

// sanitizePathScope keeps the well formed host ids of a scope, in order and once.
func sanitizePathScope(scope []string) []string {
	var out []string
	seen := make(map[string]bool, len(scope))
	for _, id := range scope {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] || len(id) > 256 {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

// ---- header filters ----

// pathCommandPassesFilter reports whether a snippet survives the active column
// filters: a value filter keeps only the rows whose column value is chosen.
func (state *State) pathCommandPassesFilter(entry snippet) bool {
	page := &state.pathCommands
	if len(page.groupFilter) > 0 && !page.groupFilter[entry.Group] {
		return false
	}
	if len(page.scopeFilter) > 0 && !state.snippetScopeMatches(entry.Scope, page.scopeFilter) {
		return false
	}
	return true
}

// snippetScopeMatches reports whether a snippet with this scope is one the scope
// filter keeps: a chosen server it carries, or the global label when it carries
// none. A server selects a snippet however many servers the snippet also names.
func (state *State) snippetScopeMatches(scope []string, chosen map[string]bool) bool {
	if len(scope) == 0 {
		return chosen[state.pathCommandScopeLabel(nil)]
	}
	for _, id := range scope {
		if chosen[state.pathCommandScopeLabel([]string{id})] {
			return true
		}
	}
	return false
}

func (state *State) openPathCommandFilter(column int) {
	page := &state.pathCommands
	if column != 1 && column != 2 {
		return
	}
	page.filterCol = column
	var values []string
	seen := make(map[string]bool)
	add := func(value string) {
		if !seen[value] {
			seen[value] = true
			values = append(values, value)
		}
	}
	for index := range state.snippets.list {
		entry := state.snippets.list[index]
		// The scope filter lists servers, not the joined label of a row: a
		// server must select every row that carries it, however many it carries.
		if column == 2 {
			if len(entry.Scope) == 0 {
				add(state.pathCommandScopeLabel(nil))
				continue
			}
			for _, id := range entry.Scope {
				add(state.pathCommandScopeLabel([]string{id}))
			}
			continue
		}
		add(entry.Group)
	}
	sort.Strings(values)
	page.filterVals = values
	if rect, ok := page.table.HeaderRect(column); ok {
		// The funnel sits at the end of the heading, so the menu opens under it
		// rather than under the heading's far left edge.
		page.filterAt = gfx.Point{X: rect.X + rect.Width - pathFilterButtonInset, Y: rect.Y + rect.Height}
	} else {
		page.filterAt = gfx.Point{X: 200, Y: 160}
	}
	page.filterOpen = true
}

func (state *State) declarePathCommandFilterMenu() {
	page := &state.pathCommands
	if !page.filterOpen {
		return
	}
	if state.modal != modalNone || state.activeSection != sectionPathCommands || page.tab != pathTabSnippets {
		page.filterOpen = false
		return
	}
	m := state.messages.Tools
	var rows menuRows
	for index, value := range page.filterVals {
		label := value
		if value == "" {
			label = m.PathCommandsFilterNone
		}
		active := page.groupFilter[value]
		if page.filterCol == 2 {
			active = page.scopeFilter[value]
		}
		mark := "    "
		if active {
			mark = "✓ "
		}
		rows.addStay(components.ContextMenuItem{ID: hitPathCommandFilterList.At(index), Label: mark + label})
	}
	rows.separate()
	rows.add(components.ContextMenuItem{ID: hitPathCommandFilterClear, Label: m.PathCommandsFilterClear})
	state.declareRowsMenu(&page.filterOpen, page.filterAt, hitPathCommandFilterDismiss, &rows, state.choosePathCommandFilter)
}

func (state *State) choosePathCommandFilter(id gfx.ID) {
	page := &state.pathCommands
	switch {
	case id == hitPathCommandFilterClear:
		if page.filterCol == 2 {
			page.scopeFilter = nil
		} else {
			page.groupFilter = nil
		}
		page.filterOpen = false
		page.checked.Clear()
		state.rebuildPathCommandOrder()
	case id.Scope() == hitPathCommandFilterList:
		index := item(id)
		if index < 0 || index >= len(page.filterVals) {
			return
		}
		value := page.filterVals[index]
		if page.filterCol == 2 {
			if page.scopeFilter == nil {
				page.scopeFilter = make(map[string]bool)
			}
			if page.scopeFilter[value] {
				delete(page.scopeFilter, value)
			} else {
				page.scopeFilter[value] = true
			}
		} else {
			if page.groupFilter == nil {
				page.groupFilter = make(map[string]bool)
			}
			if page.groupFilter[value] {
				delete(page.groupFilter, value)
			} else {
				page.groupFilter[value] = true
			}
		}
		page.checked.Clear()
		state.rebuildPathCommandOrder()
	}
}

// pathCommandShortcutLabel is the shortcut button's text: recording, the chord
// it holds, or the invitation to set one.
func (state *State) pathCommandShortcutLabel(edit *pathCommandEdit) string {
	m := state.messages.Tools
	if edit.capturing {
		return m.SnippetShortcutRecording
	}
	if edit.shortcut.Valid() {
		return chordLabel(edit.shortcut)
	}
	return m.SnippetShortcutNone
}

// capturePathCommandShortcut takes the chord pressed while the shortcut button
// records, validating it and refusing one another control already owns.
func (state *State) capturePathCommandShortcut(event gfx.KeyEvent, chord keymap.Chord, ok bool) gfx.EventResult {
	edit := &state.pathCommands.edit
	if event.Repeat {
		return gfx.EventResult{Handled: true}
	}
	if event.Key == gfx.KeyEscape {
		edit.capturing = false
		edit.shortcutWarn = ""
		if snippetShortcutReachesTerminal(edit.shortcut) {
			edit.shortcutWarn = state.messages.Tools.SnippetShortcutWarn
		}
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	result := gfx.EventResult{Handled: true, Repaint: true}
	if !ok || !validForSnippet(chord) {
		edit.error = state.messages.Tools.SnippetShortcutInvalid
		return result
	}
	skip := edit.index
	if !edit.editing {
		skip = -1
	}
	if owner := state.chordOwner(chord, skip); owner != "" {
		edit.error = fmt.Sprintf(state.messages.ShortcutsConflictFmt, owner)
		return result
	}
	edit.shortcut = chord
	edit.capturing = false
	edit.shortcutWarn = ""
	if snippetShortcutReachesTerminal(chord) {
		edit.shortcutWarn = state.messages.Tools.SnippetShortcutWarn
	}
	edit.error = ""
	return result
}

// ---- draggable column widths ----

func columnResizeComponent(canvas *gfx.Canvas, theme gfx.Theme, resize *pathCommandColumnResize) components.ColumnResize {
	return components.BeginColumnResize(canvas, theme, resize.bounds, resize.widths[:]).
		Minimums(resize.minimums[:]).Dividers(resize.ids[:]).HandleSize(8)
}

func (state *State) paintPathCommandColumnResize(d *ui.DrawContext) {
	page := &state.pathCommands
	if page.tab != pathTabSnippets || state.modal != modalNone || state.activeSection != sectionPathCommands {
		return
	}
	resize := &page.colResize
	if !resize.setup {
		for index := 0; index < 4; index++ {
			resize.ids[index] = hitPathCommandColDivider.At(index)
			resize.labels[index] = state.messages.Tools.FilesResizeColumn
		}
		resize.setup = true
	}
	first, okFirst := page.table.HeaderRect(0)
	if !okFirst || first.Height <= 0 || first.Width <= 0 {
		return
	}
	total := float32(0)
	for index := 0; index < 5; index++ {
		resize.widths[index] = page.drawWidths[index]
		resize.minimums[index] = min(float32(64), page.drawWidths[index])
		total += page.drawWidths[index]
	}
	resize.bounds = gfx.Rect{X: first.X, Y: first.Y, Width: total, Height: first.Height}
	columnResizeComponent(d.Canvas, *d.Theme, resize).Paint(resize.columns[:], resize.dividers[:], resize.hits[:], resize.labels[:])
}

func (state *State) pathCommandColumnPointer(event gfx.PointerEvent) (gfx.EventResult, bool) {
	page := &state.pathCommands
	resize := &page.colResize
	if resize.dragging {
		switch event.Kind {
		case gfx.PointerMove, gfx.PointerUp, gfx.PointerExit:
			if edit, ok := columnResizeComponent(nil, gfx.Theme{}, resize).Edit(resize.divider, event.X-resize.grab); ok {
				divider := resize.divider
				if divider < 3 {
					page.colWidths[divider] = edit.Left
					page.colWidths[divider+1] = edit.Right
				} else {
					// The command column is derived from what is left; resizing
					// its left divider sets only the shortcut column before it.
					page.colWidths[3] = edit.Left
				}
				resize.widths[divider] = edit.Left
				resize.widths[divider+1] = edit.Right
				page.drawWidths[divider] = edit.Left
				page.drawWidths[divider+1] = edit.Right
			}
			if event.Kind == gfx.PointerUp || event.Kind == gfx.PointerExit {
				resize.dragging = false
			}
			return gfx.EventResult{Handled: true, Repaint: true}, true
		}
		return gfx.EventResult{}, false
	}
	if state.activeSection != sectionPathCommands || state.modal != modalNone || page.tab != pathTabSnippets {
		return gfx.EventResult{}, false
	}
	divider, ok := event.Target.In(hitPathCommandColDivider)
	if !ok || divider < 0 || divider >= 4 {
		return gfx.EventResult{}, false
	}
	if event.Kind == gfx.PointerDown && event.Button == gfx.PointerButtonPrimary {
		resize.dragging = true
		resize.divider = divider
		resize.grab = event.X - resize.dividers[divider].X
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	return gfx.EventResult{}, false
}
