package workbench

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"github.com/vivaui/viva/text"
	"motty/internal/configstore"
	"motty/internal/i18n"
	"motty/internal/monitoring"
	"motty/internal/muxsession"
	"motty/internal/sshbrowser"
	"motty/internal/sshconn"
	"motty/internal/trigger"
	layoutcore "motty/internal/workspace"
)

// stateFileVersion is the only state-file format this build reads; a file of
// another version is set aside (older) or left alone (newer).
const stateFileVersion = 4

const shortcutSchemaVersion = 1

// savedState is what survives a restart: user-owned configuration plus enough
// workspace metadata to restore tabs without reconnecting. Run-local numeric
// IDs are not saved; stable host catalog IDs are.
type savedState struct {
	WorkspaceDirectories map[string]savedWorkspaceDirectories `json:"workspace_directories,omitempty"`

	RecentConnectSort   bool                        `json:"recent_connect_sort,omitempty"`
	RecentConnections   map[string]time.Time        `json:"recent_connections,omitempty"`
	SFTPLastDirectories map[string]savedSFTPLastDir `json:"sftp_last_directories,omitempty"`
	// LocalShellsExpanded keeps the new-tab picker listing the shells under the
	// Local Terminal row once the user has opened it there.
	LocalShellsExpanded   bool     `json:"local_shells_expanded,omitempty"`
	ConnectExpandedGroups []string `json:"connect_expanded_groups,omitempty"`

	MonitorPanels              []monitoring.Panel      `json:"monitor_panels,omitempty"`
	MonitorActive              string                  `json:"monitor_active,omitempty"`
	Version                    int                     `json:"version"`
	Language                   string                  `json:"language,omitempty"`
	Theme                      string                  `json:"theme,omitempty"`
	ApplicationTheme           *applicationTheme       `json:"application_theme,omitempty"`
	CustomSchemes              []savedCustomScheme     `json:"custom_schemes,omitempty"`
	IconColor                  string                  `json:"icon_color,omitempty"`
	LogoSize                   string                  `json:"logo_size,omitempty"`
	TerminalTransparency       int                     `json:"terminal_transparency,omitempty"`
	TerminalBlur               int                     `json:"terminal_blur,omitempty"`
	Corners                    string                  `json:"corners,omitempty"`
	WindowButtons              string                  `json:"window_buttons,omitempty"`
	BackgroundOutputAlerts     bool                    `json:"background_output_alerts,omitempty"`
	TabOrientation             string                  `json:"tab_orientation,omitempty"`
	HorizontalTabWidth         int                     `json:"horizontal_tab_width,omitempty"`
	HorizontalTabWidthMode     string                  `json:"horizontal_tab_width_mode,omitempty"`
	TabDoubleClick             string                  `json:"tab_double_click,omitempty"`
	TabHoverDelayMS            int                     `json:"tab_hover_delay_ms,omitempty"`
	TabNumbers                 bool                    `json:"tab_numbers,omitempty"`
	TabIconsHidden             bool                    `json:"tab_icons_hidden,omitempty"`
	TabIPSuffix                bool                    `json:"tab_ip_suffix,omitempty"`
	NumberDuplicateTabs        bool                    `json:"number_duplicate_tabs,omitempty"`
	HiddenNav                  []string                `json:"hidden_nav,omitempty"`
	NavOrder                   []string                `json:"nav_order,omitempty"`
	TerminalOnly               bool                    `json:"terminal_only,omitempty"`
	HideAppNavigation          bool                    `json:"hide_app_navigation,omitempty"`
	RDPFloatingHosts           bool                    `json:"rdp_floating_hosts,omitempty"`
	RDPConfirmFiles            bool                    `json:"rdp_confirm_files,omitempty"`
	ExactSearch                bool                    `json:"exact_search,omitempty"`
	VerticalTabsAutoHide       bool                    `json:"vertical_tabs_auto_hide,omitempty"`
	VerticalTabsGrouping       bool                    `json:"vertical_tabs_grouping,omitempty"`
	VerticalTabsWidth          float32                 `json:"vertical_tabs_width,omitempty"`
	FullscreenBarAutoHide      bool                    `json:"desktop_fullscreen_bar_auto_hide,omitempty"`
	FullscreenBarDock          string                  `json:"desktop_fullscreen_bar_dock,omitempty"`
	FullscreenBarX             float64                 `json:"desktop_fullscreen_bar_x,omitempty"`
	FullscreenBarY             float64                 `json:"desktop_fullscreen_bar_y,omitempty"`
	NetworkProxy               string                  `json:"network_proxy,omitempty"`
	TerminalOption             string                  `json:"terminalOption,omitempty"`
	LocalShell                 string                  `json:"local_shell,omitempty"`
	LocalStartupCommands       map[string]string       `json:"local_startup_commands,omitempty"` // the line each shell types when it starts, by choice path; this computer's own
	LocalShellArgs             map[string]string       `json:"local_shell_args,omitempty"`       // the launch arguments of each shell program, by choice path; this computer's own
	LocalShellEnv              map[string]string       `json:"local_shell_env,omitempty"`        // the environment variables of each shell program, one NAME=value per line; this computer's own
	LocalCustomShells          []localCustomShell      `json:"local_custom_shells,omitempty"`    // the shells the user added by hand; this computer's own
	HiddenShells               []string                `json:"hidden_shells,omitempty"`
	LocalStart                 string                  `json:"local_start,omitempty"`
	LastLocalDirectory         string                  `json:"last_local_directory,omitempty"`
	SSHAgent                   string                  `json:"ssh_agent,omitempty"`
	SSHAgentPath               string                  `json:"ssh_agent_path,omitempty"`
	TerminalFontSize           int                     `json:"terminal_font_size,omitempty"`
	TerminalFontSizeBase       int                     `json:"terminal_font_size_base,omitempty"`
	TextScale                  string                  `json:"text_scale,omitempty"` // read only: before the size was kept in pixels
	InterfaceTextSize          int                     `json:"interface_text_size,omitempty"`
	InterfaceFont              string                  `json:"interface_font,omitempty"`
	InterfaceFontMain          int                     `json:"interface_font_main_weight,omitempty"`
	InterfaceFontBold          int                     `json:"interface_font_bold_weight,omitempty"`
	TerminalFontFace           string                  `json:"terminal_font_face,omitempty"`
	TerminalFontFamily         string                  `json:"terminal_font_family,omitempty"`
	TerminalFontMain           int                     `json:"terminal_font_main_weight,omitempty"`
	TerminalFontBold           int                     `json:"terminal_font_bold_weight,omitempty"`
	TerminalFontFallbacks      []string                `json:"terminal_font_fallbacks,omitempty"`
	TerminalFind               terminalFindPreferences `json:"terminal_find,omitzero"`
	TerminalFindHistory        []string                `json:"terminal_find_history,omitempty"`
	TerminalScrollback         int                     `json:"terminal_scrollback,omitempty"`
	ScrollbackUnlimited        bool                    `json:"terminal_scrollback_unlimited,omitempty"`
	WorkspaceMaxPanes          int                     `json:"workspace_max_panes,omitempty"`
	TerminalCursor             string                  `json:"terminal_cursor,omitempty"`
	TerminalCursorProgram      bool                    `json:"terminal_cursor_program,omitempty"`
	ConnectionTimeoutSeconds   int                     `json:"connection_timeout_seconds,omitempty"`
	DefaultSSHPort             int                     `json:"default_ssh_port,omitempty"`
	GlobalLoginCommand         string                  `json:"global_login_command,omitempty"`
	DefaultSSHUsername         string                  `json:"default_ssh_username,omitempty"`
	DefaultSSHPromptUsername   bool                    `json:"default_ssh_prompt_username,omitempty"`
	SSHSavePasswordByDefault   bool                    `json:"ssh_save_password_by_default,omitempty"`
	SSHAcceptNewHostKeys       bool                    `json:"ssh_accept_new_host_keys,omitempty"`
	DefaultSSHForwardX11       bool                    `json:"default_ssh_forward_x11,omitempty"`
	DefaultSSHAgentForward     bool                    `json:"default_ssh_agent_forward,omitempty"`
	DefaultSSHShareTabs        bool                    `json:"default_ssh_share_tabs,omitempty"`
	DefaultSSHNoHistory        bool                    `json:"default_ssh_no_history,omitempty"`
	DefaultSSHAutoRecord       bool                    `json:"default_ssh_auto_record,omitempty"`
	DefaultSSHIdleSeconds      int                     `json:"default_ssh_idle_seconds,omitempty"`
	ConnectionKeepAliveSeconds int                     `json:"connection_keepalive_seconds,omitempty"`
	// ConnectionKeepAliveOff records the user's "off" choice. The interval
	// above cannot: zero is dropped from the file, so it would be
	// indistinguishable from never having chosen, and a state file that says
	// nothing gets the default interval.
	ConnectionKeepAliveOff bool   `json:"connection_keepalive_off,omitempty"`
	ConnectionReconnect    string `json:"connection_reconnect,omitempty"`
	// ConnectionDebugLog enables the redacted SSH connection trace written to
	// the diagnostics log. It is device-local and off by default: a detailed
	// trace can be large and is only wanted while investigating a failure.
	ConnectionDebugLog bool `json:"connection_debug_log,omitempty"`
	// MonitorPanelAutoOpen shows the resource monitor beside a workspace when
	// its session connects. It is off by default, so no state written before
	// the choice existed starts sampling on its own.
	MonitorPanelAutoOpen bool `json:"monitor_panel_auto_open,omitempty"`
	// X11RemoteAccess is how far the built-in X11 server's TCP port reaches:
	// "off" (the default, no port), "local" (this computer only) or "lan"
	// (every interface). X11Display is the display number of that port: TCP
	// 6000+X11Display. Both belong to this computer and are not synced.
	X11RemoteAccess string `json:"x11_remote_access,omitempty"`
	// X11Server chooses the local X server for forwarded X11: "auto" (the
	// default, including unknown values), "builtin" or "external". It belongs
	// to this computer and is not synced, like X11RemoteAccess.
	X11Server  string `json:"x11_server,omitempty"`
	X11Display int    `json:"x11_display,omitempty"`
	// X11AllowedHosts are the addresses of other computers the user allowed to
	// connect to the built-in X server.
	X11AllowedHosts  []string `json:"x11_allowed_hosts,omitempty"`
	CloseOnEnd       string   `json:"close_on_end,omitempty"`
	RestoreConnect   string   `json:"restore_connect,omitempty"`
	ShareConnections string   `json:"share_connections,omitempty"`
	// StartupLocal and StartupHosts are what a launch opens: a local terminal,
	// and the saved hosts to connect, by their catalog ids.
	StartupLocal bool     `json:"startup_local,omitempty"`
	StartupShell string   `json:"startup_shell,omitempty"`
	StartupHosts []string `json:"startup_hosts,omitempty"`
	// StartupDisabled is the feature switch of what a launch opens, stored
	// negated so that a fresh install without this key has the feature on.
	StartupDisabled bool `json:"startup_disabled,omitempty"`
	// StartupReuse is the reuse switch: when on, connecting a host or opening
	// sessions at launch switches to an existing session in this window. It
	// is off by default, so a state without this key opens a separate session
	// each time; the older negated "startup_no_reuse" key is no longer read.
	StartupReuse                 bool         `json:"startup_reuse,omitempty"`
	TerminalClipboard            string       `json:"terminal_clipboard,omitempty"`
	TerminalCursorSteady         bool         `json:"terminal_cursor_steady,omitempty"`
	TerminalCursorThickness      string       `json:"terminal_cursor_thickness,omitempty"`
	TerminalCursorTrail          string       `json:"terminal_cursor_trail,omitempty"`
	TerminalCursorTrailDwellMS   int          `json:"terminal_cursor_trail_dwell_ms,omitempty"`
	TerminalCursorTrailThreshold int          `json:"terminal_cursor_trail_threshold,omitempty"`
	TerminalCursorTrailFastMS    int          `json:"terminal_cursor_trail_fast_ms,omitempty"`
	TerminalCursorTrailSlowMS    int          `json:"terminal_cursor_trail_slow_ms,omitempty"`
	TerminalBackspaceSelection   bool         `json:"terminal_backspace_selection,omitempty"`
	TerminalCopyOnSelect         bool         `json:"terminal_copy_on_select,omitempty"`
	TerminalShortcutPriority     bool         `json:"terminal_shortcut_priority,omitempty"`
	TerminalCtrlWCloseTab        bool         `json:"terminal_ctrl_w_close_tab,omitempty"`
	DesktopCommandCtrlOff        bool         `json:"desktop_command_ctrl_off,omitempty"`
	TerminalWordSeparators       string       `json:"terminal_word_separators,omitempty"`
	TerminalRightClickPaste      bool         `json:"terminal_right_click_paste,omitempty"`
	TerminalMiddleClickPasteOff  bool         `json:"terminal_middle_click_paste_off,omitempty"`
	TerminalCtrlVPasteOff        bool         `json:"terminal_ctrl_v_paste_off,omitempty"`
	TerminalCtrlCMode            string       `json:"terminal_ctrl_c_mode,omitempty"`
	TabTitleMode                 tabTitleMode `json:"tab_title_mode,omitempty"`
	TerminalTabTitle             bool         `json:"terminal_tab_title,omitempty"`
	TerminalShowLatency          bool         `json:"terminal_show_latency,omitempty"`
	TerminalToolbarPosition      string       `json:"terminal_toolbar_position,omitempty"`
	ToastPlacement               string       `json:"toast_position,omitempty"`
	TerminalToolbarSize          string       `json:"terminal_toolbar_size,omitempty"`
	TerminalBellOff              bool         `json:"terminal_bell_off,omitempty"`
	TerminalLigaturesOff         bool         `json:"terminal_ligatures_off,omitempty"`
	TerminalWheelZoomOff         bool         `json:"terminal_wheel_zoom_off,omitempty"`
	TerminalCommandBlocks        bool         `json:"terminal_command_blocks,omitempty"`
	TerminalSixelCompatMode      bool         `json:"terminal_sixel_compat_mode,omitempty"`
	ShellIntegrationOff          bool         `json:"shell_integration_off,omitempty"`
	TerminalPasteConfirmOff      bool         `json:"terminal_paste_confirm_off,omitempty"`
	TerminalPasteLineDelayMS     int          `json:"terminal_paste_line_delay_ms,omitempty"`
	TerminalInputClickOff        bool         `json:"terminal_input_click_off,omitempty"`
	TerminalLinkPlainClick       bool         `json:"terminal_link_plain_click,omitempty"`
	TerminalLinkDetectionOff     bool         `json:"terminal_link_detection_off,omitempty"`
	AIPanelWidth                 float32      `json:"ai_panel_width,omitempty"`
	AIComposerHeight             float32      `json:"ai_composer_height,omitempty"`
	MonitorPanelWidth            float32      `json:"monitor_panel_width,omitempty"`
	WindowX                      int          `json:"window_x,omitempty"`
	WindowY                      int          `json:"window_y,omitempty"`
	WindowWidth                  int          `json:"window_width,omitempty"`
	WindowHeight                 int          `json:"window_height,omitempty"`
	WindowMaximized              bool         `json:"window_maximized,omitempty"`
	TerminalScheme               string       `json:"terminal_scheme,omitempty"` // read only: before the scheme was kept per look
	TerminalSchemeDark           string       `json:"terminal_scheme_dark,omitempty"`
	TerminalSchemeLight          string       `json:"terminal_scheme_light,omitempty"`
	AppearanceFollowTerminal     bool         `json:"appearance_follow_terminal,omitempty"`
	AnimationsOff                bool         `json:"animations_off,omitempty"`
	TerminalPadding              string       `json:"terminal_padding,omitempty"`
	TerminalBottomRows           int          `json:"linux_ssh_bottom_rows,omitempty"` // Keep the original settings key for existing profiles.
	TerminalAlternateScrollback  bool         `json:"terminal_alternate_scrollback,omitempty"`
	TerminalKeepMargins          bool         `json:"terminal_keep_margins,omitempty"`
	TerminalGutter               string       `json:"terminal_gutter,omitempty"`
	TerminalGutterDate           bool         `json:"terminal_gutter_date,omitempty"`
	TerminalGutterMillis         bool         `json:"terminal_gutter_millis,omitempty"`
	TerminalWordWrapOff          bool         `json:"terminal_word_wrap_off,omitempty"`
	OutputSaveTime               bool         `json:"output_save_time,omitempty"`
	OutputLogTimestamp           string       `json:"output_log_timestamp,omitempty"`
	TerminalIntense              string       `json:"terminal_intense,omitempty"`
	TerminalLineHeight           string       `json:"terminal_line_height,omitempty"` // read only: written before the slider
	TerminalLineHeightPercent    int          `json:"terminal_line_height_percent,omitempty"`
	TerminalScrollbarSize        string       `json:"terminal_scrollbar_size,omitempty"`
	TerminalNotifications        string       `json:"terminal_notifications,omitempty"`
	TerminalPasteImage           string       `json:"terminal_paste_image,omitempty"`
	ContainerPreferBash          bool         `json:"container_prefer_bash,omitempty"` // legacy: read only for migration
	ContainerShellMode           string       `json:"container_shell_mode,omitempty"`
	ContainerShellCommand        string       `json:"container_shell_command,omitempty"`
	TerminalPasswordHint         string       `json:"terminal_password_hint,omitempty"`
	TerminalCloseConfirm         string       `json:"terminal_close_confirm,omitempty"`
	CloseWindowConfirm           string       `json:"close_window_confirm,omitempty"`
	CopyCredentialConfirm        string       `json:"copy_credential_confirm,omitempty"`
	SFTPParallel                 int          `json:"sftp_parallel,omitempty"`
	SFTPKeepTimes                string       `json:"sftp_keep_times,omitempty"`
	SFTPCompressFolders          bool         `json:"sftp_compress_folders,omitempty"`
	SFTPFollow                   string       `json:"sftp_follow,omitempty"`
	SFTPTerminalFollow           bool         `json:"sftp_terminal_follow,omitempty"`
	SFTPPathInput                bool         `json:"sftp_path_input,omitempty"`
	SFTPLocalDoubleClick         string       `json:"sftp_local_double_click,omitempty"`
	SFTPPanelAutoOpen            bool         `json:"sftp_panel_auto_open,omitempty"`
	SFTPClearCompleted           bool         `json:"sftp_clear_uploads,omitempty"`
	SFTPDownloadByHostDate       bool         `json:"sftp_download_by_host_date,omitempty"`
	SFTPTransferAutoOpenOff      bool         `json:"sftp_transfer_auto_open_off,omitempty"`
	SFTPPinnedTab                bool         `json:"sftp_pinned_tab,omitempty"`
	SFTPDirectoryTree            bool         `json:"sftp_directory_tree,omitempty"`
	SFTPRenameOnClick            bool         `json:"sftp_rename_on_click,omitempty"`
	SFTPHiddenOff                bool         `json:"sftp_hidden_off,omitempty"`
	SFTPLocalShowHidden          bool         `json:"sftp_local_show_hidden,omitempty"`
	// SFTPPanelSide is where a file of before the panels followed their tools
	// docked the files panel; it is read once, to put the files tools there.
	SFTPPanelSide string `json:"sftp_panel_side,omitempty"`
	// PanelDocks is the edge each side panel is docked to (ADR 0036). Its
	// presence, even empty, marks a file written by a build whose panels have
	// edges of their own; a file without it is migrated once (migratePanelDocks).
	PanelDocks              *savedPanelDocks    `json:"panel_docks,omitempty"`
	ModuleWindows           *savedModuleWindows `json:"module_windows,omitempty"`
	SFTPPanelWidth          float32             `json:"sftp_panel_width,omitempty"`
	SFTPDefaultSort         int                 `json:"sftp_default_sort,omitempty"`
	SFTPWindowOrder         string              `json:"sftp_window_order,omitempty"` // legacy: ignored
	SFTPOpenMode            string              `json:"sftp_open_mode,omitempty"`    // legacy: ignored
	SFTPWorkspace           *savedSFTPWorkspace `json:"sftp_workspace,omitempty"`
	FilePreviewMB           int                 `json:"file_preview_mb,omitempty"`
	EditorTabLimit          int                 `json:"editor_tab_limit,omitempty"`
	SFTPColumns             string              `json:"sftp_columns,omitempty"`
	SFTPDownloadDirectory   string              `json:"sftp_download_directory,omitempty"`
	TerminalReceiveQuiet    bool                `json:"terminal_receive_quiet,omitempty"` // terminal receives skip the offer dialog
	SZOverwrite             bool                `json:"sz_overwrite,omitempty"`
	SFTPDropRZOff           bool                `json:"sftp_drop_rz_off,omitempty"`
	SFTPTransferFilter      int                 `json:"sftp_transfer_filter,omitempty"`
	DefaultEditor           string              `json:"default_editor,omitempty"`             // Motty, system, VS Code, Zed or a custom executable
	DefaultEditorOpensFiles bool                `json:"default_editor_opens_files,omitempty"` // set once Default editor also chooses remote file opens
	CustomEditorPath        string              `json:"custom_editor_path,omitempty"`
	Toolbars                *savedToolbars      `json:"toolbars,omitempty"`
	UpdateCheck             string              `json:"update_check,omitempty"`
	UpdateAutoDownload      bool                `json:"update_auto_download,omitempty"`
	UpdateSource            string              `json:"update_source,omitempty"`
	CloseAction             string              `json:"close_action,omitempty"`
	KeepWindowsOnExit       string              `json:"keep_windows_on_exit,omitempty"`
	RelaunchAction          string              `json:"relaunch_action,omitempty"`
	TrayHintShown           bool                `json:"tray_hint_shown,omitempty"`
	TrayIconOff             bool                `json:"tray_icon_off,omitempty"`
	JMSHandlerPrevious      string              `json:"jms_handler_previous,omitempty"` // the handler jms:// had before Motty claimed it
	// The association jms:// had before a claim the system has not finished, and
	// the handler it named; see State.jmsHandlerPendingPrevious.
	JMSHandlerPending        string              `json:"jms_handler_pending,omitempty"`
	JMSHandlerPendingHandler string              `json:"jms_handler_pending_handler,omitempty"`
	UpdateSkipped            string              `json:"update_skipped,omitempty"`
	SFTPBookmarks            []savedBookmark     `json:"sftp_bookmarks,omitempty"`
	SFTPLocalBookmarks       []string            `json:"sftp_local_bookmarks,omitempty"`
	OutboundProxy            *savedOutboundProxy `json:"outbound_proxy,omitempty"`
	SSHBrowser               string              `json:"ssh_browser,omitempty"` // which Chromium-family browser the SSH tab opens
	// HighlightBuiltin is read from a file of before the presets were listed,
	// whose "off" turned all of them off at once; it is no longer written.
	HighlightBuiltin     string              `json:"highlight_builtin,omitempty"`
	HighlightOff         bool                `json:"highlight_off,omitempty"`
	Highlights           []savedHighlight    `json:"highlights,omitempty"`
	Snippets             []savedSnippet      `json:"snippets,omitempty"`
	SnippetGroups        []savedSnippetGroup `json:"snippet_groups,omitempty"`
	SnippetShortcuts     []savedSnippetKey   `json:"snippet_shortcuts,omitempty"` // read to move shortcuts kept before they were part of the snippet; no longer written
	Triggers             []*trigger.Rule     `json:"output_triggers,omitempty"`
	Autofill             []savedAutofill     `json:"autofill_rules,omitempty"`
	Credentials          []savedCredential   `json:"credentials,omitempty"`
	ProxyProfiles        []savedProxyProfile `json:"proxy_profiles,omitempty"`
	CommandHistory       bool                `json:"command_history,omitempty"`
	CommandSuggestOff    bool                `json:"command_suggest_off,omitempty"`
	CommandAcceptHintOff bool                `json:"command_accept_hint_off,omitempty"`
	CommandTabCycle      bool                `json:"command_tab_cycle,omitempty"`
	// A shared profile can only use the command reviewed on this device.
	ProxyCommandApprovals map[string]string          `json:"proxy_command_approvals,omitempty"`
	LoginSteps            map[string]savedLoginSteps `json:"login_steps,omitempty"`
	// Only the rules sync. Permission to answer automatically stays here.
	AutofillApprovals map[string]string `json:"autofill_approvals,omitempty"`
	// CommandCompletionMode is the completion mode as one value: "off", "list"
	// (automatic) or "inline". It is absent in a file written before the modes
	// were named; the two booleans are then read instead.
	CommandCompletionMode string               `json:"command_completion_mode,omitempty"`
	NoteSidebars          *savedNoteSidebars   `json:"note_sidebars,omitempty"`
	AssistantPanel        *savedAssistantPanel `json:"assistant_panel,omitempty"`
	NoteView              savedNoteView        `json:"notes_view,omitempty"`
	Notes                 []savedNote          `json:"notes,omitempty"`
	NoteFolders           []savedNoteFolder    `json:"note_folders,omitempty"`
	// AutoLog is opt-in, local to this installation and separate from the session journal.
	AutoLog autoLogSettings `json:"auto_output_log,omitzero"`
	// SessionLogsOff stops the local session journal. Unset means capture is on;
	// it belongs to this computer and is never synced.
	SessionLogsOff          bool                  `json:"session_logs_off,omitempty"`
	SessionLogsView         *savedSessionLogsView `json:"session_logs_view,omitempty"`
	CommandInlineSuggestOff bool                  `json:"command_inline_suggest_off,omitempty"`
	LocalProxyPort          int                   `json:"local_proxy_port,omitempty"`
	ShortcutVersion         int                   `json:"shortcut_version,omitempty"`
	// ShortcutDefaultsGeneration is the generation of default chords this
	// device last reconciled its table against. A build that changes a default
	// migrates the chords still holding the old one once, and records that it
	// did, so a chord the user later sets back to the old default stays put.
	ShortcutDefaultsGeneration int                  `json:"shortcut_defaults_generation,omitempty"`
	Shortcuts                  []savedShortcut      `json:"shortcuts,omitempty"`
	GlobalToggleShortcut       *savedGlobalShortcut `json:"global_toggle_shortcut,omitempty"`
	Workspace                  string               `json:"workspace,omitempty"`
	ActiveSession              int                  `json:"active_session,omitempty"`
	HostCatalogVersion         int                  `json:"host_catalog_version"`
	Hosts                      []savedHost          `json:"hosts"`
	HostGroups                 []savedHostGroup     `json:"host_groups,omitempty"`
	WorkspaceTemplates         []WorkspaceTemplate  `json:"workspace_templates,omitempty"`
	IdentityFiles              []string             `json:"identity_files,omitempty"`
	// Grants are device-local. Keep FTP grants separate so that a synced
	// protocol edit cannot turn a file-only grant into an SSH grant.
	// AgentHostMode supplies a default only for new SSH hosts.
	AgentHosts    []string       `json:"agent_hosts,omitempty"`
	AgentFTPHosts []string       `json:"agent_ftp_hosts,omitempty"`
	AgentHostMode string         `json:"agent_host_mode,omitempty"`
	Forwards      []savedForward `json:"forwards,omitempty"`
	// ForwardBindAddresses holds the listener address of forwards whose bind
	// is not loopback, by forward identity. Opening a listener to a network is
	// this computer's decision: a forward that arrives through sync keeps the
	// loopback default until someone chooses an address here.
	ForwardBindAddresses map[string]string   `json:"forward_bind_addresses,omitempty"`
	Proxies              []savedProxy        `json:"proxies,omitempty"`
	Sessions             []savedSession      `json:"sessions,omitempty"`
	Deck                 *layoutcore.DeckDTO `json:"deck,omitempty"`
	// An empty array distinguishes a new snapshot with no managed workspaces
	// from an older snapshot that never recorded workspace identity.
	WorkspaceLayouts []savedWorkspaceLayout `json:"workspace_layouts,omitzero"`
	Sync             *savedSync             `json:"sync,omitempty"`
	// SyncExcluded is this installation's selection of what cloud sync exchanges,
	// stored as the closed categories. It is device-local: it never becomes a
	// shared record, and a computer without it syncs everything.
	SyncExcluded []syncCategory `json:"sync_excluded,omitempty"`
	// SyncScopeGeneration is the sync-category split generation this
	// installation last reconciled SyncExcluded against. Device-local like
	// SyncExcluded.
	SyncScopeGeneration int `json:"sync_scope_generation,omitempty"`
	// SyncKeepVersions is how many replaced backups WebDAV and S3 keep on the
	// service. Like the sync account it belongs to this installation; unset
	// means versionKeep.
	SyncKeepVersions   int              `json:"sync_keep_versions,omitempty"`
	HostView           string           `json:"host_view,omitempty"`
	HostOrder          string           `json:"host_order,omitempty"`
	HiddenHostFields   []string         `json:"hidden_host_fields,omitempty"`
	HostColumnWidths   hostColumnWidths `json:"host_column_widths,omitzero"`
	HostColumnFits     hostColumnFits   `json:"host_column_fits,omitzero"`
	HostSideWidth      float32          `json:"host_side_width,omitempty"`
	HostTreeOpen       bool             `json:"host_tree_open,omitempty"`
	HostsPanelOpen     bool             `json:"hosts_panel_open,omitempty"`
	HostsPanelWidth    float32          `json:"hosts_panel_width,omitempty"`
	HostsPanelDetailed bool             `json:"hosts_panel_detailed,omitempty"`
	MuxPanelOpen       bool             `json:"mux_panel_open,omitempty"`
	MuxPanelWidth      float32          `json:"mux_panel_width,omitempty"`
	HistoryPanelOpen   bool             `json:"history_panel_open,omitempty"`
	HistoryPanelWidth  float32          `json:"history_panel_width,omitempty"`
	HistoryPanelAll    bool             `json:"history_panel_all,omitempty"`
	MuxKind            uint8            `json:"mux_kind,omitempty"`
	HiddenHostTags     []string         `json:"hidden_host_tags,omitempty"`
	// SettingsTabs is the sub-page last chosen in each settings category that has them.
	SettingsTabs           map[string]string `json:"settings_tabs,omitempty"`
	CustomHostTags         []string          `json:"custom_host_tags,omitempty"`
	HostPrivacy            bool              `json:"host_privacy,omitempty"`
	HostPrivacyShowName    bool              `json:"host_privacy_show_name,omitempty"`
	HostPrivacyShowAddress bool              `json:"host_privacy_show_address,omitempty"`
	HostPrivacyShowUser    bool              `json:"host_privacy_show_user,omitempty"`
	HostPrivacyShowNotes   bool              `json:"host_privacy_show_notes,omitempty"`
	Background             *savedBackground  `json:"background,omitempty"`
	// Provider collections are nil while the assistant's database is unread.
	AIProviders    *[]savedAIProvider `json:"ai_providers,omitempty"`
	AICLIProviders *[]savedAIProvider `json:"ai_cli_providers,omitempty"`

	// The command bar's own layout: whether it is hidden, whether it is docked
	// beside the terminals instead of under them, the snippet groups it filters
	// out (keyed by lowercased name; "" means ungrouped), and the order of its
	// chips. A fresh state shows every group in list order.
	ComposerPins  []string `json:"composer_pins,omitempty"`
	ComposerShown bool     `json:"composer_shown,omitempty"`
	CommandsShown bool     `json:"commands_shown,omitempty"`
	// CommandsSide is the sidebar dock; false is the bottom strip, which is
	// also what settings written before the sidebar mean.
	CommandsSide         bool              `json:"commands_side,omitempty"`
	CommandsSidebarLeft  bool              `json:"commands_sidebar_left,omitempty"`
	CommandsHostGroups   map[string]string `json:"commands_host_groups,omitempty"`
	CommandsHiddenGroups []string          `json:"commands_hidden_groups,omitempty"`
	// CommandsCollapsedGroups are the groups folded to their heading in the bar.
	CommandsCollapsedGroups []string `json:"commands_collapsed_groups,omitempty"`
	CommandsSort            string   `json:"commands_sort,omitempty"`
	// CommandsWidth is the width the sidebar was dragged to; zero is the default.
	CommandsWidth float32 `json:"commands_width,omitempty"`
	// CommandsRows is how many chip rows the bottom bar was dragged to; below
	// two is the single strip.
	CommandsRows int `json:"commands_rows,omitempty"`
}

