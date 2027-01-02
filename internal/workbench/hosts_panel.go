package workbench

import (
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// hostsPanelHits is the place of the controls the session manager declares.
var hostsPanelHits = tree.Feature("hosts-panel")

var (
	hitHostsPanel         = tree.ID(hostsPanelHits, "toggle")
	hitHostsPanelClose    = tree.ID(hostsPanelHits, "close")
	hitHostsPanelNew      = tree.ID(hostsPanelHits, "new-host")
	hitHostsPanelNewGroup = tree.ID(hostsPanelHits, "new-group")
	hitHostsPanelManage   = tree.ID(hostsPanelHits, "manage")
	hitHostsPanelSearch   = tree.ID(hostsPanelHits, "search")
	hitHostsPanelDivider  = tree.ID(hostsPanelHits, "divider")
	hitHostsPanelExpand   = tree.ID(hostsPanelHits, "expand-all")
	hitHostsPanelCollapse = tree.ID(hostsPanelHits, "collapse-all")
	// hitHostsPanelDetailed is the switch between the compact list and the two
	// line rows that spell each host's connection.
	hitHostsPanelDetailed = tree.ID(hostsPanelHits, "detailed")
	// hitHostsPanelRows is not a control: it is the identity one animated scalar
	// is kept under, so every host row grows together instead of per row.
	hitHostsPanelRows = tree.ID(hostsPanelHits, "rows")
	// hitHostsPanelConnected switches the session manager's list to connected
	// sessions only.
	hitHostsPanelConnected = tree.ID(hostsPanelHits, "connected-only")
)

// The session manager is the saved hosts and their groups as a tree beside the
// terminals, so a host can be opened without leaving the terminal for the hosts
// page. It lives in the window, not in a workspace: the catalog is the same
// whichever tab is on show.
const (
	hostsPanelDefaultWidth = float32(240)
	hostsPanelMinWidth     = float32(180)
	hostsPanelMaxWidth     = float32(420)
	// hostsPanelMaxShare is the most of the content area the panel may take, so
	// the terminals keep their room however wide the user dragged it.
	hostsPanelMaxShare = float32(0.4)
	// hostsPanelMinFrame is the content width below which the panel is not
	// shown, as a window too narrow for it keeps its room for the terminals.
	hostsPanelMinFrame = float32(760)
	hostsPanelHeader   = float32(40)
	hostsPanelSearch   = float32(36)
	hostsPanelGroupRow = float32(30)
	hostsPanelHostRow  = float32(32)
	// hostsPanelHostRowDetailed is what a host row grows to while the panel shows
	// the connection under the name: a padding, the name's line, the connection's
	// line and the padding again.
	hostsPanelHostRowDetailed = float32(48)
	hostsPanelNameLine        = float32(20)
	hostsPanelDetailLine      = float32(16)
	hostsPanelRowPad          = float32(6)
	// hostsPanelSidePad is the horizontal padding shared by the search box, the
	// protocol filter, and flat (ungrouped) host rows so their left edges align.
	hostsPanelSidePad = float32(8)
	// hostsPanelGroupedHostLead is the leading offset after the tree's indent
	// for grouped host rows (20 + 4 = 24), aligning the badge with folder icons.
	hostsPanelGroupedHostLead = float32(4)
	hostsPanelIndent          = float32(20)
	hostsPanelBadge           = float32(16)
	hostsPanelLight           = float32(10)
	// hostsPanelLightInset keeps the connection light off the row's right edge,
	// where the tree's scrollbar is drawn over the rows.
	hostsPanelLightInset = float32(6)
	// hostsPanelHiddenValue stands in for a field the privacy switch hides.
	hostsPanelHiddenValue = "••••••"
)

// hostsPanelRowMotion is how a host row grows into its second line and back: the
// spring the tabs and the list rows glide with, fast and without a bounce.
var hostsPanelRowMotion = gfx.SpringMotion(220*time.Millisecond, 0)

// hostsPanel is the session manager's state. The rows are the group hierarchy
// the hosts page lists, filtered by the panel's own search box and not by the
// page's, and rebuilt when the catalog or the search changes.
type hostsPanel struct {
	open     bool
	width    float32
	resizing bool
	// detailed shows each host as two lines: its name, and the connection under
	// it. It is a preference of this window, saved with the panel's width.
	detailed bool
	// hostRow and hostReveal are this paint's host row height and how far its
	// second line shows, both from the one scalar the mode's transition drives.
	hostRow, hostReveal float32
	// selected is the host row last chosen; it is the panel's own, as the hosts
	// page keeps its selection for its own list.
	selected uint32
	// reveal is a host whose row the next paint scrolls into view and focuses,
	// asked for by the tab menu's Locate in Host Tree; zero asks for nothing.
	reveal                        uint32
	batch                         hostsPanelBatch
	batchDelete, batchGroupAction bool
	search                        ui.Field
	hintOpen                      bool
	hintIndex                     int
	kind                          hostConnectionType
	connectedOnly                 bool
	connectedHosts                map[uint32]struct{}
	connectedScratch              map[uint32]struct{}
	// body is the room below the header and search box; bounds is the whole
	// panel, where a secondary press off a row offers the catalog's top-level
	// actions.
	body   gfx.Rect
	bounds gfx.Rect
	// stale says the rows no longer follow the catalog, search or connection filter.
	stale  bool
	groups hostSearchGroups
	hosts  []int
	rows   []hostTreeRow

	tree    ui.TreeState
	node    func(int) ui.TreeNode
	label   func(int) string
	key     func(int) int
	content func(int)
	canDrop func(int, int, ui.TreeDrop) bool
	drawers []*hostsPanelRowDrawer
	next    int
}

// hostsPanelRowDrawer paints a host row's badge and light into the slots the
// row's declaration leaves for them. It is made once per row on screen and keeps
// its own index, so a paint makes no closure per row.
type hostsPanelRowDrawer struct {
	owner *State
	index int
	fn    func(*ui.DrawContext)
	// A drawer can be reused for another host as the tree scrolls. Cache by
	// displayed content so steady paints don't rebuild each row's hint.
	tip hostTipCache
}

// hostsPanelWidth is the panel's width inside a content area of the given width.
func (state *State) hostsPanelWidth(frameWidth float32) float32 {
	width := state.hostsPanel.width
	if width <= 0 {
		width = hostsPanelDefaultWidth
	}
	return min(max(width, hostsPanelMinWidth), min(hostsPanelMaxWidth, frameWidth*hostsPanelMaxShare))
}

// hostsPanelVisible reports whether the window shows the panel now.
func (state *State) hostsPanelVisible() bool {
	return state.terminalPage() && state.windowDockPlan(state.viewport).docked(sidePanelHosts)
}

func (state *State) toggleHostsPanel() {
	panel := &state.hostsPanel
	panel.open = !panel.open
	panel.resizing = false
	panel.stale = true
	state.refitForHostsPanel()
	state.save()
}

// refitForHostsPanel gives the terminals the room the panel left them: every
// workspace shares the window's content area, so all of them change.
func (state *State) refitForHostsPanel() {
	state.fitTerminals()
	state.fitSFTP(state.viewport)
}

func (state *State) clickHostsPanel(id gfx.ID) bool {
	if i, ok := id.In(hitHostDetailCopy); ok {
		if uint32(i) == state.hostDetail.showing {
			state.copyHostDetails()
		}
		return true
	}
	switch id {
	case hitHostsPanel:
		if state.hostsPanelRevealable() {
			state.toggleHostsPanel()
		}
		return true
	case hitHostsPanelDetailed:
		state.toggleHostsPanelDetailed()
		return true
	case hitHostsPanelConnected:
		state.toggleHostsPanelConnectedOnly()
		return true
	}
	return false
}

func (state *State) toggleHostsPanelConnectedOnly() {
	panel := &state.hostsPanel
	panel.connectedOnly = !panel.connectedOnly
	panel.stale = true
}

// syncHostsPanelConnections checks the same sessions as hostLight, including
// those owned by other tools. Only a change to the set of connected hosts
// invalidates the rows, so one of several sessions can close without a rebuild.
func (state *State) syncHostsPanelConnections() {
	panel := &state.hostsPanel
	if !panel.connectedOnly {
		return
	}
	if panel.connectedScratch == nil {
		panel.connectedScratch = make(map[uint32]struct{})
	}
	clear(panel.connectedScratch)
	for session := range state.connectionSessions() {
		if kind, _ := state.sessionLight(session); session.HostID != 0 && kind == lightOn {
			panel.connectedScratch[session.HostID] = struct{}{}
		}
	}
	if !maps.Equal(panel.connectedHosts, panel.connectedScratch) {
		panel.connectedHosts, panel.connectedScratch = panel.connectedScratch, panel.connectedHosts
		panel.stale = true
	}
}

// toggleHostsPanelDetailed turns the connection line under each host's name on
// or off. The rows keep their order and the list keeps its place: the growth is
// the Tree's, which pins the row at the top of the viewport as heights change.
func (state *State) toggleHostsPanelDetailed() {
	state.hostsPanel.detailed = !state.hostsPanel.detailed
	state.save()
}

// hostsPanelRowMetrics is the host row's height this paint and how much of its
// second line shows. One scalar drives both, so every row grows on the same
// frame and the list never reflows row by row.
func (state *State) hostsPanelRowMetrics() (height, reveal float32) {
	panel := &state.hostsPanel
	target := hostsPanelHostRow
	if panel.detailed {
		target = hostsPanelHostRowDetailed
	}
	canvas := ui.Canvas()
	if canvas == nil {
		// A preview or a test has no frame clock: the mode shows where it is.
		reveal = 0
		if panel.detailed {
			reveal = 1
		}
		return target, reveal
	}
	height = canvas.Animate(hitHostsPanelRows, 0, target, hostsPanelRowMotion)
	return height, min(max((height-hostsPanelHostRow)/(hostsPanelHostRowDetailed-hostsPanelHostRow), 0), 1)
}

// hostsPanelRowHeight is the height a host row takes when the paint has not
// measured one yet.
func (state *State) hostsPanelRowHeight() float32 {
	if state.hostsPanel.hostRow > 0 {
		return state.hostsPanel.hostRow
	}
	if state.hostsPanel.detailed {
		return hostsPanelHostRowDetailed
	}
	return hostsPanelHostRow
}

// hostsPanelFns makes the functions the Tree keeps: a method value made in a
// paint allocates, and the Tree asks for each row.
func (state *State) hostsPanelFns() *hostsPanel {
	panel := &state.hostsPanel
	if panel.node != nil {
		return panel
	}
	panel.node = state.hostsPanelNode
	panel.label = state.hostsPanelLabel
	panel.key = state.hostsPanelKey
	panel.content = state.hostsPanelDeclareRow
	panel.canDrop = state.hostsPanelCanDrop
	panel.tree.Node = panel.node
	panel.tree.Key = panel.key
	panel.tree.CanDrop = panel.canDrop
	panel.tree.Header = state.hostsPanelRowPinned
	panel.tree.RowBackground = state.hostsPanelRowBackground
	panel.tree.Indent = hostsPanelIndent
	return panel
}

// hostsPanelRowPinned reports the rows that head a section of the panel: a group
// row stays at the top of the list while its hosts scroll under it, so the group
// can be closed without scrolling back up to it.
func (state *State) hostsPanelRowPinned(i int) bool {
	entry, ok := state.hostsPanelEntry(i)
	return ok && entry.Kind == hostTreeGroup
}

// hostsPanelRowBackground paints the group rows of the panel, the pinned ones
// among them, opaque: the hosts scrolling under a pinned group row are hidden.
func (state *State) hostsPanelRowBackground(i int) gfx.Color {
	if state.hostsPanelRowPinned(i) {
		return state.pal.workspace
	}
	return gfx.Color{}
}

// rebuildHostsPanelRows lists the rows the panel shows: the hosts the panel's
// search lets through, in the order the user chose for the hosts page, under the
// groups the page has open.
func (state *State) rebuildHostsPanelRows() {
	panel := &state.hostsPanel
	panel.stale = false
	panel.groups.setExact(state.exactSearch)
	panel.groups.setConnectedOnly(panel.connectedOnly)
	panel.groups.setQuery(panel.search.Text(), panel.kind, "")
	panel.hosts = panel.hosts[:0]
	for index, host := range state.hosts {
		if state.hostsPanelHostMatches(&panel.groups, host) {
			panel.hosts = append(panel.hosts, index)
		}
	}
	state.sortHostIndexes(panel.hosts)
	panel.rows = state.appendHostTreeRows(panel.rows[:0], panel.hosts, &panel.groups, state.namedHostGroups() == 0, false, "", panel.groups.expanded, false)
	state.pruneHostsPanelBatch()
}

// hostsPanelHostMatches applies the panel's search, connection-type and
// connected-only filters to one host.
func (state *State) hostsPanelHostMatches(filter *hostSearchGroups, host Host) bool {
	return filter.matches(host) && (!filter.connectedOnly || state.hostConnected(host))
}

// hostsPanelExpansionActions says which of expand-all and collapse-all would
// change the panel. A text search keeps its matches visible, so the controls
// stay disabled there. A protocol filter uses the panel's temporary folded paths
// and leaves the catalog's saved expansion alone.
func (state *State) hostsPanelExpansionActions() (expand, collapse bool) {
	panel := &state.hostsPanel
	if panel.groups.query != "" || state.namedHostGroups() == 0 {
		return false, false
	}
	if !panel.groups.filtered() {
		for _, group := range state.hostGroups {
			expand = expand || !group.Expanded
			collapse = collapse || group.Expanded
		}
		return expand, collapse
	}
	for _, row := range panel.rows {
		if row.Kind != hostTreeGroup {
			continue
		}
		if panel.groups.expanded(state.hostGroups[row.GroupIndex]) {
			collapse = true
		} else {
			expand = true
		}
	}
	return expand, collapse
}

// setHostsPanelGroupsExpanded expands or collapses the groups in the session
// manager. Without a protocol filter this is the saved catalog layout; with one
// it is a temporary view of the filtered rows, just like a single disclosure.
func (state *State) setHostsPanelGroupsExpanded(expanded bool) {
	panel := &state.hostsPanel
	if panel.groups.query != "" {
		return
	}
	if !expanded {
		panel.batch.includesHidden = false
	}
	if !panel.groups.filtered() {
		state.setHostGroupsExpanded(expanded)
		return
	}
	changed := false
	if expanded {
		changed = len(panel.groups.folded) != 0
		panel.groups.folded = nil
	} else {
		if panel.groups.folded == nil {
			panel.groups.folded = make(map[string]bool)
		}
		for _, row := range panel.rows {
			if row.Kind != hostTreeGroup {
				continue
			}
			name := state.hostGroups[row.GroupIndex].Name
			if !panel.groups.folded[name] {
				panel.groups.folded[name] = true
				changed = true
			}
		}
	}
	if changed {
		state.rebuildHostsPanelRows()
	}
}

// hostsPanelEntry is row i of the panel, or false for a row the catalog no
// longer has: a paint may come between a change to the hosts and the rebuild.
func (state *State) hostsPanelEntry(i int) (hostTreeRow, bool) {
	rows := state.hostsPanel.rows
	if i < 0 || i >= len(rows) {
		return hostTreeRow{}, false
	}
	entry := rows[i]
	if entry.Kind == hostTreeGroup {
		return entry, entry.GroupIndex < len(state.hostGroups)
	}
	return entry, entry.HostIndex < len(state.hosts)
}

// hostsPanelKey names a row by its place in the catalog, so the Tree keeps a
// row's focus as rows above it open and close: groups are odd and hosts even.
func (state *State) hostsPanelKey(i int) int {
	entry, ok := state.hostsPanelEntry(i)
	switch {
	case !ok:
		return -1 - i
	case entry.Kind == hostTreeGroup:
		return 2*entry.GroupIndex + 1
	}
	return 2 * entry.HostIndex
}

func (state *State) hostsPanelNode(i int) ui.TreeNode {
	entry, ok := state.hostsPanelEntry(i)
	if !ok {
		return ui.TreeNode{Height: state.hostsPanelRowHeight()}
	}
	panel := &state.hostsPanel
	if entry.Kind == hostTreeGroup {
		group := state.hostGroups[entry.GroupIndex]
		return ui.TreeNode{Depth: int(entry.Depth), Branch: true, Expanded: panel.groups.expanded(group), Height: hostsPanelGroupRow}
	}
	return ui.TreeNode{Depth: int(entry.Depth), Height: state.hostsPanelRowHeight(), Selected: panel.highlights(state.hosts[entry.HostIndex].ID)}
}

func (state *State) hostsPanelLabel(i int) string {
	entry, ok := state.hostsPanelEntry(i)
	switch {
	case !ok:
		return ""
	case entry.Kind == hostTreeGroup:
		return state.hostGroupLabel(state.hostGroups[entry.GroupIndex])
	}
	host := state.hosts[entry.HostIndex]
	label := state.hostPrivacySemanticLabel(host)
	if !state.hostsPanel.detailed || state.hostPrivacy.nameHidden() {
		return label
	}
	// What the second line shows is also what assistive technology reads, so a
	// row read aloud has the connection without a second look.
	return label + ", " + state.hostsPanelDetailLine(host)
}

// hostsPanelDetailLine is a host's connection as the row's second line spells
// it: the protocol and where it goes, with the parts the privacy switch hides
// replaced rather than shown.
func (state *State) hostsPanelDetailLine(host Host) string {
	if state.hostPrivacy.nameHidden() {
		return hostsPanelHiddenValue
	}
	return state.hostProtocolChoiceLabel(host.Protocol) + " " + state.hostsPanelPrivacyAddress(host)
}

// hostsPanelPrivacyAddress is sessionAddress with the account and the address
// masked where the privacy switch hides them: the connection line must not
// spell out what the rest of the window blurs.
func (state *State) hostsPanelPrivacyAddress(host Host) string {
	hidden := hostsPanelHiddenValue
	userHidden, addressHidden := state.hostPrivacy.userHidden(), state.hostPrivacy.addressHidden()
	switch {
	case host.isWSL():
		if userHidden && host.User != "" {
			host.User = hidden
		}
		if addressHidden {
			host.Address = hidden
		}
		return host.wslTarget(state.messages.WSL.DefaultDistribution)
	case host.ID == localHostID, host.Protocol == protocolSerial, host.Protocol == protocolADB, host.Protocol == protocolWeb, host.Protocol == protocolLocal:
		if addressHidden {
			return hidden
		}
		if host.Protocol == protocolLocal {
			if host.Address == "" {
				return state.messages.LocalShell.DefaultShell
			}
			return host.Address
		}
		return host.Address
	case host.Protocol == protocolFTP || host.Protocol == protocolTelnet || host.isDesktop():
		address := host.Address
		if addressHidden {
			address = hidden
		}
		return fmt.Sprintf("%s:%d", address, host.Port)
	}
	user, address := state.login(host), host.Address
	if userHidden {
		user = hidden
	}
	if addressHidden {
		address = hidden
	}
	return fmt.Sprintf("%s@%s:%d", user, address, host.Port)
}

// hostsPanelHostLead returns the leading offset for a host row's content:
// flat rows (Depth == 0) align with the search and protocol controls above,
// while grouped rows (Depth > 0) keep a 4px offset after the tree indent so
// their badges align with the group folder icons.
func hostsPanelHostLead(entry hostTreeRow) float32 {
	if entry.Depth == 0 {
		return hostsPanelSidePad
	}
	return hostsPanelGroupedHostLead
}

// hostsPanelDeclareRow declares what is in row i after the Tree's chevron: a
// group's name and count, or a host's badge, name and connection light. The
// badge and the light are painted into their slots by the row's drawer.
func (state *State) hostsPanelDeclareRow(i int) {
	panel := &state.hostsPanel

	entry, ok := state.hostsPanelEntry(i)
	if !ok {
		return
	}
	pal := state.pal
	if entry.Kind == hostTreeGroup {
		group := state.hostGroups[entry.GroupIndex]
		label := group.Label
		if hostGroupIsBucket(group.Name) {
			label = state.messages.HostGroupDefault
		}
		ui.Row().Fill().Gap(6).Items(ui.Center).Children(func() {
			folder := lucideIcons[iconFolderSolid]
			if panel.groups.expanded(group) {
				folder = lucideIcons[iconFolderSolidOpen]
			}
			ui.Icon(folder).Size(16, 16).Shrink(0)
			ui.Text(label).FontSize(metrics.FontSizeM).Weight(gfx.WeightSemibold).Color(pal.text).Ellipsis().Shrink(1)
			ui.Text(group.Digits).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.faint).Shrink(0)
		})
		return
	}
	host := state.hosts[entry.HostIndex]
	d := panel.drawer(state, i)
	lead := hostsPanelHostLead(entry)
	// The two lines take the heights the row was measured for, so the block sits
	// centered in the row however the fonts measure their own glyphs: the name
	// stays at the padding in both modes, the connection fills what is left.
	detail := min(max((panel.hostReveal-0.35)/0.65, 0), 1)
	row := ui.Row().Fill().Gap(8).Items(ui.Start).PadSides(hostsPanelRowPad, 0, 0, lead).Draw(d.fn)
	row.Children(func() {
		ui.Slot().Size(hostsPanelBadge, hostsPanelBadge).Shrink(0)
		ui.Column().Grow(1).MinWidth(0).Children(func() {
			ui.Text(host.Label).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).
				Color(pal.text).Height(hostsPanelNameLine).LineHeight(hostsPanelNameLine).Ellipsis()
			if detail > 0.01 {
				ui.Text(state.hostsPanelDetailLine(host)).FontSize(metrics.FontSizeS).
					Color(withAlpha(pal.muted, detail)).Height(hostsPanelDetailLine).LineHeight(hostsPanelDetailLine).Ellipsis()
			}
		})
		ui.Slot().Size(hostsPanelLight, hostsPanelLight).Shrink(0)
	})
	state.noteHostRowHover(host, entry.HostIndex, row, panel.tree.RowID(i), panel.tree.DisclosureID(i))
}

