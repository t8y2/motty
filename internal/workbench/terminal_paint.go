package workbench

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/sshconn"
	"motty/internal/term"
	layoutcore "motty/internal/workspace"
)

// spinnerStep is how long a spinner spoke stays lit.
const spinnerStep = 125 * time.Millisecond

// defaultSelectionTint is the selection fill for a scheme that carries no
// selection color of its own, as the tint and the strength it is laid over the
// background. A dark scheme tints its foreground at half strength, which stays
// legible; on a light scheme the same dark tint lands as a mid gray that
// swallows the ANSI colors drawn over it, so the selection takes the scheme's
// own blue at low strength instead. The theme editor derives its default from
// the same rule so an edited scheme previews and saves the same selection.
func defaultSelectionTint(dark bool, foreground gfx.Color, blue [3]uint8) (gfx.Color, float32) {
	if dark {
		return foreground, 0.50
	}
	return gfx.RGB(blue[0], blue[1], blue[2]), 0.25
}

// terminalSelectionColor is the fill behind selected cells. A scheme that
// defines its own selection color keeps it; otherwise the fill comes from
// defaultSelectionTint.
func terminalSelectionColor(pal *palette) gfx.Color {
	if pal.customSelection {
		return pal.selection
	}
	tint, alpha := defaultSelectionTint(pal.dark, pal.termFG, pal.ansi[4])
	return withAlpha(tint, alpha)
}

func paintBusySpinner(canvas *gfx.Canvas, theme gfx.Theme, bounds gfx.Rect) {
	var phase components.SpinnerPhase
	if !canvas.ReduceMotion() {
		phase = components.SpinnerPhase(canvas.Now() / spinnerStep)
		canvas.RequestFrameIn(spinnerStep)
	}
	components.PaintSpinner(canvas, theme, bounds, phase)
}

// barTool is one icon button on the right of an active pane's bar.
type barTool struct {
	id       gfx.ID
	icon     uint8
	hint     string
	disabled bool
	style    iconButtonStyle
	groupEnd bool // the group of pane controls ends here: a wider gap follows
	rect     gfx.Rect
}

// maxBarTools is how many tools the shared rail can hold: transfer, Files, save
// output, export log, export recording, record, the resource monitor, remote
// tools, close, the two splits and broadcast.
const maxBarTools = 32 // includes relocated window actions

const (
	terminalToolRailExtent = float32(40)
	barToolSize            = float32(24)
	barToolGap             = float32(4)
	terminalBarToolSize    = float32(32)
	terminalBarToolGap     = float32(4)
)

// paintTerminalPaneDetails paints what the pane declares but the page does not
// own as elements: the find bar, the spinner and status light of a split bar,
// the completion popover and the input notice. It runs after the page painted
// the pane, clipped to the pane as the old embedded view was.
//
// Active panes get a configurable tool rail with only connection latency and
// actions. Every split pane reserves the same bar height and identifies its own
// session there, so switching focus cannot move or resize a PTY. The find bar
// floats over the terminal's upper-right corner and takes no rows from it.
func (state *State) paintTerminalPaneDetails(canvas *gfx.Canvas, session *Session, bounds gfx.Rect) {
	if session.term == nil {
		return
	}
	state.settleShellResize(canvas, session)
	state.wantLatencyProbe(session, canvas)
	t := session.term
	canvas.Clip(bounds)
	defer canvas.Unclip()
	defer state.paintADBStartupNotice(canvas, session, bounds)
	switch {
	case t.paintFinding:
		state.paintTerminalFindBar(canvas, session)
	case t.paintInSplit:
		switch {
		case session.busy:
			paintBusySpinner(canvas, state.Theme(), t.paintSpinner.Rect())
		case !t.paintInactive:
			// Only the active pane declares the status-light slot. Calling Rect on
			// the empty box used by an inactive pane would dereference nil.
			spot := t.paintLight.Rect()
			kind, dot := state.sessionLight(session)
			paintLight(canvas, spot.X+spot.Width/2, spot.Y+spot.Height/2, kind, dot, t.paintBarBackground)
		}
	}
}

