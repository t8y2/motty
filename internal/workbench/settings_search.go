package workbench

import (
	"strings"
	"time"

	"motty/internal/i18n"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
)

// Searching the settings. The search box above the category list looks through
// every setting's name and explanation. While a query is up the list shows the
// matches, each with the category it lives in; moving through them previews
// that category scrolled to the setting and rings it, and opening one leaves the
// search on the page it found.

// settingsSearchHits is the place of the controls this file paints.
var settingsSearchHits = tree.Feature("settings-search")

var (
	hitSettingsSearch     = tree.ID(settingsSearchHits, "settings-search")
	hitSettingsResultList = tree.Sub(settingsSearchHits, tree.Name("settings-result"))
)

// maxSettingsEntries bounds the index: the settings, the assistant's groups,
// one entry per keyboard shortcut and what the About page holds. The test keeps
// a quarter of it free, so adding entries fails loudly here instead of becoming
// silently unsearchable when the array fills.
const maxSettingsEntries = 512

// settingsNavResultHeight is the room a match takes in the category list: its
// name over the category it lives in.
const (
	settingsNavResultHeight = float32(50)
	settingsNavResultStep   = settingsNavResultHeight + settingsNavEntryGap
)

// settingsLocateHold is how long the page rings a setting after a result opens
// it, so the eye can find it on a page full of similar rows.
const settingsLocateHold = 1500 * time.Millisecond

// settingsEntry is one thing a user may look for.
type settingsEntry struct {
	category    settingsCategory
	label       string
	description string
	// search is wording a user may know a setting by although the page no longer
	// shows it, such as the old name of a renamed setting.
	search string
	// anchor is the text the page paints where the entry lives (a row's name or
	// a group's title), which is what a result scrolls to.
	anchor string
	// tab is the sub-page of the category the entry lives on, for a category
	// that has them.
	tab settingsTab
}

// settingsUI is the state of searching, and of scrolling to a result.
type settingsUI struct {
	search text.Editor
	// tabChoice is what the strip of the shown category's sub-pages binds to.
	tabChoice settingsTab
	// searchField is the page text field over search, bound when first declared.
	// searchKey is its key handler, kept so the field gets the same function on
	// every paint.
	searchField ui.Field
	searchBound bool
	searchKey   func(gfx.KeyEvent) gfx.EventResult

	// results are what the query found, built when the query or the language
	// last changed.
	raw      string // the box's text the results were built for
	empty    string // what to say when nothing matched
	language i18n.Language
	built    bool
	count    int
	results  [maxSettingsEntries]settingsEntry
	// selected is the result the arrows and the page preview are on, or -1 when
	// the search has not moved into the list yet.
	selected int

	// jump is the anchor the next paint scrolls to; jumped says it has, so one
	// more paint follows. locate is the anchor the page rings as the result it
	// reached: it stays while the results are up and becomes a timed flash once
	// one opens. locateUntil is when that flash ends and locateArmed that its
	// frame has been asked for.
	jump         string
	jumped       bool
	locate       string
	locateSticky bool
	locateArmed  bool
	locateUntil  time.Duration

	// The category list scrolls on its own when there are more categories than
	// the window can show: navScroll is its offset, navContent and navView how
	// tall its rows and its window were when last painted, and navRect where the
	// pointer has to be for the wheel to move it rather than the page.
	navScroll  float32
	navContent float32
	navView    float32
	navRect    gfx.Rect

	// pageView is how tall the page's own window was when it was last painted:
	// the workspace content box, inside the slot's border. The wheel and the
	// paint both clamp to it, so the end of the page is reachable either way.
	pageView float32
	// pageFocus is the keyboard focus the last paint saw; a change is a move
	// the page brings into view (followSettingsFocus).
	pageFocus gfx.ID
	// revealing says the focus is still being brought into view: a control the
	// scroll hid entirely is reached a row at a time, one paint each.
	revealing bool

	// pageMotion and navMotion are how the next target change is presented: a
	// wheel notch eases over settingsWheelMotion, while a trackpad's precise
	// delta and a programmatic jump leave the zero motion, which lands at once.
	// The last wheel's motion stays in the view between frames, so the whole
	// move keeps its curve; every programmatic move clears it.
	pageMotion, navMotion gfx.Motion
	// navFocusView is the list's height when the focused entry was last kept
	// in view, so a window that got shorter under it can be told apart.
	navFocusView float32
	// pageShown and navShown are the offsets the last declaration laid out at:
	// on the way to a target they are the animated values, and the search anchor
	// is measured from the page's.
	pageShown, navShown float32

	// aboutCopied says the About page's build facts have been put on the
	// clipboard in this visit, so its button says so.
	aboutCopied bool
	// demo is the row demo that is open, if one is.
	demo settingsDemoUI
	// demoHover is where the mouse is for the demos' ▶s.
	demoHover settingsDemoHover
	// aboutSelection is what the user selected of the build's facts, to copy it.
	aboutSelection ui.TextSelectionState

	// controls are the page's controls, recorded while it is declared and
	// painted once it is laid out.
	controls []settingsControl
	// sheet is the editor that covers the page, if any, and sheetWidth the
	// width its column was laid out at.
	sheet      settingsSheet
	sheetWidth float32
	// sheetOpener is the control that had the focus as the sheet opened, and
	// sheetFocus the focus the next paint gives: Back on the way in, the
	// opener on the way out.
	sheetOpener, sheetFocus gfx.ID
	// pictures are the picture rows the page declared, for the arrow keys.
	pictures []settingsPictureGroup
	actions  []components.ButtonAction
	colors   []gfx.Color

	// declared is what the last declaration laid out: its scrolling column, the
	// navigation list and the search anchor, read once the page has ended.
	declared settingsPage
}