func (panel *hostsPanel) drawer(state *State, index int) *hostsPanelRowDrawer {
	if panel.next >= len(panel.drawers) {
		d := &hostsPanelRowDrawer{owner: state}
		d.fn = d.paint
		panel.drawers = append(panel.drawers, d)
	}
	d := panel.drawers[panel.next]
	panel.next++
	d.index = index
	return d
}

func (d *hostsPanelRowDrawer) tooltip(host Host) string {
	return d.tip.tooltip(d.owner, host)
}

// paint draws a host row's badge and light at the two ends of the
// row's room.
func (row *hostsPanelRowDrawer) paint(d *ui.DrawContext) {
	state, index := row.owner, row.index
	entry, ok := state.hostsPanelEntry(index)
	if !ok || entry.Kind != hostTreeHost {
		return
	}
	host := state.hosts[entry.HostIndex]
	if tip := row.tooltip(host); tip != "" {
		d.Canvas.HintSince(gfx.Mark{}, state.hostsPanel.tree.RowID(index), tip)
	}
	room := d.Rect
	pal := state.pal
	// The badge and the light are both centered in the row, so a row that grows
	// to show the connection keeps them on its middle line rather than on one of
	// the two lines of text.
	lead := hostsPanelHostLead(entry)
	badge := gfx.Rect{
		X: room.X + lead, Y: room.Y + (room.Height-hostsPanelBadge)/2,
		Width: hostsPanelBadge, Height: hostsPanelBadge,
	}
	state.paintHostCatalogIcon(d.Canvas, host, badge, pal.workspace)
	if kind, color := state.hostLight(host); kind != lightIdle {
		// The light keeps clear of the edge, where a scrolling tree draws its bar
		// over the row.
		x := room.X + room.Width - hostsPanelLight/2 - hostsPanelLightInset
		paintLight(d.Canvas, x, room.Y+room.Height/2, kind, color, pal.workspace)
	}
}

