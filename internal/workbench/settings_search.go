package workbench

import (
	"strings"

	"motty/internal/i18n"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
)

// Searching the settings. The search box above the category list looks through
// every setting's name and explanation, and the page shows what matches, each
// with the category it lives in; choosing one opens that category scrolled to it.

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
}

// settingsUI is the state of searching, and of scrolling to a result.
type settingsUI struct {
	search text.Editor
	// searchField is the page text field over search, bound when first declared.
	searchField ui.Field
	searchBound bool

	// results are what the query found, built when the query or the language
	// last changed.
	raw      string // the box's text the results were built for
	empty    string // what to say when nothing matched
	language i18n.Language
	built    bool
	count    int
	results  [maxSettingsEntries]settingsEntry

	// jump is the anchor the next paint scrolls to; jumped says it has, so one
	// more paint follows.
	jump   string
	jumped bool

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
	row := func(category settingsCategory, label, description string) {
		add(settingsEntry{category: category, label: label, description: description, anchor: label})
	}
	rowSearch := func(category settingsCategory, label, description, search string) {
		add(settingsEntry{category: category, label: label, description: description, search: search, anchor: label})
	}
	group := func(category settingsCategory, anchor, label, description string) {
		add(settingsEntry{category: category, label: label, description: description, anchor: anchor})
	}
	row(settingsGeneral, m.SettingsLanguage, "")
	rowSearch(settingsGeneral, m.SettingsInterface, "", "terminal only minimal focus warp interface mode")
	row(settingsGeneral, m.SettingsTabDoubleClick, "")
	row(settingsGeneral, m.SettingsTabNumbers, "")
	row(settingsGeneral, m.SettingsTabNumberKeys, m.SettingsTabNumberKeysDescription)
	row(settingsGeneral, m.SettingsOutputAlerts, m.SettingsOutputAlertsDescription)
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
	}
	row(settingsGeneral, tools.DiagnosticsRow, tools.DiagnosticsDescription)
	row(settingsAppearance, m.SettingsAppearance, "")
	if state.terminalTransparent() {
		rowSearch(settingsAppearance, m.SettingsTransparency, m.SettingsTransparencyDescription, "opacity transparency translucent")
	}
	rowSearch(settingsAppearance, m.SettingsCorners, "", "round square rounded corner radius")
	rowSearch(settingsAppearance, m.SettingsIconColor, m.SettingsIconColorDescription, "logo icon taskbar dock tray")
	row(settingsAppearance, m.SettingsTextSize, "")
	if state.interfaceFontRowVisible() {
		row(settingsAppearance, m.SettingsInterfaceFont, "")
	}
	row(settingsAppearance, m.SettingsToastPosition, "")
	if !state.terminalOnly {
		row(settingsAppearance, m.SettingsToolbarPosition, m.SettingsToolbarPositionDescription)
	}
	row(settingsAppearance, m.SettingsTabOrientation, "")
	if state.tabOrientation == tabsHorizontal {
		row(settingsAppearance, m.SettingsHorizontalTabWidth, m.SettingsHorizontalTabWidthDescription)
	} else {
		row(settingsAppearance, m.SettingsTabsAutoHide, m.SettingsTabsAutoHideDescription)
		row(settingsAppearance, m.SettingsTabsGrouping, m.SettingsTabsGroupingDescription)
	}
	row(settingsTerminal, m.SettingsTerminalOption, m.SettingsTerminalOptionDescription)
	row(settingsTerminal, m.SettingsTerminalFontSize, "")
	row(settingsTerminal, m.SettingsTerminalFontFamily, "")
	row(settingsTerminal, tools.FontFallbackRow, tools.FontFallbackEmpty)
	row(settingsTerminal, m.SettingsTerminalLigatures, m.SettingsTerminalLigaturesDescription)
	row(settingsTerminal, tools.PaddingRow, "")
	row(settingsTerminal, tools.LineHeightRow, "")
	row(settingsTerminal, tools.GutterRow, "")
	row(settingsTerminal, tools.CursorRow, tools.CursorDescription)
	row(settingsTerminal, tools.CursorProgramRow, tools.CursorProgramDescription)
	row(settingsTerminal, tools.IntenseRow, tools.IntenseDescription)
	row(settingsTerminal, m.SettingsTerminalScrollback, m.SettingsTerminalScrollbackDescription)
	row(settingsTerminal, m.SettingsTerminalClipboard, m.SettingsTerminalClipboardDescription)
	row(settingsTerminal, tools.CopyOnSelectRow, "")
	row(settingsTerminal, tools.WordSeparatorsRow, tools.WordSeparatorsDescription)
	row(settingsTerminal, tools.RightClickPasteRow, tools.RightClickPasteDescription)
	row(settingsTerminal, tools.InputClickRow, tools.InputClickDescription)
	row(settingsTerminal, tools.LinkPlainClickRow, tools.LinkPlainClickDescription)
	row(settingsTerminal, tools.BellRow, tools.BellDescription)
	row(settingsTerminal, tools.TabTitleRow, tools.TabTitleDescription)
	row(settingsTerminal, tools.PasteImageRow, tools.PasteImageDescription)
	row(settingsTerminal, tools.PasteConfirmRow, tools.PasteConfirmDescription)
	row(settingsTerminal, m.PasteReview.Interval, m.PasteReview.IntervalDescription)
	row(settingsTerminal, tools.CloseConfirmRow, "")
	row(settingsTerminal, tools.CloseWindowConfirmRow, "")
	row(settingsTerminal, tools.ContainerPreferBash, tools.ContainerPreferBashHint)
	row(settingsTerminal, tools.PasswordHintRow, tools.PasswordHintDescription)
	row(settingsTerminal, tools.NotifyRow, tools.NotifyDescription)
	group(settingsTerminal, m.FindSettings.Title, m.FindSettings.Title, "")
	row(settingsTerminal, m.FindSettings.Foreground, "")
	row(settingsTerminal, m.FindSettings.Background, "")
	row(settingsTerminal, m.FindSettings.Opacity, "")
	row(settingsTerminal, m.FindSettings.Origin, "")
	group(settingsTerminal, m.Completion.Group, m.Completion.Group, "")
	row(settingsTerminal, state.messages.History.SuggestRow, state.messages.History.SuggestDescription)
	row(settingsTerminal, m.Completion.TabCycleRow, m.Completion.TabCycleDescription)
	row(settingsTerminal, m.Completion.AcceptHintRow, "")
	row(settingsTerminal, state.messages.History.SettingsRow, state.messages.History.SettingsDescription)
	row(settingsTerminal, state.messages.History.ClearRow, state.messages.History.ClearDescription)
	row(settingsTerminal, m.SettingsLocalStart, m.SettingsLocalStartDescription)
	if localShellSettingVisible() {
		row(settingsTerminal, m.SettingsLocalShell, m.SettingsLocalShellDescription)
		row(settingsTerminal, m.SettingsLocalStartupCommands, m.SettingsLocalStartupDescription)
	}
	group(settingsTerminal, tools.SchemeGroup, tools.SchemeGroup, tools.SchemeDescription)
	group(settingsTerminal, tools.HighlightGroup, tools.HighlightGroup, "")
	row(settingsTerminal, tools.HighlightEnabled, tools.HighlightEnabledDescription)
	row(settingsTerminal, tools.HighlightRules, "")
	row(settingsTerminal, m2.Row, m2.RowDescription)
	row(settingsTerminal, tools.BgRow, tools.BgRowNone)
	row(settingsTerminal, tools.BgEnabled, "")
	row(settingsTerminal, tools.BgHideApplication, tools.BgHideApplicationDescription)
	row(settingsTerminal, tools.BgVisibility, "")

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
	row(settingsConnection, m.SettingsSSHAgent, m.SettingsSSHAgentDescription)
	row(settingsConnection, m.SettingsNetworkProxy, m.SettingsNetworkProxyDescription)
	row(settingsConnection, tools.ProxyRow, tools.ProxyDescriptionNone)
	row(settingsConnection, m.SettingsDefaultSSHUsername, m.SettingsDefaultSSHUsernameDescription)
	group(settingsConnection, state.messages.ProxyProfiles.Group, state.messages.ProxyProfiles.Group, state.messages.ProxyProfiles.RowDescription)
	row(settingsConnection, state.messages.SSHSync.ToggleRow, state.messages.SSHSync.ToggleDescription)
	row(settingsConnection, state.messages.SSHSync.FileRow, "")
	row(settingsConnection, state.messages.SSHSync.NowRow, "")
	group(settingsConnection, m.HostTags.Group, m.HostTags.Group, "")

	group(settingsFiles, tools.FilesPanelGroup, tools.FilesPanelGroup, "")
	row(settingsFiles, tools.FilesPanelAutoOpen, "")
	row(settingsFiles, tools.FilesTransferAutoOpen, "")
	row(settingsFiles, tools.FilesClearCompleted, tools.FilesClearCompletedDescription)
	row(settingsFiles, tools.FilesFollow, tools.FilesFollowDescription)
	row(settingsFiles, tools.FilesTerminalFollow, tools.FilesTerminalFollowDescription)
	row(settingsFiles, tools.FilesFollowSetup, tools.FilesFollowSetupDescription)
	group(settingsFiles, tools.FilesWindowGroup, tools.FilesWindowGroup, "")
	row(settingsFiles, tools.FilesWindowOrder, tools.FilesWindowOrderDescription)
	row(settingsFiles, tools.FilesOpenMode, tools.FilesOpenModeDescription)
	row(settingsFiles, tools.FilesDirectoryTree, "")
	group(settingsFiles, tools.FilesCommonGroup, tools.FilesCommonGroup, "")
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
	row(settingsFiles, tools.FilesDownloadByHostDate, tools.FilesDownloadByHostDateDescription)
	row(settingsFiles, tools.FilesParallel, "")
	row(settingsFiles, tools.FilesKeepTimes, tools.FilesKeepTimesDescription)

	rowSearch(settingsSecurity, m.AppLock.Protection, m.AppLock.SettingsDescription, "master password lock unlock 锁屏 主密码")
	row(settingsSecurity, m.AppLock.ChangePassword, "")
	rowSearch(settingsSecurity, m.AppLock.SystemTitle, m.AppLock.SystemDescription, "Windows Hello Touch ID fingerprint biometric 系统解锁 指纹")
	row(settingsSecurity, m.SessionLogs.SettingsCaptureRow, m.SessionLogs.SettingsCaptureDescription)
	row(settingsSecurity, m.SessionLogs.SettingsStorageRow, m.SessionLogs.SettingsStorageDescription)
	row(settingsSecurity, m.SessionLogs.ClearUnfavorited, m.SessionLogs.ClearUnfavoritedPrompt)
	row(settingsSecurity, m.SessionLogs.ClearAll, m.SessionLogs.ClearAllPrompt)
	row(settingsSecurity, m.SettingsVault, m.SettingsVaultEmpty)

	row(settingsBackup, tools.BackupExportRow, tools.BackupExportDescription)
	row(settingsBackup, tools.SyncRow, tools.SyncRowNone)
	row(settingsBackup, tools.SyncAuto, tools.SyncAutoDescription)
	row(settingsBackup, tools.SyncRunRow, tools.SyncRunNever)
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

	row(settingsAssistant, ai.ProvidersTitle, ai.Description)
	row(settingsAssistant, ai.ModelsTitle, "")
	group(settingsAssistant, ai.BehaviourTitle, ai.AutoRun, ai.AutoRunDesc)
	group(settingsAssistant, ai.BehaviourTitle, ai.MaxSteps, ai.MaxStepsDesc)
	group(settingsAssistant, ai.BehaviourTitle, ai.TargetLimit, ai.TargetLimitDesc)
	group(settingsAssistant, ai.BehaviourTitle, ai.ContextLines, ai.ContextLinesDesc)
	group(settingsAssistant, ai.BehaviourTitle, ai.SendKey, "")
	group(settingsAssistant, ai.BehaviourTitle, ai.Redact, ai.RedactDesc)
	group(settingsAssistant, ai.BehaviourTitle, ai.History, ai.HistoryDesc)
	group(settingsAssistant, ai.BehaviourTitle, ai.ClearHistory, ai.ClearHistoryDesc)

	row(settingsMCP, ai.MCPEnable, ai.MCPEnableDesc)
	group(settingsMCP, ai.MCPHTTPTitle, ai.MCPHTTPTitle, ai.MCPHTTPDescription)
	row(settingsMCP, ai.MCPMode, ai.MCPModeDesc)
	row(settingsMCP, ai.MCPEndpoint, "")
	row(settingsMCP, ai.MCPToken, ai.MCPTokenDesc)
	row(settingsMCP, ai.AgentMode, ai.AgentModeDesc)
	group(settingsMCP, ai.AgentsTitle, ai.AgentsTitle, ai.AgentsDescription)
	row(settingsMCP, ai.AgentHosts, ai.AgentHostsNoneDesc)
	row(settingsMCP, ai.AgentConfig, "")
	row(settingsMCP, ai.AgentActivity, ai.AgentActivityNone)

	row(settingsShortcuts, m.ShortcutsTerminalPriority, m.ShortcutsTerminalPriorityDescription)
	for action := shortcutAction(1); action < shortcutActionCount; action++ {
		row(settingsShortcuts, state.shortcutActionLabel(action), state.shortcuts.labels[action])
	}
	for _, help := range state.completionKeys() {
		row(settingsShortcuts, help.label, help.keys+" "+help.description)
	}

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