type savedOutboundProxy struct {
	Kind    string `json:"kind"`
	Address string `json:"address,omitempty"`
	User    string `json:"user,omitempty"`
	Bypass  string `json:"bypass,omitempty"`
	// Unconfirmed is an imported proxy command not yet saved by the user (see
	// outboundProxy.unconfirmed).
	Unconfirmed bool `json:"unconfirmed,omitempty"`
}

// savedHighlight is a rule of the list. A preset is named by its ID and keeps
// an empty pattern while it is the shipped one, so a later version's better
// pattern reaches it; Order is its place in the list.
type savedHighlight struct {
	Name          string `json:"name,omitempty"`
	Preset        string `json:"preset,omitempty"`
	Pattern       string `json:"pattern"`
	Regex         bool   `json:"regex,omitempty"`
	CaseSensitive bool   `json:"case_sensitive,omitempty"`
	Color         string `json:"color"`
	Off           bool   `json:"off,omitempty"`
	Order         int    `json:"order,omitempty"`
}

type savedSnippet struct {
	RecordID   string `json:"-"` // stored as the configuration record key
	Name       string `json:"name"`
	Command    string `json:"command"`
	Note       string `json:"note,omitempty"`
	Run        bool   `json:"run,omitempty"`
	Background bool   `json:"background,omitempty"`
	Lines      bool   `json:"lines,omitempty"`
	BoundHost  string `json:"bound_host,omitempty"`
	NoBarHint  bool   `json:"no_bar_hint,omitempty"`
	Group      string `json:"group,omitempty"`
	Icon       string `json:"icon,omitempty"`
	Order      int    `json:"order,omitempty"`
	// Shortcut, ShortcutModifiers and ShortcutPrimary are the snippet's
	// shortcut. They travel with the snippet, so the key is named as every
	// platform names it and the primary modifier is recorded as "the primary
	// one" rather than as Command or Control: each computer binds its own.
	Shortcut          string `json:"shortcut,omitempty"`
	ShortcutModifiers uint8  `json:"shortcut_modifiers,omitempty"`
	ShortcutPrimary   bool   `json:"shortcut_primary,omitempty"`
}

