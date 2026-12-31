package workbench

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/desktop"
	"motty/internal/sshconn"
	"motty/internal/workbench/icons"
	layoutcore "motty/internal/workspace"
)

const sectionCardMargin = float32(7)

// sectionHeaderInset aligns the headers of the hosts and workspace pages.
const sectionHeaderInset = float32(22)

// workspaceBorder is the hairline the workspace slot draws around the page a
// section paints, and the inset that keeps that page's content inside it.
const workspaceBorder = float32(1)

const (
	iconHosts uint8 = iota
	iconDesktop
	iconHelp
	iconKey
	iconGlobe
	iconForward
	iconKnown
	iconSettings
	iconSearch
	iconTerminal
	iconSerial
	iconPlus
	iconSun
	iconMoon
	iconClose
	iconHome
	iconCheck
	iconPause
	iconFile
	iconFilePen
	iconLink
	iconUpload
	iconDownload
	iconFolderUp
	iconFolderPlus
	iconPencil
	iconTrash
	iconLock
	iconRefresh
	iconArrowUp
	iconArrowRight
	iconFolderOpen
	iconActivity
	// iconGauge is the resource monitor's own glyph: the speedometer that says
	// performance, where iconActivity is the pulse of live traffic.
	iconGauge
	iconRecord
	iconRecordStop
	iconPlay
	iconStop
	iconFilm
	iconFileDown
	iconColumns2
	iconRows2
	iconGrid2x2
	iconBot
	iconHistory
	iconCopy
	iconChevronRight
	iconChevronDown
	iconChevronUp
	iconChevronsExpand
	iconChevronsCollapse
	iconSliders
	iconAlert
	iconCircleCheck
	iconRadio
	iconRadioOff
	iconKeyboard
	iconStar
	iconStarSolid
	iconArchive
	iconHardDrive
	iconExternal
	iconPlug
	iconPaste
	iconSelectAll
	iconEraser
	iconEye
	iconEyeOff
	iconEllipsis
	iconWrench
	iconCloseOthers
	iconCloseRight
	iconSparkles
	iconDices
	iconTransfer
	iconBug
	iconInfo
	iconQQ
	iconWeChat
	iconDiscord
	iconGitHub
	iconChevronLeft
	iconSnippets
	iconNotebook
	iconSFTPTransfer
	iconSFTPBrowseSync
	iconSFTPProfiles
	// iconFileClock is the session-log page's glyph; iconClock is the clock the
	// time-range filter shows beside its value. Both are Lucide sources compiled
	// by viva icons.
	iconFileClock
	iconClock
	iconPaperclip
	iconImage
	iconSave
	iconDocker
	iconProcess
	iconDirectoryTree
	iconListTree
	iconWrapText
	iconFollowFolder
	iconLocateFromTerminal
	// iconArrowUpDown is the command bar's order button.
	iconArrowUpDown
	// iconSwitchConnection puts another connection in a pane; it is not the
	// reconnect arrow, which dials the same one again.
	iconSwitchConnection
	iconLocalProxy
	// iconPortForwards is the toolbar's button for the session's forwards, which
	// can sit next to iconSwitchConnection.
	iconPortForwards
	// The solid folders mark a group in the host trees, open or closed.
	iconFolderSolid
	iconFolderSolidOpen
	iconPaneMaximize
	iconPaneRestore
	// The fullscreen desktop bar's pin: pinned, it keeps the bar visible.
	iconPin
	iconPinOff
	// The dedicated SFTP file operation glyphs: up directory, upload, upload folder, new file, new folder.
	iconSFTPUp
	iconSFTPUpload
	iconSFTPUploadDirectory
	iconSFTPNewFile
	iconSFTPNewDirectory
	// The window bar's switch into and out of the local-terminal-only interface.
	iconSquareTerminal
	// The file rows' cut, beside copy and paste.
	iconScissors
	// iconShield marks what runs with an administrator's rights.
	iconShield
	// iconPanelsTopLeft is the terminal multiplexer panel's glyph.
	iconPanelsTopLeft
	// iconTerminalEncoding is the terminal character encoding switch glyph (文 ⇄ A).
	iconTerminalEncoding
	// iconLatency is the network latency readout glyph (clock + ascending ping bars).
	iconLatency
	iconPodman
	iconContainerd
	iconCodeXml
	iconTags
	// iconLocateHost marks the tab menu's choice that reveals the tab's host
	// in the host tree.
	iconLocateHost
	// The tab menu's own glyphs, compiled from the tab menu SVG sources.
	iconRename
	iconDuplicateTerminal
	iconDuplicateTab
	iconDisconnect
	iconMoveToNewWindow
)

// terminalPage reports whether the window shows the panes of a workspace rather
// than a section card under the navigation rail. A terminal section without a
// workspace still shows the section, so it is not a terminal page.
func (state *State) terminalPage() bool {
	return state.activeSection == sectionTerminal && state.deck.ActiveWorkspace() != 0
}

// paintsHostsPage reports whether Paint's section switch falls through to the
// hosts page: no other section card, no terminal pane and no file-manager tab
// takes the workspace.
func (state *State) paintsHostsPage() bool {
	if state.terminalOnly || state.terminalPage() || state.hasHostedTab() {
		return false
	}
	switch state.activeSection {
	case sectionWorkspaces, sectionDashboard, sectionKeys, sectionForwards, sectionProxies,
		sectionSettings, sectionKnownHosts, sectionNotes, sectionSnippets, sectionSessionLogs, sectionDebug:
		return false
	}
	return true
}

// beginInterfacePaint adds the user's preference to the platform preference.
// The caller restores the original flag so future paints see system changes.
func (state *State) beginInterfacePaint(canvas *gfx.Canvas) bool {
	systemReduced := canvas.ReduceMotion()
	canvas.SetReduceMotion(systemReduced || state.animationsOff)
	return systemReduced
}

// tooltipSide is the edge a hovered hint opens on: an inline help icon shows
// its note to the right, every other hint below its control.
func tooltipSide(id gfx.ID) components.TooltipSide {
	if id == hitFormCheckHelp {
		return components.TooltipRight
	}
	return components.TooltipBottom
}

// Paint renders the application from state using stable hit identities.
func (state *State) Paint(canvas *gfx.Canvas, size gfx.Size) {
	defer state.syncShortcutCapture()
	defer state.requestTabHoverFrame(canvas)
	defer canvas.SetReduceMotion(state.beginInterfacePaint(canvas))
	state.keyboardFocus = canvas.Focused()
	if state.setMenuBar != nil && canvas.WindowActive() {
		state.setMenuBarTerminalInput(state.terminalTakesShortcuts(state.keyboardFocus))
	}
	state.discardBlurredStartupText(state.keyboardFocus)
	defer state.devEndPaint(canvas, size)
	canvas.SetTree(&tree)
	enteringBorderless := state.borderless.workspace == 0
	state.syncBorderless(canvas)
	if state.appLocked() {
		state.paintAppLockPage(canvas, size)
		return
	}
	state.lockUI.active = false
	state.autosaveNotes(canvas)
	state.syncNoteWindows()
	state.workspaceCardRegions = state.workspaceCardRegions[:0]
	state.pixelScale, state.snapScale = canvas.PixelScale(), canvas.SnapScale()
	state.titlebarLeading, state.titlebarTrailing = canvas.TitlebarInsets()
	// Motty keeps one central click handler. The event pass of a click names its
	// target here; the handler runs once this paint has returned, outside it,
	// because it may open a native dialog or block. The repaint that follows
	// shows the result. Asking also makes the runtime deliver clicks at all.
	if id, ok := canvas.ClickTarget(); ok {
		canvas.AfterPaint(func() { state.Click(id) })
	}
	defer state.claimDesktopFocus(canvas)
	state.refreshOutputAlerts(canvas)
	state.syncVisible()
	state.syncDocumentTabs()
	state.rebuildFileTabOptions()
	state.reveal.beginPaint()
	state.chrome.flags.used, state.chrome.flags.stopCount = 0, 0
	state.toolbarDock.count = 0
	state.toolbarDock.zones = [len(toolbarDockZones)]gfx.Rect{}
	state.toolbarDock.bottomViewports = [2]gfx.Rect{}
	state.toolbarDock.sideViewports = [4]gfx.Rect{}
	state.contextRect = gfx.Rect{}
	state.monitorRect = gfx.Rect{}
	state.hostsBounds, state.chrome.hostList = gfx.Rect{}, gfx.Rect{}
	state.verticalTabs.bounds, state.verticalTabs.slot = gfx.Rect{}, ui.Box{}
	// slotRect is not cleared: it is the navigation rail's list rectangle from
	// the previous paint, and the next declaration of that list needs it for the
	// page-coordinate geometry an overlay would otherwise have provided.
	// A dialog or menu that opened during an earlier event owns the pointer; the
	// drag has no release left to finish, so let it go as Escape does. The host
	// grid's page drag and the drag overlays below menus are cancelled the same
	// way.
	state.reconcileDragHosts()
	state.devBeginPaint()
	state.fileManagerRect = gfx.Rect{}
	state.documentTabRect = gfx.Rect{}
	if state.activeSection != sectionSettings || state.settingsCategory != settingsTerminal {
		state.localShellMenu.open = false
	}
	if state.tabInlineActive() {
		if _, ok := state.workspaceTab(state.tabInline.workspace); !ok {
			// The workspace left while its name was being typed; the edit has
			// nothing left to name.
			state.tabInline = tabInline{}
		}
	}
	if !state.sidePanelDetached(sidePanelAssistant) {
		state.ai.panel.targetBounds = gfx.Rect{}
		state.aiPanelBeginPaint()
	}
	if state.noteSidebarFocusBack && state.activeSection == sectionTerminal {
		state.noteSidebarFocusBack = false
		canvas.RequestFocus(state.activeTerminalFocusHit())
	}
	// A click that acted on the terminal (a quick-command chip, say) asks for
	// the keyboard back here: it has no editable result of its own to keep it.
	if !state.pendingFocus.IsZero() {
		// A dialog opened by the same click (a quick command with variables)
		// asks for its first field; let it keep the keyboard. The request is
		// dropped either way so a later paint does not steal it back.
		// Focus handoff applies on terminal pages and when the hosts page
		// quick-connect controls return keyboard focus to the hosts search box.
		if state.modal == modalNone && !state.tabInlineActive() && (state.terminalPage() || (state.pendingFocus == hitSearch && state.paintsHostsPage())) {
			canvas.RequestFocusOnce(state.pendingFocus)
		}
		state.pendingFocus = gfx.ID{}
	}
	// A window with no session opens on the hosts page, where the one thing to
	// type is the connection the search box names: the keyboard starts there,
	// not on nothing. It is asked once, as the window opens; a click, a dialog
	// or a session decides focus from then on.
	if !state.hostsSearchFocusDone {
		state.hostsSearchFocusDone = true
		if len(state.sessions) == 0 && state.paintsHostsPage() {
			canvas.RequestFocus(hitSearch)
		}
	}
	// A panel closed from inside itself returns the keyboard to the terminal it
	// covered. The request is made once: a later click decides focus again.
	if state.ai.panel.focusBack && !state.aiPanelVisible() {
		state.ai.panel.focusBack = false
		canvas.RequestFocus(state.activeTerminalFocusHit())
	}
	// A running dashboard keeps sampling on every page, but only the page it is
	// on needs the repaint each sample triggers.
	state.dashboard.visible.Store(state.activeSection == sectionDashboard)
	// The terminal layout follows the window and the font; remember what it
	// was painted with so a resize can work out the rows and columns.
	state.viewport = size
	state.measureTerminalCell(canvas)
	state.measureCommandPins(canvas, size)
	state.measureCommandRows(canvas)
	state.syncComposerHeight(canvas, size)
	state.requestPasteFrames(canvas)
	if session := state.fullscreenDesktop(); session != nil {
		state.beginMenus()
		state.hostDetail.beginPaint()
		bounds := gfx.Rect{Width: size.Width, Height: size.Height}
		state.windowPage().Draw(canvas, bounds, state.declareShell)
		state.paintDesktopDetails(canvas, session, bounds)
		state.endMenus()
		state.transfers.recordHoverPointer(canvas)
		// The transfer tooltip is replaced by its hover preview. Keep the hit's
		// Hint for assistive technology, but never paint a second label over it.
		if canvas.Hovered() != hitTransferCenter && !state.hostDetail.suppressesTooltip() {
			state.tooltip.Paint(canvas, state.Theme(), state.windowRect(), components.TooltipOptions{Layer: tooltipLayer, SideOffset: tooltipGap, SideOf: tooltipSide}, components.HoverTooltipDelay)
		}
		state.fileNotices.paintAt(canvas, state.Theme(), state.windowRect(), state.toastPlacement.position())
		return
	}
	// The shell normally paints one opaque root. A terminal can instead show
	// the desktop or a picture through its own ground; give the bar its own fill.
	picture := state.paintBackground(canvas, size)
	terminal := state.terminalPage()
	fileManager := state.activeSFTPWindow() != nil
	documentTab := state.activeDocumentTabWindow() != nil
	fullPage := terminal || fileManager || documentTab
	chrome := &state.chrome
	borderless := state.borderlessActive()
	var geometry barGeometry
	var scroll float32
	if !borderless || state.borderlessBarVisible() || state.settingsTabBarShown() {
		geometry = state.windowBarGeometry(canvas, size.Width)
		scroll = state.layoutWindowBarTabs(geometry, terminal)
	} else {
		chrome.bar = windowBar{tabs: chrome.bar.tabs[:0]}
		state.tabStrip.area, state.fileTabStrip.area = gfx.Rect{}, gfx.Rect{}
		state.windowBarScroll = windowBarScroll{}
	}
	// The section and assistant are sibling cards, separated by the same margin
	// the cards keep from the window's edges. The assistant stands on the edge it
	// is docked to (dock_plan.go).
	section := state.aiSection(size)
	cardRight, cardAssistant, cardBottom := section.right, section.left, section.bottom
	if state.sectionFullBleed() {
		cardRight, cardBottom = 0, 0
	}
	cardRight += state.toolbarDockSideReserveFor(false, false)
	chrome.workspaceSlot, chrome.lockup = ui.Box{}, ui.Box{}
	chrome.shellBackdrop = picture || (terminal && state.desktopTransparency() > 0)
	chrome.shellHeight = size.Height
	chrome.shellGeometry = geometry
	chrome.shellScroll = scroll
	chrome.shellFullPage = fullPage
	chrome.shellCardRight = cardRight
	chrome.shellCardAssistant = cardAssistant
	chrome.shellCardBottom = cardBottom
	state.paintShell(canvas, size, terminal, fileManager, documentTab, borderless)
	// A preference sync can hide the focused panel in another window.
	if enteringBorderless && borderless && state.modal == modalNone && canvas.FocusOnce().IsZero() && !canvas.Focused().IsZero() {
		if _, visible := canvas.HitBounds(canvas.Focused()); !visible {
			canvas.RequestFocusOnce(state.activeTerminalFocusHit())
		}
	}
}

func (state *State) layoutWindowBarTabs(geometry barGeometry, terminal bool) float32 {
	activeIndex := -1
	if active, ok := state.activeWindowTab(); ok {
		activeIndex = state.windowTabIndex(active)
	}
	scroll := float32(0)
	if state.windowTabOrientation() == tabsHorizontal {
		count := state.windowTabCount()
		scroll = state.tabStrip.layoutIndex(geometry.area, geometry.contentWidth(count), count, activeIndex, geometry.tabWidth+barGap, geometry.tabWidth, geometry.layoutWidths)
	} else if state.fileTabCount() > 0 {
		fileTabs := state.fileTabCount()
		scroll = state.fileTabStrip.layoutIndex(geometry.area, float32(fileTabs)*(geometry.tabWidth+barGap), fileTabs, activeIndex-len(state.workspaceTabs), geometry.tabWidth+barGap, geometry.tabWidth, nil)
	} else {
		state.fileTabStrip.area = gfx.Rect{}
		state.fileTabStrip.max = 0
		state.fileTabStrip.offset = 0
		if !terminal {
			state.tabStrip.area = gfx.Rect{}
		}
	}
	return scroll
}

func (state *State) paintShell(canvas *gfx.Canvas, size gfx.Size, terminal, fileManager, documentTab, borderless bool) {
	chrome := &state.chrome
	// The files panel is declared in the page and asks for its More menu as it
	// paints, so the menu lifecycle starts before the page. The embedded file
	// header also paints a popup: starting before workspace content keeps its
	// scroll/focus state.
	state.beginMenus()
	state.beginHostsPaint()
	state.hostDetail.beginPaint()
	state.windowPage().Draw(canvas, gfx.Rect{Width: size.Width, Height: size.Height}, state.declareShell)
	if state.verticalTabs.slot != (ui.Box{}) {
		state.verticalTabs.slotRect = state.verticalTabs.slot.Rect()
	}
	workspaceSlot := chrome.workspaceSlot
	if chrome.shellGeometry.valid {
		if borderless {
			canvas.PushLayer(uint16(ui.LayerPaneChrome))
		}
		state.paintWindowBarParts(canvas, chrome.shellGeometry.area)
		state.paintWindowBarScrollbar(canvas)
		if borderless {
			canvas.PopLayer()
			bounds, ok := canvas.HitBounds(canvas.FocusVisible())
			keyboard := ok && bounds.Bottom() <= windowBarHeight
			if state.borderless.keyboard && !keyboard {
				canvas.RequestFrameIn(time.Millisecond)
			}
			state.borderless.keyboard = keyboard
		}
	}
	if chrome.lockup != (ui.Box{}) {
		state.paintLockup(canvas, chrome.lockup.Rect())
	}

	if terminal {
		state.paintWorkspacePanes(canvas, size)
		state.paintWorkspaceSideRail(canvas, size)
		// Assistant popovers may intentionally extend to the window edge; paint
		// the rail first so they can remain above it and nothing is clipped.
		state.paintAIPanel(canvas, size)
	} else if fileManager {
		state.paintSFTPTab(canvas, state.fileManagerPixelBounds(size))
		state.paintAIPanel(canvas, size)
	} else if documentTab {
		state.paintDocumentTab(canvas, state.fileManagerPixelBounds(size))
		state.paintAIPanel(canvas, size)
	} else {
		workspace := workspaceSlot.Rect().Inset(gfx.All(workspaceBorder))
		canvas.Clip(workspace)
		if !state.devPaintPage(canvas, workspace) {
			switch state.activeSection {
			case sectionSettings:
				state.paintSettingsDetails(canvas)
			default:
				// The other catalog sections are painted by their own
				// declarations in the page; only the hosts page is left for the
				// window to paint here.
				if state.paintsHostsPage() {
					state.paintHostsWorkspace(canvas, workspace)
				}
			}
		}
		canvas.Unclip()
		state.paintAIPanel(canvas, size)
	}
	if !terminal {
		state.paintToolbarDockSide(canvas, size)
	}
	if !borderless {
		state.paintToolbarDockBottom(canvas)
	}
	viewport := state.windowRect()
	if !state.sidePanelDetached(sidePanelAssistant) {
		state.paintAITargetSelect(canvas, aiTargetSelectFrame{
			window: viewport,
			area:   gfx.Rect{Y: windowBarHeight, Width: state.viewport.Width, Height: max(state.viewport.Height-windowBarHeight, 0)},
			drawer: !state.aiDocked(state.deck.ActiveWorkspace(), state.viewport),
		}, &state.popups)
	}
	state.settleFindPreferences(canvas)
	state.paintQueuedSFTPHeaderMenu(canvas)
	state.paintHostMenus(canvas, viewport)
	state.endMenus()
	state.recordTransferDetailAnchors(canvas)
	state.requestReconnectFrames(canvas)
	state.requestAutofillFrames(canvas)
	state.requestTriggerFrames(canvas)
	state.requestLoginCommandFrames(canvas)
	state.requestInjectionFrames(canvas)
	state.requestIdleKeepAliveFrames(canvas)
	state.paintLocalProxyFocus(canvas)
	state.transfers.recordHoverPointer(canvas)
	// Last, so a tooltip is never covered by what it describes.
	sftpTooltipActive := state.activeSection == sectionSFTP && state.sftpWorkspace != nil &&
		state.sftpTooltipHitInside(canvas, state.fileManagerPixelBounds(size))
	if _, formatting := canvas.Hovered().In(hitNoteFormats); !formatting && canvas.Hovered() != hitTransferCenter && !sftpTooltipActive && !state.hostDetail.suppressesTooltip() {
		state.tooltip.Paint(canvas, state.Theme(), viewport, components.TooltipOptions{Layer: tooltipLayer, SideOffset: tooltipGap, SideOf: tooltipSide}, components.HoverTooltipDelay)
	}
	state.fileNotices.paintAt(canvas, state.Theme(), gfx.Rect{Y: windowBarHeight, Width: size.Width, Height: max(size.Height-windowBarHeight, 0)}, state.toastPlacement.position())
	if !state.workspaceTemplateFocusPending.IsZero() {
		if state.activeSection == sectionWorkspaces && state.modal == modalNone {
			canvas.RequestFocus(state.workspaceTemplateFocusPending)
		}
		state.workspaceTemplateFocusPending = gfx.ID{}
	}
}

// windowRect is the whole window as last painted: the viewport a popup gives
// its Viva component so a press anywhere outside it dismisses it.
func (state *State) windowRect() gfx.Rect {
	if state.noteTarget != nil && state.noteTarget.windowView {
		return state.noteTarget.viewport
	}
	return gfx.Rect{Width: state.viewport.Width, Height: state.viewport.Height}
}

// fileManagerPixelBounds reserves the same side rail and assistant card that
// ordinary sections use. The file manager remains a main-window tab, but it no
// longer paints underneath controls that must receive input.
func (state *State) fileManagerPixelBounds(size gfx.Size) gfx.Rect {
	left := float32(0)
	if state.verticalTabsInRail() {
		left = state.verticalTabsReserve(size)
	}
	section := state.aiSection(size)
	right := section.right
	left += section.left
	left += state.toolbarDockSideReserveFor(true, false)
	right += state.toolbarDockSideReserveFor(false, false)
	return gfx.Rect{
		X: left, Y: windowBarHeight,
		Width:  max(size.Width-left-right, 0),
		Height: max(size.Height-windowBarHeight-state.toolbarDockBottomReserve(false)-(section.bottom-sectionCardMargin), 0),
	}
}

// sectionCardLeft is the width to the left of the section card inside the
// toolbar dock reserve: the navigation rail when shown, or the outer card
// margin when the rail is hidden.
func (state *State) sectionCardLeft() float32 {
	if rail := state.navigationRailWidth(); rail > 0 {
		return rail
	}
	return sectionCardMargin
}

// Settings can meet the window edges when the navigation rail is visible and
// the assistant is closed.
func (state *State) sectionFullBleed() bool {
	return state.activeSection == sectionSettings && state.navigationRailShown() && !state.aiPanelVisible()
}

// sectionCardBottom is the margin under the section card.
func (state *State) sectionCardBottom() float32 {
	if state.chrome.shellCardBottom > 0 || state.sectionFullBleed() {
		return state.chrome.shellCardBottom
	}
	return sectionCardMargin
}

// tooltipGap is the space between a control and the tooltip that names it. The
// framework default (4px) sits too close to the small icon buttons of the bars.
const tooltipGap = float32(10)

// Window-bar metrics. The bar leaves what the platform keeps of the strip's two
// ends (the canvas's TitlebarInsets: macOS's traffic lights, or the buttons Viva draws on
// Windows and Linux) and starts barMargin inside what is left.
const (
	barButtonSize = float32(28) // the square hit area of a window-bar button
	barMargin     = float32(12)
	barTabHeight  = float32(28)
	// barTabReach is how far a horizontal tab's click region extends above and
	// below its painted body: the rest of the bar's height. The body floats in the
	// bar, and the strip above it must still switch tabs when the pointer is thrown
	// against the window's top edge (Fitts's law), as in Chrome and Edge.
	barTabReach = (TitlebarHeight - barTabHeight) / 2
	barGap      = float32(4)
	// barDragGap is the extra empty strip the horizontal tab room keeps after
	// the new-tab button for moving the window. The bar is the custom
	// titlebar's move region, and once the full-height tab hit regions fill it
	// they leave only barGap between them.
	barDragGap = float32(28)
	barTabMin  = float32(96)
	barTabMax  = float32(170)
	// tabCloseQuiet limits the part of the spacer immediately before Close
	// where the hover tooltip stays hidden.
	tabCloseQuiet = float32(10)
)

// tabGlideMotion is how a horizontal tab slides to the place its neighbours'
// closing, adding or reordering gave it: quick and without bounce, so the tab
// under the pointer never overshoots it.
var tabGlideMotion = gfx.SpringMotion(220*time.Millisecond, 0)

// rowGlideMotion is how list rows slide to the place a reorder, a move to another
// group, an add or a delete gave them.
var rowGlideMotion = gfx.SpringMotion(220*time.Millisecond, 0)

// windowBar keeps the places the window bar's own painters need once it is laid
// out: the assistant's button, the room the active session's name is drawn in,
// and, for each tab, where its system and its light go.
type windowBar struct {
	assistant       ui.Box
	transfers       ui.Box
	broadcast       ui.Box
	pinnedSFTP      ui.Box
	pinnedSFTPClose ui.Box
	tabPicker       ui.Box
	title           ui.Box
	titleLabel      string
	tabs            []barTab
	tooltipQuietTab gfx.ID
}

type barTab struct {
	badge, light, spacer ui.Box
	box                  ui.Box // the tab's place, for a file drag looking for a target
	keepLabelEnd         bool
	foreground           gfx.Color
	title                ui.Box
	output               outputAlertKind
	program              programAlertKind
	label                string
	number               string // the tab's number, empty for a tab no number key reaches
	workspace            layoutcore.WorkspaceInfo
	fileSession          uint32
	// settings marks the settings page's tab, which has no session or workspace.
	settings     bool
	document     bool
	documentNote bool
	id, closeID  gfx.ID
	background   gfx.Color
	// base is the fill before tint colours it; the alert title is backed by it
	// so its ink keeps the contrast it has on an uncoloured tab. tint is the
	// tab colour, empty when the tab has none.
	base    gfx.Color
	tint    string
	compact bool
	// glided marks a tab that slides to a new place; glideScroll is how far the
	// strip is scrolled, which is not a move.
	glided      bool
	glideScroll gfx.Point
}

// barGeometry is what a first pass over the window bar says about its tabs: the
// room they and the new-tab button share (area), the row they clip to, and how
// wide each is. It depends on the window's width, the number of tabs and the
// window entries the user shows, so it is kept until one of them changes.
type barGeometry struct {
	width             float32
	tabCount          int
	showTabPicker     bool
	pinnedSFTPVisible bool
	compactSFTP       bool
	pinnedSFTPCount   int
	barButtons        int
	leftButtons       int
	broadcastLabel    string
	locked            bool
	numbers           bool
	orientation       tabOrientation
	leading, trailing float32
	padLeft, padRight float32
	valid             bool
	area, row         gfx.Rect
	tabWidth          float32
	// tabWidths holds each adaptive tab's requested content width and is part of
	// the key a geometry rebuild compares against; it is nil for uniform tabs,
	// which all ask for the same maximum. layoutWidths is what the probe settled
	// on once it shared the room among the tabs, and is what the tabs are drawn at
	// and the strip scrolls by.
	tabWidths    []float32
	widthMode    horizontalTabWidthMode
	layoutWidths []float32
}

func windowTabMinWidth(geometry barGeometry) float32 {
	minimum := barTabMin
	if geometry.locked {
		minimum += 18
	}
	if geometry.numbers {
		minimum += tabNumberMinExtra
	}
	return minimum
}

func (geometry barGeometry) widthAt(index int) float32 {
	if index >= 0 && index < len(geometry.layoutWidths) {
		return geometry.layoutWidths[index]
	}
	return geometry.tabWidth
}

func (geometry barGeometry) startAt(slot int) float32 {
	if len(geometry.layoutWidths) == 0 {
		return float32(slot) * (geometry.tabWidth + barGap)
	}
	start := float32(0)
	for index := 0; index < min(slot, len(geometry.layoutWidths)); index++ {
		start += geometry.layoutWidths[index] + barGap
	}
	return start
}

func (geometry barGeometry) contentWidth(count int) float32 {
	if len(geometry.layoutWidths) == 0 {
		return float32(count) * (geometry.tabWidth + barGap)
	}
	return geometry.startAt(count)
}

func horizontalTabContentWidth(canvas *gfx.Canvas, label, number string, locked, light, icons bool, maximum float32) float32 {
	// Border, horizontal padding, badge and its gap, and the close button. The
	// badge and its gap are left out when the tab icons are hidden.
	natural := canvas.TextWidthWeight(label, metrics.FontSizeS, gfx.WeightMedium) + 2 + 4 + 20 + 3
	if icons {
		natural += 20 + 7
	}
	minimum := barTabMin
	if light {
		natural += 9 + 7
	}
	if locked {
		natural += 13 + 5
		minimum += 18
	}
	if number != "" {
		natural += canvas.TextWidthWeight(number, metrics.FontSizeS, gfx.WeightMedium) + tabNumberGap
		minimum += tabNumberMinExtra
	}
	return min(maximum, max(natural, minimum))
}

// windowTabRequestedWidths returns each horizontal tab's requested width. In the
// adaptive mode (the default) it is the tab's content width, clamped to the
// configured maximum and the minimum a tab needs for its chrome; in the uniform
// mode it is nil, so the probe asks every tab for the same maximum width. The
// probe then shares the room among them and the settled widths become
// geometry.layoutWidths. The buffer is kept on chrome so a repaint measures text
// but allocates nothing.
func (state *State) windowTabRequestedWidths(canvas *gfx.Canvas) []float32 {
	if state.windowTabOrientation() != tabsHorizontal || state.horizontalTabWidthMode == tabWidthUniform {
		return nil
	}
	count := state.windowTabCount()
	buf := state.chrome.tabWidthsScratch[:0]
	if cap(buf) < count {
		buf = make([]float32, 0, count)
	}
	maximum := state.horizontalTabMaxWidth()
	for index := 0; index < count; index++ {
		tab, _ := state.windowTabAt(index)
		label, number := "", ""
		locked, light := false, true
		if state.tabNumbers {
			number = tabNumber(index + 1)
		}
		switch tab.kind {
		case windowTabWorkspace:
			for _, workspace := range state.workspaceTabs {
				if uint32(workspace.ID) == tab.id {
					label, locked = state.tabLabel(workspace), workspace.Locked
					break
				}
			}
		case windowTabDocument:
			if doc := state.documentTabByID(tab.id); doc != nil {
				label, light = state.documentTabTitle(doc), false
			}
		case windowTabSettings:
			label, light = state.messages.NavSettings, false
		}
		buf = append(buf, horizontalTabContentWidth(canvas, label, number, locked, light, !state.tabIconsHidden, maximum))
	}
	state.chrome.tabWidthsScratch = buf
	return buf
}