func (state *State) activeTerminalTools(session *Session, toolList *[maxBarTools]barTool) []barTool {
	if session == nil || session.term == nil {
		return nil
	}
	tools := toolList[:0]
	notesStyle := iconButtonQuiet
	if state.notesPanelOpen() {
		notesStyle = iconButtonActive
	}
	tools = append(tools, barTool{id: hitNotesPanel, icon: iconNotebook, hint: state.noteText("Notes", "笔记"), style: notesStyle})
	tools = append(tools, barTool{id: hitSwitchConnection, icon: iconSwitchConnection, hint: state.messages.SwitchConnection, style: iconButtonQuiet})
	if session.hasServer() {
		tools = append(tools, barTool{id: hitSFTPDetach, icon: iconSFTPTransfer, hint: state.messages.SFTPWindow.Open, disabled: !session.hasServer() || session.phase != sshconn.PhaseConnected || !state.sftpManagersAvailable(), style: iconButtonQuiet})
	}
	filesStyle := iconButtonQuiet
	if state.filesPanelShown() {
		filesStyle = iconButtonActive
	}
	filesHint := state.messages.TipFiles
	if session.isLocal() {
		filesHint = state.messages.TipFilesLocal
	}
	if session.host.Protocol == protocolADB {
		filesHint = state.messages.TipFilesDevice
	}
	tools = append(tools, barTool{id: hitSFTPOpen, icon: iconFolderOpen, hint: filesHint, disabled: !session.canBrowseFiles(), style: filesStyle})
	if session.host.Protocol == protocolADB {
		tools = append(tools, barTool{id: hitADBMirror, icon: iconDesktop, hint: state.messages.Tools.ADBMirror})
	}
	if state.localProxyActionVisible(session) {
		tool := barTool{id: hitLocalProxyOpen, icon: iconLocalProxy, hint: state.messages.LocalProxy.Title}
		if snapshot := state.localProxySnapshot(session); snapshot.Phase != localProxyDisconnected {
			tool.style = iconButtonActive
			if snapshot.Phase == localProxyConnected && snapshot.RemotePort != 0 {
				tool.hint = fmt.Sprintf(state.messages.LocalProxy.ConnectedFmt, snapshot.RemotePort)
			}
		}
		tools = append(tools, tool)
	}
	tools = append(tools, barTool{id: hitConnExport, icon: iconFileDown, hint: state.messages.ConnExportLog, style: iconButtonQuiet})
	tools = append(tools, barTool{id: hitTerminalRecordingExport, icon: iconFilm, hint: state.messages.RecordingExport, disabled: len(session.term.recording.events) == 0, style: iconButtonQuiet})
	recordIcon, recordHint, recordStyle := uint8(iconRecord), state.messages.TipRecordStart, iconButtonQuiet
	if session.term.recording.active {
		recordIcon, recordHint, recordStyle = iconRecordStop, state.messages.TipRecordStop, iconButtonDanger
	}
	tools = append(tools, barTool{id: hitTerminalRecord, icon: recordIcon, hint: recordHint, disabled: session.term.shell == nil, style: recordStyle})
	tools = append(tools, barTool{id: hitTerminalSaveOutput, icon: iconSave, hint: state.messages.Tools.MenuSaveOutput, style: iconButtonQuiet})
	tools = append(tools, barTool{
		id:       hitTerminalEncoding,
		icon:     iconTerminalEncoding,
		hint:     state.encodingToolHint(session),
		disabled: !state.sessionSupportsEncoding(session),
		style:    iconButtonQuiet,
	})
	if hint, style, offered := state.remoteStatsToggle(session); offered {
		tools = append(tools, barTool{id: hitRemoteStats, icon: iconGauge, hint: hint, style: style})
	}
	containerStyle := iconButtonQuiet
	if state.dockedRemoteToolForSession(session, remoteModeContainers) != nil {
		containerStyle = iconButtonActive
	}
	processStyle := iconButtonQuiet
	if state.dockedRemoteToolForSession(session, remoteModeProcesses) != nil {
		processStyle = iconButtonActive
	}
	tools = append(tools,
		barTool{id: hitContainerToolsOpen, icon: iconDocker, hint: state.messages.Tools.RemoteContainersMenu, disabled: !state.remoteToolsOffered(session), style: containerStyle},
		barTool{id: hitProcessToolsOpen, icon: iconProcess, hint: state.messages.Tools.RemoteProcessesMenu, disabled: !state.remoteToolsOffered(session), style: processStyle},
	)
	if tool, ok := state.serverLogsRailTool(session, true); ok {
		tools = append(tools, tool)
	}
	if tool, ok := state.muxRailTool(session); ok {
		tools = append(tools, tool)
	}
	historyStyle := iconButtonQuiet
	if state.historyPanelVisible() {
		historyStyle = iconButtonActive
	}
	tools = append(tools, barTool{id: hitHistoryOpen, icon: iconHistory, hint: state.messages.History.Title, style: historyStyle})
	inSplit := state.paneInSplit(session.ID)
	if inSplit {
		tools = append(tools, barTool{id: hitPaneClose, icon: iconClose, hint: state.messages.PaneClose, style: iconButtonQuiet, groupEnd: true})
	}
	managed := state.workspaceManaged(state.deck.ActiveWorkspace())
	verticalDisabled := managed && !state.canSplitActivePane(layoutcore.Vertical)
	horizontalDisabled := managed && !state.canSplitActivePane(layoutcore.Horizontal)
	tools = append(tools, barTool{id: hitTerminalSnippets, icon: iconSnippets, hint: state.messages.Tools.SnippetTip, disabled: session.term.shell == nil, style: iconButtonQuiet})
	tools = append(tools, barTool{id: hitPaneSplitVertical, icon: iconRows2, hint: state.messages.PaneSplitVertical, disabled: verticalDisabled, style: iconButtonQuiet, groupEnd: !inSplit})
	tools = append(tools, barTool{id: hitPaneSplitHorizontal, icon: iconColumns2, hint: state.messages.PaneSplitHorizontal, disabled: horizontalDisabled, style: iconButtonQuiet})
	// The broadcast entry follows the toolbar settings in every tab, as the
	// other entries do (#2921): a workspace's rail shows it where a standalone
	// terminal's would, beside the switch of the workspace header.
	hint, style := state.messages.Tools.BroadcastTip, iconButtonQuiet
	tabReady, allReady := state.broadcastAvailable()
	enabled := tabReady || allReady
	if state.broadcastParticipates(session.ID) {
		hint, style = state.messages.Tools.BroadcastStop, iconButtonActive
		enabled = true
	}
	tools = append(tools, barTool{id: hitBroadcast, icon: iconRadio, hint: hint, disabled: !enabled, style: style})
	ordered := state.orderToolbarTools(toolbarTerminal, tools, false)
	if session.showLog && !session.term.live {
		ordered = append(ordered, barTool{})
		copy(ordered[1:], ordered[:len(ordered)-1])
		ordered[0] = barTool{
			id: hitConnProgress, icon: iconChevronLeft, hint: state.messages.ConnShowProgress,
			style: iconButtonQuiet,
		}
	}
	if managed {
		// The rail keeps every enabled entry where the toolbar settings put it,
		// as a standalone terminal's rail does; in a workspace the compaction
		// only fills the pane-tools menu (#2921).
		ordered = state.compactWorkspacePaneTools(ordered, session.ID, state.viewport.Width)
	}
	if !inSplit && state.broadcastParticipates(session.ID) {
		glyph, hint, style := uint8(iconRadio), state.messages.Tools.BroadcastPause, iconButtonActive
		if state.broadcastPausedSession(session.ID) {
			glyph, hint, style = iconRadioOff, state.messages.Tools.BroadcastResume, iconButtonQuiet
		}
		ordered = append(ordered, barTool{id: hitBroadcastPause, icon: glyph, hint: hint, style: style})
	}
	// The latency readout is a status, not an action: it stays on the shared
	// rail (the pane-tools menu never lists it) and is placed by the toolbar layout.
	// The value is formatted by the badge's own paint, not here: this list is
	// rebuilt several times per frame.
	if state.latencyAvailable(session) {
		ordered = append(ordered, barTool{id: hitToolbarLatency, icon: iconLatency})
	}
	return ordered
}

func (state *State) setTerminalRailTools(session *Session, tools []barTool) {
	if session == nil || session.term == nil {
		return
	}
	session.term.railCount = min(len(tools), maxBarTools)
	for index := 0; index < session.term.railCount; index++ {
		session.term.railIDs[index] = tools[index].id
		// The readout has no action: the keyboard visits only real controls.
		session.term.railEnabled[index] = !tools[index].disabled && tools[index].id != hitToolbarLatency
	}
}

func (state *State) clearTerminalRail(session *Session) {
	if session == nil || session.term == nil {
		return
	}
	session.term.railCount = 0
	session.term.railIDs = [maxBarTools]gfx.ID{}
	session.term.railEnabled = [maxBarTools]bool{}
	session.term.railViewport = gfx.Rect{}
	session.term.railBounds = gfx.Rect{}
	session.term.railContentExtent = 0
}