// savedSnippetGroup is a snippet folder with what the snippets naming it cannot
// carry: its color, and whether the user made it, so an empty folder travels
// across devices with the snippets category. Color is set for every group, so a
// group the user did not make still has a record; Explicit is absent in a file
// written before colors existed, where every record was a folder the user made.
type savedSnippetGroup struct {
	Name     string `json:"name"`
	Color    string `json:"color,omitempty"`
	Explicit *bool  `json:"explicit,omitempty"`
}

// savedSnippetKey is the shortcut of the snippet of that name, as builds before
// the shortcut was part of the snippet record kept it on this device only. It
// is read so those shortcuts move into the snippet; it is no longer written.
type savedSnippetKey struct {
	Name      string `json:"name"`
	Key       string `json:"key"`
	Modifiers uint8  `json:"modifiers"`
}

type savedShortcut struct {
	Action    string `json:"action"`
	Key       string `json:"key"`
	Modifiers uint8  `json:"modifiers"`
}

type savedHost struct {
	Color   string   `json:"color,omitempty"`
	ID      string   `json:"id"`
	Label   string   `json:"label"`
	Group   string   `json:"group,omitempty"`
	Tags    []string `json:"tags,omitempty"`
	Notes   string   `json:"notes,omitempty"`
	Icon    string   `json:"icon,omitempty"`
	Address string   `json:"address"`
	User    string   `json:"user,omitempty"`
	Port    uint16   `json:"port,omitempty"`
	System  string   `json:"system,omitempty"`
	// ProbesAnswered and ProbesRefused are what connections learned about the
	// host, saved beside System rather than with how it is reached.
	ProbesAnswered bool `json:"probes_answered,omitempty"`
	ProbesRefused  bool `json:"probes_refused,omitempty"`
	savedTransport
}

type savedHostGroup struct {
	Name      string `json:"name"`
	Collapsed bool   `json:"collapsed,omitempty"`
	Explicit  bool   `json:"explicit,omitempty"`
	Pinned    bool   `json:"pinned,omitempty"`
	Order     int    `json:"order,omitempty"`
	HostGap   int    `json:"host_gap,omitempty"`
}

type savedForward struct {
	// ID is the number this forward is known by in a window. It is written so a
	// reload keeps it: a dialog open on a forward must not be re-pointed at
	// another one because the list around it changed. Zero means a record older
	// than this field, whose number is assigned when it is restored.
	ID              uint32 `json:"id,omitempty"`
	Label           string `json:"label"`
	Mode            string `json:"mode,omitempty"`
	HostLabel       string `json:"host_label"`
	HostAddress     string `json:"host_address"`
	HostUser        string `json:"host_user,omitempty"`
	HostPort        uint16 `json:"host_port"`
	LocalPort       uint16 `json:"local_port"`
	DestinationHost string `json:"destination_host,omitempty"`
	DestinationPort uint16 `json:"destination_port,omitempty"`
	// Resume makes the forward wait through an automatic reconnect and start
	// again. It is off unless chosen, so a forward saved before it existed
	// stops on a lost connection as it always did.
	Resume bool `json:"resume,omitempty"`
	// AutoStart starts the forward when a tab connects to its host.
	AutoStart bool `json:"auto_start,omitempty"`
	// ViaShell and Relay carry each connection through a relay program run in a
	// shell on the host, for a server that refuses forwarded channels. Both are
	// absent unless chosen.
	ViaShell bool   `json:"via_shell,omitempty"`
	Relay    string `json:"relay_command,omitempty"`
}

type savedProxy struct {
	// ID is the number this route is known by in a window, written for the same
	// reason as savedForward.ID. Zero means a record older than this field.
	ID uint32 `json:"id,omitempty"`
	// TargetID and JumpID are the catalog IDs of the two hosts. The addresses
	// are written too, for a build that predates them and for a route saved
	// without them; they cannot tell apart hosts that share a destination.
	TargetID         string `json:"target_id,omitempty"`
	JumpID           string `json:"jump_id,omitempty"`
	TargetAddress    string `json:"target_address"`
	TargetUser       string `json:"target_user,omitempty"`
	TargetPort       uint16 `json:"target_port"`
	JumpAddress      string `json:"jump_address"`
	JumpUser         string `json:"jump_user,omitempty"`
	JumpPort         uint16 `json:"jump_port"`
	Stopped          bool   `json:"stopped,omitempty"`
	ViaShell         bool   `json:"via_shell,omitempty"`
	RelayCommand     string `json:"relay_command,omitempty"`
	RelayUnconfirmed bool   `json:"relay_unconfirmed,omitempty"`
}

type savedSession struct {
	CustomTitle      *bool            `json:"custom_title,omitempty"`
	WorkspaceCommand WorkspaceCommand `json:"workspace_command,omitzero"`
	Label            string           `json:"label,omitempty"`
	// Mention is the session's unique @ name; absent in older files and then
	// derived from Label when the session is restored.
	Mention   string `json:"mention,omitempty"`
	Address   string `json:"address"`
	User      string `json:"user,omitempty"`
	Port      uint16 `json:"port,omitempty"`
	System    string `json:"system,omitempty"`
	SavedHost bool   `json:"saved_host,omitempty"`
	// CatalogID is the saved host this tab was opened on. It is what finds the
	// host again, because several hosts may share one address (a bastion host
	// with a target behind it each); a tab saved before it existed is found by its
	// destination.
	CatalogID string `json:"catalog_id,omitempty"`
	// QuickConnect marks a target typed into the search box or the new-tab
	// picker (Host.quickConnect); a link's or a launcher's target is not one.
	QuickConnect bool `json:"quick_connect,omitempty"`
	// Local marks a shell on this computer: it has no address to dial.
	Local bool `json:"local,omitempty"`
	// LocalDirectory is the local shell's last trusted directory.
	LocalDirectory string `json:"local_directory,omitempty"`
	// RemoteDirectory is the remote shell's last trusted directory, which the
	// next integrated shell starts in.
	RemoteDirectory string `json:"remote_directory,omitempty"`
	// LocalShell is the shell this local tab was opened with; empty follows the default.
	LocalShell string `json:"local_shell,omitempty"`
	// MuxName is the multiplexer session a tab the multiplexer panel opened
	// is attached to, of program MuxProgram (muxsession.Kind.Program). Such a
	// session outlives the app on its host, so the restored tab attaches to
	// it again. MuxSource is the 1-based position in the saved tabs of the
	// tab it was opened from, whose connection it borrows, or 0.
	MuxName    string `json:"mux_name,omitempty"`
	MuxProgram string `json:"mux_program,omitempty"`
	MuxSource  int    `json:"mux_source,omitempty"`
	savedTransport
}

// persisted reports whether the tab is saved with the workspace: a tab of its
// own shell, or one attached to a named multiplexer session that can be
// attached to again. Other command tabs (a container's shell) end with the
// app.
func (session *Session) persisted() bool {
	return session.containerCommand == "" || session.muxName != ""
}

// muxKindOfProgram reads a saved MuxProgram.
func muxKindOfProgram(program string) (muxsession.Kind, bool) {
	for _, kind := range muxsession.Kinds {
		if kind.Program() == program {
			return kind, true
		}
	}
	return 0, false
}

const maxRestoredSessions = 32

// loadOutcome says what loadState found.
type loadOutcome uint8

const (
	// loadOK is a file that was read, or no file yet: a first run.
	loadOK loadOutcome = iota
	// loadUnreadable is a damaged file. It was set aside and the app starts empty.
	loadUnreadable
	// loadTooNew is a file written by a newer build. It is left exactly as it is,
	// and nothing may be saved over it: an older build cannot tell what the newer
	// one put in it, and dropping that would lose the user's data.
	loadTooNew
	// loadBusy means the store is held locked by another process. The file is
	// left untouched, nothing may save over it, and the user can retry.
	loadBusy
)

// loadReport carries the details of a file that was not simply loaded.
type loadReport struct {
	outcome loadOutcome
	// kept is where an unreadable file was set aside.
	kept string
	// found is the format versions of a file that is too new, and supported the
	// ones this build reads, as "state.catalog.shortcuts".
	found, supported string
	// err is the underlying lock error for loadBusy.
	err error
	// workspaceErr is a damaged development workspace. It is local to that
	// record, so the shared database and release workspace remain usable.
	workspaceErr error
}

// describe says how the file was read, for the diagnostics report.
func (report loadReport) describe() string {
	switch report.outcome {
	case loadTooNew:
		return "newer than this build (" + report.found + ", supports " + report.supported + ")"
	case loadUnreadable:
		return "unreadable, set aside"
	case loadBusy:
		return "busy or locked"
	}
	if report.workspaceErr != nil {
		return "read, development workspace reset"
	}
	return "read"
}

// formatVersions names the three schema versions a state file carries.
func formatVersions(state, catalog, shortcuts int) string {
	return fmt.Sprintf("%d.%d.%d", state, catalog, shortcuts)
}

// loadState reads the saved state from the store at path and closes it again.
// A missing file is a normal first run. A store from a newer build is reported
// as loadTooNew and not touched. A file that cannot be understood is set aside
// under a name that does not replace an earlier one, and reported as
// loadUnreadable so the user can recover it.
func loadState(path string) (savedState, loadReport, error) {
	store, saved, _, report, err := openConfig(path, 1)
	if store != nil {
		store.Close()
	}
	return saved, report, err
}

// setAside renames an unreadable file to path.corrupt, or path.corrupt.2 and so
// on when an earlier one is there: a second damaged file must not replace the
// first, which may hold what the second lost.
func setAside(path string) (string, error) {
	kept := path + ".corrupt"
	for number := 2; ; number++ {
		if _, err := os.Lstat(kept); errors.Is(err, fs.ErrNotExist) {
			break
		}
		kept = fmt.Sprintf("%s.corrupt.%d", path, number)
	}
	return kept, os.Rename(path, kept)
}

// Snapshot the committed database through SQLite. A direct read could
// both copy a partial transaction and release this process's writer lock.
// Never replace a useful backup with an empty catalog.
func backupState(path string, store *configstore.Store, saved savedState) {
	if store == nil || len(saved.Hosts) == 0 || browserPlatform() {
		return
	}
	data, err := store.Snapshot()
	if err != nil {
		return
	}
	_ = writeFileAtomic(path+".bak", data)
}

// checkSavedState rejects a decoded state whose versions this build does not read.
func checkSavedState(state *savedState) error {
	if state.Version != stateFileVersion {
		return fmt.Errorf("unsupported state version %d", state.Version)
	}
	if state.HostCatalogVersion != hostCatalogSchemaVersion {
		return fmt.Errorf("unsupported host catalog version %d", state.HostCatalogVersion)
	}
	if state.ShortcutVersion != shortcutSchemaVersion {
		return fmt.Errorf("unsupported shortcut version %d", state.ShortcutVersion)
	}
	return nil
}

// saveState makes the store at path hold exactly state, and closes it again.
func saveState(path string, state savedState) error {
	store, _, base, report, err := openConfig(path, 1)
	if err != nil {
		return err
	}
	if store == nil {
		return fmt.Errorf("%s is newer than this build (%s, this one reads %s)", path, report.found, report.supported)
	}
	defer store.Close()
	_, err = writeConfig(store, base, nil, state)
	return err
}

// writeFileAtomic replaces path with data through a temporary file and a rename,
// so a crash leaves either the old file or the new one, never half of one.
func writeFileAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".state-*.tmp")
	if err != nil {
		return err
	}
	temporary := file.Name()
	_, writeErr := file.Write(data)
	closeErr := file.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		os.Remove(temporary)
		return err
	}
	if err := os.Chmod(temporary, 0o600); err != nil {
		os.Remove(temporary)
		return err
	}
	if err := os.Rename(temporary, path); err != nil {
		os.Remove(temporary)
		return err
	}
	return nil
}

// Only the persistence path may share this partition with the previous
// immutable snapshot. Compare the serialized projection, including order,
// so edits through import, sync and independent windows need no dirty flag.
func (state *State) snapshotHosts(previous []savedHost) ([]savedHost, map[string]savedLoginSteps) {
	var steps map[string]savedLoginSteps
	hosts := previous
	shared := previous != nil && len(previous) == len(state.hosts)
	if !shared {
		hosts = make([]savedHost, len(state.hosts))
	}
	for i, host := range state.hosts {
		if host.loginSteps.key() != "" {
			if steps == nil {
				steps = make(map[string]savedLoginSteps)
			}
			steps[host.CatalogID] = host.loginSteps
		}
		next := savedHost{
			ID: host.CatalogID, Label: host.Label, Group: host.Group, Notes: host.Notes, Icon: host.Icon.String(), Color: host.Color,
			Address: host.Address, User: host.User, Port: host.Port, System: host.System.String(),
			ProbesAnswered: host.ProbesAnswered,
			ProbesRefused:  host.ProbesRefused,
			savedTransport: host.transport(),
		}
		if shared {
			next.Tags = previous[i].Tags
			if sameHostTags(host.Tags, next.Tags) && sameSavedHost(previous[i], next) {
				continue
			}
			hosts = make([]savedHost, len(state.hosts))
			copy(hosts, previous[:i])
			shared = false
		}
		next.Tags = splitHostTags(host)
		next.RemoteLogPaths = slices.Clone(next.RemoteLogPaths)
		if next.Effects != nil {
			effects := *next.Effects
			next.Effects = &effects
		}
		hosts[i] = next
	}
	return hosts, steps
}

func sameHostTags(tags string, saved []string) bool {
	if tags == "" {
		return len(saved) == 0
	}
	for tag := range strings.SplitSeq(tags, ", ") {
		if len(saved) == 0 || tag != saved[0] {
			return false
		}
		saved = saved[1:]
	}
	return len(saved) == 0
}

// snapshot is the state as it should be saved right now.
func (state *State) snapshot() savedState { return state.snapshotWithHosts(nil) }

func (state *State) snapshotWithHosts(previousHosts []savedHost) savedState {
	return state.snapshotForSave(savedCatalog{hosts: previousHosts}, false)
}

