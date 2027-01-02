package workbench

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"motty/internal/ai/gate"
	"motty/internal/ai/store"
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

// Search navigation and painting share the same row height. Keep the
// default hit area even when the user chooses smaller text.
func settingsNavResultHeight() float32 {
	return max(50, metrics.ScaledText(50))
}

func settingsNavResultStep() float32 { return settingsNavResultHeight() + settingsNavEntryGap }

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
	// routeTab is the inner tab of the AI routing page the entry lives on.
	routeTab int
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
	// shape is the state the index's rows depend on when the results were
	// built; a change rebuilds them, keeping the row that was chosen.
	shape   settingsIndexShape
	count   int
	results [maxSettingsEntries]settingsEntry
	// selected is the result the arrows and the page preview are on, or -1 when
	// the search has not moved into the list yet.
	selected int

	// jump is the anchor the next paint scrolls to; jumped says it has, so one
	// more paint follows. locate is the anchor the page rings as the result it
	// reached: it stays while the results are up and becomes a timed flash once
	// one opens. locateUntil is when that flash ends and locateArmed that its
	// frame has been asked for.
	jump   string
	jumped bool
	// reveal asks the next paint, once the list is laid out with the results
	// it now holds, to bring the chosen result into view.
	reveal bool
	// locateTop is where the previewed row sat in the page's content when it
	// was last placed, so a change of the rows above it can be told from the
	// reader scrolling.
	locateTop float32
	// locateShift is the room above the previewed row its match leaves, and
	// locateFollow says the page still follows the row: until the reader
	// moves the page themselves.
	locateShift  float32
	locateFollow bool
	// navShownView is the list's height when the chosen result was last
	// placed, so a window that got shorter under it can be told apart.
	navShownView float32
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
	// changelog is the Updates page's version list and the notes it last laid
	// out, kept between paints so moving the pointer redeclares them without
	// reading the embedded files again.
	changelog changelogState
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
	// anchors and anchorOrder, when a test sets them, receive the names each
	// paint offers to the search; see settingsPage.anchors.
	anchors     map[string]bool
	anchorOrder *[]string
}

// settingsIndexShape is what decides which rows the pages paint, and so which
// rows the search index holds: the conditions eachSettingsEntry tests. Each is a
// plain read, so comparing it on every call costs next to nothing.
type settingsIndexShape struct {
	appearanceMode                         appearanceMode
	advancedColors, terminalOnly           bool
	transparent, interfaceFont             bool
	horizontalTabs, containerCustom        bool
	customEditor, downloadDirectory        bool
	agentShell, aiLoaded, aiFailed         bool
	mcpAsk, agentAsk, contextOff, tabCycle bool
	routeLoaded, routeCool, routeProbe     bool
	closeAction, jmsHandler                bool
	providerID, providerName, provider     string
	// models says the chosen provider has models, whose list has a sort, and
	// folded that the list shows more than it folds to, with its expand row.
	models, folded bool
	// expanded and stacked say how the models' list shows: its button reads
	// collapse once open, and a narrow page stacks its filter over its sort.
	expanded, stacked bool
	// hostTags says the host tags list has any; with none, its add row says so.
	hostTags bool
	// x11Remote and x11Devices are what the X11 section shows: its display
	// while access is on, and the devices let in.
	x11Remote  x11RemoteAccessMode
	x11Devices string
	// mcpVia is the way in the MCP page shows, whose rows differ.
	mcpVia mcpVia
	// The shortcuts are found by their keys too: a key the user rebinds is
	// found under its new keys.
	shortcutKeys [shortcutActionCount]string
	acceptKeys   string
	globalKeys   string
}

func (state *State) settingsIndexShape() settingsIndexShape {
	shape := settingsIndexShape{
		appearanceMode:    state.appearanceMode,
		advancedColors:    state.applicationThemeUI.advanced,
		terminalOnly:      state.terminalOnly,
		transparent:       state.canSetTerminalTransparency(),
		interfaceFont:     state.interfaceFontRowVisible(),
		horizontalTabs:    state.tabOrientation == tabsHorizontal,
		containerCustom:   state.containerShellMode == containerShellCustom,
		customEditor:      !browserPlatform() && state.customEditorSettingVisible(),
		downloadDirectory: state.sftpDownloadDirectory != "",
		agentShell:        state.vaultSSHAgentShellVisible(),
		aiLoaded:          state.ai.storeTried,
		mcpAsk:            state.ai.settings.mcpMode == gate.ModeAsk,
		agentAsk:          state.ai.settings.agentMode == gate.ModeAsk,
		contextOff:        state.ai.settings.contextLines == 0,
		tabCycle:          state.history.tabCycle,
		aiFailed:          state.ai.storeErr != nil,
		routeLoaded:       state.ai.routes.loaded,
		closeAction:       state.closeActionVisible(),
		// With no tag listed the add row says so, which the index offers;
		// any tag a host has lists it. The hosts' own tags are not read here,
		// as this runs on every paint the box is up.
		hostTags: len(state.hiddenHostTags) < len(builtinHostTags) || len(state.customHostTags) > 0 || state.anyHostTagged(),
		// The handler row asks the system once, the first time it is shown,
		// and again only when it is switched; the shape reads what it said.
		jmsHandler:   state.jmsHandlerOffered(),
		shortcutKeys: state.shortcuts.labels,
		acceptKeys:   state.shortcuts.acceptKeys,
		globalKeys:   state.globalToggleLabel(),
		x11Remote:    state.x11RemoteMode,
		x11Devices:   strings.Join(state.x11AllowedHosts, ", "),
		mcpVia:       state.ai.cfg.mcpVia,
	}
	if shape.routeLoaded {
		p := state.routeSettingsPolicy()
		shape.routeCool, shape.routeProbe = p.Cool, p.Probe
	}
	if provider, ok := state.aiSelectedProvider(); ok {
		shape.providerID, shape.providerName, shape.provider = provider.ID, provider.Name, provider.Kind
		total, _ := state.aiModelsOf(provider.ID)
		shape.models = total > 0
		shape.folded = total > aiModelPreviewSize && len(state.aiFilteredModels(provider.ID)) > aiModelPreviewSize
		shape.expanded, shape.stacked = state.ai.cfg.modelsExpanded, state.ai.cfg.modelsStacked
	}
	return shape
}

