package workbench

import (
	"slices"
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	layoutcore "motty/internal/workspace"
)

type toolbarDockHit struct {
	tool   barTool
	zone   toolbarDockZone
	bounds gfx.Rect
}

type toolbarDockSlot struct {
	tool barTool
	box  ui.Box
}

func (tool barTool) dockHitOptions() gfx.HitOptions {
	if tool.id == hitAppNavigation {
		return gfx.HitOptions{Expandable: true, Expanded: tool.style == iconButtonActive}
	}
	return gfx.HitOptions{}
}

type toolbarDockTopGroup struct {
	tools   []barTool
	visible int
	buffer  [maxBarTools]barTool
	area    ui.Box
	slots   []toolbarDockSlot
}
type toolbarDockDrop struct {
	valid  bool
	zone   toolbarDockZone
	before gfx.ID
	marker gfx.Rect
}
type toolbarDockDrag struct {
	pressed, active, cancelled bool
	tool                       barTool
	start, at                  gfx.Point
	drop                       toolbarDockDrop
}
type toolbarDockUI struct {
	shortcutHints           [shortcutActionCount]toolbarHint
	hits                    [maxBarTools]toolbarDockHit
	count                   int
	topLeft, topRight       toolbarDockTopGroup
	zones                   [len(toolbarDockZones)]gfx.Rect
	drag                    toolbarDockDrag
	menu                    bool
	menuTool                gfx.ID
	menuAt                  gfx.Point
	overflow                bool
	sideScroll              [4]float32
	sideMax                 [4]float32
	sideViewports           [4]gfx.Rect
	bottomScroll, bottomMax [2]float32
	bottomViewports         [2]gfx.Rect
	// The workbench page declares every strip: the top as the bar's own row,
	// the bottom and each side as Part-named absolute containers. The tools
	// themselves keep the identities the window names by hand. The scratch
	// values below are this paint's declaration.
	topOverflow       bool
	bottomBounds      gfx.Rect
	bottomLeftWidth   float32
	bottomRightWidth  float32
	bottomLeft        ui.Box
	bottomRight       ui.Box
	bottomLeftBuffer  [maxBarTools]barTool
	bottomRightBuffer [maxBarTools]barTool
	bottomLeftCount   int
	bottomRightCount  int
	sideTopBuffer     [maxBarTools]barTool
	sideBottomBuffer  [maxBarTools]barTool
	terminalBuffer    [maxBarTools]barTool
	sideScratch       [2]toolbarDockSideScratch
}

// Only pair buttons with keys that run the same action. The broadcast button,
// for example, opens a menu while its shortcuts immediately toggle a scope.
var toolbarShortcuts = map[gfx.ID]shortcutAction{
	hitHostsPanel:          shortcutHostsPanel,
	hitHistoryOpen:         shortcutHistory,
	hitAIToggle:            shortcutAssistant,
	hitWindowLocalTerminal: shortcutLocalTerminal,
	hitCommandPalette:      shortcutCommandPalette,
	hitWindowSettings:      shortcutSettings,
	hitTerminalSnippets:    shortcutSnippetPicker,
	hitPaneSplitHorizontal: shortcutPaneSplitHorizontal,
	hitPaneSplitVertical:   shortcutPaneSplitVertical,
	hitPaneClose:           shortcutPaneClose,
	hitSFTPOpen:            shortcutSFTP,
}

type toolbarHint struct {
	label, keys, text string
}

// Cache the tooltip across paints until the binding or the localized label
// changes. The files button's label also depends on the active session.
func (state *State) toolbarShortcutHint(id gfx.ID, label string) string {
	action := toolbarShortcuts[id]
	if action == shortcutNone || !state.shortcuts.chords.Chord(action).Valid() {
		return label
	}
	keys := state.shortcuts.labels[action]
	hint := &state.toolbarDock.shortcutHints[action]
	if hint.label != label || hint.keys != keys {
		hint.label, hint.keys = label, keys
		hint.text = label + " (" + keys + ")"
	}
	return hint.text
}

// toolbarDockSideScratch is what the workbench page's side container leaves for
// the group painted into each half of the rail.
type toolbarDockSideScratch struct {
	topHeight, bottomHeight float32
	top, bottom             ui.Box
}

// The bottom strip and each side rail are Part-named containers of the
// workbench page, so they share the window's identity tree and routing.
const toolbarDockBottomPart = "toolbar-dock-bottom"

var toolbarDockSideParts = [2]string{"toolbar-dock-side-right", "toolbar-dock-side-left"}

// toolbarDockSideAt numbers the sides: right is 0, left is 1.
func toolbarDockSideAt(left bool) int {
	if left {
		return 1
	}
	return 0
}

func toolbarDockZoneIndex(zone toolbarDockZone) int {
	switch zone {
	case toolbarDockTop:
		return 0
	case toolbarDockSideTop:
		return 1
	case toolbarDockSideBottom:
		return 2
	case toolbarDockBottom:
		return 3
	case toolbarDockLeftTop:
		return 4
	case toolbarDockLeftBottom:
		return 5
	case toolbarDockTopLeft:
		return 7
	default:
		return 6
	}
}

func (state *State) toolbarDockBounds(id gfx.ID) gfx.Rect {
	for _, hit := range state.toolbarDock.hits[:state.toolbarDock.count] {
		if hit.tool.id == id {
			return hit.bounds
		}
	}
	return gfx.Rect{}
}

func (state *State) registerToolbarDockTool(canvas *gfx.Canvas, tool barTool, zone toolbarDockZone, bounds gfx.Rect) {
	if _, ok := toolbarDockIdentity(tool.id); !ok || bounds.Width <= 0 || bounds.Height <= 0 {
		return
	}
	dock := &state.toolbarDock
	if dock.count < len(dock.hits) {
		dock.hits[dock.count] = toolbarDockHit{tool, zone, bounds}
		dock.count++
	}
	if tool.id == hitAIToggle && len(state.ai.approvals) > 0 && !state.aiPanelVisible() {
		canvas.Rounded(gfx.Rect{X: bounds.X + bounds.Width - 8, Y: bounds.Y + 2, Width: 6, Height: 6}, 3, state.pal.warning)
	}
	if tool.id == hitTransferCenter {
		state.paintTransferBadge(canvas)
	}
	if tool.id == hitWindowLocalTerminal {
		state.openLocalShellPickerOn(canvas, tool.id, false)
	}
}