func (state *State) snapshotForSave(previous savedCatalog, navigation bool) savedState {
	state.flushNoteDraft()
	savedAgent, savedAgentPath := state.sshAgent.saved()
	saved := savedState{
		MonitorPanels:                state.dashboard.panelDefinitions(),
		MonitorActive:                state.dashboard.active,
		Version:                      stateFileVersion,
		Language:                     state.savedLanguage(),
		Theme:                        state.appearanceMode.saved(),
		ApplicationTheme:             state.applicationTheme.snapshot(),
		CustomSchemes:                state.savedCustomSchemes(),
		IconColor:                    state.iconColor.saved(),
		LogoSize:                     state.logoSize.saved(),
		Corners:                      state.cornerStyle.saved(),
		WindowButtons:                state.windowButtons.saved(),
		TerminalTransparency:         int(state.terminalTransparency.Value),
		TerminalBlur:                 int(state.terminalBlur.Value),
		BackgroundOutputAlerts:       state.backgroundOutputAlerts,
		TabOrientation:               state.tabOrientation.String(),
		HorizontalTabWidth:           state.horizontalTabWidth,
		HorizontalTabWidthMode:       state.horizontalTabWidthMode.String(),
		TabDoubleClick:               state.tabDoubleClick.String(),
		TabHoverDelayMS:              state.tabHoverDelayMS,
		TabNumbers:                   state.tabNumbers,
		TabIconsHidden:               state.tabIconsHidden,
		TabIPSuffix:                  state.tabIPSuffix,
		NumberDuplicateTabs:          state.numberDuplicateTabs,
		HiddenNav:                    state.hiddenNav.savedKeys(),
		NavOrder:                     state.navOrderKeys(),
		TerminalOnly:                 state.terminalOnly,
		HideAppNavigation:            state.appNavigation.hide,
		RDPFloatingHosts:             state.rdpFloatingHosts,
		RDPConfirmFiles:              state.rdpConfirmFiles,
		ExactSearch:                  state.exactSearch,
		VerticalTabsAutoHide:         state.verticalTabs.autoHide,
		VerticalTabsGrouping:         state.verticalTabs.grouping,
		VerticalTabsWidth:            state.verticalTabs.width,
		FullscreenBarAutoHide:        state.desktopBar.autoHide,
		FullscreenBarDock:            state.desktopBar.dock.String(),
		FullscreenBarX:               float64(state.desktopBar.at.X),
		FullscreenBarY:               float64(state.desktopBar.at.Y),
		NetworkProxy:                 state.networkProxy.String(),
		SSHBrowser:                   string(state.sshBrowser),
		TerminalOption:               state.terminalOption.String(),
		LocalShell:                   state.localShell,
		LocalStartupCommands:         maps.Clone(state.localStartupCommands),
		LocalShellArgs:               maps.Clone(state.localShellArgs),
		LocalShellEnv:                maps.Clone(state.localShellEnv),
		LocalCustomShells:            slices.Clone(state.localCustomShells),
		HiddenShells:                 slices.Clone(state.hiddenShells),
		LocalStart:                   state.localStart.String(),
		LastLocalDirectory:           state.lastLocalDirectory,
		RecentConnectSort:            state.recentConnectSort,
		LocalShellsExpanded:          state.localShellsExpanded,
		RecentConnections:            maps.Clone(state.recentConnections),
		SFTPLastDirectories:          cloneSFTPLastDirectories(state.sftpLastDirs),
		SSHAgent:                     savedAgent,
		SSHAgentPath:                 savedAgentPath,
		TerminalFontSize:             int(state.terminalFontSize),
		TerminalFontSizeBase:         int(state.terminalFontSizeBase),
		InterfaceTextSize:            int(state.interfaceTextSize),
		InterfaceFont:                state.uiFont.family,
		InterfaceFontMain:            state.uiFont.main,
		InterfaceFontBold:            state.uiFont.bold,
		TerminalFontFace:             terminalFontFaceString(state.fonts.classic),
		TerminalFontFamily:           state.fonts.family,
		TerminalFontMain:             state.fonts.main,
		TerminalFontBold:             state.fonts.bold,
		TerminalFontFallbacks:        slices.Clone(state.fonts.fallbacks),
		TerminalFind:                 state.terminalFindPrefs,
		TerminalFindHistory:          slices.Clone(state.terminalFindHistory),
		TerminalScrollback:           state.terminalScrollback,
		ScrollbackUnlimited:          state.terminalScrollbackUnlimited,
		WorkspaceMaxPanes:            state.workspaceMaxPanes,
		TerminalCursor:               state.terminalCursorStyle.String(),
		TerminalCursorProgram:        state.terminalCursorProgram,
		ConnectionTimeoutSeconds:     int(state.connectionTimeout / time.Second),
		DefaultSSHPort:               state.defaultSSHPort,
		GlobalLoginCommand:           state.globalLoginCommand,
		DefaultSSHUsername:           state.defaultSSHUsername,
		DefaultSSHPromptUsername:     state.sshPromptUsername,
		SSHSavePasswordByDefault:     state.sshSavePasswordByDefault,
		SSHAcceptNewHostKeys:         state.acceptNewHostKeys,
		DefaultSSHForwardX11:         state.sshHostDefaults.forwardX11,
		DefaultSSHAgentForward:       state.sshHostDefaults.agentForward,
		DefaultSSHShareTabs:          state.sshHostDefaults.shareTabs,
		DefaultSSHNoHistory:          state.sshHostDefaults.noHistory,
		DefaultSSHAutoRecord:         state.sshHostDefaults.autoRecord,
		DefaultSSHIdleSeconds:        int(state.sshHostDefaults.idleKeepAlive.duration() / time.Second),
		ConnectionKeepAliveSeconds:   int(state.connectionKeepAlive / time.Second),
		ConnectionKeepAliveOff:       state.connectionKeepAlive == 0,
		ConnectionReconnect:          state.connectionReconnect.String(),
		ConnectionDebugLog:           state.sshDebugLogEnabled(),
		MonitorPanelAutoOpen:         state.monitorPanelAutoOpen,
		X11RemoteAccess:              state.x11RemoteMode.String(),
		X11Server:                    state.x11Server.String(),
		X11Display:                   state.x11Display,
		X11AllowedHosts:              slices.Clone(state.x11AllowedHosts),
		CloseOnEnd:                   state.closeOnEnd.saved(),
		RestoreConnect:               state.restoreConnect.String(),
		ShareConnections:             state.shareConnections.String(),
		StartupLocal:                 state.startupLocal,
		StartupShell:                 state.startupShell,
		StartupHosts:                 slices.Clone(state.startupHosts),
		StartupDisabled:              !state.startupEnabled,
		StartupReuse:                 state.startupReuse,
		TerminalClipboard:            state.terminalClipboard.String(),
		TerminalCursorSteady:         state.terminalCursorSteady,
		TerminalCursorThickness:      state.terminalCursorThickness.String(),
		TerminalCursorTrail:          state.terminalCursorTrail.String(),
		TerminalCursorTrailDwellMS:   normalizeCursorTrailDwellMS(int(state.terminalCursorTrailDwell.Value)),
		TerminalCursorTrailThreshold: normalizeCursorTrailThreshold(int(state.terminalCursorTrailThreshold.Value)),
		TerminalCursorTrailFastMS:    normalizeCursorTrailFastMS(int(state.terminalCursorTrailFast.Value)),
		TerminalCursorTrailSlowMS:    normalizeCursorTrailSlowMS(int(state.terminalCursorTrailSlow.Value), normalizeCursorTrailFastMS(int(state.terminalCursorTrailFast.Value))),
		TerminalBackspaceSelection:   state.terminalBackspaceSelection,
		TerminalCopyOnSelect:         state.terminalCopyOnSelect,
		TerminalShortcutPriority:     state.terminalShortcutPriority,
		TerminalCtrlWCloseTab:        state.terminalCtrlWCloseTab,
		DesktopCommandCtrlOff:        state.desktopCommandCtrlOff,
		TerminalWordSeparators:       state.terminalWordSeparators,
		TerminalRightClickPaste:      state.terminalRightClickPaste,
		TerminalMiddleClickPasteOff:  state.terminalMiddleClickPasteOff,
		TerminalCtrlVPasteOff:        state.terminalCtrlVPasteOff,
		TerminalCtrlCMode:            string(state.terminalCtrlCMode),
		TabTitleMode:                 state.tabTitleMode,
		TerminalShowLatency:          state.terminalShowLatency,
		TerminalToolbarPosition:      state.terminalToolbarPosition.String(),
		TerminalToolbarSize:          state.terminalToolbarSize.String(),
		ToastPlacement:               state.toastPlacement.String(),
		TerminalBellOff:              state.terminalBellOff,
		TerminalLigaturesOff:         state.terminalLigaturesOff,
		TerminalWheelZoomOff:         state.terminalWheelZoomOff,
		TerminalCommandBlocks:        state.terminalCommandBlocks,
		TerminalSixelCompatMode:      state.terminalSixelCompatMode,
		ShellIntegrationOff:          state.shellIntegrationOff,
		TerminalPasteConfirmOff:      state.pasteConfirmOff,
		TerminalPasteLineDelayMS:     state.pasteLineDelayMS,
		TerminalInputClickOff:        state.terminalInputClickOff,
		TerminalLinkPlainClick:       state.terminalLinkPlainClick,
		TerminalLinkDetectionOff:     state.terminalLinkDetectionOff,
		AIPanelWidth:                 state.ai.panelWidth,
		AIComposerHeight:             state.ai.composerHeight,
		MonitorPanelWidth:            state.monitorWidth,
		TerminalSchemeDark:           state.terminalSchemes[appearanceDark],
		TerminalSchemeLight:          state.terminalSchemes[appearanceLight],
		AppearanceFollowTerminal:     state.appearanceFollowTerminal,
		AnimationsOff:                state.animationsOff,
		TerminalPadding:              state.terminalPad.String(),
		TerminalBottomRows:           state.terminalBottomRows,
		TerminalAlternateScrollback:  state.terminalAlternateScrollback,
		TerminalKeepMargins:          state.terminalKeepMargins,
		TerminalGutter:               state.terminalGutter.String(),
		TerminalGutterDate:           state.terminalGutterDate,
		TerminalGutterMillis:         state.terminalGutterMillis,
		TerminalWordWrapOff:          state.terminalWordWrapOff,
		OutputSaveTime:               state.outputSaveTime,
		AutoLog:                      state.autoLog.forStorage(state.options.PortableRoot),
		OutputLogTimestamp:           string(state.outputLogTimestamp),
		TerminalIntense:              state.terminalIntense.String(),
		TerminalLineHeightPercent:    int(state.terminalLineHeight.Value),
		TerminalScrollbarSize:        state.terminalScrollbarSize.String(),
		TerminalNotifications:        string(state.notificationMode),
		TerminalPasteImage:           notifyString(state.pasteImageOff),
		ContainerShellMode:           state.containerShellMode.String(),
		ContainerShellCommand:        state.containerShellCommand,
		TerminalPasswordHint:         notifyString(state.passwordHintOff),
		TerminalCloseConfirm:         notifyString(state.closeConfirmOff),
		CloseWindowConfirm:           notifyString(state.closeWindowConfirmOff),
		CopyCredentialConfirm:        notifyString(state.copyCredentialConfirmOff),
		CommandHistory:               state.history.on,
		CommandSuggestOff:            state.history.suggestOff,
		CommandCompletionMode:        state.completionMode().persistName(),
		CommandAcceptHintOff:         state.history.acceptHintOff,
		CommandTabCycle:              state.history.tabCycle,
		SessionLogsOff:               state.sessionLogsOff,
		SessionLogsView:              state.snapshotSessionLogsView(),
		CommandInlineSuggestOff:      state.history.inlineOff,
		SFTPParallel:                 state.sftpParallel,
		SFTPKeepTimes:                notifyString(state.sftpKeepTimesOff),
		SFTPCompressFolders:          state.sftpCompressFolders,
		SFTPFollow:                   notifyString(state.sftpFollowOff),
		SFTPTerminalFollow:           state.sftpTerminalFollow,
		SFTPPathInput:                state.sftpPathInput,
		SFTPLocalDoubleClick:         state.sftpLocalDoubleClick,
		SFTPPanelAutoOpen:            state.sftpPanelAutoOpen,
		SFTPClearCompleted:           state.sftpClearCompleted,
		SFTPTransferAutoOpenOff:      state.sftpTransferAutoOpenOff,
		SFTPPinnedTab:                state.sftpPinnedTab,
		SFTPDirectoryTree:            state.sftpDirectoryTree,
		SFTPRenameOnClick:            state.sftpRenameOnClick,
		// Stored negated so a state written before the choice was remembered
		// keeps the server pane's default of showing dotfiles.
		SFTPHiddenOff:              !state.sftpShowHidden,
		SFTPLocalShowHidden:        state.sftpLocalShowHidden,
		SFTPPanelWidth:             state.sftpPanelWidth,
		SFTPDefaultSort:            state.sftpDefaultSort,
		SFTPWorkspace:              state.savedSFTPWorkspace(),
		FilePreviewMB:              state.filePreviewMB,
		EditorTabLimit:             state.editorTabLimit,
		SFTPColumns:                state.sftpColumns.String(),
		SFTPDownloadDirectory:      savedSFTPDownloadDirectory(state.sftpDownloadDirectory),
		TerminalReceiveQuiet:       state.terminalReceiveQuiet && state.sftpDownloadDirectory != "",
		SZOverwrite:                state.szOverwrite,
		SFTPDropRZOff:              state.sftpDropRZOff,
		SFTPDownloadByHostDate:     state.sftpDownloadByHostDate,
		SFTPTransferFilter:         state.transfers.filter,
		DefaultEditor:              persistDefaultEditor(state.defaultEditor),
		DefaultEditorOpensFiles:    state.defaultEditorOpensFiles,
		CustomEditorPath:           state.customEditorPath,
		Toolbars:                   state.toolbars.sharedSnapshot(state.terminalToolbarPosition, state.terminalToolbarSize),
		UpdateCheck:                updateCheckString(state.updateAtStart),
		UpdateAutoDownload:         state.updateAutoDownload,
		UpdateSource:               state.update.source.String(),
		CloseAction:                state.closeAction.String(),
		KeepWindowsOnExit:          state.keepWindows.String(),
		RelaunchAction:             state.relaunchAction.String(),
		TrayHintShown:              state.trayHintShown,
		TrayIconOff:                state.trayIconOff,
		JMSHandlerPrevious:         state.jmsHandlerPrevious,
		JMSHandlerPending:          state.jmsHandlerPendingPrevious,
		JMSHandlerPendingHandler:   state.jmsHandlerPendingHandler,
		UpdateSkipped:              state.update.skipped,
		ShortcutVersion:            shortcutSchemaVersion,
		ShortcutDefaultsGeneration: shortcutDefaultsGeneration,
		Shortcuts:                  make([]savedShortcut, 0, shortcutActionCount-1),
		GlobalToggleShortcut:       state.savedGlobalToggleShortcut(),
		Workspace:                  state.workspaceName(),
		HostCatalogVersion:         hostCatalogSchemaVersion,
		HostGroups:                 make([]savedHostGroup, 0, len(state.hostGroups)),
		IdentityFiles:              make([]string, 0, len(state.identities)),
		Forwards:                   make([]savedForward, 0, len(state.forwards)),
		Proxies:                    make([]savedProxy, 0, len(state.proxies)),
		Sessions:                   make([]savedSession, 0, len(state.sessions)),
	}
	saved.saveWorkspaceTemplates(state.templates)
	if state.localProxyPortSet {
		saved.LocalProxyPort = int(state.localProxyPort)
	}
	state.saveWindowPlacement(&saved)
	saved.HighlightOff = state.highlighting.off
	saved.Highlights = state.savedHighlightRules()
	state.saveAutofillRules(&saved)
	saved.Triggers = state.savedTriggers()
	saved.Credentials = state.savedCredentials()
	state.saveProxyProfiles(&saved)
	saved.NoteView = state.savedNotesView()
	saved.NoteSidebars = state.savedNoteSidebars()
	saved.AssistantPanel = state.savedAssistantPanel()
	saved.Notes = append([]savedNote(nil), state.notes.list...)
	saved.NoteFolders = slices.Clone(state.notes.folders)
	for i := range saved.Notes {
		n := &saved.Notes[i]
		n.Tags = slices.Clone(n.Tags)
		n.Ancestors = slices.Clone(n.Ancestors)
		if n.Link != nil {
			link := *n.Link
			n.Link = &link
		}
	}
	for i := range saved.NoteFolders {
		if l := saved.NoteFolders[i].Link; l != nil {
			link := *l
			link.Hidden = slices.Clone(l.Hidden)
			saved.NoteFolders[i].Link = &link
		}
	}
	for index, entry := range state.snippets.list {
		saved.Snippets = append(saved.Snippets, entry.saved(index))
	}
	for _, group := range state.snippets.groups {
		explicit := slices.ContainsFunc(state.snippets.customGroups, func(custom string) bool { return sameSnippetGroup(custom, group) })
		saved.SnippetGroups = append(saved.SnippetGroups, savedSnippetGroup{
			Name: group, Color: state.snippets.groupColor(group), Explicit: &explicit,
		})
	}
	saved.ComposerShown = state.commands.composer.open
	saved.ComposerPins = slices.Clone(state.commands.pins.ids)
	saved.CommandsShown = state.commands.shown
	saved.CommandsSide = state.commands.placement == commandsPlacementSide
	saved.CommandsSidebarLeft = state.commands.sidebarLeft
	saved.CommandsSort = state.commands.sort.String()
	for id, group := range state.commands.hostGroups {
		if _, ok := state.hostByCatalogID(id); ok {
			if saved.CommandsHostGroups == nil {
				saved.CommandsHostGroups = make(map[string]string)
			}
			saved.CommandsHostGroups[id] = group
		}
	}
	saved.CommandsWidth = state.commands.width
	saved.CommandsRows = state.commands.rows
	for key, hidden := range state.commands.hiddenGroups {
		if hidden {
			saved.CommandsHiddenGroups = append(saved.CommandsHiddenGroups, key)
		}
	}
	slices.Sort(saved.CommandsHiddenGroups)
	for key, collapsed := range state.commands.collapsedGroups {
		if collapsed {
			saved.CommandsCollapsedGroups = append(saved.CommandsCollapsedGroups, key)
		}
	}
	// The map's order is random; a stable list keeps the saved file from
	// changing when nothing did.
	slices.Sort(saved.CommandsCollapsedGroups)
	if state.proxy.kind != sshconn.ProxyNone || state.proxy.bypass != "" {
		saved.OutboundProxy = &savedOutboundProxy{
			Kind: proxyKindString(state.proxy.kind), Address: state.proxy.address, User: state.proxy.user, Bypass: state.proxy.bypass,
		}
	}
	for action := shortcutAction(1); action < shortcutActionCount; action++ {
		chord := state.shortcuts.chords.Chord(action)
		saved.Shortcuts = append(saved.Shortcuts, savedShortcut{
			Action: action.String(), Key: chord.Name(), Modifiers: uint8(chord.Modifiers),
		})
	}
	saved.AgentHostMode = state.agentHostMode.saved()
	if navigation && previous.hosts != nil && len(state.hosts) == len(previous.hosts) {
		saved.Hosts, saved.LoginSteps = previous.hosts, previous.steps
	} else {
		saved.Hosts, saved.LoginSteps = state.snapshotHosts(previous.hosts)
	}
	// A host that is gone takes its opening with it: a host added later at the
	// same address must not come back already open to agents.
	if len(state.agentHosts) > 0 {
		agentHostIDs := make(map[string]struct{}, len(state.hosts))
		for _, host := range state.hosts {
			if host.supportsAgent() {
				agentHostIDs[host.CatalogID] = struct{}{}
			}
		}
		for id := range state.agentHosts {
			if _, ok := agentHostIDs[id]; !ok {
				delete(state.agentHosts, id)
			}
		}
		for _, host := range state.hosts {
			if !state.agentHosts[host.CatalogID] {
				continue
			}
			if host.Protocol == protocolFTP {
				saved.AgentFTPHosts = append(saved.AgentFTPHosts, host.CatalogID)
			} else {
				saved.AgentHosts = append(saved.AgentHosts, host.CatalogID)
			}
		}
	}
	for _, bookmark := range state.sftpBookmarks {
		saved.SFTPBookmarks = append(saved.SFTPBookmarks, savedBookmark{Host: bookmark.host, Path: bookmark.path, Name: bookmark.name, Local: bookmark.local, Shared: bookmark.shared, Sync: bookmark.sync})
	}
	saved.SFTPLocalBookmarks = slices.Clone(state.sftpLocalBookmarks)
	// The unnamed bucket has no group record. A startup migration can save
	// before refreshHostGroups rebuilds it from the hosts.
	if state.commandPalette.connectGroupExpanded(connectPickerUngroupedGroupKey) {
		saved.ConnectExpandedGroups = append(saved.ConnectExpandedGroups, "")
	}
	for _, group := range state.hostGroups {
		if group.Name != "" && state.commandPalette.connectGroupExpanded(group.Name) {
			saved.ConnectExpandedGroups = append(saved.ConnectExpandedGroups, group.Name)
		}
		saved.HostGroups = append(saved.HostGroups, savedHostGroup{Name: group.Name, Collapsed: !group.Expanded, Explicit: group.Explicit, Pinned: group.Pinned, Order: group.Order, HostGap: group.HostGap})
	}
	for _, identity := range state.identities {
		if !identity.Stored { // those live in the vault
			saved.IdentityFiles = append(saved.IdentityFiles, identity.Path)
		}
	}
	for _, forward := range state.forwards {
		saved.Forwards = append(saved.Forwards, savedForwardOf(forward))
		if address := bindAddressForSave(strings.TrimSpace(forward.BindAddress)); address != "" {
			if saved.ForwardBindAddresses == nil {
				saved.ForwardBindAddresses = make(map[string]string)
			}
			saved.ForwardBindAddresses[forwardBindKey(forward)] = address
		}
	}
	for _, route := range state.proxies {
		target, targetOK := state.hostByID(route.TargetID)
		jump, jumpOK := state.hostByID(route.JumpID)
		if !targetOK || !jumpOK {
			continue
		}
		saved.Proxies = append(saved.Proxies, savedProxy{
			ID: route.ID, TargetID: target.CatalogID, JumpID: jump.CatalogID, TargetAddress: target.Address, TargetUser: target.User, TargetPort: target.Port,
			JumpAddress: jump.Address, JumpUser: jump.User, JumpPort: jump.Port, Stopped: route.Stopped,
			ViaShell: route.ViaShell, RelayCommand: route.Relay,
			RelayUnconfirmed: route.ViaShell && route.RelayUnconfirmed,
		})
	}
	// The position each saved tab gets, so a multiplexer tab can name the tab
	// it was opened from wherever that one stands.
	savedPosition := make(map[uint32]int, len(state.sessions))
	for index := range state.sessions {
		if session := &state.sessions[index]; session.persisted() {
			savedPosition[session.ID] = len(savedPosition) + 1
		}
	}
	for index := range state.sessions {
		session := &state.sessions[index]
		if !session.persisted() {
			continue
		}
		var entry savedSession
		if session.HostID == localHostID {
			entry = savedSession{CustomTitle: savedCustomSessionTitle(session.customTitle), Label: session.Title, Mention: session.Mention, Local: true, LocalDirectory: session.localDirectory, LocalShell: session.host.localShell}
		} else {
			entry = savedSession{
				CustomTitle: savedCustomSessionTitle(session.customTitle), Label: session.Title, Mention: session.Mention, Address: session.host.Address, User: session.host.User,
				Port: session.host.Port, System: session.host.System.String(), SavedHost: session.HostID != 0, QuickConnect: session.HostID == 0 && session.host.quickConnect,
				CatalogID: session.savedCatalogID(), RemoteDirectory: session.startDirectory, LocalDirectory: session.localDirectory,
				WorkspaceCommand: session.workspaceCommand,
				savedTransport:   session.host.transport(),
			}
		}
		if session.host.PromptUsername {
			entry.User = ""
		}
		entry.RemoteLogPaths = slices.Clone(entry.RemoteLogPaths)
		if entry.Effects != nil {
			effects := *entry.Effects
			entry.Effects = &effects
		}
		if session.muxName != "" {
			entry.MuxName, entry.MuxProgram, entry.MuxSource = session.muxName, session.muxKind.Program(), savedPosition[session.muxSource]
			entry.WorkspaceCommand = WorkspaceCommand{}
		}
		saved.Sessions = append(saved.Sessions, entry)
		if session.ID == state.activeSessionID {
			saved.ActiveSession = len(saved.Sessions)
		}
	}
	saved.AIProviders = state.savedAIProviders()
	saved.AICLIProviders = state.savedAICLIProviders()
	saved.Sync = state.savedSyncValue()
	saved.SyncExcluded = state.syncScope.excludedCopy()
	saved.SyncScopeGeneration = max(state.syncScopeGen, syncScopeGeneration)
	saved.SyncKeepVersions = state.syncKeepVersions
	saved.HostView = state.hostView.saved()
	saved.HostOrder = state.hostOrder.saved()
	saved.HiddenHostFields = state.hostFields.hidden()
	saved.HostColumnWidths = state.hostList.columns.chosen
	saved.HostColumnFits = hostColumnFits(state.hostList.columns.fitted)
	saved.HostSideWidth = state.hostSide.width
	saved.HostTreeOpen = state.hostSide.open
	saved.HostsPanelOpen = state.hostsPanel.open
	saved.HostsPanelWidth = state.hostsPanel.width
	saved.HostsPanelDetailed = state.hostsPanel.detailed
	saved.PanelDocks = state.savedPanelDocks()
	saved.ModuleWindows = state.savedModuleWindows()
	saved.MuxPanelOpen, saved.MuxPanelWidth, saved.MuxKind = state.mux.open, state.mux.width, uint8(state.mux.kind)
	saved.HistoryPanelOpen, saved.HistoryPanelWidth, saved.HistoryPanelAll = state.history.panel.open, state.history.panel.width, state.history.panel.all
	saved.HiddenHostTags = slices.Clone(state.hiddenHostTags)
	saved.SettingsTabs = state.savedSettingsTabs()
	saved.CustomHostTags = slices.Clone(state.customHostTags)
	saved.HostPrivacy = state.hostPrivacy.enabled
	saved.HostPrivacyShowName = !state.hostPrivacy.maskName
	saved.HostPrivacyShowAddress = !state.hostPrivacy.maskAddress
	saved.HostPrivacyShowUser = !state.hostPrivacy.maskUser
	saved.HostPrivacyShowNotes = !state.hostPrivacy.maskNotes
	if state.pendingSSHDebugLog != nil {
		saved.ConnectionDebugLog = *state.pendingSSHDebugLog
	}
	saved.Background = state.savedBackgroundValue()
	if len(state.workspaceTabs) > 0 {
		deck := state.savedWorkspaceDeck()
		saved.Deck = &deck
	}
	saved.WorkspaceLayouts = state.savedWorkspaceLayouts()
	return saved
}

