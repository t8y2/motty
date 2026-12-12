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

type settingsDrawerTarget uint8

const (
	settingsDrawerNone settingsDrawerTarget = iota
	settingsDrawerHostTags
	settingsDrawerSyncScope
)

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
	anchor       string
	revealAnchor string
	advanced     settingsAdvancedGroup
	openDrawer   settingsDrawerTarget
	expandFind   bool
}

// settingsUI is the state of searching, and of scrolling to a result.
type settingsUI struct {
	search text.Editor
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

	// pageMotion and navMotion are how the next target change is presented: a
	// wheel notch eases over settingsWheelMotion, while a trackpad's precise
	// delta and a programmatic jump leave the zero motion, which lands at once.
	// The last wheel's motion stays in the view between frames, so the whole
	// move keeps its curve; every programmatic move clears it.
	pageMotion, navMotion gfx.Motion
	// pageShown and navShown are the offsets the last declaration laid out at:
	// on the way to a target they are the animated values, and the search anchor
	// is measured from the page's.
	pageShown, navShown float32

	// aboutCopied says the About page's build facts have been put on the
	// clipboard in this visit, so its button says so.
	aboutCopied bool
	// aboutSelection is what the user selected of the build's facts, to copy it.
	aboutSelection ui.TextSelectionState

	// controls are the page's controls, recorded while it is declared and
	// painted once it is laid out.
	controls []settingsControl
	actions  []components.ButtonAction
	colors   []gfx.Color

	// declared is what the last declaration laid out: its scrolling column, the
	// navigation list and the search anchor, read once the page has ended.
	declared settingsPage

	// Progressive-disclosure, drawer and modified-filter UI state.
	onlyModified          bool
	modifiedReady         bool
	modifiedDirty         bool
	modifiedLang          i18n.Language
	modifiedPill          string
	modifiedTitle         string
	modifiedItems         []modifiedSettingItem
	advOpen               [settingsAdvCount]bool
	hostTagsDrawerOpen    bool
	hostTagInput          text.Editor
	hostTagField          ui.Field
	hostTagBound          bool
	hostTagErr            string
	syncScopeDrawerOpen   bool
	syncServiceMenuOpen   bool
	shortcutsOnlyModified bool
	findExpanded          bool
	visualRadioIDs        [8]gfx.ID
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
		view.built, view.count, view.raw = false, 0, ""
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
	m, tools, ai, sec := state.messages, state.messages.Tools, state.messages.AISettings, state.messages.Sections
	m2 := state.messages.Autofill
	row := func(category settingsCategory, label, description string) {
		add(settingsEntry{category: category, label: label, description: description, anchor: label})
	}
	rowSearch := func(category settingsCategory, label, description, search string) {
		add(settingsEntry{category: category, label: label, description: description, search: search, anchor: label})
	}
	group := func(category settingsCategory, anchor, label, description string) {
		add(settingsEntry{category: category, label: label, description: description, anchor: anchor})
	}
	advRow := func(category settingsCategory, adv settingsAdvancedGroup, advTitle, label, description, search string) {
		anchor := advTitle
		if state.settings.advOpen[adv] {
			anchor = label
		}
		add(settingsEntry{
			category: category, label: label, description: description,
			search: search, anchor: anchor, revealAnchor: label, advanced: adv,
		})
	}
	condRow := func(category settingsCategory, visible bool, masterAnchor, label, description, search string) {
		anchor := masterAnchor
		if visible {
			anchor = label
		}
		add(settingsEntry{
			category: category, label: label, description: description,
			search: search, anchor: anchor,
		})
	}

	// 1. General
	row(settingsGeneral, m.SettingsLanguage, "")
	if state.options.StartAtLogin != nil {
		row(settingsGeneral, tools.GeneralLogin, "")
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
	row(settingsGeneral, tools.CloseWindowConfirmRow, "")
	if state.options.NewWindow != nil {
		advRow(settingsGeneral, settingsAdvGeneral, sec.GeneralAdvancedGroup, tools.GeneralRelaunch, "", "")
	}
	if state.options.D3D11Renderer {
		advRow(settingsGeneral, settingsAdvGeneral, sec.GeneralAdvancedGroup, m.SettingsD3D11Memory, m.SettingsD3D11MemoryDescription, "graphics GPU memory")
	}

	// 2. Layout & tabs
	rowSearch(settingsLayout, m.SettingsInterface, "", "terminal only minimal focus warp interface mode")
	row(settingsLayout, m.SettingsTabOrientation, "")
	if state.tabOrientation == tabsHorizontal {
		row(settingsLayout, m.SettingsHorizontalTabWidth, m.SettingsHorizontalTabWidthDescription)
		row(settingsLayout, m.SettingsHorizontalTabWidthMode, m.SettingsHorizontalTabWidthModeDescription)
	} else {
		row(settingsLayout, m.SettingsTabsAutoHide, m.SettingsTabsAutoHideDescription)
		row(settingsLayout, m.SettingsTabsGrouping, m.SettingsTabsGroupingDescription)
	}
	row(settingsLayout, tools.TabTitleRow, tools.TabTitleDescription)
	row(settingsLayout, m.SettingsTabDoubleClick, "")
	if !state.terminalOnly {
		row(settingsLayout, m.SettingsSidebar, m.SettingsSidebarHint)
		group(settingsLayout, m.SettingsSidebar, m.HideAppNavigation, m.HideAppNavigationDescription)
		row(settingsLayout, m.SettingsToolbarPosition, m.SettingsToolbarPositionDescription)
		for _, label := range []string{m.Toolbars.Window, m.Toolbars.Terminal, m.Toolbars.SFTP} {
			row(settingsLayout, label, m.Toolbars.Description)
		}
		group(settingsLayout, m.Toolbars.Window, m.HostsPanel.FloatRDP, m.HostsPanel.FloatRDPDescription)
	}
	advRow(settingsLayout, settingsAdvLayout, sec.LayoutAdvancedGroup, m.SettingsTabNumbers, "", "")
	advRow(settingsLayout, settingsAdvLayout, sec.LayoutAdvancedGroup, m.SettingsNumberDuplicateTabs, m.SettingsNumberDuplicateTabsDescription, "")
	advRow(settingsLayout, settingsAdvLayout, sec.LayoutAdvancedGroup, m.SettingsTabNumberKeys, m.SettingsTabNumberKeysDescription, "")
	advRow(settingsLayout, settingsAdvLayout, sec.LayoutAdvancedGroup, m.SettingsWorkspaceMaxPanes, m.SettingsWorkspaceMaxPanesDescription, "")
	advRow(settingsLayout, settingsAdvLayout, sec.LayoutAdvancedGroup, m.SettingsOutputAlerts, m.SettingsOutputAlertsDescription, "")
	advRow(settingsLayout, settingsAdvLayout, sec.LayoutAdvancedGroup, m.SettingsToastPosition, "", "")

	// 3. Appearance
	row(settingsAppearance, m.SettingsAppearance, "")
	row(settingsAppearance, m.SettingsAppearanceFollowTerminal, "")
	rowSearch(settingsAppearance, m.SettingsCorners, "", "round square rounded corner radius")
	rowSearch(settingsAppearance, m.SettingsIconColor, m.SettingsIconColorDescription, "logo icon taskbar dock tray")
	rowSearch(settingsAppearance, m.SettingsAnimationsOff, "", "motion animation reduce transition")
	row(settingsAppearance, m.SettingsTextSize, "")
	if state.interfaceFontRowVisible() {
		row(settingsAppearance, m.SettingsInterfaceFont, "")
	}

	// 4. Terminal
	group(settingsTerminal, tools.SchemeGroup, tools.SchemeGroup, tools.SchemeDescription)
	if state.terminalTransparent() {
		rowSearch(settingsTerminal, m.SettingsTransparency, m.SettingsTransparencyDescription, "opacity transparency translucent")
		if state.options.WindowBlur {
			rowSearch(settingsTerminal, m.SettingsTerminalBlur, m.SettingsTerminalBlurDescription, "blur frosted glass")
		}
	}
	bgOn := state.bg.set && !state.bg.disabled
	row(settingsTerminal, tools.BgEnabled, "")
	condRow(settingsTerminal, bgOn, tools.BgEnabled, tools.BgRow, tools.BgRowNone, "")
	condRow(settingsTerminal, bgOn, tools.BgEnabled, tools.BgHideApplication, tools.BgHideApplicationDescription, "")
	condRow(settingsTerminal, bgOn, tools.BgEnabled, tools.BgVisibility, "", "")
	condRow(settingsTerminal, bgOn, tools.BgEnabled, tools.BgBlur, "", "blur")

	row(settingsTerminal, m.SettingsTerminalFontFamily, "")
	row(settingsTerminal, m.SettingsTerminalFontSize, "")
	row(settingsTerminal, tools.LineHeightRow, "")
	row(settingsTerminal, m.SettingsTerminalLigatures, m.SettingsTerminalLigaturesDescription)
	row(settingsTerminal, tools.PaddingRow, "")
	row(settingsTerminal, tools.TerminalBottomRows, "")
	row(settingsTerminal, tools.OutputLogTimeRow, tools.OutputLogTimeDescription)
	row(settingsTerminal, tools.CursorRow, tools.CursorDescription)
	row(settingsTerminal, tools.CursorShapeRow, "")
	condRow(settingsTerminal, state.terminalCursorStyle != cursorBlock, tools.CursorShapeRow, tools.CursorThicknessRow, "", "")
	row(settingsTerminal, tools.CopyOnSelectRow, "")
	row(settingsTerminal, tools.RightClickPasteRow, tools.RightClickPasteDescription)
	row(settingsTerminal, tools.PasteConfirmRow, tools.PasteConfirmDescription)
	condRow(settingsTerminal, !state.pasteConfirmOff, tools.PasteConfirmRow, m.PasteReview.Interval, m.PasteReview.IntervalDescription, "")

	row(settingsTerminal, m.SettingsLocalStart, m.SettingsLocalStartDescription)
	if localShellSettingVisible() {
		row(settingsTerminal, m.SettingsLocalShell, m.SettingsLocalShellDescription)
	}
	group(settingsTerminal, state.messages.History.SuggestRow, m.Completion.Group, "")
	row(settingsTerminal, state.messages.History.SuggestRow, state.messages.History.SuggestDescription)
	row(settingsTerminal, state.messages.History.SettingsRow, state.messages.History.SettingsDescription)
	row(settingsTerminal, state.messages.History.ClearRow, state.messages.History.ClearDescription)
	group(settingsTerminal, tools.HighlightEnabled, tools.HighlightGroup, "")
	row(settingsTerminal, tools.HighlightEnabled, tools.HighlightEnabledDescription)
	condRow(settingsTerminal, !state.highlighting.off, tools.HighlightEnabled, tools.HighlightRules, "", "")
	row(settingsTerminal, m2.Row, m2.RowDescription)
	row(settingsTerminal, tools.CloseConfirmRow, "")

	findGroupAnchor := sec.TerminalAdvancedGroup
	if state.settings.advOpen[settingsAdvTerminal] {
		findGroupAnchor = m.FindSettings.Title
	}
	add(settingsEntry{
		category: settingsTerminal, label: m.FindSettings.Title, anchor: findGroupAnchor,
		revealAnchor: m.FindSettings.Title, advanced: settingsAdvTerminal, expandFind: true,
	})
	for _, findLabel := range [...]string{
		m.FindSettings.Foreground,
		m.FindSettings.Background,
		m.FindSettings.Opacity,
		m.FindSettings.Origin,
	} {
		findAnchor := sec.TerminalAdvancedGroup
		if state.settings.advOpen[settingsAdvTerminal] {
			findAnchor = m.FindSettings.Title
			if state.settings.findExpanded {
				findAnchor = findLabel
			}
		}
		add(settingsEntry{
			category: settingsTerminal, label: findLabel, anchor: findAnchor,
			revealAnchor: findLabel, advanced: settingsAdvTerminal, expandFind: true,
		})
	}
	advRow(settingsTerminal, settingsAdvTerminal, sec.TerminalAdvancedGroup, m.SettingsTerminalScrollback, m.SettingsTerminalScrollbackDescription, "")
	advRow(settingsTerminal, settingsAdvTerminal, sec.TerminalAdvancedGroup, tools.FontFallbackRow, tools.FontFallbackEmpty, "")
	advRow(settingsTerminal, settingsAdvTerminal, sec.TerminalAdvancedGroup, tools.IntenseRow, tools.IntenseDescription, "")
	advRow(settingsTerminal, settingsAdvTerminal, sec.TerminalAdvancedGroup, tools.GutterRow, "", "")
	advRow(settingsTerminal, settingsAdvTerminal, sec.TerminalAdvancedGroup, m.SettingsTerminalScrollbarSize, "", "")
	advRow(settingsTerminal, settingsAdvTerminal, sec.TerminalAdvancedGroup, tools.CursorProgramRow, tools.CursorProgramDescription, "")
	advRow(settingsTerminal, settingsAdvTerminal, sec.TerminalAdvancedGroup, m.SettingsTerminalClipboard, m.SettingsTerminalClipboardDescription, "")
	advRow(settingsTerminal, settingsAdvTerminal, sec.TerminalAdvancedGroup, m.SettingsTerminalOption, m.SettingsTerminalOptionDescription, "")
	advRow(settingsTerminal, settingsAdvTerminal, sec.TerminalAdvancedGroup, tools.WordSeparatorsRow, tools.WordSeparatorsDescription, "")
	advRow(settingsTerminal, settingsAdvTerminal, sec.TerminalAdvancedGroup, m.SettingsNetworkProxy, m.SettingsNetworkProxyDescription, "")
	advRow(settingsTerminal, settingsAdvTerminal, sec.TerminalAdvancedGroup, tools.InputClickRow, tools.InputClickDescription, "")
	advRow(settingsTerminal, settingsAdvTerminal, sec.TerminalAdvancedGroup, tools.LinkPlainClickRow, tools.LinkPlainClickDescription, "")
	advRow(settingsTerminal, settingsAdvTerminal, sec.TerminalAdvancedGroup, tools.PasteImageRow, tools.PasteImageDescription, "")
	advRow(settingsTerminal, settingsAdvTerminal, sec.TerminalAdvancedGroup, m.Completion.TabCycleRow, m.Completion.TabCycleDescription, "")
	advRow(settingsTerminal, settingsAdvTerminal, sec.TerminalAdvancedGroup, m.Completion.AcceptHintRow, "", "")
	if localShellSettingVisible() {
		advRow(settingsTerminal, settingsAdvTerminal, sec.TerminalAdvancedGroup, m.SettingsLocalStartupCommands, m.SettingsLocalStartupDescription, "")
	}
	advRow(settingsTerminal, settingsAdvTerminal, sec.TerminalAdvancedGroup, tools.PasswordHintRow, tools.PasswordHintDescription, "")
	advRow(settingsTerminal, settingsAdvTerminal, sec.TerminalAdvancedGroup, tools.ContainerShellRow, tools.ContainerShellDescription, "")
	if state.containerShellMode == containerShellCustom {
		advRow(settingsTerminal, settingsAdvTerminal, sec.TerminalAdvancedGroup, tools.ContainerShellCustomRow, tools.ContainerShellCustomDescription, "")
	}
	advRow(settingsTerminal, settingsAdvTerminal, sec.TerminalAdvancedGroup, tools.LatencyRow, tools.LatencyDescription, "")
	advRow(settingsTerminal, settingsAdvTerminal, sec.TerminalAdvancedGroup, tools.BellRow, tools.BellDescription, "")
	advRow(settingsTerminal, settingsAdvTerminal, sec.TerminalAdvancedGroup, tools.NotifyRow, tools.NotifyDescription, "")

	// 5. Connection
	row(settingsConnection, m.SettingsDefaultSSHUsername, m.SettingsDefaultSSHUsernameDescription)
	row(settingsConnection, m.SettingsDefaultSSHPort, m.SettingsDefaultSSHPortDescription)
	row(settingsConnection, m.SettingsConnectionTimeout, m.SettingsConnectionTimeoutDescription)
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
	row(settingsConnection, m.SettingsRestore, m.SettingsRestoreDescription)
	row(settingsConnection, m.SettingsStartupEnable, m.SettingsStartupEnableDescription)
	condRow(settingsConnection, state.startupEnabled, m.SettingsStartupEnable, m.SettingsStartupRow, m.SettingsStartupDescription, "")
	condRow(settingsConnection, state.startupEnabled, m.SettingsStartupEnable, m.SettingsStartupReuse, m.SettingsStartupReuseDescription, "")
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
	row(settingsConnection, tools.ProxyRow, tools.ProxyDescriptionNone)
	group(settingsConnection, state.messages.ProxyProfiles.Group, state.messages.ProxyProfiles.Group, state.messages.ProxyProfiles.RowDescription)
	sshSyncOwner := state.syncLeader()
	sshSyncOwner.sshSyncLoad()
	sshSyncOn := sshSyncOwner.sshSync.file.Enabled
	row(settingsConnection, state.messages.SSHSync.ToggleRow, state.messages.SSHSync.ToggleDescription)
	condRow(settingsConnection, sshSyncOn, state.messages.SSHSync.ToggleRow, state.messages.SSHSync.FileRow, "", "")
	condRow(settingsConnection, sshSyncOn, state.messages.SSHSync.ToggleRow, state.messages.SSHSync.NowRow, "", "")
	add(settingsEntry{category: settingsConnection, label: m.HostTags.Group, anchor: m.HostTags.Group, openDrawer: settingsDrawerHostTags})
	advRow(settingsConnection, settingsAdvConnection, sec.ConnAdvancedGroup, m.SettingsShare, m.SettingsShareDescription, "")

	// 6. Files
	group(settingsFiles, tools.FilesPanelGroup, tools.FilesPanelGroup, "")
	row(settingsFiles, tools.FilesPanelAutoOpen, "")
	row(settingsFiles, tools.FilesFollow, tools.FilesFollowDescription)
	condRow(settingsFiles, !state.sftpFollowOff, tools.FilesFollow, tools.FilesFollowSetup, tools.FilesFollowSetupDescription, "")
	row(settingsFiles, tools.FilesTerminalFollow, tools.FilesTerminalFollowDescription)
	group(settingsFiles, tools.FilesWindowGroup, tools.FilesWindowGroup, "")
	row(settingsFiles, tools.FilesDefaultSort, tools.FilesDefaultSortDescription)
	row(settingsFiles, tools.FilesWindowOrder, tools.FilesWindowOrderDescription)
	row(settingsFiles, tools.FilesOpenMode, tools.FilesOpenModeDescription)
	row(settingsFiles, tools.FilesDirectoryTree, "")
	row(settingsFiles, tools.FilesEditor, tools.FilesEditorDescription)
	if state.customEditorSettingVisible() {
		condRow(settingsFiles, state.defaultEditor == editorCustom, tools.FilesEditor, tools.FilesCustomEditor, tools.FilesEditorCustomDescription, "")
	}
	row(settingsFiles, tools.FilesDownloadDirectory, tools.FilesDownloadAskDescription)
	if state.sftpDownloadDirectory != "" {
		row(settingsFiles, tools.FilesReceiveQuiet, tools.FilesReceiveQuietDescription)
	}
	row(settingsFiles, m.SettingsFileRenameOnClick, m.SettingsFileRenameOnClickDescription)
	row(settingsFiles, tools.FilesSZOverwrite, tools.FilesSZOverwriteDescription)
	row(settingsFiles, tools.FilesParallel, "")
	advRow(settingsFiles, settingsAdvFiles, sec.FilesAdvancedGroup, tools.FilesPathStyle, tools.FilesPathDescription, "")
	advRow(settingsFiles, settingsAdvFiles, sec.FilesAdvancedGroup, tools.FilesColumns, tools.FilesColumnsDescription, "")
	advRow(settingsFiles, settingsAdvFiles, sec.FilesAdvancedGroup, tools.FilesPreviewLimit, tools.FilesPreviewLimitDescription, "")
	advRow(settingsFiles, settingsAdvFiles, sec.FilesAdvancedGroup, tools.FilesTransferAutoOpen, "", "")
	advRow(settingsFiles, settingsAdvFiles, sec.FilesAdvancedGroup, tools.FilesClearCompleted, tools.FilesClearCompletedDescription, "")
	advRow(settingsFiles, settingsAdvFiles, sec.FilesAdvancedGroup, tools.FilesDownloadByHostDate, tools.FilesDownloadByHostDateDescription, "")
	advRow(settingsFiles, settingsAdvFiles, sec.FilesAdvancedGroup, tools.FilesKeepTimes, tools.FilesKeepTimesDescription, "")
	advRow(settingsFiles, settingsAdvFiles, sec.FilesAdvancedGroup, tools.FilesLocalDoubleClick, "", tools.FilesOpenInMotty+" "+tools.FilesOpenLocally+" "+tools.FilesDoubleClickUpload)

	// 7. AI Assistant
	row(settingsAssistant, sec.AIDefaultModelRow, sec.AIDefaultModelDesc)
	row(settingsAssistant, ai.ProvidersTitle, ai.Description)
	row(settingsAssistant, ai.ModelsTitle, "")
	row(settingsAssistant, ai.AutoRun, ai.AutoRunDesc)
	row(settingsAssistant, ai.SendKey, "")
	row(settingsAssistant, ai.History, ai.HistoryDesc)
	row(settingsAssistant, ai.ClearHistory, ai.ClearHistoryDesc)
	advRow(settingsAssistant, settingsAdvAssistant, sec.AIAdvancedGroup, ai.MaxSteps, ai.MaxStepsDesc, "")
	advRow(settingsAssistant, settingsAdvAssistant, sec.AIAdvancedGroup, ai.TargetLimit, ai.TargetLimitDesc, "")
	advRow(settingsAssistant, settingsAdvAssistant, sec.AIAdvancedGroup, ai.ContextLines, ai.ContextLinesDesc, "")
	advRow(settingsAssistant, settingsAdvAssistant, sec.AIAdvancedGroup, ai.AttachmentTextLimit, ai.AttachmentTextLimitDesc, "")
	advRow(settingsAssistant, settingsAdvAssistant, sec.AIAdvancedGroup, ai.Redact, ai.RedactDesc, "")

	// 8. MCP
	mcpOn := state.ai.settings.mcpEnabled
	group(settingsMCP, ai.MCPHTTPTitle, ai.MCPHTTPTitle, ai.MCPHTTPDescription)
	row(settingsMCP, ai.MCPEnable, ai.MCPEnableDesc)
	condRow(settingsMCP, mcpOn, ai.MCPEnable, ai.MCPMode, ai.MCPModeDesc, "")
	condRow(settingsMCP, mcpOn, ai.MCPEnable, ai.MCPEndpoint, "", "")
	condRow(settingsMCP, mcpOn, ai.MCPEnable, ai.MCPToken, ai.MCPTokenDesc, "")
	group(settingsMCP, ai.AgentsTitle, ai.AgentsTitle, ai.AgentsDescription)
	row(settingsMCP, ai.AgentMode, ai.AgentModeDesc)
	row(settingsMCP, ai.AgentHosts, ai.AgentHostsNoneDesc)
	row(settingsMCP, ai.AgentConfig, "")
	row(settingsMCP, ai.AgentActivity, ai.AgentActivityNone)

	// 9. Security
	lockOn := state.appLockEnabled()
	rowSearch(settingsSecurity, m.AppLock.Protection, m.AppLock.SettingsDescription, "master password lock unlock 锁屏 主密码")
	condRow(settingsSecurity, lockOn, m.AppLock.Protection, m.AppLock.ChangePassword, "", "")
	condRow(settingsSecurity, lockOn, m.AppLock.Protection, m.AppLock.SystemTitle, m.AppLock.SystemDescription, "Windows Hello Touch ID fingerprint biometric 系统解锁 指纹")
	row(settingsSecurity, m.SessionLogs.SettingsCaptureRow, m.SessionLogs.SettingsCaptureDescription)
	row(settingsSecurity, m.SessionLogs.SettingsStorageRow, m.SessionLogs.SettingsStorageDescription)
	row(settingsSecurity, m.SessionLogs.ClearUnfavorited, m.SessionLogs.ClearUnfavoritedPrompt)
	row(settingsSecurity, m.SessionLogs.ClearAll, m.SessionLogs.ClearAllPrompt)
	row(settingsSecurity, m.SettingsVault, m.SettingsVaultEmpty)

	// 10. Backup & sync
	row(settingsBackup, tools.SyncRow, tools.SyncRowNone)
	row(settingsBackup, tools.SyncAuto, tools.SyncAutoDescription)
	row(settingsBackup, tools.SyncScopeGroup, tools.SyncScopeDescription)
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
		add(settingsEntry{
			category: settingsBackup, label: entry.label, description: entry.description,
			anchor: tools.SyncScopeGroup, openDrawer: settingsDrawerSyncScope,
		})
	}
	row(settingsBackup, tools.SyncRunRow, tools.SyncRunNever)
	row(settingsBackup, tools.BackupExportRow, tools.BackupExportDescription)

	// 11. Keyboard shortcuts
	if state.options.SetGlobalToggleShortcut != nil {
		rowSearch(settingsShortcuts, m.ShortcutGlobalToggle, m.ShortcutGlobalToggleDescription, "global hotkey summon toggle show hide quake 全局 热键 呼出 隐藏 唤出")
	}
	if primaryModifier == gfx.ModifierMeta {
		rowSearch(settingsShortcuts, m.ShortcutsDesktopCommandCtrl, m.ShortcutsDesktopCommandCtrlDesc, "remote desktop rdp command cmd ctrl windows copy paste save open new redo control 远程桌面 复制 粘贴 保存 打开 新建 重做")
	}
	if !state.settings.shortcutsOnlyModified {
		row(settingsShortcuts, m.ShortcutsTerminalPriority, m.ShortcutsTerminalPriorityDescription)
		for _, grp := range [...][]shortcutAction{
			shortcutsGlobalGroupActions[:],
			shortcutsTabsGroupActions[:],
			shortcutsTerminalGroupActions[:],
			shortcutsToolsGroupActions[:],
		} {
			for _, action := range grp {
				row(settingsShortcuts, state.shortcutActionLabel(action), state.shortcuts.labels[action])
			}
		}
		for _, help := range state.completionKeys() {
			advRow(settingsShortcuts, settingsAdvShortcuts, sec.ShortcutsCompletionHelp, help.label, help.keys+" "+help.description, "")
		}
	} else {
		for _, grp := range [...][]shortcutAction{
			shortcutsGlobalGroupActions[:],
			shortcutsTabsGroupActions[:],
			shortcutsTerminalGroupActions[:],
			shortcutsToolsGroupActions[:],
		} {
			for _, action := range grp {
				add(settingsEntry{
					category: settingsShortcuts, label: state.shortcutActionLabel(action),
					description: state.shortcuts.labels[action], anchor: sec.ShortcutsModifiedEmpty,
					revealAnchor: state.shortcutActionLabel(action),
				})
			}
		}
	}

	// 12. About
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
	row(settingsAbout, tools.DiagnosticsRow, tools.DiagnosticsDescription)
	row(settingsAbout, about.QQ, about.QQDescription)
	row(settingsAbout, about.WeChat, about.WeChatDescription)
	row(settingsAbout, about.Discord, "")
	row(settingsAbout, about.Issues, "")
	row(settingsAbout, about.Repo, "")
	row(settingsAbout, about.Docs, "")
	row(settingsAbout, about.Viva, "")
}