// settingsSearching reports whether the page shows search results, and brings
// the results up to date with the box.
func (state *State) settingsSearching() bool {
	view := &state.settings
	raw := view.search.String()
	if view.built && raw == view.raw && state.language == view.language {
		return true
	}
	query := strings.ToLower(strings.TrimSpace(raw))
	if query == "" {
		// Emptying the box puts the categories back as clearing it does: the
		// list shows the category the results left the page on.
		was := view.built
		view.built, view.count, view.raw = false, 0, ""
		if was {
			view.selected = -1
			view.jump, view.locate = "", ""
			view.locateSticky, view.locateArmed, view.locateUntil = false, false, 0
			view.navScroll, view.navMotion = 0, gfx.Motion{}
			state.revealSettingsCategory()
		}
		return false
	}
	view.raw, view.language, view.built, view.count = raw, state.language, true, 0
	// A new query starts the list over: no row is chosen, the page keeps the
	// setting it was on, and the list shows the first matches.
	view.selected = -1
	view.jump, view.locate = "", ""
	view.locateSticky, view.locateArmed, view.locateUntil = false, false, 0
	view.navScroll = 0
	view.navMotion = gfx.Motion{}
	terms := strings.Fields(query)
	state.eachSettingsEntry(func(entry settingsEntry) {
		if view.count == len(view.results) {
			return
		}
		haystack := strings.ToLower(entry.label + " " + entry.description + " " + entry.search + " " + state.settingsCategoryName(entry.category))
		for _, term := range terms {
			if !strings.Contains(haystack, term) {
				return
			}
		}
		view.results[view.count] = entry
		view.count++
	})
	view.empty = strings.Replace(state.messages.Tools.SearchEmptyFmt, "%s", strings.TrimSpace(raw), 1)
	return true
}