// declareHostsPanel declares the session manager at the edge of the terminals
// its tool is on: a header with its actions, the search box and the host tree,
// then the divider the user drags to size it. The terminals are declared before
// it, so the divider's strip takes the presses that fall on it.
func (state *State) declareHostsPanel() {
	if state.hostsPanel.open && state.rdpWorkspaceHostsOverlay() {
		ui.Overlay(ui.OverlaySpec{Band: ui.LayerPaneChrome, Bounds: ui.PageBounds()}).Children(func() {
			state.declareHostsPanelBodyAtDock(true)
		})
		return
	}
	state.declareHostsPanelBodyAtDock(false)
}

var hitFloatingHostsSurface = tree.ID(hostsPanelHits, "floating-surface")

func (state *State) declareHostsPanelBodyAtDock(floating bool) {
	panel := state.hostsPanelFns()
	placement := state.windowDockPlan(state.viewport).at[sidePanelHosts]
	if !placement.Docked || placement.Panel.Width <= 0 || placement.Panel.Height <= 0 {
		state.hostDetail.dismiss()
		panel.bounds, panel.body = gfx.Rect{}, gfx.Rect{}
		return
	}
	m, pal := state.messages, state.pal
	x, y, width, height := placement.Panel.X, placement.Panel.Y, placement.Panel.Width, placement.Panel.Height
	if floating {
		ui.Slot().Absolute().Left(x).Top(y).Size(width, height).HitWith(hitFloatingHostsSurface, m.NavHosts,
			gfx.HitOptions{Role: gfx.RoleGroup, SkipFocus: true})
	}
	state.declareDockHandle(sidePanelHosts, placement.Panel, hostsPanelHeader)
	background := pal.workspace
	if !floating {
		background = state.wallpaperSurface(background)
	}
	ui.Part("hosts-panel")
	ui.Column().Absolute().Left(x).Top(y).Size(width, height).Clip().Background(background).Children(func() {
		ui.Row().Height(hostsPanelHeader).Shrink(0).FillWidth().PadSides(0, 6, 0, 12).Gap(2).Items(ui.Center).Children(func() {
			ui.Text(m.NavHosts).FontSize(metrics.FontSizeM).Weight(gfx.WeightSemibold).Color(pal.text).Ellipsis().Grow(1).MinWidth(0)
			if ui.Button(m.NewHost).Icon(lucideIcons[iconPlus]).IconOnly().Ghost().Size(28, 28).Shrink(0).Tooltip(m.NewHost).Clicked() {
				ui.After(state.openNewHostDialog)
			}
			// The press is taken by the click path through the button's own
			// identity, the way the page's toolbar buttons are: a second
			// handler here would open the dialog twice for one press.
			ui.Button(m.NewGroup).Hit(hitHostsPanelNewGroup, m.NewGroup).Icon(lucideIcons[iconFolderPlus]).IconOnly().Ghost().Size(28, 28).Shrink(0).Tooltip(m.NewGroup)
			// The mode switch sits between the group action and the catalog's own:
			// its glyph shows a row turning into a two-part panel when the list is
			// compact, and back into a plain list when it is not.
			detailIcon, detailHint, detailStyle := iconPanelsTopLeft, m.HostsPanel.ShowDetails, iconButtonQuiet
			if state.hostsPanel.detailed {
				detailIcon, detailHint, detailStyle = iconListTree, m.HostsPanel.ShowCompact, iconButtonActive
			}
			state.declareIconButton(hitHostsPanelDetailed, detailIcon, detailHint, false, detailStyle).Size(28, 28)
			if ui.Button(m.HostsPanel.Manage).Icon(lucideIcons[iconHosts]).IconOnly().Ghost().Size(28, 28).Shrink(0).Tooltip(m.HostsPanel.Manage).Clicked() {
				ui.After(state.manageHostsFromPanel)
			}
			if ui.Button(m.HostsPanel.Close).Icon(lucideIcons[iconClose]).IconOnly().Ghost().Size(28, 28).Shrink(0).Tooltip(m.HostsPanel.Close).Clicked() {
				canvas := ui.Canvas()
				ui.After(func() {
					state.toggleHostsPanel()
					canvas.RequestFocus(state.activeTerminalFocusHit())
				})
			}
		})
		state.syncHostsPanelConnections()
		if panel.stale {
			state.rebuildHostsPanelRows()
		}
		searchPreview := state.hostsPanelQuickConnectPreview()
		searchRow := ui.Row().Height(hostsPanelSearch).Shrink(0).FillWidth().PadSides(0, hostsPanelSidePad, 6, hostsPanelSidePad).Gap(4).Items(ui.Center)
		searchRow.Children(func() {
			input := ui.TextField(&panel.search, m.NavSearch, m.SearchPlaceholderCompact, ui.WithID(hitHostsPanelSearch)).
				Icon(lucideIcons[iconSearch]).FontSize(metrics.FontSizeS).Height(28).Grow(1).MinWidth(0)
			if panel.search.Text() != "" {
				panel.hintOpen = false
				input = input.Action(lucideIcons[iconClose], m.SearchClear)
				if input.ActionClicked() {
					panel.search.SetText("")
					panel.stale = true
				}
			} else {
				input = input.Action(lucideIcons[iconHelp], m.QuickConnectHint.Trigger)
				if input.ActionClicked() {
					ui.After(func() {
						panel.hintOpen = !panel.hintOpen
						if panel.hintOpen {
							panel.hintIndex = 0
						} else {
							state.pendingFocus = hitHostsPanelSearch
						}
					})
				}
			}
			if input.Changed() {
				panel.stale = true
			}
			if input.Submitted() {
				state.submitHostsPanelSearch(ui.Canvas())
			}
			if searchPreview.canConnect {
				connectLabel := state.hostsConnectButtonLabel(searchPreview)
				ui.Button(connectLabel).Hit(hitHostsPanelQuickConnect, connectLabel).
					Icon(lucideIcons[iconPlug]).IconOnly().Primary().Size(28, 28).Shrink(0).Tooltip(connectLabel)
			}
		})
		state.declareQuickConnectHintPopover(searchRow, &panel.hintOpen, &panel.hintIndex, true)
		ui.Row().Height(hostsPanelSearch).Shrink(0).FillWidth().PadSides(0, hostsPanelSidePad, 6, hostsPanelSidePad).Gap(2).Items(ui.Center).Children(func() {
			if state.hostTypeSelect(&panel.kind).Height(28).Grow(1).MinWidth(0).Changed() {
				panel.stale = true
			}
			connectedHint, connectedStyle := m.HostsPanel.OnlyConnected, iconButtonQuiet
			if panel.connectedOnly {
				connectedHint, connectedStyle = m.HostsPanel.ShowAll, iconButtonActive
			}
			state.declareIconButton(hitHostsPanelConnected, iconPlug, connectedHint, false, connectedStyle).Size(28, 28)
			// The rows follow this frame's search before the buttons ask whether
			// the bulk controls are available.
			if panel.stale {
				state.rebuildHostsPanelRows()
				searchPreview = state.hostsPanelQuickConnectPreview()
			}
			expand, collapse := state.hostsPanelExpansionActions()
			if ui.Button(m.HostGroupActions.ExpandAll).Hit(hitHostsPanelExpand, m.HostGroupActions.ExpandAll).Icon(lucideIcons[iconChevronsExpand]).IconOnly().Ghost().Size(28, 28).Shrink(0).
				Tooltip(m.HostGroupActions.ExpandAll).Disabled(!expand).Clicked() {
				ui.After(func() { state.setHostsPanelGroupsExpanded(true) })
			}
			if ui.Button(m.HostGroupActions.CollapseAll).Hit(hitHostsPanelCollapse, m.HostGroupActions.CollapseAll).Icon(lucideIcons[iconChevronsCollapse]).IconOnly().Ghost().Size(28, 28).Shrink(0).
				Tooltip(m.HostGroupActions.CollapseAll).Disabled(!collapse).Clicked() {
				ui.After(func() { state.setHostsPanelGroupsExpanded(false) })
			}
		})
		panel.bounds = placement.Panel
		panel.body = gfx.Rect{
			X: x, Y: y + hostsPanelHeader + 2*hostsPanelSearch,
			Width: width, Height: max(height-hostsPanelHeader-2*hostsPanelSearch, 0),
		}
		if len(panel.batch.ids) != 0 {
			panel.body.Height = max(0, panel.body.Height-hostsPanelSearch)
		}
		state.declareHostsPanelBody(panel, searchPreview)
		if len(panel.batch.ids) != 0 {
			state.declareHostsPanelBatch()
		}
	})
	state.declareDockPlacement(sidePanelHosts, m.HostsPanel.Resize, placement)
}