// Both ends share the titlebar budget and one overflow menu. Give any slots
// unused by the shorter group to the longer one.
func (state *State) prepareToolbarDockTop(canvas *gfx.Canvas, broadcastLabel string) {
	dock := &state.toolbarDock
	left, right := &dock.topLeft, &dock.topRight
	left.tools = state.toolbarDockTools(toolbarDockTopLeft, &left.buffer)
	right.tools = state.toolbarDockTools(toolbarDockTop, &right.buffer)
	limit := state.toolbarTopLimit(canvas, broadcastLabel)
	dock.topOverflow = len(left.tools)+len(right.tools) > limit || state.borderlessActive()
	if dock.topOverflow {
		limit--
	}
	left.visible = min(len(left.tools), max((limit+1)/2, limit-len(right.tools)))
	right.visible = min(len(right.tools), limit-left.visible)
}

// declareToolbarDockTop declares the top strip in the window bar's page: one
// fixed cell per tool, and the overflow button when the row does not fit. The
// bar lays the strip out with its own row, so no Frame of its own is needed;
// paintToolbarDockTop paints the buttons into their cells once the page is laid
// out.
func (state *State) declareToolbarDockTop(probe bool, zone toolbarDockZone) {
	dock := &state.toolbarDock
	group := &dock.topRight
	marginLeft, marginRight := toolbarDockTopOuterMargin, float32(0)
	if zone == toolbarDockTopLeft {
		group = &dock.topLeft
		marginLeft, marginRight = 0, toolbarDockTopOuterMargin
	}
	tools := group.tools[:group.visible]
	overflow := zone == toolbarDockTop && dock.topOverflow
	group.slots = group.slots[:0]
	if zone == toolbarDockTopLeft && len(tools) == 0 {
		// Anchor an empty drop target before the tabs without taking their room.
		group.area = ui.Slot().Size(0, barButtonSize).Shrink(0)
		return
	}
	if probe {
		// The measuring pass only needs the same room; it paints nothing.
		area := ui.Row().Shrink(0).MinWidth(barButtonSize).Height(barButtonSize).MarginSides(0, marginRight, 0, marginLeft).Gap(2)
		area.Children(func() {
			for _, tool := range tools {
				slotWidth := barButtonSize
				if tool.id == hitToolbarLatency {
					slotWidth = state.toolbarTopLatencyWidth(ui.Canvas(), barButtonSize)
				}
				ui.Slot().Size(slotWidth, barButtonSize).Shrink(0)
			}
			if overflow {
				ui.Slot().Size(barButtonSize, barButtonSize).Shrink(0)
			}
		})
		return
	}
	width := float32(0)
	for i, tool := range tools {
		if i > 0 {
			width += 2
		}
		slotWidth := barButtonSize
		if tool.id == hitToolbarLatency {
			slotWidth = state.toolbarTopLatencyWidth(ui.Canvas(), barButtonSize)
		}
		width += slotWidth
	}
	if overflow {
		if len(tools) > 0 {
			width += 2
		}
		width += barButtonSize
	}
	if width <= 0 {
		width = barButtonSize
	}
	area := ui.Row().Shrink(0).Width(width).Height(barButtonSize).MarginSides(0, marginRight, 0, marginLeft).Gap(2)
	group.area = area
	area.Children(func() {
		for _, tool := range tools {
			var box ui.Box
			if tool.id == hitToolbarLatency {
				slotWidth := state.toolbarTopLatencyWidth(ui.Canvas(), barButtonSize)
				box = ui.Slot().Size(slotWidth, barButtonSize).Shrink(0)
			} else {
				// Titlebar window actions must leave typing focused on the terminal.
				entry, _ := toolbarDockIdentity(tool.id)
				options := tool.dockHitOptions()
				options.SkipFocus = entry.Group == toolbarWindow
				box = state.declareIconButtonWithOptions(tool.id, tool.icon, tool.hint, tool.disabled, tool.style, 16,
					options).Size(barButtonSize, barButtonSize).Shrink(0)
			}
			group.slots = append(group.slots, toolbarDockSlot{tool, box})
			if tool.id == hitAIToggle {
				state.chrome.bar.assistant = box
			}
			if tool.id == hitTransferCenter {
				state.chrome.bar.transfers = box
			}
		}
		if overflow {
			box := state.barButton(false, hitToolbarDockMore, iconEllipsis, state.messages.Toolbars.More)
			group.slots = append(group.slots, toolbarDockSlot{barTool{id: hitToolbarDockMore}, box})
		}
	})
}

func (state *State) toolbarTopLatencyWidth(canvas *gfx.Canvas, defaultWidth float32) float32 {
	session, ok := state.terminalSideRailSession()
	if !ok {
		return defaultWidth
	}
	text, _, ok := state.latencyInfo(session)
	if !ok {
		return defaultWidth
	}
	label := strings.TrimPrefix(text, "RTT ")
	if canvas == nil {
		return defaultWidth
	}
	textWidth := canvas.TextWidthWeight(label, 10, gfx.WeightMedium)
	return max(defaultWidth, textWidth+14)
}

func (state *State) paintToolbarDockTop(canvas *gfx.Canvas, group *toolbarDockTopGroup, zone toolbarDockZone) {
	dock := &state.toolbarDock
	bounds := group.area.Rect()
	bounds.Y, bounds.Height = 0, windowBarHeight
	bounds.Width = max(bounds.Width, barButtonSize)
	dock.zones[toolbarDockZoneIndex(zone)] = bounds
	for _, slot := range group.slots {
		if slot.tool.id == hitToolbarDockMore {
			if canvas.Clicked(hitToolbarDockMore) {
				state.clickToolbarDockMenu(hitToolbarDockMore)
			}
			if event, ok := canvas.PointerOn(hitToolbarDockMore); ok && event.Kind == gfx.PointerDown && event.Button == gfx.PointerButtonPrimary {
				dock.menu, dock.overflow, dock.menuAt = true, true, gfx.Point{X: event.X, Y: windowBarHeight}
				canvas.Consume()
			}
			continue
		}
		tool, bounds := slot.tool, slot.box.Rect()
		if tool.id == hitToolbarLatency {
			session, ok := state.terminalSideRailSession()
			if !ok || !state.paintToolbarLatency(canvas, bounds, session) {
				continue
			}
		}
		if tool.disabled {
			canvas.Block(bounds)
		}
		state.registerToolbarDockTool(canvas, tool, zone, bounds)
	}
}

// toolbarLayout measures the current docks, optionally with one pane showing
// its destination desktop. The connection page may still have a terminal
// for its log. The picture replaces that terminal, not those in other panes.
type toolbarLayout struct {
	*State
	background layoutcore.WorkspaceID
	desktop    *Session
	chromeless bool
}

func (layout toolbarLayout) workspace() layoutcore.WorkspaceID {
	if layout.background != 0 {
		return layout.background
	}
	return layout.deck.ActiveWorkspace()
}