// eachSettingsEntry lists every setting of the page in the order the categories
// are shown.
func (state *State) eachSettingsEntry(add func(settingsEntry)) {
	m, tools, ai := state.messages, state.messages.Tools, state.messages.AISettings
	m2 := state.messages.Autofill
	// tab is the sub-page the entries added next live on; it is set before
	// the entries of a category that has sub-pages, and put back after.
	tab := settingsTabNone
	inner := add
	add = func(entry settingsEntry) {
		if entry.tab == settingsTabNone {
			entry.tab = tab
		}
		inner(entry)
	}
	row := func(category settingsCategory, label, description string) {
		add(settingsEntry{category: category, label: label, description: description, anchor: label})
	}
	rowSearch := func(category settingsCategory, label, description, search string) {
		add(settingsEntry{category: category, label: label, description: description, search: search, anchor: label})
	}
	group := func(category settingsCategory, anchor, label, description string) {
		add(settingsEntry{category: category, label: label, description: description, anchor: anchor})
	}
	group(settingsGeneral, m.SettingsSecLanguage, m.SettingsSecLanguage, "")
	group(settingsGeneral, m.SettingsSecStartExit, m.SettingsSecStartExit, "")
	group(settingsGeneral, m.SettingsSecNotify, m.SettingsSecNotify, "")
	group(settingsGeneral, m.SettingsSecWorkspace, m.SettingsSecWorkspace, "")
	if !state.terminalOnly {
		group(settingsGeneral, m.SettingsSecToolbars, m.SettingsSecToolbars, "")
	}
	row(settingsGeneral, m.SettingsLanguage, "")
	rowSearch(settingsGeneral, m.SettingsInterface, "", "terminal only minimal focus warp interface mode")
	row(settingsGeneral, m.SettingsOutputAlerts, m.SettingsOutputAlertsDescription)
	row(settingsGeneral, m.SettingsToastPosition, "")
	row(settingsGeneral, m.SettingsFileRenameOnClick, m.SettingsFileRenameOnClickDescription)

	if state.options.StartAtLogin != nil {
		row(settingsGeneral, tools.GeneralLogin, "")
	}
	if state.options.D3D11Renderer {
		rowSearch(settingsGeneral, m.SettingsD3D11Memory, m.SettingsD3D11MemoryDescription, "graphics GPU memory")
	}
	if state.options.SetTrayIcon != nil {
		row(settingsGeneral, tools.GeneralTrayIcon, tools.GeneralTrayIconDescription)
	}
	if state.jmsHandlerOffered() {
		rowSearch(settingsGeneral, tools.GeneralJMSHandler, "", "jumpserver jms protocol scheme link handler")
	}
	if state.closeActionVisible() {
		row(settingsGeneral, tools.GeneralClose, "")
	}
	row(settingsGeneral, tools.GeneralKeepWindows, tools.GeneralKeepWindowsDescription)
	row(settingsGeneral, m.SettingsWorkspaceMaxPanes, m.SettingsWorkspaceMaxPanesDescription)
	if state.options.NewWindow != nil {
		row(settingsGeneral, tools.GeneralRelaunch, "")
	}
	if !state.terminalOnly {
		for _, label := range []string{m.Toolbars.Window, m.Toolbars.Terminal, m.Toolbars.SFTP} {
			row(settingsGeneral, label, m.Toolbars.Description)
		}
		group(settingsGeneral, m.Toolbars.Window, m.HostsPanel.FloatRDP, m.HostsPanel.FloatRDPDescription)
		row(settingsGeneral, m.SettingsSidebar, m.SettingsSidebarHint)
		group(settingsGeneral, m.SettingsSidebar, m.HideAppNavigation, m.HideAppNavigationDescription)
		if state.options.OpenContentWindow != nil {
			mw := m.ModuleWindows
			moduleAlias := "separate window pop out detach floating 独立窗口 弹出 分离 弹窗 視窗 彈出"
			rowSearch(settingsGeneral, mw.Group, mw.GroupDescription, moduleAlias)
			for mod := detachableModule(0); mod < detachableModuleCount; mod++ {
				group(settingsGeneral, mw.Group, state.moduleLabel(mod), state.moduleDescription(mod))
			}
		}
	}
	row(settingsGeneral, tools.DiagnosticsRow, tools.DiagnosticsDescription)
	// The Theme section shares its name with its first row, which the row's
	// entry finds.
	group(settingsAppearance, m.SettingsSecShape, m.SettingsSecShape, "")
	group(settingsAppearance, m.SettingsSecText, m.SettingsSecText, "")
	if state.appearanceMode == appearanceCustom {
		group(settingsAppearance, m.Themes.InterfaceColors, m.Themes.InterfaceColors, "")
		row(settingsAppearance, m.Themes.InterfaceBackgroundOpacity, m.Themes.InterfaceOpacityDescription)
	}
	if state.appearanceMode == appearanceCustom || state.canSetTerminalTransparency() || state.options.WindowControls {
		group(settingsAppearance, m.SettingsSecWindow, m.SettingsSecWindow, "")
	}
	if state.options.WindowControls {
		rowSearch(settingsAppearance, m.SettingsWindowButtons, "", "window buttons traffic lights close minimize maximize titlebar")
	}
	group(settingsAppearance, settingsAppearanceTabsAnchor, m.SettingsSecTabs, "")
	row(settingsAppearance, m.SettingsAppearance, "")
	if state.canSetTerminalTransparency() {
		rowSearch(settingsAppearance, m.SettingsTransparency, m.SettingsTransparencyDescription, "opacity transparency translucent")
		if state.options.WindowBlur {
			rowSearch(settingsAppearance, m.SettingsTerminalBlur, m.SettingsTerminalBlurDescription, "blur frosted glass")
		}
	}
	rowSearch(settingsAppearance, m.SettingsCorners, "", "round square rounded corner radius")
	rowSearch(settingsAppearance, m.SettingsIconColor, m.SettingsIconColorDescription, "logo icon taskbar dock tray")
	rowSearch(settingsAppearance, m.SettingsLogoSize, m.SettingsLogoSizeDescription, "logo wordmark size small standard large compact")
	rowSearch(settingsAppearance, m.SettingsAnimationsOff, "", "motion animation reduce transition")
	row(settingsAppearance, m.SettingsTextSize, "")
	if state.interfaceFontRowVisible() {
		row(settingsAppearance, m.SettingsInterfaceFont, "")
	}
	if !state.terminalOnly {
		row(settingsAppearance, m.SettingsToolbarPosition, m.SettingsToolbarPositionDescription)
	}
	row(settingsAppearance, m.SettingsTabOrientation, "")
	row(settingsAppearance, m.SettingsTabIcons, "")
	row(settingsAppearance, m.SettingsTabHover, "")
	if state.tabOrientation == tabsHorizontal {
		row(settingsAppearance, m.SettingsHorizontalTabWidthMode, m.SettingsHorizontalTabWidthModeDescription)
		row(settingsAppearance, m.SettingsHorizontalTabWidth, m.SettingsHorizontalTabWidthDescription)
	} else {
		row(settingsAppearance, m.SettingsTabsAutoHide, m.SettingsTabsAutoHideDescription)
		row(settingsAppearance, m.SettingsTabsGrouping, m.SettingsTabsGroupingDescription)
	}

	if state.options.SetGlobalToggleShortcut != nil {
		rowSearch(settingsShortcuts, m.ShortcutGlobalToggle, m.ShortcutGlobalToggleDescription, "global hotkey summon toggle show hide quake 全局 热键 呼出 隐藏 唤出")
	}
	row(settingsShortcuts, m.ShortcutsTerminalPriority, m.ShortcutsTerminalPriorityDescription)
	if state.closeTabCtrlW() {
		row(settingsShortcuts, m.ShortcutsCtrlWCloseTab, m.ShortcutsCtrlWCloseTabDescription)
	}
	if primaryModifier == gfx.ModifierMeta {
		rowSearch(settingsShortcuts, m.ShortcutsDesktopCommandCtrl, m.ShortcutsDesktopCommandCtrlDesc, "remote desktop rdp command cmd ctrl windows copy paste save open new redo control 远程桌面 复制 粘贴 保存 打开 新建 重做")
	}
	for action := shortcutAction(1); action < shortcutActionCount; action++ {
		row(settingsShortcuts, state.shortcutActionLabel(action), state.shortcuts.labels[action])
	}
	for _, help := range state.completionKeys() {
		row(settingsShortcuts, help.label, help.keys+" "+help.description)
	}
	// Terminal, in the order and on the sub-pages its page shows them.
	tab = settingsTabTerminalDisplay
	group(settingsTerminal, tools.SchemeGroup, tools.SchemeGroup, tools.SchemeDescription)
	group(settingsTerminal, m.SettingsSecFont, m.SettingsSecFont, "")
	row(settingsTerminal, m.SettingsTerminalFontSize, "")
	row(settingsTerminal, tools.LineHeightRow, "")
	row(settingsTerminal, m.SettingsTerminalFontFamily, "")
	row(settingsTerminal, tools.FontFallbackRow, tools.FontFallbackEmpty)
	row(settingsTerminal, m.SettingsTerminalLigatures, m.SettingsTerminalLigaturesDescription)
	row(settingsTerminal, m.SettingsTerminalCommandBlocks, m.SettingsTerminalCommandBlocksDescription)
	row(settingsTerminal, tools.IntenseRow, tools.IntenseDescription)
	group(settingsTerminal, m.SettingsSecCursor, m.SettingsSecCursor, "")
	row(settingsTerminal, tools.CursorRow, tools.CursorDescription)
	row(settingsTerminal, tools.CursorShapeRow, "")
	row(settingsTerminal, tools.CursorProgramRow, tools.CursorProgramDescription)
	group(settingsTerminal, m.SettingsSecLayout, m.SettingsSecLayout, "")
	row(settingsTerminal, tools.PaddingRow, "")
	row(settingsTerminal, tools.GutterRow, "")
	row(settingsTerminal, m.SettingsTerminalScrollback, m.SettingsTerminalScrollbackDescription)
	row(settingsTerminal, tools.MenuWordWrap, tools.WordWrapDescription)
	row(settingsTerminal, tools.TerminalBottomRows, "")
	row(settingsTerminal, tools.BgRow, tools.BgRowNone)
	row(settingsTerminal, tools.BgEnabled, "")
	row(settingsTerminal, tools.BgHideApplication, tools.BgHideApplicationDescription)
	row(settingsTerminal, tools.BgVisibility, "")

	tab = settingsTabTerminalInput
	group(settingsTerminal, m.SettingsSecKeyboard, m.SettingsSecKeyboard, "")
	row(settingsTerminal, m.SettingsTerminalOption, m.SettingsTerminalOptionDescription)
	if platformPastesOnCtrlV() {
		row(settingsTerminal, tools.CtrlVPasteRow, tools.CtrlVPasteDescription)
	}
	group(settingsTerminal, m.SettingsSecMouse, m.SettingsSecMouse, "")
	row(settingsTerminal, tools.InputClickRow, tools.InputClickDescription)
	row(settingsTerminal, tools.RightClickPasteRow, tools.RightClickPasteDescription)
	row(settingsTerminal, tools.LinkPlainClickRow, tools.LinkPlainClickDescription)
	row(settingsTerminal, tools.CopyOnSelectRow, "")
	row(settingsTerminal, tools.WordSeparatorsRow, tools.WordSeparatorsDescription)
	group(settingsTerminal, m.SettingsSecClipboard, m.SettingsSecClipboard, "")
	row(settingsTerminal, m.SettingsTerminalClipboard, m.SettingsTerminalClipboardDescription)
	row(settingsTerminal, tools.PasteConfirmRow, tools.PasteConfirmDescription)
	row(settingsTerminal, m.PasteReview.Interval, m.PasteReview.IntervalDescription)
	row(settingsTerminal, tools.PasteImageRow, tools.PasteImageDescription)

	tab = settingsTabTerminalBehavior
	group(settingsTerminal, m.SettingsSecTabs, m.SettingsSecTabs, "")
	row(settingsTerminal, tools.TabTitleRow, tools.TabTitleDescription)
	row(settingsTerminal, m.SettingsTabDoubleClick, "")
	row(settingsTerminal, m.SettingsTabNumbers, "")
	row(settingsTerminal, m.SettingsNumberDuplicateTabs, m.SettingsNumberDuplicateTabsDescription)
	row(settingsTerminal, m.SettingsTabNumberKeys, m.SettingsTabNumberKeysDescription)
	group(settingsTerminal, m.SettingsSecAlerts, m.SettingsSecAlerts, "")
	row(settingsTerminal, tools.BellRow, tools.BellDescription)
	row(settingsTerminal, tools.NotifyRow, tools.NotifyDescription)
	group(settingsTerminal, m.SettingsSecConfirm, m.SettingsSecConfirm, "")
	row(settingsTerminal, tools.CloseConfirmRow, "")
	row(settingsTerminal, tools.CloseWindowConfirmRow, "")
	row(settingsTerminal, tools.CopyCredentialConfirmRow, "")
	group(settingsTerminal, m.SettingsSecLocal, m.SettingsSecLocal, "")
	if localShellSettingVisible() {
		row(settingsTerminal, m.SettingsLocalShell, m.SettingsLocalShellDescription)
		row(settingsTerminal, m.SettingsLocalStartupCommands, m.SettingsLocalStartupDescription)
	}
	row(settingsTerminal, m.SettingsLocalStart, m.SettingsLocalStartDescription)
	row(settingsTerminal, tools.ContainerShellRow, tools.ContainerShellDescription)
	if state.containerShellMode == containerShellCustom {
		row(settingsTerminal, tools.ContainerShellCustomRow, tools.ContainerShellCustomDescription)
	}
	group(settingsTerminal, m.SettingsSecOutputLog, m.SettingsSecOutputLog, "")
	if !browserPlatform() {
		rowSearch(settingsTerminal, tools.AutoLogRow, tools.AutoLogNotice, "自动保存 终端日志 输出日志 自動儲存 終端日誌 輸出日誌 auto save terminal log")
		row(settingsTerminal, tools.AutoLogFolder, "")
		row(settingsTerminal, tools.AutoLogRetention, tools.AutoLogLimit)
	}
	row(settingsTerminal, tools.OutputSaveTimeRow, tools.OutputSaveTimeDescription)
	row(settingsTerminal, tools.OutputLogTimeRow, tools.OutputLogTimeDescription)
	group(settingsTerminal, m.FindSettings.Title, m.FindSettings.Title, "")
	row(settingsTerminal, m.FindSettings.Foreground, "")
	row(settingsTerminal, m.FindSettings.Background, "")
	row(settingsTerminal, m.FindSettings.Opacity, "")
	row(settingsTerminal, m.FindSettings.Origin, "")
	if !state.terminalOnly {
		sd := m.SideDrawer
		group(settingsTerminal, sd.Group, sd.Group, sd.EnableDesc)
		rowSearch(settingsTerminal, sd.Enable, sd.EnableDesc, "drawer side panel monitor files scripts ai notes 抽屉 侧边面板 监控 文件 脚本 助手")
		row(settingsTerminal, sd.DockPosition, sd.DockPositionDesc)
		row(settingsTerminal, sd.TabsRow, sd.TabsHint)
		row(settingsTerminal, sd.AutoOpenRemote, sd.AutoOpenRemoteDesc)
		row(settingsTerminal, sd.AutoOpenLocal, sd.AutoOpenLocalDesc)
		row(settingsTerminal, sd.DefaultTab, sd.DefaultTabDesc)
	}

	tab = settingsTabTerminalAssist
	group(settingsTerminal, m.Completion.Group, m.Completion.Group, "")
	row(settingsTerminal, state.messages.History.SuggestRow, state.messages.History.SuggestDescription)
	row(settingsTerminal, m.Completion.TabCycleRow, m.Completion.TabCycleDescription)
	row(settingsTerminal, m.Completion.AcceptHintRow, "")
	row(settingsTerminal, state.messages.History.SettingsRow, state.messages.History.SettingsDescription)
	row(settingsTerminal, state.messages.History.ClearRow, state.messages.History.ClearDescription)
	group(settingsTerminal, tools.HighlightGroup, tools.HighlightGroup, "")
	row(settingsTerminal, tools.HighlightEnabled, tools.HighlightEnabledDescription)
	row(settingsTerminal, tools.HighlightRules, "")
	row(settingsTerminal, m2.Row, m2.RowDescription)
	rowSearch(settingsTerminal, m.Triggers.Group, m.Triggers.Description, "trigger triggers iTerm2")
	row(settingsTerminal, tools.PasswordHintRow, tools.PasswordHintDescription)
	tab = settingsTabNone

	for _, title := range []string{m.SettingsSecHostDefaults, m.SettingsSecReliability, m.SettingsSecLifecycle, m.SettingsSecProxy, m.SettingsSecSSH, m.SettingsSecX11} {
		group(settingsConnection, title, title, "")
	}
	row(settingsConnection, m.SettingsConnectionTimeout, m.SettingsConnectionTimeoutDescription)
	row(settingsConnection, m.SettingsDefaultSSHPort, m.SettingsDefaultSSHPortDescription)
	// The setting is called "SSH liveness probe" now, but the wording users know
	// it by still finds it. The alias follows the language, as the rest of the
	// index does.
	keepAliveAlias := "SSH keepalive"
	if state.language != i18n.English {
		keepAliveAlias = "SSH 保活"
	}
	rowSearch(settingsConnection, m.SettingsConnectionKeepAlive, "", keepAliveAlias)
	row(settingsConnection, m.SettingsConnectionReconnect, m.SettingsConnectionReconnectDescription)
	row(settingsConnection, m.SettingsSSHDebugLog, m.SettingsSSHDebugLogDescription)
	// The row is named for when the choice acts; users look for the tab it
	// closes, so the words for that still find it.
	closeOnEndAlias := "close tab exit"
	switch state.language {
	case i18n.Chinese:
		closeOnEndAlias = "关闭标签 自动关闭 退出"
	case i18n.TraditionalChinese:
		closeOnEndAlias = "關閉分頁 自動關閉 結束"
	}
	rowSearch(settingsConnection, m.SettingsCloseOnEnd, "", closeOnEndAlias)
	row(settingsConnection, m.SettingsShare, m.SettingsShareDescription)
	row(settingsConnection, m.SettingsRestore, m.SettingsRestoreDescription)
	monitorAutoAlias := "resource monitor auto open"
	switch state.language {
	case i18n.Chinese:
		monitorAutoAlias = "资源监控 自动打开 随连接"
	case i18n.TraditionalChinese:
		monitorAutoAlias = "資源監控 自動開啟 隨連線"
	}
	rowSearch(settingsConnection, m.SettingsMonitorAutoOpen, "", monitorAutoAlias)
	// The agent row is found by the password managers whose keys it offers,
	// which its label never names.
	agentAlias := "1Password Bitwarden ssh-agent SSH_AUTH_SOCK"
	switch state.language {
	case i18n.Chinese:
		agentAlias += " 密钥 密码管理器"
	case i18n.TraditionalChinese:
		agentAlias += " 金鑰 密碼管理器"
	}
	rowSearch(settingsConnection, m.SettingsSSHAgent, m.SettingsSSHAgentDescription, agentAlias)
	row(settingsConnection, m.SettingsShellIntegration, m.SettingsShellIntegrationDescription)
	row(settingsConnection, m.SettingsNetworkProxy, m.SettingsNetworkProxyDescription)
	row(settingsConnection, tools.ProxyRow, tools.ProxyDescriptionNone)
	row(settingsConnection, m.SettingsDefaultSSHUsername, m.SettingsDefaultSSHUsernameDescription)
	row(settingsConnection, m.SettingsPromptSSHUsername, m.SettingsPromptSSHUsernameDescription)
	// The profiles and the tags are each a row of their own that opens their
	// list; the list's buttons are found by the row.
	rowSearch(settingsConnection, state.messages.ProxyProfiles.Group, state.messages.ProxyProfiles.RowDescription,
		state.messages.SettingsManage+" "+state.messages.ProxyProfiles.Add)
	if !browserPlatform() {
		row(settingsConnection, state.messages.SSHSync.ToggleRow, state.messages.SSHSync.ToggleDescription)
		row(settingsConnection, state.messages.SSHSync.FileRow, "")
		row(settingsConnection, state.messages.SSHSync.NowRow, "")
	}
	// The section and its one row share the name; the row's entry finds both.
	rowSearch(settingsConnection, m.HostTags.Group, "", state.messages.SettingsManage+" "+m.HostTags.Add)
	rowSearch(settingsConnection, m.X11Server, m.X11ServerDescription, "X11 内置 外置 服务端 built-in external server")
	rowSearch(settingsConnection, m.X11RemoteAccess, m.X11RemoteDescription, "X11 display TCP remote access WSL Docker VcXsrv X410 xauth 远程 显示 遠端")
	if state.x11RemoteMode != x11RemoteOff {
		row(settingsConnection, m.X11RemoteDisplay, "")
	}
	if len(state.x11AllowedHosts) > 0 {
		row(settingsConnection, m.X11RemoteAllowedDevices, strings.Join(state.x11AllowedHosts, ", "))
	}
	group(settingsConnection, m.SettingsSSHNewHostDefaults, m.SettingsSSHNewHostDefaults, m.SettingsSSHNewHostDefaultsDescription)
	row(settingsConnection, tools.X11Forward, "")
	row(settingsConnection, tools.AgentForward, "")
	row(settingsConnection, tools.ShareTabs, "")
	row(settingsConnection, m.History.HostNoRecord, "")
	row(settingsConnection, tools.AutoRecord, "")
	row(settingsConnection, tools.IdleKeepAliveField, "")

	for _, title := range []string{m.SettingsSecSFTPPanel, m.SettingsSecDualPane, m.SettingsSecFileList, m.SettingsSecEditor, m.SettingsSecTransfer, m.SettingsSecDownload} {
		group(settingsFiles, title, title, "")
	}
	row(settingsFiles, tools.FilesPanelAutoOpen, "")
	row(settingsFiles, tools.FilesTransferAutoOpen, "")
	row(settingsFiles, tools.FilesClearCompleted, tools.FilesClearCompletedDescription)
	row(settingsFiles, tools.FilesFollow, tools.FilesFollowDescription)
	row(settingsFiles, tools.FilesTerminalFollow, tools.FilesTerminalFollowDescription)
	row(settingsFiles, tools.FilesFollowSetup, tools.FilesFollowSetupDescription)
	row(settingsFiles, tools.FilesPinnedTab, tools.FilesPinnedTabDescription)
	row(settingsFiles, tools.FilesDefaultSort, tools.FilesDefaultSortDescription)
	row(settingsFiles, tools.FilesDirectoryTree, "")
	row(settingsFiles, tools.FilesPathStyle, tools.FilesPathDescription)
	row(settingsFiles, tools.FilesColumns, tools.FilesColumnsDescription)
	row(settingsFiles, tools.FilesPreviewLimit, tools.FilesPreviewLimitDescription)
	row(settingsFiles, tools.FilesEditor, tools.FilesEditorDescription)
	if state.customEditorSettingVisible() {
		row(settingsFiles, tools.FilesCustomEditor, tools.FilesEditorCustomDescription)
	}
	row(settingsFiles, tools.FilesDownloadDirectory, tools.FilesDownloadAskDescription)
	if state.sftpDownloadDirectory != "" {
		row(settingsFiles, tools.FilesReceiveQuiet, tools.FilesReceiveQuietDescription)
	}
	row(settingsFiles, tools.FilesSZOverwrite, tools.FilesSZOverwriteDescription)
	row(settingsFiles, tools.FilesDropRZ, tools.FilesDropRZDescription)
	row(settingsFiles, tools.FilesDownloadByHostDate, tools.FilesDownloadByHostDateDescription)
	row(settingsFiles, tools.FilesParallel, "")
	row(settingsFiles, tools.FilesKeepTimes, tools.FilesKeepTimesDescription)
	row(settingsFiles, tools.FilesLocalDoubleClick, tools.FilesOpenInMotty+" "+tools.FilesOpenLocally+" "+tools.FilesDoubleClickUpload)

	tab = settingsTabAIProviders
	rowSearch(settingsAssistant, ai.AIDefaultModelRow, ai.AIDefaultModelDesc, ai.AIDefaultModelGroup)
	row(settingsAssistant, ai.ProvidersTitle, ai.Description)
	row(settingsAssistant, ai.ModelsTitle, "")
	tab = settingsTabAIBehavior
	group(settingsAssistant, m.SettingsSecChat, m.SettingsSecChat, "")
	row(settingsAssistant, ai.ContextLines, ai.ContextLinesDesc)
	row(settingsAssistant, ai.SendKey, "")
	row(settingsAssistant, ai.Instructions, ai.InstructionsDesc)
	group(settingsAssistant, m.SettingsSecHistory, m.SettingsSecHistory, "")
	row(settingsAssistant, ai.History, ai.HistoryDesc)
	row(settingsAssistant, ai.ClearHistory, ai.ClearHistoryDesc)
	tab = settingsTabAISafety
	group(settingsAssistant, m.SettingsSecRun, m.SettingsSecRun, "")
	row(settingsAssistant, ai.AutoRun, ai.AutoRunDesc)
	row(settingsAssistant, ai.MaxSteps, ai.MaxStepsDesc)
	row(settingsAssistant, ai.TargetLimit, ai.TargetLimitDesc)
	group(settingsAssistant, m.SettingsSecPrivacy, m.SettingsSecPrivacy, "")
	row(settingsAssistant, ai.Redact, ai.RedactDesc)
	tab = settingsTabNone

	group(settingsMCP, ai.MCPHTTPTitle, ai.MCPHTTPTitle, "")
	row(settingsMCP, ai.MCPEnable, ai.MCPEnableDesc)
	group(settingsMCP, ai.MCPSecConnect, ai.MCPSecConnect, "")
	// The two ways a client connects are the choice's options, and what they
	// were called as sections still finds it.
	rowSearch(settingsMCP, ai.MCPSecConnectVia, ai.MCPHTTPDescription+" "+ai.AgentsDescription, ai.MCPHTTPTitle+" "+ai.AgentsTitle+" stdio http mcp-serve")
	rowSearch(settingsMCP, ai.AgentCommandPath, ai.AgentCommandPathDesc, "命令路径 command path mcp-serve")
	group(settingsMCP, ai.MCPSecPermissions, ai.MCPSecPermissions, "")
	row(settingsMCP, ai.MCPMode, ai.MCPModeDesc)
	row(settingsMCP, ai.AgentMode, ai.AgentModeDesc)
	rowSearch(settingsMCP, ai.MCPHostTerminals, ai.MCPHostTerminalsDesc, "terminal_sudo_exec terminal_shell_open terminal_shell_send")
	group(settingsMCP, ai.MCPSecScope, ai.MCPSecScope, "")
	row(settingsMCP, ai.AgentHosts, ai.AgentHostsNoneDesc)
	group(settingsMCP, ai.MCPSecService, ai.MCPSecService, "")
	row(settingsMCP, ai.MCPEndpoint, "")
	row(settingsMCP, ai.MCPToken, ai.MCPTokenDesc)
	// The section and its one row share a name: one result, the row.
	row(settingsMCP, ai.AgentActivity, ai.AgentActivityNone)

	rowSearch(settingsSecurity, m.AppLock.Protection, m.AppLock.SettingsDescription, "master password lock unlock 锁屏 主密码")
	row(settingsSecurity, m.AppLock.ChangePassword, "")
	rowSearch(settingsSecurity, m.AppLock.SystemTitle, m.AppLock.SystemDescription, "Windows Hello Touch ID fingerprint biometric 系统解锁 指纹")
	row(settingsSecurity, m.SessionLogs.SettingsCaptureRow, m.SessionLogs.SettingsCaptureDescription)
	row(settingsSecurity, m.SessionLogs.SettingsStorageRow, m.SessionLogs.SettingsStorageDescription)
	row(settingsSecurity, m.SessionLogs.ClearUnfavorited, m.SessionLogs.ClearUnfavoritedPrompt)
	row(settingsSecurity, m.SessionLogs.ClearAll, m.SessionLogs.ClearAllPrompt)
	row(settingsSecurity, m.SettingsVault, m.SettingsVaultEmpty)

	tab = settingsTabBackupSync
	group(settingsBackup, tools.BackupGroupSync, tools.BackupGroupSync, "")
	row(settingsBackup, tools.SyncRow, tools.SyncRowNone)
	group(settingsBackup, m.SettingsSecSyncStatus, m.SettingsSecSyncStatus, "")
	row(settingsBackup, tools.SyncAuto, tools.SyncAutoDescription)
	row(settingsBackup, tools.SyncRunRow, tools.SyncRunNever)
	tab = settingsTabBackupFile
	group(settingsBackup, tools.BackupGroupFile, tools.BackupGroupFile, "")
	row(settingsBackup, tools.BackupExportRow, tools.BackupExportDescription)
	tab = settingsTabBackupScope
	group(settingsBackup, tools.SyncScopeGroup, tools.SyncScopeGroup, tools.SyncScopeDescription)
	for _, entry := range [...]struct{ label, description string }{
		{tools.SyncScopeHosts, tools.SyncScopeHostsDescription},
		{tools.SyncScopeSettings, tools.SyncScopeSettingsDescription},
		{tools.SyncScopeNotes, tools.SyncScopeNotesDescription},
		{tools.SyncScopeSnippets, ""},
		{tools.SyncScopeRoutes, ""},
		{tools.SyncScopeForwards, ""},
		{tools.SyncScopeWorkspaces, tools.SyncScopeWorkspacesDescription},
		{tools.SyncScopeCredentials, tools.SyncScopeCredentialsDescription},
		{tools.SyncScopeKeys, tools.SyncScopeKeysDescription},
		{tools.SyncScopeAI, tools.SyncScopeAIDescription},
		{tools.SyncScopeRules, tools.SyncScopeRulesDescription},
		{tools.SyncScopeKnownHosts, tools.SyncScopeKnownHostsDescription},
	} {
		row(settingsBackup, entry.label, entry.description)
	}
	tab = settingsTabNone

	about := m.About
	facts := aboutFacts()
	row(settingsAbout, about.Version, facts.versionText)
	row(settingsAbout, about.Platform, facts.platform)
	row(settingsAbout, about.Build, facts.buildText(about))
	row(settingsAbout, about.Runtime, facts.runtime)
	group(settingsAbout, about.InfoTitle, about.CopyRow, "")
	group(settingsAbout, about.UpdateTitle, about.UpdateTitle, "")
	row(settingsAbout, tools.GeneralUpdateSource, tools.GeneralUpdateSourceDescription)
	row(settingsAbout, tools.GeneralUpdateStartup, tools.GeneralUpdateStartupDescription)
	row(settingsAbout, tools.GeneralUpdate, tools.GeneralUpdateDescription)
	row(settingsAbout, about.QQ, about.QQDescription)
	row(settingsAbout, about.WeChat, about.WeChatDescription)
	row(settingsAbout, about.Discord, "")
	row(settingsAbout, about.Issues, "")
	row(settingsAbout, about.Repo, "")
	row(settingsAbout, about.Docs, "")
	row(settingsAbout, about.Viva, "")
}