// declareHostsPanelBody declares the host tree, or what stands in its place
// while the catalog is empty or the search finds nothing.
func (state *State) declareHostsPanelBody(panel *hostsPanel, preview quickConnectPreview) {
	m, pal := state.messages, state.pal
	if len(panel.rows) == 0 {
		state.hostDetail.dismiss()
		if preview.isTemporary {
			sub := fmt.Sprintf(m.QuickConnectHint.EmptySubFmt, preview.protocolLabel)
			action := fmt.Sprintf(m.QuickConnectHint.EmptyActionFmt, preview.displayTarget)
			maxBtnW := max(panel.bounds.Width-24, 120)
			label := truncateSingleLine(ui.Canvas(), action, metrics.FontSizeS, gfx.WeightMedium, max(maxBtnW-44, 60))
			ui.Column().Grow(1).FillWidth().Items(ui.Center).Gap(8).PadSides(24, 12, 0, 12).Children(func() {
				ui.Text(m.QuickConnectHint.EmptyTitle).FontSize(metrics.FontSizeS).Weight(gfx.WeightSemibold).Color(pal.text).TextCenter().Ellipsis().FillWidth()
				ui.Paragraph(sub, 3).FontSize(metrics.FontSizeS - 1).Color(pal.muted).LineHeight(16).TextCenter().FillWidth()
				ui.Button(label).Hit(hitHostsPanelConnectEmpty, action).
					Icon(lucideIcons[iconPlug]).Primary().XSmall().Height(28).MaxWidth(maxBtnW).Tooltip(action)
			})
			return
		}
		text := m.NoMatches
		if len(state.hosts) == 0 {
			text = m.HostsEmpty
		} else if panel.connectedOnly && !state.anyHostConnected() {
			text = m.HostsPanel.NoConnected
		}
		ui.Column().Grow(1).FillWidth().Items(ui.Center).PadSides(24, 16, 0, 16).Children(func() {
			ui.Text(text).FontSize(metrics.FontSizeS).Color(pal.muted)
		})
		return
	}
	panel.next = 0
	// The row height is read before the rows are declared: the mode's transition
	// gives it, and every host row takes it for this paint.
	panel.hostRow, panel.hostReveal = state.hostsPanelRowMetrics()
	panel.tree.RowHeight = panel.hostRow
	panel.tree.CanDrop = panel.canDrop
	tree := ui.Tree(&panel.tree, len(panel.rows), panel.label, panel.content).Grow(1).FillWidth().Scrollbars().ScrollbarSize(hostListBarWidth)
	// The tree owns the disclosure hit area, so inset the whole hierarchy.
	// Flat rows already supply this spacing in hostsPanelHostLead.
	if panel.rows[0].Kind == hostTreeGroup {
		tree.MarginLeft(hostsPanelSidePad)
	}
	if panel.reveal != 0 {
		if row := state.hostsPanelRowIndex(panel.reveal); row >= 0 {
			// The scroll is asked for after the tree declared these rows: a
			// request made before the declaration is clamped to the content the
			// list had before, which a cleared search or a panel that just
			// opened may have left shorter than the row. The frame request
			// carries it to the paint that applies it against these rows.
			panel.tree.ScrollIntoView(row)
			if canvas := ui.Canvas(); canvas != nil {
				canvas.RequestFocusOnce(panel.tree.RowID(row))
				canvas.RequestFrame()
			}
		}
		panel.reveal = 0
	}
	state.declareHostDetailPreview()
	state.hostsPanelChanges(panel)
}