func (layout toolbarLayout) terminalToolbarSession() (*Session, bool) {
	if layout.background != 0 {
		return layout.toolbarSessionFor(layout.workspaceActiveSessionID(layout.background))
	}
	return layout.toolbarSessionFor(layout.activeSessionID)
}

func (layout toolbarLayout) notesVisible() bool {
	if layout.background != 0 {
		return layout.notesPanelOpenFor(layout.background) && !layout.sidePanelDetached(sidePanelNotes)
	}
	return layout.noteSidebarVisible()
}

func (layout toolbarLayout) desktopHasNotesToggle() bool {
	hasBar := layout.desktopInfoBarSession() != nil
	if layout.background != 0 {
		session := layout.workspaceContextSession(layout.background)
		hasBar = session != nil && session.desk != nil && !session.desk.chromeless && !session.desk.fullscreen
	} else if layout.desktop != nil && layout.activeSessionID == layout.desktop.ID {
		hasBar = !layout.chromeless
	}
	if !hasBar {
		return false
	}
	rail, _ := layout.railSession()
	return rail == nil
}

// Reserve each physical side independently. Background terminals keep their
// eventual tool widths; ordinary pages only reserve globally available actions.
func (state *State) toolbarDockSideReserveFor(left, includeTerminal bool) float32 {
	return toolbarLayout{State: state}.sideReserve(left, includeTerminal)
}

func (layout toolbarLayout) sideReserve(left, includeTerminal bool) float32 {
	state := layout.State
	if includeTerminal && layout.background == 0 && state.borderlessActive() {
		return 0
	}
	terminal, _ := layout.terminalToolbarSession()
	if (terminal == nil || terminal == layout.desktop) && layout.notesVisible() && !layout.desktopHasNotesToggle() && (state.terminalToolbarPosition == terminalToolbarLeft) == left {
		return state.terminalToolbarMetrics().railExtent
	}
	if includeTerminal && layout.toolbarRailReservedOnSide(left) {
		return state.terminalToolbarMetrics().railExtent
	}
	if state.toolbars.dock == nil {
		return 0
	}
	for _, entry := range state.toolbars.dock {
		if !toolbarDockVertical(entry.Zone) || toolbarDockLeft(entry.Zone) != left {
			continue
		}
		// Terminal entries were resolved against the active session above.
		if entry.Group == toolbarTerminal {
			continue
		}
		spec, ok := toolbarSpecFor(entry.Group, entry.Key)
		if ok && state.toolbarVisible(entry.Group, spec.id) && windowDockToolAvailable(spec.id, includeTerminal) {
			return state.terminalToolbarMetrics().railExtent
		}
	}
	return 0
}

// toolbarRailReservedOnSide reports whether the shared terminal rail owns room
// on one side of the active workspace. The room belongs to the workspace, not to
// the pane that happens to have the keyboard: a restored pane beside a live one
// must not take the rail's width away, and resize both PTYs, when focus moves.
// The active terminal answers first; otherwise any live terminal of the
// workspace stands for it.
func (layout toolbarLayout) toolbarRailReservedOnSide(left bool) bool {
	state := layout.State
	active, activeLive := layout.terminalToolbarSession()
	if activeLive && active != layout.desktop && layout.terminalToolbarShowsOnSide(active, left) {
		return true
	}
	workspaceID := layout.workspace()
	if workspaceID == 0 {
		return false
	}
	for index := range state.sessions {
		session := &state.sessions[index]
		if session == layout.desktop || session == active || session.term == nil || session.restored || session.desk != nil {
			continue
		}
		workspace, _, ok := state.deck.PaneForSession(layoutcore.SessionID(session.ID))
		if ok && workspace == workspaceID && layout.terminalToolbarShowsOnSide(session, left) {
			return true
		}
	}
	return false
}

// toolbarRailSession reports the terminal whose tools the shared rail shows and
// whether that terminal is the pane with the keyboard. While the workspace has a
// terminal, the rail keeps its tools even when focus rests on a pane without one
// of its own or the shell is still coming up: they are drawn disabled rather
// than vanishing with the rail's room. Another section owns its chrome and gets
// no rail.
func (state *State) toolbarRailSession() (session *Session, active bool) {
	return toolbarLayout{State: state}.railSession()
}

func (layout toolbarLayout) railSession() (session *Session, active bool) {
	state := layout.State
	if layout.background == 0 && state.activeSection != sectionTerminal {
		return nil, false
	}
	if own, ok := layout.terminalToolbarSession(); ok && own != layout.desktop {
		// The connection page owns the pane while the shell comes up, but the
		// terminal object already exists: keep the rail's tools in place,
		// disabled, instead of leaving the room they reserved blank.
		return own, !state.showsProgress(own)
	}
	return layout.firstLiveWorkspaceSession(), false
}

// firstLiveWorkspaceSession finds a pane of the active workspace that has a
// terminal, even though another pane holds the keyboard.
func (layout toolbarLayout) firstLiveWorkspaceSession() *Session {
	state := layout.State
	workspaceID := layout.workspace()
	if workspaceID == 0 {
		return nil
	}
	for index := range state.sessions {
		session := &state.sessions[index]
		if session == layout.desktop || session.term == nil || session.restored || session.desk != nil {
			continue
		}
		workspace, _, ok := state.deck.PaneForSession(layoutcore.SessionID(session.ID))
		if ok && workspace == workspaceID {
			return session
		}
	}
	return nil
}