// windowPage is the page the workbench window declares its shell in. Paint draws
// it; WindowConfig gives it the window's input.
func (state *State) windowPage() *ui.Page {
	chrome := &state.chrome
	if chrome.windowPage == nil {
		page := ui.PageConfig{
			Tree: &tree, Root: shellPageRoot, Theme: &state.theme, EditMenu: &state.editMenu, View: state.declareWorkbenchPage,
			OnRetry:       state.retryWindowPage,
			ScrollbarSize: catalogBarGutter, Styles: &ui.Styles{Switch: state.switchLook},
		}
		if browserPlatform() {
			page.OnClipboardError = func(err error) {
				state.showActionFailure(state.noteText("Clipboard", "剪贴板", "Буфер обмена"), err, state.messages.ActionFeedback.WebClipboardFailed)
			}
		}
		chrome.windowPage = ui.NewPage(page)
	}
	return chrome.windowPage
}

// retryWindowPage resets per-paint scratch that the shell mutates during a
// declaration pass before Viva rewinds and declares the page again (for
// example when a virtualized List measures off-screen rows at new heights).
func (state *State) retryWindowPage() {
	state.chrome.workspaceSlot, state.chrome.lockup = ui.Box{}, ui.Box{}
	if !state.sidePanelDetached(sidePanelAssistant) {
		state.ai.panel.targetBounds = gfx.Rect{}
		state.aiPanelBeginPaint()
	}
	state.beginMenus()
}

// CanvasConfig attaches Viva's page routes and clipboard to the workbench's
// own painter. Both the native window and the browser host use this page.
func (state *State) CanvasConfig(base app.Config) app.Config {
	config := desktop.Configure(state.windowPage(), base)
	config.Paint = base.Paint
	return config
}

// WindowConfig returns base with the workbench page routing the shell's own
// controls: its dialogs, choices, fields, lists and the assistant's menus take
// their keys, pointer, wheel and text before the application's handlers. The
// window's Paint stays its own, because it also paints the panes, the docks and
// the bodies the page only lays out.
func (state *State) WindowConfig(base app.Config) app.Config {
	config := state.CanvasConfig(base)
	config.WindowChrome = state.windowChrome
	if state.options.TerminalTransparency {
		if state.options.DynamicWindowTransparency {
			config.WindowTransparency = func() bool {
				return state.terminalTransparency.Value > 0 && state.terminalPage()
			}
		} else {
			// These platforms need the alpha surface at window creation.
			config.Transparent = true
			config.ClearColor = app.Color{}
		}
		config.OnTransparentChange = func(active bool) {
			if state.windowComposited.Swap(active) != active && state.options.Invalidate != nil {
				state.options.Invalidate()
			}
		}
		if state.options.WindowBlur {
			// Read on the window thread after each paint. The blur exists only
			// where the desktop is already visible through the window.
			config.WindowBlur = func() app.BlurStyle {
				radius := 0
				if state.desktopTransparency() > 0 && state.terminalBlur.Value > 0 {
					radius = int(state.terminalBlur.Value)
				}
				return app.BlurStyle{Radius: radius, Dark: state.pal.dark}
			}
		}
	}
	state.configureTerminalMenuKeys(&config)
	// The assistant owns the wheel over its own panel: its lists keep their
	// offsets in the page, but a modal dialog must still keep them still, which
	// the page's generic scroll-area routing does not know. Everything else the
	// event reaches goes on to the page as before.
	config.OnScroll = state.scrollWindow
	config.OnActivate = func() {
		// A locked window the user came back to asks for the system
		// verification now, before anything else the activation refreshes.
		state.appLockWindowActivated()
		// The native menu bar is shared by all windows. Even an unchanged
		// menu must install this window's actions when it regains focus.
		state.menuBarInactive = false
		state.menuBarSig = ""
		state.syncMenuBar()
		// Another application may have toggled a lock key while this window had
		// no keyboard; the remote desktop that has it again is told what this
		// keyboard types now.
		state.syncDesktopLockKeys()
		if base.OnActivate != nil {
			base.OnActivate()
		}
		state.windowInactive = false
		state.activateFileClipboard()
		state.syncTerminalFocus()
		if w := state.activeSFTPWindow(); w != nil && state.modal == modalNone {
			w.activate()
		}
	}
	deactivate := config.OnDeactivate
	config.OnDeactivate = func() gfx.EventResult {
		state.cancelCtrlCArm()
		state.tabHover = windowTabHover{}
		state.borderless.over, state.borderless.due = false, 0
		state.appLockWindowDeactivated()
		state.setMenuBarTerminalInput(false)
		state.menuBarInactive = true
		state.windowInactive = true
		for i := range state.sessions {
			if view := state.sessions[i].desk; view != nil {
				state.syncDesktopSharing(view)
			}
		}
		state.syncTerminalFocus()
		state.discardBlurredStartupText(gfx.ID{})
		if deactivate != nil {
			return deactivate()
		}
		return gfx.EventResult{}
	}
	focusLost := config.OnFocusLost
	config.OnFocusLost = func() gfx.EventResult {
		state.cancelCtrlCArm()
		if focusLost != nil {
			return focusLost()
		}
		return gfx.EventResult{}
	}
	// A lock may arrive between the previous paint and the next input. Do not
	// let a stale business control in the page consume that event before the
	// workbench handler can check the profile lock.
	key, shortcut, pointer, input := config.OnKey, config.OnShortcut, config.OnPointer, config.TextInput
	config.OnKey = func(event gfx.KeyEvent) gfx.EventResult {
		state.observeCtrlCKey(event)
		if state.modal == modalAppLock && state.appLockBusy() {
			return gfx.EventResult{Handled: true}
		}
		if state.appAccessBlocked() && (!event.Target.IsZero() && !appLockOwns(event.Target)) {
			return gfx.EventResult{Handled: true}
		}
		if state.appLocked() && event.Target.IsZero() {
			result := state.appLockKey(event)
			result.Handled = true
			return result
		}
		result := key(event)
		if state.appAccessBlocked() {
			result.Handled = true
		}
		return result
	}
	config.OnShortcut = func(event gfx.KeyEvent) gfx.EventResult {
		state.observeCtrlCKey(event)
		if state.appAccessBlocked() || state.modal == modalAppLock {
			return state.Shortcut(event)
		}
		return shortcut(event)
	}
	config.OnPointer = func(event gfx.PointerEvent) gfx.EventResult {
		if event.Kind == gfx.PointerDown {
			state.cancelCtrlCArm()
		}
		if state.modal == modalAppLock && state.appLockBusy() {
			return gfx.EventResult{Handled: true}
		}
		if state.appAccessBlocked() && !appLockOwns(event.Target) {
			// Viva runs its window buttons after OnPointer. Leave the trailing
			// titlebar inset unhandled without routing it to the workbench page.
			buttons := gfx.Rect{
				X: event.Viewport.Width - state.titlebarTrailing, Width: state.titlebarTrailing, Height: windowBarHeight,
			}
			return gfx.EventResult{Handled: !pointInRect(event.X, event.Y, buttons)}
		}
		result := pointer(event)
		result.Repaint = state.trackBorderlessBar(event) || result.Repaint
		return result
	}
	config.TextInput = func(context app.TextInputContext) *app.TextInput {
		state.discardBlurredStartupText(context.ID)
		if (state.appAccessBlocked() || state.modal == modalAppLock) && state.appLockEditor(context.ID) == nil {
			return nil
		}
		resolved := input(context)
		if context.ID == hitSettingsSSHDefaultUsername && resolved != nil && resolved.Editor != nil {
			return state.sshDefaultUsernameInput(resolved)
		}
		if context.ID == hitSettingsContainerShellCommand && resolved != nil && resolved.Editor != nil {
			return state.containerShellCommandInput(resolved)
		}
		return resolved
	}
	return config
}

// scrollWindow gives the wheel to the assistant's panel first, then to the
// page's other scroll areas and the window's own handlers. A modal dialog owns
// the wheel over its backdrop: the panel keeps still behind it, as it did when
// its list was painted by hand and the window's own handler saw the event first.
func (state *State) scrollWindow(event gfx.ScrollEvent) gfx.EventResult {
	state.cancelCtrlCArm()
	state.tabHover = windowTabHover{}
	if state.appAccessBlocked() {
		return gfx.EventResult{Handled: true}
	}
	if state.hostGroupMenu || state.snippetGroupPickerOpen() {
		// Route hand-painted controls before the page can scroll behind them.
		return state.Scroll(event)
	}
	if state.tabPickerOpen || state.aiMenuShown() || state.ai.panel.contextMenu.open {
		// An open tab or assistant menu is the page's popup and owns the wheel; its own
		// scroll route (and its backdrop) decide where the event goes.
		return state.windowPage().RouteWheel(event)
	}
	// A window dialog owns the wheel over its backdrop. Ask the window's own
	// handler before the page: the page hands the wheel to the scroll area,
	// table or list under the pointer first, and those lie behind the dialog
	// too, so the page would scroll them out from under it. It also comes
	// before the assistant's panel: a dialog is centred in the window and can
	// lie over the panel, and the wheel there is the dialog's, not the panel's
	// to swallow.
	if state.modal != modalNone {
		if state.modal == modalProxyBatchAssociate {
			// The jump picker's open list and the candidates are the page's.
			result := state.windowPage().RouteWheel(event)
			result.Handled = true
			return result
		}
		return state.Scroll(event)
	}
	// An open file dialog, monitor process details dialog, or docked remote-tool
	// sub-dialog/menu owns the wheel over its backdrop. Nothing behind it may scroll.
	if state.sftpFileDialogOpen() || state.monitorProcessDetailsOpen() || state.remoteToolPanelOverlayOpenActive() {
		if state.remoteToolPanelOverlayOpenActive() {
			if result, handled := state.remoteToolPanelScroll(event); handled {
				return result
			}
		}
		result := state.windowPage().RouteWheel(event)
		result.Handled = true
		return result
	}
	// A page overlay owns the wheel over its own panel before the hand-painted
	// panels below run: they overlap the transfer center and page popovers, and
	// the page knows which panel is on top and what it can scroll.
	if result, handled := state.windowPage().RouteOverlayWheel(event); handled {
		return result
	}
	if event.Y < windowBarHeight && state.borderlessActive() && state.borderlessBarVisible() {
		result, _ := state.tabStrip.scroll(event)
		result.Handled = true
		return result
	}
	panel := &state.ai.panel
	if panel.rect.Width > 0 && pointInRect(event.X, event.Y, panel.rect) && state.aiBackgroundScrollBlocked() {
		return gfx.EventResult{Handled: true}
	}
	if result, handled := state.aiPanelScroll(event); handled {
		return result
	}
	// The notes panel's preview is an overlay of the panes: its scroll area is
	// laid out outside the page's flow, so the wheel is applied here to keep it
	// where the pointer is.
	if state.noteSidebarVisible() {
		if result, handled := state.noteSidebarWheel(event); handled {
			return result
		}
	}
	if result, handled := state.sftpTabScroll(event); handled {
		return result
	}
	return state.windowPage().Wheel(event)
}

// aiBackgroundScrollBlocked reports whether a dialog that holds the wheel is
// open over the assistant.
func (state *State) aiBackgroundScrollBlocked() bool {
	return state.modal != modalNone || state.monitorProcessDetailsOpen() ||
		state.remoteToolPanelOverlayOpenActive() ||
		state.knownHosts.action != knownHostsActionNone ||
		(state.aiSettingsVisible() && state.ai.cfg.dialog != aiDialogNone)
}

// windowFrameColor is the surface of the chrome around the panes: the window
// bar, the side rails and the strip below. A full-page pane fills the window,
// so the chrome there takes the workspace surface it frames, as the panes do;
// the shell around a workspace card stays a step away from the card.
func (state *State) windowFrameColor() gfx.Color {
	if state.chrome.shellFullPage {
		return state.applicationGround(state.pal.workspace)
	}
	if state.sectionFullBleed() && state.pal.dark && !state.pal.customApplicationColors && !state.pal.fromTerminalScheme {
		return state.applicationGround(gfx.RGB(21, 24, 29))
	}
	return state.applicationGround(state.pal.shell)
}

// windowBarLeftPad keeps the bar's first control centred over the left side
// rail's column, as windowBarRightPad does at the other end, so the home button
// and the tools under it read as one line. Where the platform draws the window
// buttons at the start of the strip (macOS's traffic lights) their inset owns
// the space and the bar keeps its own margin.
func (state *State) windowBarLeftPad() float32 {
	if state.borderlessActive() {
		return barMargin
	}
	leading, _ := state.windowTitlebarInsets()
	centred := state.terminalToolbarMetrics().railExtent/2 - barButtonSize/2
	if centred <= leading {
		return leading + barMargin
	}
	return centred
}

// windowBarRightPad keeps the bar's last control centred over the side rail's
// column, where that rail puts its tools. The rail comes and goes with the
// session, so the pad follows the toolbar size rather than the rail itself:
// connecting must not shift the bar's right end sideways. Where the platform
// draws the window controls in the corner, their inset owns the space and the
// bar keeps its own margin; the rail is left where it is.
func (state *State) windowBarRightPad() float32 {
	if state.borderlessActive() {
		return barMargin
	}
	_, trailing := state.windowTitlebarInsets()
	centred := state.terminalToolbarMetrics().railExtent/2 - barButtonSize/2
	if centred <= trailing {
		return trailing + barMargin
	}
	return centred
}

// declareShell declares the window's shell as a page: the bar over the body,
// and under it, unless a pane fills the window, the navigation rail beside the
// slot the sections are painted into. The inputs come from chromeLayout, kept by
// Paint before the page is declared, because the page's view takes no arguments.
func (state *State) declareShell() {
	// A fullscreen desktop is the window's one page too: it declares its bars
	// and picture area in the same page, with no shell around them.
	if session := state.fullscreenDesktop(); session != nil {
		state.declareDesktopBody(session, gfx.Rect{Width: state.viewport.Width, Height: state.viewport.Height})
		state.declareTransferProgressCards()
		state.declareAIApprovalPopup()
		state.declareDashboardDialog()
		state.declareAgentHostsDialog()
		state.declareDashboardAddMenu()
		return
	}
	chrome, pal := &state.chrome, state.pal
	fullBleed := state.sectionFullBleed()
	cardRadius := radius.surface
	if fullBleed {
		cardRadius = 0
	}
	root := ui.Column().Fill()
	if !chrome.shellBackdrop {
		root.Background(state.windowFrameColor())
	}
	root.Children(func() {
		if !state.borderlessActive() {
			state.declareWindowBar(&chrome.bar, false, chrome.shellBackdrop, chrome.shellGeometry, chrome.shellScroll)
		}
		if chrome.shellFullPage {
			if state.verticalTabsInRail() && !state.verticalTabs.autoHide {
				ui.Row().Grow(1).Shrink(1).Children(state.declareNavigation)
			}
			return
		}
		ui.Row().Grow(1).Shrink(1).MarginSides(0, 0, state.toolbarDockBottomReserve(false), 0).Children(func() {
			leftDock := state.toolbarDockSideReserveFor(true, false)
			if state.tabOrientation != tabsVertical {
				ui.Slot().Width(leftDock).Shrink(0)
			}
			if state.navigationRailShown() {
				state.declareNavigation()
			}
			if state.tabOrientation == tabsVertical {
				ui.Slot().Width(leftDock).Shrink(0)
			}
			cardLeft := float32(0)
			if !state.navigationRailShown() {
				cardLeft = sectionCardMargin
			}
			ground, edge := pal.workspace, pal.windowStroke
			if fullBleed {
				edge = pal.line
				if pal.dark && !pal.customApplicationColors && !pal.fromTerminalScheme {
					ground = gfx.RGB(25, 28, 33)
				}
			}
			if state.paintsHostsPage() && !pal.dark && !pal.customApplicationColors && !pal.fromTerminalScheme {
				ground = pal.surface
			}
			workspace := ui.Slot().Grow(1).MarginSides(0, chrome.shellCardRight, chrome.shellCardBottom, cardLeft+chrome.shellCardAssistant).
				Radius(cardRadius).Border(workspaceBorder, edge).Background(state.applicationGround(ground))
			// The hosts page is part of this page like the panes: its header is a
			// slot the window paints, and its Tree names, scrolls and routes its
			// rows here rather than in a page of its own.
			if state.paintsHostsPage() {
				workspace.Children(func() { state.declareHostsWorkspace() })
			}
			workspace.Children(func() { state.devDeclareWorkspace() })
			// The catalog sections are part of this page too: each declares its
			// body here, beside its own slots, and paints the rows and buttons it
			// lays out once the page has placed them.
			workspace.Children(func() { state.declareCatalogSection() })
			chrome.workspaceSlot = workspace
		})
		// Only Settings extends the workspace edge across the navigation rail.
		// Overlay it so the title bar and drag region keep their size.
		if state.activeSection == sectionSettings {
			ui.Divider().Absolute().Left(0).Top(windowBarHeight).FillWidth().Background(pal.line)
		}
	})
	if chrome.shellFullPage {
		if state.terminalPage() {
			state.declareWorkspacePanes()
			state.declareRemoteLogs()
			state.declareCommandComposer()
			state.declareCommandsDrawer()
			state.declareCommandPins()
			state.declareContextPanel()
			state.declareHostsPanel()
			state.declareMuxPanel()
			state.declareHistoryPanel()
			state.declareNoteSidebar()
		} else if state.activeSFTPWindow() != nil {
			// The file-manager tab is part of the page like the panes.
			state.declareSFTPTab()
		} else {
			state.declareDocumentTab()
		}
		// Only the auto-hiding sidebar needs to expand over the workspace.
		state.declareVerticalTabsOverlay()
	}
	// The connection monitor's panel is part of this page too: a drawer at
	// narrow widths, otherwise the region the panes leave beside them.
	state.declareIndependentMonitor()
	state.declareDockedRemoteToolsPanels()
	// The bottom strip and each side rail are containers of this page too, at
	// the outer bands their reserves keep free. Their tools are painted by the
	// window after the page, into the slots these declarations leave.
	if state.borderlessActive() {
		if chrome.shellGeometry.valid {
			state.declareBorderlessBar()
		}
	} else {
		state.declareToolbarDockBottom()
		state.declareToolbarDockSides()
	}
	state.declareTransferCenter()
	if !chrome.shellFullPage && state.activeSection == sectionSettings {
		state.declareSettingsWorkspace(cardRadius)
	}
	state.declareAIPanel()
	state.declareAIApprovalPopup()
	// The command palette is a dialog of the window's own page: its search field,
	// its list and its sort switch are page elements.
	state.declareCommandPalette()
	// The command-history picker is a dialog of the same page.
	// The workbench's modal dialogs are overlays of this same page.
	state.declareAIDialogs()
	state.declareCredentialDialog()
	state.declareImportSessions()
	state.declareImportAgent()
	state.declareMobaEncoding()
	state.declareFileZillaEncryption()
	state.declareSessionImportPreview()
	state.declareDevelopmentImport()
	state.declareWorkspaceDraft()
	state.declareWorkspaceSave()
	// The modal dialogs of the form family are page dialogs too: their bodies,
	// fields and buttons keep the application's identities, and the page owns
	// them.
	state.declareDialogs()
	state.declareKnownHostsDialog()
	state.declareNoteExit()
	state.declareMenus()
	// The command drawer's filter and order dropdowns are page menus too.
	state.declareCommandsMenus()
	// The dashboard's own dialog and its hosts-page add menu are page controls
	// too: they are open over whatever section asked for them.
	state.declareDashboardDialog()
	state.declareAgentHostsDialog()
	state.declareDashboardAddMenu()
	// The drag overlay is hitless and paints over the page on the drag layer.
	state.declareTabDragOverlays()
	state.declareCommandDragOverlay()
	state.declareWorkspaceFocusDragOverlay()
	state.declareWorkspaceCardDragOverlay()
	state.declareToolbarDockDragOverlay()
	state.declarePanelDockDragOverlay()
	state.declareForeignModuleDragOverlay()
	state.declareTransferProgressCards()
}

// windowBarGeometry lays the bar out once without its contents to find out how
// wide the tabs come out. Adaptive tabs (the default) ask for their title's
// content width up to the configured maximum; uniform tabs all ask for the same
// maximum. Either way the probe narrows them together toward barTabMin when the
// strip runs short.
func (state *State) windowBarGeometry(canvas *gfx.Canvas, width float32) barGeometry {
	chrome := &state.chrome
	if state.borderlessActive() {
		chrome.geometry.valid = false
	}
	leading, trailing := state.windowTitlebarInsets()
	padLeft, padRight := state.windowBarLeftPad(), state.windowBarRightPad()
	var broadcastLabel string
	if state.borderlessActive() || state.settingsTabBarShown() {
		padLeft, padRight = barMargin, barMargin
	}
	if state.broadcastOn() && state.terminalPage() && (state.borderlessActive() || !state.workspaceManaged(state.deck.ActiveWorkspace())) {
		broadcastLabel = state.activeBroadcastLabel()
	}
	state.prepareToolbarDockTop(canvas, broadcastLabel)
	buttons := state.windowBarButtons()
	leftButtons := state.toolbarDock.topLeft.visible
	tabCount := len(state.workspaceTabs) + state.documentTabCount()
	if state.settingsTabBarShown() {
		tabCount++
	}
	pinnedSFTPVisible := state.pinnedSFTPTabVisible()
	pinnedSFTPCount := state.pinnedSFTPCount()
	locked := false
	for _, tab := range state.workspaceTabs {
		locked = locked || tab.Locked
	}
	tabWidths := state.windowTabRequestedWidths(canvas)
	geometry := &chrome.geometry
	if geometry.valid && geometry.width == width && geometry.tabCount == tabCount &&
		geometry.pinnedSFTPVisible == pinnedSFTPVisible &&
		geometry.pinnedSFTPCount == pinnedSFTPCount &&
		geometry.barButtons == buttons && geometry.leftButtons == leftButtons && geometry.broadcastLabel == broadcastLabel &&
		geometry.orientation == state.windowTabOrientation() &&
		geometry.locked == locked &&
		geometry.numbers == state.tabNumbers &&
		geometry.leading == leading && geometry.trailing == trailing &&
		geometry.padLeft == padLeft && geometry.padRight == padRight &&
		geometry.widthMode == state.horizontalTabWidthMode &&
		slices.Equal(geometry.tabWidths, tabWidths) {
		return *geometry
	}
	chrome.probeInput = barGeometry{locked: locked, numbers: state.tabNumbers, broadcastLabel: broadcastLabel, tabWidths: tabWidths, widthMode: state.horizontalTabWidthMode}
	if chrome.probePage == nil {
		chrome.probePage = ui.NewPage(ui.PageConfig{Root: shellProbeRoot, Theme: &state.theme})
		chrome.probeView = state.declareProbeBar
	}
	probe := gfx.Rect{Width: width, Height: windowBarHeight}
	chrome.probePage.Draw(canvas, probe, chrome.probeView)
	// Keep the transfer icon and badge if the label would crowd the active tab.
	minimum := windowTabMinWidth(chrome.probeInput)
	if tabCount > 1 {
		minimum += 3 * barButtonSize // picker and both scroll arrows
	}
	if pinnedSFTPVisible && broadcastLabel != "" && state.borderlessActive() && chrome.probeArea.Rect().Width < minimum {
		chrome.probeInput.compactSFTP = true
		chrome.probePage.Draw(canvas, probe, chrome.probeView)
	}
	// The probe settled each tab's width after sharing the room among them; it is
	// what to draw at and scroll by. The requested widths, kept as their own copy,
	// are part of the key the next paint compares to decide whether to lay out again.
	layoutWidths := geometry.layoutWidths[:0]
	for _, probeTab := range chrome.probeTabs {
		layoutWidths = append(layoutWidths, probeTab.Rect().Width)
	}
	*geometry = barGeometry{
		width: width, tabCount: tabCount, pinnedSFTPVisible: pinnedSFTPVisible, pinnedSFTPCount: pinnedSFTPCount, barButtons: buttons, leftButtons: leftButtons, leading: leading, trailing: trailing, padLeft: padLeft, padRight: padRight, valid: true,
		locked:         locked,
		compactSFTP:    chrome.probeInput.compactSFTP,
		numbers:        state.tabNumbers,
		orientation:    state.windowTabOrientation(),
		broadcastLabel: broadcastLabel,
		area:           chrome.probeArea.Rect(), row: chrome.probeRow.Rect(), tabWidth: state.horizontalTabMaxWidth(),
		tabWidths:    append(geometry.tabWidths[:0], tabWidths...),
		widthMode:    state.horizontalTabWidthMode,
		layoutWidths: layoutWidths,
	}
	if len(chrome.probeTabs) > 0 {
		// The scalar width stays the first tab's settled width: the vertical
		// file-tab strip and the one-tab scroll steps use it as a uniform pitch,
		// and for a horizontal strip layoutWidths carries the real per-tab widths.
		geometry.tabWidth = chrome.probeTabs[0].Rect().Width
	}
	// Reserve the picker only after the probe finds overflow at the tabs'
	// minimum widths. The picker must not be what causes the overflow.
	if state.windowTabOrientation() == tabsHorizontal && tabCount > 1 && geometry.contentWidth(tabCount)-barGap > geometry.area.Width {
		geometry.showTabPicker = true
		geometry.area.Width = max(geometry.area.Width-barButtonSize, 0)
		geometry.row.Width = max(geometry.row.Width-barButtonSize, 0)
	}
	return *geometry
}

func (state *State) declareWindowTabProbe(geometry barGeometry, index int) barTab {
	// Adaptive tabs ask for their measured content width; uniform tabs fall back
	// to the configured maximum. The row narrows them together toward the minimum
	// when they do not fit, and the settled width is read back into layoutWidths.
	width := state.horizontalTabMaxWidth()
	if index >= 0 && index < len(geometry.tabWidths) {
		width = geometry.tabWidths[index]
	}
	minimum := windowTabMinWidth(geometry)
	tab := ui.Slot().Width(width).MinWidth(minimum).Height(barTabHeight).Shrink(1).MarginSides(0, barGap, 0, 0)
	state.chrome.probeTabs = append(state.chrome.probeTabs, tab)
	return barTab{}
}

// declareProbeBar declares the window bar for measurement only: no picture, no
// hits, just the places whose rectangles give the tabs their width.
func (state *State) declareProbeBar() {
	chrome := &state.chrome
	ui.Column().Fill().Children(func() {
		state.declareWindowBar(&chrome.probeBar, true, false, chrome.probeInput, 0)
	})
}

// declareWindowBar declares the strip the custom titlebar leaves for the app: the
// hosts button and one tab per session on the left, the local terminal, search,
// language, theme and settings buttons on the right. The tabs share the room left of
// the buttons; when even the narrowest do not fit they scroll under a clip, and the
// new-tab button stays at the end of that room instead of being pushed out of the
// window. With probe set only the places are declared, for windowBarGeometry.
func (state *State) declareWindowBar(bar *windowBar, probe, backdrop bool, geometry barGeometry, scroll float32) {
	m, chrome := state.messages, &state.chrome
	visibleFileTabs := state.documentTabCount() + state.settingsTabCount()
	settingsGap := state.settingsTabGap()
	settingsShown := state.settingsTabShown()
	settingsDeclared := false
	bar.tabs = bar.tabs[:0]
	bar.pinnedSFTP = ui.Box{}
	bar.pinnedSFTPClose = ui.Box{}
	bar.title = ui.Box{}
	bar.titleLabel = ""
	if probe {
		chrome.probeTabs = chrome.probeTabs[:0]
	}
	row := ui.Row().Height(windowBarHeight).PadSides(0, state.windowBarRightPad(), 0, state.windowBarLeftPad()).Items(ui.Center)
	if !probe {
		// The bar is where the window is moved from; its buttons and tabs, declared
		// after it, take their own presses.
		row.MovesWindow()
	}
	if backdrop {
		row.Background(state.windowFrameColor())
	}
	row.Children(func() {
		// The terminal-only window has no hosts page or pinned SFTP workspace.
		if !state.terminalOnly {
			if state.pinnedSFTPTabVisible() {
				state.barButton(probe, hitHome, iconHome, m.NavHosts).MarginSides(0, barGap, 0, 0)
				state.declarePinnedSFTPTab(bar, probe, geometry.compactSFTP)
			} else {
				state.barButton(probe, hitHome, iconHome, m.NavHosts).MarginSides(0, barGap+2, 0, 0)
			}
		}
		state.declareElevatedBadge()
		state.declareToolbarDockTop(probe, toolbarDockTopLeft)
		vertical := state.windowTabOrientation() == tabsVertical
		if vertical {
			if probe {
				ui.Spacer()
			} else {
				// The name is drawn after the bar is laid out, centred over the
				// workspace it names: see paintWindowBarTitle. The slot keeps the
				// height of a tab so the drawn line sits on the row's middle.
				bar.title = ui.Slot().Grow(1).Height(barTabHeight)
				bar.titleLabel = state.windowBarTitle()
			}
		}
		// The room of the tabs and the new-tab button. Adaptive tabs follow their
		// titles up to the maximum; uniform tabs all take the maximum. Either way
		// they narrow together to barTabMin when the strip runs short. The new-tab
		// button follows the last tab, or ends the room when they do not fit.
		// Horizontal tabs keep a drag strip after the new-tab button; vertical
		// tabs already leave the title slot empty for moving the window.
		tabRoomRight := barGap
		if !vertical {
			tabRoomRight += barDragGap
		}
		tabRoom := ui.Stack().Grow(1).MarginSides(0, tabRoomRight, 0, 0)
		if vertical && visibleFileTabs == 0 {
			tabRoom.Grow(0).Width(barButtonSize)
		}
		tabRoom.Children(func() {
			area := ui.Slot().Fill().MarginSides(0, barButtonSize, 0, 0)
			ui.Row().Fill().Items(ui.Center).Children(func() {
				tabs := ui.Row()
				if probe {
					chrome.probeRow = tabs
				} else {
					// As tall as the bar, so the clip that scrolls the tabs sideways does
					// not cut off the click regions that reach the bar's top edge.
					tabs.Width(geometry.row.Width).Height(windowBarHeight).Items(ui.Center).Shrink(0).Clip()
				}
				tabs.Children(func() {
					firstPending := !probe
					if settingsShown && settingsGap == 0 {
						first := float32(0)
						if firstPending {
							first, firstPending = -scroll, false
						}
						bar.tabs = append(bar.tabs, state.declareSettingsTab(probe, geometry, len(bar.tabs), first, scroll))
						settingsDeclared = true
					}
					for index := range state.workspaceTabs {
						if vertical {
							break
						}
						workspace := state.workspaceTabs[index]
						if probe {
							bar.tabs = append(bar.tabs, state.declareWindowTabProbe(geometry, len(bar.tabs)))
						} else {
							first := float32(0)
							if firstPending {
								first, firstPending = -scroll, false
							}
							number := state.windowTabIndex(windowTab{kind: windowTabWorkspace, id: uint32(workspace.ID)}) + 1
							entry := state.declareWorkspaceTab(workspace, geometry.widthAt(len(bar.tabs)), barTabHeight, first, gfx.Point{X: scroll}, false, false, number)
							bar.tabs = append(bar.tabs, entry)
						}
						if settingsShown && settingsGap == index+1 {
							bar.tabs = append(bar.tabs, state.declareSettingsTab(probe, geometry, len(bar.tabs), 0, scroll))
							settingsDeclared = true
						}
					}
					visibleFileIndex := 0
					for _, doc := range state.documentTabs {
						if doc == nil || doc.closed || !doc.inMainTab {
							continue
						}
						baseIndex := len(state.workspaceTabs) + visibleFileIndex
						visibleFileIndex++
						first := float32(0)
						if firstPending {
							first, firstPending = -scroll, false
						}
						bar.tabs = append(bar.tabs, state.declareDocumentBarTab(doc, probe, geometry, len(bar.tabs), first, scroll))
						if settingsShown && settingsGap == baseIndex+1 {
							bar.tabs = append(bar.tabs, state.declareSettingsTab(probe, geometry, len(bar.tabs), 0, scroll))
							settingsDeclared = true
						}
					}
					if settingsShown && !settingsDeclared {
						bar.tabs = append(bar.tabs, state.declareSettingsTab(probe, geometry, len(bar.tabs), 0, scroll))
					}
				})
				state.barButton(probe, hitNewTab, iconPlus, m.LabelNewTab)
				if state.terminalOnly && !probe {
					// The button starts the default shell; a secondary press picks
					// another, as on the sidebar's Local Terminal row.
					state.openLocalShellPickerOn(ui.Canvas(), hitNewTab, false)
				}
			})
			if !probe {
				// Over the tab row, as the stack's later child: the arrows take no
				// width from it, and their margin leaves the new-tab button clear.
				state.declareWindowBarTabArrows()
			}
			if probe {
				chrome.probeArea = area
			}
		})
		if geometry.showTabPicker {
			bar.tabPicker = state.barButton(false, hitWindowBarTabsList, iconChevronDown, m.TabStripList)
		}
		if geometry.broadcastLabel != "" {
			bar.broadcast = ui.Slot().Size(broadcastControlWidth(ui.Canvas(), geometry.broadcastLabel), workspaceHeaderButtonHeight).Shrink(0)
		}
		if state.borderlessActive() {
			if state.terminalOnly {
				state.barButton(probe, hitTerminalOnlyToggle, iconSquareTerminal, m.SettingsInterfaceTerminalOnlyOff)
			}
			icon, hint := iconPin, m.Desktop.FullscreenBarPin
			if state.borderless.pinned {
				icon, hint = iconPinOff, m.Desktop.FullscreenBarAutoHide
			}
			state.barButton(probe, hitBorderlessPin, icon, hint)
			state.barButton(probe, hitBorderlessToggle, iconPanelsTopLeft, m.ExitBorderlessMode)
		}
		state.declareToolbarDockTop(probe, toolbarDockTop)
	})
}