// previewSettingsResult moves the page to a result without leaving the search:
// its category is shown, scrolled to the setting, and the setting is ringed.
func (state *State) previewSettingsResult(index int) {
	view := &state.settings
	if index < 0 || index >= view.count {
		return
	}
	entry := view.results[index]
	view.selected = index
	// Keep where the page was until the result is measured: the jump lands on
	// the setting after the layout, and starting from the current offset avoids
	// showing the top of the category first.
	previous := state.settingsScroll
	// A result is a row of the page, which a sheet would cover, and the
	// page's own filter would hide the row the result names.
	state.closeSettingsSheet()
	state.clearShortcutFilter()
	if state.settingsCategory != entry.category || state.settingsSubTab() != entry.tab {
		state.selectSettingsCategory(entry.category)
		state.previewSettingsTab(entry.tab)
		state.settingsScroll = previous
	}
	view.jump = entry.anchor
	view.locate = entry.anchor
	view.locateSticky = true
	view.locateArmed, view.locateUntil = false, 0
	state.revealSettingsResult()
}

// openSettingsResult leaves the search on the result the user chose, keeping the
// page there and ringing the setting for a moment. With no row chosen the first
// match is opened, as Enter did before the list could be walked.
func (state *State) openSettingsResult() {
	view := &state.settings
	if view.count == 0 {
		return
	}
	index := view.selected
	if index < 0 || index >= view.count {
		index = 0
	}
	entry := view.results[index]
	state.clearSettingsSearch()
	state.closeSettingsSheet()
	state.clearShortcutFilter()
	state.selectSettingsCategory(entry.category)
	state.selectSettingsTab(entry.tab)
	// A setting with a demo opens with it playing: what the search found is
	// shown, not only named. Any other result closes the demo that was open.
	state.closeSettingsDemo()
	if demo := state.settingsDemoFor(entry.anchor); demo != settingsDemoNone {
		state.openSettingsDemo(demo)
		// The keyboard stays in the search box, which is not the row; only
		// moving it from there closes the demo.
		state.settings.demo.focus = hitSettingsSearch
	}
	view.jump = entry.anchor
	view.locate = entry.anchor
	view.locateSticky = false
	view.locateArmed, view.locateUntil = false, 0
}