// save persists the state. Callers that need to distinguish a write from a
// skipped save use saveResult.
func (state *State) save() { state.saveChanges(false) }

// Navigation cannot edit a host. Reuse the last immutable catalog, including
// edits still in the writer's inbox. A catalog refresh discards this cache.
func (state *State) saveNavigation() { state.saveChanges(true) }

func (state *State) saveChanges(navigation bool) {
	if !state.asyncSaves() || state.saveRefused() || state.persist.applying {
		_ = state.saveWithResult()
		return
	}
	state.queueSave(state.snapshotForSave(state.persist.catalog, navigation))
}

// saveResult reports whether the snapshot reached the store.
func (state *State) saveResult() bool {
	return state.saveWithResult() == nil
}

// saveWithResult reports why a snapshot did not reach the store, so a caller
// that staged something beside it can put that back.
func (state *State) saveWithResult() error {
	return state.saveWithResultMode(true)
}

// saveWithResultMode reports whether the snapshot reached the store. A failure
// is reported in the status line instead of interrupting what the user is
// doing; a state that started from a file of a newer build never saves, so that
// file stays as it is and the notice comes back on each change. flushSync is
// false for a caller that schedules the sync itself.
func (state *State) saveWithResultMode(flushSync bool) (saveErr error) {
	return state.saveWithResultModeRecovery(flushSync, true, true)
}

// saveWithResultWithoutRefresh is for a save made while another store holds a
// lock that must not be re-entered. Neither a conflict nor the other windows'
// reload happens here: both are returned to the caller, which runs them after
// that lock is released. A caller that saved this way calls configurationSaved
// itself once the lock is gone.
func (state *State) saveWithResultWithoutRefresh() (saveErr error) {
	return state.saveWithResultModeRecovery(false, false, false)
}

func (state *State) saveWithResultModeRecovery(flushSync, refreshConflict, notify bool, expected ...configstore.Key) (saveErr error) {
	return state.saveWithResultModeRecoveryKinds(flushSync, refreshConflict, notify, nil, expected...)
}

// saveWithResultModeRecoveryKinds saves a snapshot only if every listed record
// kind still matches the state this window loaded. Batch key and identity
// removal use it so a host reference another window added cannot race deletion.
func (state *State) saveWithResultModeRecoveryKinds(flushSync, refreshConflict, notify bool, expectedKinds []string, expected ...configstore.Key) (saveErr error) {
	if state.appAccessBlocked() {
		return errAppLocked
	}
	state.settleSaves()
	previous := state.status
	switch {
	case state.saveBlocked:
		if state.modal == modalNone {
			state.modal = modalStateNotice
		}
		switch {
		case state.stateNotice.busy:
			saveErr = configstore.ErrBusy
		case state.stateNotice.openError != "":
			saveErr = errors.New(state.stateNotice.openError)
		default:
			saveErr = errors.New("configuration was written by a newer build")
		}
	case !state.hasStore() || state.pauseSave > 0:
		saveErr = errors.New("configuration store is unavailable")
	default:
		snapshot := state.snapshotWithHosts(state.lastSaved().Hosts)
		result := state.persisted.commitGuarded(snapshot, expectedKinds, expected...)
		state.persist.catalog = savedCatalog{snapshot.Hosts, snapshot.LoginSteps}
		saveErr = state.finishCommit(result, flushSync, notify)
		if refreshConflict && len(expected) == 0 {
			saveErr = state.recoverConflict(saveErr, previous, flushSync, notify)
		}
	}
	state.afterSave(saveErr, flushSync, state.snippets.inline.saveSeq)
	return saveErr
}

func (state *State) afterSave(saveErr error, flushSync bool, snippet uint64) {
	if !state.hasStore() || state.pauseSave > 0 {
		return
	}
	if saveErr == nil {
		if snippet == state.snippets.inline.saveSeq {
			state.stopInlineSnippetSave()
		}
		if flushSync {
			state.sshSyncFlush()
		}
	}
	// A successful snapshot saves the previously refused records, even if
	// an editor has since started a new IME composition. A newer build's
	// write guard, on the other hand, fails before drafts can be flushed.
	if saveErr != nil && (state.noteRecordsChanged() || state.saveBlocked && state.hasUnsavedNotes()) {
		if state.notes.saveDetail == "" {
			state.logNoteSaveFailure(saveErr)
		}
		state.notes.saveDetail = saveErr.Error()
	} else {
		state.notes.saveDetail = ""
	}
}

func (state *State) recoverConflict(err error, previous string, flushSync, notify bool) error {
	if !errors.Is(err, configstore.ErrConflict) || state.saveRetrying {
		return err
	}
	// Another window changed what this save was built on. Read the shared records
	// from the store again, then lay the shared records this window changed since
	// that base over them, so neither window's edit is dropped. Device-local
	// changes — open sessions, settings, the time just recorded — still go in,
	// so a window that read the store a moment ago is not refused until it
	// restarts.
	previousBase := state.base()
	beforeSync := state.sync
	desired := state.snapshot()
	desiredEntries, _, _, splitErr := splitState(desired, previousBase, state.persisted.defaults)
	if splitErr != nil {
		return splitErr
	}
	state.saveRetrying = true
	reloadErr := state.refreshShared()
	state.saveRetrying = false
	if reloadErr != nil {
		return err
	}
	if _, local, err := state.store().Load(); err == nil {
		state.base().local = local[localKey]
	}
	snapshot := state.snapshot()
	entries, local, window, err := splitState(snapshot, state.base(), state.persisted.defaults)
	if err != nil {
		return err
	}
	entries, err = rebaseEntriesWithOpaque(entries, previousBase, desiredEntries, state.base().opaque)
	if err != nil {
		state.status = fmt.Sprintf(state.messages.StatusSaveFailedFmt, err)
		return err
	}
	localValues, err := routeLocalState(state.base(), local)
	if err != nil {
		return err
	}
	localValues.windowName, localValues.window = state.base().windowName, window
	shared, err := writeEntries(state.store(), state.base(), entries, localValues)
	if err != nil {
		state.status = fmt.Sprintf(state.messages.StatusSaveFailedFmt, err)
		return err
	}
	// Read the merged records back so this window shows both its own change and
	// the other window's.
	keepCredentialsFresh := func() bool {
		return !beforeSync.staleCredentials && state.sync.sameRevision(beforeSync)
	}
	if reloadErr := state.refreshShared(); reloadErr != nil {
		// writeEntries already committed entries and advanced state.base() to
		// match them; apply those committed records in memory so syncScope and
		// shared state cannot stay behind state.base() if the post-commit read
		// fails (for example, ErrBusy on a shared store).
		_ = state.applySharedEntries(entries, false)
		if keepCredentialsFresh() {
			state.sync.staleCredentials = false
		}
		state.status = fmt.Sprintf(state.messages.StatusSaveFailedFmt, reloadErr)
		return reloadErr
	}
	if keepCredentialsFresh() {
		state.sync.staleCredentials = false
	}
	snapshot = state.snapshot()
	// This save replaced the store the other windows were built on, so the ones
	// showing configuration it changed have to read it back, exactly as a save
	// that did not have to retry does.
	if notify {
		state.configurationSaved(changedSavedFields(*state.lastSaved(), snapshot), shared, flushSync)
	}
	state.recordSaved(snapshot)
	state.status = previous
	return nil
}