// settingsSearching reports whether the page shows search results, and brings
// the results up to date with the box.
func (state *State) settingsSearching() bool {
	view := &state.settings
	raw := view.search.String()
	query := strings.ToLower(strings.TrimSpace(raw))
	if query == "" {
		// Emptying the box puts the categories back as clearing it does: the
		// choice and its preview go with the words, and the list shows the
		// category the results left the page on. A result opened with Enter
		// left its timed ring, which stays.
		was := view.built
		view.built, view.count, view.raw = false, 0, ""
		if was {
			view.selected = -1
			view.jump = ""
			if view.locateSticky {
				view.locate, view.locateSticky = "", false
			}
			view.navScroll, view.navMotion = 0, gfx.Motion{}
			state.revealSettingsCategory()
		}
		return false
	}
	// The assistant's rows depend on its providers. Load them off the paint
	// path and refresh the results once the index's shape changes.
	state.aiLoadSettingsOnce()
	shape := state.settingsIndexShape()
	if view.built && raw == view.raw && state.language == view.language && shape == view.shape {
		return true
	}
	// The same words over rows that changed keep the row that was chosen and
	// the page it previews; new words start the list over: no row is chosen,
	// the page keeps the setting it was on, and the list shows the first
	// matches.
	refresh := view.built && raw == view.raw && state.language == view.language
	var chosen settingsEntry
	previous := view.selected
	hadChoice := refresh && view.selected >= 0 && view.selected < view.count
	if hadChoice {
		chosen = view.results[view.selected]
	}
	view.raw, view.language, view.shape, view.built, view.count = raw, state.language, shape, true, 0
	if !refresh {
		view.selected = -1
		view.jump, view.locate = "", ""
		view.locateSticky, view.locateArmed, view.locateUntil = false, false, 0
		view.navScroll = 0
		view.navMotion = gfx.Motion{}
	}
	terms := strings.Fields(query)
	exact := strings.Join(terms, " ")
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
	// A setting named exactly what was typed comes first, so Enter opens it
	// rather than a longer name that happens to hold the words; the rest keep
	// the order of the pages.
	slices.SortStableFunc(view.results[:view.count], func(a, b settingsEntry) int {
		exactA := strings.Join(strings.Fields(strings.ToLower(a.label)), " ") == exact
		exactB := strings.Join(strings.Fields(strings.ToLower(b.label)), " ") == exact
		switch {
		case exactA && !exactB:
			return -1
		case exactB && !exactA:
			return 1
		}
		return 0
	})
	if refresh {
		view.selected = -1
		// A row is the same row by where it opens and what it is called. Two
		// results may open one place, so the words tell them apart; a row
		// whose words name something the user renamed, as a provider's rows
		// do, is still found by its place when no result has those words.
		same := -1
		for index := range view.count {
			entry := view.results[index]
			if !hadChoice || entry.category != chosen.category || entry.tab != chosen.tab || entry.routeTab != chosen.routeTab || entry.anchor != chosen.anchor {
				continue
			}
			if entry.label == chosen.label {
				view.selected = index
				break
			}
			if same < 0 {
				same = index
			}
		}
		if view.selected < 0 {
			view.selected = same
		}
		if view.selected < 0 {
			// The chosen row is gone: so is the preview of it.
			view.jump, view.locate = "", ""
			view.locateSticky, view.locateArmed, view.locateUntil = false, false, 0
		} else if view.selected != previous {
			// Results before it came or went: bring it back into view in the
			// list once that is laid out again. The page follows its row on
			// its own.
			view.reveal = true
		}
	}
	view.empty = strings.Replace(state.messages.Tools.SearchEmptyFmt, "%s", strings.TrimSpace(raw), 1)
	return true
}

// eachSettingsEntry lists every setting of the page in the order the categories
// are shown.
func (state *State) eachSettingsEntry(add func(settingsEntry)) {
	state.eachSettingsEntryWithAI(&state.ai.settings, add)
}

