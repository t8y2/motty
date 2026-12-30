// Package i18n holds the workbench string catalog. Language selection is
// plain data: the state carries one Messages value and every paint reads
// from it, so switching languages is one assignment plus a repaint.
//
// The catalogs live one per language: english.go, chinese.go, russian.go and
// the generated traditional.go (see tools/zhtw/gen.py). The message structs stay
// with the area they describe (terminal_tools.go, ai_panel.go, and so on);
// adding a string touches its struct and every catalog.
package i18n

import (
	"runtime"
	"strings"
)

type HostGroupMessages struct {
	ExpandAll, CollapseAll                        string
	Actions, Rename, NewChild, Name, Save, Create string
	InvalidName, Conflict, Missing                string
	Move, Delete, Parent, TopLevel, Cycle         string
	Pin, Unpin, MoveUp, MoveDown                  string
	OpenAll                                       string
	KeepParentFmt, KeepUngrouped                  string
}

// QuickConnectHintMessages holds copy for the host search bar's quick-connect
// syntax popover and empty-state direct-connect prompt.
type QuickConnectHintMessages struct {
	Trigger        string
	Title          string
	Subtitle       string
	EmptyTitle     string
	EmptySubFmt    string
	EmptyActionFmt string
	DescSSH        string
	DescSSHPort    string
	DescSFTP       string
	DescTelnet     string
	DescRDP        string
	DescVNC        string
}

// Language selects one catalog entry.
type Language uint8

const (
	English Language = iota
	Chinese
	TraditionalChinese
	Russian
)

// String returns the BCP-ish tag for persistence or debugging.
func (language Language) String() string {
	switch language {
	case Chinese:
		return "zh-CN"
	case TraditionalChinese:
		return "zh-TW"
	case Russian:
		return "ru"
	default:
		return "en"
	}
}

// ChineseVariant picks the catalog a Chinese language tag reads: "zh-TW",
// "zh-Hant-HK" and a locale like "zh_TW.UTF-8" are Traditional, and a tag that
// names neither a script nor a Traditional region is Simplified. A script wins
// over a region, so "zh-Hans-TW" stays Simplified.
func ChineseVariant(tag string) Language {
	tag, _, _ = strings.Cut(strings.ToLower(tag), ".")
	for _, part := range strings.FieldsFunc(tag, func(r rune) bool { return r == '-' || r == '_' }) {
		switch part {
		case "hans":
			return Chinese
		case "hant":
			return TraditionalChinese
		}
	}
	for _, part := range strings.FieldsFunc(tag, func(r rune) bool { return r == '-' || r == '_' }) {
		switch part {
		case "tw", "hk", "mo":
			return TraditionalChinese
		}
	}
	return Chinese
}