// declareWorkspaceTab shares tab styling and hit identities between both
// orientations. number is the tab's place in the number row, zero for a tab no
// number key reaches.
func (state *State) declareWorkspaceTab(workspace layoutcore.WorkspaceInfo, width, height, first float32, scroll gfx.Point, vertical, compact bool, number int) barTab {
	m, pal := state.messages, state.pal
	id, closeID := hitTabList.At(int(workspace.ID)), hitTabCloseList.At(int(workspace.ID))
	entry := barTab{workspace: workspace, id: id, closeID: closeID}
	if state.tabNumbers {
		// Numbering costs a string per tab, so a bar without numbers pays none.
		entry.number = tabNumber(number)
	}
	active := state.activeSection == sectionTerminal && state.deck.ActiveWorkspace() == workspace.ID
	hovered := ui.Canvas().Hovered() == id || ui.Canvas().Hovered() == closeID
	foreground := pal.muted
	if active || hovered {
		foreground = pal.text
	}
	color := state.tabColor(workspace)
	entry.tint = color
	fill := tabBase(pal, id, active, hovered)
	entry.base = fill
	fill = tabFill(pal, fill, color, active)
	edge := tabBorderColor(pal, color, active)
	entry.background = fill
	entry.foreground = foreground
	label := state.tabLabel(workspace)
	entry.label = label
	entry.output = state.workspaceOutputAlert(workspace.ID)
	entry.program = state.workspaceProgramAlert(workspace.ID)
	editing := !compact && state.tabInlineEditing(workspace.ID)
	tabOptions := gfx.HitOptions{Role: gfx.RoleTab, Selected: active}
	// Every tab shows its full name as a tooltip on hover, so a long, elided
	// label (a deep path or a long host label among many tabs) stays readable.
	// The shared hover tooltip paints Hit, so naming it here is all it takes.
	// Editing leaves the name to the field, and the spacer's quiet strip
	// yields to Close.
	if !editing && state.tabHintAllowed(id) {
		tabOptions.Hint = state.workspaceTabHint(workspace, label, entry.number)
	}
	if editing {
		// The tab under the field is not a second focusable control: the field
		// is what the keyboard belongs to, and a press anywhere else ends the
		// edit before it lands. It still takes presses, so its menu and its
		// close button keep working.
		tabOptions.SkipFocus = true
	}
	row := ui.Row().Size(width, height).Shrink(0)
	if vertical {
		row.MarginSides(first, 0, barGap, 0)
	} else {
		row.MarginSides(0, barGap, 0, first).HitOutset(barTabReach, 0, barTabReach, 0)
	}
	if id == state.tabLanding {
		// A tab dropped by the pointer slides from where it was let go.
		ui.Canvas().GlideFrom(id, 0, state.tabGhost)
		state.tabLanding = gfx.ID{}
	}
	row.Glide(tabGlideMotion, scroll)
	entry.box, entry.glided, entry.glideScroll = row, true, scroll
	row.
		PadSides(0, 3, 0, 4).Items(ui.Center).Radius(radius.item).Border(1, edge).Background(fill).
		HitWith(id, label, tabOptions).Children(func() {
		if compact {
			ui.Spacer()
			entry.badge = ui.Slot().Size(20, 20).Shrink(0)
			ui.Spacer()
			return
		}
		if !state.tabIconsHidden {
			entry.badge = ui.Slot().Size(20, 20).MarginSides(0, 7, 0, 0)
		}
		if state.tabNumbers && entry.number != "" {
			// The number names the name beside it, so it carries less ink.
			ui.Text(entry.number).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(tabNumberInk(foreground, color, active)).LineHeight(20).Shrink(0).MarginSides(0, tabNumberGap, 0, 0)
		}
		if editing {
			// The title is the field itself, and the room the lock, the light
			// and the close button took belongs to the name while it is typed.
			// The parts painter fills the slot with the framework's field,
			// which declares the field's own hit after layout.
			entry.title = ui.Slot().Size(0, 20).Grow(1).Basis(0)
			return
		}
		titleColor := foreground
		if entry.output != outputAlertNone || entry.program != programAlertNone {
			titleColor.Alpha = 0
		}
		var title ui.Box
		if state.tabDirectory(workspace) != "" || state.tabIPSuffix && isTabIPLabel(label) {
			// Both paths and IP addresses can be shortened from the left once
			// the actual width is known. Keep the full label for hover and edit.
			entry.keepLabelEnd = true
			title = ui.Slot().Size(ui.Canvas().TextWidthWeight(label, metrics.FontSizeS, gfx.WeightMedium), 20).Shrink(1)
		} else {
			title = ui.Text(label).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(titleColor).LineHeight(20).Ellipsis()
		}
		entry.title = title
		if vertical {
			title.Grow(1).Basis(0)
		}
		if workspace.Locked {
			ui.Icon(lucideIcons[iconLock]).Size(13, 13).Shrink(0).MarginSides(0, 0, 0, 5).Color(foreground)
		}
		entry.light = ui.Slot().Size(9, 20).MarginSides(0, 0, 0, 7)
		if !vertical {
			entry.spacer = ui.Spacer()
		}
		if !active && !hovered {
			ui.Slot().Size(20, 20)
			return
		}
		var closeFill gfx.Color
		if ui.Canvas().Hovered() == closeID {
			closeFill = pal.line
			if active {
				closeFill = pal.tabCloseHot
			}
		}
		ui.Row().Size(20, 20).Shrink(0).Center().Radius(radius.item).Background(closeFill).
			HitWith(closeID, m.LabelCloseTab, gfx.HitOptions{Role: gfx.RoleButton, SkipFocus: true}).Children(func() {
			ui.Icon(lucideIcons[iconClose]).Size(14, 14).Color(foreground)
		})
	})
	entry.compact = compact
	return entry
}

// workspaceTabHint returns the hover tooltip and accessibility hint for a
// workspace tab: the connection number and the name the tab shows, the host
// connection and its tags and notes, then the directory path or desktop status
// the tab itself cannot fit.
func (state *State) workspaceTabHint(workspace layoutcore.WorkspaceInfo, label, number string) string {
	session := state.tabSession(workspace)
	hint := label
	if directory := state.tabDirectory(workspace); directory != "" {
		hint = directory
	}
	if session != nil {
		detail := state.tabHoverDetail(session, state.workspaceMissedNotification(workspace.ID))
		hint = session.tabHoverLead(session.tabHoverIdentity(hint, number, state.messages.TabSessionIDFmt, state.desktopMCPSessionID(session)), detail)
	}
	// A desktop keeps its size and protection in the status line under the
	// picture, which the host may have hidden: the tab says it on hover instead,
	// below the tab's identity.
	if session != nil && session.desk != nil {
		if strip := state.desktopStripLeft(session.desk, session); strip != "" {
			if hint != "" {
				hint += "\n" + strip
			} else {
				hint = strip
			}
		}
	}
	if workspace.Locked {
		lockText := state.messages.TabLockedHint
		if session != nil {
			if session.tabLockedHintBase != hint || session.tabLockedHintText != lockText {
				session.tabLockedHintBase, session.tabLockedHintText = hint, lockText
				session.tabLockedHint = lockText
				if hint != "" {
					session.tabLockedHint = hint + "\n" + lockText
				}
			}
			hint = session.tabLockedHint
		} else if hint != "" {
			hint += "\n" + lockText
		} else {
			hint = lockText
		}
	}
	return hint
}

// tabHoverDetail is what a tab's hover adds below its identity: the connection
// it is dialed to, then the host's tags and notes, the facts the tab itself has
// no room for. Privacy Mode hides the whole block rather than one field at a
// time: a tooltip cannot blur a value, and a screen the switch protects must not
// spell out what the host list deliberately masks. A local shell has no remote
// connection to name, so it contributes nothing here. missed is the
// notification that marks the tab, from whichever of its panes raised it.
func (state *State) tabHoverDetail(session *Session, missed string) string {
	address, protocol, tags, notes := "", "", "", ""
	if !state.hostPrivacy.enabled && session.HostID != localHostID {
		// The protocol leads the connection the way the hosts panel's detail
		// line spells it, so the tab and the host list read the same.
		protocol = state.hostProtocolTagLabel(session.host)
		address = session.Address
		tags = strings.TrimSpace(session.host.Tags)
		notes = session.host.notesTip
	}
	label := state.messages.FieldTags
	program := state.programStatusHint(session)
	// A status line such as "Done · omp" does not say what finished; the
	// missed notification does, so the hover shows both.
	if session.tabDetailValid && session.tabDetailAddress == address && session.tabDetailProtocol == protocol &&
		session.tabDetailTags == tags && session.tabDetailNotes == notes && session.tabDetailLabel == label &&
		session.tabDetailProgram == program && session.tabDetailMissed == missed {
		return session.tabDetail
	}
	session.tabDetailAddress, session.tabDetailProtocol = address, protocol
	session.tabDetailTags, session.tabDetailNotes = tags, notes
	session.tabDetailLabel, session.tabDetailProgram = label, program
	session.tabDetailMissed = missed
	session.tabDetailValid = true
	var builder strings.Builder
	if program != "" {
		builder.WriteString(program)
	}
	if missed != "" {
		if builder.Len() > 0 {
			builder.WriteByte('\n')
		}
		builder.WriteString(missed)
	}
	if protocol != "" || address != "" {
		if builder.Len() > 0 {
			builder.WriteByte('\n')
		}
		builder.WriteString(protocol)
		if protocol != "" && address != "" {
			builder.WriteByte(' ')
		}
		builder.WriteString(address)
	}
	if tags != "" {
		if builder.Len() > 0 {
			builder.WriteByte('\n')
		}
		builder.WriteString(label)
		builder.WriteString(": ")
		builder.WriteString(tags)
	}
	if notes != "" {
		if builder.Len() > 0 {
			builder.WriteByte('\n')
		}
		builder.WriteString(notes)
	}
	session.tabDetail = builder.String()
	return session.tabDetail
}

// Numbered tabs lead with the shortcut position shown on the tab. Keep the
// stable ID used by the assistant on its own line, even if the numbers match.
func (session *Session) tabHoverIdentity(label, number, idFmt, mcpID string) string {
	if session.tabHintID == session.ID && session.tabHintLabel == label &&
		session.tabHintNumber == number && session.tabHintIDFmt == idFmt &&
		session.tabHintMCPID == mcpID && session.tabHint != "" {
		return session.tabHint
	}
	session.tabHintID, session.tabHintLabel = session.ID, label
	session.tabHintNumber, session.tabHintIDFmt, session.tabHintMCPID = number, idFmt, mcpID
	prefix := number
	if prefix == "" && mcpID == "" {
		prefix = sessionHandle(session.ID)
	}
	identity := label
	if prefix != "" {
		identity = prefix
		if label != "" {
			identity += ":" + label
		}
	}
	if number != "" || mcpID != "" {
		id := mcpID
		if id == "" {
			id = sessionHandle(session.ID)
		}
		if identity != "" {
			identity += "\n"
		}
		identity += fmt.Sprintf(idFmt, id)
	}
	session.tabHint = identity
	return identity
}

// tabHoverLead caches the identity line and the detail block joined as the tab
// hint's first lines, so a steady strip allocates nothing for the join.
func (session *Session) tabHoverLead(identity, detail string) string {
	if session.tabLeadValid && session.tabLeadBase == identity && session.tabLeadDetail == detail {
		return session.tabLead
	}
	session.tabLeadBase, session.tabLeadDetail = identity, detail
	session.tabLeadValid = true
	switch {
	case detail == "":
		session.tabLead = identity
	case identity == "":
		session.tabLead = detail
	default:
		session.tabLead = identity + "\n" + detail
	}
	return session.tabLead
}

// barButton declares a square icon button of the window bar. These buttons do not
// take keyboard focus when pressed, so using one never pulls the keyboard out of a
// terminal. With probe set it is only the place.
func (state *State) barButton(probe bool, id gfx.ID, icon uint8, label string) ui.Box {
	if probe {
		return ui.Slot().Size(barButtonSize, barButtonSize)
	}
	return state.barIconButton(id, icon, label, label)
}

// barIconButton is a window-bar button drawn now, with its tooltip given apart:
// hint is what the tooltip shows, and empty when the icon's meaning needs none.
func (state *State) barIconButton(id gfx.ID, icon uint8, label, hint string) ui.Box {
	pal, canvas := state.pal, ui.Canvas()
	foreground := pal.muted
	var fill gfx.Color
	switch {
	case canvas.Pressed() == id:
		fill, foreground = pal.tabActive, pal.text
	case canvas.Hovered() == id:
		fill, foreground = pal.tabHover, pal.text
	}
	return ui.Row().Size(barButtonSize, barButtonSize).Shrink(0).Center().Radius(radius.item).Background(fill).
		HitWith(id, label, gfx.HitOptions{Role: gfx.RoleButton, SkipFocus: true, Hint: hint}).Children(func() {
		ui.Icon(lucideIcons[icon]).Color(foreground)
	})
}

// paintWindowBarParts draws what the bar's tabs and assistant button hold that is
// drawn rather than declared: the system of a session and its light, in the room
// the layout kept for them, and the session's name.
func (state *State) paintWindowBarParts(canvas *gfx.Canvas, strip gfx.Rect) {
	bar := &state.chrome.bar
	state.paintPinnedSFTPTab(canvas)
	state.paintWorkspaceTabParts(canvas, state.windowBarTabsRoom(canvas, strip), bar.tabs)
	state.paintWindowBarTitle(canvas)
	if label := state.chrome.geometry.broadcastLabel; label != "" {
		state.paintWorkspaceBroadcast(canvas, bar.broadcast.Rect(), label, workspaceConnectionState{}, true)
	}
	state.paintToolbarDockTop(canvas, &state.toolbarDock.topLeft, toolbarDockTopLeft)
	state.paintToolbarDockTop(canvas, &state.toolbarDock.topRight, toolbarDockTop)
}

// sftpChromeSurface is the seamless surface shared by the active Chrome-style
// SFTP tab in the horizontal titlebar and the sub-tab strip directly beneath it.
func (state *State) sftpChromeSurface() gfx.Color {
	if state.pal.dark {
		return state.pal.shell
	}
	return state.pal.surface
}

// sftpPaneControlBg is the calm surface for pane headers, path bars, column
// headers, and the compact single-line footer.
func (state *State) sftpPaneControlBg() gfx.Color {
	if state.pal.dark {
		return state.pal.workspace.Mix(state.pal.shell, 0.72)
	}
	return state.pal.workspace.Mix(state.pal.surface, 0.55)
}

// sftpPaneListBg is the distraction-free file list background.
func (state *State) sftpPaneListBg() gfx.Color {
	if state.pal.dark {
		return state.pal.workspace
	}
	return state.pal.surface
}

// sftpPaneDivider is a crisp, low-glare 1px hairline used across SFTP pane
// borders, headers, and the central split divider.
func (state *State) sftpPaneDivider() gfx.Color {
	if state.pal.dark {
		return state.pal.line.Mix(state.pal.workspace, 0.30)
	}
	return state.pal.line
}

func (state *State) pinnedSFTPCount() int {
	if state.sftpWorkspace != nil && !state.sftpWorkspace.closed {
		return state.sftpWorkspace.totalTabCount()
	}
	return 0
}

func (state *State) pinnedSFTPBadgeWidth(canvas *gfx.Canvas, count int) float32 {
	badge := float32(math.Ceil(float64(canvas.TextWidthWeight(strconv.Itoa(count), 10, gfx.WeightMedium))))
	return max(badge+10, 18)
}

const pinnedSFTPCloseSize = float32(18)

// pinnedSFTPBadgeWidth returns the width of the count badge, or of the close
// button that takes its place on hover. The slot is reserved in the tab width
// either way so hovering never shifts the tab bar.
func (state *State) pinnedSFTPSlotWidth(canvas *gfx.Canvas, count int) float32 {
	if count > 0 {
		return max(state.pinnedSFTPBadgeWidth(canvas, count), pinnedSFTPCloseSize)
	}
	return pinnedSFTPCloseSize
}

const (
	pinnedSFTPTabMarginLeft   = float32(6)
	pinnedSFTPTabMarginRight  = float32(6)
	pinnedSFTPTabDividerWidth = float32(1)
	pinnedSFTPTabDividerLeft  = float32(4)
	pinnedSFTPTabDividerRight = float32(8)
)

func (state *State) pinnedSFTPWidth(canvas *gfx.Canvas, count int, compact bool) float32 {
	const padX = float32(10)
	width := padX*2 + 14 + 6 + state.pinnedSFTPSlotWidth(canvas, count)
	if !compact {
		width += 6 + float32(math.Ceil(float64(canvas.TextWidthWeight(state.messages.SFTPWindow.TabTitle, metrics.FontSizeS, gfx.WeightMedium))))
	}
	if state.sftpWorkspaceDetached() {
		width += 6 + 11
	}
	return width
}

// pinnedSFTPCloseHint is the close button's tooltip and accessible name.
func (state *State) pinnedSFTPCloseHint(count int) string {
	if count > 0 {
		return state.messages.SFTPWindow.CloseAllAction
	}
	return state.messages.SFTPWindow.CloseTabAction
}

// declarePinnedSFTPTab declares the Chrome-style SFTP workspace tab next to the
// Hosts button in both horizontal and vertical tab orientations. Hovering it
// replaces the count badge with a close button; closing it closes all sub-tabs
// after confirmation and hides the tab for this window. In horizontal tab mode
// a vertical divider separates it from connection tabs.
func (state *State) declarePinnedSFTPTab(bar *windowBar, probe, compact bool) {
	pal, m := state.pal, state.messages.SFTPWindow
	showDivider := state.windowTabOrientation() != tabsVertical
	count := state.pinnedSFTPCount()
	slotW := state.pinnedSFTPSlotWidth(ui.Canvas(), count)
	width := state.pinnedSFTPWidth(ui.Canvas(), count, compact)
	if probe {
		ui.Slot().Size(width, barTabHeight).Shrink(0).MarginSides(0, pinnedSFTPTabMarginRight, 0, pinnedSFTPTabMarginLeft)
		if showDivider {
			ui.Slot().Size(pinnedSFTPTabDividerWidth, 14).Shrink(0).MarginSides(0, pinnedSFTPTabDividerRight, 0, pinnedSFTPTabDividerLeft)
		}
		return
	}
	detached := state.sftpWorkspaceDetached()
	active := state.activeSection == sectionSFTP && !detached
	hovered := ui.Canvas().Hovered() == hitPinnedSFTP || ui.Canvas().Hovered() == hitPinnedSFTPClose
	showClose := state.pinnedSFTPClosable() && hovered
	closeHint := state.pinnedSFTPCloseHint(count)

	if event, ok := ui.Canvas().PointerOn(hitPinnedSFTP); ok &&
		event.Kind == gfx.PointerDown && event.Button == gfx.PointerButtonSecondary &&
		!state.terminalOnly && state.options.OpenContentWindow != nil {
		state.pinnedSFTPMenu = pinnedSFTPMenu{open: true, at: gfx.Point{X: event.X, Y: event.Y}}
	}

	if active {
		topInset := max((windowBarHeight-barTabHeight)/2, 4)
		ui.Column().Height(windowBarHeight).Shrink(0).MarginSides(0, pinnedSFTPTabMarginRight, 0, pinnedSFTPTabMarginLeft).Children(func() {
			ui.Slot().Height(topInset).Shrink(0)
			bar.pinnedSFTP = ui.Row().Size(width, max(windowBarHeight-topInset, barTabHeight)).Shrink(0).
				PadSides(0, 10, topInset, 10).Items(ui.Center).
				HitWith(hitPinnedSFTP, m.Title, gfx.HitOptions{Role: gfx.RoleTab, Selected: true, Hint: m.Title}).Children(func() {
				ui.Spacer()
				if showClose {
					bar.pinnedSFTPClose = ui.Slot().Size(slotW, 18).Shrink(0).
						HitWith(hitPinnedSFTPClose, closeHint, gfx.HitOptions{Role: gfx.RoleButton, SkipFocus: true, Hint: closeHint})
				} else {
					ui.Slot().Size(slotW, 18).Shrink(0)
				}
			})
		})
	} else {
		fill, fg := gfx.Color{}, pal.muted
		if hovered {
			fill, fg = pal.tabHover, pal.text
		}
		ui.Row().Height(barTabHeight).Shrink(0).MarginSides(0, pinnedSFTPTabMarginRight, 0, pinnedSFTPTabMarginLeft).
			PadSides(0, 10, 0, 10).Gap(6).Items(ui.Center).Radius(radius.item).Background(fill).
			HitWith(hitPinnedSFTP, m.Title, gfx.HitOptions{Role: gfx.RoleTab, Selected: false, Hint: m.Title}).Children(func() {
			ui.Icon(lucideIcons[iconFolderOpen]).Size(14, 14).Color(fg).Shrink(0)
			if !compact {
				ui.Text(m.TabTitle).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(fg).LineHeight(20).Shrink(0)
			}
			if showClose {
				var closeFill gfx.Color
				closeColor := fg
				if ui.Canvas().Hovered() == hitPinnedSFTPClose {
					closeFill = pal.line
					closeColor = pal.text
				}
				ui.Row().Size(slotW, 18).Shrink(0).Center().Radius(radius.item).Background(closeFill).
					HitWith(hitPinnedSFTPClose, closeHint, gfx.HitOptions{Role: gfx.RoleButton, SkipFocus: true, Hint: closeHint}).Children(func() {
					ui.Icon(lucideIcons[iconClose]).Size(12, 12).Color(closeColor)
				})
			} else if count > 0 {
				ui.Row().Shrink(0).PadSides(0, 5, 0, 5).MinWidth(18).Height(16).Center().Radius(cornerPx(8)).Background(pal.surface).Border(1, pal.line).Children(func() {
					ui.Text(strconv.Itoa(count)).FontSize(10).Weight(gfx.WeightMedium).Color(pal.muted)
				})
			} else {
				ui.Slot().Size(slotW, 18).Shrink(0)
			}
			if detached {
				ui.Icon(icons.ExternalLink).Size(11, 11).Color(pal.accent).Shrink(0)
			}
		})
	}
	if showDivider {
		divider := pal.line
		if pal.dark {
			divider = pal.line.Mix(pal.muted, 0.15)
		}
		ui.Slot().Width(pinnedSFTPTabDividerWidth).Height(14).Shrink(0).MarginSides(0, pinnedSFTPTabDividerRight, 0, pinnedSFTPTabDividerLeft).Background(divider)
	}
}

// paintPinnedSFTPTab draws the active Chrome-style pinned SFTP tab silhouette
// (rounded top corners + concave outward bottom feet) together with its icon,
// label, and sub-tab count badge.
func (state *State) paintPinnedSFTPTab(canvas *gfx.Canvas) {
	if state.activeSection != sectionSFTP || !state.pinnedSFTPTabVisible() {
		return
	}
	box := state.chrome.bar.pinnedSFTP
	if !box.Valid() {
		return
	}
	rect := snapRect(box.Rect())
	if rect.Width <= 0 || rect.Height <= 0 {
		return
	}
	pal, m := state.pal, state.messages.SFTPWindow
	const rTop = float32(8)
	const rFoot = float32(8)
	const k = float32(0.55228475)

	w := rect.Width
	// Extend 1px downward to cleanly bridge over the workspace's 1px top hairline.
	h := rect.Height + 1
	totalW := w + 2*rFoot
	shapeRect := gfx.Rect{X: rect.X - rFoot, Y: rect.Y, Width: totalW, Height: h}

	fillPath := canvas.PathBuilder()
	fillPath.MoveTo(0, h)
	fillPath.CubicTo(rFoot*k, h, rFoot, h-rFoot*(1-k), rFoot, h-rFoot)
	fillPath.LineTo(rFoot, rTop)
	fillPath.CubicTo(rFoot, rTop*(1-k), rFoot+rTop*(1-k), 0, rFoot+rTop, 0)
	fillPath.LineTo(rFoot+w-rTop, 0)
	fillPath.CubicTo(rFoot+w-rTop*(1-k), 0, rFoot+w, rTop*(1-k), rFoot+w, rTop)
	fillPath.LineTo(rFoot+w, h-rFoot)
	fillPath.CubicTo(rFoot+w, h-rFoot*(1-k), rFoot+w+rFoot*(1-k), h, totalW, h)
	fillPath.Close()
	canvas.DrawPath(fillPath.Path(totalW, h), shapeRect, gfx.PathStyle{Fill: state.sftpChromeSurface()})

	// Crisp open-bottom outline tracing the flared feet, sides, and rounded top.
	const half = float32(0.5)
	strokeH := rect.Height
	strokeRect := gfx.Rect{X: rect.X - rFoot, Y: rect.Y, Width: totalW, Height: strokeH}
	strokePath := canvas.PathBuilder()
	strokePath.MoveTo(0, strokeH-half)
	strokePath.CubicTo(rFoot*k, strokeH-half, rFoot+half, strokeH-rFoot*(1-k), rFoot+half, strokeH-rFoot)
	strokePath.LineTo(rFoot+half, rTop)
	strokePath.CubicTo(rFoot+half, rTop*(1-k), rFoot+rTop*(1-k), half, rFoot+rTop, half)
	strokePath.LineTo(rFoot+w-rTop, half)
	strokePath.CubicTo(rFoot+w-rTop*(1-k), half, rFoot+w-half, rTop*(1-k), rFoot+w-half, rTop)
	strokePath.LineTo(rFoot+w-half, strokeH-rFoot)
	strokePath.CubicTo(rFoot+w-half, strokeH-rFoot*(1-k), rFoot+w+rFoot*(1-k), strokeH-half, totalW, strokeH-half)
	canvas.DrawPath(strokePath.Path(totalW, strokeH), strokeRect, gfx.PathStyle{
		Stroke:      state.sftpPaneDivider(),
		StrokeWidth: 1,
		Join:        gfx.JoinRound,
		Cap:         gfx.CapRound,
	})

	// Icon + label + optional sub-tab count badge stay aligned on the window
	// bar's vertical centerline so activating SFTP never shifts the text down.
	fg := pal.text
	x := rect.X + 10
	midY := windowBarHeight / 2
	const iconSide = float32(14)
	canvas.DrawIcon(lucideIcons[iconFolderOpen], gfx.Rect{X: x, Y: midY - iconSide/2, Width: iconSide, Height: iconSide}, fg)
	x += iconSide + 6

	titleW := float32(math.Ceil(float64(canvas.TextWidthWeight(m.TabTitle, metrics.FontSizeS, gfx.WeightMedium))))
	const lineH = float32(20)
	canvas.Label(m.TabTitle, gfx.Rect{X: x, Y: midY - lineH/2, Width: titleW, Height: lineH}, gfx.TextStyle{
		Size:   metrics.FontSizeS,
		Weight: gfx.WeightMedium,
		Color:  fg,
	})
	x += titleW

	if count := state.pinnedSFTPCount(); count > 0 {
		x += 6
		if closeBox := state.chrome.bar.pinnedSFTPClose; closeBox.Valid() {
			closeRect := snapRect(closeBox.Rect())
			closeFg := pal.muted
			if canvas.Hovered() == hitPinnedSFTPClose {
				canvas.Rounded(closeRect, radius.item, pal.tabCloseHot)
				closeFg = pal.text
			}
			const closeIconSide = float32(12)
			canvas.DrawIcon(lucideIcons[iconClose], gfx.Rect{
				X:      closeRect.X + (closeRect.Width-closeIconSide)/2,
				Y:      closeRect.Y + (closeRect.Height-closeIconSide)/2,
				Width:  closeIconSide,
				Height: closeIconSide,
			}, closeFg)
		} else {
			label := strconv.Itoa(count)
			badgeW := state.pinnedSFTPBadgeWidth(canvas, count)
			const badgeH = float32(16)
			badgeRect := gfx.Rect{X: x, Y: midY - badgeH/2, Width: badgeW, Height: badgeH}
			badgeBg := pal.surface
			if !pal.dark {
				badgeBg = pal.workspace
			}
			canvas.RoundedBorder(badgeRect, cornerPx(8), 1, state.sftpPaneDivider(), badgeBg)
			canvas.LabelCenter(label, badgeRect, gfx.TextStyle{
				Size:   10,
				Weight: gfx.WeightMedium,
				Color:  pal.muted,
			})
		}
	} else if closeBox := state.chrome.bar.pinnedSFTPClose; closeBox.Valid() {
		closeRect := snapRect(closeBox.Rect())
		closeFg := pal.muted
		if canvas.Hovered() == hitPinnedSFTPClose {
			canvas.Rounded(closeRect, radius.item, pal.tabCloseHot)
			closeFg = pal.text
		}
		const closeIconSide = float32(12)
		canvas.DrawIcon(lucideIcons[iconClose], gfx.Rect{
			X:      closeRect.X + (closeRect.Width-closeIconSide)/2,
			Y:      closeRect.Y + (closeRect.Height-closeIconSide)/2,
			Width:  closeIconSide,
			Height: closeIconSide,
		}, closeFg)
	}
}