// paintWorkspaceSideRail paints the one shared rail at the workspace's outer
// edge. The active split supplies both the tools and the state they act on.
func (state *State) paintWorkspaceSideRail(canvas *gfx.Canvas, size gfx.Size) {
	state.paintToolbarDockSide(canvas, size)
}

// paintTerminalSideRail draws the vertical tool rail. The latency readout is
// an ordinary layout entry now, so it scrolls and moves with the actions.
func (state *State) paintTerminalSideRail(canvas *gfx.Canvas, bounds gfx.Rect, session *Session, tools []barTool, background gfx.Color) {
	if bounds.Width <= 0 || bounds.Height <= 0 || session.term == nil {
		return
	}
	session.term.railBounds = bounds
	canvas.Fill(bounds, background)
	viewport := gfx.Rect{X: bounds.X + 4, Y: bounds.Y + 4, Width: max(bounds.Width-8, 0), Height: max(bounds.Height-8, 0)}
	state.paintTerminalRailTools(canvas, session, viewport, tools, background)
}

func (state *State) paintTerminalRailTools(canvas *gfx.Canvas, session *Session, viewport gfx.Rect, tools []barTool, background gfx.Color) {
	t := session.term
	metrics := state.terminalToolbarMetrics()
	t.railViewport = viewport
	t.railContentExtent = state.terminalRailContentExtent(tools)
	viewportExtent := viewport.Height
	maxScroll := max(t.railContentExtent-viewportExtent, 0)
	t.railScroll = min(max(t.railScroll, 0), maxScroll)

	// A keyboard move to a tool outside the viewport brings it into view on the
	// next paint. Pointer hover and wheel scrolling never move focus.
	for index := range tools {
		if tools[index].id == canvas.FocusVisible() {
			start := state.terminalRailItemStart(tools, index)
			end := start + metrics.toolSize
			if start-t.railScroll < 0 {
				t.railScroll = min(start, maxScroll)
			} else if end-t.railScroll > viewportExtent {
				t.railScroll = min(end-viewportExtent, maxScroll)
			}
			break
		}
	}

	canvas.Clip(viewport)
	for index := range tools {
		offset := state.terminalRailItemStart(tools, index)
		tool := &tools[index]
		tool.rect = gfx.Rect{X: viewport.X, Y: viewport.Y + offset - t.railScroll, Width: min(metrics.toolSize, viewport.Width), Height: metrics.toolSize}
		if tool.rect.X+tool.rect.Width <= viewport.X || tool.rect.X >= viewport.X+viewport.Width ||
			tool.rect.Y+tool.rect.Height <= viewport.Y || tool.rect.Y >= viewport.Y+viewport.Height {
			continue
		}
		zone := toolbarDockSideTop
		if state.terminalToolbarPosition == terminalToolbarLeft {
			zone = toolbarDockLeftTop
		}
		if tool.id == hitToolbarLatency {
			if !state.paintToolbarLatency(canvas, tool.rect, session) {
				continue
			}
		} else {
			state.paintIconButtonSized(canvas, tool.id, tool.icon, tool.rect, tool.hint, tool.disabled, tool.style, background, metrics.iconSize)
		}
		state.registerToolbarDockTool(canvas, *tool, zone, intersectRect(tool.rect, viewport))
		if tool.id == hitWorkspacePaneTools {
			state.workspacePaneTools.anchor = tool.rect
		}
	}
	canvas.Unclip()
}

func (state *State) terminalRailContentExtent(tools []barTool) float32 {
	if len(tools) == 0 {
		return 8
	}
	return state.terminalRailItemStart(tools, len(tools)-1) + state.terminalToolbarMetrics().toolSize + 4
}

func (state *State) terminalRailItemStart(tools []barTool, index int) float32 {
	metrics := state.terminalToolbarMetrics()
	start := float32(4)
	for previous := 0; previous < index; previous++ {
		start += metrics.toolSize + metrics.gap
		if tools[previous].groupEnd {
			start += metrics.gap
		}
	}
	return start
}

// paintRailLatency paints the RTT badge as a dockable status control. The
// target is the same id the dock uses for its drag and context menu.
func (state *State) paintRailLatency(canvas *gfx.Canvas, text string, color gfx.Color, bounds gfx.Rect, compact bool) {
	if bounds.Width <= 0 || bounds.Height <= 0 {
		return
	}
	state.paintRailLatencyVisual(canvas, text, color, bounds, compact)
	canvas.HitWithOptions(hitToolbarLatency, bounds, text, gfx.HitOptions{
		Role: gfx.RoleStatus, SkipFocus: true, Value: text, Hint: text,
	})
}

// paintRailLatencyVisual paints only the badge. The drag preview uses it so the
// floating copy does not declare a second target under the pointer.
func (state *State) paintRailLatencyVisual(canvas *gfx.Canvas, text string, color gfx.Color, bounds gfx.Rect, compact bool) {
	if bounds.Width <= 0 || bounds.Height <= 0 {
		return
	}
	label := text
	if compact {
		label = strings.TrimPrefix(text, "RTT ")
	}
	canvas.Rounded(bounds, min(radius.control, bounds.Height/2), withAlpha(color, 0.14))
	state.paintRailLabelCenter(canvas, label, bounds, color, compact)
}

// paintToolbarLatency paints a docked latency readout and reports whether a
// sample existed. A reading that went away between layout and paint leaves no
// empty slot behind.
func (state *State) paintToolbarLatency(canvas *gfx.Canvas, bounds gfx.Rect, session *Session) bool {
	text, color, ok := state.latencyInfo(session)
	if !ok {
		return false
	}
	state.paintRailLatency(canvas, text, color, bounds, true)
	return true
}

func (state *State) paintRailLabelCenter(canvas *gfx.Canvas, text string, bounds gfx.Rect, color gfx.Color, compact bool) {
	size := metrics.FontSizeS
	available := max(bounds.Width-4, 0)
	if compact {
		size = 10
		// When the slot is narrow, step down the font size to keep the number
		// readable instead of eliding it.
		for size > 8 && canvas.TextWidthWeight(text, size, gfx.WeightMedium) > available {
			size--
		}
	}
	fitted := elide(canvas, text, size, gfx.WeightMedium, available)
	canvas.LabelCenter(fitted, bounds, gfx.TextStyle{Size: size, Weight: gfx.WeightMedium, Color: color})
}