// hostsPanelChanges applies what the user did to the tree in this declaration:
// a chevron or a click on a group opens or closes it, and a click on a host
// selects it and visits its open terminal. Only a double click or Enter starts
// a connection. Changes to the active pane or the rows wait until after paint.
func (state *State) hostsPanelChanges(panel *hostsPanel) {
	fold := treeClickOnce(ui.Canvas())
	if i, ok := panel.tree.Toggled(); ok && fold {
		if entry, found := state.hostsPanelEntry(i); found && entry.Kind == hostTreeGroup {
			group := entry.GroupIndex
			ui.After(func() { state.toggleHostsPanelGroup(group) })
		}
	}
	if i, ok := panel.tree.Chosen(); ok {
		if entry, found := state.hostsPanelEntry(i); found {
			if entry.Kind == hostTreeGroup {
				if fold {
					group := entry.GroupIndex
					ui.After(func() { state.toggleHostsPanelGroup(group) })
				}
			} else {
				hostID := state.hosts[entry.HostIndex].ID
				panel.chooseOne(hostID)
				ui.After(func() { state.focusHostsPanelTerminal(hostID) })
			}
		}
	}
	if move, ok := panel.tree.Dropped(); ok {
		state.hostsPanelDrop(panel, move)
	}
}

// A single click only visits an existing shell. Keep the current pane when
// several terminals belong to the same saved host, even with reuse turned off.
func (state *State) focusHostsPanelTerminal(hostID uint32) {
	if !state.hostsPanelLive() {
		return
	}
	var target uint32
	for i := range state.sessions {
		session := &state.sessions[i]
		if session.HostID != hostID || session.containerCommand != "" || session.term == nil || session.term.shell == nil || session.term.ended {
			continue
		}
		if target == 0 || session.ID == state.activeSessionID {
			target = session.ID
		}
	}
	if target != 0 && state.ActivatePane(target) {
		state.pendingFocus = state.activeTerminalFocusHit()
	}
}