// terminalToolbarShowsOnSide reports whether this physical side has actual
// content: a tool the bar paints there, or a latency badge backed by an RTT
// sample. It runs on the steady-state paint path, so it scans preferences
// directly; a tool this does not know yet counts as offered rather than
// vanishing from the rail (see terminalToolbarOffers).
func (layout toolbarLayout) terminalToolbarShowsOnSide(session *Session, left bool) bool {
	state := layout.State
	if session == nil || state.terminalOnly || state.borderlessActive() {
		return false
	}
	managed := state.workspaceManaged(layout.workspace())
	capacity := workspacePaneToolsCapacity(state.viewport.Width)
	compactCount := 0
	compactMenu := false
	entries := state.toolbars.entries(toolbarTerminal)
	for _, preference := range entries {
		spec, ok := toolbarSpecFor(toolbarTerminal, preference.Key)
		if !ok {
			continue
		}
		visible := preference.Enabled
		if spec.id == hitToolbarLatency {
			visible = state.terminalShowLatency
		}
		if !visible || !layout.terminalToolbarOffers(session, spec.id) {
			continue
		}
		// Every enabled entry is painted where its placement puts it, as on a
		// standalone terminal (#2921): compaction only decides whether the
		// pane-tools menu exists. The latency readout is a status, not an action:
		// it never fills the menu.
		if managed && spec.id != hitToolbarLatency {
			if terminalToolbarCompactVisible(spec.id) && compactCount < capacity {
				compactCount++
			} else {
				compactMenu = true
			}
		}
		zone := state.toolbarDockZoneFor(toolbarTerminal, preference.Key)
		if toolbarDockVertical(zone) && toolbarDockLeft(zone) == left {
			return true
		}
	}
	if managed && compactMenu {
		if zone := state.defaultToolbarDockZone(toolbarTerminal); toolbarDockLeft(zone) == left {
			return true
		}
	}
	if session.showLog && !session.term.live {
		if zone := state.defaultToolbarDockZone(toolbarTerminal); toolbarDockLeft(zone) == left {
			return true
		}
	}
	// A running proxy keeps its button on the default rail even while the
	// tool's preference is off: toolbarDockTools adds it after the catalog.
	if !state.toolbarVisible(toolbarTerminal, hitLocalProxyOpen) {
		if zone := state.defaultToolbarDockZone(toolbarTerminal); toolbarDockLeft(zone) == left {
			switch state.localProxySnapshot(session).Phase {
			case localProxyConnecting, localProxyConnected, localProxyFailed:
				return true
			}
		}
	}
	// The single-pane broadcast pause is synthesized after the catalog too: it
	// is the only pause control when no pane bar exists, so its rail must stay
	// reserved while the connection participates in a broadcast.
	if !state.paneInSplit(session.ID) && state.broadcastParticipates(session.ID) {
		if zone := state.defaultToolbarDockZone(toolbarTerminal); toolbarDockLeft(zone) == left {
			return true
		}
	}
	return false
}

// terminalToolbarOffers mirrors the context filters in activeTerminalTools.
// Disabled actions still count because their icon remains visible. A tool the
// switch does not name is offered: a catalog entry added later must not
// disappear from the rail just because this list was not updated.
func (state *State) terminalToolbarOffers(session *Session, id gfx.ID) bool {
	return toolbarLayout{State: state}.terminalToolbarOffers(session, id)
}

func (layout toolbarLayout) terminalToolbarOffers(session *Session, id gfx.ID) bool {
	state := layout.State
	switch id {
	case hitSFTPDetach:
		return session.hasServer()
	case hitHistoryOpen:
		return state.historyPanelAllowed(layout.workspace())
	case hitComposeToggle:
		return session.term != nil && !session.host.isDesktop() && !session.dialedProtocol.isDesktop()
	case hitADBMirror:
		return session.host.Protocol == protocolADB
	case hitConnExport:
		return !session.isADBLogcatHost()
	case hitSFTPOpen, hitTerminalRecordingExport, hitTerminalRecord,
		hitTerminalSaveOutput, hitTerminalEncoding, hitContainerToolsOpen, hitProcessToolsOpen, hitPaneSplitVertical, hitPaneSplitHorizontal,
		hitTerminalSnippets:
		return true
	case hitLocalProxyOpen:
		return state.localProxyActionVisible(session)
	case hitForwardMenu:
		return state.sessionForwardable(session)
	case hitRemoteStats:
		_, _, offered := state.remoteStatsToggle(session)
		return offered
	case hitServerLogs:
		return session.remoteLogHost()
	case hitMuxToggle:
		return muxHost(session)
	case hitToolbarLatency:
		return state.latencyAvailable(session)
	case hitPaneClose:
		return state.paneInSplit(session.ID)
	case hitBroadcast:
		return state.paneInSplit(session.ID)
	default:
		return true
	}
}

// These are the actions compactWorkspacePaneTools keeps beside the pane title
// when space permits. Everything else is represented by the synthesized menu.
func terminalToolbarCompactVisible(id gfx.ID) bool {
	return id == hitSFTPOpen || id == hitRemoteStats || id == hitPaneClose
}

func (state *State) toolbarDockSideBoundsFor(size gfx.Size, left bool) gfx.Rect {
	bounds := state.fullWorkspacePixelBounds(size)
	right := bounds.X + bounds.Width
	if !state.terminalPage() && !state.hasHostedTab() {
		bounds.X = 0
		if state.tabOrientation == tabsVertical {
			bounds.X = state.navigationRailWidth()
		}
	}
	bounds.Height = max(bounds.Height-state.toolbarDockBottomReserve(state.terminalPage()), 0)
	extent := state.terminalToolbarMetrics().railExtent
	bounds.Width = extent
	if !left {
		bounds.X = max(right-extent, 0)
	}
	return bounds
}

func (state *State) toolbarDockSideBounds(size gfx.Size) gfx.Rect {
	return state.toolbarDockSideBoundsFor(size, state.terminalToolbarPosition == terminalToolbarLeft)
}

// Terminal geometry also reserves the bottom while a section covers it, just
// as it does for the existing side rail. Switching pages must not resize a PTY.
func (state *State) toolbarDockBottomReserve(includeTerminal bool) float32 {
	return toolbarLayout{State: state}.bottomReserve(includeTerminal)
}

func (layout toolbarLayout) bottomReserve(includeTerminal bool) float32 {
	state := layout.State
	if includeTerminal && layout.background == 0 && state.borderlessActive() {
		return 0
	}
	session, active := layout.railSession()
	notesFallback := session == nil && layout.notesVisible() && !layout.desktopHasNotesToggle()
	for _, entry := range state.toolbars.dock {
		if !toolbarDockAtBottom(entry.Zone) {
			continue
		}
		spec, ok := toolbarSpecFor(entry.Group, entry.Key)
		if !ok || !state.toolbarVisible(entry.Group, spec.id) {
			continue
		}
		if entry.Group == toolbarWindow && !windowDockToolAvailable(spec.id, includeTerminal) {
			continue
		}
		if entry.Group == toolbarTerminal && (!includeTerminal || session == nil) && !(notesFallback && spec.id == hitNotesPanel) {
			continue
		}
		// A latency entry reserves its strip only while a reading exists.
		if spec.id == hitToolbarLatency && (!active || !state.terminalToolbarOffers(session, spec.id)) {
			continue
		}
		return state.terminalToolbarMetrics().railExtent
	}
	return 0
}

func (state *State) toolbarDockBottomBounds(size gfx.Size, emptyTarget bool) gfx.Rect {
	bounds := state.fullWorkspacePixelBounds(size)
	extent := state.toolbarDockBottomReserve(state.terminalPage())
	if emptyTarget {
		extent = state.terminalToolbarMetrics().railExtent
	}
	bounds.Y = max(size.Height-extent, windowBarHeight)
	bounds.Height = min(extent, max(size.Height-windowBarHeight, 0))
	return bounds
}