// clearSettingsSearch empties the box and puts the category list back, leaving
// the page on whatever the search last showed.
func (state *State) clearSettingsSearch() {
	view := &state.settings
	view.search = text.Editor{}
	view.built, view.count, view.raw = false, 0, ""
	view.selected = -1
	view.empty = ""
	view.jump, view.locate = "", ""
	view.locateSticky, view.locateArmed, view.locateUntil = false, false, 0
	view.navScroll, view.navMotion = 0, gfx.Motion{}
	state.revealSettingsCategory()
}

// moveSettingsResult walks the matches by keyboard, starting at the first or the
// last when nothing is chosen yet.
func (state *State) moveSettingsResult(delta int) {
	view := &state.settings
	if view.count == 0 || delta == 0 {
		return
	}
	index := view.selected
	if index < 0 {
		if delta > 0 {
			index = 0
		} else {
			index = view.count - 1
		}
	} else {
		index = min(max(index+delta, 0), view.count-1)
	}
	state.previewSettingsResult(index)
}

// revealSettingsResult moves the result list so the chosen match is in view,
// using the room the list had when it was last painted.
func (state *State) revealSettingsResult() {
	view := &state.settings
	if view.selected < 0 || view.navView <= 0 {
		return
	}
	top := float32(view.selected) * settingsNavResultStep
	bottom := top + settingsNavResultHeight
	view.navMotion = gfx.Motion{} // a reveal is a jump, not a wheel
	switch {
	case top < view.navScroll:
		view.navScroll = top
	case bottom > view.navScroll+view.navView:
		view.navScroll = bottom - view.navView
	}
	view.navScroll = max(view.navScroll, 0)
}