func (state *State) applySettingsEntryReveal(entry settingsEntry) string {
	state.settings.onlyModified = false
	target := entry.anchor
	if entry.category == settingsShortcuts && state.settings.shortcutsOnlyModified {
		state.settings.shortcutsOnlyModified = false
		if entry.revealAnchor != "" {
			target = entry.revealAnchor
		}
	}
	if entry.advanced != settingsAdvNone {
		state.settings.advOpen[entry.advanced] = true
		if entry.revealAnchor != "" {
			target = entry.revealAnchor
		}
	}
	if entry.expandFind {
		state.settings.findExpanded = true
	}
	switch entry.openDrawer {
	case settingsDrawerHostTags:
		state.settings.hostTagsDrawerOpen = true
	case settingsDrawerSyncScope:
		state.settings.syncScopeDrawerOpen = true
	}
	return target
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
	if state.settingsCategory != entry.category {
		state.selectSettingsCategory(entry.category)
		state.settingsScroll = previous
	}
	target := state.applySettingsEntryReveal(entry)
	view.jump = target
	view.locate = target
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
	state.selectSettingsCategory(entry.category)
	target := state.applySettingsEntryReveal(entry)
	view.jump = target
	view.locate = target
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
	case id == hitSettingsModifiedFilter:
		state.clearSettingsSearch()
		state.markSettingsModifiedDirty()
		state.settings.onlyModified = !state.settings.onlyModified
		state.settingsScroll = 0
		state.settings.pageMotion = gfx.Motion{}
		return true
	case id.Scope() == hitSettingsResultList:
		state.previewSettingsResult(item(id))
		return true
	case id.Scope() == hitSettingsCategoryList:
		// Choosing a category leaves the search.
		state.clearSettingsSearch()
		state.settings.onlyModified = false
		state.selectSettingsCategory(settingsCategory(uint32(item(id))))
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