func (state *State) windowBarTitle() string {
	if state.activeSection == sectionSFTP {
		return state.messages.SFTPWindow.Title
	}
	if doc := state.activeDocumentTabWindow(); doc != nil {
		return state.documentTabTitle(doc)
	}
	if state.terminalPage() {
		for _, tab := range state.workspaceTabs {
			if tab.ID == state.deck.ActiveWorkspace() {
				return state.tabLabel(tab)
			}
		}
	}
	return state.messages.TrayTitle
}

// paintWindowBarTitle draws that name in the bar's free room, centred over the
// workspace the name belongs to. With the tabs in the left sidebar the middle of
// the bar is empty: a name left against the hosts button reads as part of that
// group of buttons rather than as the name of what is on screen, and one name in
// a wide empty strip reads as the strip's own title.
func (state *State) paintWindowBarTitle(canvas *gfx.Canvas) {
	bar := &state.chrome.bar
	if bar.titleLabel == "" {
		return
	}
	band := bar.title.Rect()
	const pad = float32(10)
	room := band.Width - 2*pad
	if room < 24 {
		return
	}
	label := elide(canvas, bar.titleLabel, metrics.FontSizeS, gfx.WeightRegular, room)
	width := canvas.TextWidth(label, metrics.FontSizeS)
	// The workspace is what the name is about: centre it over that column rather
	// than over the whole bar, which carries the sidebar on its left. File tabs
	// share the band, so the name still stops at the band's ends.
	column := state.verticalTabsColumn(state.viewport)
	center := column + (state.viewport.Width-column)/2
	x := min(max(center-width/2, band.X+pad), band.X+band.Width-pad-width)
	canvas.Label(label, gfx.Rect{X: x, Y: band.Y, Width: width, Height: band.Height},
		gfx.TextStyle{Size: metrics.FontSizeS, Color: state.pal.muted})
}

// elide shortens text to fit width, ending it with an ellipsis. Weight is the
// one the text is drawn at, since a heavier line is wider.
func elide(canvas *gfx.Canvas, value string, size, weight, width float32) string {
	if canvas.TextWidthWeight(value, size, weight) <= width {
		return value
	}
	// The longest prefix that fits with the ellipsis, found by halving: a long
	// path in a narrow cell would otherwise be measured once for every rune.
	runes := []rune(value)
	fits := 0
	for low, high := 1, len(runes)-1; low <= high; {
		middle := (low + high) / 2
		if canvas.TextWidthWeight(string(runes[:middle])+"…", size, weight) <= width {
			fits, low = middle, middle+1
		} else {
			high = middle - 1
		}
	}
	if fits == 0 {
		return "…"
	}
	return string(runes[:fits]) + "…"
}

// shellPageRoot names the shell's controls in the window's Tree, and
// shellProbeRoot the window-bar page that measures the tabs. They are separate
// pages, so each needs a root of its own.
const (
	shellPageRoot  = "window-shell"
	shellProbeRoot = "window-bar-probe"
)

// windowPageOwns reports whether id is named by the workbench page: one of its
// elements, a popup it declares, or a dialog body it declares. The page root is
// what WindowConfig routes.
func windowPageOwns(id gfx.ID) bool {
	return !id.IsZero() && tree.Within(id.Scope(), tree.Feature(shellPageRoot))
}

// chromeLayout keeps what the window page's declaration leaves for the painters
// that run after it, and the one shared layout View for the small controls that
// are painted into rectangles the page does not lay out.
type chromeLayout struct {
	// headerPlan is what the hosts header's declaration worked out from the
	// window, and headerBoxes the slots it left for the painter.
	headerPlan        hostsHeaderPlan
	headerBoxes       hostsHeaderBoxes
	hostProtocolWidth float32
	// hostToggle is the view and sort controls of the hosts header, declared in
	// the header's page.
	hostToggle hostToggleBoxes
	// windowPage declares the shell (the window bar, the navigation rail and the
	// workspace slot). workspaceSlot is the slot the sections paint into, and the
	// shell* fields are what the cached view reads for the paint in progress.
	// probePage declares the window bar once without its contents to find how wide
	// the tabs come out; probeInput is what its cached view reads.
	windowPage     *ui.Page
	workspaceSlot  ui.Box
	shellBackdrop  bool
	shellHeight    float32
	shellGeometry  barGeometry
	shellScroll    float32
	shellFullPage  bool
	shellCardRight float32
	// shellCardAssistant is the room left of the section card that the
	// assistant's card takes when it docks at the left.
	shellCardAssistant float32
	// shellCardBottom is the margin under the section card, which grows by the
	// assistant's room when it is docked at the bottom.
	shellCardBottom float32
	probePage       *ui.Page
	probeView       func()
	probeInput      barGeometry
	// tabDragDropDraw, tabDragGhostDraw, tabDragHintDraw and tabDragEdgeDraw
	// paint the hitless elements of a tab drag. They are made once, so a warm
	// repaint declares the overlays without allocating a method value.
	tabDragDropDraw  func(*ui.DrawContext)
	tabDragGhostDraw func(*ui.DrawContext)
	tabDragHintDraw  func(*ui.DrawContext)
	tabDragEdgeDraw  func(*ui.DrawContext)
	// workspaceCardDragDraw and toolbarDockDragDraw paint the hitless elements of
	// the two remaining drag overlays. They are made once, so a warm repaint
	// declares the overlay without allocating a method value.
	workspaceCardDragDraw func(*ui.DrawContext)
	toolbarDockDragDraw   func(*ui.DrawContext)
	// passwordSave is the slot the save box of the password dialog was laid out
	// in.
	passwordSave ui.Box
	// flags are the values the page's checkboxes and switches are declared over.
	flags pageFlags
	// searchField is the hosts toolbar's page search field over state.search.
	searchField           ui.Field
	searchBound           bool
	quickConnectHintOpen  bool
	quickConnectHintIndex int
	// hostDialogTitle labels the host form's scroll viewport. The handlers below
	// are the form's Draw and DrawOver declarations kept once, so a warm repaint
	// of the form allocates nothing.
	hostDialogTitle       string
	hostDialogCancelLabel string
	hostDialogSubmitLabel string
	hostFormViewportDraw  func(*ui.DrawContext)
	hostFormFieldsDraw    func(*ui.DrawContext)
	hostTypeChooserDraw   func(*ui.DrawContext)
	// hostTestButton, hostTestMessage, hostCancelButton and hostSubmitButton are
	// the host form footer's page controls; the message slot's Draw keeps the
	// controls in the form's tab ring and paints what the last test found.
	hostTestButton      ui.Box
	hostTestMessage     ui.Box
	hostCancelButton    ui.Box
	hostSubmitButton    ui.Box
	hostTestMessageDraw func(*ui.DrawContext)
	// newTabAdd and newTabAll are the empty tab's footer buttons.
	newTabAdd   ui.Box
	newTabAll   ui.Box
	newTabShown bool
	// chips are the slots of the group chips of the hosts page, in the order
	// they are painted: All, the groups that fit, then More. The slice is kept
	// so a repaint does not allocate.
	chips []ui.Box
	// bar and probeBar are the window bar as laid out for painting and for finding
	// the tabs' width; geometry is what the second found, and probeArea, probeRow and
	// probeTabs the places it was read from.
	bar, probeBar       windowBar
	geometry            barGeometry
	probeArea, probeRow ui.Box
	probeTabs           []ui.Box
	// tabWidthsScratch is the reused buffer windowTabRequestedWidths fills, so a
	// repaint measures each adaptive tab's title without allocating.
	tabWidthsScratch []float32
	// lockup is where the sidebar header's logo is painted.
	lockup ui.Box
	// newTabBadges are the places of the systems' badges on the new-tab page.
	newTabBadges []ui.Box
	// newTabOrder is the saved hosts the page lists, as indexes into state.hosts,
	// in the order its rows are painted.
	newTabOrder []int
	// newTabShells is the arrow beside the Local Terminal row that opens the
	// shell menu, kept to place that menu under it.
	newTabShells ui.Box
	// hostList is the hosts list: where the wheel is aimed.
	hostList gfx.Rect
	// sftpPanel and sftpEmpty are the slots the docked files panel's page view
	// declares. The view is part of the workbench page now; the slots let the
	// hand-painted parts find their rectangles after layout.
	sftpPanel sftpPanelScratch
	sftpEmpty sftpEmptyScratch
}

// hostsHeaderAction is one action of the hosts header's checked-row bar.
type hostsHeaderAction struct {
	id      gfx.ID
	label   string
	icon    uint8
	enabled bool
	danger  bool
}

// hostsHeaderPlan is what the hosts header works out from the window before it
// is declared: the widths of its controls, which are condensed, and the actions
// shown while hosts are checked. It is kept in chromeLayout between the header's
// declaration and its painting.
type hostsHeaderPlan struct {
	condensed                    bool
	connectWidth, importWidth    float32
	localWidth                   float32
	localIcon                    uint8
	newHostWidth                 float32
	connectIcon, importIcon      uint8
	connectLabel                 string
	connectPrimary               bool
	quickConnect                 quickConnectPreview
	newHostIcon                  uint8
	anySelected                  bool
	actions                      [7]hostsHeaderAction
	actionsCondensed             bool
	showChips, showGroupControls bool
	showGridSelectAll            bool
	compactHostControls          bool
	sideVisible                  bool
}

// hostsHeaderBoxes are the slots the hosts header's declaration leaves for the
// painter: the toolbar, its buttons, the checked-row actions and the view
// controls.
type hostsHeaderBoxes struct {
	search, connect, importButton, newGroup, newHost ui.Box
	toggle, selectAll, orderButton                   ui.Box
	buttons                                          [7]ui.Box
	groupControls                                    [2]ui.Box
}

// hostToggleBoxes are the slots of the hosts header's view and sort controls.
type hostToggleBoxes struct {
	tree, list, grid, sort, privacy, fields, order ui.Box
}

// declareNavigation declares the sidebar: the name of the application over the
// pages, and the way to the settings at the bottom. A shell on this computer
// has its entry on the hosts page's toolbar, on every window's new-tab page
// and in the command palette, so the sidebar does not repeat it. A page the
// user hid from Settings keeps everything but its row here. With the tabs down
// the sidebar, the page rows are part of the session list below them, which
// declares them itself: the two scroll together, so a window too short for
// both shows less of the list and never none of the sessions.
func (state *State) declareNavigation() {
	m := state.messages
	width := state.navigationRailWidth()
	sidebar := ui.Column().Width(width).Shrink(0).FillHeight()
	if state.chrome.shellFullPage {
		sidebar.Background(state.wallpaperSurface(state.pal.shell))
	}
	sidebar.Children(func() {
		// The logo with the name beside it, painted into this slot after layout.
		if !state.chrome.shellFullPage && !state.appNavigationPagesHidden() {
			width, height := state.lockupDimensions()
			state.chrome.lockup = ui.Slot().Size(width, height).MarginSides(15, 0, 20, 0).Self(ui.Center)
		}
		if state.verticalTabsInRail() {
			state.declareVerticalTabsNav(width)
			if !state.verticalTabs.autoHide {
				state.verticalTabsGripSlot().Right(0)
			}
		} else {
			// A window shorter than every page row shows the rows it has room
			// for and scrolls to the rest, leaving the logo above and Settings
			// below in place.
			ui.Scroll().Grow(1).Basis(0).MinHeight(0).MarginSides(0, 0, 8, 0).FillWidth().Scrollbars().Children(state.declareNavigationPages)
		}
		// Above the Settings, at the bottom of the sidebar, the lock when the
		// application has one. A dev build also puts the component gallery there
		// (see devDeclareNavigation).
		if state.chrome.shellFullPage || state.appNavigationPagesHidden() {
			return
		}
		if state.appLockEnabled() {
			state.navigationItem(hitAppLock, iconLock, m.AppLock.Lock, false, 4)
		}
		state.devDeclareNavigation()
		state.navigationItem(hitSettings, iconSettings, m.NavSettings, state.activeSection == sectionSettings, 16)
	})
}

// navigationItemHeight is a sidebar row's height, and navigationItemGap the air
// under one page row; the two give the lead the page rows take in the session
// list (navigationLead), so a page row must keep them.
const (
	navigationItemHeight = float32(36)
	navigationItemGap    = float32(2)
)

// verticalTabsInRail reports whether the session list is declared in the
// navigation rail, under the page rows: the tabs are down the sidebar and there
// is a session to list.
func (state *State) verticalTabsInRail() bool {
	return state.windowTabOrientation() == tabsVertical && len(state.workspaceTabs) > 0
}

// declareNavigationPages declares the sidebar's page rows in order. In the
// navigation rail's session list they scroll with the session rows, so a row the
// keyboard has moved onto is brought into view there.
func (state *State) declareNavigationPages() {
	pitch := navigationItemHeight + navigationItemGap
	row := 0
	for _, item := range state.navPages() {
		if !state.navPageShown(item.page) {
			continue
		}
		state.navigationItem(item.id, item.icon, state.navPageLabel(item.page), state.activeSection == item.section, navigationItemGap)
		if canvas := ui.Canvas(); canvas != nil && canvas.FocusVisible() == item.id && state.revealNavigationRow(float32(row)*pitch, navigationItemHeight) {
			// The rows' place was fixed when the list was declared; the next paint shows them moved.
			canvas.RequestFrame()
		}
		row++
	}
}

// revealNavigationRow scrolls the session list so the page row at content start,
// which lies ahead of the tabs, is whole in view, and reports whether that moved
// the list.
func (state *State) revealNavigationRow(start, height float32) bool {
	strip := &state.tabStrip
	if strip.lead <= 0 {
		return false
	}
	// The rows scroll ahead of the tabs: the tabs' offset counts from the pages'
	// top, so the row's place in it is negative.
	top := start - strip.lead
	before := strip.offset
	switch {
	case top < strip.offset:
		strip.offset = strip.clamp(top)
	case top+height > strip.offset+strip.area.Height:
		strip.offset = strip.clamp(top + height - strip.area.Height)
	}
	return strip.offset != before
}

// navigationItem declares one row of the sidebar: an icon and a name, filled while
// it is the page on show or the pointer is on it.
func (state *State) navigationItem(id gfx.ID, icon uint8, label string, active bool, below float32) {
	pal := state.pal
	var fill gfx.Color
	text, ink := pal.text, pal.muted
	if active {
		text, ink, fill = pal.accent, pal.accent, pal.surfaceHot
	} else if ui.Canvas().Hovered() == id {
		fill = pal.surfaceSoft
	}
	ui.Row().Height(navigationItemHeight).MarginSides(0, 12, below, 12).PadSides(0, 8, 0, 12).Gap(12).Items(ui.Center).Radius(radius.control).Background(fill).
		HitWith(id, label, gfx.HitOptions{Role: gfx.RoleMenuItem, Selected: active}).Children(func() {
		ui.Icon(lucideIcons[icon]).Color(ink)
		ui.Text(label).FontSize(metrics.FontSizeM).Weight(gfx.WeightRegular).Color(text).Grow(1).Ellipsis().EllipsisTooltip(true)
	})
}

func (state *State) paintHostsWorkspace(canvas *gfx.Canvas, bounds gfx.Rect) {
	layout := state.hostsLayout(bounds.Width, bounds.Height)
	state.hostSide.visible = layout.sideVisible
	state.hostSide.visibleWidth = layout.side.Width
	state.paintHostsRightHeader(canvas, layout)
	state.hostSide.bounds = gfx.Rect{
		X: bounds.X + layout.sideTree.X, Y: bounds.Y + layout.sideTree.Y,
		Width: layout.sideTree.Width, Height: layout.sideTree.Height,
	}
	list := gfx.Rect{
		X: bounds.X + layout.list.X, Y: bounds.Y + layout.list.Y,
		Width: layout.list.Width, Height: layout.list.Height,
	}
	state.hostList.bounds = list
	state.chrome.hostList = list

	switch {
	case len(state.hostTreeRows) > 0 && state.hostView != hostViewGrid:
		// The page has already painted and declared the Tree; what is left is
		// the bar beside the rows and the focus a reveal asked for.
		state.paintHostListTable(canvas, list)
	case len(state.hostTreeRows) > 0:
		// The page's declaration laid the cards out at this scroll position and
		// set the content height; the paint adds the bar beside them.
		state.paintHostGridTable(canvas, list)
	default:
		state.hostsContent = 0
		switch {
		case state.chrome.headerPlan.quickConnect.isTemporary:
			state.paintEmptyPage(canvas, iconPlug)
		case len(state.hosts) == 0:
			state.paintEmptyHosts(canvas)
		case len(state.visible) == 0:
			state.paintNoMatches(canvas)
		}
	}
	state.paintHostSortDrag(canvas, list)
	state.paintHostDragGhost(canvas, bounds)
	state.hostsBounds = bounds
}

// paintHostMenus draws the hosts page's hierarchy menus above everything else:
// the move/copy destination and a chip's nested groups, which a page menu cannot
// express as panels yet.
func (state *State) paintHostMenus(canvas *gfx.Canvas, viewport gfx.Rect) {
	bounds := state.hostsBounds
	if bounds.Width == 0 {
		bounds = state.windowRect()
	}
	if state.hostGroupMenu {
		state.paintHostGroupMenu(canvas, bounds, viewport)
	}
	if state.hostFilterMenu {
		state.paintHostFilterMenu(canvas, viewport)
	}
	if state.chipMenu.open {
		state.paintHostChipMenu(canvas, viewport)
	}
}

// hostsHeaderPlan works out the header of the hosts page from the window: the
// widths its controls need, which of them are condensed, and the actions shown
// while hosts are checked. The declaration and the painter share it, so the
// controls painted into the slots are the ones the page laid out.
func (state *State) hostsHeaderPlan(canvas *gfx.Canvas, layout hostsLayout) hostsHeaderPlan {
	m := state.messages
	// The buttons keep their natural width, so the search box gives way to them
	// rather than the other way round: a label that is wider than expected (a
	// heavier or wider font) must not slide a button under its neighbour.
	const (
		buttonGap   = float32(10)  // the air between the search box and the buttons
		searchLeast = float32(140) // the narrowest the search box stays a search box at
		rowPad      = float32(18)
		actionGap   = float32(4)
	)
	viewControlsWidth := float32(82 + 6 + 26 + 6 + 26 + 6 + 26)
	var plan hostsHeaderPlan
	preview := state.hostsPageQuickConnectPreview()
	connectLabel := state.hostsConnectButtonLabel(preview)
	plan.quickConnect = preview
	plan.connectLabel = connectLabel
	plan.connectPrimary = preview.canConnect && !state.hostSort.enabled
	// A section squeezed by the assistant panel has no room for the labels: the
	// buttons keep only their icons, whose tooltips name them, and the search box
	// keeps the least width it works at.
	labeled := searchLeast + state.hostFiltersWidth() + 2*buttonGap + toolbarButtonWidth(canvas, connectLabel, false) +
		buttonGap + toolbarButtonWidth(canvas, m.LocalTerminal, true) +
		buttonGap + toolbarButtonWidth(canvas, m.ImportMenu, true) +
		buttonGap + toolbarButtonWidth(canvas, m.NewHost, true)
	plan.condensed = labeled > layout.pageWidth-2*sectionHeaderInset
	plan.connectWidth, plan.connectIcon = toolbarButtonLayout(canvas, connectLabel, 0, iconPlug, plan.condensed)
	plan.localWidth, plan.localIcon = toolbarButtonLayout(canvas, m.LocalTerminal, iconTerminal, iconTerminal, plan.condensed)
	plan.importWidth, plan.importIcon = toolbarButtonLayout(canvas, m.ImportMenu, iconDownload, iconDownload, plan.condensed)
	plan.newHostWidth, plan.newHostIcon = toolbarButtonLayout(canvas, m.NewHost, iconPlus, iconPlus, plan.condensed)
	plan.anySelected = layout.anySelected
	// Space can clear the selection while this checkbox still has keyboard focus.
	plan.showGridSelectAll = state.hostView == hostViewGrid &&
		(plan.anySelected || canvas.FocusVisible() == hitHostSelectAll)
	plan.actions = [...]hostsHeaderAction{
		{hitExportHosts, m.ExportHosts, iconFileDown, len(state.hosts) > 0, false},
		{hitConnectSelectedHosts, state.messages.WorkspaceDraftTemporary, iconPlug, false, false},
		{hitEditHost, m.EditHost, iconPencil, false, false},
		{hitCopyHost, m.CopyHost, iconCopy, false, false},
		{hitMoveHostGroup, m.MoveHostGroup, iconFolderOpen, false, false},
		{hitDashboardAddHosts, state.messages.Dashboard.AddHosts, iconGauge, false, false},
		{hitDeleteHost, m.DeleteHost, iconTrash, false, true},
	}
	// The actions keep their words while the row has room for them and the count
	// of what is checked; a narrow row keeps only their icons.
	if plan.anySelected {
		enabled := state.selectedHostID != 0
		single := enabled && len(state.hostSelections) <= 1
		for i := range plan.actions {
			switch plan.actions[i].id {
			case hitConnectSelectedHosts:
				plan.actions[i].enabled = state.selectedHostsWorkspaceEligible(state.hostSelections)
			case hitEditHost:
				plan.actions[i].enabled = enabled
			case hitCopyHost:
				plan.actions[i].enabled = single
			case hitMoveHostGroup, hitDeleteHost:
				plan.actions[i].enabled = enabled
			case hitDashboardAddHosts:
				plan.actions[i].enabled = state.dashboardCanAddHosts()
			}
		}
		// The actions take the chips' place in the header, beside the select-all
		// box and the view controls, so the list below keeps its position.
		checkWidth, _ := components.CheckboxHitExtent(state.Theme())
		room := layout.main.Width - rowPad - hostCheckLead
		if !layout.compact {
			room -= checkWidth + 12 + viewControlsWidth + 2 + 2*hostHeaderRowGap
		} else if state.hostView == hostViewGrid {
			room -= checkWidth + 12
		}
		used := canvas.TextWidthWeight(state.hostSelectionText, metrics.FontSizeS, gfx.WeightMedium) + hostHeaderRowGap
		measure := components.BeginButton(canvas, state.Theme(), gfx.ID{}, gfx.Rect{}).XSmall()
		for _, action := range plan.actions {
			used += measure.SizeToFit(action.label).BoundsWidth() + actionGap
		}
		plan.actionsCondensed = used > room
	}
	// The tree takes the group filter's place while it is shown; in a window
	// too narrow for both panes the chips come back over the list.
	plan.sideVisible = layout.sideVisible
	plan.showChips = state.hasHostFilter() && !layout.sideVisible && !plan.anySelected
	// The list's expand-all and collapse-all stay while the tree is shown: the
	// tree's header pair folds only the tree, so these are the list's own.
	plan.showGroupControls = state.hasHostFilter() && !plan.anySelected && !state.hostFilterOn
	plan.compactHostControls = layout.compact
	if plan.showChips {
		// A short window keeps the chips on a row of their own, above the
		// select-all box and the controls.
		const chipRowPad = float32(30) // the row's left and right padding
		room := layout.main.Width - chipRowPad - hostHeaderRowGap
		if plan.showGridSelectAll {
			checkWidth, _ := components.CheckboxHitExtent(state.Theme())
			room -= checkWidth + 12
		}
		if !plan.compactHostControls {
			room -= viewControlsWidth + 2*hostHeaderRowGap
			if state.hostView != hostViewGrid {
				room -= 40 + hostHeaderRowGap
			}
			groupControlsWidth := float32(26)
			if plan.showGroupControls {
				groupControlsWidth = 82
			}
			room -= groupControlsWidth + hostHeaderRowGap
		}
		state.fitHostChips(canvas, room)
	}
	return plan
}

// declareHostsToolbar declares the hosts page's toolbar across the top of the
// page. The search field is painted into the slot it leaves; the buttons paint
// themselves.
func (state *State) declareHostsToolbar(width float32, plan hostsHeaderPlan) {
	m := state.messages
	b := &state.chrome.headerBoxes
	const (
		buttonGap   = float32(10)
		searchLeast = float32(140)
	)
	searchWidth := min(max(width*0.41, 330), 485)
	ui.Row().Absolute().Left(sectionHeaderInset).Right(sectionHeaderInset).Top(hostsToolbarTop).Height(toolbarHeight).Items(ui.Center).Children(func() {
		if !plan.condensed {
			titleWidth := ui.Canvas().TextWidthWeight(m.NavHosts, 20, gfx.WeightSemibold)
			available := width - 2*sectionHeaderInset - plan.connectWidth - plan.localWidth - plan.importWidth - plan.newHostWidth - state.hostFiltersWidth() - 5*buttonGap - titleWidth - 20
			if available >= 220 {
				ui.Text(m.NavHosts).FontSize(20).Weight(gfx.WeightSemibold).Color(state.pal.text).LineHeight(28).Shrink(0).MarginRight(20)
				searchWidth = min(searchWidth, available)
				ui.Spacer()
			}
		}
		b.search = ui.Slot().Basis(searchWidth).Shrink(1).MinWidth(searchLeast).Height(toolbarHeight).MarginSides(0, buttonGap, 0, 0)
		b.search.Children(func() {
			if !state.chrome.searchBound {
				state.chrome.searchField.Bind(&state.search)
				state.chrome.searchBound = true
			}
			state.chrome.searchField.Disabled = state.hostSort.enabled
			field := ui.TextField(&state.chrome.searchField, m.NavSearch, m.SearchPlaceholder, ui.WithID(hitSearch)).
				Icon(lucideIcons[iconSearch]).FillWidth().Height(toolbarHeight).Disabled(state.hostSort.enabled)
			if state.search.RuneCount() > 0 {
				state.chrome.quickConnectHintOpen = false
			}
			if state.search.RuneCount() > 0 && !state.hostSort.enabled {
				field = field.Action(lucideIcons[iconClose], m.SearchClear)
				if field.ActionClicked() {
					// The toolbar is declared after the host Tree, whose rows
					// are already declared from this query. Clearing them here
					// would repaint those rows as other rows (#2059): the slots
					// a row painter kept belong to the rows it declared, so the
					// clear runs after the paint, as a menu's action does.
					ui.After(func() { state.clearSearch() })
				}
			} else if !state.hostSort.enabled {
				field = field.Action(lucideIcons[iconHelp], m.QuickConnectHint.Trigger)
				if field.ActionClicked() {
					ui.After(func() {
						state.chrome.quickConnectHintOpen = !state.chrome.quickConnectHintOpen
						if state.chrome.quickConnectHintOpen {
							state.chrome.quickConnectHintIndex = 0
						} else {
							state.pendingFocus = hitSearch
						}
					})
				}
			}
		})
		state.declareQuickConnectHintPopover(b.search, &state.chrome.quickConnectHintOpen, &state.chrome.quickConnectHintIndex, false)
		if !state.hostFiltersBelow(width) {
			state.declareHostsFilters()
		}
		b.connect = state.declareButtonSized(hitConnect, plan.connectLabel, plan.connectIcon, plan.connectPrimary, false, !state.hostSort.enabled, toolbarFont, plan.condensed).Size(plan.connectWidth, toolbarHeight).MarginSides(0, buttonGap, 0, 0)
		ui.Spacer()
		state.declareButtonSized(hitHostsLocalTerminal, m.LocalTerminal, plan.localIcon, false, false, true, toolbarFont, plan.condensed).Size(plan.localWidth, toolbarHeight).MarginSides(0, buttonGap, 0, 0)
		state.openLocalShellPickerOn(ui.Canvas(), hitHostsLocalTerminal, false)
		b.importButton = state.declareButtonSized(hitImportMenu, m.ImportMenu, plan.importIcon, false, false, true, toolbarFont, plan.condensed).Size(plan.importWidth, toolbarHeight).MarginSides(0, buttonGap, 0, 0)
		state.declareImportMenu(b.importButton)
		b.newHost = state.declareButtonSized(hitAddHost, m.NewHost, plan.newHostIcon, true, false, true, toolbarFont, plan.condensed).Size(plan.newHostWidth, toolbarHeight)
	})
	if state.hostFiltersBelow(width) {
		ui.Row().Absolute().Left(sectionHeaderInset).Right(sectionHeaderInset).Top(hostsToolbarTop + toolbarHeight + hostsBodyGap).Height(toolbarHeight).
			Children(func() { state.declareHostsFilters() })
	}
}

// declareHostBatchAction declares one of the batch actions over the checked
// hosts: a ghost button sized to its label, or its icon alone in a
// row too narrow for words.
func (state *State) declareHostBatchAction(action hostsHeaderAction, condensed bool) ui.Box {
	var button ui.Box
	if condensed {
		button = ui.Button(action.label).Ghost().Icon(lucideIcons[action.icon]).IconOnly().
			Size(actionIconSize, hostHeaderRowHeight)
	} else {
		button = ui.Button(action.label).Ghost().XSmall().Height(hostHeaderRowHeight).Shrink(0)
	}
	if action.danger {
		button = button.ButtonRecipe(hostsDangerButtonRecipe)
	}
	return button.Hit(action.id, action.label).Disabled(!action.enabled)
}

// hostsDangerButtonRecipe is a button whose label is the danger colour, as the
// batch row marks a destructive action without making it the loudest control.
func hostsDangerButtonRecipe(t gfx.Theme, variant components.ButtonVariant, state gfx.State) components.ButtonLook {
	t.Foreground = t.Danger
	return components.ButtonRecipe(t, variant, state)
}