// clickSettingsCategory handles the presses that belong to the category list and
// the search box. It reports whether the id was one of them.
func (state *State) clickSettingsCategory(id gfx.ID) bool {
	switch {
	case id == hitSettingsSearch:
		return true // pressing the box only focuses it
	case id.Scope() == hitSettingsResultList:
		state.previewSettingsResult(item(id))
		return true
	case id.Scope() == hitSettingsCategoryList:
		// Choosing a category leaves the search. The category a sheet covers
		// shows its page again, where it was.
		category := settingsCategory(uint32(item(id)))
		if category == state.settingsCategory && state.settingsSheetShown() {
			state.closeSettingsSheet()
			return true
		}
		state.clearSettingsSearch()
		state.selectSettingsCategory(category)
		state.settingsScroll = 0
		state.settings.pageMotion = gfx.Motion{}
		return true
	}
	return false
}

// settingsSearchKey handles the keys of the search box: Escape empties it, Enter
// opens the chosen match, and the arrows and paging keys walk the list.
func (state *State) settingsSearchKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if state.modal != modalNone || state.activeSection != sectionSettings || event.Target != hitSettingsSearch {
		return gfx.EventResult{}, false
	}
	handled := gfx.EventResult{Handled: true, Repaint: true}
	switch event.Key {
	case gfx.KeyEscape:
		if event.Repeat {
			return gfx.EventResult{}, false
		}
		if state.settings.search.RuneCount() > 0 {
			state.clearSettingsSearch()
			return handled, true
		}
	case gfx.KeyEnter:
		if event.Repeat {
			return gfx.EventResult{}, false
		}
		if state.settingsSearching() && state.settings.count > 0 {
			state.openSettingsResult()
			return handled, true
		}
	case gfx.KeyUp, gfx.KeyDown, gfx.KeyPageUp, gfx.KeyPageDown:
		if !state.settingsSearching() || state.settings.count == 0 {
			return gfx.EventResult{}, false
		}
		rows := max(int(state.settings.navView/settingsNavResultStep), 1)
		delta := 1
		switch event.Key {
		case gfx.KeyUp:
			delta = -1
		case gfx.KeyPageUp:
			delta = -rows
		case gfx.KeyPageDown:
			delta = rows
		}
		state.moveSettingsResult(delta)
		return handled, true
	}
	return gfx.EventResult{}, false
}