func (state *State) scrollTerminalToolbar(session *Session, event gfx.ScrollEvent) (gfx.EventResult, bool) {
	if session == nil || session.term == nil ||
		session.term.railBounds.Width <= 0 || session.term.railBounds.Height <= 0 ||
		!pointInRect(event.X, event.Y, session.term.railBounds) {
		return gfx.EventResult{}, false
	}
	t := session.term
	viewportExtent := t.railViewport.Height
	metrics := state.terminalToolbarMetrics()
	delta := event.StepYIn(metrics.toolSize+metrics.gap, viewportExtent)
	maxScroll := max(t.railContentExtent-viewportExtent, 0)
	next := min(max(t.railScroll+delta, 0), maxScroll)
	if next == t.railScroll {
		return gfx.EventResult{Handled: true}, true
	}
	t.railScroll = next
	return gfx.EventResult{Handled: true, Repaint: true}, true
}

// paintAIMarking draws the strip that says this line's command was started by
// the assistant. It sits in the terminal's left padding, outside the grid, so it
// is not part of the copied command or the emulator's screen cells.
func (state *State) paintAIMarking(canvas *gfx.Canvas, geometry terminalGeometry, y, cellHeight float32) {
	strip := gfx.Rect{X: geometry.area.X + 4, Y: y, Width: 3, Height: cellHeight}
	canvas.Fill(strip, withAlpha(state.pal.accent, 0.85))
	canvas.HoverHint(Tree().Feature(shellPageRoot), strip, state.messages.Tools.AIGutterHint)
}

// declarePaneBar identifies a pane that shares its workspace. The active pane
// starts with a status light; inactive panes use the terminal icon so the light
// remains a reliable focus marker. Both show the name and connection state, and
// the active bar is the only one that can carry a busy spinner in that slot.
// Resource readings stay in the dedicated monitor surface.
func (state *State) declarePaneBar(width float32, title, status string, session *Session, active bool) (spinner, light ui.Box) {
	pal := state.pal
	readout := status
	if state.workspaceManaged(state.deck.ActiveWorkspace()) && session.quietOK() {
		readout = ""
	}
	gap := float32(29) // from the name to the reading
	if session.busy {
		gap = 6
	}
	// A local pane running a coding agent shows its mark in place of the
	// terminal icon.
	mark, tint := lucideIcons[iconTerminal], pal.faint
	if session.isLocal() {
		if icon, ok := agentIcon(session.agent); ok {
			mark, tint = icon, pal.text
		}
	}
	ui.Row().Fill().PadX(termPadX).Items(ui.Center).Children(func() {
		if active {
			light = ui.Slot().Size(16, 16).Shrink(0).MarginSides(0, 7, 0, 0)
		} else {
			// The idle marker keeps the light's 16 point box, so the name and the
			// reading beside it do not move when the pane gains or loses the
			// keyboard.
			ui.Row().Size(16, 16).Shrink(0).MarginSides(0, 7, 0, 0).Center().Children(func() {
				ui.Icon(mark).Size(14, 14).Color(tint)
			})
		}
		titleColor := pal.muted
		if active {
			titleColor = pal.text
		}
		ui.Text(title).FontSize(barTitleSize).Weight(gfx.WeightSemibold).Color(titleColor).LineHeight(22).
			Ellipsis().Grow(1).Shrink(1).MinWidth(0).MarginSides(0, gap, 0, 0)
		state.declareLatencyTag(session)
		if session.busy {
			spinner = ui.Slot().Size(14, 14).MarginSides(0, 9, 0, 0)
		}
		readoutColor := pal.faint
		if active {
			readoutColor = pal.muted
		}
		ui.Text(readout).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(readoutColor).LineHeight(20).
			MaxWidth(width * 0.42).Ellipsis().Shrink(0)
		if state.broadcastParticipates(session.ID) {
			// Typing goes to this pane too: the one mark an inactive bar carries.
			// Pressing it pauses or resumes this connection without stopping the
			// rest of the broadcast.
			glyph, hint, style := uint8(iconRadio), state.messages.Tools.BroadcastPause, iconButtonActive
			if state.broadcastPausedSession(session.ID) {
				glyph, hint, style = iconRadioOff, state.messages.Tools.BroadcastResume, iconButtonQuiet
			}
			state.declareIconButtonWithOptions(hitPaneBroadcastPauseList.At(int(session.ID)), glyph, hint, false, style, 14, gfx.HitOptions{}).
				Size(barToolSize, barToolSize).Shrink(0).MarginSides(0, 0, 0, 6)
		}
		state.declareSwitchConnectionButton(hitPaneSwitchConnectionList.At(int(session.ID))).MarginSides(0, 0, 0, 6)
		state.declareSessionMaximizeButton(session)
		state.declarePaneBarClose(session)
	})
	return spinner, light
}

// declarePaneBarClose is the close control at a split pane's bar: every pane
// carries one, whichever pane has the keyboard, so closing a pane never requires
// finding it in the shared rail first. The control closes the pane its bar
// belongs to, not whichever pane has the keyboard; a press on it is a hit of its
// own, so it neither switches panes nor starts a pane drag.
func (state *State) declarePaneBarClose(session *Session) {
	state.declarePaneBarCloseButton(hitPaneBarCloseList.At(int(session.ID)))
}

func (state *State) declareEmptyPaneBarClose(id layoutcore.PaneID) {
	state.declarePaneBarCloseButton(hitEmptyPaneBarCloseList.At(int(id)))
}

func (state *State) declarePaneBarCloseButton(id gfx.ID) {
	state.declareIconButtonWithOptions(id, iconClose, state.messages.PaneClose, false, iconButtonQuiet, 14, gfx.HitOptions{}).
		Size(barToolSize, barToolSize).Shrink(0).MarginSides(0, 0, 0, 6)
}

// paintGrid draws a session's character grid: for each row its background
// spans and one fixed-pitch label, then the cursor. Rows are prepared once per
// change of their content; painting a screen that did not change builds
// nothing.
func (state *State) paintGrid(canvas *gfx.Canvas, session *Session, geometry terminalGeometry) {
	session.term.pageIdentity(session.ID)
	state.paintGridWithID(canvas, session, geometry, session.term.controlID, false)
	state.paintTerminalScrollbar(canvas, session, geometry)
}

// paintGridControl paints the grid of a terminal control: the control already
// declares the hit that focuses it, so only the cells are painted.
func (state *State) paintGridControl(canvas *gfx.Canvas, session *Session, geometry terminalGeometry, focused bool) {
	state.paintGridBody(canvas, session, geometry, gfx.ID{}, false, focused, false)
	state.paintTerminalScrollbar(canvas, session, geometry)
}

func (state *State) paintGridWithID(canvas *gfx.Canvas, session *Session, geometry terminalGeometry, id gfx.ID, sensitive bool) {
	state.paintGridBody(canvas, session, geometry, id, sensitive, terminalGridFocused(canvas, session, canvas.Focused() == id), true)
}