// commit has exclusive ownership of p. It never reads the live window.
func (p *persisted) commit(snapshot savedState, expected ...configstore.Key) saveOutcome {
	return p.commitGuarded(snapshot, nil, expected...)
}

// commitGuarded lets deletion transactions compare whole reference collections
// and their changes in one store commit.
func (p *persisted) commitGuarded(snapshot savedState, expectedKinds []string, expected ...configstore.Key) saveOutcome {
	changes := changedSavedFields(p.last, snapshot)
	if p.has && len(changes) == 0 && len(expected) == 0 && len(expectedKinds) == 0 {
		return saveOutcome{}
	}
	var shared, handled bool
	var err error
	if p.has && len(expected) == 0 && len(expectedKinds) == 0 {
		shared, handled, err = writeChangedFieldsGuarded(p.store, p.base, p.defaults, changes, expectedKinds)
	}
	if !handled {
		shared, err = writeConfigGuarded(p.store, p.base, p.defaults, snapshot, expectedKinds, expected...)
	}
	if err != nil {
		return saveOutcome{err: err}
	}
	p.last, p.has = snapshot, true
	return saveOutcome{wrote: true, shared: shared, stored: p.base.stored, changes: changes}
}

func (state *State) finishCommit(result saveOutcome, flushSync, notify bool) error {
	if result.err != nil {
		state.status = fmt.Sprintf(state.messages.StatusSaveFailedFmt, result.err)
		return result.err
	}
	if notify && result.wrote {
		state.notifySaved(result.changes, result.shared, result.stored, flushSync)
	}
	return nil
}

// configurationSaved starts the sync a shared change asks for and, when the save
// put configuration in the store that the other windows of the process show
// too, tells them to read it. A save that only moved this window's own tabs
// leaves them alone, and so does one that found the store already holding it.
func (state *State) configurationSaved(changes []savedFieldChange, shared, flushSync bool) {
	state.notifySaved(changes, shared, state.base().stored, flushSync)
}

func (state *State) notifySaved(changes []savedFieldChange, shared, stored, flushSync bool) {
	if shared && flushSync {
		state.scheduleSync()
	}
	if state.options.Group != nil && stored && changesConfiguration(changes) {
		state.options.Group.settingsChanged(state)
	}
}

// restore applies a loaded state at start: its settings and catalog, then the
// sessions and the layout it left open.
func (state *State) restore(saved savedState) {
	state.restoring = true
	defer func() { state.restoring = false }()
	state.restoreSettings(saved)
	// The sub-pages last chosen are where this window opens its categories; a
	// reload for another window's change leaves the ones this window shows.
	state.restoreSettingsTabs(saved.SettingsTabs)
	// A build that changed a default chord migrates the bindings still holding
	// the old one, once. It runs here rather than in restoreSettings because only
	// a start writes back: another window's change, and a reload, must leave the
	// table as it is. The chords a snippet already holds keep their owner, and a
	// table with nothing saved has no stale default to migrate — its defaults are
	// this build's already, so a first run writes nothing.
	staleDefaults := saved.ShortcutDefaultsGeneration < shortcutDefaultsGeneration && len(saved.Shortcuts) > 0
	opaqueSyncScope := false
	if state.persisted.base != nil {
		_, opaqueGen := state.persisted.base.opaque[syncScopeGenerationKey]
		_, opaqueExcluded := state.persisted.base.opaque[syncExcludedKey]
		opaqueSyncScope = opaqueGen || opaqueExcluded
	}
	staleSyncScope := !opaqueSyncScope && saved.SyncScopeGeneration < syncScopeGeneration && len(saved.SyncExcluded) > 0
	if staleDefaults {
		state.shortcuts.migrateChangedDefaults(func(chord keymap.Chord) bool {
			return state.snippetNamed(chord) != ""
		})
	}
	if state.stopAppearanceWatch == nil {
		state.stopAppearanceWatch = state.options.WatchSystemAppearance(state.systemAppearanceChanged)
	}
	sourceSessions := state.restoreSessions(saved.Sessions, saved.ActiveSession)
	state.restoreWorkspaceDeck(saved.Deck, sourceSessions)
	state.restoreWorkspaceLayouts(saved.WorkspaceLayouts)
	state.syncAllWorkspaceAutoTitles()
	state.rebuildTabOptions()
	state.restoreWorkspace(saved.Workspace)
	state.restoreSFTPWorkspace(saved.SFTPWorkspace)
	state.restoreNoteSidebars(saved.NoteSidebars, saved.NoteView.Panel)
	state.restoreAssistantPanel(saved.AssistantPanel)
	migratedPanels := state.migratePanelDocks(saved)
	if state.mergedHosts || staleDefaults || staleSyncScope || migratedPanels || saved.Theme == "terminal" {
		// Persist startup migrations so the next start need not repeat them.
		state.save()
	}
}

// restoreSettings applies the settings and the catalogs of a saved state, and
// can be called again to replace them.
func (state *State) restoreSettings(saved savedState) {
	previousBottomRows := state.terminalBottomRows
	previousKeepMargins := state.terminalKeepMargins
	state.restoreLocal(saved)
	state.restoreShared(saved)
	// Restore the global toggle shortcut after both local and shared tables are
	// loaded so an upgrade from a file without this key leaves any existing
	// in-app or snippet binding intact if it already uses the default chord.
	state.restoreGlobalToggleShortcut(saved.GlobalToggleShortcut)
	state.restoreBackground(saved.Background)
	// The cursor shape and whether a program may change it reach the terminals
	// this window already has, not only the ones opened later.
	state.applyTerminalCursorStyle()
	// restoreShared replaced the hosts: lookups by ID need the new places.
	state.indexHosts()
	if previousBottomRows != state.terminalBottomRows || previousKeepMargins != state.terminalKeepMargins {
		state.fitTerminals()
	}
	state.applyX11RemoteAccess()
}

// reloadSettings makes this window show the configuration the store now holds,
// after another window of the process changed it. The windows of one process
// share one store, so a save is already there; this is the other half, the
// window that did not save. What belongs to this window alone — the tabs it has
// open, the deck they fill, the workspace they are in — is left as it is, and
// nothing is written back.
func (state *State) reloadSettings() error {
	entries, local, err := state.store().Load()
	if err != nil {
		return err
	}
	development := append([]byte(nil), state.base().development...)
	saved, base, err := joinState(entries, local[localKey])
	if err != nil {
		return err
	}
	base.development = development
	// What this window has open is its own: reading the settings back must not
	// lose the record its next save patches.
	base.windowName, base.window = state.base().windowName, state.base().window
	if saved.AIProviders == nil && state.recordedProviders(kindAIProvider) > 0 {
		saved.AIProviders = &[]savedAIProvider{} // all it had recorded are gone
	}
	if saved.AICLIProviders == nil && state.recordedProviders(kindAICLIProvider) > 0 {
		saved.AICLIProviders = &[]savedAIProvider{}
	}
	language := state.language
	state.setBase(base)
	state.restoreSettings(saved)
	// The next save compares against the base just read: the change is already
	// in the store, and writing it back would only hand it round again.
	state.forgetSaved()
	state.hostDataChanged()
	if state.language != language {
		state.refreshLanguageViews()
	} else {
		state.rebuildTabOptions()
	}
	// A font chosen in the other window is one this window has not asked the
	// platform about yet.
	state.validateTerminalFont()
	state.validateInterfaceFont()
	return nil
}

// restoreLocal applies what belongs to this computer: the language and look, the
// fonts, what it does at start, the keys it has, the cloud account, the picture.
func (state *State) restoreLocal(saved savedState) {
	state.restoreNotesView(saved.NoteView)
	state.notes.selected = saved.NoteView.Selected
	state.notes.folder = saved.NoteView.Folder
	state.restoreDashboard(saved.MonitorPanels, saved.MonitorActive)
	state.backgroundOutputAlerts = saved.BackgroundOutputAlerts
	state.setTabOrientation(tabOrientationFromString(saved.TabOrientation))
	state.setHorizontalTabWidth(saved.HorizontalTabWidth)
	state.setHorizontalTabWidthMode(horizontalTabWidthModeFromString(saved.HorizontalTabWidthMode))
	state.tabDoubleClick = tabDoubleClickFromString(saved.TabDoubleClick)
	if delay := normalizeTabHoverDelay(saved.TabHoverDelayMS); state.tabHoverDelayMS != delay {
		state.tabHoverDelayMS = delay
		state.tabHover = windowTabHover{}
	}
	state.setTabNumbers(saved.TabNumbers)
	state.tabIconsHidden = saved.TabIconsHidden
	state.hiddenNav = hiddenNavPages(saved.HiddenNav)
	state.setNavOrder(saved.NavOrder)
	state.setTerminalOnly(saved.TerminalOnly)
	if state.appNavigation.hide != saved.HideAppNavigation {
		state.appNavigation = appNavigationState{hide: saved.HideAppNavigation}
	}
	state.rdpFloatingHosts = saved.RDPFloatingHosts
	state.rdpConfirmFiles = saved.RDPConfirmFiles
	if state.exactSearch != saved.ExactSearch {
		state.exactSearch = saved.ExactSearch
		state.applySearchMode()
	} else {
		state.hostSearchGroups.setExact(state.exactSearch)
		state.hostsPanel.groups.setExact(state.exactSearch)
		state.commandPalette.filtered = false
	}
	state.setVerticalTabsAutoHide(saved.VerticalTabsAutoHide)
	state.setVerticalTabsGrouping(saved.VerticalTabsGrouping)
	state.setVerticalTabsWidth(saved.VerticalTabsWidth)
	state.restoreSFTPLocalFavorites(saved.SFTPLocalBookmarks)
	state.terminalFindPrefs = saved.TerminalFind.normalized()
	state.terminalFindHistory = cleanFindHistory(saved.TerminalFindHistory)
	state.localShell = saved.LocalShell
	state.localStartupCommands = cleanLocalStartupCommands(saved.LocalStartupCommands)
	state.localShellArgs = cleanLocalShellArgs(saved.LocalShellArgs)
	state.localShellEnv = cleanLocalShellEnv(saved.LocalShellEnv)
	state.localCustomShells = cleanLocalCustomShells(saved.LocalCustomShells)
	if state.localShellMenu.loaded {
		state.rebuildLocalShellMenu()
	}
	state.hiddenShells = cleanShellPaths(saved.HiddenShells)
	state.recentConnectSort = saved.RecentConnectSort
	state.localShellsExpanded = saved.LocalShellsExpanded
	state.commandPalette.connectExpanded = make(map[string]bool, len(saved.ConnectExpandedGroups))
	for _, name := range saved.ConnectExpandedGroups {
		state.commandPalette.connectExpanded[connectPickerTreeGroupKey(name)] = true
	}
	state.recentConnections = maps.Clone(saved.RecentConnections)
	state.sftpLastDirs = cleanSFTPLastDirectories(saved.SFTPLastDirectories)
	state.applyAutoLog(saved.AutoLog.resolved(state.options.PortableRoot))
	state.sessionLogsOff = saved.SessionLogsOff
	state.restoreSessionLogsView(saved.SessionLogsView)
	state.localProxyPort = defaultLocalProxyPort
	state.localProxyPortSet = false
	if saved.LocalProxyPort >= 1 && saved.LocalProxyPort <= 65535 {
		state.localProxyPort = uint16(saved.LocalProxyPort)
		state.localProxyPortSet = true
	}
	// A value this build does not know stays unknown rather than becoming
	// another editor. An empty value from before Motty was a choice becomes
	// Motty so upgrading does not start opening remote files externally.
	state.restoreDefaultEditor(saved)
	state.sshAgent = agentChoiceFromSaved(saved.SSHAgent, saved.SSHAgentPath)
	state.networkProxy = networkProxyModeFromString(saved.NetworkProxy)
	state.sshBrowser = sshbrowser.ParseFamily(saved.SSHBrowser)
	state.restoreWindowAppearance(saved)
	state.terminalTransparency.Value = float32(min(max(saved.TerminalTransparency, 0), 100))
	state.terminalBlur.Value = float32(min(max(saved.TerminalBlur, 0), 100))
	state.setTerminalFontSize(float32(saved.TerminalFontSize))
	if saved.TerminalFontSizeBase > 0 {
		state.terminalFontSizeBase = normalizeTerminalFontSize(float32(saved.TerminalFontSizeBase))
	} else {
		state.terminalFontSizeBase = state.terminalFontSize
	}
	state.fonts.family, state.fonts.classic = "", terminalFontFaceFromString(saved.TerminalFontFace) == gfx.MonoClassic
	if family := strings.TrimSpace(saved.TerminalFontFamily); family != "" && gfx.MonoFamily(family) != gfx.MonoSystem {
		state.fonts.family, state.fonts.classic = family, false
	}
	state.fonts.main, state.fonts.bold = saved.TerminalFontMain, saved.TerminalFontBold
	// Kept as saved, whatever this computer has installed: a copy carried to another
	// computer comes back with the choice it was given.
	state.fonts.fallbacks = cleanFallbackFonts(saved.TerminalFontFallbacks, state.fonts.family)
	state.applyTerminalFace()
	state.restoreConnect = restoreConnectPolicyFromString(saved.RestoreConnect)
	state.localStart = localStartPolicyFromString(saved.LocalStart)
	state.lastLocalDirectory = ""
	if validLocalDirectory(saved.LastLocalDirectory) {
		state.lastLocalDirectory = filepath.Clean(saved.LastLocalDirectory)
	}
	state.shareConnections = shareConnectionsPolicyFromString(saved.ShareConnections)
	state.startupLocal = saved.StartupLocal
	state.startupShell = saved.StartupShell
	state.startupHosts = cleanStartupHosts(saved.StartupHosts)
	state.startupEnabled = !saved.StartupDisabled
	state.startupReuse = saved.StartupReuse
	state.ai.panelWidth = saved.AIPanelWidth
	if saved.AIComposerHeight > 0 {
		state.ai.composerHeight = saved.AIComposerHeight
	}
	if saved.MonitorPanelWidth >= layoutcore.MinMonitorWidth && saved.MonitorPanelWidth <= layoutcore.MaxMonitorWidth {
		state.monitorWidth = saved.MonitorPanelWidth
	}
	if saved.SFTPPanelWidth >= layoutcore.MinContextWidth && saved.SFTPPanelWidth <= layoutcore.MaxContextWidth {
		state.sftpPanelWidth = saved.SFTPPanelWidth
	}
	state.restoreIdentities(saved.IdentityFiles)
	state.agentHosts = saved.agentPermissions()
	state.agentHostMode = agentHostModeFromSaved(saved.AgentHostMode)
	state.restoreDeviceSettings(saved)
	state.hostView = hostViewFromString(saved.HostView)
	if saved.HostSideWidth >= hostSideMinWidth && saved.HostSideWidth <= hostSideMaxWidth {
		state.hostSide.width = saved.HostSideWidth
	}
	state.hostSide.open = saved.HostTreeOpen
	state.hostsPanel.open, state.hostsPanel.stale = saved.HostsPanelOpen, true
	state.hostsPanel.detailed = saved.HostsPanelDetailed
	if saved.HostsPanelWidth >= hostsPanelMinWidth && saved.HostsPanelWidth <= hostsPanelMaxWidth {
		state.hostsPanel.width = saved.HostsPanelWidth
	}
	state.restorePanelDocks(saved.PanelDocks)
	state.restoreModuleWindows(saved.ModuleWindows)
	state.mux.open = saved.MuxPanelOpen
	if saved.HistoryPanelWidth >= historyPanelMinWidth && saved.HistoryPanelWidth <= historyPanelMaxWidth {
		state.history.panel.width = saved.HistoryPanelWidth
	}
	state.history.panel.open = saved.HistoryPanelOpen
	state.history.panel.all = saved.HistoryPanelAll
	state.history.panel.stale = true
	if saved.MuxPanelWidth >= muxPanelMinWidth && saved.MuxPanelWidth <= muxPanelMaxWidth {
		state.mux.width = saved.MuxPanelWidth
	}
	if int(saved.MuxKind) < len(muxsession.Kinds) {
		state.mux.kind = muxsession.Kind(saved.MuxKind)
	}
	state.hostPrivacy.enabled = saved.HostPrivacy
	state.hostPrivacy.maskName = !saved.HostPrivacyShowName
	state.hostPrivacy.maskAddress = !saved.HostPrivacyShowAddress
	state.hostPrivacy.maskUser = !saved.HostPrivacyShowUser
	state.hostPrivacy.maskNotes = !saved.HostPrivacyShowNotes
	if !state.profileDeferred {
		state.restoreWindowPlacement(saved)
	}
}