func (state *State) toggleHostsPanelGroup(index int) {
	panel := &state.hostsPanel
	if index >= 0 && index < len(state.hostGroups) && panel.groups.expanded(state.hostGroups[index]) {
		panel.batch.includesHidden = false
	}
	state.toggleHostGroupForSearch(index, &panel.groups)
}

// hostsPanelCanDrop accepts the drags the panel shows: a group into a group, a
// host into a group, and a host beside another host. Dropping a group beside a
// host would mix the two kinds in the row order, so only groups order against
// groups.
func (state *State) hostsPanelCanDrop(from, to int, where ui.TreeDrop) bool {
	panel := &state.hostsPanel
	if state.modal != modalNone || !state.terminalPage() || !panel.open {
		return false
	}
	source, sourceOK := state.hostsPanelEntry(from)
	target, targetOK := state.hostsPanelEntry(to)
	if !sourceOK || !targetOK || from == to {
		return false
	}
	if source.Kind == hostTreeGroup {
		if target.Kind != hostTreeGroup {
			return false
		}
		switch where {
		case ui.TreeDropInside:
			return state.hostGroupMoveAllowed(source.GroupIndex, target.GroupIndex)
		case ui.TreeDropBefore, ui.TreeDropAfter:
			return state.hostGroupMoveBesideAllowed(source.GroupIndex, target.GroupIndex)
		}
		return false
	}
	if len(panel.batch.ids) > 1 && panel.highlights(state.hosts[source.HostIndex].ID) {
		return target.Kind == hostTreeGroup && where == ui.TreeDropInside
	}
	switch target.Kind {
	case hostTreeGroup:
		return where == ui.TreeDropInside
	case hostTreeHost:
		return where != ui.TreeDropInside
	}
	return false
}