func (state *State) paintGridBody(canvas *gfx.Canvas, session *Session, geometry terminalGeometry, id gfx.ID, sensitive, focused, declareHit bool) {
	t := session.term
	if t != nil && t.find.open {
		// Find continues to index the complete retained buffer. Revealing every
		// folded block while its results are visible keeps result counts and
		// navigation independent of which blocks happened to be closed.
		state.expandTerminalCommands(t)
	}
	look := state.termPal
	// 仅背景图实际显示时隐藏应用底色，反显、光标及选区仍独立绘制。
	look.hideApplicationBackground = !sensitive && state.showsBackground() && state.bg.visibility.Value > 0 && state.bg.hideApplicationBackground
	pal := &look
	if t != nil {
		scale := canvas.PixelScale()
		if scale <= 0 {
			scale = 1
		}
		ink := rgb8(pal.termFG)
		t.prepareRichGraphics(richMetrics{cellW: state.cellWidth, cellH: state.cellHeight, pxScale: scale}, [4]uint8{ink[0], ink[1], ink[2], 255}, pal.dark)
	}
	inactive := state.paneIsInactive(session.ID)
	t.expireSync()
	cols, rows := t.presentedSize()
	t.rich.paintFrame++
	cellWidth, cellHeight := state.cellWidth, state.cellHeight
	cursor := t.presentedCursor()
	composing := t.preedit.Composing
	predCaretX, predicting := t.prediction.caretX(state.now())
	predicting = predicting && !composing && cursor.Visible && t.sync == nil
	if remaining, ok := t.prediction.expiry(state.now()); ok && predicting {
		// A guess the server never echoes is taken back at its deadline, not at
		// the next key.
		canvas.RequestFrameIn(max(remaining, time.Millisecond))
	}
	if t.sync != nil && t.clock != nil {
		canvas.RequestFrameIn(t.syncRemaining())
	}
	// caretX is where the next character goes: at the predicted cursor while
	// local edits or cursor moves are ahead of the server, or the emulator's
	// own column once nothing is pending.
	caretX := cursor.X
	if predicting {
		caretX = predCaretX
	}
	// The cursor blinks while the terminal has the keyboard and something is
	// happening; it is solid from the moment it moves or the pane is entered.
	blinkOn := true
	if cursor.Visible && focused && !composing && !state.terminalCursorSteady && !cursor.Steady {
		blinkOn = t.blink.on(canvas, caretX, cursor.Y)
	} else {
		t.blink.rest(caretX, cursor.Y)
	}
	if t.sync != nil {
		blinkOn = true
	}
	// A block cursor is an inverted cell prepared by the row cache, so it follows
	// the caret rather than being dropped while a guess is on screen.
	block := cursor.Visible && cursor.Style == term.CursorBlock && focused && !composing && blinkOn
	// The input method draws its composition over the cells from the cursor on,
	// where it replaces whatever the program put there. A program that draws its
	// own cursor (a prompt with placeholder text) hides the real one, so the
	// cells are covered whether the cursor shows or not.
	var covered cellSpan
	if composing && cursor.Y < rows {
		covered = cellSpan{from: cursor.X, to: cursor.X + displayCells(t.preedit.Value)}
	}
	style := gfx.TextStyle{Size: state.terminalFontSize, Color: pal.termFG, MonoFace: state.terminalFontFace}
	// The strip is empty on the alternate screen, whose program owns the grid.
	gutterShown := !sensitive && state.terminalGutter != gutterOff && !t.presentedAltScreen() && !t.richLayoutActive()
	gutterNumberStyle, gutterTimeStyle := gutterStyles(state.terminalFontSize, state.terminalFontFace, pal)
	labelWidth := float32(math.Ceil(float64(float32(cols)*cellWidth))) + 1

	throttleKey := renderThrottleKey{
		cols: cols, rows: rows,
		cellWidth: cellWidth, cellHeight: cellHeight,
		fontSize: state.terminalFontSize, fontFace: state.terminalFontFace,
		fg: pal.termFG, bg: pal.terminal, cursorColor: pal.cursor,
		ligaturesOff: state.terminalLigaturesOff,
		inactive:     inactive, focused: focused,
		area: geometry.area, left: geometry.left, top: geometry.top,
		dark: pal.dark, epoch: pal.epoch, hideAppBG: pal.hideApplicationBackground,
	}
	_, cursorTrailEnabled := state.cursorTrailSpec()
	suggesting := focused || state.ghostMenu.open && state.ghostMenu.session == session.ID
	var ghostRest string
	ghostChecked := false
	hasGhost := false
	throttleEligible := !gutterShown && !t.unwrapActive() && !t.projectionActive() &&
		!t.presentedAltScreen() && len(t.screen.Images()) == 0 && len(t.aiRows) == 0 &&
		t.sync == nil && !composing && !predicting && !t.find.open &&
		!t.selection.selected && !t.selection.dragging && t.screen.ViewOffset() == 0 &&
		!t.links.hasHover && t.historyHighlightLogical == 0 &&
		!cursorTrailEnabled
	if throttleEligible && !sensitive && suggesting {
		ghostChecked = true
		ghostRest, hasGhost = state.commandGhost(session)
		throttleEligible = !hasGhost
	}
	if remaining, hold := t.renderThrottle.shouldHold(state.now(), throttleKey, throttleEligible); hold {
		canvas.RequestFrameIn(remaining)
		state.paintHeldGrid(canvas, session, geometry, id, sensitive, focused, declareHit, pal, style)
		return
	}
	if throttleEligible {
		t.renderThrottle.beginCapture(state.now(), throttleKey, rows, cursor, caretX, blinkOn, block, labelWidth)
	} else {
		t.renderThrottle.valid = false
	}

	// A find scan deferred by the refresh interval gets the frame that runs it.
	if t.find.pending {
		delay := terminalFindRefreshInterval
		if t.find.lastScan > 0 {
			delay = max(terminalFindRefreshInterval-(state.now()-t.find.lastScan), 0)
		}
		canvas.RequestFrameIn(delay)
	}
	if t.selection.dragging && t.selection.edge.direction != 0 {
		canvas.RequestFrameIn(selectionScrollInterval)
	}
	canvas.Clip(geometry.area)
	t.cache.ligaturesOff = state.terminalLigaturesOff
	t.cache.begin()
	if !t.projectionActive() {
		t.prepareLogicalLines()
	}
	if gutterShown && t.sync == nil && !t.projectionActive() {
		// The strip numbers logical lines, so it survives a resize's rewrap;
		// see paintGutter. Synchronized updates reuse the snapshot taken in holdSync.
		t.gutterNumbers, t.gutterHeads = t.screen.LogicalLineNumbers(
			t.gutterNumbers[:cap(t.gutterNumbers)],
			t.gutterHeads[:cap(t.gutterHeads)],
		)
	}
	if cap(t.rowIDs) < rows {
		t.rowIDs = make([]uint64, rows)
	} else {
		t.rowIDs = t.rowIDs[:rows]
	}
	firstMatch := 0
	finding := t.sync == nil && t.find.open && len(t.find.matches) > 0
	var findInk, findBackground gfx.Color
	if finding {
		findInk, findBackground = state.findHighlightColors(false)
	}
	selectionMatches := terminalSelectionMatches(t)
	selectionBackground := withAlpha(pal.termFG, 0.25)
	highlighting := t.historyHighlightLogical != 0 && t.historyHighlightGen == t.screen.BufferGeneration() && t.sync == nil
	highlightColor := withAlpha(state.pal.accent, 0.16)
	var predictedRow *rowEntry
	if predicting && cursor.Y < rows {
		cursorCol := -1
		if block {
			cursorCol = caretX
		}
		predictedRow = t.cache.predictedRow(t.presentedRow(cursor.Y), cols, cursorCol, coveredOn(covered, true), pal, inactive, &t.prediction)
	}
	lastGutterRow := min(cursor.Y, rows-1)
	t.layoutUnwrapped(cols, rows, cursor)
	count := rows
	grid := geometry
	baseLine := t.screen.ViewLine(0)
	if t.unwrapActive() {
		count = len(t.unwrapped.fragments)
		clip := grid.area
		clip.X, clip.Width = grid.left, float32(cols)*cellWidth
		canvas.Clip(clip)
		clear(t.rowIDs)
	}
	lastGraphic := uint64(0)
	for i := 0; i < count; i++ {
		f := t.fragment(i)
		row := f.source
		geometry := t.fragmentGeometry(grid, f, cellWidth, cellHeight)
		if t.unwrapActive() && (f.x >= t.unwrapped.offset+cols || f.x+f.width <= t.unwrapped.offset) {
			continue
		}
		column := -1
		if block && row == cursor.Y {
			column = caretX
		}
		line := t.presentedRow(row)
		if gutterShown && row > lastGutterRow && rowHasGutterContent(line) {
			lastGutterRow = row
		}
		t.rowIDs[f.y] = line.ID
		var entry *rowEntry
		logical := t.presentedLogicalLine(row)
		deco := t.storePaintDeco(row, t.richRowDeco(row, line, cols), cols)
		if predictedRow != nil && row == cursor.Y {
			entry = predictedRow
		} else {
			entry = t.cache.rowWithLogical(line, cols, column, coveredOn(covered, row == cursor.Y), pal, inactive, logical, deco)
		}
		y := geometry.top + float32(row)*cellHeight
		commandRow := t.presentedCommandRow(row)
		if commandRow.block != 0 {
			alpha := float32(0.025)
			if commandRow.block%2 == 0 {
				alpha = 0.055
			}
			canvas.Fill(gfx.Rect{X: geometry.left, Y: y, Width: float32(cols) * cellWidth, Height: cellHeight}, withAlpha(pal.termFG, alpha))
		}
		if deco != nil && deco.background != richBGNone {
			alpha := float32(0.05)
			if deco.background == richBGFence {
				alpha = 0.09
			}
			canvas.Fill(gfx.Rect{X: geometry.left, Y: y, Width: float32(cols) * cellWidth, Height: cellHeight}, withAlpha(pal.termFG, alpha))
		}
		if deco != nil && deco.tableRule {
			// The table's |---| row becomes a horizontal rule across the grid.
			ruleHeight := max(float32(1), cellHeight*0.06)
			canvas.Fill(gfx.Rect{
				X: geometry.left, Y: y + (cellHeight-ruleHeight)/2,
				Width: float32(cols) * cellWidth, Height: ruleHeight,
			}, withAlpha(pal.termFG, 0.32))
		}
		if commandRow.graphic != lastGraphic {
			lastGraphic = commandRow.graphic
			if graphic := t.rich.graphics[commandRow.graphic]; commandRow.graphic != 0 && graphic != nil && graphic.state == richGraphicReady {
				width, height, rows := richGraphicFit(graphic, cols, t.rich.metrics)
				if width > 0 && height > 0 && rows > 0 {
					area := float32(rows) * cellHeight
					// Draw the bitmap once per visible run, offset so row 0 of the
					// block sits above the first synthetic row when the view is
					// scrolled into the middle of a picture.
					left := geometry.left + (float32(cols)*cellWidth-width)/2
					top := y - float32(commandRow.graphicRow)*cellHeight + (area-height)/2
					scale := t.rich.metrics.pxScale
					canvas.DrawBitmapRegion(gfx.Bitmap{
						Pix: graphic.bitmap.Pix, Width: graphic.bitmap.Width, Height: graphic.bitmap.Height,
						Stride: graphic.bitmap.Width * 4, ID: graphic.id,
					}, gfx.Rect{X: 0, Y: 0, Width: float32(graphic.bitmap.Width), Height: float32(graphic.bitmap.Height)}, gfx.Rect{
						X: snapRichCoordinate(left, scale), Y: snapRichCoordinate(top, scale),
						Width: width, Height: height,
					})
				}
			}
		}
		for _, span := range entry.spans {
			// Viva snaps each rectangle to the device pixel grid (Fill), the
			// same edge the cell glyphs and runs are placed on. Rounding to a
			// half point here first makes the two disagree at fractional scales.
			from := geometry.left + float32(span.from)*cellWidth
			to := geometry.left + float32(span.to)*cellWidth
			canvas.Fill(gfx.Rect{X: from, Y: y, Width: to - from, Height: cellHeight}, span.color)
		}
		if finding {
			lineIndex := baseLine + row
			if t.commandBlocksActive() {
				lineIndex = commandRow.retained
			}
			firstMatch = state.paintTerminalMatches(canvas, t.find.matches, t.find.active, geometry, row, lineIndex, firstMatch, findInk, findBackground, cellSpan{})
		} else if len(selectionMatches) > 0 {
			from, to, _ := t.selection.span(t.presentedLineNumber(row), line, cols)
			lineIndex := baseLine + row
			if t.commandBlocksActive() {
				lineIndex = commandRow.retained
			}
			firstMatch = state.paintTerminalMatches(canvas, selectionMatches, -1, geometry, row, lineIndex, firstMatch, gfx.Color{}, selectionBackground, cellSpan{from: from, to: to})
		}
	}
	if t.sync == nil {
		state.paintTerminalImages(canvas, t, geometry, true, t.rowIDs)
	}
	if t.unwrapActive() {
		canvas.Unclip()
	}
	if gutterShown {
		// The strip sits on its own faintly lifted panel, edge to rule.
		edge := geometry.left - gutterRuleGap/2
		canvas.Fill(gfx.Rect{X: geometry.area.X, Y: geometry.area.Y, Width: edge - geometry.area.X, Height: geometry.area.Height}, withAlpha(pal.termFG, 0.035))
	}
	// Paint cursor trail above backgrounds/images and below text glyphs so
	// characters stay crisp while the smear glides underneath.
	state.paintCursorTrail(canvas, t, grid, caretX, cursor, cols, rows, baseLine, focused, composing, inactive, pal.cursor)
	firstMatch = 0
	for i := 0; i < count; i++ {
		f := t.fragment(i)
		row := f.source
		geometry := t.fragmentGeometry(grid, f, cellWidth, cellHeight)
		if t.unwrapActive() && (f.x >= t.unwrapped.offset+cols || f.x+f.width <= t.unwrapped.offset) && !(gutterShown && f.x == 0) {
			continue
		}
		line := t.presentedRow(row)
		commandRow := t.presentedCommandRow(row)
		column := -1
		if block && row == cursor.Y {
			column = caretX
		}
		var entry *rowEntry
		logical := t.presentedLogicalLine(row)
		deco := t.cachedPaintDeco(row, line, cols)
		if predictedRow != nil && row == cursor.Y {
			entry = predictedRow
		} else {
			entry = t.cache.rowWithLogical(line, cols, column, coveredOn(covered, row == cursor.Y), pal, inactive, logical, deco)
		}
		y := geometry.top + float32(row)*cellHeight
		if throttleEligible {
			t.renderThrottle.captureRow(row, entry)
		}
		if gutterShown && row <= lastGutterRow && f.x == 0 {
			state.paintGutter(canvas, entry, t, grid, row, y, gutterNumberStyle, gutterTimeStyle)
		}
		if t.unwrapActive() {
			canvas.Clip(gfx.Rect{X: grid.left, Y: y, Width: float32(cols) * cellWidth, Height: cellHeight})
		}
		if highlighting {
			if logical, ok := t.screen.LogicalAt(t.presentedLineNumber(row)); ok && logical == t.historyHighlightLogical {
				widthCells := cols
				if t.unwrapActive() {
					widthCells = f.width
				}
				canvas.Fill(gfx.Rect{X: geometry.left, Y: y, Width: float32(widthCells) * cellWidth, Height: cellHeight}, highlightColor)
			}
		}
		if selected := t.selectedRowBounds(geometry, row, cols, cellWidth, cellHeight); selected.Width > 0 {
			canvas.Fill(selected, terminalSelectionColor(pal))
		}
		if !t.presentedAltScreen() && row <= cursor.Y {
			if _, ok := t.aiRows[line.ID]; ok {
				state.paintAIMarking(canvas, geometry, y, cellHeight)
			}
		}
		if commandRow.textBlock != 0 {
			state.paintRichTextRow(canvas, t, commandRow, y, geometry, cols, cellWidth, cellHeight, pal, style)
		} else if entry != nil && len(entry.runs) > 0 {
			last := entry.runs[len(entry.runs)-1]
			rowCols := min(int(last.Column+last.Cells)+1, cols)
			rowWidth := min(float32(math.Ceil(float64(float32(rowCols)*cellWidth)))+1, labelWidth)
			identity := gfx.TextIdentity{}
			if line.ID != 0 {
				identity = gfx.TextIdentity{Owner: session.ID, Item: line.ID}
			}
			runs := entry.runs
			if finding {
				lineIndex := baseLine + row
				if t.commandBlocksActive() {
					lineIndex = t.presentedRetainedIndex(row)
				}
				t.find.paintRuns, firstMatch = terminalFindRuns(t.find.paintRuns, entry, &t.find, lineIndex, cols, firstMatch, findInk)
				if len(t.find.paintRuns) != 0 {
					runs = t.find.paintRuns
				}
			}
			canvas.LabelRunsWithIdentity(identity, entry.text, gfx.Rect{X: geometry.left, Y: y, Width: rowWidth, Height: cellHeight}, style, cellWidth, runs)
			if pal.customSelection {
				if from, to, selected := t.selection.span(t.presentedLineNumber(row), t.presentedRow(row), cols); selected {
					paintThemeSelectionText(canvas, entry, gfx.Rect{X: geometry.left, Y: y, Width: rowWidth, Height: cellHeight}, style, cellWidth, from, to, pal.selectionText)
				}
			}
		}
		if t.sync == nil {
			state.paintTerminalLink(canvas, t, geometry, row)
		}
		if deco != nil {
			for _, draw := range deco.inline {
				graphic := draw.graphic
				if graphic == nil || graphic.state != richGraphicReady || graphic.bitmap.Width <= 0 {
					continue
				}
				width, height := graphic.displayW, graphic.displayH
				maxWidth := float32(cols-draw.col) * cellWidth
				if width > maxWidth && width > 0 {
					ratio := maxWidth / width
					width *= ratio
					height *= ratio
				}
				if width <= 0 || height <= 0 {
					continue
				}
				baseline := y + cellHeight*0.78
				top := baseline - (height - graphic.depth*height/graphic.displayH)
				scale := t.rich.metrics.pxScale
				canvas.DrawBitmapRegion(gfx.Bitmap{
					Pix: graphic.bitmap.Pix, Width: graphic.bitmap.Width, Height: graphic.bitmap.Height,
					Stride: graphic.bitmap.Width * 4, ID: graphic.id,
				}, gfx.Rect{X: 0, Y: 0, Width: float32(graphic.bitmap.Width), Height: float32(graphic.bitmap.Height)}, gfx.Rect{
					X: snapRichCoordinate(geometry.left+float32(draw.col)*cellWidth, scale),
					Y: snapRichCoordinate(top, scale), Width: width, Height: height,
				})
			}
		}
		if t.unwrapActive() {
			canvas.Unclip()
		}
	}
	state.paintTerminalCommandRail(canvas, t, geometry, rows)
	if gutterShown {
		canvas.Fill(gfx.Rect{X: geometry.left - gutterRuleGap/2, Y: geometry.top, Width: 1, Height: float32(rows) * cellHeight}, withAlpha(pal.termFG, 0.08))
	}
	if t.sync == nil {
		state.paintTerminalImages(canvas, t, geometry, false, t.rowIDs)
	}
	t.cache.end(rows)
	if t.unwrapActive() {
		geometry = t.caretGeometry(grid, cursor.Y, cellWidth, cellHeight)
		canvas.Clip(gfx.Rect{X: grid.left, Y: grid.area.Y, Width: float32(cols) * cellWidth, Height: grid.area.Height})
	}

	if cursor.Visible && cursor.Y < rows {
		cursorColor := pal.cursor
		if inactive {
			cursorColor.Alpha *= 0.45
		}
		x := geometry.left + float32(caretX)*cellWidth
		y := geometry.top + float32(cursor.Y)*cellHeight
		switch {
		case !blinkOn:
			// the dark half of a blink
		case composing:
			// The input method draws over these cells, which the rows left empty.
		case cursor.Style == term.CursorUnderline:
			underline := state.terminalCursorThickness.underline()
			canvas.Fill(gfx.Rect{X: x, Y: y + cellHeight - underline, Width: cellWidth, Height: underline}, cursorColor)
		case cursor.Style == term.CursorBar:
			canvas.Fill(gfx.Rect{X: x, Y: y, Width: state.terminalCursorThickness.bar(), Height: cellHeight}, cursorColor)
		case !focused:
			// A block cursor outlines its cell while the terminal does not have the keyboard.
			canvas.Fill(gfx.Rect{X: x, Y: y, Width: cellWidth, Height: 1}, cursorColor)
			canvas.Fill(gfx.Rect{X: x, Y: y + cellHeight - 1, Width: cellWidth, Height: 1}, cursorColor)
			canvas.Fill(gfx.Rect{X: x, Y: y, Width: 1, Height: cellHeight}, cursorColor)
			canvas.Fill(gfx.Rect{X: x + cellWidth - 1, Y: y, Width: 1, Height: cellHeight}, cursorColor)
		}
	}
	if covered != (cellSpan{}) {
		x := geometry.left + float32(covered.from)*cellWidth
		y := geometry.top + float32(cursor.Y)*cellHeight
		canvas.Fill(gfx.Rect{X: x, Y: y, Width: float32(covered.to-covered.from) * cellWidth, Height: cellHeight}, pal.terminal)
	}
	var hintRect gfx.Rect
	hintShown := false
	// The suggestion and its badge stay while their own menu has the keyboard,
	// as the reference keeps them behind the menu; the other overlays still
	// need the terminal itself focused.
	if !sensitive && suggesting && !composing && !predicting && t.sync == nil {
		if !ghostChecked {
			ghostRest, hasGhost = state.commandGhost(session)
		}
		if hasGhost {
			if used, limit, painted := state.paintGhost(canvas, t, geometry, cursor, ghostRest, block); painted {
				hintRect, hintShown = state.paintGhostHint(canvas, session, geometry, cursor, used, limit)
			}
		}
	}
	if t.unwrapActive() {
		canvas.Unclip()
		geometry = grid
	}
	canvas.Unclip()

	if declareHit {
		canvas.HitWithOptions(id, geometry.area, t.accessibleName(state.messages.LabelTerminalFmt, session.Address), gfx.HitOptions{
			Role: gfx.RoleTerminal, Cursor: t.pointerCursor(), Autofocus: session.ID == state.activeSessionID,
			TextSelection: t.accessibleSelection(geometry, cellWidth, cellHeight, sensitive),
		})
	}
	if hintShown {
		// Declared after the terminal's own region: hit testing takes the last
		// region painted, as it does for the scrollbar.
		state.declareGhostHintHit(canvas, session, hintRect)
	}
}