// declareHostsRightHeader declares the controls over the host list or grid:
// checking every host, the group chips shown while the tree is closed, the view
// and order controls, and, while hosts are checked, the row of batch actions. A
// window too narrow for one row puts the chips above them, so neither has to
// give way.
func (state *State) declareHostsRightHeader(layout hostsLayout, plan hostsHeaderPlan) {
	chrome := &state.chrome
	b := &chrome.headerBoxes
	const (
		rowPad    = float32(18)
		actionGap = float32(4)
		leftPad   = hostCheckLead // the select-all box centres over the rows' checkboxes
	)
	checkWidth, _ := components.CheckboxHitExtent(state.Theme())
	grid := state.hostView == hostViewGrid
	declareSelectAll := func() {
		b.selectAll = ui.Slot().Size(checkWidth, hostHeaderRowHeight).Shrink(0)
		selection := state.hostScopeSelection.all
		state.declareHostScopeCheck(b.selectAll, hitHostSelectAll, selection.label, selection, selection.total == 0 || state.hostSort.enabled)
	}
	ui.Column().Absolute().Left(layout.rightHeader.X).Top(layout.rightHeader.Y).
		Width(layout.rightHeader.Width).Height(layout.rightHeader.Height).Children(func() {
		if plan.compactHostControls {
			ui.Row().Height(hostHeaderRowHeight).PadSides(0, rowPad, 0, leftPad).Gap(12).Items(ui.Center).Children(func() {
				if plan.showGridSelectAll {
					declareSelectAll()
				}
				if plan.anySelected {
					state.declareHostBatchBar(plan)
				} else {
					if plan.showChips {
						state.declareHostChips()
					}
					ui.Spacer()
				}
			})
			ui.Row().Height(hostHeaderRowHeight).MarginSides(hostHeaderRowGap, 0, 0, 0).PadSides(0, rowPad, 0, leftPad).Gap(12).Items(ui.Center).Children(func() {
				if !grid {
					declareSelectAll()
				}
				state.declareHostGroupControls(plan)
				ui.Spacer()
				state.declareHostViewControls()
			})
		} else {
			ui.Row().Height(hostHeaderRowHeight).PadSides(0, rowPad, 0, leftPad).Gap(12).Items(ui.Center).Children(func() {
				if !grid || plan.showGridSelectAll {
					declareSelectAll()
				}
				if plan.anySelected {
					state.declareHostBatchBar(plan)
				} else {
					if plan.showChips {
						state.declareHostChips()
					}
					ui.Spacer()
					state.declareHostGroupControls(plan)
				}
				state.declareHostViewControls()
			})
		}
	})
}

// declareHostBatchBar declares the batch actions over the checked hosts and
// their count, in the place the group chips take while nothing is checked.
func (state *State) declareHostBatchBar(plan hostsHeaderPlan) {
	const actionGap = float32(4)
	ui.Row().Gap(actionGap).Children(func() {
		for index, action := range plan.actions {
			state.chrome.headerBoxes.buttons[index] = state.declareHostBatchAction(action, plan.actionsCondensed)
		}
	})
	ui.Spacer()
	ui.Text(state.hostSelectionText).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(state.pal.muted).Ellipsis().Shrink(1)
}

// declareHostChips declares the group chips that stand in for the tree in the
// list and grid views.
func (state *State) declareHostChips() {
	m := state.messages
	chrome := &state.chrome
	ui.Row().Gap(6).Children(func() {
		chrome.chips = chrome.chips[:0]
		chrome.chips = append(chrome.chips, state.declareFilterChip(filterChip{
			id: hitHostFilterAll, label: m.HostFilterAll, digits: state.hostTotalDigits, chosen: !state.hostFilterOn,
		}).Size(state.filterChipWidth(ui.Canvas(), m.HostFilterAll, state.hostTotalDigits), hostHeaderRowHeight))
		for _, index := range state.hostChips[:state.hostFilterHidden] {
			label, digits, chosen := state.hostChipView(index)
			var chevron gfx.ID
			if state.hostChipHasMenu(index) {
				chevron = hitHostFilterChevronList.At(index)
			}
			chrome.chips = append(chrome.chips, state.declareFilterChip(filterChip{
				id: hitHostFilterList.At(index), chevron: chevron, label: label, digits: digits,
				pinned: state.hostGroups[index].Pinned, chosen: chosen,
			}).Size(state.hostChipWidth(ui.Canvas(), index), hostHeaderRowHeight))
		}
		if state.hostFilterHidden < len(state.hostChips) {
			hiddenChosen := false
			if state.hostFilterOn {
				for _, index := range state.hostChips[state.hostFilterHidden:] {
					if _, _, chosen := state.hostChipView(index); chosen {
						hiddenChosen = true
					}
				}
			}
			chrome.chips = append(chrome.chips, state.declareFilterChip(filterChip{
				id: hitHostFilterMore, label: m.HostFilterMore, chosen: hiddenChosen,
			}).Size(state.filterChipWidth(ui.Canvas(), m.HostFilterMore, ""), hostHeaderRowHeight))
		}
	})
}

// declareHostGroupControls declares the new-group button and, where the page
// offers them, the one-click expand and collapse buttons.
func (state *State) declareHostGroupControls(plan hostsHeaderPlan) {
	if plan.anySelected {
		return
	}
	m := state.messages
	ui.Row().Gap(2).Children(func() {
		state.chrome.headerBoxes.newGroup = state.declareIconButton(hitAddHostGroup, iconFolderPlus, m.NewGroup, false, iconButtonQuiet).Size(26, 26)
		if !plan.showGroupControls {
			return
		}
		expand, collapse := state.hostGroupsExpansionActions()
		state.chrome.headerBoxes.groupControls[0] = state.declareIconButton(hitHostGroupsExpandAll, iconChevronsExpand, m.HostGroupActions.ExpandAll, !expand, iconButtonQuiet).Size(26, 26)
		state.chrome.headerBoxes.groupControls[1] = state.declareIconButton(hitHostGroupsCollapseAll, iconChevronsCollapse, m.HostGroupActions.CollapseAll, !collapse, iconButtonQuiet).Size(26, 26)
	})
}

// declareHostViewControls declares the tree pane's toggle, the list and grid
// choices, and the privacy and order controls beside them.
func (state *State) declareHostViewControls() {
	m := state.messages
	chrome := &state.chrome
	viewControlsWidth := float32(82 + 6 + 26 + 6 + 26 + 6 + 26)
	chrome.headerBoxes.toggle = ui.Slot().Size(viewControlsWidth, hostHeaderRowHeight).MarginSides(0, 0, 0, 2)
	chrome.hostToggle = hostToggleBoxes{}
	chrome.headerBoxes.toggle.Children(func() {
		ui.Row().Fill().Items(ui.Center).Children(func() {
			ui.Row().Width(82).Gap(2).Children(func() {
				listStyle, gridStyle, treeStyle := iconButtonQuiet, iconButtonQuiet, iconButtonQuiet
				switch state.hostView {
				case hostViewList:
					listStyle = iconButtonActive
				case hostViewGrid:
					gridStyle = iconButtonActive
				}
				treeOpen := state.hostSide.open && state.hasHostFilter()
				if treeOpen {
					treeStyle = iconButtonActive
				}
				chrome.hostToggle.tree = state.declareIconButton(hitHostViewTree, iconListTree, m.Tools.HostViewTree, !state.hasHostFilter(), treeStyle).Size(26, 26)
				chrome.hostToggle.list = state.declareIconButton(hitHostViewList, iconRows2, m.Tools.HostViewList, false, listStyle).Size(26, 26)
				chrome.hostToggle.grid = state.declareIconButton(hitHostViewGrid, iconHome, m.Tools.HostViewGrid, false, gridStyle).Size(26, 26)
			})
			privacyIcon, privacyStyle := uint8(iconEye), iconButtonQuiet
			if state.hostPrivacy.enabled {
				privacyIcon, privacyStyle = iconEyeOff, iconButtonActive
			}
			chrome.hostToggle.privacy = state.declareIconButton(hitHostPrivacy, privacyIcon, m.Tools.HostPrivacy, false, privacyStyle).Size(26, 26).MarginSides(0, 0, 0, 6)
			fieldsStyle := iconButtonQuiet
			if !state.hostFields.allVisible() {
				fieldsStyle = iconButtonActive
			}
			chrome.hostToggle.fields = state.declareIconButton(hitHostFields, iconSliders, m.Tools.HostFields, state.hostView != hostViewList, fieldsStyle).Size(26, 26).MarginSides(0, 0, 0, 6)
			orderStyle := iconButtonQuiet
			if state.hostOrder != hostOrderManual {
				orderStyle = iconButtonActive
			}
			// The far-right control is the display-order menu, wearing the
			// manual-sort mark; manual moves are made by dragging a host.
			chrome.hostToggle.order = state.declareIconButton(hitHostOrder, iconTransfer, m.HostCatalog.Order, false, orderStyle).Size(26, 26).MarginSides(0, 0, 0, 6)
			state.declareHostPrivacyMenu(chrome.hostToggle.privacy)
			state.declareHostFieldsMenu(chrome.hostToggle.fields)
			state.declareHostOrderMenu(chrome.hostToggle.order)
		})
	})
}

// paintHostsRightHeader paints the list's header controls over the slots the
// page left: the select-all checkbox, the fallback chips, and the batch
// actions.
func (state *State) paintHostsRightHeader(canvas *gfx.Canvas, layout hostsLayout) {
	chrome := &state.chrome
	plan := chrome.headerPlan
	b := &chrome.headerBoxes
	if !layout.sideVisible && layout.main.Width <= 0 {
		return
	}
	state.hostOrderButton = chrome.hostToggle.order.Rect()
	state.hostPrivacy.button = chrome.hostToggle.privacy.Rect()
	if plan.showChips {
		state.paintHostFilterChips(canvas, chrome.chips)
	}
	if plan.anySelected {
		for index, action := range plan.actions {
			if action.id == hitDashboardAddHosts {
				if state.modal != modalDashboardAdd {
					state.dashboard.addAnchor = b.buttons[index].Rect()
				}
			}
			if action.id == hitMoveHostGroup {
				state.groupMenu.button = b.buttons[index].Rect()
			}
		}
	}
}

// declareImportMenu declares the menu of ways to bring hosts in under the
// Import button, with the whole catalog's export beside them. A choice runs as
// if its control had been clicked.
func (state *State) declareImportMenu(anchor ui.Box) {
	if !state.importMenu {
		return
	}
	m := state.messages
	ui.PopupLayer(dialogLayer)
	ui.Menu(anchor, &state.importMenu, func(menu *ui.MenuItems) {
		menu.WidthRange(200, 200)
		sources := []struct {
			id    gfx.ID
			label string
		}{
			{hitImportHostCatalog, m.ImportCatalog},
			{hitImportHostCatalogExcel, m.ImportCatalogExcel},
			{hitImportSSHConfig, m.SSHConfigImport},
			{hitImportAgent, m.Tools.ImportAgent},
		}
		if !browserPlatform() {
			sources = append([]struct {
				id    gfx.ID
				label string
			}{{hitImportSessions, m.Tools.ImportSessions}}, sources...)
		}
		for _, source := range sources {
			if menu.Item(source.label).Clicked() {
				ui.After(func() { state.click(source.id, true) })
			}
		}
		// With nothing checked the row of actions is away, and exporting the whole
		// catalog lives next to importing one.
		menu.Separator()
		if menu.Item(m.ExportHosts).Disabled(len(state.hosts) == 0).Clicked() {
			ui.After(func() { state.click(hitExportHosts, true) })
		}
		// The sheet is also the template for adding hosts in bulk, so it stays
		// available with no host saved yet.
		if menu.Item(m.ExportHostsExcel).Clicked() {
			ui.After(func() { state.click(hitExportHostsExcel, true) })
		}
	})
}

// popupBelow is where a menu width wide and height tall hangs under anchor, 4
// below it, from its left edge (ui.Start) or its right edge (ui.End).
func (state *State) popupBelow(_ *gfx.Canvas, anchor gfx.Rect, width, height float32, edge ui.Align) gfx.Rect {
	x := anchor.X
	if edge == ui.End {
		x = anchor.X + anchor.Width - width
	}
	return gfx.Rect{X: x, Y: anchor.Y + anchor.Height + 4, Width: width, Height: height}
}

// popupAt is where a menu width wide and height tall opens at a point of the
// window: at the point, or pushed back inside the window's edge, with edge to spare.
func (state *State) popupAt(_ *gfx.Canvas, viewport gfx.Rect, at gfx.Point, width, height, edge float32) gfx.Rect {
	x := max(min(at.X, viewport.Width-edge-width), 0)
	y := max(min(at.Y, viewport.Height-edge-height), 0)
	return gfx.Rect{X: viewport.X + x, Y: viewport.Y + y, Width: width, Height: height}
}

// fitHostChips decides how many group chips fit in room, leaving the rest to the
// More menu: hostFilterHidden is the position in hostChips of the first one left out.
func (state *State) fitHostChips(canvas *gfx.Canvas, room float32) {
	const gap = float32(6)
	state.fitChipGroups()
	moreWidth := state.filterChipWidth(canvas, state.messages.HostFilterMore, "")
	state.hostFilterHidden = len(state.hostChips)

	// Do they all fit? If not, room is kept for More.
	used := state.filterChipWidth(canvas, state.messages.HostFilterAll, state.hostTotalDigits)
	for _, index := range state.hostChips {
		used += gap + state.hostChipWidth(canvas, index)
	}
	limit := room
	if used > room {
		limit = room - moreWidth - gap
	}
	x := state.filterChipWidth(canvas, state.messages.HostFilterAll, state.hostTotalDigits) + gap
	for position, index := range state.hostChips {
		width := state.hostChipWidth(canvas, index)
		if x+width > limit {
			state.hostFilterHidden = position
			return
		}
		x += width + gap
	}
}

// filterChipWidth is a chip's width: its label, the count after it and room
// around both.
func (state *State) filterChipWidth(canvas *gfx.Canvas, label, digits string) float32 {
	width := 2*float32(12) + canvas.TextWidthWeight(label, metrics.FontSizeS, gfx.WeightSemibold)
	if digits != "" {
		width += 6 + canvas.TextWidthWeight(digits, metrics.FontSizeS, gfx.WeightMedium)
	}
	return width + 2
}

// hostChipWidth is the width of the chip of the group at index: its label, its
// count, and room for the chevron that opens its nested groups.
func (state *State) hostChipWidth(canvas *gfx.Canvas, index int) float32 {
	label, digits, _ := state.hostChipView(index)
	width := state.filterChipWidth(canvas, label, digits)
	if state.hostGroups[index].Pinned {
		width += chipPinWidth
	}
	if state.hostChipHasMenu(index) {
		width += chipChevronWidth
	}
	return width
}

// chipPinWidth is what the pin marker adds to a chip: the gap before it and its glyph.
const chipPinWidth float32 = 18

// chipChevronWidth is what a chevron adds to a chip: the gap before it and its glyph.
const chipChevronWidth = 18

// filterChip is one chip to declare: what it shows, the control it answers on,
// the second target that opens its menu, and the two states it can be in. Named
// fields keep those two states from being swapped by a caller.
type filterChip struct {
	id, chevron gfx.ID
	label       string
	digits      string
	pinned      bool
	chosen      bool
}

// declareFilterChip declares one chip in the page that lays the row out: a pill
// that is filled while it is the choice. A pinned chip carries an accent star
// before its name. A chip with a chevron ID has a second target at its end that
// opens a menu.
func (state *State) declareFilterChip(chip filterChip) ui.Box {
	pal := state.pal
	foreground := pal.muted
	var fill gfx.Color
	if chip.chosen {
		fill, foreground = pal.surfaceHot, pal.text
	}
	chipBox := ui.ButtonBase(chip.label).Radius(radius.control).Shrink(0).PadSides(0, 14, 0, 12).Gap(6).Items(ui.Center).
		Background(fill).
		HitWith(chip.id, chip.label, gfx.HitOptions{Role: gfx.RoleButton, Selected: chip.chosen}).
		Focus(ui.Look{}.Ring(1.5, pal.focus))
	if !chip.chosen {
		chipBox = chipBox.Hover(ui.Look{}.Background(pal.surfaceSoft)).
			Pressed(ui.Look{}.Background(pal.surfaceHot))
	}
	chipBox.Children(func() {
		if chip.pinned {
			ui.Icon(lucideIcons[iconStar]).Size(12, 12).Color(pal.accent).Shrink(0)
		}
		ui.Text(chip.label).FontSize(metrics.FontSizeS).Weight(gfx.WeightSemibold).Color(foreground).
			StateFrom(chipBox).Hover(ui.Look{}.Color(pal.text))
		if chip.digits != "" {
			ui.Text(chip.digits).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.faint)
		}
		if !chip.chevron.IsZero() {
			tint := foreground
			if state.chipMenu.open {
				tint = pal.text
			}
			chevron := ui.Icon(lucideIcons[iconChevronDown]).Size(12, 12).Color(tint).Shrink(0)
			chevron.HitOutset(12, 12, 12, 4).
				HitWith(chip.chevron, chip.label, gfx.HitOptions{Role: gfx.RoleButton, Expanded: state.chipMenu.open}).
				Hover(ui.Look{}.Color(pal.text))
		}
	})
	return chipBox
}

// paintHostFilterChips keeps what the chips' boxes say after the page laid them
// out: the place the open menu hangs under, the More button a menu opens from,
// and the secondary presses the group rows answer.
func (state *State) paintHostFilterChips(canvas *gfx.Canvas, chips []ui.Box) {
	for position, index := range state.hostChips[:state.hostFilterHidden] {
		if state.hostChipHasMenu(index) && state.chipMenu.open && state.chipMenu.root == state.hostGroups[index].Name {
			state.chipMenu.anchor = chips[1+position].Rect()
		}
		state.openHostGroupActionsOn(canvas, hitHostFilterList.At(index), index)
	}
	if state.hostFilterHidden < len(state.hostChips) {
		state.filterMoreButton = chips[1+state.hostFilterHidden].Rect()
	}
}

// paintHostFilterMenu lists the groups whose chips did not fit. The menu keeps
// its own rows' secondary presses (they open the group's actions), which a page
// menu cannot express yet.
func (state *State) paintHostFilterMenu(canvas *gfx.Canvas, viewport gfx.Rect) {
	hidden := len(state.hostChips) - state.hostFilterHidden
	if hidden <= 0 {
		return
	}
	menu := components.BeginDropdownMenu(canvas, state.Theme(), state.popupBelow(canvas, state.filterMoreButton, 202, float32(32*hidden+8), ui.Start),
		components.DropdownMenuOptions{Layer: dialogLayer, Scope: dialogScope, DismissID: hitHostFilterMenuDismiss, Viewport: viewport, Scroll: state.menuScrollFor(hitHostFilterMenuDismiss)})
	state.menuPlaced(menu.Bounds())
	for _, index := range state.hostChips[state.hostFilterHidden:] {
		menu.AddItem(components.DropdownMenuItem{ID: hitHostFilterMenuList.At(index), Label: state.hostGroupLabel(state.hostGroups[index])})
		state.openHostGroupActionsOn(canvas, hitHostFilterMenuList.At(index), index)
	}
	menu.End()
}

func (state *State) paintFlatHostGroupMenu(canvas *gfx.Canvas, bounds, viewport gfx.Rect) {
	// The ungrouped bucket is in the list with an empty name; "No group" already
	// says it, so it is not offered a second time as a blank row.
	named := 0
	for _, group := range state.hostGroups {
		if group.Name != "" {
			named++
		}
	}
	height := float32(32*(named+2) + 17)
	// Under the button the action row painted, or, when a host's own menu handed
	// over, where that menu was: it takes the menu's place, flipped back inside
	// the window the same way.
	anchor := state.groupMenu
	var at gfx.Rect
	if anchor.menu {
		at = state.popupAt(canvas, viewport, anchor.point, 202, height, 6)
	} else {
		at = state.popupBelow(canvas, anchor.button, 202, height, ui.Start)
	}
	menu := components.BeginDropdownMenu(canvas, state.Theme(), at,
		components.DropdownMenuOptions{Layer: dialogLayer, Scope: dialogScope, DismissID: hitHostGroupDismiss, Viewport: viewport, Scroll: state.menuScrollFor(hitHostGroupDismiss)})
	state.menuPlaced(menu.Bounds())
	menu.AddItem(components.DropdownMenuItem{ID: hitHostGroupNone, Label: state.messages.MoveGroupNone})
	for index, group := range state.hostGroups {
		if group.Name == "" {
			continue
		}
		menu.AddItem(components.DropdownMenuItem{ID: hitHostGroupItemList.At(index), Label: group.Name, Value: group.Name})
	}
	menu.AddSeparator()
	menu.AddItem(components.DropdownMenuItem{ID: hitHostGroupNew, Label: state.messages.MoveGroupNew})
	menu.End()
}

const (
	toolbarPadding    = float32(16)
	toolbarIconGap    = float32(8)
	toolbarIcon       = float32(16)
	toolbarHeight     = float32(36) // the search box and its buttons: 13 pt labels in 36, not 12 in 40
	toolbarFont       = float32(13)
	toolbarIconButton = float32(36) // a toolbar button that shows only its icon: as wide as the row is tall
	actionIconSize    = float32(28) // a checked-row action that shows only its icon
)

// toolbarButtonWidth is the width a toolbar button needs for its label, plus
// the icon when it has one.
func toolbarButtonWidth(canvas *gfx.Canvas, label string, hasIcon bool) float32 {
	width := toolbarPadding*2 + canvas.TextWidthWeight(label, toolbarFont, gfx.WeightSemibold) + 4
	if hasIcon {
		width += toolbarIcon + toolbarIconGap
	}
	return width
}

// toolbarButtonLayout is the width a toolbar button takes in a row and the icon
// it shows there: its label and the icon it already had, or the icon alone when
// the row is condensed. compact is the icon a button that has none shows then,
// since a button without words has to say what it does some other way.
func toolbarButtonLayout(canvas *gfx.Canvas, label string, icon, compact uint8, condensed bool) (width float32, shown uint8) {
	if condensed {
		return toolbarIconButton, compact
	}
	return toolbarButtonWidth(canvas, label, icon != 0), icon
}

// paintToolbarButton draws a toolbar button whose top left corner is (x, y) and
// that is width wide, for a page that has not yet declared its button's place.
func (state *State) paintToolbarButton(canvas *gfx.Canvas, id gfx.ID, x, y, width float32, label string, icon uint8, primary, enabled, condensed bool) {
	state.paintToolbarButtonIn(canvas, id, gfx.Rect{X: x, Y: y, Width: width, Height: toolbarHeight}, label, icon, primary, enabled, condensed)
}

// paintToolbarButtonIn draws a toolbar button in bounds. Icon and label are
// centered together as one group, so the button reads as balanced at any label
// width. Condensed leaves the label out for a row too narrow to hold the words:
// it becomes the tooltip and the name assistive technology reads, so the button
// gives up its width and not its meaning.
func (state *State) paintToolbarButtonIn(canvas *gfx.Canvas, id gfx.ID, bounds gfx.Rect, label string, icon uint8, primary, enabled, condensed bool) {
	state.paintButtonSized(canvas, id, bounds, label, icon, primary, false, enabled, toolbarFont, condensed)
}

// paintButton is the workbench's one button: a filled surface with a hairline
// edge, or the accent when primary. danger keeps that look and turns the label
// red, so a destructive action is marked without becoming the loudest thing on the
// page.
func (state *State) paintButton(canvas *gfx.Canvas, id gfx.ID, bounds gfx.Rect, label string, icon uint8, primary, danger, enabled bool) {
	state.paintButtonSized(canvas, id, bounds, label, icon, primary, danger, enabled, 12, false)
}

// declareButtonSized declares the workbench's one button in a page at the place
// the caller's layout gives it; the caller sizes it. It is paintButton at
// another font size, and with the label left out when iconOnly: the label is
// then the tooltip and the accessible name. A filled surface with a hairline
// edge, or the accent when primary; danger keeps that look and turns the label
// red, so a destructive action is marked without becoming the loudest thing on
// the page.
func (state *State) declareButtonSized(id gfx.ID, label string, icon uint8, primary, danger, enabled bool, font float32, iconOnly bool) ui.Box {
	pal := state.pal
	background, foreground := pal.surface, pal.text
	if danger {
		foreground = pal.danger
	}
	switch {
	case !enabled:
		foreground = pal.faint
	case primary:
		background, foreground = pal.accent, pal.onAccent
	}
	border := background
	if !primary {
		border = pal.line
	}
	// Icon and label are centered together as one group, so the button reads as
	// balanced at any label width; the label has a little air after it.
	hint := ""
	if iconOnly {
		hint = label
	}
	button := ui.ButtonBase(label).Radius(radius.control).Shrink(0).
		Border(1, border.Over(pal.workspace)).
		Background(background.Over(pal.workspace))
	if enabled {
		hover := pal.surfaceHot
		if primary {
			hover = pal.accentHot
		}
		button = button.Hover(ui.Look{}.Background(hover.Over(pal.workspace)))
	}
	button = button.HitWith(id, label, gfx.HitOptions{Role: gfx.RoleButton, Disabled: !enabled, Hint: hint})
	button.Children(func() {
		if iconOnly {
			ui.Icon(lucideIcons[icon]).Color(foreground)
			return
		}
		if icon == 0 {
			ui.Text(label).FontSize(font).Weight(gfx.WeightSemibold).Color(foreground)
			return
		}
		ui.Icon(lucideIcons[icon]).Color(foreground).MarginSides(0, toolbarIconGap, 0, 0)
		ui.Text(label).FontSize(font).Weight(gfx.WeightSemibold).Color(foreground).MarginSides(0, 4, 0, 0)
	})
	return button
}

// paintButtonSized is paintButton at another font size, and with the label left
// out when iconOnly: the label is then the tooltip and the accessible name.
func (state *State) paintButtonSized(canvas *gfx.Canvas, id gfx.ID, bounds gfx.Rect, label string, icon uint8, primary, danger, enabled bool, font float32, iconOnly bool) {
	pal := state.pal
	background, foreground := pal.surface, pal.text
	if danger {
		foreground = pal.danger
	}
	switch {
	case !enabled:
		foreground = pal.faint
	case primary:
		background, foreground = pal.accent, pal.onAccent
		if canvas.Hovered() == id {
			background = pal.accentHot
		}
	case canvas.Hovered() == id:
		background = pal.surfaceHot
	}
	border := background
	if !primary {
		border = pal.line
	}
	// Icon and label are centered together as one group, so the button reads as
	// balanced at any label width; the label has a little air after it.
	hint := ""
	if iconOnly {
		hint = label
	}
	// Icon and label are centered together as one group, so the button reads as
	// balanced at any label width; the label has a little air after it.
	if background.Alpha > 0 {
		canvas.RoundedBorder(bounds, radius.control, 1, border.Over(pal.workspace), background.Over(pal.workspace))
	}
	style := gfx.TextStyle{Size: font, Weight: gfx.WeightSemibold, Color: foreground}
	const glyphSide = float32(16)
	switch {
	case iconOnly:
		rect := gfx.Rect{
			X: bounds.X + (bounds.Width-glyphSide)/2, Y: bounds.Y + (bounds.Height-glyphSide)/2,
			Width: glyphSide, Height: glyphSide,
		}
		canvas.DrawIcon(lucideIcons[icon], rect, foreground)
	case icon == 0:
		line := font + 7
		canvas.LabelCenter(label, gfx.Rect{X: bounds.X, Y: bounds.Y + (bounds.Height-line)/2, Width: bounds.Width, Height: line}, style)
	default:
		textWidth := canvas.TextWidthWeight(label, font, gfx.WeightSemibold)
		total := glyphSide + toolbarIconGap + textWidth + 4
		x := bounds.X + (bounds.Width-total)/2
		rect := gfx.Rect{X: x, Y: bounds.Y + (bounds.Height-glyphSide)/2, Width: glyphSide, Height: glyphSide}
		canvas.DrawIcon(lucideIcons[icon], rect, foreground)
		line := font + 7
		canvas.Label(label, gfx.Rect{X: x + glyphSide + toolbarIconGap, Y: bounds.Y + (bounds.Height-line)/2, Width: textWidth, Height: line}, style)
	}
	canvas.HitWithOptions(id, bounds, label, gfx.HitOptions{Role: gfx.RoleButton, Disabled: !enabled, Hint: hint})
}

// hostStatus is what the table says about a host: the state of its session,
// or idle when no connection has been made to it.
func (state *State) hostStatus(host Host) (string, gfx.Color) {
	kind, color := state.hostLight(host)
	switch kind {
	case lightOn:
		return state.messages.HostStateConnected, color
	case lightBusy:
		return state.messages.HostStateConnecting, color
	case lightWaiting:
		return state.messages.ConnDetailShellWaiting, color
	case lightFault:
		return state.messages.HostStateFailed, color
	default:
		return state.messages.HostStateIdle, color
	}
}

// sessionStatus says in words what state a session is in, with the color of
// its light.
func (state *State) sessionStatus(session *Session) (string, gfx.Color) {
	m := state.messages
	_, color := state.sessionLight(session)
	switch {
	case session.term != nil && session.term.ended:
		return m.HostStateIdle, color
	case session.phase == sshconn.PhaseConnected:
		if session.shellPending() {
			if session.term.shell == nil {
				return m.ConnDetailShellOpening, color
			}
			return m.ConnDetailShellWaiting, color
		}
		return m.HostStateConnected, color
	case session.phase == sshconn.PhaseFailed:
		return m.HostStateFailed, color
	case session.phase == sshconn.PhaseClosed:
		return m.HostStateIdle, color
	}
	return m.HostStateConnecting, color
}

// paintHostGridTable paints the card grid's scroll bar over the page's
// declaration. The cards keep Motty's own scroll position and paint themselves
// in the page; only the bar is painted after it. Only the list view is a
// framework Tree.
func (state *State) paintHostGridTable(canvas *gfx.Canvas, treeBounds gfx.Rect) {
	// The cards were declared at this scroll position; the bar is Viva's scroll
	// area, and it paints nothing at all while the content fits.
	area, geometry := hostListScrollArea(canvas, state.Theme(), treeBounds, state.hostsContent, state.hostsScroll, state.hostListBarRevealed())
	state.hostsGridViewport = geometry.Viewport
	area.EndContent()
}

// paintHostListTable paints what the page left for the list view after its
// declaration: the scroll bar beside the rows and the focus a reveal asked for.
// The rows themselves are the page's Tree, already painted there.
func (state *State) paintHostListTable(canvas *gfx.Canvas, treeBounds gfx.Rect) {
	list := &state.hostList
	if !list.area.Valid() {
		state.hostsContent = state.hostListHeight(treeBounds.Width)
		return
	}
	content := state.hostListHeight(treeBounds.Width)
	state.hostsContent = content
	if list.scroll != nil {
		content = list.scroll.Content
		state.hostsScroll, state.hostsContent = list.scroll.Offset, content
	}
	list.applied = state.hostsScroll
	viewport := list.area.Rect()
	list.viewport = viewport
	if state.hostRevealID != 0 {
		if row := state.hostListRowIndex(state.hostRevealID); row >= 0 {
			// Ask for the row after the tree declared the rows a cleared search
			// or filter brought back: a request made before the declaration is
			// clamped to the shorter content the list had before. The frame
			// request carries the scroll to the paint that can apply it.
			list.tree.ScrollIntoView(row)
			canvas.RequestFrame()
		}
		state.focusHostListRow(canvas, state.hostRevealID)
		state.hostRevealID = 0
	}
}

// declareHostListRowContent declares the content of a list row in the page: the
// group's name and count, or the host's columns. The row painter draws the
// ground and the controls into the slots this leaves.
func (state *State) declareHostListRowContent(d *hostRowDrawer) {
	entry := state.hostTreeRows[d.index]
	left := float32(entry.Depth) * hostTreeIndent
	if entry.Kind == hostTreeGroup {
		left += 24 // the Tree's chevron takes this before the content
	}
	contentWidth := max(state.hostList.rowWidth-left-8, 0)
	switch entry.Kind {
	case hostTreeGroup:
		state.declareHostGroupTreeRow(d, max(contentWidth-38, 0))
	case hostTreeHost:
		state.declareHostTreeRow(d, state.hostList.rowWidth, left, state.hosts[entry.HostIndex])
	}
}