// declareToolbarDockBottom declares the bottom strip in the workbench page as
// the two viewports the left and right groups scroll in. Their widths were
// measured here, before the page is laid out, since they decide the split.
func (state *State) declareToolbarDockBottom() {
	dock := &state.toolbarDock
	left := state.toolbarDockTools(toolbarDockBottom, &dock.bottomLeftBuffer)
	right := state.toolbarDockTools(toolbarDockBottomRight, &dock.bottomRightBuffer)
	dock.bottomLeftCount, dock.bottomRightCount = len(left), len(right)
	if len(left)+len(right) == 0 {
		dock.bottomLeft, dock.bottomRight = ui.Box{}, ui.Box{}
		return
	}
	bounds := state.toolbarDockBottomBounds(state.viewport, false)
	dock.bottomBounds = bounds
	viewport := bounds.Inset(gfx.All(4))
	leftExtent, rightExtent := state.toolbarDockHorizontalExtent(left), state.toolbarDockHorizontalExtent(right)
	gap := float32(0)
	if len(left) > 0 && len(right) > 0 {
		gap = min(12, viewport.Width)
	}
	available := max(viewport.Width-gap, 0)
	// Let a small group keep its space; share the rest when both overflow.
	leftWidth := min(leftExtent, max(available/2, available-rightExtent))
	rightWidth := min(rightExtent, max(available-leftWidth, 0))
	dock.bottomLeftWidth, dock.bottomRightWidth = leftWidth, rightWidth
	ui.Part(toolbarDockBottomPart)
	ui.Row().Absolute().Left(bounds.X).Top(bounds.Y).Width(bounds.Width).Height(bounds.Height).Pad(4).Children(func() {
		dock.bottomLeft = ui.Slot().Width(dock.bottomLeftWidth).Shrink(0)
		ui.Spacer()
		dock.bottomRight = ui.Slot().Width(dock.bottomRightWidth).Shrink(0)
	})
}

func (state *State) paintToolbarDockBottom(canvas *gfx.Canvas) {
	dock := &state.toolbarDock
	// Paint the strip the page declared. A dialog, choice or menu closed while
	// the page was being declared can change which tools the session offers;
	// recomputing them here would address boxes the declaration never created.
	left := dock.bottomLeftBuffer[:dock.bottomLeftCount]
	right := dock.bottomRightBuffer[:dock.bottomRightCount]
	if len(left)+len(right) == 0 {
		return
	}
	// A page that left the strip out this frame, as a fullscreen desktop does,
	// holds boxes from an older frame: the next paint lays them out again.
	if !dock.bottomLeft.Valid() || !dock.bottomRight.Valid() {
		return
	}
	bounds := dock.bottomBounds
	dock.zones[3], dock.zones[6] = toolbarDockBottomZones(bounds)
	canvas.Fill(bounds, state.windowFrameColor())
	canvas.Fill(gfx.Rect{X: bounds.X, Y: bounds.Y, Width: bounds.Width, Height: 1}, state.pal.line)
	state.paintToolbarDockBottomGroup(canvas, left, toolbarDockBottom, dock.bottomLeft.Rect())
	state.paintToolbarDockBottomGroup(canvas, right, toolbarDockBottomRight, dock.bottomRight.Rect())
}

func (state *State) toolbarDockHorizontalExtent(tools []barTool) float32 {
	if len(tools) == 0 {
		return 0
	}
	metrics := state.terminalToolbarMetrics()
	return float32(len(tools))*(metrics.toolSize+metrics.gap) - metrics.gap
}

func toolbarDockBottomZones(bounds gfx.Rect) (gfx.Rect, gfx.Rect) {
	left := bounds
	left.Width = bounds.Width / 2
	right := bounds
	right.X += left.Width
	right.Width -= left.Width
	return left, right
}

func (state *State) paintToolbarDockBottomGroup(canvas *gfx.Canvas, tools []barTool, zone toolbarDockZone, viewport gfx.Rect) {
	dock := &state.toolbarDock
	metrics := state.terminalToolbarMetrics()
	index := 0
	if zone == toolbarDockBottomRight {
		index = 1
	}
	dock.bottomViewports[index] = viewport
	dock.bottomMax[index] = max(state.toolbarDockHorizontalExtent(tools)-viewport.Width, 0)
	scroll := &dock.bottomScroll[index]
	*scroll = min(max(*scroll, 0), dock.bottomMax[index])
	for i, tool := range tools {
		if canvas.FocusVisible() == tool.id {
			start := float32(i) * (metrics.toolSize + metrics.gap)
			*scroll = min(max(*scroll, start+metrics.toolSize-viewport.Width), start)
			*scroll = min(max(*scroll, 0), dock.bottomMax[index])
		}
	}
	canvas.Clip(viewport)
	for i, tool := range tools {
		rect := gfx.Rect{X: viewport.X + float32(i)*(metrics.toolSize+metrics.gap) - *scroll, Y: viewport.Y, Width: metrics.toolSize, Height: metrics.toolSize}
		clipped := intersectRect(rect, viewport)
		if clipped.Width <= 0 || clipped.Height <= 0 {
			continue
		}
		if tool.id == hitToolbarLatency {
			session, ok := state.terminalSideRailSession()
			if !ok || !state.paintToolbarLatency(canvas, rect, session) {
				continue
			}
		} else {
			state.paintIconButtonWithOptions(canvas, tool.id, tool.icon, rect, tool.hint, tool.disabled, tool.style, state.windowFrameColor(), metrics.iconSize, tool.dockHitOptions())
		}
		state.registerToolbarDockTool(canvas, tool, zone, clipped)
	}
	canvas.Unclip()
}

func (state *State) toolbarDockSideReserve() float32 {
	return state.toolbarDockSideReserveFor(true, false) + state.toolbarDockSideReserveFor(false, false)
}

// declareToolbarDockSides declares each physical side rail in the workbench
// page. Each rail's upper and lower groups scroll in viewports of their own;
// their heights were measured here, since they decide the split.
func (state *State) declareToolbarDockSides() {
	sessionPage := state.terminalPage()
	for _, left := range []bool{false, true} {
		state.declareToolbarDockSide(left, sessionPage)
	}
}