func (state *State) saveWindowPlacement(saved *savedState) {
	if frame, ok := state.savedWindowFrame(); ok {
		saved.WindowX = int(math.Round(float64(frame.X)))
		saved.WindowY = int(math.Round(float64(frame.Y)))
		saved.WindowWidth = int(math.Round(float64(frame.Width)))
		saved.WindowHeight = int(math.Round(float64(frame.Height)))
	}
	saved.WindowMaximized = state.savedWindowMaximized()
}

func (state *State) restoreWindowPlacement(saved savedState) {
	if saved.WindowWidth > 0 && saved.WindowHeight > 0 {
		state.restoreWindowFrame(gfx.Rect{
			X: float32(saved.WindowX), Y: float32(saved.WindowY),
			Width: float32(saved.WindowWidth), Height: float32(saved.WindowHeight),
		})
	}
	state.restoreWindowMaximized(saved.WindowMaximized)
}

// restoreShared applies what every computer of the user shares: the terminal and
// connection settings, the rules and snippets, the hosts and what refers to
// them. Called again with open sessions it keeps what is running: a host keeps
// its place for the sessions that use it, and a forward that is still wanted
// keeps running.
func (state *State) restoreShared(saved savedState) {
	state.persist.catalog = savedCatalog{}
	previousToolbars := state.toolbars
	previousPosition, previousSize := state.terminalToolbarPosition, state.terminalToolbarSize
	previousLatency := state.terminalShowLatency
	state.toolbars.restore(saved.Toolbars)
	// Older toolbar layouts have no preference for the navigation button.
	if state.appNavigation.hide && (saved.Toolbars == nil || !slices.ContainsFunc(saved.Toolbars.Window, func(entry toolbarEntry) bool {
		return entry.Key == "app-navigation"
	})) {
		state.enableNavigationForHiddenSidebar()
	}
	state.terminalToolbarPosition = terminalToolbarPositionFromString(saved.TerminalToolbarPosition)
	state.terminalToolbarSize = terminalToolbarSizeFromString(saved.TerminalToolbarSize)
	state.toastPlacement = toastPlacementFromString(saved.ToastPlacement)
	if saved.Toolbars != nil {
		if saved.Toolbars.Position != "" {
			state.terminalToolbarPosition = terminalToolbarPositionFromString(saved.Toolbars.Position)
		}
		if saved.Toolbars.Size != "" {
			state.terminalToolbarSize = terminalToolbarSizeFromString(saved.Toolbars.Size)
		}
	}
	state.hostOrder = hostOrderFromString(saved.HostOrder)
	state.hostFields = hostListFieldsFromHidden(saved.HiddenHostFields)
	state.hostList.columns.chosen = saved.HostColumnWidths
	state.hostList.columns.fitted = hostColumnWidths(saved.HostColumnFits)
	state.hiddenHostTags = normalizeHiddenHostTags(saved.HiddenHostTags)
	state.reloadSettingsTabs(saved.SettingsTabs)
	state.customHostTags = normalizeCustomHostTags(saved.CustomHostTags)
	if state.hostOrder != hostOrderManual {
		state.hostSort.enabled = false
		state.hostSort.grid.Cancel()
	}
	state.restoreNotes(saved.Notes, saved.NoteFolders)
	state.noteLinksRestored()
	state.terminalOption = terminalOptionModeFromString(saved.TerminalOption)
	recorded, specified := recordedShortcuts(saved.Shortcuts)
	state.shortcuts = recorded
	previousAlt := state.terminalAlternateScrollback
	state.terminalAlternateScrollback = saved.TerminalAlternateScrollback
	previousScrollbackUnlimited := state.terminalScrollbackUnlimited
	state.terminalScrollbackUnlimited = saved.ScrollbackUnlimited
	scrollbackChanged := state.setTerminalScrollback(normalizeTerminalScrollback(saved.TerminalScrollback))
	if !scrollbackChanged && (previousScrollbackUnlimited != state.terminalScrollbackUnlimited || previousAlt != state.terminalAlternateScrollback) {
		state.applyTerminalScrollback()
	}
	state.setWorkspaceMaxPanes(saved.WorkspaceMaxPanes)
	state.terminalCursorStyle = terminalCursorStyleFromString(saved.TerminalCursor)
	state.terminalCursorProgram = saved.TerminalCursorProgram
	state.connectionTimeout, state.connectionKeepAlive = connectionTimes(saved)
	state.defaultSSHPort = saved.DefaultSSHPort
	if !validSSHPort(state.defaultSSHPort) {
		state.defaultSSHPort = defaultPort
	}
	state.globalLoginCommand = restoredLoginCommand(saved.GlobalLoginCommand)
	if username := strings.TrimSpace(saved.DefaultSSHUsername); username != state.defaultSSHUsername {
		state.defaultSSHUsername = username
		state.sshUsernameField.SetText(username)
	}
	state.sshPromptUsername = saved.DefaultSSHPromptUsername
	state.sshSavePasswordByDefault = saved.SSHSavePasswordByDefault
	state.acceptNewHostKeys = saved.SSHAcceptNewHostKeys
	state.sshHostDefaults = newSSHHostDefaults{
		forwardX11: saved.DefaultSSHForwardX11, agentForward: saved.DefaultSSHAgentForward, shareTabs: saved.DefaultSSHShareTabs,
		noHistory: saved.DefaultSSHNoHistory, autoRecord: saved.DefaultSSHAutoRecord, idleKeepAlive: sshDefaultIdleKeepAlive(saved.DefaultSSHIdleSeconds),
	}
	state.connectionReconnect = reconnectPolicyFromString(saved.ConnectionReconnect)
	state.setSSHDebugLog(saved.ConnectionDebugLog)
	state.monitorPanelAutoOpen = saved.MonitorPanelAutoOpen
	state.x11RemoteMode = x11RemoteAccessFromString(saved.X11RemoteAccess)
	state.x11Server = x11ServerModeFromString(saved.X11Server)
	state.x11Display = normalizeX11Display(saved.X11Display)
	state.x11AllowedHosts = cleanX11AllowedHosts(saved.X11AllowedHosts)
	state.closeOnEnd = closeOnEndPolicyFromString(saved.CloseOnEnd)
	state.terminalClipboard = terminalClipboardPolicyFromString(saved.TerminalClipboard)
	state.terminalIntense = terminalIntenseFromString(saved.TerminalIntense)
	state.terminalCursorSteady = saved.TerminalCursorSteady
	state.terminalCursorThickness = cursorThicknessFromString(saved.TerminalCursorThickness)
	state.terminalCursorTrail = cursorTrailModeFromString(saved.TerminalCursorTrail)
	trailFast := normalizeCursorTrailFastMS(saved.TerminalCursorTrailFastMS)
	trailSlow := normalizeCursorTrailSlowMS(saved.TerminalCursorTrailSlowMS, trailFast)
	state.terminalCursorTrailDwell.Value = float32(normalizeCursorTrailDwellMS(saved.TerminalCursorTrailDwellMS))
	state.terminalCursorTrailThreshold.Value = float32(normalizeCursorTrailThreshold(saved.TerminalCursorTrailThreshold))
	state.terminalCursorTrailFast.Value = float32(trailFast)
	state.terminalCursorTrailSlow.Value = float32(trailSlow)
	state.terminalBackspaceSelection = saved.TerminalBackspaceSelection
	state.terminalCopyOnSelect = saved.TerminalCopyOnSelect
	state.terminalShortcutPriority = saved.TerminalShortcutPriority
	state.terminalCtrlWCloseTab = saved.TerminalCtrlWCloseTab
	state.desktopCommandCtrlOff = saved.DesktopCommandCtrlOff
	state.terminalWordSeparators = saved.TerminalWordSeparators
	state.terminalWordEditor = *text.NewEditor(saved.TerminalWordSeparators)
	state.terminalRightClickPaste = saved.TerminalRightClickPaste
	state.terminalMiddleClickPasteOff = saved.TerminalMiddleClickPasteOff
	state.terminalCtrlVPasteOff = saved.TerminalCtrlVPasteOff
	state.terminalCtrlCMode = normalizeTerminalCtrlCMode(terminalCtrlCMode(saved.TerminalCtrlCMode))
	state.cancelCtrlCArm()
	state.tabIPSuffix = saved.TabIPSuffix
	state.numberDuplicateTabs = saved.NumberDuplicateTabs
	state.tabTitleMode = saved.TabTitleMode
	if state.tabTitleMode == "" && saved.TerminalTabTitle {
		state.tabTitleMode = tabTitleTerminal
	}
	switch state.tabTitleMode {
	case tabTitleConnection, tabTitleTerminal, tabTitleDirectory:
	default:
		state.tabTitleMode = tabTitleConnection
	}
	state.terminalShowLatency = saved.TerminalShowLatency
	state.desktopBar.autoHide = saved.FullscreenBarAutoHide
	state.desktopBar.dock = desktopBarDockFromString(saved.FullscreenBarDock)
	// The spot along an edge the bar was placed at; a file from before the bar
	// could be placed has none, which reads as the middle of the edge.
	state.desktopBar.at = gfx.Point{
		X: min(max(float32(saved.FullscreenBarX), 0), 1),
		Y: min(max(float32(saved.FullscreenBarY), 0), 1),
	}
	state.terminalBellOff = saved.TerminalBellOff
	state.terminalLigaturesOff = saved.TerminalLigaturesOff
	state.terminalWheelZoomOff = saved.TerminalWheelZoomOff
	state.terminalCommandBlocks = saved.TerminalCommandBlocks
	state.shellIntegrationOff = saved.ShellIntegrationOff
	state.pasteConfirmOff = saved.TerminalPasteConfirmOff
	state.pasteLineDelayMS = saved.TerminalPasteLineDelayMS
	if state.pasteLineDelayMS < 1 || state.pasteLineDelayMS > maxPasteLineDelayMS {
		state.pasteLineDelayMS = defaultPasteLineDelayMS
	}
	state.terminalInputClickOff = saved.TerminalInputClickOff
	state.terminalLinkPlainClick = saved.TerminalLinkPlainClick
	state.terminalLinkDetectionOff = saved.TerminalLinkDetectionOff
	state.restoreCustomSchemes(saved.CustomSchemes)
	if saved.TerminalSchemeDark == "" && saved.TerminalSchemeLight == "" && saved.TerminalScheme != "" {
		state.terminalSchemes[appearanceDark], state.terminalSchemes[appearanceLight] = state.migrateTerminalScheme(saved.TerminalScheme)
	} else {
		state.terminalSchemes[appearanceDark] = state.normalizeSchemeID(saved.TerminalSchemeDark)
		state.terminalSchemes[appearanceLight] = state.normalizeSchemeID(saved.TerminalSchemeLight)
	}
	// 旧版自定义外观没有终端配色快照，待终端主题恢复后补齐，保留手动覆盖。
	if state.appearanceMode == appearanceCustom && len(state.applicationTheme.BaseColors) == 0 {
		state.seedApplicationThemeFromTerminal()
	}
	if state.appearanceMode == appearanceCustom {
		state.refreshApplicationTheme()
	}
	state.terminalPad = terminalPadFromString(saved.TerminalPadding)
	state.terminalBottomRows = 0
	if slices.Contains(settingsTerminalBottomRows[:], saved.TerminalBottomRows) {
		state.terminalBottomRows = saved.TerminalBottomRows
	}
	state.terminalKeepMargins = saved.TerminalKeepMargins
	state.terminalGutter = terminalGutterFromString(saved.TerminalGutter)
	state.terminalGutterDate = saved.TerminalGutterDate && state.terminalGutter.times()
	state.terminalGutterMillis = saved.TerminalGutterMillis && state.terminalGutter.times()
	state.setTerminalWordWrap(saved.TerminalWordWrapOff)
	state.outputSaveTime = saved.OutputSaveTime
	state.outputLogTimestamp = outputLogTimeFormat(saved.OutputLogTimestamp)
	if state.outputLogTimestamp.layout() == "" {
		state.outputLogTimestamp = outputLogTimeOff
	}
	state.restoreTerminalLineHeight(saved)
	state.terminalScrollbarSize = scrollbarSizeFromString(saved.TerminalScrollbarSize)
	state.appearanceFollowTerminal = saved.AppearanceFollowTerminal
	state.setAnimationsOff(saved.AnimationsOff)
	// 迁移早期 PR 的设备本地跟随模式，统一写回可同步的终端配色设置。
	if saved.Theme == "terminal" {
		state.appearanceFollowTerminal = true
		look := appearanceDark
		if state.applicationTheme.FollowBase == "light" {
			look = appearanceLight
		}
		state.appearanceMode = appearancePinnedDark
		if look == appearanceLight {
			state.appearanceMode = appearancePinnedLight
		}
		if id := state.applicationTheme.FollowScheme; id != "" {
			state.terminalSchemes[look] = state.normalizeSchemeID(id)
		}
		state.applicationTheme.FollowScheme = ""
		state.applicationTheme.FollowBase = ""
		state.syncNativeAppearance()
		state.setAppearance(look)
	}
	state.rebuildTerminalLook()
	state.setNotificationMode(terminalNotificationModeFromString(saved.TerminalNotifications))
	state.pasteImageOff = saved.TerminalPasteImage == "off"
	state.containerShellMode = parseContainerShellMode(saved.ContainerShellMode, saved.ContainerPreferBash)
	state.containerShellCommand = strings.TrimSpace(saved.ContainerShellCommand)
	state.containerShellField.SetText(state.containerShellCommand)
	state.passwordHintOff = saved.TerminalPasswordHint == "off"
	state.closeConfirmOff = saved.TerminalCloseConfirm == "off"
	state.closeWindowConfirmOff = saved.CloseWindowConfirm == "off"
	state.copyCredentialConfirmOff = saved.CopyCredentialConfirm == "off"
	state.history.on = saved.CommandHistory
	state.history.acceptHintOff = saved.CommandAcceptHintOff
	state.history.tabCycle = saved.CommandTabCycle
	switch saved.CommandCompletionMode {
	case "off":
		state.history.suggestOff, state.history.inlineOff = true, true
	case "list":
		state.history.suggestOff, state.history.inlineOff = false, true
	case "inline":
		state.history.suggestOff, state.history.inlineOff = false, false
	default:
		// A file from before the three modes had names: Off and the
		// shortcut-only list keep their meaning, and the old third mode (list
		// plus inline text) becomes the automatic list, its closest successor.
		state.history.suggestOff = saved.CommandSuggestOff
		state.history.inlineOff = true
	}
	state.restoreSFTPSettings(saved)
	state.proxy = decodeOutboundProxy(saved.OutboundProxy)
	state.restoreTerminalTools(saved)
	state.shortcuts.fillDefaultShortcuts(specified, state.snippets.list)
	state.restoreAutofill(saved)
	state.restoreTriggers(saved)
	state.restoreCredentials(saved)
	state.restoreProxyProfiles(saved)

	// A host keeps the number the sessions and the selection know it by.
	known := make(map[string]uint32, len(state.hosts))
	for _, host := range state.hosts {
		if host.CatalogID != "" {
			known[host.CatalogID] = host.ID
		}
	}
	clear(state.hosts)
	clear(state.hostGroups)
	state.hosts, state.nextHostID = decodeHosts(saved.Hosts, known, state.nextHostID)
	for i := range state.hosts {
		h := &state.hosts[i]
		h.loginSteps = saved.LoginSteps[h.CatalogID]
	}
	unmerged := state.hosts
	var merges []hostMerge
	state.hosts, merges = mergeSameHosts(state.hosts)
	state.merged, state.mergedHosts = nil, false
	if len(merges) > 0 {
		folded, err := state.foldMergedHosts(saved, merges)
		if err != nil {
			state.hosts = unmerged
			// VNC accounts must remain with their original hosts when the
			// vault cannot carry them over. Unrelated SSH/RDP merges retain
			// their existing best-effort password migration behavior.
			merges = slices.DeleteFunc(merges, func(merge hostMerge) bool {
				return merge.dropped.Protocol == protocolVNC
			})
			if len(merges) > 0 {
				aliases := mergeAliases(merges)
				state.hosts = slices.DeleteFunc(slices.Clone(unmerged), func(host Host) bool {
					_, dropped := aliases[host.CatalogID]
					return dropped
				})
				// Non-VNC secret migration ignores Vault errors.
				folded, _ = state.foldMergedHosts(saved, merges)
			}
			state.showActionFailure(state.messages.SettingsVault, err, state.hostPasswordSaveError(err))
		}
		saved = folded
	}
	state.applyTerminalSixelCompatMode(saved.TerminalSixelCompatMode)
	state.restoreWorkspaceTemplates(saved)
	state.hostGroups = state.hostGroups[:0]
	for _, entry := range saved.HostGroups {
		name := normalizeHostGroupPath(entry.Name)
		if state.hostGroupIndex(name) >= 0 {
			continue
		}
		state.hostGroups = append(state.hostGroups, hostGroup{Name: name, Expanded: !entry.Collapsed, Explicit: entry.Explicit, Pinned: entry.Pinned, Order: max(0, entry.Order), HostGap: max(0, entry.HostGap)})
	}
	state.restoreForwardsWithBindAddresses(saved.Forwards, saved.ForwardBindAddresses)
	state.restoreProxies(saved.Proxies)
	if (saved.AIProviders != nil || saved.AICLIProviders != nil) && !state.starting {
		state.importAIProviderCollections(saved.AIProviders, saved.AICLIProviders)
	}
	state.syncLatencyToolbarEntry()
	toolbarChanged := previousPosition != state.terminalToolbarPosition || previousSize != state.terminalToolbarSize ||
		previousLatency != state.terminalShowLatency || !slices.Equal(previousToolbars.dock, state.toolbars.dock)
	for group := toolbarWindow; group <= toolbarSFTP; group++ {
		toolbarChanged = toolbarChanged || !slices.Equal(previousToolbars.entries(group), state.toolbars.entries(group))
	}
	if toolbarChanged {
		state.refitToolbarDock()
	}
	// The cell follows the font and the line-spacing choice together; the next paint
	// measures it, and refits open terminals when a synced setting changed it.
}