// Messages is the complete set of user-visible workbench strings. Adding a
// language means adding one field initialization, not touching call sites.
type Messages struct {
	ACL               ACLMessages
	ConnectionTimings ConnectionTimingsMessages
	Themes            ThemeMessages
	AppLock           AppLockMessages
	RemoteLogs        RemoteLogMessages
	Mux               MuxMessages
	HostsPanel        HostsPanelMessages
	ActionFeedback    ActionFeedbackMessages
	Monitor           MonitorMessages
	Dashboard         DashboardMessages
	FileWindow        FileWindowMessages
	SFTPWindow        SFTPWindowMessages
	ModuleWindows     ModuleWindowsMessages
	Transfers         TransferCenterMessages
	// LocalProxy holds the compact SSH reverse-proxy panel.
	LocalProxy LocalProxyMessages
	// CodeEditor holds the code editor of the file window: find, replace and the
	// status line.
	CodeEditor CodeEditorMessages
	// AIPanel and AISettings hold the assistant's texts; see ai_panel.go and
	// ai_settings.go.
	AIPanel    AIPanelMessages
	AISettings AISettingsMessages
	// Tools holds the terminal tools' texts; see terminal_tools.go.
	Tools    ToolsMessages
	Toolbars ToolbarMessages
	// TerminalInput holds the terminal command and character-handling notices.
	TerminalInput TerminalInputMessages
	// ProgramStatus holds the OSC 7501 program status labels.
	ProgramStatus ProgramStatusMessages
	// PasteReview holds the multi-line paste confirmation's texts; see
	// paste_review.go.
	PasteReview PasteReviewMessages
	// SettingsDemos holds the settings rows' demos; see settings_demos.go.
	SettingsDemos SettingsDemoMessages
	// Autofill holds the autofill rules' texts; see autofill.go.
	Autofill       AutofillMessages
	Triggers       TriggerMessages
	RuleManagement RuleManagementMessages
	// Credentials holds the saved passwords' texts; see credentials.go.
	Credentials CredentialMessages
	// ProxyProfiles holds the saved outbound proxy profiles' texts; see
	// proxy_profiles.go.
	ProxyProfiles ProxyProfileMessages
	// HostTags holds the host tag manager's texts; see host_tags.go.
	HostTags HostTagMessages
	// HostTypes holds the host dialog's connection-type sidebar texts; see host_types.go.
	HostTypes HostTypeMessages
	// History holds the command history's texts; see history.go.
	History HistoryMessages
	// SessionLogs holds the local session-log page's texts; see session_logs.go.
	SessionLogs SessionLogsMessages
	// Completion holds the command completion's texts; see completion.go.
	Completion CompletionMessages
	// SSHSync holds the texts of the sync with the OpenSSH config; see ssh_sync.go.
	SSHSync SSHSyncMessages
	// Desktop holds the remote-desktop tabs' texts; see desktop.go.
	Desktop    DesktopMessages
	WSL        WSLMessages
	LocalShell LocalShellMessages
	// About holds the About page's texts; see about.go.
	About AboutMessages

	// Window and sections.

	// Navigation.
	NavHosts                  string
	NavWorkspaces             string
	NavKeychain               string
	NavProxies                string
	NavSnippets               string
	NavPortForwarding         string
	NavKnownHosts             string
	NavSettings               string
	NavDebug                  string
	NavSearch                 string
	SearchPlaceholder         string
	SearchPlaceholderCompact  string
	SearchClear               string
	ConnectWithProtocolFmt    string
	QuickConnectHint          QuickConnectHintMessages
	CommandPaletteTitle       string
	CommandPalettePlaceholder string
	CommandPaletteEmpty       string
	CommandSwitchSessionFmt   string
	NewWindow                 string

	// Saved multi-host workspace templates.
	WorkspaceLibraryTitle                 string
	WorkspaceLibraryDescription           string
	WorkspaceLibraryEmpty                 string
	WorkspaceLibraryEmptySub              string
	WorkspaceEnter                        string
	WorkspaceOpenHint                     string
	WorkspaceTemplateActions              string
	WorkspaceTemplateEdit                 string
	WorkspaceTemplateDelete               string
	WorkspaceSingleHost                   string
	WorkspaceSingleColumn                 string
	WorkspaceColumnsFmt                   string
	WorkspaceLayoutMainRight              string
	WorkspaceLayoutMainBottom             string
	WorkspaceLayoutTabs                   string
	WorkspaceTemplateHostCountFmt         string
	WorkspaceTemplateMissingFmt           string
	WorkspaceTemplateMissingListFmt       string
	WorkspaceTemplateNoHosts              string
	WorkspaceTemplateApplyFailed          string
	WorkspaceNew                          string
	WorkspaceDraftTemporary               string
	WorkspaceDraftFixed                   string
	WorkspaceDraftTitleTemporary          string
	WorkspaceDraftTitleFixed              string
	WorkspaceDraftTitleEdit               string
	WorkspaceDraftDescription             string
	WorkspaceCommandField                 string
	WorkspaceCommandOrderHint             string
	WorkspaceCommandSave                  string
	WorkspaceCommandPending               string
	WorkspaceCommandRun                   string
	WorkspaceCommandCancel                string
	WorkspaceCommandInvalid               string
	WorkspaceDraftEditDescription         string
	WorkspaceDraftName                    string
	WorkspaceDraftNamePlaceholder         string
	WorkspaceDraftLocalGroup              string
	WorkspaceDraftHosts                   string
	WorkspaceDraftHostSearch              string
	WorkspaceDraftSelectedFmt             string
	WorkspaceDraftLimit                   string
	WorkspaceDraftColumns                 string
	WorkspaceDraftHostsRequired           string
	WorkspaceDraftEmptyPane               string
	WorkspaceDraftMissingSession          string
	WorkspaceDraftMissingHost             string
	WorkspaceDraftDuplicateHost           string
	WorkspaceLocalTerminalHint            string
	WorkspaceDraftNameRequired            string
	WorkspaceDraftLaunch                  string
	WorkspaceDraftSave                    string
	WorkspaceDraftSaveChanges             string
	WorkspaceDraftNoHosts                 string
	WorkspaceDraftSavedFmt                string
	WorkspaceDraftTemporaryName           string
	WorkspaceSaveMenu                     string
	WorkspaceSaveTitle                    string
	WorkspaceSaveDescriptionFmt           string
	WorkspaceSaveFailed                   string
	WorkspaceTemplateEditedFmt            string
	WorkspaceTemplateEditMissing          string
	WorkspaceTemplateDeleteTitle          string
	WorkspaceTemplateDeleteDescriptionFmt string
	WorkspaceTemplateDeleteConfirm        string
	WorkspaceTemplateDeleteFailed         string
	WorkspaceTemplateDeletedFmt           string
	WorkspaceTemplateDeleteMissing        string
	WorkspaceLayoutHint                   string
	WorkspaceTemplateLayoutHint           string
	WorkspaceLayoutStale                  string
	WorkspaceCardReorderHint              string
	WorkspaceBroadcastWaitingFmt          string
	WorkspacePaneTools                    string
	WorkspaceHeaderBroadcast              string
	WorkspaceHeaderBroadcastingFmt        string
	WorkspaceDraftPreview                 string
	WorkspaceDraftPreviewEmpty            string
	WorkspaceDraftTemporaryHint           string
	WorkspaceDraftFixedHint               string
	WorkspaceDraftDuplicateFmt            string
	WorkspaceDraftPaneFmt                 string
	WorkspaceDraftRemoveFmt               string
	WorkspaceHeaderBack                   string
	WorkspaceHeaderConnectionFmt          string
	WorkspaceHeaderPendingFmt             string
	WorkspaceHeaderNeedsTwo               string
	WorkspaceHeaderEmptyFmt               string
	WorkspaceHeaderLayout                 string

	// Debug workspace: an editor surface for trying the framework's code editor.
	DebugTitle       string
	DebugDescription string

	// What the user is told when the saved state could not be loaded as it was.
	// The Fmt strings take the file names or versions named in persist.go.
	StateTooNewTitle                     string
	StateTooNewBodyFmt                   string
	StateUnreadableTitle                 string
	StateUnreadableBodyFmt               string
	StateBusyTitle                       string
	StateBusyBodyFmt                     string
	StateBusyRetry                       string
	StateNoticeOK                        string
	DevelopmentWorkspaceRestoreTitle     string
	DevelopmentWorkspaceRestoreFailedFmt string
	DevelopmentImportTitle               string
	DevelopmentImportBodyFmt             string
	DevelopmentImportAction              string
	DevelopmentImportEmpty               string
	DevelopmentImportKeep                string
	DevelopmentImportPasswords           string
	DevelopmentImportResume              string
	DevelopmentImportFailedFmt           string
	DevelopmentImportNotEmpty            string

	// The status-area icon and the panel beside it. TrayTooltipEmpty and
	// TrayTooltipFmt take the version; the format then takes the number of open
	// sessions.
	TrayTitle         string
	TrayEmpty         string
	TrayQuit          string
	TrayLocalTerminal string
	TrayShowWindow    string
	TrayCheckUpdates  string
	TrayTooltipFmt    string
	TrayTooltipEmpty  string
	// TrayHintTitle and TrayHintBody are the notification shown the first time
	// closing a window leaves the application running in the status area, which
	// is otherwise indistinguishable from quitting.
	TrayHintTitle string
	TrayHintBody  string

	// Optional app navigation and its window-bar button.
	HideAppNavigation, HideAppNavigationDescription, ShowAppNavigation string

	// Settings workspace.
	SettingsTitle                             string
	SettingsDescription                       string
	SettingsLanguage                          string
	SettingsLanguageEnglish                   string
	SettingsLanguageChinese                   string
	SettingsLanguageTraditionalChinese        string
	SettingsLanguageRussian                   string
	SettingsAppearance                        string
	SettingsAppearanceSystem                  string
	SettingsAppearanceDark                    string
	SettingsAppearanceLight                   string
	SettingsAppearanceFollowTerminal          string
	SettingsAnimations                        string
	SettingsAnimationsOff                     string
	SettingsTerminalScrollbarSize             string
	SettingsTerminalScrollbarThin             string
	SettingsTerminalScrollbarMedium           string
	SettingsTerminalScrollbarWide             string
	SettingsTransparency                      string
	SettingsTransparencyDescription           string
	SettingsTerminalBlur                      string
	SettingsTerminalBlurDescription           string
	SettingsD3D11Memory                       string
	SettingsD3D11MemoryDescription            string
	SettingsCorners                           string
	SettingsWindowButtons                     string
	SettingsWindowButtonsDesktop              string
	SettingsWindowButtonsTrafficLights        string
	SettingsCornersRounded                    string
	SettingsCornersSquare                     string
	SettingsIconColor                         string
	SettingsIconColorDescription              string
	SettingsIconMint                          string
	SettingsIconBlue                          string
	SettingsIconRed                           string
	SettingsIconViolet                        string
	SettingsIconOrange                        string
	SettingsIconGraphite                      string
	SettingsLogoSize                          string
	SettingsLogoSizeDescription               string
	SettingsLogoSizeSmall                     string
	SettingsLogoSizeStandard                  string
	SettingsLogoSizeLarge                     string
	SettingsTextSize                          string
	SettingsInterfaceFont                     string
	SettingsInterfaceFontDefault              string
	SettingsInterfaceFontUnsupportedFmt       string
	SettingsOutputAlerts                      string
	SettingsFileRenameOnClick                 string
	SettingsFileRenameOnClickDescription      string
	SettingsRDPConfirmFiles                   string
	SettingsRDPConfirmFilesDescription        string
	SettingsSearchMode                        string
	SettingsSearchModeDescription             string
	SettingsSearchModeFuzzy                   string
	SettingsSearchModeExact                   string
	SettingsOutputAlertsDescription           string
	SettingsTabOrientation                    string
	SettingsHorizontalTabWidth                string
	SettingsHorizontalTabWidthDescription     string
	SettingsHorizontalTabWidthMode            string
	SettingsHorizontalTabWidthModeDescription string
	SettingsTabsWidthAdaptive                 string
	SettingsTabsWidthUniform                  string
	SettingsTabDoubleClick                    string
	SettingsTabDoubleClickNone                string
	SettingsTabHover                          string
	SettingsTabHoverOff                       string
	SettingsTabsHorizontal                    string
	SettingsTabsVertical                      string
	SettingsTabNumbers                        string
	SettingsTabIcons                          string
	SettingsTabIPSuffix                       string
	SettingsNumberDuplicateTabs               string
	SettingsNumberDuplicateTabsDescription    string
	SettingsTabNumberKeys                     string
	SettingsTabNumberKeysDescription          string
	SettingsTabsAutoHide                      string
	SettingsTabsAutoHideDescription           string
	SettingsTabsGrouping                      string
	SettingsTabsGroupingDescription           string
	SettingsSidebar                           string
	SettingsInterface                         string
	SettingsInterfaceConfirmTitle             string
	SettingsInterfaceConfirmBody              string
	SettingsInterfaceConfirm                  string
	SettingsRestoreDefaults                   string
	// Section titles of the General and Appearance pages (Tabs is shared).
	SettingsSecLanguage  string
	SettingsSecStartExit string
	SettingsSecNotify    string
	SettingsSecWorkspace string
	SettingsSecTheme     string
	SettingsSecShape     string
	SettingsSecText      string
	SettingsSecWindow    string
	SettingsSecToolbars  string
	// Section titles of the Connection and Files pages.
	SettingsSecHostDefaults string
	SettingsSecReliability  string
	SettingsSecLifecycle    string
	SettingsSecProxy        string
	SettingsSecSSH          string
	SettingsSecX11          string
	SettingsSecSFTPPanel    string
	SettingsSecDualPane     string
	SettingsSecFileList     string
	SettingsSecEditor       string
	SettingsSecTransfer     string
	SettingsSecDownload     string
	// The page row of a list of the user's records, and its dialog.
	SettingsManage         string
	SettingsManageDone     string
	SettingsManageNone     string
	SettingsManageCountFmt string
	// The sub-pages of the settings categories that have them.
	SettingsTabTerminalDisplay     string
	SettingsTabTerminalInput       string
	SettingsTabTerminalBehavior    string
	SettingsTabTerminalAssist      string
	SettingsTabAIProviders         string
	SettingsTabAIBehavior          string
	SettingsTabAISafety            string
	SettingsTabBackupSync          string
	SettingsTabBackupScope         string
	SettingsTabBackupFile          string
	SettingsRestoreDefaultsTabBody string
	// Shorter names of the sub-pages, for a strip too narrow for the full ones.
	SettingsTabTerminalInputShort  string
	SettingsTabTerminalAssistShort string
	SettingsTabAIProvidersShort    string
	SettingsTabAISafetyShort       string
	// Section titles of the sub-pages.
	SettingsSecFont                          string
	SettingsSecCursor                        string
	SettingsSecLayout                        string
	SettingsSecKeyboard                      string
	SettingsSecMouse                         string
	SettingsSecClipboard                     string
	SettingsSecTabs                          string
	SettingsSecAlerts                        string
	SettingsSecConfirm                       string
	SettingsSecLocal                         string
	SettingsSecOutputLog                     string
	SettingsSecChat                          string
	SettingsSecHistory                       string
	SettingsSecRun                           string
	SettingsSecPrivacy                       string
	SettingsSecSyncStatus                    string
	SettingsRestoreDefaultsTitle             string
	SettingsRestoreDefaultsBody              string
	SettingsInterfaceFull                    string
	SettingsInterfaceTerminalOnly            string
	SettingsInterfaceTerminalOnlyOn          string
	SettingsInterfaceTerminalOnlyOff         string
	SettingsSidebarHint                      string
	SettingsSheetBack                        string
	SettingsSidebarShownFmt                  string
	SettingsSidebarShowAll                   string
	VerticalTabGroupCountFmt                 string
	VerticalTabsPin                          string
	VerticalTabsAutoHide                     string
	VerticalTabsScrollbar                    string
	VerticalTabsResize                       string
	TabStripScrollbar                        string
	TabStripScrollLeft                       string
	TabStripScrollRight                      string
	TabStripList                             string
	SettingsNetworkProxy                     string
	SettingsNetworkProxyDescription          string
	SettingsNetworkProxySystem               string
	SettingsNetworkProxyDirect               string
	SettingsSSHBrowser                       string
	SettingsSSHBrowserDescription            string
	SettingsShellIntegration                 string
	SettingsShellIntegrationDescription      string
	SettingsNoShellIntegration               string
	SettingsToolbarPosition                  string
	SettingsToolbarPositionDescription       string
	SettingsToolbarPositionLeft              string
	SettingsToolbarPositionRight             string
	SettingsToastPosition                    string
	SettingsToastTopCenter                   string
	SettingsToastTopLeft                     string
	SettingsToastTopRight                    string
	SettingsToastBottomCenter                string
	SettingsToastBottomLeft                  string
	SettingsToastBottomRight                 string
	SettingsToolbarSize                      string
	SettingsToolbarSizeSmall                 string
	SettingsToolbarSizeMedium                string
	SettingsToolbarSizeLarge                 string
	SettingsTerminalCtrlCMode                string
	SettingsTerminalCtrlCDescription         string
	SettingsTerminalCtrlCClassic             string
	SettingsTerminalCtrlCLocal               string
	SettingsTerminalCtrlCAll                 string
	SettingsTerminalOption                   string
	SettingsTerminalOptionDescription        string
	SettingsTerminalOptionText               string
	SettingsTerminalOptionMeta               string
	SettingsLocalShell                       string
	SettingsLocalShellDescription            string
	SettingsLocalShellEmpty                  string
	SettingsLocalStartupCommands             string
	SettingsLocalStartupDescription          string
	SettingsLocalStartupCommand              string
	SettingsLocalStartupArgs                 string
	SettingsLocalStartupArgsInvalid          string
	SettingsLocalStartupEdit                 string
	SettingsLocalStartupSave                 string
	SettingsLocalStartupInvalid              string
	SettingsLocalCustomShell                 string
	SettingsLocalCustomShellAdd              string
	SettingsLocalShellName                   string
	SettingsLocalShellNameInvalid            string
	SettingsLocalShellProgram                string
	SettingsLocalShellProgramInvalid         string
	SettingsLocalShellEnv                    string
	SettingsLocalShellEnvPlaceholder         string
	SettingsLocalShellEnvInvalid             string
	SettingsLocalShellDelete                 string
	SettingsLocalCustomShellDeleteTitle      string
	SettingsLocalCustomShellDeleteBodyFmt    string
	LocalShellDefault                        string
	ShellEyeHide                             string
	ShellEyeShow                             string
	LocalShellChoose                         string
	LocalShellElevated                       string
	LocalTerminalElevated                    string
	Administrator                            string
	StatusElevatedFailedFmt                  string
	SettingsTerminalFontSize                 string
	SettingsTerminalFontFamily               string
	SettingsTerminalLigatures                string
	SettingsTerminalLigaturesDescription     string
	SettingsTerminalWheelZoom                string
	SettingsTerminalWheelZoomDescription     string
	SettingsTerminalCommandBlocks            string
	SettingsTerminalCommandBlocksDescription string
	SettingsSixelCompatMode                  string
	SettingsSixelCompatModeDescription       string
	HostSixel                                string
	HostSixelDefault                         string
	HostSixelOn                              string
	HostSixelOff                             string
	TerminalFoldedOneRow                     string
	TerminalFoldedRowsFmt                    string
	SettingsTerminalCollapseAll              string
	SettingsTerminalExpandAll                string
	SettingsTerminalFontSystem               string
	SettingsTerminalFontClassic              string
	SettingsTerminalScrollback               string
	SettingsTerminalScrollbackDescription    string
	ScrollbackUnlimited                      string
	ScrollbackUnlimitedDescription           string
	SettingsWorkspaceMaxPanes                string
	SettingsWorkspaceMaxPanesDescription     string
	SettingsConnectionTimeout                string
	SettingsDefaultSSHPort                   string
	SettingsDefaultSSHPortDescription        string
	SettingsDefaultSSHUsername               string
	SettingsDefaultSSHUsernameDescription    string
	SettingsPromptSSHUsername                string
	SettingsPromptSSHUsernameDescription     string
	SettingsSSHSavePasswordByDefault         string
	SettingsSSHAcceptNewHostKeys             string
	SettingsSSHAcceptNewHostKeysDescription  string
	SettingsSSHNewHostDefaults               string
	SettingsSSHNewHostDefaultsDescription    string
	SettingsConnectionTimeoutDescription     string
	SettingsConnectionKeepAlive              string
	SettingsConnectionKeepAliveOff           string
	SettingsConnectionReconnect              string
	SettingsConnectionReconnectDescription   string
	SettingsConnectionReconnectOff           string
	SettingsConnectionReconnectThree         string
	SettingsConnectionReconnectForever       string
	SettingsSSHDebugLog                      string
	SettingsSSHDebugLogDescription           string
	SettingsMonitorAutoOpen                  string
	X11Server                                string
	X11ServerDescription                     string
	X11ServerAuto                            string
	X11ServerBuiltin                         string
	X11ServerExternal                        string
	X11RemoteAccess                          string
	X11RemoteDescription                     string
	X11RemoteModeOff                         string
	X11RemoteModeLocal                       string
	X11RemoteModeLAN                         string
	X11RemoteLocalDescription                string
	X11RemoteLANDescription                  string
	X11RemoteDisplay                         string
	X11RemoteDisplayDescriptionFmt           string
	X11RemoteWarningFmt                      string
	X11RemoteCookieHintFmt                   string
	X11RemoteBindErrorFmt                    string
	X11RemoteCookieErrorFmt                  string
	X11RemoteAllowedDevices                  string
	X11RemoteForgetDevices                   string
	ErrX11DisplayInvalid                     string
	X11AccessTitle                           string
	X11AccessDescriptionFmt                  string
	X11AccessRemember                        string
	X11AccessAllow                           string
	X11AccessDeny                            string
	SettingsCloseOnEnd                       string
	SettingsCloseOnEndKeep                   string
	SettingsCloseOnEndClean                  string
	SettingsCloseOnEndAlways                 string
	SettingsShare                            string
	SettingsShareDescription                 string
	ConnShareDisabled                        string
	ConnShareUnavailable                     string
	ConnDuplicateRefused                     string
	ConnDuplicateFailed                      string
	ConnDuplicateUnsupported                 string
	ConnDuplicateBootUnsupported             string
	ConnDuplicateCommandUnsupported          string
	ConnTabSeparate                          string
	ConnShareRefusedFmt                      string
	PasswordSave                             string
	KeyPassphraseSave                        string
	PasswordSavedRefused                     string
	ShowSecret                               string
	HideSecret                               string
	SettingsGroupSecurity                    string
	SettingsVault                            string
	SettingsVaultContents                    string
	VaultSSHAgentShellCopied                 string
	SettingsVaultDescriptionFmt              string
	SettingsVaultDescriptionLockedFmt        string
	SettingsVaultEmpty                       string
	SettingsVaultForgetAll                   string
	SettingsVaultConvert                     string
	VaultConvertDescription                  string
	VaultNeedsConversion                     string
	VaultUnlockTitle                         string
	VaultUnlockLabel                         string
	VaultUnlockButton                        string
	VaultWrongPassword                       string
	VaultForgetTitle                         string
	VaultForgetDescription                   string
	VaultForgetConfirm                       string
	VaultSavedFmt                            string
	VaultSaveFailedFmt                       string
	VaultKeyLost                             string
	VaultTooLarge                            string
	VaultUnavailable                         string
	VaultCorruptFmt                          string
	VaultCleared                             string
	SettingsRestore                          string
	SettingsStartupRow                       string
	SettingsStartupEnable                    string
	SettingsStartupEnableDescription         string
	SettingsStartupDisabled                  string
	SettingsStartupDescription               string
	SettingsStartupReuse                     string
	SettingsStartupReuseDescription          string
	SettingsStartupNone                      string
	SettingsStartupJoiner                    string
	SettingsStartupHostsCount                string
	SettingsSSHAgent                         string
	SettingsSSHAgentDescription              string
	SettingsSSHAgentUsingFmt                 string
	SettingsSSHAgentMissing                  string
	SettingsSSHAgentSystem                   string
	SettingsSSHAgentCustom                   string
	SettingsSSHAgentCustomTitle              string
	SettingsSSHAgentCustomDescription        string
	SettingsSSHAgentPathLabel                string
	SettingsSSHAgentPathPlaceholder          string
	SettingsSSHAgentPathRequired             string
	VaultSSHAgentToggle                      string
	VaultSSHAgentDescription                 string
	VaultSSHAgentActiveFmt                   string
	VaultSSHAgentStartFailedFmt              string
	VaultSSHAgentShellTestReady              string
	VaultSSHAgentShellTestRunning            string
	VaultSSHAgentShellTestEmpty              string
	VaultSSHAgentShellTestButton             string
	VaultSSHAgentShellCopyButton             string
	VaultSSHAgentShellSelect                 string
	VaultSSHAgentConfirmTitle                string
	VaultSSHAgentConfirmFmt                  string
	VaultSSHAgentAllow                       string
	SettingsRestoreDescription               string
	SettingsRestoreOff                       string
	SettingsRestoreActive                    string
	SettingsRestoreAll                       string
	SettingsLocalStart                       string
	SettingsLocalStartDescription            string
	SettingsLocalStartRemember               string
	SettingsLocalStartHome                   string
	SessionRestoreNeedsYou                   string
	SSHUsernameNeededTitle                   string
	SSHUsernameNeededBody                    string
	SSHUsernamePromptDescription             string
	SSHUsernameOnceDescription               string
	SSHUsernamePromptTitleFmt                string
	ErrSSHUsernameRequired                   string
	TipSFTPClose                             string
	TipFiles                                 string
	TipFilesLocal                            string
	TipFilesDevice                           string
	SFTPInsertPath                           string
	MenuCut                                  string
	MenuCopy                                 string
	MenuFile                                 string
	MenuEdit                                 string
	MenuView                                 string
	CopyHostAddress                          string
	CopyAddressAndPort                       string
	CopyWebAddress                           string
	CopyConnectionName                       string
	CopyCommandBlock                         string
	CopySessionID                            string
	CopySSHConnectionInfo                    string
	CopyConnectionInfoWithPassword           string
	CopyPassword                             string
	CopyInfoFieldName                        string
	CopyInfoFieldProtocol                    string
	CopyCredentialInfoConfirmTitle           string
	CopyPasswordConfirmDescriptionFmt        string
	CopyCredentialConfirmDescriptionFmt      string
	CopyCredentialConfirmAction              string
	CopyCredentialCopiedAutoClearFmt         string
	CopyCredentialCleared                    string
	CopyCredentialMissing                    string
	MenuPaste                                string
	MenuPasteSelection                       string
	MenuSelectAll                            string
	MenuClearScreen                          string
	MenuClearScrollback                      string
	MenuResourceMonitor                      string
	LocalTerminal                            string
	LocalTerminalTitle                       string
	ReopenLocalTab                           string

	TipStatsStart                        string
	TipStatsStop                         string
	TipStatsRetry                        string
	TipRecordStart                       string
	TipRecordStop                        string
	SettingsTerminalClipboard            string
	SettingsTerminalClipboardDescription string
	SettingsTerminalClipboardBlock       string
	SettingsTerminalClipboardAsk         string
	SettingsTerminalClipboardAllow       string
	SettingsShortcuts                    string
	ShortcutsReset                       string
	ShortcutsTerminalPriority            string
	ShortcutsTerminalPriorityDescription string
	ShortcutsCtrlWCloseTab               string
	ShortcutsCtrlWCloseTabDescription    string
	ShortcutsDesktopCommandCtrl          string
	ShortcutsDesktopCommandCtrlDesc      string
	ShortcutsDesktopGroup                string
	ShortcutsDesktopCommandCtrlCopy      string
	ShortcutsDesktopCommandCtrlCut       string
	ShortcutsDesktopCommandCtrlPaste     string
	ShortcutsDesktopCommandCtrlSelectAll string
	ShortcutsDesktopCommandCtrlUndo      string
	ShortcutsDesktopCommandCtrlFind      string
	ShortcutsDesktopCommandCtrlRedo      string
	ShortcutsDesktopCommandCtrlSave      string
	ShortcutsDesktopCommandCtrlOpen      string
	ShortcutsDesktopCommandCtrlNew       string
	ShortcutsClearAll                    string
	ShortcutsDelete                      string
	ShortcutsCaptureTitle                string
	ShortcutsCaptureDescription          string
	ShortcutsConflictFmt                 string
	ShortcutsInvalid                     string
	ShortcutsAcceptInvalid               string
	ShortcutsTabNumberInvalid            string
	ShortcutsGlobalGroup                 string
	ShortcutsGroupCommon                 string
	ShortcutsGroupEdit                   string
	ShortcutsGroupTabs                   string
	ShortcutsGroupPanes                  string
	ShortcutsGroupTerminal               string
	ShortcutsGroupFiles                  string
	ShortcutsFilter                      string
	ShortcutsFilterNone                  string
	ShortcutGlobalToggle                 string
	ShortcutGlobalToggleDescription      string
	ShortcutsGlobalCaptureDescription    string
	ShortcutsGlobalRemappedFmt           string
	ShortcutsGlobalUnverified            string
	ShortcutsGlobalInvalid               string
	ShortcutsGlobalUnsupported           string
	ShortcutsGlobalRegisterFailedFmt     string
	ShortcutCommandPalette               string
	ShortcutFind                         string
	ShortcutFilesPath                    string
	ShortcutCopy                         string
	ShortcutCut                          string
	ShortcutPaste                        string
	ShortcutNewTab                       string
	ShortcutDuplicateTerminal            string
	ShortcutTerminalFolder               string
	ShortcutLocalTerminal                string
	ShortcutCloseTab                     string
	ShortcutNextTab                      string
	ShortcutPreviousTab                  string
	ShortcutTabNumber                    string
	ShortcutClearScreen                  string
	ShortcutSelectAll                    string
	RecordingStart                       string
	RecordingStop                        string
	RecordingExport                      string
	RecordingStarted                     string
	RecordingStopped                     string
	RecordingExportedFmt                 string
	RecordingExportFailedFmt             string
	MenuOutputLogFile                    string
	MenuOutputLogStop                    string
	OutputLogFileTitle                   string
	OutputLogSecretNotice                string
	OutputLogStartedFmt                  string
	OutputLogStoppedFmt                  string
	OutputLogFailedFmt                   string
	RecordingOpen                        string
	RecordingInvalid                     string
	RecordingPlay                        string
	RecordingPause                       string
	RecordingPosition                    string
	RecordingSpeed                       string
	RecordingTruncated                   string

	// Toolbar and host table.
	NewHost          string
	NewGroup         string
	EditHost         string
	CopyHost         string
	CopyHostTo       string
	CopyHostAndEdit  string
	PasteHost        string
	DeleteHost       string
	MoveHostGroup    string
	HostGroupActions HostGroupMessages
	HostCatalog      HostCatalogMessages
	ExportHosts      string
	ImportCatalog    string
	// ImportCatalogExcel and ExportHostsExcel are the spreadsheet's entries
	// beside the catalog's own: the catalog file is the whole backup, the sheet
	// is the connection list to read and fill in.
	ImportCatalogExcel string
	ExportHostsExcel   string
	ImportMenu         string
	Connect            string
	OpenLink           string
	ColumnName         string
	HostsEmpty         string
	HostsEmptySub      string

	// OpenSSH config import.
	SSHConfigImport             string
	SSHConfigPickerTitle        string
	SSHConfigImportCanceled     string
	SSHConfigImportFailedFmt    string
	SSHConfigResultTitle        string
	SSHConfigSummaryFmt         string
	SSHConfigWarningsFmt        string
	SSHConfigNoWarnings         string
	SSHConfigDone               string
	SSHConfigWarningSourceFmt   string
	SSHConfigWarningHostFmt     string
	SSHConfigWarningIdentityFmt string
	SSHConfigWarningProxyFmt    string
	SSHConfigWarningMoreFmt     string

	// The import notes each host that came with a ProxyCommand: that command
	// would run on this computer, so it waits for the user to confirm it.
	SSHConfigProxyCommandFmt        string
	SSHConfigWarningProxyCommandFmt string
	// SSHConfigWarningHostKeyCheckingFmt notes the hosts whose StrictHostKeyChecking
	// a one-time import does not keep: only synced hosts follow it.
	SSHConfigWarningHostKeyCheckingFmt string

	// New Host dialog.
	DialogTitle                string
	EditHostTitle              string
	CopyHostTitle              string
	FieldLabel                 string
	FieldLabelPlaceholder      string
	FieldAddress               string
	FieldAddressPlaceholder    string
	FieldWebURL                string
	FieldWebURLPlaceholder     string
	FieldUser                  string
	FieldUserPlaceholder       string
	FieldUserDefaultFmt        string
	FieldUserAskedOnConnect    string
	HostPromptUsername         string
	FieldPassword              string
	FieldPasswordHint          string
	FieldPasswordKeepHint      string
	FieldPasswordDropHint      string
	FieldPasswordCopyHint      string
	FieldAuthentication        string
	AuthAutomatic              string
	AuthPassword               string
	AuthPrivateKey             string
	AuthAgent                  string
	AuthBitwarden              string
	AuthKerberos               string
	HostBitwardenHint          string
	BitwardenMissing           string
	BitwardenLocked            string
	BitwardenQueryFailedFmt    string
	BitwardenNoItemFmt         string
	BitwardenAmbiguousFmt      string
	BitwardenUnlockTitle       string
	BitwardenMasterPassword    string
	BitwardenUnlockDescription string
	BitwardenUnlockSubmit      string
	BitwardenUnlockRequired    string
	BitwardenUnlockFailedFmt   string
	FieldIdentity              string
	AuthAllKeys                string
	AuthKeyUnavailable         string
	AuthImportKey              string
	FieldVNCPassword           string
	HostPasswordShared         string
	HostPasswordNotCarried     string
	FieldGroup                 string
	FieldGroupPlaceholder      string

	// HostAgentHintFmt is the SSH agent help icon's tooltip on the host form:
	// which agent the SSH Agent choice will use, and where it is changed.
	HostAgentHintFmt     string
	HostAgentSystemUnset string
	HostAgentCustom      string

	// Encoding is the remote charset of a connection's shell; see the searchable
	// picker in the New/Edit Host dialog.
	FieldConnectionType                  string
	FieldContainerTool                   string
	FieldEncoding                        string
	FieldEncodingPlaceholder             string
	HostEncodingsEmpty                   string
	EncodingUTF8Default                  string
	FieldPort                            string
	FieldTags                            string
	FieldTagsPlaceholder                 string
	HostAppearanceDetails                string
	FieldHostNotes                       string
	FieldHostNotesPlaceholder            string
	HostTagsEmpty                        string
	HostGroupsEmpty                      string
	HostGroupCreatePrefix                string
	ErrHostGroupInvalid                  string
	HostTagsCreatePrefix                 string
	FieldIcon                            string
	FieldIconPlaceholder                 string
	IconsEmpty                           string
	FieldColor                           string
	FieldColorCustom                     string
	ColorPickerChoose                    string
	ColorPickerSV                        string
	ColorPickerHue                       string
	ColorPickerClear                     string
	ColorPickerApply                     string
	ColorPickerInvalid                   string
	ColorNone                            string
	ColorRandom                          string
	ColorGreen                           string
	ColorYellow                          string
	ColorOrange                          string
	ColorRed                             string
	ColorBlue                            string
	ColorPurple                          string
	ColorPink                            string
	ColorTeal                            string
	ErrHostColorInvalid                  string
	IconAuto                             string
	IconServer                           string
	IconTerminal                         string
	IconSerial                           string
	IconGlobe                            string
	IconKey                              string
	IconDesktop                          string
	IconCode                             string
	IconPlay                             string
	IconFile                             string
	IconFolder                           string
	IconArchive                          string
	IconWrench                           string
	ErrAddressRequired                   string
	ErrWebURLInvalid                     string
	ErrDeviceRequired                    string
	ErrGroupRequired                     string
	ErrAddressTaken                      string
	HostGroupDeleteRepeatFmt             string
	ErrPortInvalid                       string
	ErrConnectionTimeoutInvalid          string
	ErrHostTagsInvalid                   string
	ErrHostNotesInvalid                  string
	Cancel                               string
	AddHost                              string
	SaveHost                             string
	HostTest                             string
	HostTestRunning                      string
	HostTestNoAddress                    string
	HostTestNoUser                       string
	HostTestBrokenRoute                  string
	HostTestConnectedFmt                 string
	HostTestHostKey                      string
	HostTestNoPassword                   string
	HostTestNeedsInput                   string
	HostTestKeyLocked                    string
	HostTestFailedFmt                    string
	HostTestTimeout                      string
	DeleteHostTitle                      string
	DeleteHostDescriptionFmt             string
	DeleteHostRoutesFmt                  string
	DeleteHostEmptyGroupsFmt             string
	DeleteHostConfirm                    string
	HostDeleteBlockedForwardFmt          string
	HostDeleteBlockedSessionFmt          string
	HostDeletedFmt                       string
	HostUpdated                          string
	HostCopied                           string
	HostPastedFmt                        string
	HostCopiedToFmt                      string
	HostCopyLabelFmt                     string
	HostSelectionFmt                     string
	MoveGroupNone                        string
	MoveGroupNew                         string
	MoveGroupTitle                       string
	MoveGroupField                       string
	MoveGroupSubmit                      string
	HostMovedFmt                         string
	HostFilterAll                        string
	HostFilterUngrouped                  string
	HostFilterMore                       string
	HostGroupDefault                     string
	HostCatalogPickerTitle               string
	HostCatalogImportFailedFmt           string
	HostCatalogImportedFmt               string
	HostCatalogExportedFmt               string
	HostCatalogExportFailedFmt           string
	HostCatalogExportTitle               string
	HostCatalogExportDescription         string
	HostCatalogExportPassword            string
	HostCatalogExportPasswordPlaceholder string
	HostCatalogExportEncrypted           string
	HostCatalogExportPlain               string
	HostCatalogErrPasswordEmpty          string
	HostCatalogImportPasswordTitle       string
	HostCatalogImportPasswordDescription string
	HostCatalogImportUnlock              string

	// The host spreadsheet: its columns, and what importing and exporting one
	// says. The column names are the file's contract, so an import accepts them
	// in every interface language.
	HostCatalogExcel                      HostCatalogExcelMessages
	HostCatalogExcelPickerTitle           string
	HostCatalogExcelImportFailed          string
	HostCatalogExcelExportFailedFmt       string
	HostCatalogExcelNoHeader              string
	HostCatalogExcelProblemFmt            string
	HostCatalogExcelMoreProblemsFmt       string
	HostCatalogExcelNoAddress             string
	HostCatalogExcelBadProtocolFmt        string
	HostCatalogExcelBadPortFmt            string
	HostCatalogExcelBadRow                string
	HostCatalogExcelSerialLine            string
	HostCatalogExcelPasswordsFmt          string
	HostCatalogExcelIncludePasswords      string
	HostCatalogExcelPlaintextNote         string
	HostCatalogExcelPasswordReadFailedFmt string

	// Shown when the search box matches no saved host.
	NoMatches    string
	NoMatchesSub string

	// ErrBadTargetFmt reports typed text that is not a connection target; it
	// takes the text.
	ErrBadTargetFmt string

	// Per-host connection state shown in the host table.
	HostStateIdle       string
	HostStateConnecting string
	HostStateConnected  string
	HostStateFailed     string

	// Accessible names of the window-bar buttons and tabs. LabelTerminalFmt
	// names a terminal and takes its address.
	LabelGitHub           string
	LabelThemeToLight     string
	LabelThemeToDark      string
	LabelNewTab           string
	LabelCombinedTab      string
	NewTabConnectTo       string
	NewTabQuickConnectFmt string
	MenuCloseOtherTabs    string
	MenuCloseTabsToRight  string
	MenuCloseTabsBelow    string
	MenuDuplicateTab      string
	// The terminal copy borrows the source transport. Duplicate Tab follows the
	// ordinary connection policy.
	MenuDuplicateTabNewConnection string
	MenuDuplicateTerminalShared   string
	// MenuMoveTabToNewWindow is the tab menu's choice that gives the tab a
	// window of its own; TabTearOffHint is what a drag says while the pointer is
	// out of every window and letting go would do the same.
	MenuMoveTabToNewWindow string
	TabTearOffHint         string
	MenuRenameTab          string
	MenuRenameTerminal     string
	MenuLockTab            string
	MenuUnlockTab          string
	MenuLocateHost         string

	MenuOpenSSHBrowser          string
	MenuCloseSSHBrowser         string
	SSHBrowserNotFound          string
	SSHBrowserStartFailed       string
	SSHBrowserAuto              string
	SSHBrowserChrome            string
	SSHBrowserEdge              string
	SSHBrowserChromium          string
	SSHBrowserChosenNotFoundFmt string

	CloseLockedTabTitle           string
	TabLockedHint                 string
	TabSessionIDFmt               string
	CloseLockedTabDescriptionFmt  string
	CloseLockedTabsDescriptionFmt string
	CloseTabsTitleFmt             string
	CloseTabsDescription          string
	CloseTabsConfirm              string
	CloseRunningTitle             string
	CloseRunningDescription       string
	CloseRunningAsk               string // the "don't ask again" box
	MenuReconnect                 string
	MenuDisconnect                string
	MenuReconnectAll              string
	MenuDisconnectAll             string
	ReconnectTitleFmt             string
	ReconnectDescription          string
	ReconnectAllTitle             string
	ReconnectAllDescription       string
	ReconnectConfirm              string
	DisconnectTitleFmt            string
	DisconnectDescription         string
	DisconnectAllTitle            string
	DisconnectAllDescription      string
	RDPDisconnectDescription      string
	RDPWindowSessionFmt           string
	DisconnectConfirm             string
	RenameTerminalTitle           string
	RenameTerminalPlaceholder     string
	RenameTabField                string
	RenameTabPlaceholder          string
	RenameTabSubmit               string
	ErrTabNameRequired            string
	NewTabAllHosts                string
	NewTabPickerPlaceholder       string
	NewTabPickerEmpty             string

	NewTabSortDefault          string
	NewTabWorkspacePlaceholder string
	NewTabSortRecent           string
	NewTabNeverConnected       string
	NewTabJustNow              string
	NewTabSecondsAgo           string
	NewTabMinutesAgo           string
	NewTabHoursAgo             string
	NewTabDaysAgo              string
	NewTabWeeksAgo             string
	NewTabMonthsAgo            string
	NewTabYearsAgo             string

	LabelCloseTab    string
	LabelTerminalFmt string
	// Names of the window's own minimize, maximize, restore and close buttons,
	// which Viva draws on Windows and Linux.
	LabelWindowMinimize string
	LabelWindowMaximize string
	LabelWindowRestore  string
	LabelWindowClose    string
	PanePrevious        string
	PaneNext            string
	PaneSplitHorizontal string
	PaneSplitVertical   string
	PaneSplitOtherHost  string
	PaneMaximize        string
	PaneRestore         string
	PaneMaximizeToggle  string
	PaneClose           string
	PaneResize          string

	// Switching a pane's connection: the pane-bar, pane-tab and toolbar button,
	// and the question asked before a running session in that pane is replaced.
	SwitchConnection            string
	SwitchConnectionTitle       string
	SwitchConnectionDescription string

	// Saved-state problems, reported once at startup or after a failed save.
	StatusSaveFailedFmt          string
	StatusNewWindowFailedFmt     string
	StatusOpenURLFailedFmt       string
	StatusClipboardBlocked       string
	StatusClipboardCopied        string
	StatusClipboardFailedFmt     string
	StatusClipboardReadFailedFmt string

	// Connection and session failures. Fmt fields take one %s.
	ConnShellFailedFmt        string
	ConnLocalShellUnsupported string
	SessionEnded              string
	SessionEndedStatusFmt     string
	SessionRestoredTitle      string
	SessionRestoredBody       string
	SessionReconnect          string
	SessionReconnectHint      string
	// SessionReconnectHintFmt takes the key that closes the tab, so the ended
	// screen names the platform's own shortcut instead of asking the reader to
	// remember it.
	SessionReconnectHintFmt string
	// SessionCommandEndedHint and SessionCommandEndedHintFmt replace the
	// reconnect hint in a tab that ran one command on a borrowed connection:
	// such a tab never dials again, so offering Enter would leave the key
	// doing nothing. The Fmt form takes the key that closes the tab.
	SessionCommandEndedHint    string
	SessionCommandEndedHintFmt string
	// SessionContainerFmt names the container a container shell tab runs in,
	// in the strip under its terminal.
	SessionContainerFmt string
	// SessionNoShellInput is shown when someone types into a tab whose shell is
	// gone: the keys go nowhere, so saying so is what keeps the keyboard from
	// looking broken.
	SessionNoShellInput     string
	ConnClosed              string
	ConnCanceled            string
	ConnRejected            string
	ConnFailedFmt           string
	ConnAuthFailed          string
	ConnAgentNoKey          string
	ConnTooManyAuthAttempts string
	ConnSkippedKeyFmt       string
	ConnChangedTitle        string
	ConnChangedBodyFmt      string
	ConnChangedTrustedFmt   string
	ConnChangedPresented    string
	ConnChangedHintFmt      string

	ConnAlgorithmFailedFmt   string
	ConnAlgorithmHintFmt     string // Advanced options and SSH algorithms labels.
	ConnJumpAlgorithmHintFmt string // Failing jump endpoint, then the two labels.
	ConnAlgorithmCompression string

	// ConnProbeRefused explains a close that the client's own optional probes
	// caused: the server permits only an interactive session, so the host was
	// kept to one and the retry can connect.
	ConnProbeRefused string
	// ConnProbesRefused explains a live refusal of the client's optional command
	// probes: the host stops sending background probes but keeps file transfers.
	ConnProbesRefused string

	// Host key and password prompts.
	HostKeyTitle                   string
	HostKeyDescriptionFmt          string
	HostKeyType                    string
	HostKeyFingerprint             string
	HostKeyChangedTitle            string
	HostKeyChangedDescriptionFmt   string
	HostKeySavedFingerprint        string
	HostKeyUpdateAndContinue       string
	HostKeyTrust                   string
	HostKeyOnce                    string
	HostKeyReject                  string
	HostKeyForget                  string
	HostKeyForgetHint              string
	PasswordTitle                  string
	VerificationTitle              string // a keyboard-interactive round with no password question
	PasswordDescription            string
	PasswordLabel                  string
	PasswordHint                   string
	PasswordHintUnsaved            string
	PasswordRetry                  string
	PasswordRetryAutofill          string
	PasswordRetryFactor            string
	StatusConnectedFmt             string
	StatusConnectFailed            string
	ClipboardRequestTitle          string
	ClipboardRequestDescriptionFmt string
	ClipboardAllowOnce             string
	ClipboardAlwaysAllow           string

	// Status bar.
	StatusReadyIdle       string
	StatusSelected        string // prefix: host name follows
	StatusOpened          string // prefix: session title follows
	StatusReused          string // prefix: session title follows
	StatusHostAdded       string
	ConfigDamaged         string
	HostSaveFailedFmt     string
	HostSaveMissing       string
	HostEditConflict      string
	HostEditSaveFailedFmt string
	StatusEditCanceled    string

	// OpenSSH known_hosts management.
	KnownHostsTitle                 string
	KnownHostsDescription           string
	KnownHostsSearchPlaceholder     string
	KnownHostsRefresh               string
	KnownHostsDelete                string
	KnownHostsRetrust               string
	KnownHostsColumnLine            string
	KnownHostsColumnHosts           string
	KnownHostsColumnFlags           string
	KnownHostsColumnType            string
	KnownHostsColumnFingerprint     string
	KnownHostsColumnComment         string
	KnownHostsEmpty                 string
	KnownHostsEmptySub              string
	KnownHostsNoMatches             string
	KnownHostsNoMatchesSub          string
	KnownHostsError                 string
	KnownHostsCountFmt              string
	KnownHostsFilteredCountFmt      string
	KnownHostsSelectedFmt           string
	KnownHostsPageFmt               string
	KnownHostsPerPage               string
	KnownHostsPrevious              string
	KnownHostsNext                  string
	KnownHostsLoadFailedFmt         string
	KnownHostsDeleteTitle           string
	KnownHostsDeleteDescriptionFmt  string
	KnownHostsDeleteConfirm         string
	KnownHostsDeleteFailedFmt       string
	KnownHostsDeletedFmt            string
	KnownHostsRetrustTitle          string
	KnownHostsRetrustDescriptionFmt string
	KnownHostsRetrustConfirm        string
	KnownHostsRetrustedFmt          string
	KnownHostsVerifyWarning         string

	// SSH identity management and private-key passphrase prompts.
	KeyTitle                  string
	KeyDescription            string
	KeyImport                 string
	KeyRemove                 string
	KeyMore                   string
	KeyColumnName             string
	KeyColumnType             string
	KeyColumnProtection       string
	KeyColumnCertificate      string
	KeyCertificate            string
	KeyCertificateTitle       string
	KeyCertificatePresent     string
	KeyCertificateAttachedFmt string
	KeyCertificateInvalid     string
	KeyCertificateIgnoredFmt  string
	KeyColumnFingerprint      string
	KeyEmpty                  string
	KeyEmptySub               string
	KeyCountFmt               string
	KeyListScroll             string
	KeyUnavailable            string
	KeyUnencrypted            string
	KeyPassphraseProtected    string
	KeyEncryptedUnknown       string
	KeyImportTitle            string
	KeyImportCanceled         string
	KeyImportFailedFmt        string
	KeyInvalidFmt             string
	KeyImportedFmt            string
	KeyNothingImported        string
	// KeySecurityKeyNeedsFile explains why a browser cannot import a hardware
	// security key: the agent resolves it by path, which a page does not have.
	KeySecurityKeyNeedsFile     string
	KeySelected                 string
	KeyRemoved                  string
	KeyInUseFmt                 string
	KeyPassphraseTitle          string
	KeyPassphraseDescriptionFmt string
	KeyPassphraseLabel          string
	KeyPassphraseHint           string
	KeyPassphraseRetry          string
	KeyPassphraseSkip           string
	KeyUnlock                   string
	KeySavePassphrase           string
	KeySavePassphraseTitle      string
	KeySavePassphraseFmt        string
	KeySavePassphraseSubmit     string
	KeyPassphraseWrong          string
	KeyPassphraseSavedFmt       string
	KeyPassphraseRemovedFmt     string
	KeyPassphraseHostHint       string
	KeySecurityKey              string
	SecurityKeyPromptTitle      string
	SecurityKeyPromptLabel      string
	SecurityKeyPromptSubmit     string
	SecurityKeyPromptRequired   string
	SecurityKeyCancelled        string
	SecurityKeyWaiting          string
	SecurityKeyAgentRequired    string
	SecurityKeyAgentFailedFmt   string
	VaultForgetKeysFmt          string
	KeyAdd                      string
	KeyPaste                    string
	KeyGenerate                 string
	KeyCopyPublic               string
	KeyExport                   string
	KeyDeploy                   string
	KeyDeployTitle              string
	KeyDeployDescription        string
	KeyDeployDescriptionFmt     string
	KeyDeployDescriptionHint    string
	KeyDeploySwitch             string
	KeyDeploySwitchDescription  string
	KeyDeploySubmit             string
	KeyDeployClose              string
	KeyDeployStop               string
	KeyDeployWaiting            string
	KeyDeployCanceled           string
	KeyDeployInstalled          string
	KeyDeploySwitched           string
	KeyDeployHostUnsupported    string
	KeyDeployRouteUnsupported   string
	KeyDeployNotConfirmed       string
	KeyDeployCertUnsupported    string
	KeyDeployNotVerified        string
	KeyDeployChanged            string
	KeyDeployKeptCanceled       string
	KeyDeploySaveFailed         string
	KeyDeployVerifyHostKey      string
	KeyDeployVerifyTimeout      string
	KeyDeployVerifyFailed       string
	KeyDeployRemoteUnsupported  string
	KeyDeployNotRegular         string
	KeyDeployUnwritable         string
	KeyDeployHostKey            string
	KeyDeployNoPassword         string
	KeyDeployAuthFailed         string
	KeyDeployTimeout            string
	KeyDeployKeyUnavailable     string
	KeyDeployNoHosts            string
	KeyDeployFailed             string
	KeyExportTitle              string
	KeyExportedFmt              string
	KeyExportReadFailed         string
	KeyPasteTitle               string
	KeyPasteDescription         string
	KeyNameLabel                string
	KeyNamePlaceholder          string
	KeyTextLabel                string
	KeyTextPlaceholder          string
	KeyPasteSubmit              string
	KeyGenerateTitle            string
	KeyGenerateDescription      string
	KeyGenerateNamePlaceholder  string
	KeyGeneratePassphraseLabel  string
	KeyGenerateSavePassphrase   string
	KeyGenerateSaveDescription  string
	KeyGenerateSubmit           string
	KeyNameRequired             string
	KeyInvalidTextFmt           string
	KeyDuplicateFmt             string
	KeyAddedFmt                 string
	KeyGeneratedFmt             string
	KeyGeneratedNotCopiedFmt    string
	KeyPublicCopiedFmt          string
	KeyPublicUnavailable        string
	KeyStoredIn                 string
	KeyDeleteTitle              string
	KeyDeleteDescriptionFmt     string
	KeyDeleteConfirm            string
	KeyDeletedFmt               string
	KeyEdit                     string
	KeyCopyPrivate              string
	KeyEditHostsFollowFmt       string
	KeyEditSubmit               string
	KeyEditReadFailed           string
	KeyPrivateCopiedFmt         string
	KeyEditedFmt                string
	KeyEditReplacedFmt          string
	KeyEditUnverified           string
	KeyShow                     string
	KeyHide                     string

	// Local SSH port forwarding.
	ForwardTitle                  string
	ForwardSessionTitle           string
	ForwardSessionClose           string
	ForwardSessionDescription     string
	ForwardDescription            string
	ForwardAdd                    string
	ForwardRemove                 string
	ForwardStart                  string
	ForwardStop                   string
	ForwardSSHBrowser             string
	ForwardColumnName             string
	ForwardColumnHost             string
	ForwardColumnListener         string
	ForwardColumnDestination      string
	ForwardColumnStatus           string
	ForwardEmpty                  string
	ForwardEmptySub               string
	ForwardCountFmt               string
	ForwardListScroll             string
	ForwardStopped                string
	ForwardStoppedError           string
	ForwardWaiting                string
	ForwardStarting               string
	ForwardRunning                string
	ForwardRunningError           string
	ForwardTrafficFmt             string
	ForwardHostUnavailable        string
	ForwardConnectionClosed       string
	ForwardSelected               string
	ForwardAdded                  string
	ForwardRemoved                string
	ForwardStoppedStatus          string
	ForwardConnectingFmt          string
	ForwardStartingFmt            string
	ForwardStartedFmt             string
	ForwardStartFailedFmt         string
	ForwardDialogTitle            string
	ForwardDialogDescription      string
	ForwardFieldName              string
	ForwardFieldHost              string
	ForwardFieldType              string
	ForwardFieldBindAddress       string
	ForwardBindPlaceholder        string
	ForwardBindWarning            string
	ForwardModeLocal              string
	ForwardModeRemote             string
	ForwardModeSOCKS5             string
	ForwardModeHTTPConnect        string
	ForwardModeRemoteSOCKS5       string
	ForwardSOCKS5Hint             string
	ForwardHTTPConnectHint        string
	ForwardRemoteSOCKS5Hint       string
	ForwardFieldLocalPort         string
	ForwardFieldRemotePort        string
	ForwardFieldDestination       string
	ForwardFieldDestinationPort   string
	ForwardFieldAutoStart         string
	ForwardAutoStartHelp          string
	ForwardFieldResume            string
	ForwardResumeHelp             string
	ForwardFieldViaShell          string
	ForwardViaShellHelp           string
	ForwardFieldRelay             string
	ForwardRelayPlaceholder       string
	ForwardRefusedHint            string
	ForwardRemoteRefusedHint      string
	ForwardRelayRefused           string
	ErrForwardRelayFmt            string
	ForwardDestinationPlaceholder string
	ForwardLocalDestinationHint   string
	ForwardRemoteListenerFmt      string
	ForwardCreate                 string
	ForwardEdit                   string
	ForwardEditDialogTitle        string
	ForwardSave                   string
	ForwardUpdated                string
	ErrForwardNameRequired        string
	ErrForwardHostRequired        string
	ErrForwardBindInvalid         string
	ErrForwardPortInvalid         string
	ErrForwardDestinationRequired string
	ErrForwardNameTaken           string
	ErrForwardLocalTaken          string
	ErrForwardRemoteTaken         string
	ErrForwardEditMissing         string
	ErrForwardHostMissing         string

	// SSH jump-host routing.
	ProxyTitle                       string
	ProxyDescription                 string
	ProxyAdd                         string
	ProxyEdit                        string
	ProxyStart                       string
	ProxyStop                        string
	ProxyRemove                      string
	ProxyColumnTarget                string
	ProxyColumnJump                  string
	ProxyColumnRoute                 string
	ProxyColumnStatus                string
	ProxyRunning                     string
	ProxyStopped                     string
	ProxyEmpty                       string
	ProxyEmptySub                    string
	ProxyCountFmt                    string
	ProxyListScroll                  string
	ProxySelected                    string
	ProxyAdded                       string
	ProxyStartedStatus               string
	ProxyStoppedStatus               string
	ProxyRemoved                     string
	ProxyDialogTitle                 string
	ProxyEditDialogTitle             string
	ProxyFieldTarget                 string
	ProxyFieldJump                   string
	ProxyCreate                      string
	ProxyRouteSave                   string
	ProxyUpdated                     string
	ErrProxyHostsRequired            string
	ErrProxyTargetRequired           string
	ErrProxyJumpRequired             string
	ErrProxySameHost                 string
	ErrProxyCycle                    string
	ErrProxyTargetTaken              string
	ErrProxyEditMissing              string
	ProxyFieldViaShell               string
	ProxyViaShellHelp                string
	ProxyFieldRelay                  string
	ProxyRelayPlaceholder            string
	ProxyRelayPreludeFmt             string
	ProxyRelayNoPrelude              string
	ProxyViaShellTag                 string
	ErrProxyRelay                    string
	ProxyBatchAssociate              string
	ProxyBatchAssociateTitle         string
	ProxyBatchSelectPlaceholder      string
	ProxyBatchCheckAll               string
	ProxyBatchUncheckAll             string
	ProxyBatchOverwrite              string
	ProxyBatchAssociatedCountFmt     string
	ProxyBatchUnbind                 string
	ProxyBatchUnboundCountFmt        string
	ProxyHubDevicesCountFmt          string
	ProxyHubToggleAll                string
	ProxyHubUnbindAll                string
	HostMenuSetJump                  string
	ProxyHubSelectJumpPrompt         string
	ProxyDeleteConfirmTitle          string
	ProxyDeleteConfirmPromptFmt      string
	ProxyBatchDeleteConfirmTitle     string
	ProxyBatchDeleteConfirmPromptFmt string
	ProxyBatchSelectedCountFmt       string
	ProxyBatchDelete                 string
	ProxyBatchStartAll               string
	ProxyBatchStopAll                string
	ProxyBatchClearSelection         string
	ProxyActionEdit                  string
	ProxyActionDelete                string
	ProxyColumnAction                string
	ConnDetailConnectingViaFmt       string
	// Host pickers shared by the jump-route and port-forwarding dialogs: the
	// placeholder of the search field and the row shown when nothing matches.
	HostPickerSearch    string
	HostPickerNoMatches string

	// SFTP remote-file page.
	SFTPFiles           string
	SFTPUp              string
	SFTPRefresh         string
	SFTPDownload        string
	SFTPUpload          string
	SFTPUploadDirectory string
	// SFTPUploadDirectoryInBrowser and SFTPDownloadDirectoryInBrowser say why
	// a browser cannot move a folder through the system's file dialogs.
	SFTPUploadOptions              string
	SFTPUploadFile                 string
	SFTPCompressedDownload         string
	SFTPDownloading                string
	SFTPArchivePackingUnavailable  string
	SFTPArchiveMismatch            string
	SFTPCompressedUpload           string
	SFTPCompressedFile             string
	SFTPCompressedFolder           string
	SFTPPacking                    string
	SFTPUploading                  string
	SFTPExtracting                 string
	SFTPArchiveUnavailable         string
	SFTPUploadDirectoryInBrowser   string
	SFTPDownloadDirectoryInBrowser string
	SFTPNewFile                    string
	SFTPNewDirectory               string
	SFTPSudoEnable                 string
	SFTPSudoTitle                  string
	SFTPSudoDisable                string
	SFTPModeToggle                 string
	SFTPSudoHint                   string
	SFTPSudoPassword               string
	SudoPasswordPlaceholder        string
	SudoSessionOnlyNote            string
	SudoConfirmEnable              string
	SFTPSudoBusy                   string
	SudoCommandsEnable             string
	SudoCommandsTitle              string
	SudoCommandsDisable            string
	SudoCommandsHint               string
	DashboardSudoEnable            string
	DashboardSudoTitle             string
	DashboardSudoDisable           string
	DashboardSudoHint              string
	SFTPOpen                       string
	SFTPExecute                    string
	SFTPExecuteTerminalBusy        string
	SFTPRename                     string
	SFTPMove                       string
	SFTPDelete                     string
	SFTPPermissions                string
	SFTPCancelTransfer             string
	SFTPLoading                    string
	SFTPUnavailable                string
	SFTPCanceling                  string
	SFTPCanceled                   string
	SFTPSaveTitle                  string
	SFTPSaveCanceled               string
	SFTPEmpty                      string
	SFTPErrorFmt                   string // SFTPErrorCopied confirms that clicking the panel's error line copied it;
	// SFTPErrorCopyHint is what the line's tooltip says a click does.
	SFTPErrorCopied   string
	SFTPErrorCopyHint string
	// SFTPDedicatedConnecting is the panel's status while the connection it
	// opens for itself because the session's transport refused another channel
	// is being made. SFTPDedicatedFailedFmt is why that connection did not come
	// up, and SFTPDedicatedCanceled says the user stopped it.
	SFTPDedicatedConnecting string
	SFTPDedicatedFailedFmt  string
	SFTPDedicatedCanceled   string
	SFTPItemsFmt            string
	SCPItemsFmt             string
	SFTPDownloadedFmt       string
	SFTPUploadTitle         string
	SFTPUploadCanceled      string
	SFTPUploadedFmt         string
	SFTPCopiedFmt           string
	// SFTPCopiedUnknownSizeFmt is the panel status for a direct folder copy
	// whose byte count the server did not report.
	SFTPCopiedUnknownSizeFmt   string
	SFTPCopiedCountFmt         string
	SFTPUploadDirectoryTitle   string
	SFTPDownloadDirectoryTitle string
	SFTPTransferQueue          string
	SFTPQueuedFmt              string
	// SFTPDirectFallback is the panel status when a server-run copy failed
	// before moving bytes and the streamed route took it over.
	SFTPDirectFallback          string
	SFTPProgressFmt             string
	SFTPTransferDoneFmt         string
	SFTPTransferFailedFmt       string
	SFTPRetryTransfer           string
	SFTPOverwriteTitle          string
	SFTPOverwriteDescriptionFmt string
	SFTPOverwriteConfirm        string
	SFTPNewFileTitle            string
	SFTPFileName                string
	SFTPCreateFile              string
	SFTPErrFileRequired         string
	SFTPCreatingFileFmt         string
	SFTPFileCreatedFmt          string
	SFTPNewDirectoryTitle       string
	SFTPDirectoryName           string
	SFTPCreateDirectory         string
	SFTPErrDirectoryRequired    string
	SFTPErrDirectoryExists      string
	SFTPErrDownloadDirectory    string
	SFTPErrDownloadSymlink      string
	SFTPErrPermissionDenied     string
	SFTPErrInteractiveOnly      string
	SFTPErrReadOnlyLocation     string
	SFTPCreatingDirectoryFmt    string
	SFTPDirectoryCreatedFmt     string
	SFTPNewName                 string
	SFTPErrRenameInvalid        string
	SFTPErrNameEncodingFmt      string
	SFTPRenamingFmt             string
	SFTPRenamedFmt              string
	SFTPMoveTitle               string
	SFTPMoveDescription         string
	SFTPMoveDestination         string
	SFTPMoveSubmit              string
	SFTPFolderBrowse            string
	SFTPPickFolderTitle         string
	SFTPPickFolderUp            string
	SFTPPickFolderSelect        string
	SFTPPickFolderEmpty         string
	SFTPErrMoveRequired         string
	SFTPErrMoveInvalid          string
	SFTPErrMoveSame             string
	SFTPErrMoveInside           string
	SFTPErrCopyInside           string
	SFTPErrCopySymlink          string
	SFTPErrCopySpecialFile      string
	SFTPCopyingCountFmt         string
	SFTPMovingFmt               string
	SFTPMovedFmt                string
	SFTPMovingCountFmt          string
	SFTPMovedCountFmt           string
	SFTPDeleteFileTitle         string
	SFTPDeleteDirectoryTitle    string
	SFTPDeleteSelectionTitle    string
	SFTPDeleteSelectionFmt      string
	SFTPDeleteSelectionPartial  string
	SFTPDeleteDescriptionFmt    string
	// SFTPDeleteFolderContentsFmt says a folder goes with everything inside it:
	// the panel deletes a folder's contents too, not only an empty folder.
	SFTPDeleteFolderContentsFmt string
	// SFTPDeletePartialHint follows a folder removal that failed or was
	// canceled: what was deleted before it stopped stays deleted.
	SFTPDeletePartialHint      string
	SFTPDeleteConfirm          string
	SFTPDeleteMethodLabel      string
	SFTPDeleteMethodHint       string
	SFTPDeleteMethodNormal     string
	SFTPDeleteMethodForce      string
	SFTPDeleteForceTitle       string
	SFTPDeleteForceDescription string
	SFTPDeleteForceConfirm     string
	SFTPDeleteForcePartialFmt  string
	SFTPDeletingFmt            string
	SFTPDeletingCountFmt       string
	SFTPDeletingProgressFmt    string
	SFTPDeletedFmt             string
	SFTPDeletedCountFmt        string
	SFTPPermissionsTitle       string
	SFTPPermissionsDescription string
	SFTPPermissionsRecursive   string
	SFTPPermissionsMode        string
	SFTPPermissionsSubmit      string
	SFTPPermissionsOwner       string
	SFTPPermissionsGroup       string
	SFTPPermissionsOthers      string
	SFTPPermissionsRead        string
	SFTPPermissionsWrite       string
	SFTPPermissionsExecute     string
	SFTPErrModeInvalid         string
	SFTPChangingPermissionsFmt string
	SFTPPermissionsChangedFmt  string
	SFTPOwnership              string
	SFTPOwnershipTitle         string
	SFTPOwnershipDescription   string
	SFTPOwnershipNoMatches     string
	SFTPErrOwnershipRequired   string
	SFTPErrOwnershipInvalid    string
	SFTPChangingOwnershipFmt   string
	SFTPOwnershipChangedFmt    string
	SFTPEditOpeningFmt         string

	SFTPChangingPermissionsCountFmt string
	SFTPPermissionsChangedCountFmt  string

	// SFTPDownloadConflictTitle and its descriptions ask what a download whose
	// local name is taken should do. The count variant names a whole selection.
	SFTPDownloadConflictTitle          string
	SFTPDownloadConflictDescriptionFmt string
	SFTPDownloadConflictCountFmt       string
	SFTPDownloadReplace                string
	SFTPDownloadKeepBoth               string

	// Opt-in remote resource monitoring in the terminal info bar.
	StatsMeasuring      string
	StatsUnsupported    string
	StatsUnavailable    string
	StatsCommandRefused string

	// Terminal find bar.
	TerminalFindLabel        string
	TerminalFindPlaceholder  string
	TerminalFindPrevious     string
	TerminalFindNext         string
	TerminalFindClose        string
	TerminalFindNoMatches    string
	TerminalFindCountFmt     string
	TerminalFindMatchCase    string
	TerminalFindWholeWord    string
	TerminalFindRegexp       string
	TerminalFindInSelection  string
	TerminalFindInvalidRegex string
	TerminalFindFirstHint    string
	TerminalFindLastHint     string
	TerminalFindLimitHint    string
	FindSettings             TerminalFindSettingsMessages
	TerminalFindTruncatedFmt string

	// The connection page shown until a shell speaks: one row per stage, each
	// with a line saying what is happening in it now.
	ConnStepConnect            string
	ConnStepHostKey            string
	ConnStepLogin              string
	ConnStepShell              string
	ConnDetailDialing          string
	ConnDetailDialingViaFmt    string
	ConnDetailWaitingForTab    string
	ConnDetailJumpDialingFmt   string
	ConnDetailJumpKeyFmt       string
	ConnDetailJumpLoginFmt     string
	ConnDetailJumpReadyFmt     string
	ConnDetailServerFmt        string
	ConnDetailKnownHost        string
	ConnDetailAutoTrustedFmt   string
	ConnDetailKeyAskFmt        string
	ConnDetailAgent            string
	ConnDetailKeyPassphraseFmt string
	ConnDetailPasswordAsk      string
	ConnDetailMethodFmt        string
	ConnDetailShellOpening     string
	ConnDetailShellWaiting     string
	ConnNeedsYou               string
	ConnElapsedFmt             string
	ConnShowLog                string
	ConnShowProgress           string
	ConnClose                  string
	ConnRetry                  string
	ConnLegacyTLS              string
	ConnCompatibleAlgorithms   string
	ConnStandardSecurity       string
	ConnStandardSecurityOnly   string
	ConnCancelReconnect        string
	ConnExportLog              string
	ConnReconnectWaitingFmt    string
	ConnReconnectTryingFmt     string
	ConnReconnectStoppedFmt    string
	ConnReconnectCanceled      string
	ConnExportedFmt            string
	ConnExportFailedFmt        string
	ConnChangedShort           string
	ConnSessionEnded           string
}