// declareToolbarDockSide declares one side rail: its upper and lower groups
// scroll in viewports of their own. A side the shell holds no room for declares
// nothing and leaves no boxes behind.
func (state *State) declareToolbarDockSide(left, sessionPage bool) {
	dock := &state.toolbarDock
	side := toolbarDockSideAt(left)
	scratch := &dock.sideScratch[side]
	if state.toolbarDockSideReserveFor(left, sessionPage) == 0 {
		scratch.top, scratch.bottom = ui.Box{}, ui.Box{}
		return
	}
	topZone, bottomZone := toolbarDockSideTop, toolbarDockSideBottom
	if left {
		topZone, bottomZone = toolbarDockLeftTop, toolbarDockLeftBottom
	}
	bounds := state.toolbarDockSideBoundsFor(state.viewport, left)
	top := state.toolbarDockTools(topZone, &dock.sideTopBuffer)
	bottom := state.toolbarDockTools(bottomZone, &dock.sideBottomBuffer)
	viewport := bounds.Inset(gfx.All(4))
	bottomHeight := min(state.terminalRailContentExtent(bottom), viewport.Height/2)
	if len(top) == 0 {
		bottomHeight = min(state.terminalRailContentExtent(bottom), viewport.Height)
	}
	if len(bottom) == 0 {
		bottomHeight = 0
	}
	scratch.topHeight, scratch.bottomHeight = max(viewport.Height-bottomHeight, 0), bottomHeight
	ui.Part(toolbarDockSideParts[side])
	ui.Column().Absolute().Left(bounds.X).Top(bounds.Y).Width(bounds.Width).Height(bounds.Height).Pad(4).Children(func() {
		scratch.top = ui.Slot().Height(scratch.topHeight).Shrink(0)
		scratch.bottom = ui.Slot().Height(scratch.bottomHeight).Shrink(0)
	})
}

func (state *State) paintToolbarDockSide(canvas *gfx.Canvas, size gfx.Size) {
	session, _ := state.toolbarRailSession()
	terminalVisible := session != nil
	sessionPage := state.terminalPage()
	for _, left := range []bool{false, true} {
		primary := (state.terminalToolbarPosition == terminalToolbarLeft) == left
		if state.toolbarDockSideReserveFor(left, sessionPage) == 0 {
			if terminalVisible && primary && session != nil {
				state.clearTerminalRail(session)
			}
			continue
		}
		bounds := state.toolbarDockSideBoundsFor(size, left)
		topZone, bottomZone := toolbarDockSideTop, toolbarDockSideBottom
		if left {
			topZone, bottomZone = toolbarDockLeftTop, toolbarDockLeftBottom
		}
		side := toolbarDockSideAt(left)
		dock := &state.toolbarDock
		top := state.toolbarDockTools(topZone, &dock.sideTopBuffer)
		bottom := state.toolbarDockTools(bottomZone, &dock.sideBottomBuffer)
		dock.zones[toolbarDockZoneIndex(topZone)] = gfx.Rect{X: bounds.X, Y: bounds.Y, Width: bounds.Width, Height: bounds.Height / 2}
		dock.zones[toolbarDockZoneIndex(bottomZone)] = gfx.Rect{X: bounds.X, Y: bounds.Y + bounds.Height/2, Width: bounds.Width, Height: bounds.Height / 2}
		// The rail is part of the window frame, like the bar above it and the
		// strip below, so it takes the frame's surface rather than a color of its
		// own: on a full-page pane that is the workspace it borders. No divider is
		// drawn beside it: the frame and the pane are one surface, and the tools
		// read as a column of that surface. A docked panel that takes the same
		// workspace draws its own line against the rail instead.
		background := state.windowFrameColor()
		if terminalVisible && primary {
			tools := append(top, bottom...)
			state.setTerminalRailTools(session, tools)
			if len(bottom) == 0 {
				state.paintTerminalSideRail(canvas, bounds, session, top, background)
				continue
			}
		}
		canvas.Fill(bounds, background)
		if terminalVisible && primary {
			session.term.railBounds = bounds
		}
		scratch := &dock.sideScratch[side]
		// An input event can switch sections after the page declared its rail.
		// The repaint will lay out the rail for the new section.
		if !scratch.top.Valid() || !scratch.bottom.Valid() {
			continue
		}
		var owner *Session
		if terminalVisible && primary {
			owner = session
		}
		state.paintToolbarDockSideGroup(canvas, top, topZone, scratch.top.Rect(), background, owner)
		state.paintToolbarDockSideGroup(canvas, bottom, bottomZone, scratch.bottom.Rect(), background, owner)
	}
}

func toolbarDockSideIndex(zone toolbarDockZone) int {
	switch zone {
	case toolbarDockSideTop:
		return 0
	case toolbarDockSideBottom:
		return 1
	case toolbarDockLeftTop:
		return 2
	default:
		return 3
	}
}

func (state *State) paintToolbarDockSideGroup(canvas *gfx.Canvas, tools []barTool, zone toolbarDockZone, viewport gfx.Rect, background gfx.Color, session *Session) {
	dock := &state.toolbarDock
	metrics := state.terminalToolbarMetrics()
	index := toolbarDockSideIndex(zone)
	dock.sideViewports[index] = viewport
	maximum := max(state.terminalRailContentExtent(tools)-viewport.Height, 0)
	scroll := &dock.sideScroll[index]
	if index%2 == 0 && session != nil {
		scroll = &session.term.railScroll
		session.term.railViewport, session.term.railContentExtent = viewport, state.terminalRailContentExtent(tools)
	}
	dock.sideMax[index] = maximum
	*scroll = min(max(*scroll, 0), maximum)
	for i, tool := range tools {
		if canvas.FocusVisible() == tool.id {
			start := state.terminalRailItemStart(tools, i)
			*scroll = min(max(*scroll, start+metrics.toolSize-viewport.Height), start)
			*scroll = min(max(*scroll, 0), maximum)
		}
	}
	canvas.Clip(viewport)
	for i, tool := range tools {
		tool.rect = gfx.Rect{X: viewport.X, Y: viewport.Y + state.terminalRailItemStart(tools, i) - *scroll, Width: viewport.Width, Height: metrics.toolSize}
		clipped := intersectRect(tool.rect, viewport)
		if clipped.Width <= 0 || clipped.Height <= 0 {
			continue
		}
		if tool.id == hitToolbarLatency {
			terminal, ok := state.terminalSideRailSession()
			if !ok || !state.paintToolbarLatency(canvas, tool.rect, terminal) {
				continue
			}
		} else {
			state.paintIconButtonWithOptions(canvas, tool.id, tool.icon, tool.rect, tool.hint, tool.disabled, tool.style, background, metrics.iconSize, tool.dockHitOptions())
		}
		state.registerToolbarDockTool(canvas, tool, zone, clipped)
		if tool.id == hitWorkspacePaneTools {
			state.workspacePaneTools.anchor = tool.rect
		}
	}
	canvas.Unclip()
}

func (state *State) toolbarDockDropZones() [len(toolbarDockZones)]gfx.Rect {
	zones := state.toolbarDock.zones
	if zones[3].Height == 0 {
		zones[3], zones[6] = toolbarDockBottomZones(state.toolbarDockBottomBounds(state.viewport, true))
	}
	for _, left := range []bool{false, true} {
		index := 1
		if left {
			index = 4
		}
		if zones[index].Width == 0 {
			bounds := state.toolbarDockSideBoundsFor(state.viewport, left)
			zones[index] = gfx.Rect{X: bounds.X, Y: bounds.Y, Width: bounds.Width, Height: bounds.Height / 2}
			zones[index+1] = gfx.Rect{X: bounds.X, Y: bounds.Y + bounds.Height/2, Width: bounds.Width, Height: bounds.Height / 2}
		}
		for i := index; i <= index+1; i++ {
			zones[i].Height = max(min(zones[i].Y+zones[i].Height, zones[3].Y)-zones[i].Y, 0)
		}
	}
	return zones
}