// paintSettingsSearchResults lists the matches in the navigation column, each
// row naming the setting and the category it lives in.
func (state *State) paintSettingsSearchResults(page *settingsPage) {
	view := &state.settings
	if view.count == 0 {
		ui.Paragraph(view.empty, 0).FontSize(metrics.FontSizeS).Color(state.pal.muted).
			LineHeight(18).MarginSides(14, 14, 10, 12)
		return
	}
	ui.Column().Gap(settingsNavEntryGap).MarginSides(0, 0, 8, 0).Shrink(0).Children(func() {
		for index := 0; index < view.count; index++ {
			page.searchResultRow(index, hitSettingsResultList.At(index), view.results[index], view.selected == index)
		}
	})
}

// searchResultRow is one match of the list: its category's icon, its name and,
// under it, the category the page will show.
func (page *settingsPage) searchResultRow(index int, id gfx.ID, entry settingsEntry, selected bool) {
	pal := page.state.pal
	hovered := page.canvas().Hovered() == id
	foreground, background := pal.muted, gfx.Color{}
	switch {
	case selected:
		foreground, background = pal.text, pal.surfaceHot
	case hovered:
		foreground, background = pal.text, pal.surfaceSoft
	}
	row := ui.Row().Height(settingsNavResultHeight).Shrink(0).MarginX(12).
		PadSides(0, 10, 0, 12).Gap(12).Items(ui.Center).Radius(radius.control).Background(background)
	category := page.state.settingsCategoryName(entry.category)
	if entry.tab != settingsTabNone {
		category += " › " + page.state.settingsTabLabel(entry.tab)
	}
	page.hitOn(row, id, entry.label, gfx.HitOptions{
		Role: gfx.RoleMenuItem, Selected: selected, SkipTab: true, SkipFocus: true,
		Description: category, PosInSet: int32(index + 1), SetSize: int32(page.state.settings.count),
	})
	row.Children(func() {
		ui.Icon(lucideIcons[entry.category.icon()]).Color(foreground).Shrink(0)
		ui.Column().Grow(1).Shrink(1).Gap(1).Children(func() {
			ui.Text(entry.label).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(foreground).LineHeight(21).Ellipsis()
			ui.Text(category).FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(15).Ellipsis()
		})
	})
}