func (state *State) workspaceName() string {
	if name, ok := state.devWorkspaceName(); ok {
		return name
	}
	switch state.activeSection {
	case sectionWorkspaces:
		return "workspaces"
	case sectionDashboard:
		return "monitor"
	case sectionSessionLogs:
		return "session-logs"
	case sectionTerminal:
		return "terminal"
	case sectionKeys:
		return "keys"
	case sectionForwards:
		return "forwards"
	case sectionProxies:
		return "proxies"
	case sectionNotes:
		return "notes"
	case sectionSnippets:
		return "snippets"
	case sectionSettings:
		if state.settingsCategory == settingsShortcuts {
			return "shortcuts"
		}
		return "settings"
	default:
		return "hosts"
	}
}

// restoreShortcuts applies the bindings the file holds, then fills what the
// file does not mention with the defaults. The file wins on purpose: a chord
// saved for one action is not taken by the default of an action a later build
// added. Such an action stays unbound, reading "—" in the settings until it is
// given a chord, rather than quietly moving a shortcut the user chose. An entry
// with no key is an action the user removed: it stays unbound instead of taking
// its default back.
func restoreShortcuts(saved []savedShortcut, snippets ...snippet) shortcutMap {
	shortcuts, specified := recordedShortcuts(saved)
	shortcuts.fillDefaultShortcuts(specified, snippets)
	return shortcuts
}

func recordedShortcuts(saved []savedShortcut) (shortcutMap, [shortcutActionCount]bool) {
	shortcuts := newShortcutMap()
	var specified [shortcutActionCount]bool
	for _, entry := range saved {
		action := shortcutActionFromString(entry.Action)
		if action == shortcutNone {
			continue
		}
		if entry.Key == "" {
			shortcuts.unbind(action)
			specified[action] = true
			continue
		}
		chord, ok := keymap.Parse(gfx.Modifiers(entry.Modifiers), entry.Key)
		if !ok {
			continue
		}
		if _, bound := shortcuts.bind(action, chord); bound {
			specified[action] = true
		}
	}
	return shortcuts, specified
}

// Defaults added by newer builds must also leave existing snippet chords alone.
func (shortcuts *shortcutMap) fillDefaultShortcuts(specified [shortcutActionCount]bool, snippets []snippet) {
	defaults := defaultShortcuts()
	for action := shortcutAction(1); action < shortcutActionCount; action++ {
		chord := defaults.chords.Chord(action)
		if specified[action] || slices.ContainsFunc(snippets, func(entry snippet) bool { return entry.Shortcut == chord }) {
			continue
		}
		shortcuts.bind(action, chord)
	}
	shortcuts.refreshLabels()
}

func (state *State) restoreWorkspace(workspace string) {
	if state.devRestoreWorkspace(workspace) {
		return
	}
	switch workspace {
	case "workspaces":
		state.activeSection = sectionWorkspaces
	case "monitor":
		state.activeSection = sectionDashboard
	case "session-logs":
		state.activeSection = sectionSessionLogs
	case "terminal":
		if state.activeSessionID != 0 {
			state.activeSection = sectionTerminal
		}
	case "keys":
		state.activeSection = sectionKeys
	case "forwards":
		state.activeSection = sectionForwards
	case "proxies":
		state.activeSection = sectionProxies
	case "notes":
		state.activeSection = sectionNotes
	case "snippets":
		state.activeSection = sectionSnippets
	case "settings":
		state.activeSection, state.settingsTab = sectionSettings, true
	case "shortcuts":
		state.activeSection, state.settingsTab = sectionSettings, true
		state.settingsCategory = settingsShortcuts
	default:
		state.activeSection = sectionHosts
	}
}

func (state *State) restoreProxies(saved []savedProxy) {
	clear(state.proxies)
	state.proxies = append(state.proxies[:0], decodeProxies(saved, state.hosts)...)
	// The next route takes a number no restored route uses: numbering from the
	// count would hand an existing route's number to a new one.
	state.nextProxyID = max(state.nextProxyID, highestProxyNumber(state.proxies))
	if _, ok := state.proxyByID(state.selectedProxyID); !ok {
		state.selectedProxyID = 0
		if len(state.proxies) > 0 {
			state.selectedProxyID = state.proxies[0].ID
		}
	}
	state.refreshProxies()
}

// highestProxyNumber is one past the largest number these routes use.
func highestProxyNumber(routes []proxyRecord) uint32 {
	var highest uint32
	for _, route := range routes {
		highest = max(highest, route.ID)
	}
	return highest + 1
}

func (state *State) restoreSessions(entries []savedSession, active int) []uint32 {
	// Replacing the tab list can end every live session this window had; the
	// watcher must not outlive the ones that remain.
	defer state.syncLinkWatch()
	clear(state.sessions)
	state.sessions = state.sessions[:0]
	state.activeSessionID = 0
	state.nextSessionID = 1
	sourceSessions := make([]uint32, len(entries))
	for sourceIndex, entry := range entries {
		if len(state.sessions) == maxRestoredSessions {
			break
		}
		muxKind, muxOK := muxKindOfProgram(entry.MuxProgram)
		if entry.MuxName != "" && (!muxOK || !muxKind.ValidNameFor(entry.MuxName)) {
			continue // a session this build cannot attach to is no shell tab
		}
		host, ok := state.restoreSessionHost(entry)
		if !ok || host.Protocol == protocolSFTP {
			continue
		}
		if entry.SavedHost && !host.PromptUsername && entry.User != "" && state.asksSSHUsername(host) {
			// The login this tab was asked for comes back with it, so
			// reconnecting the restored tab does not ask again.
			host = hostWithAskedUser(host, entry.User)
		}
		title := entry.Label
		if title == "" {
			// A file without a label predates saved titles: name it as opening
			// the host would.
			title = host.Label
		}
		title = cleanSessionTitle(title)
		state.sessions = append(state.sessions, Session{
			ID: state.nextSessionID, HostID: host.ID, Title: title, Mention: entry.Mention,
			customTitle: restoredCustomSessionTitle(entry.CustomTitle, title, host.Label),
			Address:     state.sessionAddress(host),
			host:        host, phase: sshconn.PhaseClosed, restored: true, paneSlot: state.claimPaneSlot(),
		})
		session := &state.sessions[len(state.sessions)-1]
		if workspaceCommandHost(host) {
			session.workspaceCommand = entry.WorkspaceCommand.normalized()
		}
		if session.Mention == "" {
			session.Mention = state.uniqueMentionName(session.Title, session.ID)
		}
		if session.isLocal() {
			session.setStartDirectory(entry.LocalDirectory)
		} else {
			session.setStartDirectory(entry.RemoteDirectory)
		}
		if entry.MuxName != "" {
			// A multiplexer tab attaches to its session again, as it does
			// when its connection drops (reattachMux).
			session.muxName, session.muxKind = entry.MuxName, muxKind
			session.containerCommand = muxKind.AttachCommand(entry.MuxName)
			session.commandSeesHostFiles = true
			session.workspaceCommand = WorkspaceCommand{}
		}
		sourceSessions[sourceIndex] = session.ID
		state.nextSessionID++
		if sourceIndex+1 == active {
			state.activeSessionID = session.ID
		}
	}
	// A multiplexer tab borrows the connection of the tab it was opened from,
	// once both are back.
	for sourceIndex, entry := range entries {
		id := sourceSessions[sourceIndex]
		if id == 0 || entry.MuxSource < 1 || entry.MuxSource > len(sourceSessions) || entry.MuxSource == sourceIndex+1 {
			continue
		}
		if session, ok := state.sessionByIDPointer(id); ok && session.muxName != "" {
			if source := sourceSessions[entry.MuxSource-1]; source != 0 {
				session.muxSource = source
			}
		}
	}
	// Each names its host as the shell tab it was first opened from does,
	// which a rename in the panel finds it by.
	for index := range state.sessions {
		if session := &state.sessions[index]; session.muxName != "" {
			root := session
			for range state.sessions {
				source, ok := state.sessionByIDPointer(root.muxSource)
				if root.muxSource == 0 || !ok {
					break
				}
				root = source
			}
			// Only a saved host's name holds before the tab dials: a typed
			// host's takes the route it is reached by, known once it has.
			if root != session && root.muxName == "" && root.host.CatalogID != "" {
				session.muxHost = muxSharedKeyOf(root)
			}
		}
	}
	if state.activeSessionID == 0 && len(state.sessions) > 0 {
		state.activeSessionID = state.sessions[0].ID
	}
	state.rebuildTabOptions()
	return sourceSessions
}

// savedCatalogID is the catalog ID of the saved host the session was opened on,
// or empty for a typed target.
func (session *Session) savedCatalogID() string {
	if session.HostID == 0 {
		return ""
	}
	return session.host.CatalogID
}

func (state *State) restoreSessionHost(entry savedSession) (Host, bool) {
	if entry.Local {
		host := localHost(state.messages.LocalTerminalTitle)
		if validLocalShell(entry.LocalShell) {
			host.localShell = entry.LocalShell
		}
		return host, true
	}
	if entry.Address == "" && entry.Protocol != "wsl" && entry.Protocol != "local" {
		return Host{}, false
	}
	if entry.Label == "" {
		entry.Label = entry.Address
	}
	host := Host{Label: entry.Label, Address: entry.Address, User: entry.User, Port: entry.Port, System: sshconn.ParseRemoteSystem(entry.System)}
	if !host.applyTransport(entry.savedTransport) || !validLocalHostEndpoint(host) {
		return Host{}, false
	}
	host.normalizeEndpoint()
	if entry.SavedHost {
		if entry.CatalogID != "" {
			entry.CatalogID = state.resolveMerged(entry.CatalogID)
			// Another host at the same address is not this one: a tab whose host is
			// gone is dropped rather than reopened on its neighbour.
			for _, saved := range state.hosts {
				if saved.CatalogID == entry.CatalogID {
					if entry.MuxName != "" && host.isWSL() && saved.isWSL() && host.Address != "" {
						// A mux tab was pinned to its running distribution and user.
						saved.Address, saved.User, saved.System = host.Address, host.User, host.System
					}
					return saved, true
				}
			}
			return Host{}, false
		}
		for _, saved := range state.hosts {
			if sameEndpoint(saved, host) {
				return saved, true
			}
		}
		return Host{}, false
	}
	// A typed target stays a quick connection after restart, so its tab can
	// still be saved as a host. A tab that already has a login keeps it:
	// asksSSHUsername only prompts when storedLogin is empty.
	host.quickConnect = entry.QuickConnect
	host.finish()
	return host, true
}

// savedLanguage is what the state file keeps of the language: the choice, or
// nothing while the system still decides.
func (state *State) savedLanguage() string {
	if !state.languageChosen {
		return ""
	}
	return state.language.String()
}

func languageChoice(tag string) (i18n.Language, bool) {
	for _, language := range settingsLanguageChoices {
		if tag == language.String() {
			return language, true
		}
	}
	return i18n.English, false
}

// restoreWindowAppearance also applies the small set of preferences readable before unlock.
func (state *State) restoreWindowAppearance(saved savedState) {
	// A saved language is the user's choice. Without one (a first run, or a state
	// from before the choice was told apart) the system's language decides, and
	// stays undecided so a change of system language is followed.
	state.language, state.languageChosen = languageChoice(saved.Language)
	if !state.languageChosen {
		state.language = PreferredLanguage(state.options.PreferredLanguages())
	}
	state.messages = i18n.For(state.language)
	state.applyTextLanguage()
	state.refreshEditMenu()
	state.appearanceMode = appearanceModeFromString(saved.Theme)
	state.applicationTheme = applicationTheme{}
	if saved.ApplicationTheme != nil {
		if theme := saved.ApplicationTheme.snapshot(); theme != nil {
			state.applicationTheme = *theme
		}
	}
	state.applicationThemeUI.opacity.Value = float32(state.applicationOpacity())
	state.setIconColor(iconColorFromString(saved.IconColor))
	state.logoSize = logoSizeFromString(saved.LogoSize)
	state.syncNativeAppearance()
	// The theme setAppearance builds copies the metrics by value, so the saved
	// text size must be in effect before it runs.
	state.interfaceTextSize = normalizeInterfaceTextSize(saved.InterfaceTextSize)
	if saved.InterfaceTextSize == 0 {
		// A state from before the size was kept in pixels names one of three
		// steps only: it becomes the body size that step drew.
		if legacy, ok := interfaceTextSizeFromLegacy(saved.TextScale); ok {
			state.interfaceTextSize = legacy
		}
	}
	state.cornerStyle = cornerStyleFromString(saved.Corners)
	state.windowButtons = windowButtonStyleFromString(saved.WindowButtons)
	applyMetrics(state.interfaceTextSize.factor(), state.cornerStyle)
	state.setAppearance(state.resolveAppearance())
	// Only the choice: what is in effect is decided once the window starts, when
	// the platform has been asked what it can follow (validateInterfaceFont).
	state.uiFont.family = strings.TrimSpace(saved.InterfaceFont)
	state.uiFont.main, state.uiFont.bold = saved.InterfaceFontMain, saved.InterfaceFontBold
}