func (state *State) toolbarDockDropAt(at gfx.Point) toolbarDockDrop {
	dock := &state.toolbarDock
	zones := state.toolbarDockDropZones()
	hoverZone := -1
	for _, hit := range dock.hits[:dock.count] {
		if pointInRect(at.X, at.Y, hit.bounds) {
			hoverZone = toolbarDockZoneIndex(hit.zone)
			break
		}
	}
	for i, bounds := range zones {
		if hoverZone >= 0 && i != hoverZone {
			continue
		}
		if hoverZone == i {
			if toolbarDockVertical(toolbarDockZones[i]) {
				bounds = state.toolbarDockSideBoundsFor(state.viewport, toolbarDockLeft(toolbarDockZones[i]))
			} else if toolbarDockAtBottom(toolbarDockZones[i]) {
				bounds = state.toolbarDockBottomBounds(state.viewport, true)
			}
		}
		if !pointInRect(at.X, at.Y, bounds) {
			continue
		}
		zone := toolbarDockZones[i]
		drop := toolbarDockDrop{valid: true, zone: zone}
		position := bounds.Y + 8
		if !toolbarDockVertical(zone) {
			position = bounds.X + 2
			if zone == toolbarDockBottomRight {
				position = bounds.X + bounds.Width - 6
			}
		}
		for _, hit := range dock.hits[:dock.count] {
			if hit.zone != zone || hit.tool.id == dock.drag.tool.id {
				continue
			}
			start, extent, coordinate := hit.bounds.Y, hit.bounds.Height, at.Y
			if !toolbarDockVertical(zone) {
				start, extent, coordinate = hit.bounds.X, hit.bounds.Width, at.X
			}
			if coordinate < start+extent/2 {
				drop.before, position = hit.tool.id, start-2
				break
			}
			position = start + extent + 2
		}
		if !toolbarDockVertical(zone) {
			drop.marker = gfx.Rect{X: position, Y: bounds.Y + 5, Width: 2, Height: bounds.Height - 10}
		} else {
			drop.marker = gfx.Rect{X: bounds.X + 5, Y: min(position, bounds.Y+bounds.Height-2), Width: bounds.Width - 10, Height: 2}
		}
		return drop
	}
	return toolbarDockDrop{}
}