// openSettingsResult leaves the search and opens the category of a result,
// scrolled to it.
func (state *State) openSettingsResult(index int) {
	view := &state.settings
	if index < 0 || index >= view.count {
		return
	}
	entry := view.results[index]
	view.search = text.Editor{}
	view.built, view.count, view.raw = false, 0, ""
	state.selectSettingsCategory(entry.category)
	state.settingsScroll = 0
	view.pageMotion = gfx.Motion{}
	view.jump = entry.anchor
}

// clickSettingsCategory handles the presses that belong to the category list and
// the search box. It reports whether the id was one of them.
func (state *State) clickSettingsCategory(id gfx.ID) bool {
	switch {
	case id == hitSettingsSearch:
		return true // pressing the box only focuses it
	case id.Scope() == hitSettingsResultList:
		state.openSettingsResult(item(id))
		return true
	case id.Scope() == hitSettingsCategoryList:
		// Choosing a category leaves the search.
		state.settings.search = text.Editor{}
		state.settings.jump = ""
		state.selectSettingsCategory(settingsCategory(uint32(item(id))))
		state.settingsScroll = 0
		state.settings.pageMotion = gfx.Motion{}
		return true
	}
	return false
}

// settingsSearchKey handles the keys of the search box: Escape empties it, and Enter
// opens the first result. It reports whether it took the key.
func (state *State) settingsSearchKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if state.modal != modalNone || state.activeSection != sectionSettings || event.Target != hitSettingsSearch || event.Repeat {
		return gfx.EventResult{}, false
	}
	handled := gfx.EventResult{Handled: true, Repaint: true}
	switch event.Key {
	case gfx.KeyEscape:
		if state.settings.search.RuneCount() > 0 {
			state.settings.search = text.Editor{}
			return handled, true
		}
	case gfx.KeyEnter:
		if state.settingsSearching() && state.settings.count > 0 {
			state.openSettingsResult(0)
			return handled, true
		}
	}
	return gfx.EventResult{}, false
}

// paintSettingsResults lists what the query found, each row with the name of its
// category on a button that opens it.
func (state *State) paintSettingsResults(page *settingsPage) {
	view := &state.settings
	if view.count == 0 {
		ui.Text(page.c, view.empty).FontSize(metrics.FontSizeM).Color(state.pal.muted).LineHeight(22).MarginSides(6, 4, 0, 4)
		return
	}
	page.controlWidth = 150 // room for the explanation; the button only names a category
	page.groups(func() {
		page.group("", func() {
			for index := 0; index < view.count; index++ {
				entry := view.results[index]
				page.actionRow(entry.label, entry.description, false, components.ButtonAction{
					ID: hitSettingsResultList.At(index), Label: state.settingsCategoryName(entry.category), Variant: components.ButtonGhost,
				})
			}
		})
	})
}