// declareHostGroupTreeRow declares a group row's content: the pin, the name and
// the count. The actions button and the selection checkbox are painted after the
// page, at the slots kept here.
func (state *State) declareHostGroupTreeRow(d *hostRowDrawer, width float32) {
	pal := state.pal
	group := state.hostGroups[state.hostTreeRows[d.index].GroupIndex]
	textColor, countColor, pinColor := pal.text, pal.faint, pal.accent
	if from, _, ok := state.hostList.tree.DragSource(); ok && from == d.index {
		// The row stays where it is while the ghost carries its name.
		textColor.Alpha *= 0.5
		countColor.Alpha *= 0.5
		pinColor.Alpha *= 0.5
	}
	ui.Row().Width(width).Height(hostGroupRowHeight).PadSides(0, 0, 0, 2).Gap(6).Items(ui.Center).Children(func() {
		d.groupCheck = ui.Slot().Size(40, 28).Shrink(0)
		groupIndex := state.hostTreeRows[d.index].GroupIndex
		selection := state.hostScopeSelection.groups[groupIndex]
		state.declareHostScopeCheck(d.groupCheck, hitHostGroupCheck.At(groupIndex), selection.label, selection, selection.total == 0 || state.hostSort.enabled)
		if group.Pinned {
			ui.Icon(lucideIcons[iconStar]).Size(14, 14).Color(pinColor)
		}
		label := group.Label
		if group.Name == "" {
			label = state.messages.HostGroupDefault
		}
		ui.Text(label).FontSize(metrics.FontSizeM).Weight(gfx.WeightSemibold).Color(textColor).LineHeight(23).Ellipsis().Shrink(1)
		ui.Text(group.Count).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(countColor).LineHeight(21)
	})
}

// hostRowCheckMargin is the trailing margin after a host row's checkbox or
// sort grip slot. CheckboxHitExtent already includes horizontal hit padding
// around the visible square, so only pad when the hit box is narrower than
// the 46px leading budget.
func hostRowCheckMargin(theme gfx.Theme) float32 {
	checkWidth, _ := components.CheckboxHitExtent(theme)
	return max(46-hostCheckLead-checkWidth, 0)
}

// hostRowLeadWidth is the exact horizontal span occupied by the leading
// controls (checkbox or sort grip, avatar, and their margins) before a host
// row's name column.
func hostRowLeadWidth(theme gfx.Theme) float32 {
	checkWidth, _ := components.CheckboxHitExtent(theme)
	return hostCheckLead + checkWidth + hostRowCheckMargin(theme) + hostAvatarLead + hostAvatarSize + hostAvatarTrail
}

func (state *State) declareHostTreeRow(d *hostRowDrawer, rowWidth, left float32, host Host) {
	pal, canvas := state.pal, ui.Canvas()
	theme := state.Theme()
	w := state.hostList.columns.widths
	firstWidth := max(w[hostColName]-left, 0)
	nameWidth := max(firstWidth-hostRowLeadWidth(theme)-hostColumnGap, 0)
	addressWidth := max(w[hostColAddress]-hostColumnGap, 0)
	tagsWidth := max(w[hostColTags]-hostColumnGap, 0)
	notesWidth := max(w[hostColNotes]-hostColumnGap, 0)
	status, statusColor := state.hostStatus(host)
	if status == state.messages.HostStateIdle {
		statusColor = pal.muted
	}
	userWidth := max(w[hostColUser]-hostColumnGap, 0)
	user, underName := state.hostListAccount(host)
	account := func(width float32) {
		if user == "" {
			return
		}
		if state.hostPrivacy.enabled {
			d.subtitle = ui.Slot().Height(hostSubtitleLeading).Width(width)
			return
		}
		ui.Text(user).Width(width).FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(hostSubtitleLeading).Ellipsis()
	}
	checkMargin := hostRowCheckMargin(theme)
	protocolLabel := state.hostProtocolTagLabel(host)
	var tagList [maxHostTags]string
	tagCount := 0
	if tagsWidth > 0 {
		tagCount = state.fitHostTags(canvas, host, tagsWidth, &tagList)
	}
	ui.Stack().Width(rowWidth).Height(hostRowHeight).Children(func() {
		ui.Slot().Absolute().Left(0).Right(0).Bottom(0).Height(1).Background(withAlpha(pal.line, 0.48))
		ui.Row().Fill().Items(ui.Center).Children(func() {
			ui.Row().Width(firstWidth).Shrink(0).Items(ui.Center).Children(func() {
				checkWidth, checkHeight := components.CheckboxHitExtent(state.Theme())
				if state.hostSort.enabled {
					d.grip = ui.Slot().Size(checkWidth, checkHeight).MarginSides(0, checkMargin, 0, hostCheckLead)
				} else {
					d.check = ui.Slot().Size(checkWidth, checkHeight).MarginSides(0, checkMargin, 0, hostCheckLead)
					state.declareHostRowCheck(d.check, hitHostCheckList.At(int(host.ID)), state.hostPrivacySemanticLabel(host), state.hostSelected(host.ID))
				}
				d.avatar = ui.Slot().Size(hostAvatarSize, hostAvatarSize).MarginSides(0, hostAvatarTrail, 0, hostAvatarLead)
				ui.Column().Width(nameWidth).Shrink(0).Children(func() {
					if state.hostPrivacy.enabled {
						d.name = ui.Slot().Height(hostNameLeading)
					} else {
						ui.Text(host.Label).FontSize(metrics.FontSizeM).Weight(gfx.WeightSemibold).Color(pal.text).LineHeight(hostNameLeading).Ellipsis()
					}
					if underName {
						account(nameWidth)
					}
				})
			})
			if addressWidth > 0 {
				ui.Row().Width(w[hostColAddress]).Shrink(0).Items(ui.Center).Children(func() {
					if state.hostPrivacy.enabled {
						d.address = ui.Slot().Height(22).Width(addressWidth).Shrink(0)
					} else {
						ui.Text(host.target).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.text).LineHeight(22).Width(addressWidth).Shrink(0).Ellipsis()
					}
				})
			}
			if userWidth > 0 {
				ui.Row().Width(w[hostColUser]).Shrink(0).Items(ui.Center).Children(func() {
					if !underName {
						account(userWidth)
					}
				})
			}
			if w[hostColProtocol] > 0 {
				ui.Text(protocolLabel).Width(w[hostColProtocol] - hostColumnGap).MarginRight(hostColumnGap).Shrink(0).FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(22).Ellipsis()
			}
			if tagsWidth > 0 {
				ui.Row().Width(w[hostColTags]).Shrink(0).Gap(hostRowTagGap).Items(ui.Center).Children(func() {
					for _, tag := range tagList[:tagCount] {
						ui.Text(tag).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.muted).LineHeight(22).Ellipsis()
					}
				})
			}
			if notesWidth > 0 {
				ui.Row().Width(w[hostColNotes]).Shrink(0).Items(ui.Center).Children(func() {
					if note := hostNotesPreview(host.Notes); note != "" {
						if state.hostPrivacy.notesHidden() {
							d.notes = ui.Slot().Height(22).Width(notesWidth).Shrink(0)
						} else {
							ui.Text(note).FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(22).Width(notesWidth).Shrink(0).Ellipsis()
						}
					}
				})
			}
		})
		if w[hostColStatus] > 0 {
			ui.Row().Fill().Justify(ui.End).Items(ui.Center).Children(func() {
				if w[hostColStatus] == hostConnectionLight {
					d.light = ui.Slot().Size(hostConnectionLight, hostConnectionLight).MarginSides(0, left, 0, 0)
					return
				}
				d.light = ui.Slot().Size(hostConnectionLight, hostConnectionLight).MarginSides(0, 8, 0, 0)
				if !host.isWeb() {
					ui.Text(status).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(statusColor).LineHeight(22).Width(w[hostColStatus]-15).Shrink(0).MarginSides(0, left, 0, 0).Ellipsis()
				}
			})
		}
	})
}

// paintHostListRow paints one row of the list view inside the Tree's row. The
// Tree has already indented the content and drawn its chevron; the workbench
// paints the row's own rectangle for the columns that follow the content.
func (state *State) paintHostListRow(ctx *ui.DrawContext, d *hostRowDrawer) {
	i := d.index
	if i < 0 || i >= len(state.hostTreeRows) {
		return
	}
	entry := state.hostTreeRows[i]
	canvas := ctx.Canvas
	left := float32(entry.Depth) * hostTreeIndent
	if entry.Kind == hostTreeGroup {
		left += 24 // the Tree's chevron takes this before the content
	}
	content := ctx.Rect
	row := gfx.Rect{X: content.X - left, Y: content.Y, Width: content.Width + left + 8, Height: content.Height}
	switch entry.Kind {
	case hostTreeGroup:
		state.paintHostGroupTreeRow(canvas, row, content, entry.GroupIndex, d)
	case hostTreeHost:
		host := state.hosts[entry.HostIndex]
		list := &state.hostList
		if tip := d.tip.tooltip(state, host); tip != "" {
			canvas.HintSince(gfx.Mark{}, list.tree.RowID(i), tip)
		}
		hovered := canvas.Hovered() == list.tree.RowID(i) || canvas.Hovered() == list.tree.DisclosureID(i)
		background := state.paintHostTreeRow(canvas, row, content, host, hovered)
		state.paintHostTreeRowControls(canvas, row, host, d, background)
	}
}

// paintHostGroupTreeRow paints the contents of a group row: the pin, the name,
// the count and the group's selection checkbox, with the actions button at the
// row's right edge. The content is the page's; the checkbox and the button are
// painted into the slots the declaration left. The row itself is named by the
// Tree, which also reports a click on it and a drop onto it.
func (state *State) paintHostGroupTreeRow(canvas *gfx.Canvas, row, content gfx.Rect, groupIndex int, d *hostRowDrawer) {
	pal := state.pal
	state.groupActions.rows[groupIndex] = row
	button := gfx.Rect{X: row.X + row.Width - 34, Y: row.Y + (row.Height-28)/2, Width: 28, Height: 28}
	state.paintIconButton(canvas, hitHostGroupMore.At(groupIndex), iconEllipsis, button, state.messages.HostGroupActions.Actions, false, iconButtonQuiet, pal.workspace)
}

const (
	hostGroupRowHeight  = 34
	hostRowHeight       = 48
	hostConnectionLight = float32(7)
	// A list row's avatar and its two lines of text: the name above, the
	// account below.
	hostAvatarSize      = 30
	hostAvatarLead      = 3
	hostAvatarTrail     = 12
	hostNameLeading     = 20
	hostSubtitleLeading = 18
	// The header's rows, shared by its paint and by the page that gives it
	// room: the filter line and, while hosts are checked, the batch actions.
	// hostCheckLead is the air left of a host row's checkbox; the select-all box
	// over the list starts at the same distance so the two line up.
	hostCheckLead = 10

	hostHeaderRowHeight = 28
	hostHeaderRowGap    = 12
)

// hostListHeight is the height of every row of the hosts list.
func (state *State) hostListHeight(width float32) float32 {
	if state.hostView == hostViewGrid {
		return state.hostGridHeight(width)
	}
	var height float32
	for _, entry := range state.hostTreeRows {
		if entry.Kind == hostTreeGroup {
			height += hostGroupRowHeight
		} else {
			height += hostRowHeight
		}
	}
	return height
}

// hostListScrollArea is how the hosts list scrolls: Viva's scroll area owns the
// bar, keeping its strip out of the rows and painting the thumb from the list's
// content height. Nothing is painted while the content fits.
func hostListScrollArea(canvas *gfx.Canvas, theme gfx.Theme, bounds gfx.Rect, content, offset float32, revealed bool) (components.ScrollArea, components.ScrollAreaGeometry) {
	// Width zero says the list has no horizontal extent of its own: it is laid out
	// to geometry.Viewport.Width, so no horizontal bar is ever due. The bar is
	// hover-revealed but keeps its reserved strip, so revealing it never moves a
	// row.
	area := components.BeginScrollArea(canvas, theme, bounds, gfx.Size{Height: content}).
		Offset(0, offset).
		ScrollbarSize(hostListBarWidth).
		ReserveScrollbars().
		HoverScrollbars(revealed).
		VerticalScrollbar(hitHostListBar, "", "")
	return area, area.Geometry()
}

// hostListBarWidth is the hosts list scroll bar's strip and thickness.
const hostListBarWidth = float32(10)

// scrollHosts moves the hosts list with the wheel. The list view's Tree is part
// of the workbench page, so the page's wheel route has already offered the
// wheel to the rows; what is left is the strip the bar keeps beside them, which
// moves the same scroll state. The grid keeps the offset the cards are painted
// at.
func (state *State) scrollHosts(event gfx.ScrollEvent) gfx.EventResult {
	if result, handled := state.scrollHostSideTree(event); handled {
		return result
	}
	if state.hostView != hostViewGrid {
		list := &state.hostList
		if list.scroll == nil || !pointInRect(event.X, event.Y, list.bounds) {
			return gfx.EventResult{}
		}
		result := list.scroll.Wheel(event)
		if result.Handled {
			state.hostsScroll, state.hostsContent = list.scroll.Offset, list.scroll.Content
		}
		return result
	}
	step := event.StepY(24)
	before := state.hostsScroll
	visible := state.chrome.hostList.Height
	if event.Pages != 0 {
		step = event.StepYIn(1, visible)
	}
	state.hostsScroll = min(max(before+step, 0), max(state.hostsContent-visible, 0))
	return gfx.EventResult{Handled: true, Repaint: state.hostsScroll != before}
}

func (state *State) paintHostTreeRow(canvas *gfx.Canvas, row, content gfx.Rect, host Host, hovered bool) gfx.Color {
	pal := state.pal
	// The selection fill is the tree's own accent (theme.Accent is surfaceHot);
	// keep that tone underneath the connection tint so a colored selected row
	// still reads as selected, not as merely hovered.
	rowBackground := pal.workspace
	switch {
	case state.hostSortDragging(host.ID):
		rowBackground = pal.accentSoft
	case state.hostSortTarget(host.ID):
		rowBackground = pal.surfaceSoft
	case host.ID == state.selectedHostID:
		rowBackground = pal.surfaceHot
	case state.hostSortHovered(canvas, host.ID):
		rowBackground = pal.accentSoft
	case hovered:
		rowBackground = pal.surfaceSoft
	}
	hasColor := hostAccent(host.Color).Alpha > 0
	if hasColor {
		rowBackground = tintHostSurface(rowBackground, host.Color, .10)
	}
	if state.hostSortDragging(host.ID) {
		canvas.Elevate(row, radius.control, gfx.ShadowMD)
	}
	switch {
	case state.hostSortTarget(host.ID):
		canvas.RoundedBorder(row, radius.control, 2, pal.accent, rowBackground)
	case rowBackground != pal.workspace || hasColor:
		canvas.Rounded(row, radius.control, rowBackground)
	}
	if hasColor {
		paintHostColorMark(canvas, row, host.Color)
	}
	return rowBackground
}

// paintHostTreeRowControls paints a host row's selection or sort grip, its
// avatar and its connection light into the slots the page declared, and hands
// the row to the hand-drawn sort overlay.
func (state *State) paintHostTreeRowControls(canvas *gfx.Canvas, row gfx.Rect, host Host, d *hostRowDrawer, background gfx.Color) {
	if state.hostSort.enabled && d.grip.Valid() {
		state.declareHostSortItem(host, row, d.grip.Rect())
	}
	if state.hostPrivacy.enabled {
		name := d.name.Rect()
		if state.hostPrivacy.nameHidden() {
			state.paintHostPrivacyMask(canvas, name, host.Label, gfx.TextStyle{Size: metrics.FontSizeM, Weight: gfx.WeightSemibold, Color: state.pal.text})
		} else {
			paintHostGridLine(canvas, host.Label, name, hostNameLeading, gfx.TextStyle{Size: metrics.FontSizeM, Weight: gfx.WeightSemibold, Color: state.pal.text})
		}
		if d.subtitle.Valid() {
			account, _ := state.hostListAccount(host)
			style := gfx.TextStyle{Size: metrics.FontSizeS, Color: state.pal.muted}
			if state.hostPrivacy.userHidden() {
				state.paintHostPrivacyMask(canvas, d.subtitle.Rect(), account, style)
			} else {
				paintHostGridLine(canvas, account, d.subtitle.Rect(), hostSubtitleLeading, style)
			}
		}
		if d.address.Valid() {
			state.paintHostPrivacyTarget(canvas, d.address.Rect(), host, 22, gfx.TextStyle{Size: metrics.FontSizeS, Weight: gfx.WeightMedium, Color: state.pal.text})
		}
		if d.notes.Valid() {
			state.paintHostPrivacyMask(canvas, d.notes.Rect(), hostNotesPreview(host.Notes), gfx.TextStyle{Size: metrics.FontSizeS, Color: state.pal.muted})
		}
	}
	state.paintHostCatalogIcon(canvas, host, d.avatar.Rect(), background)
	_, dot := state.hostStatus(host)
	kind, _ := state.hostLight(host)
	if d.light.Valid() && !host.isWeb() {
		lightRect := d.light.Rect()
		paintLight(canvas, lightRect.X+lightRect.Width/2, lightRect.Y+lightRect.Height/2, kind, dot, background)
	}
}

// fitHostTags picks the tags of a host whose labels fit whole in width, in
// order. When the first tag alone exceeds width, it is shortened with an
// ellipsis so the cell does not appear empty.
func (state *State) fitHostTags(canvas *gfx.Canvas, host Host, width float32, shown *[maxHostTags]string) int {
	count, used := 0, float32(0)
	for remaining := host.Tags; remaining != "" && count < len(shown); {
		tag, tail, found := strings.Cut(remaining, ", ")
		labelWidth := canvas.TextWidthWeight(tag, metrics.FontSizeS, gfx.WeightMedium)
		if used+labelWidth > width {
			if count == 0 {
				if label := fitTagLabel(canvas, tag, width); label != "" {
					shown[0] = label
					return 1
				}
			}
			break
		}
		shown[count] = tag
		count++
		used += labelWidth + hostRowTagGap
		if !found {
			break
		}
		remaining = tail
	}
	return count
}

func fitTagLabel(canvas *gfx.Canvas, tag string, width float32) string {
	if tag == "" || width <= 0 {
		return ""
	}
	label := canvas.FitLine(tag, metrics.FontSizeS, gfx.WeightMedium, width)
	if label == "" || canvas.TextWidthWeight(label, metrics.FontSizeS, gfx.WeightMedium) > width {
		return ""
	}
	return label
}

func (state *State) paintHostCatalogIcon(canvas *gfx.Canvas, host Host, bounds gfx.Rect, background gfx.Color) {
	if host.ID == localHostID {
		state.paintLocalShellIcon(canvas, host, bounds, background)
		return
	}
	if host.Icon == hostIconAuto {
		if host.isWSL() || host.isLocalShell() {
			state.paintLocalShellIcon(canvas, host, bounds, background)
			return
		}
		if host.isWeb() {
			canvas.Rounded(bounds, bounds.Width*0.24, state.hostBadgeFill(background))
			paintIcon(canvas, iconGlobe, insetRect(bounds, 0.24), state.pal.accent)
			return
		}
		system := autoIconSystem(host.System, host.Protocol)
		if host.isDesktop() && system == sshconn.SystemUnknown {
			canvas.Rounded(bounds, bounds.Width*0.24, state.hostBadgeFill(background))
			paintIcon(canvas, iconDesktop, insetRect(bounds, 0.24), state.pal.accent)
			return
		}
		paintSystemBadge(canvas, system, bounds, state.pal)
		return
	}
	if system, ok := host.Icon.system(); ok {
		paintSystemBadge(canvas, system, bounds, state.pal)
		return
	}
	canvas.Rounded(bounds, bounds.Width*0.24, state.hostBadgeFill(background))
	paintIcon(canvas, hostIconKind(host.Icon), insetRect(bounds, 0.24), state.pal.accent)
}

// hostBadgeFill keeps the line icon's rounded square visible on a selected grid
// card, whose own background is the same accentSoft the badge normally uses.
func (state *State) hostBadgeFill(background gfx.Color) gfx.Color {
	if background == state.pal.accentSoft {
		return state.pal.surface
	}
	return state.pal.accentSoft
}

// paintEmptyHosts is the first-run screen: no hosts are invented, the user is
// invited to add one. The page declared the state; this paints its action.
func (state *State) paintEmptyHosts(canvas *gfx.Canvas) {
	state.paintEmptyPage(canvas, iconHosts)
}

// paintNoMatches is what the list shows when the search box hides every host.
func (state *State) paintNoMatches(canvas *gfx.Canvas) {
	state.paintEmptyPage(canvas, iconSearch)
}

// lucideIcons maps the internal icon kinds to compiled Lucide icons
// generated by `viva icons` from the SVG sources in icons/.
var lucideIcons = [...]gfx.Icon{
	iconHosts:          icons.Server,
	iconDesktop:        icons.Monitor,
	iconHelp:           icons.CircleHelp,
	iconKey:            icons.Key,
	iconGlobe:          icons.Globe,
	iconForward:        icons.ArrowRightLeft,
	iconKnown:          icons.BookOpen,
	iconSettings:       icons.Settings,
	iconSearch:         icons.Search,
	iconTerminal:       icons.Terminal,
	iconSquareTerminal: icons.SquareTerminal,
	iconScissors:       icons.Scissors,
	iconSerial:         icons.Serial,
	iconPlus:           icons.Plus,
	iconSun:            icons.Sun,
	iconMoon:           icons.Moon,
	iconClose:          icons.X,
	iconHome:           icons.Grid2x2,
	iconCheck:          icons.Check,
	iconPause:          icons.Pause,

	iconFile:            icons.File,
	iconFilePen:         icons.FilePenLine,
	iconLink:            icons.Link,
	iconUpload:          icons.Upload,
	iconDownload:        icons.Download,
	iconFolderUp:        icons.FolderUp,
	iconFolderPlus:      icons.FolderPlus,
	iconPencil:          icons.Pencil,
	iconTrash:           icons.Trash2,
	iconLock:            icons.Lock,
	iconShield:          icons.Shield,
	iconPanelsTopLeft:   icons.PanelsTopLeft,
	iconRefresh:         icons.RotateCw,
	iconArrowUp:         icons.ArrowUp,
	iconArrowRight:      icons.ArrowRight,
	iconFolderOpen:      icons.FolderOpen,
	iconFolderSolid:     icons.FolderSolid,
	iconFolderSolidOpen: icons.FolderSolidOpen,
	iconActivity:        icons.Activity,
	iconGauge:           icons.Gauge,
	iconRecord:          icons.CircleDot,
	iconRecordStop:      icons.CircleStop,
	iconPlay:            icons.Play,
	iconStop:            icons.CircleStop,
	iconFilm:            icons.Film,
	iconFileDown:        icons.FileDown,
	iconColumns2:        icons.Columns2,
	iconRows2:           icons.Rows2,
	iconGrid2x2:         icons.Grid2x2,

	iconBot:                 icons.Bot,
	iconHistory:             icons.History,
	iconCopy:                icons.Copy,
	iconChevronRight:        icons.ChevronRight,
	iconChevronLeft:         icons.ChevronLeft,
	iconChevronDown:         icons.ChevronDown,
	iconChevronUp:           icons.ChevronUp,
	iconPaneMaximize:        remoteLogExpandIcon,
	iconPaneRestore:         remoteLogRestoreIcon,
	iconPin:                 icons.Pin,
	iconPinOff:              icons.PinOff,
	iconChevronsExpand:      icons.ChevronsUpDown,
	iconChevronsCollapse:    icons.ChevronsDownUp,
	iconSliders:             icons.SlidersHorizontal,
	iconAlert:               icons.CircleAlert,
	iconCircleCheck:         icons.CircleCheck,
	iconRadio:               icons.RadioTower,
	iconRadioOff:            icons.RadioTowerOff,
	iconKeyboard:            icons.Keyboard,
	iconStar:                icons.Star,
	iconStarSolid:           icons.StarSolid,
	iconArchive:             icons.Archive,
	iconHardDrive:           icons.HardDrive,
	iconExternal:            icons.SquarePen,
	iconPlug:                icons.Plug,
	iconPaperclip:           icons.Paperclip,
	iconImage:               icons.Image,
	iconSave:                icons.Download,
	iconPaste:               icons.ClipboardPaste,
	iconSelectAll:           icons.SquareDashed,
	iconEraser:              icons.Eraser,
	iconEye:                 icons.Eye,
	iconEyeOff:              icons.EyeOff,
	iconEllipsis:            icons.Ellipsis,
	iconWrench:              icons.Wrench,
	iconDocker:              icons.LinuxDocker,
	iconProcess:             icons.Process,
	iconDirectoryTree:       icons.PanelLeft,
	iconListTree:            icons.ListTree,
	iconWrapText:            icons.WrapText,
	iconArrowUpDown:         icons.ArrowUpDown,
	iconSwitchConnection:    icons.ArrowRightLeft,
	iconCloseOthers:         icons.ListX,
	iconCloseRight:          icons.ArrowRightToLine,
	iconSparkles:            icons.Sparkles,
	iconDices:               icons.Dices,
	iconTransfer:            icons.ArrowUpDown,
	iconBug:                 icons.Bug,
	iconInfo:                icons.Info,
	iconQQ:                  icons.Qq,
	iconWeChat:              icons.Wechat,
	iconDiscord:             icons.Discord,
	iconGitHub:              icons.Github,
	iconNotebook:            icons.Notebook,
	iconSnippets:            icons.Zap,
	iconLocalProxy:          icons.Waypoints,
	iconPortForwards:        icons.Route,
	iconSFTPTransfer:        icons.SftpTransfer,
	iconSFTPBrowseSync:      icons.SftpSync,
	iconSFTPProfiles:        icons.SftpProfiles,
	iconFileClock:           icons.FileClock,
	iconClock:               icons.Clock3,
	iconFollowFolder:        icons.LocateFixed,
	iconLocateFromTerminal:  icons.FolderInput,
	iconSFTPUp:              icons.SftpUp,
	iconSFTPUpload:          icons.SftpUpload,
	iconSFTPUploadDirectory: icons.SftpUploadFolder,
	iconSFTPNewFile:         icons.SftpNewFile,
	iconSFTPNewDirectory:    icons.SftpNewFolder,
	iconTerminalEncoding:    icons.TerminalEncoding,
	iconLatency:             icons.Latency,
	iconPodman:              icons.Podman,
	iconContainerd:          icons.Containerd,
	iconCodeXml:             icons.CodeXml,
	iconTags:                icons.Tags,
	iconLocateHost:          icons.LocateFixed,
	iconRename:              icons.Rename,
	iconDuplicateTerminal:   icons.DuplicateTerminal,
	iconDuplicateTab:        icons.DuplicateTab,
	iconDisconnect:          icons.Disconnect,
	iconMoveToNewWindow:     icons.MoveToNewWindow,
}

func paintIcon(canvas *gfx.Canvas, kind uint8, bounds gfx.Rect, foreground gfx.Color) {
	if int(kind) >= len(lucideIcons) {
		return
	}
	canvas.DrawIcon(lucideIcons[kind], bounds, foreground)
}

// dialogContentHeight is the height a dialog's surface takes when it fits a body
// of bodyHeight: the same number components.Dialog's FitBody works out, clamped
// to the frame. Pass it as ui.DialogSpec.Height so the body keeps exactly the
// height the old components.Dialog gave it, whatever its declared children come
// to.
func dialogContentHeight(canvas *gfx.Canvas, theme gfx.Theme, viewport gfx.Rect, width float32, description string, bodyHeight float32) float32 {
	layout := components.BeginDialog(canvas, theme, viewport, components.DialogOptions{
		ContentSize: gfx.Size{Width: width}, FitBody: true, BodyHeight: bodyHeight,
	}).Layout(description)
	return layout.Content.Height
}

// dialogContentRect is dialogContentHeight's layout: where the dialog's header,
// body and footer go, for a caller that paints into the body besides declaring
// it.
func dialogContentRect(canvas *gfx.Canvas, theme gfx.Theme, viewport gfx.Rect, width float32, description string, bodyHeight float32) components.DialogLayout {
	return components.BeginDialog(canvas, theme, viewport, components.DialogOptions{
		ContentSize: gfx.Size{Width: width}, FitBody: true, BodyHeight: bodyHeight,
	}).Layout(description)
}

// dialogPageOwns reports whether target is declared in the application's dialog
// scope, where ui.Dialog names the contents of a dialog the workbench page
// declares.
func dialogPageOwns(target gfx.ID) bool {
	return !target.IsZero() && tree.Within(target.Scope(), dialogScope.Scope())
}

// dialogButton declares one of a Dialog footer's buttons with the look
// components.ButtonAction gave it, as a page-owned control: the page names it,
// so the keyboard and the event pass reach it, and Clicked reports the press.
func dialogButton(label string, variant components.ButtonVariant, disabled bool) ui.Box {
	return ui.Button(label).Variant(variant).Disabled(disabled)
}

// dialogActionFooter declares a footer whose buttons keep the application's
// own identities, for a dialog that opens with one of them focused:
// DialogSpec's InitialFocusID names a hit. Their actions stay in the central
// click dispatcher.
func (state *State) dialogActionFooter(actions ...components.ButtonAction) {
	for index, action := range actions {
		variant := action.Variant
		if variant == components.ButtonDefault && (len(actions) == 1 || index == len(actions)-1) {
			variant = components.ButtonPrimary
		}
		dialogButton(action.Label, variant, action.Disabled).Hit(action.ID, action.Label)
	}
}

// dialogActionFooterSmall is dialogActionFooter with the small button size the
// alert dialogs and the old Dialog.Actions gave their footer buttons, so a
// footer whose surface was measured with 28px buttons keeps them 28px high.
func (state *State) dialogActionFooterSmall(actions ...components.ButtonAction) {
	for index, action := range actions {
		variant := action.Variant
		if variant == components.ButtonDefault && (len(actions) == 1 || index == len(actions)-1) {
			variant = components.ButtonPrimary
		}
		dialogButton(action.Label, variant, action.Disabled).Small().Hit(action.ID, action.Label)
	}
}

// dialogViewport is the frame the dialogs are centered in.
func dialogViewport() gfx.Rect {
	return gfx.Rect{Width: ui.PageBounds().Width, Height: ui.PageBounds().Height}
}