func (state *State) toolbarDockPointer(event gfx.PointerEvent) gfx.EventResult {
	dock := &state.toolbarDock
	if dock.menu {
		return gfx.EventResult{}
	}
	if state.modal != modalNone {
		dock.drag = toolbarDockDrag{}
		return gfx.EventResult{}
	}
	if result := state.sftpToolbarPointer(event); result.Handled {
		return result
	}
	drag := &dock.drag
	switch event.Kind {
	case gfx.PointerDown:
		*drag = toolbarDockDrag{}
		for _, hit := range dock.hits[:dock.count] {
			matches := event.Target == hit.tool.id
			// A disabled tool is skipped by the hit-tester, so its presses fall
			// through with no target of their own; a press that does carry one —
			// an open menu's dismiss layer, one of its rows — belongs to that
			// control even when the disabled tool's bounds lie under it.
			if !matches && hit.tool.disabled && event.Target.IsZero() && pointInRect(event.X, event.Y, hit.bounds) {
				matches = true
			}
			if !matches {
				continue
			}
			if event.Button == gfx.PointerButtonSecondary {
				// The native caption buttons take presses even through a painted menu.
				dock.menu, dock.overflow, dock.menuTool, dock.menuAt = true, false, hit.tool.id, gfx.Point{X: event.X, Y: max(event.Y, windowBarHeight)}
				return gfx.EventResult{Handled: true, Repaint: true}
			}
			if event.Button == gfx.PointerButtonPrimary {
				*drag = toolbarDockDrag{pressed: true, tool: hit.tool, start: gfx.Point{X: event.X, Y: event.Y}}
				if hit.tool.disabled {
					return gfx.EventResult{Handled: true}
				}
			}
			break
		}
	case gfx.PointerMove:
		if !drag.pressed {
			return gfx.EventResult{}
		}
		if drag.cancelled {
			return gfx.EventResult{Handled: true}
		}
		drag.at = gfx.Point{X: event.X, Y: event.Y}
		dx, dy := event.X-drag.start.X, event.Y-drag.start.Y
		if !drag.active && dx*dx+dy*dy < tabDragThreshold*tabDragThreshold {
			return gfx.EventResult{}
		}
		drag.active = true
		drag.drop = state.toolbarDockDropAt(drag.at)
		return gfx.EventResult{Handled: true, Repaint: true}
	case gfx.PointerExit:
		if drag.pressed {
			drag.cancelled = true
			drag.active = false
			return gfx.EventResult{Handled: true, Repaint: true}
		}
	case gfx.PointerUp:
		finished := *drag
		*drag = toolbarDockDrag{}
		if finished.cancelled {
			return gfx.EventResult{Handled: true, Repaint: true}
		}
		if !finished.active {
			if finished.tool.disabled {
				return gfx.EventResult{Handled: true}
			}
			return gfx.EventResult{}
		}
		// Keep the source identity available while resolving the final insertion.
		dock.drag = finished
		drop := state.toolbarDockDropAt(gfx.Point{X: event.X, Y: event.Y})
		dock.drag = toolbarDockDrag{}
		if drop.valid {
			state.moveToolbarDockTool(finished.tool.id, drop.zone, drop.before, true)
		}
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	return gfx.EventResult{}
}

func (state *State) toolbarDockKey(event gfx.KeyEvent) gfx.EventResult {
	dock := &state.toolbarDock
	if event.Release {
		return gfx.EventResult{}
	}
	if event.Key != gfx.KeyEscape {
		if dock.menu || dock.drag.pressed || state.modal != modalNone || event.Modifiers != 0 {
			return gfx.EventResult{}
		}
		for _, hit := range dock.hits[:dock.count] {
			if hit.tool.id != event.Target {
				continue
			}
			var buffer [maxBarTools]barTool
			tools := state.toolbarDockTools(hit.zone, &buffer)
			if hit.zone == toolbarDockTop || hit.zone == toolbarDockTopLeft {
				tools = append(buffer[:0], dock.topLeft.tools[:dock.topLeft.visible]...)
				tools = append(tools, dock.topRight.tools[:dock.topRight.visible]...)
			}
			vertical := toolbarDockVertical(hit.zone)
			if vertical {
				topZone, bottomZone := toolbarDockSideTop, toolbarDockSideBottom
				if toolbarDockLeft(hit.zone) {
					topZone, bottomZone = toolbarDockLeftTop, toolbarDockLeftBottom
				}
				tools = state.toolbarDockTools(topZone, &buffer)
				var bottom [maxBarTools]barTool
				tools = append(tools, state.toolbarDockTools(bottomZone, &bottom)...)
			}
			if toolbarDockAtBottom(hit.zone) {
				tools = state.toolbarDockTools(toolbarDockBottom, &buffer)
				var right [maxBarTools]barTool
				tools = append(tools, state.toolbarDockTools(toolbarDockBottomRight, &right)...)
			}
			at := slices.IndexFunc(tools, func(tool barTool) bool { return tool.id == event.Target })
			delta := 0
			switch {
			case event.Key == gfx.KeyLeft && !vertical || event.Key == gfx.KeyUp && vertical:
				delta = -1
			case event.Key == gfx.KeyRight && !vertical || event.Key == gfx.KeyDown && vertical:
				delta = 1
			case event.Key == gfx.KeyHome:
				at, delta = -1, 1
			case event.Key == gfx.KeyEnd:
				at, delta = len(tools), -1
			default:
				return gfx.EventResult{}
			}
			for next := at + delta; next >= 0 && next < len(tools); next += delta {
				// The latency readout is a status, not a keyboard stop.
				if !tools[next].disabled && tools[next].id != hitToolbarLatency {
					return gfx.EventResult{Handled: true, Repaint: true, Focus: tools[next].id, FocusVisible: true}
				}
			}
			return gfx.EventResult{Handled: true}
		}
		return gfx.EventResult{}
	}
	if dock.drag.pressed {
		dock.drag.active, dock.drag.cancelled = false, true
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if dock.menu {
		dock.menu = false
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	return gfx.EventResult{}
}

// declareToolbarDockDragOverlay declares the docked toolbar's drag feedback as
// hitless elements of a page overlay on ui.LayerDrag: over the page and its
// chrome, below every menu, dialog and popover. A dialog or menu opening over
// the drag cancels it (see State.reconcileDragHosts and the paint guard in
// Paint), so no ghost outlives the drag.
func (state *State) declareToolbarDockDragOverlay() {
	if !state.toolbarDock.drag.active {
		return
	}
	chrome := &state.chrome
	if chrome.toolbarDockDragDraw == nil {
		chrome.toolbarDockDragDraw = state.drawToolbarDockDrag
	}
	ui.Overlay(ui.OverlaySpec{Band: ui.LayerDrag, Bounds: state.windowRect()}).Children(func() {
		ui.Slot().Absolute().Inset(0).Draw(chrome.toolbarDockDragDraw)
	})
}

// drawToolbarDockDrag paints the candidate drop zones, the insertion marker and
// the dragged tool under the pointer.
func (state *State) drawToolbarDockDrag(d *ui.DrawContext) {
	drag := &state.toolbarDock.drag
	if !drag.active {
		return
	}
	canvas := d.Canvas
	for _, bounds := range state.toolbarDockDropZones() {
		canvas.Rounded(bounds.Inset(gfx.All(1)), cornerPx(4), withAlpha(state.pal.accent, 0.06))
	}
	if drag.drop.valid {
		bounds := state.toolbarDockDropZones()[toolbarDockZoneIndex(drag.drop.zone)]
		if bounds.Width == 0 {
			if toolbarDockAtBottom(drag.drop.zone) {
				bounds = state.toolbarDockBottomBounds(state.viewport, true)
			} else {
				bounds = state.toolbarDockSideBounds(state.viewport)
			}
		}
		canvas.Rounded(bounds.Inset(gfx.All(1)), cornerPx(4), withAlpha(state.pal.accent, 0.10))
		canvas.Rounded(drag.drop.marker, 1, state.pal.accent)
	}
	box := gfx.Rect{X: drag.at.X + 12, Y: drag.at.Y + 12, Width: 36, Height: 36}
	box.X = min(box.X, state.viewport.Width-box.Width-4)
	box.Y = min(box.Y, state.viewport.Height-box.Height-4)
	canvas.RoundedBorder(box, cornerPx(7), 1, state.pal.accent, state.pal.workspace)
	if drag.tool.id == hitToolbarLatency {
		if session, ok := state.terminalSideRailSession(); ok {
			if text, color, ok := state.latencyInfo(session); ok {
				state.paintRailLatencyVisual(canvas, text, color, box, true)
				return
			}
		}
	}
	canvas.DrawIcon(lucideIcons[drag.tool.icon], box.Inset(gfx.All(9)), state.pal.text)
}

func (state *State) toolbarDockScroll(event gfx.ScrollEvent) gfx.EventResult {
	if state.modal != modalNone {
		return gfx.EventResult{}
	}
	dock := &state.toolbarDock
	metrics := state.terminalToolbarMetrics()
	for i := range dock.bottomViewports {
		if !pointInRect(event.X, event.Y, dock.bottomViewports[i]) {
			continue
		}
		delta := event.DeltaX
		if event.Pages != 0 {
			delta = event.StepXIn(metrics.toolSize+metrics.gap, dock.bottomViewports[i].Width)
		}
		if delta == 0 {
			delta = event.StepYIn(metrics.toolSize+metrics.gap, dock.bottomViewports[i].Width)
		}
		before := dock.bottomScroll[i]
		dock.bottomScroll[i] = min(max(before+delta, 0), dock.bottomMax[i])
		return gfx.EventResult{Handled: true, Repaint: before != dock.bottomScroll[i]}
	}
	if pointInRect(event.X, event.Y, dock.zones[3]) || pointInRect(event.X, event.Y, dock.zones[6]) {
		return gfx.EventResult{Handled: true}
	}
	for i, viewport := range dock.sideViewports {
		bounds := viewport
		bounds.X -= 4
		bounds.Width += 8
		if !pointInRect(event.X, event.Y, bounds) {
			continue
		}
		scroll := &dock.sideScroll[i]
		if i%2 == 0 && (i >= 2) == (state.terminalToolbarPosition == terminalToolbarLeft) {
			if session, ok := state.terminalSideRailSession(); ok {
				scroll = &session.term.railScroll
			}
		}
		before := *scroll
		*scroll = min(max(before+event.StepYIn(metrics.toolSize+metrics.gap, viewport.Height), 0), dock.sideMax[i])
		return gfx.EventResult{Handled: true, Repaint: *scroll != before}
	}
	return gfx.EventResult{}
}