// English catalog.
// Chinese catalog.
// For returns the catalog for one language.
func For(language Language) Messages {
	m := catalogFor(language)
	if runtime.GOOS == "js" {
		m.AISettings.webMCP(language)
	}
	return m
}

func catalogFor(language Language) Messages {
	switch language {
	case Russian:
		return russianMessages
	case Chinese:
		messages := ChineseMessages
		messages.AIPanel, messages.AISettings, messages.Tools = chineseAIPanel, chineseAISettings, chineseTools
		messages.ProgramStatus = chineseProgramStatus
		messages.Toolbars = chineseToolbars
		messages.Autofill = chineseAutofill
		messages.Triggers = chineseTriggers
		messages.RuleManagement = chineseRuleManagement
		messages.Credentials = chineseCredentials
		messages.ProxyProfiles = chineseProxyProfiles
		messages.HostTags = chineseHostTags
		messages.History = chineseHistory
		messages.Completion = chineseCompletion
		messages.SSHSync = chineseSSHSync
		messages.Desktop, messages.WSL, messages.LocalShell = chineseDesktop, chineseWSL, chineseLocalShell
		messages.About = chineseAbout
		return messages
	case TraditionalChinese:
		messages := TraditionalMessages
		messages.AIPanel, messages.AISettings, messages.Tools = traditionalAIPanel, traditionalAISettings, traditionalTools
		messages.ProgramStatus = traditionalProgramStatus
		messages.Toolbars = traditionalToolbars
		messages.Autofill = traditionalAutofill
		messages.Triggers = traditionalTriggers
		messages.RuleManagement = traditionalRuleManagement
		messages.Credentials = traditionalCredentials
		messages.ProxyProfiles = traditionalProxyProfiles
		messages.HostTags = traditionalHostTags
		messages.History = traditionalHistory
		messages.Completion = traditionalCompletion
		messages.SSHSync = traditionalSSHSync
		messages.Desktop, messages.WSL, messages.LocalShell = traditionalDesktop, traditionalWSL, traditionalLocalShell
		messages.About = traditionalAbout
		return messages
	default:
		messages := EnglishMessages
		messages.AIPanel, messages.AISettings, messages.Tools = englishAIPanel, englishAISettings, englishTools
		messages.ProgramStatus = englishProgramStatus
		messages.Toolbars = englishToolbars
		messages.Autofill = englishAutofill
		messages.Triggers = englishTriggers
		messages.RuleManagement = englishRuleManagement
		messages.Credentials = englishCredentials
		messages.ProxyProfiles = englishProxyProfiles
		messages.HostTags = englishHostTags
		messages.History = englishHistory
		messages.Completion = englishCompletion
		messages.SSHSync = englishSSHSync
		messages.Desktop, messages.WSL, messages.LocalShell = englishDesktop, englishWSL, englishLocalShell
		messages.About = englishAbout
		return messages
	}
}