// declareDialogs declares the open modal dialog of the form family in the
// workbench page, as the palette is declared: the page owns its body and
// footer, and the application keeps the identities the central click handler
// dispatches.
func (state *State) declareDialogs() {
	switch state.modal {
	case modalAppLock:
		state.declareAppLockDialog()
	case modalOpenLink:
		state.declareLaunchDialog()
	case modalStateNotice:
		state.declareStateNoticeDialog()
	case modalShortcutCapture:
		state.declareShortcutCaptureDialog()
	case modalWorkspaceTemplateDelete:
		state.declareWorkspaceTemplateDeleteDialog()
	case modalKeyPassphrase:
		state.declareKeyPassphraseDialog()
	case modalSSHUsername:
		state.declareSSHUsernameDialog()
	case modalRenameTab:
		state.declareTabRenameDialog()
	case modalLocalStartupCommand:
		state.declareLocalStartupCommandDialog()
	case modalDesktopResolution:
		state.declareDesktopResolutionDialog()
	case modalAIRename:
		state.declareAIRenameDialog()
	case modalHostImportResult:
		state.declareHostImportResult()
	case modalRecordingPlayback:
		state.declareRecordingPlayback()
	case modalFileProperties:
		state.declareFileProperties()
	case modalLocalProxy:
		state.declareLocalProxyDialog()
	case modalConnectionTimings:
		state.declareConnectionTimings()
	case modalSessionLink:
		state.declareSessionLinkDialog()
	case modalCopyCredentialConfirm:
		state.declareCopyCredentialConfirmDialog()
	case modalX11Access:
		state.declareX11AccessDialog()
	case modalDeleteRule:
		state.declareDeleteRuleDialog()
	case modalUpdate:
		state.declareUpdateDialog()
	case modalUpdateProgress:
		state.declareUpdateProgress()
	case modalProxyProfile:
		state.declareProxyProfileDialog()
	case modalNewHost:
		state.declareHostDialog()
	case modalTerminalInput:
		state.declareTerminalInputConfirm()
	case modalPasteReview:
		state.declarePasteReviewDialog()
	case modalRemoteClipboard:
		state.declareRemoteClipboardDialog()
	case modalFileTransfer:
		state.declareFileTransferDialog()
	case modalDeleteHost:
		state.declareDeleteHostDialog()
	case modalMoveHostGroup:
		state.declareMoveHostGroupDialog()
	case modalHostKey:
		state.declareHostKeyDialog()
	case modalHostKeyDeploy:
		state.declareHostKeyDeployment()
	case modalPassword:
		state.declarePasswordDialog()
	case modalCloseTabs:
		state.declareCloseTabsDialog()
	case modalQuitKeepWindows:
		state.declareQuitKeepWindowsDialog()
	case modalRemoteTools:
		state.declareRemoteToolsModal()
	case modalSudoSFTP:
		state.declareSudoSFTPDialog()
	case modalForm:
		// A form opened from the container or process details stands over them:
		// the tools below stay on show so the form is read against the thing it
		// changes, rather than against the bare workbench.
		if state.remote.containerDetails.open || state.remote.processDetails.open {
			state.declareRemoteToolsOverDialog()
		}
		state.declareFormDialog()
	case modalFontPicker:
		state.declareFontPicker()
	case modalThemeEditor:
		state.declareThemeEditor()
	case modalOutboundProxy:
		state.declareOutboundProxyDialog()
	case modalTriggerAlert:
		state.declareTriggerAlert()
	case modalTriggerRule:
		state.declareTriggerDialog()
	case modalAutofillRule:
		state.declareAutofillDialog()
	case modalAutofillConfirm:
		state.declareAutofillConfirm()
	case modalSFTPColumns:
		state.declareSFTPColumnSettings()
	case modalModuleWindows:
		state.declareModuleWindowsDialog()
	case modalSettingsManage:
		state.declareSettingsManage()
	case modalHighlightRule:
		state.declareHighlightDialog()
	case modalRuleManager:
		state.declareRuleManager()
	case modalNewForward:
		state.declareForwardDialog()
	case modalNewProxy:
		state.declareProxyDialog()
	case modalProxyBatchAssociate:
		state.declareProxyBatchDialog()
	case modalProxyDeleteConfirm:
		state.declareProxyDeleteConfirmDialog()
	case modalProxyBatchDeleteConfirm:
		state.declareProxyBatchDeleteConfirmDialog()
	case modalXYTransfer:
		state.declareXYDialog()
	case modalSnippetDelete:
		state.declareSnippetDeleteDialog()
	case modalSnippetGroups:
		state.declareSnippetGroupsDialog()
	case modalQuickSave:
		state.declareQuickSaveDialog()
	case modalSnippetMoveGroup:
		state.declareSnippetMoveGroupDialog()
	case modalSnippetGroupRename:
		state.declareSnippetGroupRenameDialog()
	case modalSnippetGroupDelete:
		state.declareSnippetGroupDeleteDialog()
	case modalSnippetVariables:
		state.declareSnippetVariablesDialog()
	case modalVaultUnlock:
		state.declareVaultUnlockDialog()
	case modalVaultForget:
		state.declareVaultForgetDialog()
	}
}

// hostDialogWidth fits the form's paired fields and its colour palette.
const hostDialogWidth = 680

// declareHostDialog declares the New/Edit Host dialog as a dialog of the
// workbench page: a desktop split view with the grouped connection-type sidebar
// beside the live form, or a compact form with a grouped chooser on narrow
// windows.
func (state *State) declareHostDialog() {
	if !state.editor.pendingFocus.IsZero() {
		if canvas := ui.Canvas(); canvas != nil {
			canvas.RequestFocus(state.editor.pendingFocus)
		}
		state.editor.pendingFocus = gfx.ID{}
	}
	viewport := dialogViewport()
	split := state.hostDialogUsesSidebar(viewport)
	if split {
		state.editor.choosingType = false
	} else if state.editor.choosingType {
		state.declareHostTypeDialog()
		return
	}
	if state.editor.protocol == protocolWSL {
		state.adoptWSLDistros()
	}
	if state.editor.protocol == protocolLocal && !state.localShellMenu.loaded {
		state.refreshLocalShells()
	}
	m := state.messages
	title, submit := m.DialogTitle, m.AddHost
	switch state.hostDialogMode {
	case hostDialogEdit:
		title, submit = m.EditHostTitle, m.SaveHost
	case hostDialogCopy:
		title, submit = m.CopyHostTitle, m.AddHost
	}
	form := &state.editor.form
	form.count = 0
	// Not a menu: a press on the dimmed area beside the form does nothing, so a
	// half-filled form is not lost by a click beside it. Escape, the close button
	// and Cancel still cancel it.
	width := state.hostDialogWidthFor(viewport)
	target := state.editor.sectionTargets()
	form.sections = state.editor.animateSections(target)
	bodyHeight := float32(hostSplitBodyHeight)
	layout := dialogContentRect(ui.Canvas(), *ui.PageTheme(), viewport, width, "", bodyHeight)
	if !split {
		// Only the compact form sizes the dialog to its contents. Reserve
		// scrollbar space when measuring rows that can wrap.
		availWidth := max(layout.Body.Width-8, 0)
		bodyHeight = state.hostFormHeight(target, false, availWidth)
		layout = dialogContentRect(ui.Canvas(), *ui.PageTheme(), viewport, width, "", bodyHeight)
		if bodyHeight > layout.Body.Height {
			bodyHeight = state.hostFormHeight(target, false, max(availWidth-12, 0))
			layout = dialogContentRect(ui.Canvas(), *ui.PageTheme(), viewport, width, "", bodyHeight)
		}
	}
	body := layout.Body
	if split {
		body.X += hostTypeSidebarWidth + hostTypeSidebarGap
		body.Width = max(body.Width-hostTypeSidebarWidth-hostTypeSidebarGap, 0)
	}
	// Compare destinations from the same measurement, never the laid-out
	// scroller or the moving frame. Otherwise each animation frame or fractional
	// DPI rounding can pull the user's scroll back to a focused field (#3625).
	if form.layoutBody != body {
		form.layoutBody = body
		form.lastFocus = gfx.ID{}
	}
	height := form.dialogHeight(viewport, layout.Content.Height)
	// A taller protocol can fit at rest yet overflow for a few frames as
	// the dialog grows. Don't flash a scrollbar over its rightmost fields.
	growingToFit := height < layout.Content.Height && bodyHeight <= body.Height
	dialog := ui.Dialog(ui.DialogSpec{
		Title: title, Width: width, Height: height, Layer: dialogLayer,
		Scope: dialogScope, CloseID: hitDialogClose, InitialFocusID: hitDialogLabel,
	})
	dialog.Body(func() {
		if split {
			ui.Row().Fill().Gap(hostTypeSidebarGap).Children(func() {
				state.declareHostTypeSidebar()
				ui.Column().Grow(1).Shrink(1).Basis(0).FillHeight().Children(func() {
					state.declareHostFormBody(title, true, growingToFit)
				})
			})
			return
		}
		form.sidebarScroll = nil
		form.sidebarBox = ui.Box{}
		form.sidebarViewport = gfx.Rect{}
		form.sidebarSearchBox = ui.Box{}
		form.sidebarItemCount = 0
		state.declareHostFormBody(title, false, growingToFit)
	})
	dialog.Footer(func() { state.declareHostDialogFooter(m.Cancel, submit) })
}

// declareHostDialogFooter declares the form's footer: the Test connection
// button and what the last test found at the left, and the dialog's own
// buttons against the right edge. The buttons keep the application's
// identities because they are stops of the form's own tab ring (see
// hostFormKey), which matches the focused identity against them; the page
// owns the footer slot they are painted into.
func (state *State) declareHostDialogFooter(cancel, submit string) {
	chrome := &state.chrome
	chrome.hostDialogCancelLabel, chrome.hostDialogSubmitLabel = cancel, submit
	if chrome.hostTestMessageDraw == nil {
		chrome.hostTestMessageDraw = state.drawHostTestMessage
	}
	m, gap := state.messages, ui.PageTheme().Metrics.GapItem
	chrome.hostTestButton, chrome.hostTestMessage = ui.Box{}, ui.Box{}
	chrome.hostCancelButton, chrome.hostSubmitButton = ui.Box{}, ui.Box{}
	ui.Row().Fill().Items(ui.Center).Gap(gap).Children(func() {
		if state.hostTestAvailable() {
			chrome.hostTestButton = ui.Button(m.HostTest).Outline().
				Hit(hitDialogTest, m.HostTest).Disabled(state.hostTest.outcome == hostTestRunning)
		}
		// The message starts half an item gap nearer than the row's gap, as the
		// painted footer's gap*1.5 from the test button did.
		failed := state.dialogError != "" && !state.hostErrorInBody()
		if failed {
			// The dialog's own error is the footer's status line, over the
			// test's result, which it hides until the form changes. The slot
			// stays, empty, for the footer's tab stops.
			chrome.hostTestMessage = ui.Slot().Width(0)
			chrome.hostTestMessage.Draw(chrome.hostTestMessageDraw)
			ui.Column().Grow(1).Justify(ui.Center).Children(func() {
				ui.TextSelectionArea(&state.dialogErrorSelection).Children(func() {
					ui.Paragraph(state.dialogError, 2).FontSize(ui.PageTheme().Metrics.FontSizeS).Weight(gfx.WeightMedium).
						Color(state.pal.danger).LineHeight(16)
				})
			})
		} else {
			chrome.hostTestMessage = ui.Slot().Grow(1).MarginLeft(gap / 2)
			chrome.hostTestMessage.Draw(chrome.hostTestMessageDraw)
		}
		chrome.hostCancelButton = ui.Button(cancel).Secondary().Hit(hitDialogCancel, cancel)
		chrome.hostSubmitButton = ui.Button(submit).Primary().Hit(hitDialogSubmit, submit)
	})
}

// drawHostTestMessage paints what the last test found into its slot and keeps
// the footer's controls in the form's tab ring.
func (state *State) drawHostTestMessage(d *ui.DrawContext) {
	chrome := &state.chrome
	form := &state.editor.form
	if chrome.hostTestButton.Valid() {
		form.addStop(hitDialogTest, chrome.hostTestButton.Rect(), false)
	}
	if chrome.hostCancelButton.Valid() {
		form.addStop(hitDialogCancel, chrome.hostCancelButton.Rect(), false)
	}
	if chrome.hostSubmitButton.Valid() {
		form.addStop(hitDialogSubmit, chrome.hostSubmitButton.Rect(), false)
	}
	state.paintHostTestMessage(d.Canvas, d.Rect)
}

// hostFormChoice declares one labelled Choice of a form page: the field title
// the form's hand-painted fields show above their control, then the Choice. The
// returned Box is the control, for the caller's Changed handling.
func hostFormChoice[T comparable](title string, height float32, value *T, choices []T, label func(T) string) ui.Box {
	theme, metrics := ui.PageTheme(), ui.PageTheme().Metrics
	var choice ui.Box
	ui.Column().Height(height).Children(func() {
		ui.Text(title).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(theme.Foreground).LineHeight(metrics.FontSizeM + 4).Ellipsis()
		choice = ui.Choice(value, choices, label).Height(metrics.ControlHeight).MarginSides(metrics.GapItem/2, 0, 0, 0)
	})
	return choice
}

// declareHostFormBody lays out the host form as one page: the connection-type
// entry, the endpoint fields, the pickers and the sections, all inside the body's own
// scroll area. The fields and selects are page controls; the controls whose
// popup carries content a page select cannot (the group, tag and icon pickers,
// the shared-password field) are painted into the slots their rows leave.
func (state *State) declareHostFormBody(title string, split, growingToFit bool) {
	editor := &state.editor
	form := &editor.form
	b := &editor.form.body
	ssh := editor.protocol.usesSSH()
	wsl := editor.protocol == protocolWSL
	local := editor.protocol == protocolLocal
	advancedHost := editor.protocol.hasAdvancedSection()
	networkHost := editor.protocol != protocolSerial && editor.protocol != protocolADB && editor.protocol != protocolWeb && !wsl && !local
	vncHost := editor.protocol == protocolVNC || editor.protocol == protocolRDP || editor.protocol == protocolSPICE
	rowHeight := float32(hostFormRowHeight)
	// The rows this frame lays out are the ones before a choice writes its new
	// value at the end of the declaration; the form paints the protocol and the
	// algorithm mode they were laid out for.
	form.layoutProtocol = editor.protocol
	form.layoutAdvancedOpen = editor.advancedOpen
	form.algoLayout = editor.algoMode
	form.loginPasswordLayout = editor.loginPasswordShown()
	form.loginPromptLayout = state.hostLoginPromptShown()
	*b = hostFormBody{}
	// The page controls this form declared last paint are stale now; a box is
	// valid only until the end of the paint that made it.
	form.passwordControl = ui.Box{}
	form.authBox, form.portsBox, form.adbBox, form.wslDistroBox, form.localShellBox = ui.Box{}, ui.Box{}, ui.Box{}, ui.Box{}, ui.Box{}
	form.baudBox = ui.Box{}
	form.encodingBox, form.snippetBox, form.iconBox = ui.Box{}, ui.Box{}, ui.Box{}
	form.idleIntervalBox, form.idleUnitBox, form.idleInputBox = ui.Box{}, ui.Box{}, ui.Box{}
	for index := range form.colorSwatchBoxes {
		form.colorSwatchBoxes[index] = ui.Box{}
	}
	form.colorPickerBox = ui.Box{}
	form.randomColorBox = ui.Box{}
	chrome := &state.chrome
	chrome.hostDialogTitle = title
	if chrome.hostFormViewportDraw == nil {
		chrome.hostFormViewportDraw = state.drawHostFormViewport
		chrome.hostFormFieldsDraw = state.drawHostFormFields
	}
	availWidth := max(form.layoutBody.Width-8, 0)
	contentHeight := state.hostFormHeight(form.sections, split, availWidth)
	scrolling := contentHeight > form.layoutBody.Height
	if scrolling {
		availWidth = max(availWidth-12, 0)
		contentHeight = state.hostFormHeight(form.sections, split, availWidth)
	}
	viewport := ui.Column().Fill()
	viewport.Children(func() {
		scroller := ui.Scroll().Fill()
		if !growingToFit {
			scroller.AlwaysScrollbars().ScrollbarSize(hostFormBarWidth).
				ScrollbarIDs(hitHostFormScrollbar, gfx.ID{}).
				ScrollbarLabels(state.chrome.hostDialogTitle, "")
		}
		form.pageScroll = scroller.ScrollState()
		form.scroller = scroller
		if form.lastError != state.dialogError {
			form.lastError = state.dialogError
			if state.hostErrorInBody() {
				form.pageScroll.ScrollToEnd()
			}
		}
		scroller.Draw(chrome.hostFormViewportDraw)
		scroller.Children(func() {
			content := ui.Column().FillWidth().MinHeight(contentHeight).PadSides(2, 4, 0, 4)
			if scrolling {
				content = content.MarginRight(12)
			}
			content.Children(func() {
				if !split {
					b.protocol = ui.Slot().Height(34).MarginSides(0, 0, 10, 0)
				}
				if editor.bootTerminal() {
					hint := state.messages.Tools.MoshHint
					if editor.etTerminal() {
						hint = state.messages.Tools.ETHint
					}
					ui.Paragraph(hint, 2).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(state.pal.muted).LineHeight(16)
				}
				b.label = ui.Slot().Height(rowHeight)
				state.declareHostTextField(b.label, &form.fieldLabel, hitDialogLabel, &editor.label, state.messages.FieldLabel, state.messages.FieldLabelPlaceholder, false, rowHeight)
				b.endpoint = ui.Slot().Height(state.hostEndpointHeight(availWidth))
				state.declareHostEndpointSlots(b.endpoint, rowHeight)
				ui.Row().Height(rowHeight).Gap(8).Children(func() {
					b.group = ui.Slot().Grow(1)
					b.tags = ui.Slot().Grow(1)
				})
				if ssh {
					state.declareSSHOTPRows()
				}
				b.detailsHeader, b.detailsIcon = state.declareHostSectionHeader(hitDialogDetails, state.messages.HostAppearanceDetails, editor.detailsOpen)
				ui.Slot().Height(advancedHeaderGap)
				state.declareHostSectionRows(editor.detailsOpen, form.sections.details, func() {
					ui.Row().Height(rowHeight).Gap(12).Children(func() {
						b.iconField = ui.Slot().Grow(1)
						state.declareHostIconPicker(b.iconField, rowHeight)
						b.colorField = ui.Slot().Grow(1).MinWidth(312).Shrink(0)
						state.declareHostColorChoice(b.colorField, rowHeight)
					})
					b.notes = ui.Slot().Height(hostNotesAreaHeight)
					state.declareHostTextAreaField(b.notes, &form.fieldNotes, hitDialogNotes, &editor.notes, state.messages.FieldHostNotes, state.messages.FieldHostNotesPlaceholder, hostNotesAreaHeight)
				})
				connectionOptions := func() {
					state.declareLoginSteps()
					transfer := editor.protocol == protocolSSH && !editor.bootTerminal()
					if transfer || state.hostShowsEncoding() {
						ui.Row().Height(rowHeight).Gap(12).Children(func() {
							if transfer {
								b.transfer = ui.Slot().Basis(0).Grow(1)
							}
							if state.hostShowsEncoding() {
								b.encoding = ui.Slot().Basis(0).Grow(1)
								state.declareHostEncodingPicker(b.encoding, rowHeight)
							}
						})
					}
					if editor.showsStartFolders() {
						state.declareHostStartFolders()
					}
					if networkHost {
						b.proxy = state.declareHostProxyRow()
					}
					if ssh || vncHost || editor.protocol == protocolWeb {
						b.jump = state.declareHostJumpRow()
					}
				}
				if !ssh {
					connectionOptions()
				}
				if advancedHost {
					b.advanced = ui.Column().FillWidth()
					advanced := b.advanced
					advanced.Children(func() {
						b.advancedHeader, b.advancedHeaderIcon = state.declareHostSectionHeader(hitDialogAdvanced, state.messages.Tools.AdvancedOptions, editor.advancedOpen)
						ui.Slot().Height(advancedHeaderGap)
						b.advancedRows = state.declareHostSectionRows(editor.advancedOpen, form.sections.advanced, func() {
							if ssh {
								connectionOptions()
								ui.Column().FillWidth().Children(func() {
									// The rows set the scroll extent. The choice overlays its
									// slot so its press still takes effect after the declaration.
									state.declareHostAlgoRows()
									ui.Column().Absolute().Left(0).Right(0).Top(0).Height(rowHeight).Children(func() {
										b.algo = state.declareHostAlgoChoice()
									})
								})
							} else if wsl {
								state.declareWSLAdvanced(rowHeight)
							} else if local {
								state.declareLocalHostAdvanced(rowHeight)
							} else {
								state.declareHostEnterKey()
								state.declareHostIdleKeepAliveRows()
							}
						})
					})
				}
				if vncHost {
					b.vncRows = ui.Slot().Height(state.desktopRowsHeight())
					b.vncRows.Children(func() { state.declareHostVNCRows() })
				}
				if state.hostErrorInBody() {
					ui.TextSelectionArea(&state.dialogErrorSelection).Children(func() {
						ui.Paragraph(state.dialogError, 2).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(state.pal.danger).LineHeight(16)
					})
					ui.Row().Height(30).Items(ui.Center).MarginSides(8, 0, 0, 0).Children(func() {
						ui.Button(state.messages.SettingsVaultForgetAll).Small().
							DangerOutline().
							Hit(hitDialogVaultForget, state.messages.SettingsVaultForgetAll)
					})
				}
				// The choices are declared after the rows they sit in: the frame that
				// delivers a click lays out what it did before it, the choice writes
				// its value at the end, and the next frame draws it.
				if editor.protocol == protocolSerial || editor.protocol == protocolTelnet {
					endpoint := b.endpoint
					endpoint.Children(func() {
						ui.Column().Absolute().Left(0).Right(0).Top(2 * rowHeight).Children(func() {
							if editor.protocol == protocolSerial {
								b.flow = state.declareHostFlowChoice()
							}
							state.declareHostDeleteKeys(&b.backspace, &b.deleteKey)
						})
					})
				}
				if b.transfer.Valid() {
					transfer := b.transfer
					transfer.Children(func() {
						b.transfer = state.declareHostTransferChoice()
					})
				}
				if !split && b.protocol.Valid() {
					protocol := b.protocol
					protocol.Children(func() {
						b.protocol = state.declareHostConnectionEntry()
					})
				}
			})
			content.DrawOver(chrome.hostFormFieldsDraw)
		})
	})
	state.declareHostCredentialMenu()
}

// drawHostFormViewport names the scroll viewport of the host form, whose title
// the declaration keeps.
func (state *State) drawHostFormViewport(d *ui.DrawContext) {
	if d.Rect.Width > 0 && d.Rect.Height > 0 {
		d.Canvas.HitWithOptions(hitHostFormViewport, d.Rect, state.chrome.hostDialogTitle, gfx.HitOptions{Role: gfx.RoleGroup})
	}
}

// drawHostFormFields paints the form's controls into the slots the page laid
// out.
func (state *State) drawHostFormFields(d *ui.DrawContext) {
	state.paintHostFormFields(d.Canvas)
}

// hostFormBarWidth is the form's scroll bar: it keeps a strip the same width as
// the hosts list's bar.
const hostFormBarWidth = float32(10)

// hostDialogTitle is the form's title, by the mode the dialog is open in.
func (state *State) hostDialogTitle() string {
	switch state.hostDialogMode {
	case hostDialogEdit:
		return state.messages.EditHostTitle
	case hostDialogCopy:
		return state.messages.CopyHostTitle
	}
	return state.messages.DialogTitle
}

// paintHostFormFields keeps the page's controls in the form's tab ring and
// paints the controls whose popup carries content a page select cannot.
func (state *State) paintHostFormFields(canvas *gfx.Canvas) {
	editor := &state.editor
	form := &editor.form
	if form.scroller.Valid() {
		form.viewport = form.scroller.Rect()
	}
	if form.sidebarBox.Valid() {
		form.sidebarViewport = form.sidebarBox.Rect()
		if form.sidebarSearchBox.Valid() {
			form.addSidebarStop(hitHostTypeSearch, form.sidebarSearchBox.Rect())
		}
		focused := canvas.Focused()
		for i := 0; i < form.sidebarItemCount; i++ {
			if !form.sidebarItemBoxes[i].Valid() {
				continue
			}
			id := hitHostTypeChoice.At(int(form.sidebarItemKinds[i]))
			rect := form.sidebarItemBoxes[i].Rect()
			form.addSidebarStop(id, rect)
			if focused == id && form.lastFocus != id {
				form.lastFocus = id
				if form.revealSidebar(rect) {
					canvas.RequestFrameIn(time.Nanosecond)
				}
			}
		}
	} else {
		form.sidebarViewport = gfx.Rect{}
	}
	if form.pageScroll != nil {
		form.offset, form.maxOffset = form.pageScroll.Offset, form.pageScroll.Max()
	}
	editor.form.clipped = true
	// The endpoint's page text fields, and the label, are stops even while they
	// lie outside the clipped viewport.
	for i := 0; i < form.body.fieldCount; i++ {
		ref := form.body.fields[i]
		state.revealHostField(canvas, ref.id, ref.field.box.Rect())
	}
	if form.authBox.Valid() {
		state.rememberHostPageSelect(canvas, form.authBox, hitDialogAuth)
	}
	if form.portsBox.Valid() {
		state.rememberHostPageSelect(canvas, form.portsBox, hitDialogPortsTrigger)
	}
	if form.adbBox.Valid() {
		state.rememberHostPageSelect(canvas, form.adbBox, hitDialogADBDevices)
	}
	if form.baudBox.Valid() {
		state.rememberHostPageSelect(canvas, form.baudBox, hitDialogBaud)
	}
	if form.wslDistroBox.Valid() {
		state.rememberHostPageSelect(canvas, form.wslDistroBox, hitDialogWSLDistro)
	}
	if form.localShellBox.Valid() {
		state.rememberHostPageSelect(canvas, form.localShellBox, hitDialogLocalShell)
	}
	if (form.layoutProtocol != protocolSSH || form.layoutAdvancedOpen) && form.encodingBox.Valid() {
		state.rememberHostPageSelect(canvas, form.encodingBox, hitDialogEncoding)
	}
	if form.layoutAdvancedOpen && form.snippetBox.Valid() {
		state.rememberHostPageSelect(canvas, form.snippetBox, hitDialogLoginSnippet)
	}
	if editor.detailsOpen && form.iconBox.Valid() {
		state.rememberHostPageSelect(canvas, form.iconBox, hitDialogIcon)
	}
	if form.layoutAdvancedOpen {
		state.rememberHostIdleSelects(canvas)
	}
	if editor.detailsOpen {
		state.rememberHostColor(canvas)
	}
	// Paint the sections this frame's body laid out, as the hand-painted
	// endpoint rows paint the protocol now in effect.
	protocol := form.layoutProtocol
	vncHost := protocol == protocolVNC || protocol == protocolRDP || protocol == protocolSPICE
	b := &editor.form.body
	state.paintHostEndpointRows(canvas)
	state.paintHostGroupPicker(canvas, b.group.Rect())
	state.paintHostTags(canvas, b.tags.Rect())
	state.paintHostSectionHeader(canvas, hitDialogDetails, b.detailsHeader, b.detailsIcon, form.sections.details)
	if !protocol.usesSSH() || form.layoutAdvancedOpen {
		if b.proxy.Valid() {
			state.paintHostProxyRow(canvas)
		}
		if b.jump.Valid() {
			state.paintHostJumpRow(canvas)
		}
	}
	if vncHost {
		state.paintVNCRows(canvas)
	}
	if protocol.hasAdvancedSection() {
		if form.layoutAdvancedOpen && b.startHeader.Valid() {
			state.paintHostSectionHeader(canvas, hitStartFolders, b.startHeader, b.startIcon, form.sections.folders)
			if b.startBrowse.Valid() && editor.startFoldersOpen {
				state.rememberHostControl(hitStartBrowse, b.startBrowse.Rect())
			}
		}
		state.paintAdvancedSection(canvas)
	}
	// The checkboxes and the choices are the page's controls: keep them in the form's
	// stops, by the identity their paint reported.
	state.rememberDialogChecks()
	if b.protocol.Valid() {
		state.rememberHostControl(hitDialogConnectionType, b.protocol.Rect())
	}
	if b.flow.Valid() {
		state.rememberHostChoice(canvas, b.flow.Rect(), &editor.form.choiceIDs.flow, state.hostFlowChoiceLabel(editor.flow))
	}
	if b.backspace.Valid() {
		state.rememberHostChoice(canvas, b.backspace.Rect(), &editor.form.choiceIDs.backspace, state.hostBackspaceChoiceLabel(editor.deleteKeys.Backspace))
	}
	if b.deleteKey.Valid() {
		state.rememberHostChoice(canvas, b.deleteKey.Rect(), &editor.form.choiceIDs.deleteKey, state.hostDeleteKeyChoiceLabel(editor.deleteKeys.Delete))
	}
	if form.layoutAdvancedOpen && b.enterKey.Valid() {
		state.rememberHostChoice(canvas, b.enterKey.Rect(), &editor.form.choiceIDs.enterKey, enterKeyLabel(editor.enterCRLF))
	}
	if form.layoutAdvancedOpen && b.receiveNewline.Valid() {
		state.rememberHostChoice(canvas, b.receiveNewline.Rect(), &editor.form.choiceIDs.receiveNewline, receiveNewlineLabel(editor.receiveCRLF))
	}
	if form.layoutAdvancedOpen && b.transfer.Valid() {
		state.rememberHostChoice(canvas, b.transfer.Rect(), &editor.form.choiceIDs.transfer, state.hostTransferChoiceLabel(editor.transfer))
	}
	if form.layoutAdvancedOpen && b.algo.Valid() {
		state.rememberHostChoice(canvas, b.algo.Rect(), &editor.form.choiceIDs.algo, state.hostAlgoChoiceLabel(editor.algoMode))
	}
	if form.layoutAdvancedOpen && editor.form.algoBody.loginPolicy.Valid() {
		state.rememberHostChoice(canvas, editor.form.algoBody.loginPolicy.Rect(), &editor.form.choiceIDs.loginPolicy, state.hostLoginPolicyChoiceLabel(editor.loginFailurePolicy))
	}
	if form.layoutAdvancedOpen && editor.form.algoBody.backspace.Valid() {
		state.rememberHostChoice(canvas, editor.form.algoBody.backspace.Rect(), &editor.form.choiceIDs.backspace, state.hostBackspaceChoiceLabel(editor.deleteKeys.Backspace))
	}
	if form.layoutAdvancedOpen && editor.form.algoBody.deleteKey.Valid() {
		state.rememberHostChoice(canvas, editor.form.algoBody.deleteKey.Rect(), &editor.form.choiceIDs.deleteKey, state.hostDeleteKeyChoiceLabel(editor.deleteKeys.Delete))
	}
	editor.form.clipped = false
}