// hostsPanelDrop applies a drop to the catalog after the paint that declared
// the rows: the row indices and the hosts are read before the move, which may
// rebuild them.
func (state *State) hostsPanelDrop(panel *hostsPanel, move ui.TreeMove) {
	source, sourceOK := state.hostsPanelEntry(move.From)
	target, targetOK := state.hostsPanelEntry(move.To)
	if !sourceOK || !targetOK {
		return
	}
	if source.Kind == hostTreeGroup {
		path := state.hostGroups[source.GroupIndex].Name
		if path == "" || target.Kind != hostTreeGroup {
			return
		}
		parent := state.hostGroups[target.GroupIndex].Name
		switch move.Where {
		case ui.TreeDropInside:
			ui.After(func() {
				if !state.hostsPanelLive() {
					return
				}
				if !state.moveHostGroup(path, parent) {
					state.status, state.dialogError = state.dialogError, ""
				}
			})
		case ui.TreeDropBefore, ui.TreeDropAfter:
			after := move.Where == ui.TreeDropAfter
			ui.After(func() {
				if !state.hostsPanelLive() {
					return
				}
				sourceAt, targetAt := state.hostGroupIndex(path), state.hostGroupIndex(parent)
				if sourceAt < 0 || targetAt < 0 || !state.moveHostGroupBeside(sourceAt, targetAt, after) {
					state.status, state.dialogError = state.dialogError, ""
				}
			})
		}
		return
	}
	hostID := state.hosts[source.HostIndex].ID
	switch target.Kind {
	case hostTreeGroup:
		group := state.hostGroups[target.GroupIndex].Name
		ids := panel.selectedBatchFor(hostID)
		ui.After(func() {
			if !state.hostsPanelLive() {
				return
			}
			if len(ids) > 1 {
				state.moveHostsPanelBatch(ids, group)
			} else {
				state.moveHostToGroup(hostID, group)
			}
		})
	case hostTreeHost:
		targetID := state.hosts[target.HostIndex].ID
		after := move.Where == ui.TreeDropAfter
		ui.After(func() {
			if !state.hostsPanelLive() {
				return
			}
			state.reorderHostBeside(hostID, targetID, after)
		})
	}
}

// hostsPanelLive says the session manager is still the page's to change when a
// drop's deferred move runs: a modal or another page took over in between.
func (state *State) hostsPanelLive() bool {
	return state.terminalPage() && state.hostsPanel.open && state.modal == modalNone
}

// manageHostsFromPanel leaves the terminals for the hosts page, where the
// catalog is edited as a whole.
func (state *State) manageHostsFromPanel() {
	state.setActiveSection(sectionHosts)
	state.save()
}

// hostsPanelHostFromHit maps a pointer target to the host row it names.
func (state *State) hostsPanelHostFromHit(id gfx.ID) (Host, bool) {
	panel := &state.hostsPanel
	if id.IsZero() || !panel.open {
		return Host{}, false
	}
	for i := range panel.rows {
		if id != panel.tree.RowID(i) {
			continue
		}
		if entry, ok := state.hostsPanelEntry(i); ok && entry.Kind == hostTreeHost {
			return state.hosts[entry.HostIndex], true
		}
		return Host{}, false
	}
	return Host{}, false
}

// hostsPanelGroupFromHit maps a pointer target to the group row it names.
func (state *State) hostsPanelGroupFromHit(id gfx.ID) (int, bool) {
	panel := &state.hostsPanel
	if id.IsZero() || !panel.open {
		return 0, false
	}
	for i := range panel.rows {
		if id != panel.tree.RowID(i) && id != panel.tree.DisclosureID(i) {
			continue
		}
		if entry, ok := state.hostsPanelEntry(i); ok && entry.Kind == hostTreeGroup {
			return entry.GroupIndex, true
		}
		return 0, false
	}
	return 0, false
}

// hostsPanelOwnsTreeFocus reports whether id is a host row, group row, or
// group disclosure inside the visible session manager tree.
func (state *State) hostsPanelOwnsTreeFocus(id gfx.ID) bool {
	if id.IsZero() || !state.hostsPanelVisible() {
		return false
	}
	if _, ok := state.hostsPanelHostFromHit(id); ok {
		return true
	}
	_, ok := state.hostsPanelGroupFromHit(id)
	return ok
}