func (state *State) eachSettingsEntryWithAI(settings *aiSettings, add func(settingsEntry)) {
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
	// Each page is listed section by section, in the order it is painted, so
	// the results come in page order.
	group(settingsGeneral, m.SettingsSecLanguage, m.SettingsSecLanguage, "")
	rowSearch(settingsGeneral, m.SettingsLanguage, "", m.SettingsLanguageEnglish+" "+m.SettingsLanguageChinese+" "+m.SettingsLanguageTraditionalChinese+" "+m.SettingsLanguageRussian)
	rowSearch(settingsGeneral, m.SettingsInterface, "", "terminal only minimal focus warp interface mode")
	group(settingsGeneral, m.SettingsSecStartExit, m.SettingsSecStartExit, "")
	if state.options.StartAtLogin != nil {
		row(settingsGeneral, tools.GeneralLogin, "")
	}
	if state.options.SetTrayIcon != nil {
		row(settingsGeneral, tools.GeneralTrayIcon, tools.GeneralTrayIconDescription)
	}
	if state.closeActionVisible() {
		row(settingsGeneral, tools.GeneralClose, "")
	}
	row(settingsGeneral, tools.GeneralKeepWindows, "")
	if state.options.NewWindow != nil {
		row(settingsGeneral, tools.GeneralRelaunch, "")
	}
	if state.jmsHandlerOffered() {
		rowSearch(settingsGeneral, tools.GeneralJMSHandler, "", "jumpserver jms protocol scheme link handler")
	}
	group(settingsGeneral, m.SettingsSecNotify, m.SettingsSecNotify, "")
	row(settingsGeneral, m.SettingsOutputAlerts, m.SettingsOutputAlertsDescription)
	row(settingsGeneral, m.SettingsToastPosition, "")
	group(settingsGeneral, m.SettingsSecWorkspace, m.SettingsSecWorkspace, "")
	rowSearch(settingsGeneral, m.SettingsWorkspaceMaxPanes, "", "分屏 分割窗格 split panes")
	row(settingsGeneral, m.SettingsSearchMode, m.SettingsSearchModeDescription)
	if !state.terminalOnly {
		group(settingsGeneral, m.SettingsSecToolbars, m.SettingsSecToolbars, "")
		// Floating RDP is set on the window toolbar's sheet, found by its row.
		rowSearch(settingsGeneral, m.Toolbars.Window, "", "图标 圖示 自定义 自訂 customize")
		group(settingsGeneral, m.Toolbars.Window, m.HostsPanel.FloatRDP, "")
		for _, label := range []string{m.Toolbars.Terminal, m.Toolbars.SFTP} {
			row(settingsGeneral, label, "")
		}
		rowSearch(settingsGeneral, m.SettingsToolbarPosition, "", "文件工具栏 檔案工具列 file toolbar")
		row(settingsGeneral, m.SettingsSidebar, "")
		add(settingsEntry{category: settingsGeneral, anchor: m.SettingsSidebar, label: m.HideAppNavigation, search: m.SettingsSidebar})
		if state.options.OpenContentWindow != nil {
			mw := m.ModuleWindows
			moduleAlias := "模块窗口行为 模組視窗行為 module window behavior поведение окон модулей separate window pop out detach floating process container docker podman 独立窗口 弹出 分离 弹窗 进程 容器 視窗 彈出 行程"
			rowSearch(settingsGeneral, mw.Group, "", moduleAlias)
			for mod := detachableModule(0); mod < detachableModuleCount; mod++ {
				group(settingsGeneral, mw.Group, state.moduleLabel(mod), "")
			}
		}
	}
	rowSearch(settingsGeneral, tools.DiagnosticsRow, "", "日志 日誌 log bug report")

	if m.SettingsSecTheme != m.SettingsAppearance {
		group(settingsAppearance, m.SettingsSecTheme, m.SettingsSecTheme, "")
	}
	row(settingsAppearance, m.SettingsAppearance, "")
	row(settingsAppearance, m.SettingsAppearanceFollowTerminal, "")
	rowSearch(settingsAppearance, m.SettingsAnimations, "", m.SettingsAnimationsOff+" motion animation reduce transition")
	if state.appearanceMode == appearanceCustom {
		themes := m.Themes
		group(settingsAppearance, themes.InterfaceColors, themes.InterfaceColors, "")
		for index := range applicationPrimaryColors {
			row(settingsAppearance, applicationColors[index].label(themes), "")
		}
		row(settingsAppearance, themes.ThemeActions, "")
		if state.applicationThemeUI.advanced {
			for index := applicationPrimaryColors; index < len(applicationColors); index++ {
				row(settingsAppearance, applicationColors[index].label(themes), "")
			}
		}
	}
	group(settingsAppearance, m.SettingsSecShape, m.SettingsSecShape, "")
	rowSearch(settingsAppearance, m.SettingsCorners, "", "round square rounded corner radius")
	rowSearch(settingsAppearance, m.SettingsIconColor, "", "logo icon taskbar dock tray")
	rowSearch(settingsAppearance, m.SettingsLogoSize, "", "logo wordmark size small standard large compact")
	group(settingsAppearance, m.SettingsSecText, m.SettingsSecText, "")
	if state.interfaceFontRowVisible() {
		row(settingsAppearance, m.SettingsInterfaceFont, "")
	}
	row(settingsAppearance, m.SettingsTextSize, "")
	if state.appearanceMode == appearanceCustom || state.canSetTerminalTransparency() || state.options.WindowControls {
		group(settingsAppearance, m.SettingsSecWindow, m.SettingsSecWindow, "")
	}
	if state.options.WindowControls {
		rowSearch(settingsAppearance, m.SettingsWindowButtons, "", "window buttons traffic lights close minimize maximize titlebar")
	}
	if state.appearanceMode == appearanceCustom {
		row(settingsAppearance, m.Themes.InterfaceBackgroundOpacity, m.Themes.InterfaceOpacityDescription)
	}
	if state.canSetTerminalTransparency() {
		rowSearch(settingsAppearance, m.SettingsTransparency, "", "opacity transparency translucent")
		if state.options.WindowBlur {
			rowSearch(settingsAppearance, m.SettingsTerminalBlur, m.SettingsTerminalBlurDescription, "blur frosted glass")
		}
	}
	group(settingsAppearance, settingsAppearanceTabsAnchor, m.SettingsSecTabs, "")
	row(settingsAppearance, m.SettingsTabOrientation, "")
	row(settingsAppearance, m.SettingsTabIcons, "")
	row(settingsAppearance, m.SettingsTabHover, "")
	if state.tabOrientation == tabsHorizontal {
		row(settingsAppearance, m.SettingsHorizontalTabWidthMode, "")
		row(settingsAppearance, m.SettingsHorizontalTabWidth, "")
	} else {
		row(settingsAppearance, m.SettingsTabsAutoHide, "")
		rowSearch(settingsAppearance, m.SettingsTabsGrouping, "", "группировать вертикальные вкладки")
	}

	if state.options.SetGlobalToggleShortcut != nil {
		group(settingsShortcuts, m.ShortcutsGlobalGroup, m.ShortcutsGlobalGroup, "")
		rowSearch(settingsShortcuts, m.ShortcutGlobalToggle, "", state.globalToggleLabel()+" global hotkey summon toggle show hide quake 全局 热键 呼出 隐藏 唤出")
	}
	if primaryModifier == gfx.ModifierMeta {
		group(settingsShortcuts, m.ShortcutsDesktopGroup, m.ShortcutsDesktopGroup, "")
		// The table under the switch shows what each key reaches the remote
		// as; its rows are found through the switch, by these words.
		rowSearch(settingsShortcuts, m.ShortcutsDesktopCommandCtrl, m.ShortcutsDesktopCommandCtrlDesc,
			"remote desktop rdp command cmd ctrl windows copy cut paste select all undo redo find save open new control 远程桌面 复制 剪切 粘贴 全选 撤销 重做 查找 保存 打开 新建 遠端桌面 複製 剪下 貼上 全選 還原 尋找 儲存 開啟 新增")
	}
	row(settingsShortcuts, m.ShortcutsTerminalPriority, m.ShortcutsTerminalPriorityDescription)
	if state.closeTabCtrlW() {
		rowSearch(settingsShortcuts, m.ShortcutsCtrlWCloseTab, "", "Ctrl+W")
	}
	// The shortcuts in their groups, as the page lists them: each group's
	// title, then its actions.
	for _, shortcuts := range shortcutGroups {
		title := shortcuts.title(state)
		group(settingsShortcuts, "\x00shortcuts-"+title, title, "")
		for _, action := range shortcuts.actions {
			row(settingsShortcuts, state.shortcutActionLabel(action), state.shortcuts.labels[action])
		}
	}
	group(settingsShortcuts, m.Completion.KeysGroup, m.Completion.KeysGroup, "")
	for _, help := range state.completionKeys() {
		rowSearch(settingsShortcuts, help.label, help.hint, help.keys)
	}
	// Terminal, in the order and on the sub-pages its page shows them.
	tab = settingsTabTerminalDisplay
	rowSearch(settingsTerminal, tools.SchemeGroup, "", "主题 主題 颜色 顏色 theme colors")
	group(settingsTerminal, m.SettingsSecFont, m.SettingsSecFont, "")
	row(settingsTerminal, m.SettingsTerminalFontSize, "")
	rowSearch(settingsTerminal, tools.LineHeightRow, "", "终端行高 終端機行高")
	row(settingsTerminal, m.SettingsTerminalFontFamily, "")
	row(settingsTerminal, tools.FontFallbackRow, tools.FontFallbackEmpty)
	row(settingsTerminal, m.SettingsTerminalLigatures, m.SettingsTerminalLigaturesDescription)
	row(settingsTerminal, state.wheelZoomLabel(), "")
	rowSearch(settingsTerminal, m.SettingsTerminalCommandBlocks, "", "折叠输出 摺疊輸出 fold output")
	rowSearch(settingsTerminal, tools.IntenseRow, "", "字重 亮度 bold bright")
	group(settingsTerminal, m.SettingsSecCursor, m.SettingsSecCursor, "")
	row(settingsTerminal, tools.CursorShapeRow, "")
	row(settingsTerminal, tools.CursorThicknessRow, "")
	rowSearch(settingsTerminal, tools.CursorTrailRow, tools.CursorTrailDescription, "cursor trail smooth kitty dwell decay threshold 光标平滑 拖尾 驻留防抖 起步阈值 前沿速度 尾随速度")
	if state.terminalCursorTrail == cursorTrailCustom {
		row(settingsTerminal, tools.CursorTrailDwellRow, tools.CursorTrailDwellDescription)
		row(settingsTerminal, tools.CursorTrailThresholdRow, tools.CursorTrailThresholdDescription)
		row(settingsTerminal, tools.CursorTrailFastRow, tools.CursorTrailFastDescription)
		row(settingsTerminal, tools.CursorTrailSlowRow, tools.CursorTrailSlowDescription)
	}
	row(settingsTerminal, tools.CursorRow, "")
	row(settingsTerminal, tools.CursorProgramRow, "")
	group(settingsTerminal, m.SettingsSecLayout, m.SettingsSecLayout, "")
	row(settingsTerminal, tools.PaddingRow, "")
	row(settingsTerminal, tools.GutterRow, "")
	rowSearch(settingsTerminal, tools.GutterDate, "", "日期 年月日 时间戳 date timestamp")
	rowSearch(settingsTerminal, tools.GutterMillis, "", "毫秒 时间戳 串口 日志 毫秒级 millisecond milliseconds timestamp time serial ms")
	rowSearch(settingsTerminal, m.SettingsTerminalScrollback, "", "回滚行数 回捲行數 scrollback 历史输出 歷史輸出")
	row(settingsTerminal, m.ScrollbackUnlimited, m.ScrollbackUnlimitedDescription)
	rowSearch(settingsTerminal, m.SettingsTerminalScrollbarSize, "", "终端滚动条宽度 終端機捲軸寬度")
	rowSearch(settingsTerminal, tools.MenuWordWrap, "", "Shift+滚轮 Shift+滾輪 horizontal scroll")
	row(settingsTerminal, tools.TerminalBottomRows, "")
	row(settingsTerminal, tools.TerminalKeepMargins, tools.TerminalKeepMarginsDescription)
	rowSearch(settingsTerminal, m.SettingsSixelCompatMode, "", "Sixel relay")
	group(settingsTerminal, tools.BgGroup, tools.BgGroup, "")
	row(settingsTerminal, tools.BgEnabled, "")
	row(settingsTerminal, tools.BgRow, tools.BgRowNone)
	row(settingsTerminal, tools.BgGlobal, "")
	row(settingsTerminal, tools.BgHideApplication, "")
	row(settingsTerminal, tools.BgVisibility, "")
	row(settingsTerminal, tools.BgBlur, "")

	tab = settingsTabTerminalInput
	group(settingsTerminal, m.SettingsSecKeyboard, m.SettingsSecKeyboard, "")
	rowSearch(settingsTerminal, m.SettingsTerminalOption, "", "Option Meta Esc")
	row(settingsTerminal, m.SettingsTerminalCtrlCMode, m.SettingsTerminalCtrlCDescription)
	if platformPastesOnCtrlV() {
		rowSearch(settingsTerminal, tools.CtrlVPasteRow, "", "Ctrl+Shift+V")
	}
	group(settingsTerminal, m.SettingsSecMouse, m.SettingsSecMouse, "")
	row(settingsTerminal, tools.InputClickRow, tools.InputClickDescription)
	row(settingsTerminal, tools.RightClickPasteRow, tools.RightClickPasteDescription)
	row(settingsTerminal, tools.MiddleClickPasteRow, tools.MiddleClickPasteDescription)
	row(settingsTerminal, tools.LinkDetectRow, "")
	row(settingsTerminal, tools.LinkPlainClickRow, tools.LinkPlainClickDescription)
	row(settingsTerminal, tools.CopyOnSelectRow, "")
	row(settingsTerminal, tools.BackspaceSelectionRow, tools.BackspaceSelectionDescription)
	row(settingsTerminal, tools.WordSeparatorsRow, "")
	group(settingsTerminal, m.SettingsSecClipboard, m.SettingsSecClipboard, "")
	rowSearch(settingsTerminal, m.SettingsTerminalClipboard, m.SettingsTerminalClipboardDescription, "远端剪贴板 遠端剪貼簿 OSC 52 OSC52 удалённый буфер обмена (OSC 52)")
	row(settingsTerminal, tools.PasteConfirmRow, tools.PasteConfirmDescription)
	rowSearch(settingsTerminal, m.PasteReview.Interval, "", "逐行粘贴 逐行貼上 毫秒 ms")
	row(settingsTerminal, tools.PasteImageRow, tools.PasteImageDescription)

	tab = settingsTabTerminalBehavior
	group(settingsTerminal, m.SettingsSecTabs, m.SettingsSecTabs, "")
	row(settingsTerminal, tools.TabTitleRow, "")
	row(settingsTerminal, m.SettingsTabDoubleClick, "")
	row(settingsTerminal, m.SettingsTabNumbers, "")
	row(settingsTerminal, m.SettingsTabIPSuffix, "")
	row(settingsTerminal, m.SettingsNumberDuplicateTabs, "")
	rowSearch(settingsTerminal, m.SettingsTabNumberKeys, "", "编号快捷键 編號快捷鍵 数字键 數字鍵 1–9")
	group(settingsTerminal, m.SettingsSecAlerts, m.SettingsSecAlerts, "")
	rowSearch(settingsTerminal, tools.BellRow, "", "BEL 响铃 響鈴")
	rowSearch(settingsTerminal, tools.NotifyRow, state.terminalNotificationDescription(), "OSC 9 OSC 777 OSC 99")
	rowSearch(settingsTerminal, tools.LatencyRow, "", "显示延迟 顯示延遲 RTT 延迟 延遲")
	group(settingsTerminal, m.SettingsSecConfirm, m.SettingsSecConfirm, "")
	rowSearch(settingsTerminal, tools.CloseConfirmRow, "", "关闭运行中的会话前确认")
	rowSearch(settingsTerminal, tools.CloseWindowConfirmRow, "", "关闭应用窗口前确认")
	rowSearch(settingsTerminal, tools.CopyCredentialConfirmRow, "", "复制密码前确认")
	group(settingsTerminal, m.SettingsSecLocal, m.SettingsSecLocal, "")
	if localShellSettingVisible() {
		rowSearch(settingsTerminal, m.SettingsLocalShell, "", "WSL 自定义 Shell 自訂 Shell custom shell")
		rowSearch(settingsTerminal, m.SettingsLocalStartupCommands, "", "启动参数 环境变量 啟動參數 環境變數 arguments environment variables")
	}
	row(settingsTerminal, m.SettingsLocalStart, "")
	group(settingsTerminal, tools.RemoteTabContainers, tools.RemoteTabContainers, "")
	rowSearch(settingsTerminal, tools.ContainerShellRow, "", "容器默认终端 容器預設終端 container shell bash sh ash")
	if state.containerShellMode == containerShellCustom {
		row(settingsTerminal, tools.ContainerShellCustomRow, tools.ContainerShellCustomDescription)
	}
	group(settingsTerminal, m.SettingsSecOutputLog, m.SettingsSecOutputLog, "")
	rowSearch(settingsTerminal, tools.AltScrollback, tools.AltScrollbackDescription, "tmux screen 滚动条 捲軸 scrollbar")
	if !browserPlatform() {
		rowSearch(settingsTerminal, tools.AutoLogRow, tools.AutoLogNotice, "自动保存 终端日志 输出日志 串口 自动日志 轮转 分卷 自动儲存 終端日誌 輸出日誌 串列 自動日誌 輪轉 auto save terminal log serial rotation")
		row(settingsTerminal, tools.AutoLogFolder, "")
		row(settingsTerminal, tools.AutoLogRetention, tools.AutoLogLimit)
		rowSearch(settingsTerminal, tools.AutoLogSegment, "", "单个文件大小 單一檔案大小 file size")
		row(settingsTerminal, tools.AutoLogKeep, tools.AutoLogKeepDescription)
	}
	row(settingsTerminal, tools.OutputSaveTimeRow, tools.OutputSaveTimeDescription)
	rowSearch(settingsTerminal, tools.OutputLogTimeRow, "", "日志 时间戳 日誌 時間戳 timestamp")
	group(settingsTerminal, m.FindSettings.Title, m.FindSettings.Title, "")
	row(settingsTerminal, m.FindSettings.Foreground, "")
	row(settingsTerminal, m.FindSettings.Background, "")
	row(settingsTerminal, m.FindSettings.Opacity, "")
	row(settingsTerminal, m.FindSettings.Origin, "")
	row(settingsTerminal, m.FindSettings.WrapAround, "")
	row(settingsTerminal, m.FindSettings.Preview, "")

	tab = settingsTabTerminalAssist
	group(settingsTerminal, m.Completion.Group, m.Completion.Group, "")
	row(settingsTerminal, state.messages.History.SuggestRow, state.messages.History.SuggestDescription)
	row(settingsTerminal, m.Completion.TabCycleRow, m.Completion.TabCycleDescription)
	row(settingsTerminal, m.Completion.AcceptHintRow, "")
	row(settingsTerminal, state.messages.History.SettingsRow, state.messages.History.SettingsDescription)
	row(settingsTerminal, state.messages.History.ClearRow, state.messages.History.ClearDescription)
	group(settingsTerminal, tools.HighlightGroup, tools.HighlightGroup, "")
	row(settingsTerminal, tools.HighlightEnabled, "")
	row(settingsTerminal, tools.HighlightRules, "")
	group(settingsTerminal, m2.Group, m2.Group, "")
	rowSearch(settingsTerminal, m2.Row, m2.RowDescription, "自动填充规则 自動填入規則 autofill rules")
	rowSearch(settingsTerminal, tools.PasswordHintRow, tools.PasswordHintDescription, "密码提示辅助 密碼提示輔助")
	rowSearch(settingsTerminal, m.Triggers.Group, m.Triggers.Description, "trigger triggers iTerm2")
	tab = settingsTabNone

	// The pages with sections are listed section by section, in the order they
	// are painted, so the results come in page order.
	// Keep the previous section titles searchable after shortening the headings.
	hostDefaults, reliability, lifecycle := "New host defaults", "Connection reliability", "Session lifecycle"
	switch state.language {
	case i18n.Chinese:
		hostDefaults, reliability, lifecycle = "新建主机默认值", "连接可靠性", "会话生命周期"
	case i18n.TraditionalChinese:
		hostDefaults, reliability, lifecycle = "新增主機預設值", "連線可靠性", "工作階段生命週期"
	case i18n.Russian:
		hostDefaults, reliability, lifecycle = "Параметры новых хостов", "Надёжность подключения", "Запуск и завершение сеанса"
	}
	rowSearch(settingsConnection, m.SettingsSecHostDefaults, "", hostDefaults)
	rowSearch(settingsConnection, m.SettingsDefaultSSHUsername, "", "默认 SSH 用户名 預設 SSH 使用者名稱")
	row(settingsConnection, m.SettingsPromptSSHUsername, "")
	rowSearch(settingsConnection, m.SettingsDefaultSSHPort, "", "默认 SSH 端口 預設 SSH 連接埠")
	rowSearch(settingsConnection, m.SettingsSecReliability, "", reliability)
	row(settingsConnection, m.SettingsConnectionTimeout, m.SettingsConnectionTimeoutDescription)
	// The setting is called "SSH liveness probe" now, but the wording users know
	// it by still finds it. The alias follows the language, as the rest of the
	// index does.
	keepAliveAlias := "SSH keepalive"
	switch state.language {
	case i18n.Chinese, i18n.TraditionalChinese:
		keepAliveAlias = "SSH 保活"
	case i18n.Russian:
		keepAliveAlias += " проверка активности поддержание соединения"
	}
	rowSearch(settingsConnection, m.SettingsConnectionKeepAlive, "", keepAliveAlias)
	row(settingsConnection, m.SettingsConnectionReconnect, m.SettingsConnectionReconnectDescription)
	rowSearch(settingsConnection, m.SettingsShare, m.SettingsShareDescription, "共享连接 共用連線 share connections")
	rowSearch(settingsConnection, m.SettingsSSHDebugLog, "", "连接日志 連線日誌 诊断报告 診斷報告 diagnostics")
	rowSearch(settingsConnection, m.SettingsSecLifecycle, "", lifecycle)
	// The row is named for when the choice acts; users look for the tab it
	// closes, so the words for that still find it.
	closeOnEndAlias := "close tab exit"
	switch state.language {
	case i18n.Chinese:
		closeOnEndAlias = "关闭标签 自动关闭 退出"
	case i18n.TraditionalChinese:
		closeOnEndAlias = "關閉分頁 自動關閉 結束"
	case i18n.Russian:
		closeOnEndAlias = "закрыть вкладку автозакрытие выход"
	}
	rowSearch(settingsConnection, m.SettingsCloseOnEnd, "", closeOnEndAlias)
	row(settingsConnection, m.SettingsRestore, m.SettingsRestoreDescription)
	row(settingsConnection, m.SettingsStartupEnable, "")
	row(settingsConnection, m.SettingsStartupRow, "")
	row(settingsConnection, m.SettingsStartupReuse, "")
	monitorAutoAlias := "resource monitor auto open"
	switch state.language {
	case i18n.Chinese:
		monitorAutoAlias = "资源监控 自动打开 随连接"
	case i18n.TraditionalChinese:
		monitorAutoAlias = "資源監控 自動開啟 隨連線"
	case i18n.Russian:
		monitorAutoAlias = "мониторинг ресурсов открывать автоматически при подключении"
	}
	rowSearch(settingsConnection, m.SettingsMonitorAutoOpen, "", monitorAutoAlias)
	sm := state.slurmText()
	group(settingsConnection, "Slurm", "Slurm", "")
	rowSearch(settingsConnection, sm.Mode, "", "Slurm TCP srun GPU "+strings.Join(sm.Modes[:], " "))
	slurmOpt := state.slurmPrefs.effective(Host{})
	if slurmOpt.Mode != "tcp" {
		rowSearch(settingsConnection, sm.Collector, "", "Shell Bash Python 3 "+sm.Shell)
	}
	if slurmOpt.Collector != "shell" {
		row(settingsConnection, sm.Python, "")
	}
	if slurmOpt.Mode == "tcp" {
		row(settingsConnection, sm.Ports, "")
	}
	group(settingsConnection, m.SettingsSecProxy, m.SettingsSecProxy, "")
	rowSearch(settingsConnection, m.SettingsNetworkProxy, "", "HTTP_PROXY WSL")
	row(settingsConnection, tools.ProxyRow, tools.ProxyDescriptionNone)
	// The profiles and the tags are each a row of their own that opens their
	// list; the list's buttons are found by the row.
	rowSearch(settingsConnection, state.messages.ProxyProfiles.Group, state.messages.ProxyProfiles.RowDescription,
		state.messages.SettingsManage+" "+state.messages.ProxyProfiles.Add)
	group(settingsConnection, m.SettingsSecSSH, m.SettingsSecSSH, "")
	row(settingsConnection, tools.GlobalLoginCommand, tools.GlobalLoginDescription)
	row(settingsConnection, m.SettingsSSHSavePasswordByDefault, "")
	rowSearch(settingsConnection, m.SettingsSSHAcceptNewHostKeys, m.SettingsSSHAcceptNewHostKeysDescription, "StrictHostKeyChecking accept-new known_hosts")
	// The agent row is found by the password managers whose keys it offers,
	// which its label never names.
	agentAlias := "1Password Bitwarden ssh-agent SSH_AUTH_SOCK"
	switch state.language {
	case i18n.Chinese:
		agentAlias += " 密钥 密码管理器"
	case i18n.TraditionalChinese:
		agentAlias += " 金鑰 密碼管理器"
	case i18n.Russian:
		agentAlias += " ключи менеджер паролей"
	}
	rowSearch(settingsConnection, m.SettingsSSHAgent, "", agentAlias)
	rowSearch(settingsConnection, m.SettingsSSHBrowser, "", "Chromium")
	if !browserPlatform() {
		rowSearch(settingsConnection, state.messages.SSHSync.ToggleRow, "", "与 SSH 配置同步 與 SSH 設定同步 Sync with SSH config OpenSSH")
		row(settingsConnection, state.messages.SSHSync.FileRow, "")
		rowSearch(settingsConnection, m.SSHSync.NowRow, "", "синхронизировать сейчас")
	}
	row(settingsConnection, m.SettingsShellIntegration, m.SettingsShellIntegrationDescription)
	// The section and its one row share the name; the row's entry finds both.
	group(settingsConnection, m.NavHosts, m.NavHosts, "")
	rowSearch(settingsConnection, m.HostTags.Group, "", state.messages.SettingsManage+" "+m.HostTags.Add)
	group(settingsConnection, m.SettingsSecX11, m.SettingsSecX11, "")
	rowSearch(settingsConnection, m.X11Server, "", "X11 内置 外置 服务端 built-in external server")
	rowSearch(settingsConnection, m.X11RemoteAccess, "", "X11 display TCP remote access WSL Docker VcXsrv X410 xauth 远程 显示 遠端")
	// The display and the devices it lets in are shown while access is on.
	if state.x11RemoteMode != x11RemoteOff {
		row(settingsConnection, m.X11RemoteDisplay, "")
		if len(state.x11AllowedHosts) > 0 {
			row(settingsConnection, m.X11RemoteAllowedDevices, strings.Join(state.x11AllowedHosts, ", "))
		}
	}
	group(settingsConnection, m.SettingsSSHNewHostDefaults, m.SettingsSSHNewHostDefaults, "")
	row(settingsConnection, tools.X11Forward, "")
	row(settingsConnection, tools.AgentForward, "")
	row(settingsConnection, tools.ShareTabs, "")
	row(settingsConnection, m.History.HostNoRecord, "")
	row(settingsConnection, tools.AutoRecord, "")
	row(settingsConnection, tools.IdleKeepAliveField, "")

	group(settingsFiles, m.SettingsSecSFTPPanel, m.SettingsSecSFTPPanel, "")
	rowSearch(settingsFiles, tools.FilesPanelAutoOpen, "", "по умолчанию показывать панель SFTP")
	row(settingsFiles, tools.FilesFollow, tools.FilesFollowDescription)
	row(settingsFiles, tools.FilesTerminalFollow, tools.FilesTerminalFollowDescription)
	rowSearch(settingsFiles, tools.FilesFollowSetup, "", "bash zsh 目录上报 目錄回報")
	group(settingsFiles, m.SettingsSecDualPane, m.SettingsSecDualPane, "")
	row(settingsFiles, tools.FilesDirectoryTree, "")
	row(settingsFiles, tools.FilesPinnedTab, "")
	group(settingsFiles, m.SettingsSecFileList, m.SettingsSecFileList, "")
	rowSearch(settingsFiles, tools.FilesPathStyle, "", "SFTP")
	row(settingsFiles, tools.FilesColumns, "")
	row(settingsFiles, tools.FilesDefaultSort, "")
	rowSearch(settingsFiles, m.SettingsFileRenameOnClick, "", "改名 重命名 重新命名 rename")
	row(settingsFiles, tools.FilesLocalDoubleClick, tools.FilesOpenInMotty+" "+tools.FilesOpenLocally+" "+tools.FilesDoubleClickUpload)
	rowSearch(settingsFiles, tools.FilesPreviewLimit, tools.FilesPreviewLimitDescription, "文件预览上限 檔案預覽上限 file preview limit предельный размер файла для предпросмотра")
	group(settingsFiles, m.SettingsSecEditor, m.SettingsSecEditor, "")
	row(settingsFiles, tools.FilesEditorTabLimit, tools.FilesEditorTabLimitDescription)
	if !browserPlatform() {
		rowSearch(settingsFiles, tools.FilesEditor, tools.FilesEditorDescription, "VS Code Zed")
		if state.customEditorSettingVisible() {
			row(settingsFiles, tools.FilesCustomEditor, tools.FilesEditorCustomDescription)
		}
	}
	group(settingsFiles, m.SettingsSecRemoteDesktop, m.SettingsSecRemoteDesktop, "")
	rowSearch(settingsFiles, m.SettingsRDPConfirmFiles, m.SettingsRDPConfirmFilesDescription, "远程桌面 遠端桌面 remote desktop clipboard")
	group(settingsFiles, m.SettingsSecTransfer, m.SettingsSecTransfer, "")
	row(settingsFiles, tools.FilesTransferAutoOpen, "")
	rowSearch(settingsFiles, tools.FilesClearCompleted, "", "上传和下载完成后自动清除记录 上傳和下載完成後自動清除記錄")
	row(settingsFiles, tools.FilesParallel, "")
	row(settingsFiles, tools.FilesKeepTimes, "")
	row(settingsFiles, tools.FilesCompressFolders, tools.FilesCompressFoldersDescription)
	row(settingsFiles, tools.FilesDropRZ, tools.FilesDropRZDescription)
	group(settingsFiles, m.SettingsSecDownload, m.SettingsSecDownload, "")
	row(settingsFiles, tools.FilesDownloadDirectory, tools.FilesDownloadAskDescription)
	if state.sftpDownloadDirectory != "" {
		row(settingsFiles, tools.FilesReceiveQuiet, tools.FilesReceiveQuietDescription)
	}
	row(settingsFiles, tools.FilesSZOverwrite, "")
	row(settingsFiles, tools.FilesDownloadByHostDate, "")

	tab = settingsTabAIProviders
	group(settingsAssistant, ai.AIDefaultModelGroup, ai.AIDefaultModelGroup, "")
	rowSearch(settingsAssistant, ai.AIDefaultModelRow, "", ai.AIDefaultModelGroup+" 模型 切换 切換 switch model")
	row(settingsAssistant, ai.ProvidersTitle, ai.Description)
	if state.ai.storeErr == nil {
		row(settingsAssistant, ai.ProviderAdd, ai.ProviderImport)
	}
	if provider, ok := state.aiSelectedProvider(); ok && store.IsCLIKind(provider.Kind) {
		group(settingsAssistant, ai.CLIAuthTitle, ai.CLIAuthTitle, "")
		// The row is named for the provider, whose name may be any word on the
		// page: the result says what the row is for, and opens it by a name of
		// its own. The words of its buttons find it too.
		actions := ai.CLIAuthLogin + " " + ai.CLIAuthRecheck
		if cliHasDeviceLogin(provider.Kind) {
			actions += " " + ai.CLIAuthDevice
		}
		add(settingsEntry{category: settingsAssistant, label: ai.CLIAuthTitle + " (" + provider.Name + ")", search: provider.Name + " " + actions,
			anchor: settingsCLIAuthAnchor})
	}
	if provider, ok := state.aiSelectedProvider(); ok && state.ai.storeErr == nil {
		row(settingsAssistant, ai.ModelsTitle, "")
		// Named for the provider, the row opens by a name of its own, so a
		// provider renamed under the words keeps it chosen.
		add(settingsEntry{category: settingsAssistant, label: fmt.Sprintf(ai.ModelsOfFmt, provider.Name), search: ai.ModelsRefresh + " " + ai.ModelsProbeAll,
			anchor: settingsModelsAnchor})
		if total, _ := state.aiModelsOf(provider.ID); total > 0 {
			row(settingsAssistant, ai.ModelSearchPH, "")
			sorts := strings.Join([]string{ai.ModelSortDefault, ai.ModelSortLatencyAsc, ai.ModelSortLatencyDesc, ai.ModelSortNameAsc}, " ")
			filters := strings.Join([]string{ai.ModelFilterAll, ai.ModelFilterEnabled, ai.ModelDefault}, " ")
			if state.ai.cfg.modelsStacked {
				// A narrow page stacks the filter over the sort: each row is
				// found by what it holds.
				add(settingsEntry{category: settingsAssistant, label: ai.ModelFilterAll + " / " + ai.ModelFilterEnabled + " / " + ai.ModelDefault,
					search: filters, anchor: settingsModelFilterAnchor})
				rowSearch(settingsAssistant, ai.ModelSortLabel, "", sorts)
			} else {
				// The filter's choices are found too, on the row that holds it.
				rowSearch(settingsAssistant, ai.ModelSortLabel, "", sorts+" "+filters)
			}
			if filtered := len(state.aiFilteredModels(provider.ID)); filtered > aiModelPreviewSize {
				// Named as the button reads now.
				if state.ai.cfg.modelsExpanded {
					row(settingsAssistant, ai.ModelCollapse, "")
				} else {
					row(settingsAssistant, ai.ModelExpandAll, "")
				}
			}
		}
		row(settingsAssistant, ai.ModelAdd, ai.ModelAddPH)
	}
	tab = settingsTabAIBehavior
	group(settingsAssistant, m.SettingsSecChat, m.SettingsSecChat, "")
	rowSearch(settingsAssistant, ai.ContextLines, state.aiContextHint(settings.contextLines), "终端上下文 終端機上下文 提问时发送的可见终端行数 詢問時傳送的終端機行數 询问时发送的终端行数 terminal context visible terminal lines sent per prompt Контекст терминала")
	rowSearch(settingsAssistant, ai.AttachmentTextLimit, "", "Office")
	row(settingsAssistant, ai.SendKey, "")
	row(settingsAssistant, ai.Instructions, ai.InstructionsDesc)
	group(settingsAssistant, m.SettingsSecHistory, m.SettingsSecHistory, "")
	row(settingsAssistant, ai.History, "")
	rowSearch(settingsAssistant, ai.ClearHistoryDesc, "", ai.ClearHistory)
	tab = settingsTabAISafety
	group(settingsAssistant, m.SettingsSecRun, m.SettingsSecRun, "")
	row(settingsAssistant, ai.AutoRun, ai.AutoRunDesc)
	row(settingsAssistant, ai.MaxSteps, "")
	rowSearch(settingsAssistant, ai.TargetLimit, "", "主机数量上限 主機數量上限 host limit")
	group(settingsAssistant, m.SettingsSecPrivacy, m.SettingsSecPrivacy, "")
	rowSearch(settingsAssistant, ai.Redact, "", "隐藏敏感信息 隱藏敏感資訊")
	if state.ai.routes.loaded {
		tab = settingsTabAIRoutes
		p, t := state.routeSettingsPolicy(), state.noteText
		routeRow := func(routeTab int, label, description string) {
			add(settingsEntry{category: settingsAssistant, label: label, description: description, anchor: label, routeTab: routeTab})
		}
		routeGroup := func(routeTab int, label string) {
			add(settingsEntry{category: settingsAssistant, label: label, anchor: label, routeTab: routeTab})
		}

		// Failover.
		routeRow(routeSettingsFailover, t("Failover", "故障转移", "Резервирование"), t("Retry failed requests with a backup model.", "请求失败时，使用备用模型继续当前任务。", "Если запрос не удался, повторить его с резервной моделью."))
		sourceModels := t("Source models", "生效范围", "Исходные модели")
		sourceDescription := t("Choose which current models can trigger routing.", "选择哪些当前模型可以触发路由。", "Выберите модели, для которых действует маршрутизация.")
		routeRow(routeSettingsFailover, sourceModels, sourceDescription)
		routeGroup(routeSettingsFailover, t("Backup priority", "备用模型优先级", "Приоритет резервных моделей"))
		routeRow(routeSettingsFailover, t("Advanced rules", "高级自定义规则", "Расширенные правила"), t("Match HTTP status codes and error messages before using the backup list.", "优先按 HTTP 状态码或错误信息匹配转移目标。", "Перед переходом к резервному списку проверять правила для кодов HTTP и сообщений об ошибках."))
		routeGroup(routeSettingsFailover, t("Recovery", "故障恢复", "Восстановление"))
		routeRow(routeSettingsFailover, t("Cooldown", "启用故障冷却", "Пауза"), t("Temporarily exclude failed targets from automatic routing.", "故障模型暂时不参与自动路由。", "Временно исключать недоступные модели из автоматической маршрутизации."))
		if p.Cool {
			routeRow(routeSettingsFailover, t("Cooldown (min)", "冷却时间（分钟）", "Пауза (мин)"), "")
		}
		routeRow(routeSettingsFailover, t("Check original model", "检查转移前模型是否恢复", "Проверять исходную модель"), t("Independent probes may cost tokens. Up to five attempts with increasing delays.", "独立探测可能产生少量费用，逐次延长间隔，最多检查五次。", "Отдельные проверки могут расходовать токены. До пяти попыток с растущими интервалами."))
		if p.Probe {
			routeRow(routeSettingsFailover, t("Interval (min)", "探测间隔（分钟）", "Интервал (мин)"), t("First check after cooldown, or after one interval without cooldown. Retry after 1×, 2×, 4× and 8× the interval.", "冷却结束后首次探测，未启用冷却时先等一个间隔。连续失败后依次等待 1、2、4、8 倍间隔，最多探测 5 次。", "Первая проверка пройдёт после паузы, а если пауза отключена, через один интервал. Задержки перед следующими проверками: 1×, 2×, 4× и 8× от интервала."))
		}
		routeRow(routeSettingsFailover, t("Automatically return when idle", "恢复后空闲时自动切回", "Возвращаться при простое"), t("When idle, start a cancellable countdown. When off, locked or rate-limited, ask first.", "探测通过且等待输入时开始倒计时，可取消。关闭、已锁定或达到切换上限时，仅提示手动切回。", "Пока чат ждёт ввода, начнётся обратный отсчёт. Его можно отменить. Если опция отключена, модель закреплена или достигнут лимит, потребуется подтверждение."))

		// Schedule. The second Source models row shares its painted name with
		// the Failover one; its result names the inner tab to tell them apart.
		routeRow(routeSettingsSchedule, t("Schedule", "时段路由", "Расписание"), t("Use the preferred model for each time window.", "在指定时段优先使用对应模型。", "Для каждого интервала использовать выбранную модель."))
		add(settingsEntry{category: settingsAssistant, label: sourceModels + " / " + t("Schedule", "时段路由", "Расписание"), description: sourceDescription, anchor: sourceModels, routeTab: routeSettingsSchedule})
		routeGroup(routeSettingsSchedule, t("Time windows", "时段优先级", "Интервалы времени"))

		// General.
		routeGroup(routeSettingsGeneral, t("Conversation", "会话策略", "Чат"))
		routeRow(routeSettingsGeneral, t("Session affinity", "保持会话模型（会话亲和性）", "Сохранять модель в чате"), t("Keep using the new model to reduce switches and extra token costs. Other chats are unaffected.", "模型切换后，当前会话将继续使用新模型，减少重复切换和额外的 Token 费用。其他会话不受影响。", "После переключения чат продолжит использовать новую модель. Это сократит число переключений и расход токенов. В других чатах модель не изменится."))
		routeRow(routeSettingsGeneral, t("Countdown (s)", "自动切换倒计时（秒）", "Отсчёт (с)"), t("Click the input box to require confirmation.", "点击输入框将取消倒计时，改为手动确认。", "Нажмите в поле ввода, чтобы отменить отсчёт и перейти к ручному подтверждению."))
		routeRow(routeSettingsGeneral, t("Automatic failovers per task", "单次任务最大自动故障转移次数", "Автопереключений при сбоях на задачу"), "")
		routeRow(routeSettingsGeneral, t("Switches per chat per hour", "每会话每小时最大自动切换次数", "Переключений в час на чат"), t("Further switches require confirmation.", "达到上限后，需手动确认切换。", "Все следующие переключения нужно подтверждать."))
		routeGroup(routeSettingsGeneral, t("History", "路由日志", "История"))
		routeRow(routeSettingsGeneral, t("Record events", "记录路由事件", "Записывать события"), t("Record model changes and recovery checks.", "记录模型切换和恢复探测结果。", "Записывать смены модели и результаты проверок доступности."))
		routeRow(routeSettingsGeneral, t("Retention (days)", "保留天数", "Срок хранения (дни)"), "")

		// History.
		routeRow(routeSettingsHistory, t("This conversation", "仅当前会话", "Только этот чат"), t("Filter the history and export by conversation.", "仅显示和导出当前会话的记录。", "Показывать и экспортировать историю только для текущего чата."))
	}
	tab = settingsTabNone

	group(settingsMCP, ai.MCPHTTPTitle, ai.MCPHTTPTitle, "")
	row(settingsMCP, ai.MCPEnable, ai.MCPEnableDesc)
	group(settingsMCP, ai.MCPSecConnect, ai.MCPSecConnect, "")
	if !browserPlatform() {
		// The two ways a client connects are the choice's options, and what they
		// were called as sections still finds it.
		stdioDescription := ai.AgentsDescription
		if state.ai.cfg.mcpVia == mcpViaStdio {
			stdioDescription = state.mcpViaDescription(mcpViaStdio)
		}
		rowSearch(settingsMCP, ai.MCPSecConnectVia, ai.MCPHTTPDescription+" "+stdioDescription, ai.MCPHTTPTitle+" "+ai.AgentsTitle+" stdio http mcp-serve")
		// The command a client runs is asked for only when it starts the server.
		if state.ai.cfg.mcpVia == mcpViaStdio {
			rowSearch(settingsMCP, ai.AgentCommandPath, ai.AgentCommandPathDesc, "命令路径 command path mcp-serve")
		}
	}
	rowSearch(settingsMCP, ai.MCPConfig, "", "HTTP stdio")
	group(settingsMCP, ai.MCPSecPermissions, ai.MCPSecPermissions, "")
	rowSearch(settingsMCP, ai.MCPMode, aiModeHint(settings.mcpMode, ai.MCPModeDesc), "наблюдение запрашивать")
	if !browserPlatform() {
		row(settingsMCP, ai.MCPQuietApproval, ai.MCPQuietApprovalDesc)
		row(settingsMCP, ai.AgentMode, aiModeHint(settings.agentMode, ai.AgentModeDesc))
		rowSearch(settingsMCP, ai.MCPHostTerminals, "", "terminal_sudo_exec terminal_shell_open terminal_shell_send")
	}
	group(settingsMCP, ai.MCPBlocklist, ai.MCPBlocklist, ai.MCPBlocklistDesc)
	group(settingsMCP, ai.MCPSecScope, ai.MCPSecScope, "")
	row(settingsMCP, ai.AgentHosts, ai.AgentHostsNoneDesc)
	if !browserPlatform() {
		row(settingsMCP, ai.AgentTransfer, ai.AgentTransferDesc)
	}
	group(settingsMCP, ai.MCPSecService, ai.MCPSecService, "")
	if !browserPlatform() {
		rowSearch(settingsMCP, ai.MCPListenHost, "", "127.0.0.1 localhost")
		row(settingsMCP, ai.MCPPort, "")
	}
	row(settingsMCP, ai.MCPEndpoint, "")
	row(settingsMCP, ai.MCPToken, ai.MCPTokenDesc)
	if !browserPlatform() {
		// The folder serves the HTTP server's transfers; its name alone heads the
		// page's row, and the server's name finds it too.
		rowSearch(settingsMCP, ai.MCPTransferDirectory, "", "SFTP HTTP MCP 传输目录 傳輸目錄 transfer folder локальная папка для передачи файлов")
	}
	group(settingsMCP, ai.MCPSecActivity, ai.MCPSecActivity, "")
	row(settingsMCP, ai.AgentActivity, ai.AgentActivityNone)

	group(settingsSecurity, m.AppLock.SettingsTitle, m.AppLock.SettingsTitle, "")
	rowSearch(settingsSecurity, m.AppLock.Protection, m.AppLock.SettingsDescription, "master password lock unlock 锁屏 主密码")
	row(settingsSecurity, m.AppLock.ChangePassword, "")
	rowSearch(settingsSecurity, m.AppLock.SystemTitle, m.AppLock.SystemDescription, "Windows Hello Touch ID fingerprint biometric 系统解锁 指纹")
	group(settingsSecurity, m.SessionLogs.SettingsGroup, m.SessionLogs.SettingsGroup, "")
	row(settingsSecurity, m.SessionLogs.SettingsCaptureRow, m.SessionLogs.SettingsCaptureDescription)
	row(settingsSecurity, m.SessionLogs.SettingsStorageRow, m.SessionLogs.SettingsStorageDescription)
	// The two clear buttons sit on the storage row: they are found by their
	// words and open that row.
	group(settingsSecurity, m.SessionLogs.SettingsStorageRow, m.SessionLogs.ClearUnfavorited, m.SessionLogs.ClearUnfavoritedPrompt)
	group(settingsSecurity, m.SessionLogs.SettingsStorageRow, m.SessionLogs.ClearAll, m.SessionLogs.ClearAllPrompt)
	group(settingsSecurity, m.SettingsVault, m.SettingsVault, "")
	row(settingsSecurity, m.SettingsVaultContents, m.SettingsVaultEmpty)
	rowSearch(settingsSecurity, m.VaultSSHAgentToggle, m.VaultSSHAgentDescription, "ssh-agent vault SSH_AUTH_SOCK git lazygit sign key agent")
	if state.vaultSSHAgentShellVisible() {
		row(settingsSecurity, m.VaultSSHAgentShellSelect, m.VaultSSHAgentShellTestReady)
	}

	tab = settingsTabBackupSync
	rowSearch(settingsBackup, m.SettingsTabBackupSync, "", tools.BackupGroupSync)
	addServerDescription := tools.SyncRowNone
	if state.sync.configured() {
		row(settingsBackup, tools.SyncRow, "")
		addServerDescription = ""
	}
	row(settingsBackup, tools.SyncAddServer, addServerDescription)
	group(settingsBackup, m.SettingsSecSyncStatus, m.SettingsSecSyncStatus, "")
	row(settingsBackup, tools.SyncAuto, tools.SyncAutoDescription)
	if state.sync.configured() && state.sync.keepsVersions() {
		rowSearch(settingsBackup, tools.SyncKeep, tools.SyncKeepDescription, "旧备份 旧版本 历史版本 version history backups")
	}
	row(settingsBackup, tools.SyncRunRow, tools.SyncRunNever)
	tab = settingsTabBackupScope
	rowSearch(settingsBackup, m.SettingsTabBackupScope, tools.SyncScopeDescription, tools.SyncScopeGroup)
	row(settingsBackup, tools.SyncScopeHosts, tools.SyncScopeHostsDescription)
	rowSearch(settingsBackup, tools.SyncScopeSettings, "", "代理 proxy")
	for _, entry := range [...]struct{ label, description string }{
		{tools.SyncScopeOutboundProxy, tools.SyncScopeOutboundProxyDescription},
		{tools.SyncScopeNotes, tools.SyncScopeNotesDescription},
		{tools.SyncScopeSnippets, ""},
		{tools.SyncScopeRoutes, ""},
		{tools.SyncScopeForwards, ""},
		{tools.SyncScopeWorkspaces, ""},
		{tools.SyncScopeCredentials, tools.SyncScopeCredentialsDescription},
		{tools.SyncScopeKeys, tools.SyncScopeKeysDescription},
		{tools.SyncScopeAI, tools.SyncScopeAIDescription},
		{tools.SyncScopeRules, tools.SyncScopeRulesDescription},
	} {
		row(settingsBackup, entry.label, entry.description)
	}
	rowSearch(settingsBackup, tools.SyncScopeKnownHosts, "", "known_hosts")
	tab = settingsTabBackupFile
	rowSearch(settingsBackup, m.SettingsTabBackupFile, "", tools.BackupGroupFile)
	row(settingsBackup, tools.BackupExportRow, tools.BackupExportDescription)
	tab = settingsTabNone

	about := m.About
	if !updatesManagedByServer() {
		rowSearch(settingsUpdates, tools.GeneralUpdateSource, "", "CNB 镜像 鏡像")
		row(settingsUpdates, tools.GeneralUpdateStartup, tools.GeneralUpdateStartupDescription)
		if state.supportsInPlaceUpdate() {
			row(settingsUpdates, tools.GeneralUpdateAutoDownload, tools.GeneralUpdateAutoDownloadDescription)
		}
		rowSearch(settingsUpdates, tools.GeneralUpdate, "", "GitHub Releases dl.motty.page")
	}
	group(settingsUpdates, tools.ChangelogTitle, tools.ChangelogTitle, "")

	facts := aboutFacts()
	// The copy row heads the page, above the facts it copies.
	group(settingsAbout, about.InfoTitle, about.CopyRow, "")
	row(settingsAbout, about.Version, facts.versionText)
	row(settingsAbout, about.Platform, facts.platform)
	rowSearch(settingsAbout, about.Build, facts.buildText(about), facts.buildDate)
	row(settingsAbout, about.Runtime, facts.runtime)
	group(settingsAbout, about.CommunityTitle, about.CommunityTitle, "")
	row(settingsAbout, about.QQ, about.QQDescription)
	row(settingsAbout, about.WeChat, about.WeChatDescription)
	row(settingsAbout, about.Discord, "")
	row(settingsAbout, about.Issues, "")
	group(settingsAbout, about.ProjectTitle, about.ProjectTitle, "")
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
	changed := false
	if state.settingsCategory != entry.category || state.settingsSubTab() != entry.tab {
		state.selectSettingsCategory(entry.category)
		state.previewSettingsTab(entry.tab)
		changed = true
	}
	if entry.tab == settingsTabAIRoutes && state.showRouteSettingsTab(entry.routeTab) {
		changed = true
	}
	if changed {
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
	if entry.tab == settingsTabAIRoutes {
		state.showRouteSettingsTab(entry.routeTab)
	}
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
	top := float32(view.selected) * settingsNavResultStep()
	bottom := top + settingsNavResultHeight()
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
		rows := max(int(state.settings.navView/settingsNavResultStep()), 1)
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
			MarginSides(14, 14, 10, 12)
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
		foreground, background = pal.accent, pal.surfaceHot
	case hovered:
		foreground, background = pal.text, pal.surfaceSoft
	}
	row := ui.Row().Height(settingsNavResultHeight()).Shrink(0).MarginX(12).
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
			ui.Text(entry.label).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(foreground).Ellipsis()
			ui.Text(category).FontSize(metrics.FontSizeS).Color(pal.muted).Ellipsis()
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
			// The ring has ended; the name stays so the page can go on
			// following the row until the reader moves it.
			return
		}
	}
	canvas.RoundedBorder(gfx.Rect{X: x1, Y: y1, Width: x2 - x1, Height: y2 - y1},
		radius.control, 2, withAlpha(state.pal.focus, 0.95), gfx.Color{})
}