// declareDeleteHostDialog declares the delete confirmation as a dialog of the
// workbench page.
func (state *State) declareDeleteHostDialog() {
	body := float32(0)
	if state.dialogError != "" {
		body = 20
	}
	if state.hostsPanel.batchDelete {
		body += float32(min(len(state.hostActionIDs), 7)*23 + 10)
	}
	if state.hostDeleteEmptyGroupsLabel() != "" {
		body += dialogCheckRowHeight
	}
	viewport := dialogViewport()
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), viewport, 520, state.hostDialogText, body)
	dialog := ui.Dialog(ui.DialogSpec{
		Title: state.messages.DeleteHostTitle, Description: state.hostDialogText,
		Width: 520, Height: height, Layer: dialogLayer,
		Scope: dialogScope, DismissID: hitHostDeleteDismiss, CloseID: hitHostDeleteClose, InitialFocusID: hitHostDeleteCancel,
	})
	dialog.Body(func() { state.declareDeleteHostBody() })
	dialog.Footer(func() {
		state.dialogActionFooter(components.ButtonAction{ID: hitHostDeleteCancel, Label: state.messages.Cancel, Variant: components.ButtonSecondary},
			components.ButtonAction{ID: hitHostDeleteConfirm, Label: state.messages.DeleteHostConfirm, Variant: components.ButtonDanger},
		)
	})
}

// declareDeleteHostBody lays out the confirmation's error line, when the host
// could not be deleted.
func (state *State) declareDeleteHostBody() {
	emptyGroupsLabel := state.hostDeleteEmptyGroupsLabel()
	if !state.hostsPanel.batchDelete && state.dialogError == "" && emptyGroupsLabel == "" {
		return
	}
	ui.Column().Fill().Children(func() {
		if state.hostsPanel.batchDelete {
			ui.Scroll().Grow(1).MinHeight(0).FillWidth().Scrollbars().Children(func() {
				for _, id := range state.hostActionIDs {
					if host, ok := state.hostByID(id); ok {
						name := state.hostPrivacySemanticLabel(host)
						ui.Text(name).FontSize(metrics.FontSizeM).Color(state.pal.text).LineHeight(23).Ellipsis()
					}
				}
			})
		}
		if emptyGroupsLabel != "" {
			state.declareDialogCheck(hitHostDeleteEmptyGroups, emptyGroupsLabel, state.hostDeleteEmptyGroups, dialogCheckGapAbove, dialogCheckGapBelow)
		}
		if state.dialogError != "" {
			ui.TextSelectionArea(&state.dialogErrorSelection).Children(func() {
				ui.Text(state.dialogError).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(state.pal.danger).LineHeight(20)
			})
		}
	})
}

// declareMoveHostGroupDialog declares the move/rename group dialog as a dialog
// of the workbench page.
func (state *State) declareMoveHostGroupDialog() {
	if state.groupActions.op == hostGroupDelete {
		state.declareHostGroupDeleteDialog()
		return
	}
	layout := dialogContentRect(ui.Canvas(), *ui.PageTheme(), dialogViewport(), 460, "", 90)
	title, submit, label := state.messages.MoveGroupTitle, state.messages.MoveGroupSubmit, state.messages.MoveGroupField
	switch state.groupActions.op {
	case hostGroupRename:
		title, submit, label = state.messages.HostGroupActions.Rename, state.messages.HostGroupActions.Save, state.messages.HostGroupActions.Name
	case hostGroupCreateChild:
		title, submit, label = state.messages.HostGroupActions.NewChild, state.messages.HostGroupActions.Create, state.messages.HostGroupActions.Name
	case hostGroupCreateRoot:
		title, submit, label = state.messages.NewGroup, state.messages.HostGroupActions.Create, state.messages.HostGroupActions.Name
	case hostGroupRelocate:
		title, submit, label = state.messages.HostGroupActions.Move, state.messages.MoveGroupSubmit, state.messages.HostGroupActions.Parent
	}
	description := ""
	if state.groupActions.op != hostGroupMoveHosts {
		description = elide(ui.Canvas(), state.groupActions.path, ui.PageTheme().Metrics.FontSizeM, gfx.WeightRegular, layout.Header.Width)
	}
	viewport := dialogViewport()
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), viewport, 460, description, 90)
	// No scrim dismiss: a press beside the form must not discard its input.
	dialog := ui.Dialog(ui.DialogSpec{
		Title: title, Description: description, Width: 460, Height: height, Layer: dialogLayer,
		Scope: dialogScope, CloseID: hitMoveGroupClose, InitialFocusID: hitMoveGroupField,
	})
	dialog.Body(func() { state.declareMoveGroupBody(label, viewport) })
	dialog.Footer(func() {
		if dialogButton(state.messages.Cancel, components.ButtonSecondary, false).Clicked() {
			ui.After(func() { state.clickMoveHostGroupDialog(hitMoveGroupCancel) })
		}
		if dialogButton(submit, components.ButtonPrimary, false).Clicked() {
			ui.After(func() { state.clickMoveHostGroupDialog(hitMoveGroupSubmit) })
		}
	})
}

const (
	groupDeleteChoiceRows = float32(130) // Fixed body height of the snippet group delete dialog.
	groupDeleteNoticeLine = float32(20)
	groupDeleteNoticeGap  = float32(4)
)

// declareHostGroupDeleteDialog declares the delete-group variant of the group
// dialog: two radio choices for what happens to the hosts in it.
func (state *State) declareHostGroupDeleteDialog() {
	m := state.messages.HostGroupActions
	layout := dialogContentRect(ui.Canvas(), *ui.PageTheme(), dialogViewport(), 480, "", 0)
	description := elide(ui.Canvas(), state.groupActions.path, ui.PageTheme().Metrics.FontSizeM, gfx.WeightRegular, layout.Header.Width)
	dialog := ui.Dialog(ui.DialogSpec{
		Title: m.Delete, Description: description, Width: 480, Layer: dialogLayer,
		Scope: dialogScope, DismissID: hitMoveGroupDismiss, CloseID: hitMoveGroupClose, InitialFocusID: hitGroupDeleteParent,
	})
	dialog.Body(func() {
		choices := state.groupDeleteChoices()
		ui.Column().FillWidth().Gap(groupDeleteNoticeGap).Children(func() {
			// A deletion the parent group cannot take is refused, and the dialog
			// is the only place that can say why: it stays open, so the reason
			// goes here rather than into the status line behind the scrim.
			if state.dialogError != "" {
				ui.TextSelectionArea(&state.dialogErrorSelection).Children(func() {
					ui.Paragraph(state.dialogError, 0).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(state.pal.danger).LineHeight(groupDeleteNoticeLine)
				})
			}
			// Keep the standard radio height. Center the group by its natural
			// width, capped at the dialog body so long labels still elide.
			ui.RadioGroup().MaxWidthPercent(100).Self(ui.Center).Children(func() {
				ui.Radio(&state.groupActions.ungroup, false, choices[0], ui.WithID(hitGroupDeleteParent)).Justify(ui.Start)
				ui.Radio(&state.groupActions.ungroup, true, choices[1], ui.WithID(hitGroupDeleteUngroup)).Justify(ui.Start)
			})
		})
	})
	dialog.Footer(func() {
		if dialogButton(state.messages.Cancel, components.ButtonSecondary, false).Clicked() {
			ui.After(func() { state.clickMoveHostGroupDialog(hitMoveGroupCancel) })
		}
		if dialogButton(m.Delete, components.ButtonDanger, false).Clicked() {
			ui.After(func() { state.clickMoveHostGroupDialog(hitMoveGroupSubmit) })
		}
	})
}

// declareMoveGroupBody declares the one field the dialog shows. The relocate
// case keeps its custom parent select painted into the field's control slot.
func (state *State) declareMoveGroupBody(label string, viewport gfx.Rect) {
	if state.groupActions.op != hostGroupRelocate {
		ui.Column().Fill().Children(func() {
			state.groupActions.input.declare(state, &state.hostGroupEditor, dialogFieldSpec{
				ID: hitMoveGroupField, Label: label, Placeholder: state.messages.FieldGroupPlaceholder,
				Error: state.dialogError, Height: 90,
			})
		})
		return
	}
	column := ui.Column().Fill()
	column.Children(func() {
		state.groupActions.parentField.Error = state.dialogError
		state.groupActions.parentField.Invalid = state.dialogError != ""
		state.groupActions.parentField.For = hitMoveGroupField
		ui.FormField(&state.groupActions.parentField, label).FillWidth().Height(90).Children(func() {
			state.groupActions.slot = ui.Slot().Fill()
		})
	})
	column.DrawOver(func(d *ui.DrawContext) {
		content := state.groupActions.slot.Rect()
		content.Height = 32
		state.paintHostGroupParentSelect(d.Canvas, content, viewport)
	})
}

// hostSystemChoices are the systems whose badge a host can be given, listed A-Z
// by name. The names are the systems' own, the same in every language.
var hostSystemChoices = [...]struct {
	system sshconn.RemoteSystem
	name   string
}{
	{sshconn.SystemAIX, "AIX"},
	{sshconn.SystemAlibabaCloudLinux, "Alibaba Cloud Linux"},
	{sshconn.SystemAlma, "AlmaLinux"},
	{sshconn.SystemAlpine, "Alpine"},
	{sshconn.SystemAmazonLinux, "Amazon Linux"},
	{sshconn.SystemAnolis, "Anolis OS"},
	{sshconn.SystemArch, "Arch Linux"},
	{sshconn.SystemArtix, "Artix Linux"},
	{sshconn.SystemAzureLinux, "Azure Linux"},
	{sshconn.SystemCentOS, "CentOS"},
	{sshconn.SystemDebian, "Debian"},
	{sshconn.SystemDevuan, "Devuan"},
	{sshconn.SystemDeepin, "deepin"},
	{sshconn.SystemElementary, "elementary OS"},
	{sshconn.SystemEndeavourOS, "EndeavourOS"},
	{sshconn.SystemFedora, "Fedora"},
	{sshconn.SystemFnOS, "fnOS"},
	{sshconn.SystemFreeBSD, "FreeBSD"},
	{sshconn.SystemGentoo, "Gentoo"},
	{sshconn.SystemKali, "Kali Linux"},
	{sshconn.SystemKDENeon, "KDE neon"},
	{sshconn.SystemKubuntu, "Kubuntu"},
	{sshconn.SystemKylin, "Kylin"},
	{sshconn.SystemLinux, "Linux"},
	{sshconn.SystemMint, "Linux Mint"},
	{sshconn.SystemDarwin, "macOS"},
	{sshconn.SystemManjaro, "Manjaro"},
	{sshconn.SystemNetBSD, "NetBSD"},
	{sshconn.SystemNixOS, "NixOS"},
	{sshconn.SystemNobara, "Nobara Linux"},
	{sshconn.SystemOpenBSD, "OpenBSD"},
	{sshconn.SystemOpenEuler, "openEuler"},
	{sshconn.SystemOpenMediaVault, "OpenMediaVault"},
	{sshconn.SystemOpenSUSE, "openSUSE"},
	{sshconn.SystemOpenWrt, "OpenWrt"},
	{sshconn.SystemOracleLinux, "Oracle Linux"},
	{sshconn.SystemPopOS, "Pop!_OS"},
	{sshconn.SystemProxmox, "Proxmox VE"},
	{sshconn.SystemQNAP, "QNAP QTS"},
	{sshconn.SystemQubes, "Qubes OS"},
	{sshconn.SystemRaspberryPi, "Raspberry Pi OS"},
	{sshconn.SystemRedHat, "Red Hat"},
	{sshconn.SystemRocky, "Rocky Linux"},
	{sshconn.SystemSlackware, "Slackware"},
	{sshconn.SystemSolus, "Solus"},
	{sshconn.SystemSynology, "Synology DSM"},
	{sshconn.SystemTails, "Tails"},
	{sshconn.SystemTencentOS, "TencentOS"},
	{sshconn.SystemTrueNAS, "TrueNAS"},
	{sshconn.SystemUbuntu, "Ubuntu"},
	{sshconn.SystemUnraid, "Unraid"},
	{sshconn.SystemUOS, "UOS"},
	{sshconn.SystemESXi, "VMware ESXi"},
	{sshconn.SystemVoid, "Void Linux"},
	{sshconn.SystemWindows, "Windows"},
	{sshconn.SystemZorin, "Zorin OS"},
}

// hostSystemDisplayName is the system's own name, the same in every language.
// It returns "" for a system the list does not name.
func hostSystemDisplayName(system sshconn.RemoteSystem) string {
	for _, choice := range hostSystemChoices {
		if choice.system == system {
			return choice.name
		}
	}
	return ""
}

// hostIconLabel is the name of an icon in the list.
func (state *State) hostIconLabel(icon hostIcon) string {
	m := state.messages
	if system, ok := icon.system(); ok {
		if name := hostSystemDisplayName(system); name != "" {
			return name
		}
	}
	switch icon {
	case hostIconServer:
		return m.IconServer
	case hostIconTerminal:
		return m.IconTerminal
	case hostIconSerial:
		return m.IconSerial
	case hostIconGlobe:
		return m.IconGlobe
	case hostIconKey:
		return m.IconKey
	case hostIconDesktop:
		return m.IconDesktop
	default:
		return m.IconAuto
	}
}

// hostIconArt is what an icon looks like in the list: a system's badge, or a line
// icon. The automatic icon is the badge of the system the host was detected to
// run or, for RDP, the one its protocol implies, until there is one.
func (state *State) hostIconArt(icon hostIcon, system sshconn.RemoteSystem, protocol hostProtocol) gfx.Icon {
	if icon == hostIconAuto {
		if art, ok := systemBadgeIcon(autoIconSystem(system, protocol), state.pal.dark); ok {
			return art
		}
		if protocol.isDesktop() {
			return icons.Monitor
		}
		if protocol == protocolADB {
			return icons.Smartphone
		}
		if protocol == protocolWeb {
			return icons.Globe
		}
		return icons.Server
	}
	if system, ok := icon.system(); ok {
		art, _ := systemBadgeIcon(system, state.pal.dark)
		return art
	}
	switch icon {
	case hostIconTerminal:
		return icons.Terminal
	case hostIconSerial:
		return icons.Serial
	case hostIconGlobe:
		return icons.Globe
	case hostIconKey:
		return icons.Key
	case hostIconDesktop:
		return icons.Monitor
	}
	return icons.Server
}

var cachedHostIconChoices = buildHostIconChoices()

// hostIconChoices are the icons the list offers, in order.
func hostIconChoices() []hostIcon {
	return cachedHostIconChoices
}

func buildHostIconChoices() []hostIcon {
	choices := make([]hostIcon, 0, 1+len(hostSystemChoices)+6)
	choices = append(choices, hostIconAuto)
	for _, choice := range hostSystemChoices {
		choices = append(choices, hostIconOf(choice.system))
	}
	return append(choices, hostIconServer, hostIconTerminal, hostIconSerial, hostIconGlobe, hostIconKey, hostIconDesktop)
}

// declareHostKeyDialog declares the host-key question as a dialog of the
// workbench page. A first connection focuses Trust and Save so Enter accepts;
// a changed-key warning keeps the safe choice, Reject, focused.
func (state *State) declareHostKeyDialog() {
	m := state.messages
	session := state.promptSession()
	if session == nil {
		return
	}
	changed := session.hostKey.Changed
	title, trustLabel, initialFocus := m.HostKeyTitle, m.HostKeyTrust, hitHostKeyTrust
	if changed {
		title, trustLabel, initialFocus = m.HostKeyChangedTitle, m.HostKeyUpdateAndContinue, hitHostKeyReject
	}
	saved := 0
	if changed {
		saved = len(session.hostKey.Known)
	}
	bodyHeight := float32((3+saved)*30 - 8) // address, type, fingerprint and the saved ones
	viewport := dialogViewport()
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), viewport, 540, state.hostKeyDescription, bodyHeight)
	dialog := ui.Dialog(ui.DialogSpec{
		Title: title, Description: state.hostKeyDescription,
		Width: 540, Height: height, Layer: dialogLayer,
		Scope: dialogScope, DismissID: hitHostKeyDismiss, CloseID: hitHostKeyClose, InitialFocusID: initialFocus,
	})
	dialog.Body(func() { state.declareHostKeyBody() })
	dialog.Footer(func() {
		actions := [...]components.ButtonAction{
			{ID: hitHostKeyReject, Label: m.HostKeyReject, Variant: components.ButtonSecondary},
			{ID: hitHostKeyOnce, Label: m.HostKeyOnce, Variant: components.ButtonDefault},
			{ID: hitHostKeyTrust, Label: trustLabel},
			{ID: hitHostKeyForget, Label: m.HostKeyForget, Variant: components.ButtonDefault},
		}
		count := 3
		if canForgetServerIdentity(session) {
			count++
		}
		state.dialogActionFooter(actions[:count]...)
	})
}

// declareHostKeyBody lays out the address, type and fingerprint of the key.
// hostKeyRow is one labelled line of the host-key dialog's body.
type hostKeyRow struct{ label, value string }

func (state *State) declareHostKeyBody() {
	session := state.promptSession()
	if session == nil {
		return
	}
	m, pal := state.messages, state.pal
	// The rows reuse a slice on the state so a steady paint does not allocate
	// the list of three lines (and the saved fingerprints) every frame.
	rows := append(state.hostKeyRows[:0],
		hostKeyRow{m.FieldAddress, session.hostKey.Address},
		hostKeyRow{m.HostKeyType, session.hostKey.Type},
		hostKeyRow{m.HostKeyFingerprint, session.hostKey.Fingerprint},
	)
	labelWidth := float32(90)
	if session.hostKey.Changed {
		labelWidth = 110
		for _, fingerprint := range session.hostKey.Known {
			rows = append(rows, hostKeyRow{m.HostKeySavedFingerprint, fingerprint})
		}
	}
	state.hostKeyRows = rows
	// The user checks the fingerprint against one the server's owner gave them,
	// often by pasting it: the rows are selectable.
	ui.TextSelectionArea(&state.hostKeySelection).Fill().Gap(8).Children(func() {
		for _, row := range rows {
			ui.Row().Height(22).Gap(6).Children(func() {
				ui.Text(row.label).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.muted).LineHeight(22).Width(labelWidth).Shrink(0)
				ui.Text(row.value).FontSize(metrics.FontSizeS).Weight(gfx.WeightRegular).Color(pal.text).LineHeight(22)
			})
		}
	})
}

// declarePasswordDialog declares the authentication questions as a dialog of
// the workbench page, each in a field of its own and in the server's order.
func (state *State) declarePasswordDialog() {
	m := state.messages
	viewport := dialogViewport()
	probe := dialogContentRect(ui.Canvas(), *ui.PageTheme(), viewport, 460, state.passwordDescription, 0)
	bodyHeight := state.passwordBodyHeight(ui.Canvas(), probe.Body.Width-passwordBodyInset)
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), viewport, 460, state.passwordDescription, bodyHeight)
	initialFocus := hitPasswordField
	if state.passwordCredential != "" && state.passwordBaseIndex == 0 {
		initialFocus = hitPasswordCredentialValue
	}
	// No scrim dismiss: a press beside the dialog must not discard typed
	// credentials or cancel an active MFA/password prompt. Cancel, the close
	// button and Escape still cancel it.
	dialog := ui.Dialog(ui.DialogSpec{
		Title: state.passwordTitle(), Description: state.passwordDescription,
		Width: 460, Height: height, Layer: dialogLayer,
		Scope: dialogScope, CloseID: hitPasswordClose, InitialFocusID: initialFocus,
	})
	dialog.Body(func() { state.declarePasswordBody() })
	dialog.Footer(func() {
		if dialogButton(m.Cancel, components.ButtonSecondary, false).Clicked() {
			ui.After(func() { state.clickPassword(hitPasswordCancel) })
		}
		if dialogButton(m.Connect, components.ButtonPrimary, false).Clicked() {
			ui.After(func() { state.clickPassword(hitPasswordSubmit) })
		}
	})
	state.declarePasswordCredentialMenu()
}

// declarePasswordBody lays out one field per question, the hint and error under
// them and, when the vault can keep it, the box that offers to save it. The
// fields themselves are painted into their slots by the body's DrawOver.
func (state *State) declarePasswordBody() {
	multi := len(state.passwordQuestions) > 1
	if len(state.passwordInputs) != len(state.passwordQuestions) {
		state.passwordInputs = make([]dialogField, len(state.passwordQuestions))
	}
	state.chrome.passwordSave = ui.Box{}
	passwordIndex := state.passwordBaseIndex
	hasCredentials := len(state.credentials) > 0
	if session := state.promptSession(); session != nil && state.bitwardenAuth(session) {
		// A Bitwarden host's password comes from Bitwarden: no shared
		// credential source may bind to this endpoint.
		hasCredentials = false
	}
	column := ui.Column().Fill().PadSides(2, passwordBodyInset/2, 0, passwordBodyInset/2)
	column.Children(func() {
		for index, question := range state.passwordQuestions {
			label := strings.TrimSpace(question.Text)
			if label == "" {
				label = state.messages.PasswordLabel
			}
			if question.Context != "" {
				// What the server printed before the question, a menu of second
				// factors for one, is read before answering: in full, above the
				// field, as a terminal shows it.
				ui.KeyInt(-1 - index)
				ui.Paragraph(question.Context, passwordContextMaxLines).FontSize(metrics.FontSizeS).
					Weight(gfx.WeightRegular).Color(state.pal.text).LineHeight(passwordContextLine).
					MarginSides(0, 0, passwordContextGap, 0).FillWidth().Shrink(0)
			}
			isPasswordRow := index == passwordIndex && hasCredentials
			ui.KeyInt(index)
			row := ui.Column().Height(62).MarginSides(0, 0, 4, 0)
			if !isPasswordRow {
				row.Children(func() {
					state.passwordInputs[index].declare(state, &state.passwordFields[index], dialogFieldSpec{
						ID: hitPasswordFields.At(index + 1), Label: label, Secret: question.Secret,
						Invalid: state.passwordError != "", Height: 62,
					})
				})
				continue
			}
			if entry, ok := state.credentialByID(state.passwordCredential); ok && state.passwordCredential != "" {
				theme := ui.PageTheme()
				m := state.messages.Credentials
				invalid := state.passwordError != ""
				row.Gap(theme.Metrics.GapItem / 2).Children(func() {
					ui.Text(label).FontSize(theme.Metrics.FontSizeM).Weight(gfx.WeightMedium).Color(theme.Foreground).LineHeight(theme.Metrics.FontSizeM + 4).Ellipsis().LabelFor(hitPasswordCredentialValue)
					slot := ui.Slot().FillWidth().Height(theme.Metrics.ControlHeight)
					slot.Draw(func(d *ui.DrawContext) {
						state.passwordCredentialAnchor = d.Rect
						components.PaintInputGroup(d.Canvas, state.Theme(), d.Rect, components.InputGroupSnapshot{
							ID: hitPasswordCredentialValue, Label: label, Value: entry.Name, ReadOnly: true, Invalid: invalid,
							InlineStart: components.InputGroupSlot{
								Kind: components.InputGroupSlotButton, ID: hitPasswordCredentialClear, Icon: lucideIcons[iconClose], Label: m.SourceOwn,
								ButtonSize: components.InputGroupButtonIconXS,
							},
							InlineEnd: components.InputGroupSlot{
								Kind: components.InputGroupSlotButton, ID: hitPasswordCredential, Icon: lucideIcons[iconChevronDown], Label: m.FieldSource,
								ButtonSize: components.InputGroupButtonIconXS,
							},
						})
					})
				})
				continue
			}
			row.Children(func() {
				ctrlH := ui.PageTheme().Metrics.ControlHeight
				state.passwordInputs[index].declare(state, &state.passwordFields[index], dialogFieldSpec{
					ID: hitPasswordFields.At(index + 1), Label: label, Secret: question.Secret,
					Invalid: state.passwordError != "", Height: 62,
					Anchor: &state.passwordCredentialAnchor,
					Trailing: func() {
						ui.Button(state.messages.Credentials.FieldSource).Outline().Icon(lucideIcons[iconChevronDown]).IconOnly().Size(ctrlH, ctrlH).Hit(hitPasswordCredential, state.messages.Credentials.FieldSource)
					},
				})
			})
		}
		state.hintLineC()
		state.problemLineC(state.passwordError)
		if state.secrets.canSave {
			if multi {
				state.chrome.passwordSave = ui.Slot().Height(20).MarginSides(12, 0, 0, 0)
			} else {
				state.chrome.passwordSave = ui.Slot().Height(20).MarginSides(8, 0, 0, 0)
			}
			state.chrome.passwordSave.Children(func() {
				state.declareSaveBox(hitPasswordSave, state.messages.PasswordSave, state.passwordHintText(), hitPasswordHint)
			})
		}
	})
}

// declarePasswordCredentialMenu 在连接密码弹窗上方声明已保存共享凭证的下拉选择菜单。
func (state *State) declarePasswordCredentialMenu() {
	if !state.passwordCredentialOpen || len(state.credentials) == 0 {
		return
	}
	anchor := state.passwordCredentialAnchor
	if anchor.Width <= 0 {
		return
	}
	session := state.promptSession()
	m := state.messages.Credentials
	candidates := state.passwordCredentialCandidates(session)
	var rows menuRows
	rows.add(components.ContextMenuItem{
		ID: hitPasswordCredentialOwn, Label: m.SourceOwn, Kind: components.ContextMenuRadio,
		Checked: state.passwordCredential == "", Selected: state.passwordCredential == "",
	})
	for index, entry := range candidates {
		label := entry.Name
		if entry.User != "" {
			label = fmt.Sprintf("%s (%s)", entry.Name, entry.User)
		}
		rows.add(components.ContextMenuItem{
			ID: hitPasswordCredentialItems.At(index), Label: label, Kind: components.ContextMenuRadio,
			Checked: entry.ID == state.passwordCredential, Selected: entry.ID == state.passwordCredential,
		})
	}
	ui.PopupLayer(dialogLayer)
	ui.MenuAt(&state.passwordCredentialOpen, anchor, func(menu *ui.MenuItems) {
		menu.WidthRange(anchor.Width, anchor.Width)
		rows.declare(state.after, menu, func(id gfx.ID) {
			state.clickPassword(id)
		})
	})
}

const (
	// passwordBodyInset is the password body's left and right padding together.
	passwordBodyInset = float32(8)
	// A question's context lines: their height, the most shown, and the gap
	// to the field under them.
	passwordContextLine     = float32(18)
	passwordContextMaxLines = 12
	passwordContextGap      = float32(6)
)

// passwordTitle names what the round asks for: a password when one of its
// questions is one, otherwise a later step such as choosing or entering a
// second factor.
func (state *State) passwordTitle() string {
	if len(state.passwordQuestions) > 0 && state.passwordVerificationOnly {
		return state.messages.VerificationTitle
	}
	return state.messages.PasswordTitle
}

// passwordBodyHeight is tall enough for every question's context and field,
// the error line and the box that offers to save the password. width is where
// the context lines wrap.
func (state *State) passwordBodyHeight(canvas *gfx.Canvas, width float32) float32 {
	return state.passwordFieldsHeight() + state.passwordContextHeight(canvas, width)
}

// passwordContextHeight is the room the questions' context lines take,
// wrapped at width the way they are drawn.
func (state *State) passwordContextHeight(canvas *gfx.Canvas, width float32) float32 {
	height := float32(0)
	for _, question := range state.passwordQuestions {
		if question.Context == "" {
			continue
		}
		state.passwordContextScratch = canvas.WrapLines(state.passwordContextScratch[:0], question.Context,
			metrics.FontSizeS, gfx.WeightRegular, max(width, 1), passwordContextMaxLines)
		height += float32(len(state.passwordContextScratch))*passwordContextLine + passwordContextGap
	}
	return height
}

// passwordFieldsHeight is the body without context lines: the fields, hint,
// error and save rows.
func (state *State) passwordFieldsHeight() float32 {
	count := max(len(state.passwordQuestions), 1)
	if count == 1 {
		// One field is 62 high plus its 4px bottom margin. The hint line under
		// it, the error line, when present, and the save box follow directly;
		// no large fixed gap is reserved for an error that may never appear.
		height := float32(66)
		if !state.secrets.canSave && state.passwordHintText() != "" {
			height += 18
		}
		if state.passwordError != "" {
			height += 18
		}
		if state.secrets.canSave {
			height += 28 // 8px above the 20px save row
		}
		return height
	}
	// Several fields follow the form dialog's rhythm: 62 pixel rows four
	// apart, then the error line and the save box.
	height := float32(count*66 + 2)
	if state.passwordError != "" {
		height += 18
	}
	if state.secrets.canSave {
		height += 32
	}
	return height
}

// passwordHintText is the guidance about submitting and saving: a help icon on
// the save box when it can save, otherwise a line under the field. A
// multi-field round shows none; its labels and buttons are explanation enough.
func (state *State) passwordHintText() string {
	hint := state.messages.PasswordHint
	switch {
	case state.secrets.canSave:
	default:
		hint = state.messages.PasswordHintUnsaved
	}
	if len(state.passwordQuestions) > 1 {
		hint = ""
	}
	return hint
}

// hintLineC declares the hint row under the fields. The field's description
// slot would draw past its fixed 62 pixel slot onto the error line, so the
// hint is a row of its own.
func (state *State) hintLineC() {
	if state.secrets.canSave {
		return
	}
	if hint := state.passwordHintText(); hint != "" {
		ui.Text(hint).FontSize(metrics.FontSizeS).Weight(gfx.WeightRegular).Color(state.pal.muted).LineHeight(18)
	}
}

func (state *State) declareKeyPassphraseDialog() {
	m := state.messages
	viewport := dialogViewport()
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), viewport, 540, state.keyPassphraseDescription, state.secretFieldBody(state.keyPassphraseError))
	dialog := ui.Dialog(ui.DialogSpec{
		Title: m.KeyPassphraseTitle, Description: state.keyPassphraseDescription,
		Width: 540, Height: height, Layer: dialogLayer,
		Scope: dialogScope, DismissID: hitKeyPassphraseDismiss, CloseID: hitKeyPassphraseClose,
		InitialFocusID: hitKeyPassphraseField,
	})
	dialog.Body(func() {
		column := ui.Column().Fill().PadSides(2, 4, 0, 4)
		column.Children(func() {
			state.keyPassphraseInput.declare(state, &state.keyPassphrase, dialogFieldSpec{
				ID: hitKeyPassphraseField, Label: m.KeyPassphraseLabel, Description: m.KeyPassphraseHint,
				Secret: true, Invalid: state.keyPassphraseError != "", Height: 62,
			})
			if state.keyPassphraseError != "" {
				ui.TextSelectionArea(&state.keyPassphraseErrorSelection).Children(func() {
					ui.Text(state.keyPassphraseError).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(state.pal.danger).LineHeight(18).MarginSides(12, 0, 0, 0)
				})
			}
			if state.secrets.canSave {
				// The save box sits 99 pixels below the body's top, as it always has.
				if state.keyPassphraseError != "" {
					ui.Slot().Height(5)
				} else {
					ui.Slot().Height(35)
				}
				state.declareSaveBox(hitKeyPassphraseSave, m.KeyPassphraseSave, "", gfx.ID{})
			}
		})
	})
	dialog.Footer(func() {
		state.dialogActionFooter(components.ButtonAction{ID: hitKeyPassphraseSkip, Label: m.KeyPassphraseSkip, Variant: components.ButtonSecondary},
			components.ButtonAction{ID: hitKeyPassphraseSubmit, Label: m.KeyUnlock},
		)
	})
}