func (state *State) paintTerminalImages(canvas *gfx.Canvas, terminal *terminal, geometry terminalGeometry, behind bool, visible []uint64) {
	placements := terminal.screen.Images()
	if len(placements) == 0 {
		return
	}
	for _, placement := range placements {
		if placement.Image == nil || behind != (placement.Z < 0) {
			continue
		}
		row, ok := visibleRow(visible, placement.LineID)
		if !ok || terminal.unwrapActive() {
			// An image anchored off-screen may still reach into the viewport;
			// resolving that rare case keeps its old cost.
			row, ok = terminal.screen.ImageRow(placement.LineID)
		}
		if !ok {
			continue
		}
		sourceWidth, sourceHeight := placement.SourceWidth, placement.SourceHeight
		if sourceWidth <= 0 || sourceHeight <= 0 {
			continue
		}
		// A protocol's pixels are the screen's device pixels, the units the
		// size reports name and a program sizes a picture in; a HiDPI display
		// shows them smaller than layout pixels.
		scale := canvas.PixelScale()
		if scale <= 0 {
			scale = 1
		}
		width, height := float32(sourceWidth)/scale, float32(sourceHeight)/scale
		if placement.WidthCells > 0 {
			width = float32(placement.WidthCells) * state.cellWidth
		} else if placement.WidthPixels > 0 {
			width = float32(placement.WidthPixels) / scale
		}
		if placement.HeightCells > 0 {
			height = float32(placement.HeightCells) * state.cellHeight
		} else if placement.HeightPixels > 0 {
			height = float32(placement.HeightPixels) / scale
		}
		if placement.WidthCells > 0 || placement.WidthPixels > 0 {
			if placement.HeightCells == 0 && placement.HeightPixels == 0 {
				height = width * float32(sourceHeight) / float32(sourceWidth)
			}
		} else if placement.HeightCells > 0 || placement.HeightPixels > 0 {
			width = height * float32(sourceWidth) / float32(sourceHeight)
		}
		anchor := terminal.caretGeometry(geometry, row, state.cellWidth, state.cellHeight)
		bounds := gfx.Rect{
			X:     anchor.left + float32(placement.Column)*state.cellWidth,
			Y:     anchor.top + float32(row)*state.cellHeight,
			Width: width, Height: height,
		}
		if bounds.Y+bounds.Height <= geometry.top || bounds.Y >= geometry.area.Y+geometry.area.Height {
			continue
		}
		canvas.DrawBitmapRegion(gfx.Bitmap{
			Pix: placement.Image.Pix, Width: placement.Image.Width, Height: placement.Image.Height,
			Stride: placement.Image.Stride, ID: placement.Image.ID,
		}, gfx.Rect{
			X: float32(placement.SourceX), Y: float32(placement.SourceY),
			Width: float32(sourceWidth), Height: float32(sourceHeight),
		}, bounds)
	}
}

// visibleRow finds a line identity among the visible rows. There are only a
// screenful of entries, so a linear scan beats allocating a map per paint.
func visibleRow(visible []uint64, id uint64) (int, bool) {
	for row, candidate := range visible {
		if candidate == id {
			return row, true
		}
	}
	return 0, false
}

// coveredOn is covered when it is on the row being prepared, else nothing.
func coveredOn(covered cellSpan, onRow bool) cellSpan {
	if onRow {
		return covered
	}
	return cellSpan{}
}