// connectHostsPanelHost opens a host the same way the hosts page does.
func (state *State) connectHostsPanelHost(host Host) gfx.EventResult {
	state.hostsPanel.chooseOne(host.ID)
	state.selectedHostID = host.ID
	state.pendingWorkspace, state.pendingPane = 0, 0
	state.activateHostRow(host)
	return gfx.EventResult{Handled: true, Repaint: true, Focus: state.activeTerminalFocusHit()}
}

// hostsPanelQueryConnects reports whether the text in the session manager's
// search box asks to connect rather than to filter: a saved host spelled out by
// its exact label or address, or a network target the text spells out, such as
// "ssh user@host" or "telnet host" (see looksLikeConnectionTarget). A plain
// search word stays a filter.
func (state *State) hostsPanelQueryConnects(query string) bool {
	return state.inspectQuickConnectQuery(
		query,
		state.hostsPanelQuickConnectScope(),
		len(state.hostsPanel.hosts) == 0,
	).canConnect
}

func (state *State) hostsPanelQuickConnectScope() quickConnectScope {
	panel := &state.hostsPanel
	scope := quickConnectScope{kind: panel.kind}
	if panel.connectedOnly {
		scope.allow = state.hostConnected
	}
	return scope
}

// submitHostsPanelSearch acts on Enter in the session manager's search box. A
// typed connection target opens a session the way the hosts page's search box
// opens it; any other text, and an empty box, leaves the keyboard on the first
// host row so Enter again connects the row. The panel's connection-type filter
// bounds what a target may open; its search text narrows the tree, not the
// scope, as the hosts page's protocol filter leaves its text search out.
func (state *State) submitHostsPanelSearch(canvas *gfx.Canvas) {
	panel := &state.hostsPanel
	if panel.stale {
		state.rebuildHostsPanelRows()
	}
	query := strings.TrimSpace(panel.search.Text())
	if query != "" && state.hostsPanelQueryConnects(query) {
		scope := state.hostsPanelQuickConnectScope()
		ui.After(func() {
			state.pendingWorkspace, state.pendingPane = 0, 0
			state.connectQuery(query, scope)
		})
		return
	}
	if len(panel.rows) > 0 {
		canvas.RequestFocus(panel.tree.RowID(0))
	}
}

// hostsPanelPointer sizes the panel by its divider, connects a host on a double
// click and opens its menu on a secondary press. Only a double click connects:
// the panel stays beside the new tab, so the third press of a triple click lands
// on the same row and would open the host a second time.
func (state *State) hostsPanelPointer(event gfx.PointerEvent) (gfx.EventResult, bool) {
	panel := &state.hostsPanel
	if !panel.open {
		return gfx.EventResult{}, false
	}
	if state.modal != modalNone || !state.terminalPage() {
		panel.resizing = false
		return gfx.EventResult{}, false
	}
	if event.Kind != gfx.PointerDown {
		return gfx.EventResult{}, false
	}
	at := gfx.Point{X: event.X, Y: event.Y}
	if host, ok := state.hostsPanelHostFromHit(event.Target); ok {
		switch {
		case event.Button == gfx.PointerButtonPrimary && event.Modifiers&(gfx.ModifierShift|gfx.ModifierControl|gfx.ModifierMeta) != 0:
			state.selectHostsPanelRow(host.ID, event.Modifiers&gfx.ModifierShift != 0)
			return gfx.EventResult{Handled: true, Repaint: true, Focus: event.Target}, true
		case event.Button == gfx.PointerButtonPrimary && event.DoubleClick():
			return state.connectHostsPanelHost(host), true
		case event.Button == gfx.PointerButtonSecondary:
			batch := len(panel.batch.ids) > 0 && panel.highlights(host.ID)
			panel.selected = host.ID
			state.selectedHostID = host.ID
			state.hostBlankMenu.open = false
			state.hostMenu = hostMenu{open: true, host: host.ID, at: at, panelBatch: batch}
			return gfx.EventResult{Handled: true, Repaint: true}, true
		}
		return gfx.EventResult{}, false
	}
	if group, ok := state.hostsPanelGroupFromHit(event.Target); ok {
		if event.Button == gfx.PointerButtonSecondary {
			state.openHostGroupActions(state.hostGroups[group].Name, at)
			state.groupActions.fromPanel = true
			return gfx.EventResult{Handled: true, Repaint: true}, true
		}
		return gfx.EventResult{}, false
	}
	// A secondary press on the panel's own background starts a catalog at the
	// top level. A press with any other target belongs to a control, a row, or
	// an open menu's backdrop: the backdrop's own handler must dismiss that menu
	// first, and the runtime delivers the press again to the row underneath.
	if event.Button == gfx.PointerButtonSecondary && !event.OnSurface && (event.Target.IsZero() || event.Target == hitFloatingHostsSurface) && pointInRect(event.X, event.Y, panel.bounds) {
		state.openHostBlankMenu(at)
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	return gfx.EventResult{}, false
}

// hostsPanelKeyPress connects the host row the keyboard is on when Enter is pressed;
// the Tree itself only selects on Enter.
func (state *State) hostsPanelKeyPress(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if event.Release || event.Repeat || state.modal != modalNone || !state.terminalPage() {
		return gfx.EventResult{}, false
	}
	host, ok := state.hostsPanelHostFromHit(event.Target)
	_, group := state.hostsPanelGroupFromHit(event.Target)
	if ok || group {
		switch {
		case (event.Modifiers == gfx.ModifierControl || event.Modifiers == gfx.ModifierMeta) && strings.EqualFold(event.Text, "a"):
			state.selectVisibleHostsPanelRows()
			return gfx.EventResult{Handled: true, Repaint: true}, true
		case event.Key == gfx.KeyEscape && event.Modifiers == 0 && len(state.hostsPanel.batch.ids) != 0:
			state.hostsPanel.chooseOne(0)
			return gfx.EventResult{Handled: true, Repaint: true}, true
		}
	}
	if !ok || event.Key != gfx.KeyEnter || event.Modifiers != 0 {
		return gfx.EventResult{}, false
	}
	return state.connectHostsPanelHost(host), true
}