// paintSettingsLocate rings the setting a result reached. While the list is up
// the ring follows the chosen match; after one opens it stays for a moment so
// the page says which row was meant.
func (state *State) paintSettingsLocate(canvas *gfx.Canvas, page *settingsPage) {
	view := &state.settings
	if view.locate == "" || !page.located || page.anchored {
		return
	}
	rect, viewport := page.locateBox.Rect(), page.scroll.Rect()
	x1, y1 := max(rect.X, viewport.X), max(rect.Y, viewport.Y)
	x2, y2 := min(rect.Right(), viewport.Right()), min(rect.Bottom(), viewport.Bottom())
	if x2 <= x1 || y2 <= y1 {
		return
	}
	now := canvas.Now()
	if !view.locateSticky {
		if !view.locateArmed {
			view.locateUntil = now + settingsLocateHold
			view.locateArmed = true
			canvas.RequestFrameIn(settingsLocateHold)
		}
		if now >= view.locateUntil {
			view.locate = ""
			view.locateArmed, view.locateUntil = false, 0
			return
		}
	}
	canvas.RoundedBorder(gfx.Rect{X: x1, Y: y1, Width: x2 - x1, Height: y2 - y1},
		radius.control, 2, withAlpha(state.pal.focus, 0.95), gfx.Color{})
}
