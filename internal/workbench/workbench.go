package workbench

import (
	"context"
	"encoding/json"
	"fmt"
	"motty/internal/desktop"
	"os"
	"os/user"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"motty/internal/buildinfo"
	"motty/internal/configstore"
	"motty/internal/ftpclient"
	"motty/internal/highlight"
	"motty/internal/i18n"
	"motty/internal/localshell"
	"motty/internal/sessionlog"
	"motty/internal/sftpclient"
	"motty/internal/sshagent"
	"motty/internal/sshbrowser"
	"motty/internal/sshconn"
	"motty/internal/systemproxy"
	layoutcore "motty/internal/workspace"
	"motty/internal/x11fwd"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
)

var (
	hitHosts                   = tree.ID(shellHits, "hosts")
	hitHostListBar             = tree.ID(shellHits, "host-list-bar")
	hitWorkspaces              = tree.ID(shellHits, "workspaces")
	hitKeychain                = tree.ID(shellHits, "keychain")
	hitProxies                 = tree.ID(shellHits, "proxies")
	hitSnippets                = tree.ID(shellHits, "snippets")
	hitPortForwarding          = tree.ID(shellHits, "port-forwarding")
	hitKnownHosts              = tree.ID(shellHits, "known-hosts")
	hitSettings                = tree.ID(shellHits, "settings")
	hitWindowSettings          = tree.ID(shellHits, "window-settings")
	hitWindowLocalTerminal     = tree.ID(shellHits, "window-local-terminal")
	hitSearch                  = tree.ID(shellHits, "search")
	hitConnect                 = tree.ID(shellHits, "connect")
	hitAddHost                 = tree.ID(shellHits, "add-host")
	hitAddHostGroup            = tree.ID(shellHits, "add-host-group")
	hitNewHostGroup            = tree.ID(shellHits, "new-host-group")
	hitHostsLocalTerminal      = tree.ID(shellHits, "hosts-local-terminal")
	hitAddHostEmpty            = tree.ID(shellHits, "add-host-empty")
	hitImportSSHConfig         = tree.ID(shellHits, "import-ssh-config")
	hitEditHost                = tree.ID(shellHits, "edit-host")
	hitCopyHost                = tree.ID(shellHits, "copy-host")
	hitDeleteHost              = tree.ID(shellHits, "delete-host")
	hitMoveHostGroup           = tree.ID(shellHits, "move-host-group")
	hitConnectSelectedHosts    = tree.ID(shellHits, "connect-selected-hosts")
	hitExportHosts             = tree.ID(shellHits, "export-hosts")
	hitImportHostCatalog       = tree.ID(shellHits, "import-host-catalog")
	hitExportHostsExcel        = tree.ID(shellHits, "export-hosts-excel")
	hitImportHostCatalogExcel  = tree.ID(shellHits, "import-host-catalog-excel")
	hitImportMenu              = tree.ID(shellHits, "import-menu")
	hitHostGroupDismiss        = tree.ID(shellHits, "host-group-dismiss")
	hitHostFilterAll           = tree.ID(shellHits, "host-filter-all")
	hitHostFilterMore          = tree.ID(shellHits, "host-filter-more")
	hitHostFilterMenuDismiss   = tree.ID(shellHits, "host-filter-menu-dismiss")
	hitHostGroupNone           = tree.ID(shellHits, "host-group-none")
	hitHostGroupNew            = tree.ID(shellHits, "host-group-new")
	hitHostDeleteDismiss       = tree.ID(shellHits, "host-delete-dismiss")
	hitHostDeleteClose         = tree.ID(shellHits, "host-delete-close")
	hitHostDeleteCancel        = tree.ID(shellHits, "host-delete-cancel")
	hitHostDeleteConfirm       = tree.ID(shellHits, "host-delete-confirm")
	hitHostDeleteEmptyGroups   = tree.ID(shellHits, "host-delete-empty-groups")
	hitMoveGroupDismiss        = tree.ID(shellHits, "move-group-dismiss")
	hitMoveGroupClose          = tree.ID(shellHits, "move-group-close")
	hitMoveGroupCancel         = tree.ID(shellHits, "move-group-cancel")
	hitMoveGroupSubmit         = tree.ID(shellHits, "move-group-submit")
	hitMoveGroupField          = tree.ID(shellHits, "move-group-field")
	hitHostImportDismiss       = tree.ID(shellHits, "host-import-dismiss")
	hitHostImportClose         = tree.ID(shellHits, "host-import-close")
	hitHostImportDone          = tree.ID(shellHits, "host-import-done")
	hitGitHub                  = tree.ID(shellHits, "github")
	hitTheme                   = tree.ID(shellHits, "theme")
	hitDialogClose             = tree.ID(shellHits, "dialog-close")
	hitDialogCancel            = tree.ID(shellHits, "dialog-cancel")
	hitDialogSubmit            = tree.ID(shellHits, "dialog-submit")
	hitDialogVaultForget       = tree.ID(shellHits, "dialog-vault-forget")
	hitDialogLabel             = tree.ID(shellHits, "dialog-label")
	hitDialogAddress           = tree.ID(shellHits, "dialog-address")
	hitDialogUser              = tree.ID(shellHits, "dialog-user")
	hitDialogPassword          = tree.ID(shellHits, "dialog-password")
	hitDialogPassphrase        = tree.ID(shellHits, "dialog-passphrase")
	hitDialogGroup             = tree.ID(shellHits, "dialog-group")
	hitDialogEncoding          = tree.ID(shellHits, "dialog-encoding")
	hitDialogPort              = tree.ID(shellHits, "dialog-port")
	hitDialogETPort            = tree.ID(shellHits, "dialog-et-port")
	hitDialogTags              = tree.ID(shellHits, "dialog-tags")
	hitDialogIcon              = tree.ID(shellHits, "dialog-icon")
	hitHostKeyTrust            = tree.ID(shellHits, "host-key-trust")
	hitHostKeyOnce             = tree.ID(shellHits, "host-key-once")
	hitHostKeyReject           = tree.ID(shellHits, "host-key-reject")
	hitHostKeyForget           = tree.ID(shellHits, "host-key-forget")
	hitHostKeyClose            = tree.ID(shellHits, "host-key-close")
	hitHostKeyDismiss          = tree.ID(shellHits, "host-key-dismiss")
	hitPasswordFields          = tree.Sub(shellHits, tree.Name("password-fields"))
	hitPasswordField           = hitPasswordFields.At(1)
	hitPasswordCredential      = tree.ID(shellHits, "password-credential")
	hitPasswordCredentialValue = tree.ID(shellHits, "password-credential-value")
	hitPasswordCredentialClear = tree.ID(shellHits, "password-credential-clear")
	hitPasswordCredentialOwn   = tree.ID(shellHits, "password-credential-own")
	hitPasswordCredentialItems = tree.Sub(shellHits, tree.Name("password-credential-item"))
	hitPasswordSubmit          = tree.ID(shellHits, "password-submit")
	hitPasswordCancel          = tree.ID(shellHits, "password-cancel")
	hitPasswordClose           = tree.ID(shellHits, "password-close")
	hitHome                    = tree.ID(shellHits, "home")
	hitPinnedSFTP              = tree.ID(shellHits, "pinned-sftp")
	hitPinnedSFTPClose         = tree.ID(shellHits, "pinned-sftp-close")
	hitNewTab                  = tree.ID(shellHits, "new-tab")
	hitNewWindow               = tree.ID(shellHits, "new-window")
	hitConnLog                 = tree.ID(connHits, "conn-log")
	hitConnProgress            = tree.ID(connHits, "conn-progress")
	hitConnClose               = tree.ID(connHits, "conn-close")
	hitConnMirror              = tree.ID(connHits, "conn-mirror")
	hitConnRetry               = tree.ID(connHits, "conn-retry")
	hitConnForget              = tree.ID(connHits, "conn-forget")
	hitConnCancelReconnect     = tree.ID(connHits, "conn-cancel-reconnect")
	hitConnExport              = tree.ID(connHits, "conn-export")
	hitKeyPassphraseField      = tree.ID(shellHits, "key-passphrase-field")
	hitKeyPassphraseSubmit     = tree.ID(shellHits, "key-passphrase-submit")
	hitKeyPassphraseSkip       = tree.ID(shellHits, "key-passphrase-skip")
	hitKeyPassphraseClose      = tree.ID(shellHits, "key-passphrase-close")
	hitKeyPassphraseDismiss    = tree.ID(shellHits, "key-passphrase-dismiss")
	hitPanePrevious            = tree.ID(shellHits, "pane-previous")
	hitPaneNext                = tree.ID(shellHits, "pane-next")
	hitPaneSplitHorizontal     = tree.ID(shellHits, "pane-split-horizontal")
	hitPaneSplitVertical       = tree.ID(shellHits, "pane-split-vertical")
	hitPaneClose               = tree.ID(shellHits, "pane-close")
	hitPaneChooseHost          = tree.ID(shellHits, "pane-choose-host")
	hitContextDivider          = tree.ID(shellHits, "context-divider")
	hitClipboardDismiss        = tree.ID(shellHits, "clipboard-dismiss")
	hitClipboardClose          = tree.ID(shellHits, "clipboard-close")
	hitClipboardCancel         = tree.ID(shellHits, "clipboard-cancel")
	hitClipboardAllow          = tree.ID(shellHits, "clipboard-allow")
	hitClipboardAlways         = tree.ID(shellHits, "clipboard-always")
	hitShortcutReset           = tree.ID(shellHits, "shortcut-reset")
	hitShortcutPriority        = tree.ID(settingsHits, "terminal-shortcut-priority")
	hitShortcutCtrlWCloseTab   = tree.ID(settingsHits, "shortcut-ctrl-w-close-tab")
	hitShortcutGlobalToggle    = tree.ID(settingsHits, "shortcut-global-toggle")
	hitShortcutClearAll        = tree.ID(shellHits, "shortcut-clear-all")
	hitShortcutCaptureDismiss  = tree.ID(shellHits, "shortcut-capture-dismiss")
	hitShortcutCaptureClose    = tree.ID(shellHits, "shortcut-capture-close")
	hitShortcutCaptureCancel   = tree.ID(shellHits, "shortcut-capture-cancel")
	hitShortcutCaptureReset    = tree.ID(shellHits, "shortcut-capture-reset")
	hitShortcutCaptureDelete   = tree.ID(shellHits, "shortcut-capture-delete")
	hitTerminalRecord          = tree.ID(shellHits, "terminal-record")
	hitTerminalSaveOutput      = tree.ID(shellHits, "terminal-save-output")
	hitTerminalRecordingExport = tree.ID(shellHits, "terminal-recording-export")
	hitStateNoticeDismiss      = tree.ID(shellHits, "state-notice-dismiss")
	hitStateNoticeClose        = tree.ID(shellHits, "state-notice-close")
	hitStateNoticeOK           = tree.ID(shellHits, "state-notice-ok")
	hitStateNoticeReveal       = tree.ID(shellHits, "state-notice-reveal")
	hitStateNoticeRetry        = tree.ID(shellHits, "state-notice-retry")
)

// hitShortcutDesktopCtrl is the Settings switch of desktopCommandAsCtrl.
var hitShortcutDesktopCtrl = tree.ID(settingsHits, "shortcut-desktop-command-ctrl")

// Lists whose items are numbered by a database or session number: a host row, a
// tab, a tab's close button and the session's terminal.
var (
	hitHostList     = tree.Sub(shellHits, tree.Name("host"))
	hitTabList      = tree.Sub(shellHits, tree.Name("tab"))
	hitTabCloseList = tree.Sub(shellHits, tree.Name("tab-close"))
	hitTerminalList = tree.Sub(shellHits, tree.Name("terminal"))
)

var (
	hitShortcutRowList = tree.Sub(settingsHits, tree.Name("shortcut-row"))
	hitShortcutFilter  = tree.ID(settingsHits, "shortcut-filter")
)

var hitCommandSessionList = tree.Sub(shellHits, tree.Name("command-session"))
var (
	hitHostCheckList      = tree.Sub(shellHits, tree.Name("host-check"))
	hitHostSortHandles    = tree.Sub(shellHits, tree.Name("host-sort-handle"))
	hitHostGroupItemList  = tree.Sub(shellHits, tree.Name("host-group-item"))
	hitHostFilterList     = tree.Sub(shellHits, tree.Name("host-filter"))
	hitHostFilterMenuList = tree.Sub(shellHits, tree.Name("host-filter-menu-item"))
	hitHostGroupOpenList  = tree.Sub(shellHits, tree.Name("host-group-open"))
	// The top and bottom strips of a card grid group header order the group
	// beside the one it is let go on instead of inside it.
	hitHostGroupDropBeforeList = tree.Sub(shellHits, tree.Name("host-group-drop-before"))
	hitHostGroupDropAfterList  = tree.Sub(shellHits, tree.Name("host-group-drop-after"))
	// A top-level chip's chevron opens the menu of its nested groups.
	hitHostFilterChevronList = tree.Sub(shellHits, tree.Name("host-filter-chevron"))
	hitHostChipMenuList      = tree.Sub(shellHits, tree.Name("host-chip-menu-item"))
	hitHostChipMenuDismiss   = tree.ID(shellHits, "host-chip-menu-dismiss")
	hitHostChipMenuScroll    = tree.ID(shellHits, "host-chip-menu-scroll")
)

// Key management: its page and the rows of its table.
var (
	hitKeysAdd                  = tree.ID(keysHits, "keys-add")
	hitKeysImport               = tree.ID(keysHits, "keys-import")
	hitKeysPaste                = tree.ID(keysHits, "keys-paste")
	hitKeysGenerate             = tree.ID(keysHits, "keys-generate")
	hitKeysCopyPublic           = tree.ID(keysHits, "keys-copy-public")
	hitKeysCopyPrivate          = tree.ID(keysHits, "keys-copy-private")
	hitKeysExport               = tree.ID(keysHits, "keys-export")
	hitKeysMore                 = tree.ID(keysHits, "keys-more")
	hitKeysDeploy               = tree.ID(keysHits, "keys-deploy")
	hitKeysMenuDismiss          = tree.ID(keysHits, "keys-menu-dismiss")
	hitKeysCopySelectedPublic   = tree.ID(keysHits, "keys-copy-selected-public")
	hitKeysExportSelectedPublic = tree.ID(keysHits, "keys-export-selected-public")
	hitKeysRemoveSelected       = tree.ID(keysHits, "keys-remove-selected")
	hitKeysDeleteReviewDismiss  = tree.ID(keysHits, "keys-delete-review-dismiss")
	hitKeysDeleteReviewClose    = tree.ID(keysHits, "keys-delete-review-close")
	hitKeysDeleteReviewCancel   = tree.ID(keysHits, "keys-delete-review-cancel")
	hitKeysDeleteReviewConfirm  = tree.ID(keysHits, "keys-delete-review-confirm")
	hitKeysEdit                 = tree.ID(keysHits, "keys-edit")
	hitKeysRemove               = tree.ID(keysHits, "keys-remove")
	hitKeysClearSelection       = tree.ID(keysHits, "keys-clear-selection")
	hitKeysPassphrase           = tree.ID(keysHits, "keys-passphrase")
	hitKeysCertificate          = tree.ID(keysHits, "keys-certificate")
	hitKeysScrollThumb          = tree.ID(keysHits, "keys-scroll-thumb")
	hitKeyRowList               = tree.Sub(keysHits, tree.Name("key-row"))
)

// Local forwarding: its page and dialog.
var (
	hitForwardAdd                   = tree.ID(forwardsHits, "forward-add")
	hitForwardRowEditList           = tree.Sub(forwardsHits, tree.Name("forward-row-edit"))
	hitForwardListenerLinks         = tree.Sub(forwardsHits, tree.Name("forward-listener-link"))
	hitForwardRowToggleList         = tree.Sub(forwardsHits, tree.Name("forward-row-start-stop"))
	hitForwardRowRemoveList         = tree.Sub(forwardsHits, tree.Name("forward-row-remove"))
	hitForwardBrowserStopList       = tree.Sub(forwardsHits, tree.Name("forward-browser-stop"))
	hitForwardDialogClose           = tree.ID(forwardsHits, "forward-dialog-close")
	hitForwardDialogCancel          = tree.ID(forwardsHits, "forward-dialog-cancel")
	hitForwardDialogSubmit          = tree.ID(forwardsHits, "forward-dialog-submit")
	hitForwardDialogLabel           = tree.ID(forwardsHits, "forward-dialog-label")
	hitForwardDialogBindAddress     = tree.ID(forwardsHits, "forward-dialog-bind-address")
	hitForwardDialogLocalPort       = tree.ID(forwardsHits, "forward-dialog-local-port")
	hitForwardDialogDestination     = tree.ID(forwardsHits, "forward-dialog-destination")
	hitForwardDialogDestinationPort = tree.ID(forwardsHits, "forward-dialog-destination-port")
	hitForwardDialogAutoStart       = tree.ID(forwardsHits, "forward-dialog-auto-start")
	hitForwardDialogAutoStartHelp   = tree.ID(forwardsHits, "forward-dialog-auto-start-help")
	hitForwardDialogResume          = tree.ID(forwardsHits, "forward-dialog-resume")
	hitForwardDialogResumeHelp      = tree.ID(forwardsHits, "forward-dialog-resume-help")
	hitForwardDialogViaShell        = tree.ID(forwardsHits, "forward-dialog-via-shell")
	hitForwardDialogViaShellHelp    = tree.ID(forwardsHits, "forward-dialog-via-shell-help")
	hitForwardDialogRelay           = tree.ID(forwardsHits, "forward-dialog-relay")
	hitForwardScrollThumb           = tree.ID(forwardsHits, "forward-scroll-thumb")
	hitForwardRowList               = tree.Sub(forwardsHits, tree.Name("forward-row"))
)

// Settings: its explicit choices.
var (
	hitTerminalTransparency             = tree.ID(settingsHits, "terminal-transparency")
	hitTerminalBlur                     = tree.ID(settingsHits, "terminal-blur")
	hitTerminalLineHeight               = tree.ID(settingsHits, "terminal-line-height")
	hitCursorTrailDwell                 = tree.ID(settingsHits, "cursor-trail-dwell")
	hitCursorTrailThreshold             = tree.ID(settingsHits, "cursor-trail-threshold")
	hitCursorTrailFast                  = tree.ID(settingsHits, "cursor-trail-fast")
	hitCursorTrailSlow                  = tree.ID(settingsHits, "cursor-trail-slow")
	hitSettingsTextSizeDown             = tree.ID(settingsHits, "settings-text-size-down")
	hitSettingsTextSizeReset            = tree.ID(settingsHits, "settings-text-size-reset")
	hitSettingsTextSizeUp               = tree.ID(settingsHits, "settings-text-size-up")
	hitSettingsFontSizeDown             = tree.ID(settingsHits, "settings-font-size-down")
	hitSettingsFontSizeReset            = tree.ID(settingsHits, "settings-font-size-reset")
	hitSettingsFontSizeUp               = tree.ID(settingsHits, "settings-font-size-up")
	hitSettingsScrollbackMinus          = tree.ID(settingsHits, "settings-scrollback-minus")
	hitSettingsWorkspacePanesMinus      = tree.ID(settingsHits, "settings-workspace-panes-minus")
	hitSettingsWorkspacePanesValue      = tree.ID(settingsHits, "settings-workspace-panes-value")
	hitSettingsWorkspacePanesPlus       = tree.ID(settingsHits, "settings-workspace-panes-plus")
	hitSettingsScrollbackValue          = tree.ID(settingsHits, "settings-scrollback-value")
	hitSettingsSSHDefaultPort           = tree.ID(settingsHits, "ssh-default-port")
	hitSettingsX11Display               = tree.ID(settingsHits, "x11-display")
	hitSettingsConnectionTimeout        = tree.ID(settingsHits, "connection-timeout")
	hitSettingsX11ForgetAccess          = tree.ID(settingsHits, "x11-forget-devices")
	hitSettingsScrollbackPlus           = tree.ID(settingsHits, "settings-scrollback-plus")
	hitSettingsScrollbackUnlimited      = tree.ID(settingsHits, "settings-scrollback-unlimited")
	hitSettingsOutputSaveTime           = tree.ID(settingsHits, "settings-output-save-time")
	hitSettingsGutterDate               = tree.ID(settingsHits, "settings-gutter-date")
	hitSettingsGutterMillis             = tree.ID(settingsHits, "settings-gutter-millis")
	hitSettingsCursorToggle             = tree.ID(settingsHits, "settings-cursor-blink")
	hitSettingsAppearanceFollowTerminal = tree.ID(settingsHits, "appearance-follow-terminal")
	hitSettingsAnimationsOff            = tree.ID(settingsHits, "animations-off")
	hitSettingsCursorProgram            = tree.ID(settingsHits, "settings-cursor-program")
	hitSettingsBackspaceSelection       = tree.ID(settingsHits, "settings-backspace-selection")
	hitSettingsCopyOnSelect             = tree.ID(settingsHits, "settings-copy-on-select")
	hitSettingsWordSeparators           = tree.ID(settingsHits, "settings-word-separators")
	hitSettingsContainerShellCommand    = tree.ID(settingsHits, "settings-container-shell-command")
	hitSettingsRightClickPaste          = tree.ID(settingsHits, "settings-right-click-paste")
	hitSettingsMiddleClickPaste         = tree.ID(settingsHits, "settings-middle-click-paste")
	hitSettingsCtrlVPaste               = tree.ID(settingsHits, "settings-ctrl-v-paste")
	hitSettingsInputClick               = tree.ID(settingsHits, "settings-input-click")
	hitSettingsLigatures                = tree.ID(settingsHits, "settings-ligatures")
	hitSettingsTerminalWheelZoom        = tree.ID(settingsHits, "settings-terminal-wheel-zoom")
	hitSettingsCommandBlocks            = tree.ID(settingsHits, "settings-command-blocks")
	hitSettingsSixelCompatMode          = tree.ID(settingsHits, "settings-sixel-compat-mode")
	hitSettingsShellIntegration         = tree.ID(settingsHits, "settings-shell-integration")
	hitSettingsWordWrap                 = tree.ID(settingsHits, "settings-word-wrap")
	hitSettingsAlternateScrollback      = tree.ID(settingsHits, "settings-alternate-scrollback")
	hitSettingsKeepMargins              = tree.ID(settingsHits, "settings-keep-margins")
	hitSettingsLatencyToggle            = tree.ID(settingsHits, "settings-latency")
	hitSettingsLinkDetect               = tree.ID(settingsHits, "settings-link-detect")
	hitSettingsLinkPlainClick           = tree.ID(settingsHits, "settings-link-plain-click")
	hitSettingsShareToggle              = tree.ID(settingsHits, "settings-share")
	hitSettingsSSHDebugToggle           = tree.ID(settingsHits, "settings-ssh-debug")
	hitSettingsMonitorAutoOpen          = tree.ID(settingsHits, "settings-monitor-auto-open")
	hitSettingsVaultForget              = tree.ID(settingsHits, "settings-vault-forget")
	hitSettingsVaultConvert             = tree.ID(settingsHits, "settings-vault-convert")
)

// Jump-host routing: its page and dialog.
var (
	hitProxyAdd                      = tree.ID(proxiesHits, "proxy-add")
	hitProxyEdit                     = tree.ID(proxiesHits, "proxy-edit")
	hitProxyStartStop                = tree.ID(proxiesHits, "proxy-start-stop")
	hitProxyRemove                   = tree.ID(proxiesHits, "proxy-remove")
	hitProxyDialogClose              = tree.ID(proxiesHits, "proxy-dialog-close")
	hitProxyDialogCancel             = tree.ID(proxiesHits, "proxy-dialog-cancel")
	hitProxyDialogSubmit             = tree.ID(proxiesHits, "proxy-dialog-submit")
	hitProxyDialogViaShell           = tree.ID(proxiesHits, "proxy-dialog-via-shell")
	hitProxyDialogNewTarget          = tree.ID(proxiesHits, "proxy-dialog-new-target")
	hitProxyDialogNewJump            = tree.ID(proxiesHits, "proxy-dialog-new-jump")
	hitProxyDialogViaHelp            = tree.ID(proxiesHits, "proxy-dialog-via-shell-help")
	hitProxyDialogRelay              = tree.ID(proxiesHits, "proxy-dialog-relay")
	hitProxyRowList                  = tree.Sub(proxiesHits, tree.Name("proxy-row"))
	hitProxyBatchAdd                 = tree.ID(proxiesHits, "proxy-batch-add")
	hitProxyBatchRemove              = tree.ID(proxiesHits, "proxy-batch-remove")
	hitProxyBatchToggleAll           = tree.ID(proxiesHits, "proxy-batch-toggle-all")
	hitProxyHubTabList               = tree.Sub(proxiesHits, tree.Name("proxy-hub-tab"))
	hitProxyBatchClose               = tree.ID(proxiesHits, "proxy-batch-close")
	hitProxyBatchCancel              = tree.ID(proxiesHits, "proxy-batch-cancel")
	hitProxyBatchSubmit              = tree.ID(proxiesHits, "proxy-batch-submit")
	hitProxyBatchSearch              = tree.ID(proxiesHits, "proxy-batch-search")
	hitProxyBatchCheckAll            = tree.ID(proxiesHits, "proxy-batch-check-all")
	hitProxyBatchClearAll            = tree.ID(proxiesHits, "proxy-batch-clear-all")
	hitProxyBatchOverwrite           = tree.ID(proxiesHits, "proxy-batch-overwrite")
	hitProxyBatchCheckList           = tree.Sub(proxiesHits, tree.Name("proxy-batch-check"))
	hitProxyTargetCheckList          = tree.Sub(proxiesHits, tree.Name("proxy-target-check"))
	hitProxyCheckAll                 = tree.ID(proxiesHits, "proxy-check-all")
	hitProxyRowCheckList             = tree.Sub(proxiesHits, tree.Name("proxy-row-check"))
	hitProxyRowSwitchList            = tree.Sub(proxiesHits, tree.Name("proxy-row-switch"))
	hitProxyRowEditList              = tree.Sub(proxiesHits, tree.Name("proxy-row-edit"))
	hitProxyRowDeleteList            = tree.Sub(proxiesHits, tree.Name("proxy-row-delete"))
	hitProxyBatchDelete              = tree.ID(proxiesHits, "proxy-batch-delete")
	hitProxyBatchStartAll            = tree.ID(proxiesHits, "proxy-batch-start-all")
	hitProxyBatchStopAll             = tree.ID(proxiesHits, "proxy-batch-stop-all")
	hitProxyBatchClearSel            = tree.ID(proxiesHits, "proxy-batch-clear-sel")
	hitProxyDeleteConfirmClose       = tree.ID(proxiesHits, "proxy-del-confirm-close")
	hitProxyDeleteConfirmCancel      = tree.ID(proxiesHits, "proxy-del-confirm-cancel")
	hitProxyDeleteConfirmSubmit      = tree.ID(proxiesHits, "proxy-del-confirm-submit")
	hitProxyBatchDeleteConfirmClose  = tree.ID(proxiesHits, "proxy-bdel-confirm-close")
	hitProxyBatchDeleteConfirmCancel = tree.ID(proxiesHits, "proxy-bdel-confirm-cancel")
	hitProxyBatchDeleteConfirmSubmit = tree.ID(proxiesHits, "proxy-bdel-confirm-submit")
)

// Known-host management: its page and dialog, with the rows and their checkboxes
// as lists of their own.
var (
	hitKnownHostsSearch        = tree.ID(knownHostsHits, "known-hosts-search")
	hitKnownHostsRefresh       = tree.ID(knownHostsHits, "known-hosts-refresh")
	hitKnownHostsDelete        = tree.ID(knownHostsHits, "known-hosts-delete")
	hitKnownHostsRetrust       = tree.ID(knownHostsHits, "known-hosts-retrust")
	hitKnownHostsSelectAll     = tree.ID(knownHostsHits, "known-hosts-select-all")
	hitKnownHostsPrevious      = tree.ID(knownHostsHits, "known-hosts-previous")
	hitKnownHostsNext          = tree.ID(knownHostsHits, "known-hosts-next")
	hitKnownHostsDialogDismiss = tree.ID(knownHostsHits, "known-hosts-dialog-dismiss")
	hitKnownHostsDialogClose   = tree.ID(knownHostsHits, "known-hosts-dialog-close")
	hitKnownHostsDialogCancel  = tree.ID(knownHostsHits, "known-hosts-dialog-cancel")
	hitKnownHostsDialogConfirm = tree.ID(knownHostsHits, "known-hosts-dialog-confirm")
	hitKnownHostRowList        = tree.Sub(knownHostsHits, tree.Name("known-host-row"))
	hitKnownHostCheckList      = tree.Sub(knownHostsHits, tree.Name("known-host-check"))
)

// SFTP: its page and the lists on it.
var (
	hitSFTPOpen            = tree.ID(sftpHits, "sftp-open")
	hitSFTPClose           = tree.ID(sftpHits, "sftp-close")
	hitSFTPUp              = tree.ID(sftpHits, "sftp-up")
	hitSFTPParentRow       = tree.ID(sftpHits, "parent-row")
	hitSFTPRefresh         = tree.ID(sftpHits, "sftp-refresh")
	hitSFTPContainerMenu   = tree.ID(sftpHits, "sftp-container-menu")
	hitSFTPFollowToggle    = tree.ID(sftpHits, "sftp-follow-toggle")
	hitSFTPDownload        = tree.ID(sftpHits, "sftp-download")
	hitSFTPUpload          = tree.ID(sftpHits, "sftp-upload")
	hitSFTPUploadDirectory = tree.ID(sftpHits, "sftp-upload-directory")
	hitSFTPNewFile         = tree.ID(sftpHits, "sftp-new-file")
	hitSFTPNewDirectory    = tree.ID(sftpHits, "sftp-new-directory")
	hitSFTPOpenEntry       = tree.ID(sftpHits, "sftp-open-entry")
	hitSFTPExecute         = tree.ID(sftpHits, "sftp-execute")
	hitSFTPRename          = tree.ID(sftpHits, "sftp-rename")
	hitSFTPMove            = tree.ID(sftpHits, "sftp-move")
	hitSFTPDelete          = tree.ID(sftpHits, "sftp-delete")
	hitSFTPChmod           = tree.ID(sftpHits, "sftp-chmod")
	hitSFTPChown           = tree.ID(sftpHits, "sftp-chown")
	hitSFTPChownDismiss    = tree.ID(sftpHits, "sftp-chown-dismiss")
	hitSFTPChownUserItem   = tree.Sub(sftpHits, tree.Name("sftp-chown-user"))  // + the match index
	hitSFTPChownGroupItem  = tree.Sub(sftpHits, tree.Name("sftp-chown-group")) // + the match index
	hitSFTPChmodBits       = tree.Sub(sftpHits, tree.Name("sftp-chmod-bit"))   // + the bit index
	hitSFTPChmodRecursive  = tree.ID(sftpHits, "sftp-chmod-recursive")
	hitSFTPDialogClose     = tree.ID(sftpHits, "sftp-dialog-close")
	hitSFTPDialogCancel    = tree.ID(sftpHits, "sftp-dialog-cancel")
	hitSFTPDialogSubmit    = tree.ID(sftpHits, "sftp-dialog-submit")
	hitSFTPDialogReplace   = tree.ID(sftpHits, "sftp-dialog-replace")
	hitSFTPDialogField     = tree.ID(sftpHits, "sftp-dialog-field")
	hitSFTPFolderBrowse    = tree.ID(sftpHits, "sftp-folder-browse")
	hitSFTPPickerUp        = tree.ID(sftpHits, "sftp-picker-up")
	hitSFTPPickerCrumbs    = tree.Sub(sftpHits, tree.Name("sftp-picker-crumb")) // + the ancestor index
	hitSFTPBreadcrumbList  = tree.Sub(sftpHits, tree.Name("sftp-breadcrumb"))
	hitSFTPEntryList       = tree.Sub(sftpHits, tree.Name("sftp-entry"))
	hitSFTPColumnList      = tree.Sub(sftpHits, tree.Name("sftp-column"))
	hitSFTPListBackground  = tree.ID(sftpHits, "sftp-list-background")

	// hitSFTPDrawerClose is the close button of the drawer a narrow window shows
	// the panel in. It is a hit of its own, apart from the backdrop that
	// hitSFTPClose dismisses the drawer with: one ID cannot name both targets.
	hitSFTPDrawerClose = tree.ID(sftpHits, "sftp-drawer-close")
)

// Remote resource monitoring owns a fixed hit outside every page range. Only
// the active terminal paints it, so it does not carry a session ID.
var hitRemoteStats = tree.ID(shellHits, "remote-stats") // The terminal's context menu owns a fixed range too: it is painted by the
// window, over every pane, for the session that raised it.
var (
	hitTerminalMenuDismiss        = tree.ID(terminalMenuHits, "terminal-menu-dismiss")
	hitTerminalMenuCopy           = tree.ID(terminalMenuHits, "terminal-menu-copy")
	hitTerminalMenuPaste          = tree.ID(terminalMenuHits, "terminal-menu-paste")
	hitTerminalMenuPasteSelection = tree.ID(terminalMenuHits, "terminal-menu-paste-selection")
	hitTerminalMenuSelectAll      = tree.ID(terminalMenuHits, "terminal-menu-select-all")
	hitTerminalMenuClearScreen    = tree.ID(terminalMenuHits, "terminal-menu-clear-screen")
	hitTerminalMenuClear          = tree.ID(terminalMenuHits, "terminal-menu-clear")
	hitTerminalMenuSplitRight     = tree.ID(terminalMenuHits, "terminal-menu-split-right")
	hitTerminalMenuSplitDown      = tree.ID(terminalMenuHits, "terminal-menu-split-down")
	hitTerminalMenuClosePane      = tree.ID(terminalMenuHits, "terminal-menu-close-pane")
	hitTerminalMenuFiles          = tree.ID(terminalMenuHits, "terminal-menu-files")
	hitTerminalMenuStats          = tree.ID(terminalMenuHits, "terminal-menu-stats")
	hitTerminalMenuReconnect      = tree.ID(terminalMenuHits, "terminal-menu-reconnect")
	hitTerminalMenuRestart        = tree.ID(terminalMenuHits, "terminal-menu-restart")
	hitTerminalMenuDisconnect     = tree.ID(terminalMenuHits, "terminal-menu-disconnect")
	hitTerminalMenuTransfer       = tree.ID(terminalMenuHits, "terminal-menu-transfer")
)

// The saved-passwords dialogs, and the boxes that offer to save.
var (
	hitVaultUnlockField   = tree.ID(vaultHits, "vault-unlock-field")
	hitVaultUnlockSubmit  = tree.ID(vaultHits, "vault-unlock-submit")
	hitVaultUnlockCancel  = tree.ID(vaultHits, "vault-unlock-cancel")
	hitVaultUnlockClose   = tree.ID(vaultHits, "vault-unlock-close")
	hitVaultUnlockDismiss = tree.ID(vaultHits, "vault-unlock-dismiss")
	hitVaultForgetConfirm = tree.ID(vaultHits, "vault-forget-confirm")
	hitVaultForgetCancel  = tree.ID(vaultHits, "vault-forget-cancel")
	hitVaultForgetClose   = tree.ID(vaultHits, "vault-forget-close")
	hitVaultForgetDismiss = tree.ID(vaultHits, "vault-forget-dismiss")
	hitPasswordSave       = tree.ID(vaultHits, "password-save")
	hitPasswordHint       = tree.ID(vaultHits, "password-hint")
	hitKeyPassphraseSave  = tree.ID(vaultHits, "key-passphrase-save")
)

var (
	hitPaneDividerList       = tree.Sub(shellHits, tree.Name("pane-divider"))
	hitPaneActivateList      = tree.Sub(shellHits, tree.Name("pane-activate"))
	hitPaneBarCloseList      = tree.Sub(shellHits, tree.Name("pane-bar-close"))
	hitEmptyPaneBarCloseList = tree.Sub(shellHits, tree.Name("empty-pane-bar-close"))
)

const ()

// TitlebarHeight is the height of the main window's bar: the strip the
// workbench paints under the traffic lights, with room for its tabs. The window
// gives it to the platform as the custom titlebar strip, so the lights are
// centered in it and dragging it moves the window.
const TitlebarHeight = float32(36)

// standaloneTitlebarHeight is the strip of a detached content window (a file
// transfer, editor, tools or note window). It follows the platform's own title
// strip instead of the main window's taller tab bar.
const standaloneTitlebarHeight = float32(28)

const (
	windowBarHeight = TitlebarHeight
	infoBarHeight   = float32(34)
	navigationWidth = float32(204)
	popupLayer      = uint16(300) // a popup inside a page: above the page's text, below dialogs
	// A layer paints all its shapes and then all its text, so two overlays on
	// one layer are not stacked: the earlier one's text lands on the later
	// one's surface. Drawers paint before the modal pass, so they take a layer
	// below dialogLayer and never share it with a dialog.
	drawerLayer = uint16(500)
	// A floating AI approval card sits above drawers so an open monitor drawer
	// never covers it, and below dialogs so modals stay on top.
	aiApprovalPopupLayer = uint16(550)
	dialogLayer          = uint16(600)
	// hoverCardLayer is a page's pointer preview: above the page's menus, below
	// the tooltip so the tooltip's text never shares a layer with another
	// overlay.
	hoverCardLayer = uint16(800)
	// A running terminal transfer floats above dialogs and the hover card, so
	// using the rest of the window does not cancel it, and below tooltips.
	transferProgressLayer = uint16(850)
	tooltipLayer          = uint16(900)
)

const (
	sectionHosts uint8 = iota
	sectionTerminal
	sectionKeys
	sectionForwards
	sectionProxies
	sectionSettings
	sectionKnownHosts
	sectionSnippets
	sectionNotes
	// sectionDebug is the development-only component gallery: its page is built
	// only with the dev tag (see debug.go), but the section keeps its place so
	// the other sections do not renumber between builds.
	sectionDebug
	sectionDashboard
	// sectionSessionLogs is the local connection journal. It comes after the
	// monitor page and keeps its place even in builds whose page is hidden, so
	// the other sections do not renumber.
	sectionSessionLogs
	// sectionSFTP is a file-manager tab opened in the main window. It comes last
	// so existing section values stay stable.
	sectionSFTP
	// sectionWorkspaces is the saved-workspace library. It follows the existing
	// section values so adding it does not renumber them.
	sectionWorkspaces
	// sectionDocument is a file or note editor hosted as a tab in the main window.
	sectionDocument
)

// State owns the complete interactive state of the window.
// Paint reads it synchronously and never starts work or allocates background
// resources.
type State struct {
	connectionTimings   connectionTimingsDialog
	lockUI              appLockUI
	cancelLockAction    context.CancelFunc
	cancelSync          context.CancelFunc
	syncGeneration      uint64
	appProtection       *applicationProtection
	profileDeferred     bool
	afterProfileUnlock  func()
	protectedChildren   []*app.ContentWindow
	dashboard           dashboardState
	clipboardGeneration atomic.Uint64
	// clipboardDirty says the system clipboard changed since the desktop
	// sessions were last offered it. It is set from any goroutine
	// (ClipboardChanged) and cleared on the window's thread (Wake).
	clipboardDirty      atomic.Bool
	clipboardHold       desktopClipboardHold
	clipboardImageCache desktopClipboardImageCache
	// desktopPromise is the clipboard file promise when this window is not in
	// a group; a grouped window uses the group's copy.
	desktopPromise desktopPromisedClipboard
	// hostCatalog is the hosts, jump routes, keys, outbound proxy and timeouts a
	// connection is resolved from; the headless MCP server builds one too.
	hostCatalog
	fileWindows       fileWindowManager
	fileNotices       fileNotices
	revealResults     chan revealResult
	revealBusy        bool // only the window thread changes it; a worker returns over revealResults
	inputConfirmation terminalInputConfirmation
	// pasteReview holds the multi-line paste confirmation; see paste_review.go.
	pasteReview pasteReviewUI
	// reveal is which password fields show their text rather than bullets.
	reveal secretReveal
	// sftpWorkspace is the singleton dual-pane multi-tab SFTP workspace hosted
	// in the pinned top SFTP tab.
	sftpWorkspace            *sftpWindow
	sftpWorkspaceInitialized bool
	// containerBudgets hands every container view on one host transport the same
	// session channels, so two views cannot together exceed what the transport's
	// session limit allows. Tabs that share a connection share its transport.
	containerBudgetMu sync.Mutex
	containerBudgets  map[any]*containerChannelBudget
	documentTabs      []*fileDocument
	activeDocumentTab uint32
	nextDocumentTabID uint32
	documentTabRect   gfx.Rect
	// settingsTab is the settings page's tab on the window bar. It is open from
	// the moment settings are opened until the tab is closed, and whenever the
	// settings section is in front it is open.
	settingsTab bool
	// settingsTabAnchor is the tab the settings page follows on the bar; zero
	// leaves it last. When that tab is gone the settings tab comes back last.
	settingsTabAnchor     windowTab
	fileTabOptions        []components.TabOption
	windowTabOptions      []components.TabOption
	fileTabStrip          tabStrip
	fileManagerRect       gfx.Rect
	remoteWindows         []*remoteToolsWindow
	remotePanelWidth      [2]float32
	remotePanelRects      [2]gfx.Rect
	remotePanelDrawerOpen [2]bool
	remotePanelOverDraw   [2]func(*ui.DrawContext)
	// preferredDrawerPanel remembers which workspace panel (Monitor, Files,
	// Processes, or Containers) should claim the single modal drawer slot when
	// a narrow viewport cannot dock more than one of them side by side.
	preferredDrawerPanel sidePanel
	remoteWindow         *remoteToolsWindow  // set only on a native tool window's isolated presenter
	x11                  *x11Windows         // built-in X11 display server, created on first use
	x11Mu                sync.Mutex          // guards the lazy creation of x11, which TCP clients also start
	x11Server            x11fwd.ServerMode   // local X server for forwarded X11 sessions
	x11RemoteMode        x11RemoteAccessMode // reach of the built-in X11 server's TCP port
	x11Display           int                 // display number of that port: TCP 6000+x11Display
	x11AllowedHosts      []string            // other computers the user allowed to connect
	x11DisplayEdit       numberStepperEdit
	x11RemoteErr         *x11RemoteError
	x11Remote            *x11RemoteManager // own listener when the window has no Group
	x11Access            x11AccessState    // pending "allow this device" questions
	closed               bool
	// saveBlocked is set when the state file came from a newer build: nothing is
	// ever written over it. stateNotice is the dialog that tells the user why a
	// state file was not loaded as it was.
	saveBlocked bool
	// saveRetrying is set while a conflicted save refreshes and retries, so the
	// refresh's own save does not start a second round.
	saveRetrying bool
	persisted    persisted
	persist      persistQueue
	// pristine is what a state with nothing saved holds, read before any profile
	// is: the values Restore defaults puts back.
	pristine savedState
	// syncDelay and syncRetryBase are how long a change and a failed sync wait
	// before the next sync; syncPending says the start-up sync is still due.
	syncDelay, syncRetryBase time.Duration
	syncPending              bool
	// starting is set while the window is being made, before it has read the
	// assistant's database; pauseSave holds saving off while the window
	// is bringing in records that are already stored.
	starting  bool
	pauseSave int
	// windowID is which window of this run this is. Its tabs, the deck they fill,
	// where it sits and what it shows are filed under that number, so no other
	// window's save can replace them.
	windowID          int
	stateNotice       stateNotice
	profileRetry      <-chan *profileLoad
	developmentImport developmentImport
	stateFileOutcome  string // how the saved state was read at start, for diagnostics
	sessions          []Session
	// primaryOwner is used when this window is not part of a shared group.
	primaryOwner terminalPrimaryOwner
	// pumpWindow is when the parse window every session of one Wake shares runs
	// out, and pumpOpen that a Wake has opened it; see pumpBudget. A Wake that
	// pumps several panes parses under one budget, not one per pane.
	pumpWindow    time.Time
	pumpOpen      bool
	tabOptions    []components.TabOption
	workspaceTabs []layoutcore.WorkspaceInfo
	// tabHostTitles holds the connection list each split tab last showed; see
	// multiHostTabLabel.
	tabHostTitles []tabHostTitle
	// Each entry is the index of the first pane of a tab in panes.
	workspacePaneTabActive  int
	workspacePaneTabIndices []int
	// workspacePaneTabsBox is the page Tabs this paint declared (none while
	// the workbench names the tabs itself), and
	// workspacePaneTabsHits the scope its tabs' hits are items of, found
	// once the page has painted them: what a right click on a tab names.
	workspacePaneTabsBox  ui.Box
	workspacePaneTabsHits gfx.Scope
	// How the window's own tab strip lays out, scrolls and labels its tabs.
	tabStrip               tabStrip
	windowBarScroll        windowBarScroll
	tabOrientation         tabOrientation
	horizontalTabWidth     int
	horizontalTabWidthMode horizontalTabWidthMode
	tabDoubleClick         tabDoubleClickAction
	tabHoverDelayMS        int
	tabHover               windowTabHover
	tabNumbers             bool // each tab shows its place number next to the name
	tabIconsHidden         bool // the tab icons are hidden, keeping the label and the connection light
	tabIPSuffix            bool
	numberDuplicateTabs    bool
	// hiddenNav is the set of page rows the sidebar leaves out. Hiding is the
	// entry only: the page keeps its section, shortcuts and command entry.
	hiddenNav navHidden
	// navRows is the sidebar's pages in the order the user arranged them in
	// Settings. nil is the order sidebarPages declares, which writes nothing.
	navRows []sidebarPage
	// terminalOnly is the terminal-only interface: the window keeps its local
	// terminals and leaves out every page, panel and tool of host management
	// (see terminal_only.go). It covers the other preferences without changing
	// them, so turning it off brings the window back as it was.
	terminalOnly     bool
	appNavigation    appNavigationState
	rdpFloatingHosts bool
	rdpConfirmFiles  bool
	exactSearch      bool
	// elevated is set for the window of an elevated copy of the program, and
	// elevatedShell is the shell its first terminal still has to start (elevated.go).
	elevated           bool
	elevatedShell      string
	sidebarEditor      sidebarSettingsUI
	verticalTabs       verticalTabs
	tabMenu            tabMenu
	tabPickerOpen      bool
	tabPickerIDs       []gfx.ID
	hostMenu           hostMenu
	hostPrivacy        hostPrivacyState
	localShellPicker   localShellPicker
	snippetMenu        snippetMenu
	sftpMenu           sftpMenu
	panelContainerMenu sftpContainerMenu
	sftpHeaderMenu     sftpHeaderMenuRequest
	fileProperties     sftpFileProperties
	popups             popupMenus
	selectedHostID     uint32
	hostRevealID       uint32
	activeSessionID    uint32
	nextSessionID      uint32
	nextHostID         uint32
	nextLinkOrigin     uint64
	nextIdentityID     uint32
	nextForwardID      uint32
	nextForwardStartID uint64
	nextProxyID        uint32
	forwards           []forwardRecord
	// forwardTunnels are the SSH transports forwards use when no open tab
	// carries one. They have no terminal and are never saved.
	forwardTunnels []*forwardTunnel
	// webBrowsers are the SSH browser windows web links opened through a jump
	// route; they have no terminal or tab and live while their browser does.
	webBrowsers          []*webRouteBrowser
	selectedIdentityID   uint32
	selectedForwardID    uint32
	selectedProxyID      uint32
	forwardList          ui.ListState
	forwardRowDecl       func(ui.ListRow)
	forwardBrowsers      []forwardBrowserRow
	keysTable            ui.TableState
	credentialsTable     ui.TableState
	keySelection         keychainSelection
	credentialSelection  keychainSelection
	keychainDeleteReview keychainDeleteReview
	credentialRows       credentialTableSource
	credentialColumns    [3]components.TableColumn
	// Each Keychain tab keeps its own checked rows and keyboard cursor.
	keychainTab, keychainChoice uint8
	keychainTabLabel            func(uint8) string
	selectedCredentialID        string
	// hostKeyDeploy runs one batch of public-key installs; its view is the
	// dialog's selection and results.
	hostKeyDeploy     hostKeyDeployment
	hostKeyDeployView hostKeyDeployView
	proxyList         ui.ListState
	proxyRowDecl      func(ui.ListRow)
	keysRows          keyTableSource
	// forwardColumns are the row's five data columns and the one its actions
	// keep at the end.
	forwardColumns         [6]components.TableColumn
	forwardHeadings        [6]string
	keysColumns            [5]components.TableColumn
	proxyColumns           [6]components.TableColumn
	proxyHeadings          [6]string
	proxyFilteredIndices   []int
	selectedBastionJumpID  uint32
	selectedBastionTargets map[uint32]bool
	proxyChecked           map[uint32]bool
	proxyPendingDeleteID   uint32
	proxyDeleteFromForm    bool
	bastionHubs            []bastionHub
	bastionAllChipText     string
	bastionAllCountText    string
	proxyBatch             proxyBatchAssociateDialog
	activeSection          uint8
	activeSectionEpoch     uint64
	hostFilterOn           bool   // only the group named hostFilter is listed
	hostFilter             string // a group name; empty is the unnamed bucket
	hostFilterMenu         bool   // the chips that did not fit, as a menu
	hostFilterHidden       int    // the first of hostChips whose chip is in that menu
	hostChips              []int  // the groups that get a chip, as indexes of hostGroups
	chipMenu               hostChipMenu
	filterMoreButton       gfx.Rect
	hostTotalDigits        string
	groupMenu              groupMenuAnchor // where the Move group picker opens
	moveGroups             *hostMoveGroupMenu
	// hostGroupCopy makes the group picker's choice a destination for copies
	// rather than for moves; hostClipboard is what Paste duplicates.
	hostGroupCopy     bool
	hostClipboard     []uint32
	hostBlankMenu     hostBlankMenu
	hostSelectionText string
	// inputGapNote is the last terminal input gap reported to the log, so a
	// paint that keeps asking for a surface that cannot exist logs it once.
	inputGapNote       string
	hostScopeSelection hostScopeSelection
	hostSelections     []uint32
	hostActionIDs      []uint32
	// hostDeleteEmptyGroups is the delete dialog's choice to take the groups
	// the deletion empties with it.
	hostDeleteEmptyGroups bool

	hostGroups    []hostGroup
	hostSide      hostCatalogSide
	hostLoginHint hostDefaultUserHintCache
	hostsPanel    hostsPanel
	adbMirroring  map[string]bool
	// panelDocks is the edge each side panel is docked to (dock_plan.go), and
	// dockDragPanel is 1 plus the panel whose divider the pointer holds.
	panelDocks     [sidePanelCount]panelDock
	moduleWindows  moduleWindowsState
	dockDragPanel  uint8
	panelDockMenu  panelDockMenu
	pinnedSFTPMenu pinnedSFTPMenu
	panelDockDrag  panelDockDrag
	panelDockDraw  func(*ui.DrawContext)
	// dockDragFrom and dockDragStart are the pointer's position along the drag
	// and the panel's size across its edge when the press began.
	dockDragFrom, dockDragStart float32
	// dockDragWorkspace is the workspace whose panel the drag sizes; a drag does
	// not follow the user into another one.
	dockDragWorkspace layoutcore.WorkspaceID
	// dockStackDragPanel is 1 plus the lower panel of a stack whose divider the
	// pointer holds; dockStackDragFrom and dockStackDragStart are the pointer's Y
	// and the top panel's share when the press began.
	dockStackDragPanel                    uint8
	dockStackDragFrom, dockStackDragStart float32
	dockStackDragWorkspace                layoutcore.WorkspaceID
	mux                                   muxPanel
	hostSideRows                          []hostSideRow
	hostTreeRows                          []hostTreeRow
	hostList                              hostCatalogList
	hostDetail                            hostDetailState
	hostGridDrag                          hostGridDrag
	hostsScroll                           float32
	tabDrag                               tabDrag
	// tabGhost is where the dragged tab was last drawn, and tabLanding the tab
	// just dropped, which slides from there to its slot on the next paint.
	tabGhost      gfx.Point
	tabLanding    gfx.ID
	tabPreview    tabPreview
	foreign       tabDrag // another window's tab being dragged over this one
	frame         func() (gfx.Rect, bool)
	windowVisible func() bool
	windowTitle   windowTitleControl
	systemKeys    systemKeyCapture
	winChrome     windowChrome
	// desktopFocus is the picture of the remote desktop that asked in this
	// paint for the keyboard back; claimDesktopFocus decides at the end of the
	// paint, once every control the click may have focused is declared.
	desktopFocus gfx.ID
	// desktopBar is a fullscreen remote desktop's floating bar: whether its pin
	// keeps it visible, the edge it is docked to, and where the pointer is in the
	// strip and the bar that reveal it. See desktop_fullscreen.go.
	desktopBar desktopFullscreenBar
	// desktopAwake says this window already holds the sleep request for a visible
	// remote desktop; see keepAwakeForDesktop.
	desktopAwake                           bool
	hostView                               hostViewMode
	hostOrder                              hostOrderMode
	hostOrderMenu                          bool
	hostFields                             hostListFields
	hostFieldsMenu                         bool
	hostOrderButton                        gfx.Rect
	hostSort                               hostSortState
	bg                                     backgroundState
	backgroundDecoding, backgroundBlurring bool
	hostsContent                           float32
	hostGroupMenu                          bool
	importMenu                             bool
	// keysMenu is the open menu under the Keychain page's Add Key button.
	keysMenu bool
	// keysMore is the open menu under the Keychain page's More button, and
	// keysRowMenu the one a right click opened on a key's row, at keysRowMenuAt.
	keysMore, keysRowMenu bool
	keysRowMenuAt         gfx.Point
	// keysSelectionMenu and credentialsSelectionMenu are the batch-action menus
	// of the corresponding table while multiple rows are selected.
	keysSelectionMenu, credentialsSelectionMenu bool
	// credentialRowMenu is the context menu opened on an identity row in the
	// Keychain page, at credentialRowMenuAt.
	credentialRowMenu   bool
	credentialRowMenuAt gfx.Point
	hostsBounds         gfx.Rect // the hosts page as last painted; the menus anchor to it
	hostsGridViewport   gfx.Rect // the card grid's absolute viewport as last painted
	terminalMenu        terminalMenu
	ghostMenu           ghostMenu
	hostGroupEditor     text.Editor
	groupActions        hostGroupActions
	tabRename           tabRename
	tabInline           tabInline
	// hostsSearchFocusDone records that the first paint of this window has
	// decided where the keyboard goes; an empty window hands it to the hosts
	// search box, where its first connection is named.
	hostsSearchFocusDone bool

	// pendingFocus asks the click that just ran for the keyboard, for a click
	// that opened a field of its own and has no event result to carry it out.
	pendingFocus       gfx.ID
	tabsClose          tabsClose
	sessionLink        sessionLink
	hostDialogMode     hostDialogMode
	hostDialogID       uint32
	hostDialogOriginal *Host
	ruleDelete         ruleDelete
	ruleManager        ruleManagerUI
	hostTest           hostTest
	hostDialogText     string
	identityCountText  string
	forwardCountText   string
	forwardStarts      chan forwardStartResult
	proxyCountText     string
	hostImportResult   hostImportResult
	tailscale          tailscaleUI
	sessionImport      sessionImportPreview
	hostCatalogExcel   hostCatalogExcelImport
	mobaEncoding       mobaEncodingPrompt
	fileZillaFTPMode   fileZillaEncryptionPrompt
	knownHosts         knownHostsView
	// selectedWorkspaceTemplateID is the template the library will apply next.
	// It is view state only and is not persisted.
	selectedWorkspaceTemplateID   string
	workspaceLibraryExpanded      bool
	workspaceLibraryPointerID     string
	workspaceLibraryDrag          ui.DragState
	workspaceLibraryDrop          func(gfx.ID, gfx.ID)
	workspaceLibraryScroll        float32
	workspaceLibraryScrollSynced  float32
	workspaceLibraryBounds        gfx.Rect
	workspaceLibraryContent       float32
	workspaceTemplateMoreBounds   []gfx.Rect
	workspaceTemplateMenu         workspaceTemplateMenu
	workspaceTemplateDelete       workspaceTemplateDelete
	workspaceCommandEdit          workspaceCommandInline
	workspaceTemplateFocusPending gfx.ID
	// workspaceHeaderFocusPending is where the keyboard returns after a header
	// menu closes; the pane painter applies it once the page has painted.
	paneMaximizeHints           [5]string
	focusTabs                   workspaceFocusTabs
	workspaceHeaderFocusPending gfx.ID
	workspaceDraft              workspaceDraft
	// workspaceHeaderPlan and workspaceHeaderSlots are what the managed
	// workspace's header declaration leaves for its painter.
	workspaceHeaderPlan  workspaceHeaderPlan
	workspaceHeaderSlots workspaceHeaderPaint
	workspaceHeaderMenu  workspaceHeaderMenuState
	workspacePaneTools   workspacePaneTools
	workspaceLayoutDraft workspaceArrangement
	workspaceCardRegions []workspaceCardRegion
	workspaceCardDrag    workspaceCardDrag
	workspaceHeaderPanes [layoutcore.MaxPanes]layoutcore.Pane
	// temporaryWorkspaceLayouts marks workspaces opened from the temporary
	// selector and keeps the column count needed to save their current shape.
	temporaryWorkspaceLayouts map[layoutcore.WorkspaceID]layoutcore.LayoutSpec
	// managedWorkspaceLayouts marks workspaces launched from the workspace
	// feature and keeps their current grid column count for the in-app header.
	managedWorkspaceLayouts map[layoutcore.WorkspaceID]layoutcore.LayoutSpec
	workspaceSave           workspaceSave

	chrome chromeLayout

	// area: AI panel

	// search is the box beside Connect: typing narrows the host list, and
	// Connect opens what it holds. visible lists the indexes into hosts that
	// match it; it is rebuilt when the text or the host list changes.
	search               text.Editor
	visible              []int
	visibleQuery         string
	hostSearchType       hostConnectionType
	hostSearchTag        string
	hostTagChoices       []string
	hostSearchGroups     hostSearchGroups
	visibleHosts         int
	status               string
	language             i18n.Language
	languageChosen       bool // the user picked it; until then it follows the system
	messages             i18n.Messages
	editMenu             ui.EditMenuLabels // the words of every text field's edit menu, which each window's page points at
	modal                modalKind
	modalSession         uint32
	dialogError          string
	dialogErrorSelection ui.TextSelectionState // what the user selected of dialogError, to copy it
	editor               hostEditor
	forwardEditor        forwardEditor
	forwardDialogError   string
	proxyEditor          proxyEditor
	proxyDialogError     string
	options              Options
	// post runs work on the window thread; nil uses ai.inbox, which Wake drains.
	post func(func())
	// setMenuBar installs the macOS menu bar; menuBarSig is the state it was
	// built for, so Wake rebuilds it only when enablement or language changed.
	setMenuBar           func([]app.Menu) error
	menuBarSig           string
	menuBarTerminalInput bool
	menuBarInactive      bool
	windowInactive       bool
	keyboardFocus        gfx.ID // the focused control reported by Viva during paint
	appearance           appearance
	appearanceMode       appearanceMode
	applicationTheme     applicationTheme
	applicationThemeUI   applicationThemeControls
	cornerStyle          cornerStyle
	windowButtons        windowButtonStyle
	terminalTransparency ui.SliderState
	// terminalBlur is the radius in points where the platform honors one, and
	// an on/off value elsewhere: zero leaves the window unblurred.
	terminalBlur ui.SliderState
	// playback is the recording being played, while its dialog is open.
	playback *recordingPlayback
	// windowComposited is whether the desktop really shows through the window,
	// as the platform reported when it opened: the setting means nothing without it.
	windowComposited atomic.Bool
	iconColor        iconColor
	iconArt          iconArtwork
	logoSize         logoSize
	networkProxy     networkProxyMode
	// sshBrowser is the Chromium-family browser the SSH tab's browser opens.
	// Automatic takes the first one installed.
	sshBrowser          sshbrowser.Family
	lookupSystemProxy   func() systemproxy.Settings
	stopAppearanceWatch func()
	stopLinkWatch       func()
	linkPending         atomic.Bool
	linkUp              atomic.Bool
	terminalOption      terminalOptionMode
	recentConnectSort   bool
	// localShellsExpanded is whether the new-tab picker lists every shell under
	// the Local Terminal row instead of folding them behind its arrow. Like the
	// sort beside it, it is the user's choice and the picker opens the way they
	// left it.
	localShellsExpanded bool
	recentConnections   map[string]time.Time
	sftpLastDirs        map[string]savedSFTPLastDir
	// restoring is set while restore applies a loaded profile. Listings it
	// starts (a restored workspace may open a local folder immediately) must
	// not record last directories or save a half-restored state.
	restoring  bool
	localShell string // executable on this computer; empty uses the platform default
	// localStartupCommands is the line each local shell types once it starts, by
	// the choice path it was started with (an executable or a WSL distribution).
	// It is this computer's own: another computer runs other shells, and the
	// commands set up its character set and the like.
	localStartupCommands map[string]string
	// localShellArgs is the line of launch arguments each local shell program
	// starts with, by the same key; this computer's own, like the commands.
	localShellArgs map[string]string
	// localShellEnv is the environment variables each local shell program adds
	// to what it inherits, one NAME=value per line, by the same key; this
	// computer's own, like the arguments.
	localShellEnv map[string]string
	// localCustomShells are the shells the user added by hand for programs
	// Motty does not detect. They appear in the shell lists after the detected
	// ones, and their arguments, environment and startup command are kept in
	// the maps above under their paths.
	localCustomShells []localCustomShell
	// localStartupDialog is the popup that edits one shell's startup command.
	localStartupDialog localStartupDialog
	// desktopResolution is the popup that types a custom remote resolution for
	// an open RDP session.
	desktopResolution  desktopResolutionDialog
	localStart         localStartPolicy
	closedLocalTabs    []closedLocalTab
	lastLocalDirectory string // where a local shell last was; a new local terminal starts there when no local tab is in front
	localShellMenu     localShellSelect
	// hiddenShells are the shells the pickers leave out, by their choice path.
	// An entry whose shell this computer stops detecting simply sits unseen:
	// lists follow detection, so an uninstalled shell is gone either way, and
	// one that returns comes back hidden until the eye opens it again.
	hiddenShells     []string
	editorMenu       editorSelect
	terminalFontSize float32
	// terminalFontSizeBase is the size chosen in settings. Ctrl+0 returns to it
	// after a zoom shortcut or wheel changed the running terminalFontSize.
	terminalFontSizeBase        float32
	terminalFontFace            gfx.MonoFace
	terminalLineHeight          ui.SliderState
	terminalScrollback          int
	terminalScrollbackUnlimited bool
	scrollbackEdit              numberStepperEdit
	autoLogFileSizeEdit         numberStepperEdit
	autoLogKeepEdit             numberStepperEdit
	syncKeepEdit                numberStepperEdit
	workspacePanesEdit          numberStepperEdit
	workspaceMaxPanes           int
	terminalFindPrefs           terminalFindPreferences
	findSettingsUI              terminalFindSettingsUI
	// terminalFindHistory is the recent find queries the find field walks with
	// the Up and Down keys, most recent first.
	terminalFindHistory []string
	// terminalZoomSaveTimer coalesces a primary+wheel burst into one save once the
	// gesture settles; see scheduleTerminalZoomSave.
	terminalZoomSaveTimer *time.Timer
	// wheelTurnedAt is the window's clock when the wheel last turned, and
	// wheelZoomGesture whether the gesture that notch belongs to may resize the
	// font; see terminalWheelZoomGesture. They belong to the window, not a pane:
	// momentum notches keep arriving after a tab or pane switch, and the
	// terminal there would otherwise take its first notch with the primary
	// modifier held for the start of a zoom gesture (issue #3839). wheelTurned
	// tells a gesture's first notch from its next one: the clock may read zero,
	// as it does in a window that has none.
	wheelTurnedAt    time.Duration
	wheelTurned      bool
	wheelZoomGesture bool
	// interfaceTextSize is the body text size the user chose, in logical pixels:
	// the size the whole window's text is drawn at, apart from the terminal's own
	// font size.
	interfaceTextSize   interfaceTextSize
	terminalCursorStyle terminalCursorStyle
	// terminalCursorProgram records whether a program may change the cursor
	// shape with DECSCUSR. Zero keeps the user's shape, so the block PowerShell
	// asks for through ConPTY does not cover spaces and backspaced cells.
	terminalCursorProgram bool
	connectionReconnect   reconnectPolicy
	sshDebugLog           atomic.Bool
	// sshDebugLogProcess is shared by every window of the process, so a
	// connection's runtime check always reads the same switch even when the
	// window that opened it reloaded or closed.
	sshDebugLogProcess    *atomic.Bool
	pendingSSHDebugLog    *bool // Snapshot override until the save succeeds.
	defaultSSHPort        int
	sshPortEdit           numberStepperEdit
	connectionTimeoutEdit numberStepperEdit
	defaultSSHUsername    string
	sshUsernameField      ui.Field
	sshPromptUsername     bool
	globalLoginCommand    string
	sshHostDefaults       newSSHHostDefaults
	closeOnEnd            closeOnEndPolicy
	restoreConnect        restoreConnectPolicy
	// The password dialog's initial save choice belongs to this device.
	sshSavePasswordByDefault bool
	// What a launch opens once, from the first Wake (see openStartupSessions):
	// a local terminal, and the saved hosts to connect, by catalog id.
	// startupLocal opens the machine's default local terminal at a launch;
	// startupShell opens a specific one of the local shells instead. At most
	// one of the two holds.
	startupLocal bool
	startupShell string
	startupHosts []string
	// startupEnabled is the feature switch of what a launch opens: off, the
	// launch opens nothing but the choices are kept for when it turns on again.
	startupEnabled bool
	// startupLocalPrepared names the local session opened before the native
	// window's first paint. The first Wake consumes it so it does not open a
	// duplicate local tab or focus a different restored tab.
	startupLocalPrepared uint32
	// startupReuse also applies to ordinary host opens. An explicit new tab,
	// pane, or duplicate still starts a separate session.
	startupReuse  bool
	startupPicker struct {
		open bool
		// shown says the last paint declared the menu, so closing it saves once.
		shown bool
	}
	// sizedForLink says this window was opened at the content size its launch
	// argument's link asked for. That link consumes it once and opens here.
	sizedForLink bool
	openFTP      func(context.Context, Host, string) (*ftpclient.Client, error)
	// openStream opens the stream of a Telnet or serial host; tests replace it.
	openStream func(context.Context, streamRequest) (Shell, error)
	// dialDesktop opens the remote desktop of a VNC host; tests replace it.
	dialDesktop func(context.Context, desktopRequest) (desktop.Session, error)
	// transfers is the file-panel transfer center. A terminal transfer lives on
	// its session, so several tabs can move files at once.
	transfers transferCenter
	// sftpClip is the copied server files when this window has no Group; with a
	// Group, the clipboard is shared by every window of the process.
	sftpClip sftpClipboard
	// foreignFileTab is the file tab another window's drag would land in, or
	// zero. It highlights the tab while the drag is over it.
	foreignFileTab uint32
	xy             xySetup
	// Requests from outside to connect (see launch.go), the link being asked
	// about, and the update check.
	launchBacklog      [][]string
	launchTarget       connection
	update             updateState
	updateAtStart      bool
	updateAutoDownload bool
	updateStarted      bool
	loginOn            bool
	closeAction        closeAction
	// keepWindows is what quitting does with this window's record for the next
	// launch: keep it, discard it, or ask first.
	keepWindows keepWindowsPolicy
	// quitKeepWindows is the open question of the ask policy.
	quitKeepWindows quitKeepWindowsPrompt
	relaunchAction  relaunchAction
	// The file panel's settings and the folders kept for each host.
	sftpParallel         int
	sftpKeepTimesOff     bool
	sftpCompressFolders  bool
	sftpFollowOff        bool
	sftpTerminalFollow   bool
	sftpPathInput        bool
	sftpLocalDoubleClick string
	sftpRenameOnClick    bool
	sftpPanelAutoOpen    bool
	// sftpPinnedTab shows the top-bar File transfer tab even while no transfer
	// sub-tab is open. Off by default: entering the workspace from a session,
	// host or the command palette reveals the tab until all sub-tabs close.
	// sftpPinnedTabDismissed hides a tab closed in this window, including one
	// shown by default, until the workspace is entered again or the app restarts.
	sftpPinnedTab          bool
	sftpPinnedTabRevealed  bool
	sftpPinnedTabDismissed bool
	sftpDirectoryTree      bool
	// sftpShowHidden and sftpLocalShowHidden are the last visibility choices of
	// the server and this computer's file panes: the next pane of each side
	// opens the way the last one was left. A server lists its dotfiles by
	// default, while this computer's own pane hides them.
	sftpShowHidden      bool
	sftpLocalShowHidden bool
	sftpDefaultSort     int

	sftpClearCompleted      bool
	sftpTransferAutoOpenOff bool
	// directCopies are the queued server-run copies that can still fall back
	// to a streamed one, by the destination view and worker transfer id. The
	// callback reports whether the relayed copy was queued.
	directCopies map[directCopyKey]func() bool
	// filePreviewMB bounds what a document window loads, in megabytes. The Files
	// settings choose it with a stepper that has no upper bound.
	filePreviewMB      int
	filePreviewEdit    numberStepperEdit
	editorTabLimit     int
	editorTabLimitEdit numberStepperEdit
	sftpColumns        sftpColumnPreferences
	sftpHeaderTexts    [sftpColumnCount]sftpHeaderText
	// sftpTypeIcons is the system icon of each file extension, shared by every
	// row and every listing. A nil map means none has been asked for yet.
	sftpTypeIcons map[string]*fileIconSlot
	// Column widths are keyed by their identity, so a reordered column keeps its width.
	// sftpColumnModifiedText and sftpColumnShortText are what the modification
	// time and its year-less form measure at the current interface font and
	// text size, refreshed on every paint.
	sftpColumnDraggedWidths     sftpColumnMetrics
	sftpColumnWidthsChosen      bool
	sftpColumnNameMinWidth      float32
	sftpColumnDrag              sftpColumnHeaderDrag
	sftpColumnModifiedText      float32
	sftpColumnShortText         float32
	sftpFilesSettings           sftpFilesSettingsCache
	sftpDownloadDirectory       string
	sftpDownloadByHostDate      bool
	terminalReceiveQuiet        bool // terminal receives skip the offer dialog; needs a default download folder
	szOverwrite                 bool
	sftpDropRZOff               bool           // dropped terminal files use SFTP instead of rz
	defaultEditor               ExternalEditor // Motty, the system app, VS Code, Zed or a custom executable
	defaultEditorOpensFiles     bool           // false until Default editor also chooses remote double-clicks
	customEditorPath            string
	monitorRect                 gfx.Rect
	monitorUI                   monitorPageUI
	monitorMenu                 bool
	monitorMenuSession          uint32
	monitorWidth                float32
	monitorPanelAutoOpen        bool
	sftpPanelWidth              float32
	sftpDrawerMiddleClick       bool
	sftpBookmarks               []sftpBookmark
	sftpLocalBookmarks          []string
	secrets                     secretsUI
	vaultSSHAgent               *sshagent.Service
	vaultSSHAgentBroker         *sshagent.Broker
	vaultSSHAgentEnabled        bool
	vaultSSHAgentRequests       chan sshAgentSignRequest
	vaultSSHAgentPending        *sshAgentSignRequest
	vaultSSHAgentShells         []vaultSSHAgentShell
	vaultSSHAgentShellPath      string
	vaultSSHAgentShellCheck     uint64
	vaultSSHAgentShellRunning   bool
	vaultSSHAgentShellTestIndex int
	vaultSSHAgentShellCancel    context.CancelFunc
	shareConnections            shareConnectionsPolicy
	tooltip                     components.HoverTooltip
	selectTypeahead             selectTypeahead
	restorePending              bool                   // restored tabs have not yet been connected (see connectRestoredSessions)
	forwardStartPending         bool                   // saved auto-start forwards have not yet been started (see startAutoStartForwards)
	savedActiveWorkspace        layoutcore.WorkspaceID // the tab that was active in the saved window
	preparingInitialLocal       bool                   // local startup sessions use the background shell path
	startupTextSession          uint32                 // the one terminal holding early input for the focused control
	terminalClipboard           terminalClipboardPolicy
	terminalIntense             terminalIntense

	terminalDirectoryDirty bool
	// terminalCursorSteady keeps the terminal cursor from blinking.
	terminalCursorSteady bool
	// terminalCursorThickness is how thick the bar and underline cursors draw.
	terminalCursorThickness cursorThickness
	// terminalCursorTrail selects the Kitty/Neovide-style cursor smoothing preset.
	terminalCursorTrail          cursorTrailMode
	terminalCursorTrailDwell     ui.SliderState
	terminalCursorTrailThreshold ui.SliderState
	terminalCursorTrailFast      ui.SliderState
	terminalCursorTrailSlow      ui.SliderState
	// terminalCopyOnSelect copies a selection when the mouse finishes it or Select
	// All creates it. terminalRightClickPaste makes a right click paste instead of
	// opening the terminal menu. terminalMiddleClickPasteOff leaves a middle
	// click with nothing to do instead of pasting. terminalCtrlVPasteOff sends
	// Control+V to the foreground program instead of pasting there, for
	// platforms whose terminal pastes on Control+V by default (Windows and Linux).
	terminalBackspaceSelection                    bool
	terminalCopyOnSelect, terminalRightClickPaste bool
	terminalMiddleClickPasteOff                   bool
	terminalCtrlVPasteOff                         bool
	terminalCtrlCMode                             terminalCtrlCMode
	ctrlCGuard                                    ctrlCGuard
	terminalShortcutPriority                      bool
	// terminalCtrlWCloseTab lets Close tab bound to Control+W close the tab
	// while a terminal holds the keyboard, instead of Ctrl+W going to the shell
	// as its word-delete key.
	terminalCtrlWCloseTab  bool
	terminalWordSeparators string
	terminalWordEditor     text.Editor
	// hiddenHostTags are the keys of the built-in tag suggestions deleted in
	// Settings, and customHostTags the tags added there, which are suggested
	// whether or not a host has them; see host_tag_settings.go.
	hiddenHostTags, customHostTags []string
	// desktopCommandCtrlOff turns off sending Command+C/X/V/A/Z/F to a remote
	// desktop as Ctrl+<letter>. Saved as the negative so that it is on by
	// default; it only applies on macOS (see desktopCommandAsCtrl).
	desktopCommandCtrlOff bool
	// tabTitleMode selects the dynamic label without changing the stored name.
	tabTitleMode           tabTitleMode
	backgroundOutputAlerts bool
	// terminalShowLatency displays network RTT in SSH terminals and RDP desktops,
	// and latencyProbe names the sessions Paint saw that need a sample; Wake
	// starts their requests so a repaint never sends network work.
	terminalShowLatency bool
	latencyProbe        []uint32
	// The shared terminal tool rail is a device-local presentation choice.
	// Its zero value keeps the historical right-edge placement.
	terminalToolbarPosition terminalToolbarPosition
	toastPlacement          toastPlacement
	terminalToolbarSize     terminalToolbarSize
	// terminalBellOff silences the terminal bell, and terminalLinkPlainClick
	// opens a link on a click without the modifier key (see terminalLinkOpens).
	terminalBellOff, terminalLinkPlainClick bool
	// terminalLinkDetectionOff leaves only links a program marks (OSC 8) in
	// terminal output, so web addresses and paths stay selectable text.
	terminalLinkDetectionOff bool
	// terminalInputClickOff stops a click on the line being typed from moving
	// the shell's cursor (see moveInputCursor).
	terminalInputClickOff bool
	// terminalLigaturesOff draws every terminal character on its own cell instead
	// of shaping the font's ligatures, so a font whose ligature joins characters
	// the reader wants apart (such as ]#) can be turned off (#1820). A state file
	// that says nothing keeps them on.
	terminalLigaturesOff bool
	// terminalWheelZoomOff disables resizing the terminal font with the
	// primary modifier plus the mouse wheel, leaving the zoom shortcuts as the
	// only way to change it. Saved as the negative so wheel zoom is on by default.
	terminalWheelZoomOff bool
	// terminalCommandBlocks enables the optional command-block presentation.
	// It is off in existing and new profiles so shells without Motty's marker
	// integration retain the ordinary terminal appearance.
	terminalCommandBlocks bool
	// terminalSixelCompatMode hides Sixel from hosts that do not override it
	// with their own SixelMode. It is off by default.
	terminalSixelCompatMode bool
	// shellIntegrationOff keeps Motty from writing its integration script into
	// the remote shell of an SSH session. The script reports the folder and
	// the prompt, which the folder following, the command blocks and the
	// completion hint need; without it they stay quiet.
	shellIntegrationOff bool
	terminalWordWrapOff bool
	// pointerHeld is true while a drag captures the pointer. The panes can change
	// size on every motion then, and the shells are told once it is released;
	// see resizeShell.
	pointerHeld bool

	// settingsScroll is how far the settings page is scrolled, in pixels, and
	// settingsContent how tall it was when last painted.
	settingsScroll, settingsContent float32
	// settingsCategory is the category of settings shown.
	settingsCategory settingsCategory
	// settingsManage is the dialog that lists a page's records, such as the
	// proxy profiles.
	settingsManage settingsManageUI
	// settingsSubTabs is the sub-page this window shows in each category that
	// has them; settingsSubTabsSaved is what the store holds, with the other
	// windows' choices read back, and what a save writes.
	settingsSubTabs      map[settingsCategory]settingsTab
	settingsSubTabsSaved map[settingsCategory]settingsTab
	// mcpViaShort says the MCP page is narrow, so the ways a client connects
	// are named only HTTP and stdio.
	mcpViaShort      bool
	settings         settingsUI
	toolbars         toolbarPreferences
	toolbarEditor    toolbarSettingsUI
	toolbarDock      toolbarDockUI
	sftpColumnEditor sftpColumnSettingsUI

	// contextRect is where the last paint put the side panel (empty when there
	// was none), so wheel events can tell which view they are over. The panel is
	// declared inside the workbench page now, so contextPanelScope is the page
	// container its elements live in, and contextPanelMode says which view it
	// declared. contextDrawerOpen is the narrow overlay's open state.
	contextRect        gfx.Rect
	contextPanelScope  gfx.Scope
	contextPanelMode   contextPanelMode
	contextPanelDocked bool
	contextDrawerOpen  bool
	// The panel's Draw callback is a method value made once: a paint that made
	// it again would allocate.
	contextPanelDraw         func(*ui.DrawContext)
	shortcuts                shortcutMap
	shortcutCapture          shortcutAction
	shortcutError            string
	globalToggleShortcut     keymap.Chord
	globalToggleChoice       keymap.Chord
	globalToggleApproved     bool
	globalToggleText         string
	globalToggleErr          error
	globalToggleError        string
	globalShortcutCapture    bool
	globalShortcutSuspended  bool
	reconnectWaiters         int
	pal                      *palette
	uiPal                    palette
	theme                    gfx.Theme
	comparisonColors         [components.MarkdownCodeClasses]gfx.Color
	syntaxColors             [components.MarkdownCodeClasses]gfx.Color
	previewColors            [components.MarkdownCodeClasses]gfx.Color
	panelCodeColors          [components.MarkdownCodeClasses]gfx.Color
	markdownDivider          gfx.Color
	appearanceFollowTerminal bool
	animationsOff            bool
	terminalScrollbarSize    scrollbarSize
	// termPal is the terminal's own look: pal with the chosen color scheme and
	// the highlight rules applied. termEpoch counts its rebuilds.
	termPal   palette
	termEpoch uint16
	// terminalSchemes is the terminal color scheme of each look, indexed by
	// appearance: the terminal follows the window between light and dark.
	terminalSchemes [2]string
	// dirSchemes are the user's own schemes from the data folder, loaded before
	// the saved state restores the ids that select them.
	managedSchemes []colorScheme
	themeEditor    themeEditorState
	dirSchemes     []colorScheme
	dirSchemeIndex map[string]int
	// schemeFilter is the drawer's search box. View state, so it is not kept.
	schemeFilter text.Editor
	// schemeBrowserOpen shows the complete collection in a drawer. The drawer's
	// page and body outlive a paint so wheel handling can use the last layout.
	schemeBrowserOpen bool
	scheme            schemeUI
	// schemePreview is the theme button menu's unsaved look: a hovered row wears
	// its scheme until the pointer leaves or the menu closes without a choice.
	schemePreview schemePreview
	// empty is the shared empty-state slots the catalog sections paint.
	empty emptyStateUI
	// sectionBodies are the catalog sections' declared slots, painted once the
	// workbench page has laid them out.
	sectionBodies               sectionBodies
	terminalPad                 terminalPad
	terminalBottomRows          int
	terminalAlternateScrollback bool
	terminalKeepMargins         bool
	// terminalGutter is the per-line number/time strip and terminalGutterMillis
	// adds milliseconds to its timestamps; wallClock overrides the unix
	// millisecond time source it stamps lines with.
	terminalGutter       terminalGutter
	terminalGutterDate   bool
	terminalGutterMillis bool
	wallClock            func() int64
	outputSaveTime       bool
	outputLogTimestamp   outputLogTimeFormat
	autoLog              autoLogSettings
	finishingLogs        []*autoOutputWriter
	notificationMode     terminalNotificationMode
	// pasteImageOff keeps a pasted clipboard image from being sent to a server.
	pasteImageOff bool
	// pasteConfirmOff skips the multi-line paste confirmation; see
	// paste_review.go.
	pasteConfirmOff       bool
	pasteLineDelayMS      int
	pasteLineDelayEdit    numberStepperEdit
	containerShellMode    containerShellMode
	containerShellCommand string
	containerShellField   ui.Field
	// shortcutFilter narrows the Keyboard shortcuts page to the actions whose
	// name or keys hold it; the field shows and edits it, and filterKey is its
	// key handler, made once.
	shortcutFilter      text.Editor
	shortcutFilterField ui.Field
	shortcutFilterBound bool
	shortcutFilterKey   func(gfx.KeyEvent) gfx.EventResult
	// passwordHintOff disables the saved password picker at account prompts.
	passwordHintOff bool
	// closeConfirmOff skips the question before closing a session that still runs.
	closeConfirmOff bool

	// copyCredentialConfirmOff skips the warning before a saved password is copied
	// to the system clipboard.
	copyCredentialConfirmOff bool

	// closeWindowConfirmOff skips the question before closing a window that
	// still has sessions open.
	closeWindowConfirmOff bool

	fonts        fontsUI
	uiFont       interfaceFontUI
	proxyForm    outboundProxyForm
	agentSetting agentDescriptionCache
	form         formDialog
	hostBatch    hostBatchEditState
	formSerial   uint32

	desktopSecurity desktopSecurityDialog
	// syncEpoch changes whenever the cloud service is replaced or cleared, so work
	// that started against the old one can tell its result no longer belongs here.
	syncEpoch     uint32
	closeAsked    bool
	trayHintShown bool
	// trayIconOff hides the application's status-area icon, a choice of this
	// computer's General settings. Unset keeps the icon up.
	trayIconOff bool
	// jmsHandlerQueried records that the system's jms:// handler was read;
	// jmsHandlerFailed that the platform could not answer, so no switch is shown;
	// jmsHandlerThisApp and jmsHandlerTarget are what it answered.
	jmsHandlerQueried     bool
	jmsHandlerFailed      bool
	jmsHandlerThisApp     bool
	jmsHandlerTarget      string
	jmsHandlerAssociation string
	jmsHandlerRouteErr    error
	jmsHandlerFeedback    jmsHandlerFeedback
	// jmsHandlerPrevious is the handler jms:// used before Motty claimed it, so
	// turning the General setting off can put it back. It is this computer's own.
	jmsHandlerPrevious string
	// jmsHandlerPendingPrevious is the association jms:// had before a claim the
	// system has not finished (it waits for the user in the system settings), and
	// jmsHandlerPendingHandler the handler it named. They are saved so a restart
	// in between still hands jms:// back; they become jmsHandlerPrevious once the
	// system routes jms:// to Motty. They are this computer's own.
	jmsHandlerPendingPrevious string
	jmsHandlerPendingHandler  string
	sync                      syncState
	syncInactive              []syncState
	// syncScope is what this installation lets cloud sync exchange. It is an
	// installation setting, so two computers may sync different sets of content.
	syncScope syncScope
	// syncScopeGen records the sync_scope_generation last loaded from the
	// store so saves never downgrade a generation written by a newer build.
	syncScopeGen int
	// syncKeepVersions is how many replaced backups WebDAV and S3 keep; unset
	// means versionKeep. It is this installation's preference, like syncScope.
	syncKeepVersions int
	sshSync          sshSyncState
	remote           remoteToolsView
	// remoteColumnWidths are the widths the user dragged each tools tab's
	// columns to. The dialog and every content window share them, so reopening
	// a surface keeps the sizes for the session.
	remoteColumnWidths [6]remoteTableColumnWidths
	edits              externalEdits
	editCopyNames      sftpclient.LocalCopyNames
	// fontSizeText is the font size as the settings page shows it, for fontSizeShown.
	fontSizeText         string
	fontSizeShown        float32
	highlights           *highlight.Set
	highlighting         highlightUI
	noteSidebars         map[layoutcore.WorkspaceID]*noteSidebar
	noteSidebarWorkspace layoutcore.WorkspaceID
	noteSidebarFocusBack bool
	notes                notesUI
	// noteLinks is what this window knows about the files of linked notes, and
	// noteWatches the directory watches that follow them.
	noteLinks      map[string]*noteLinkState
	noteWatches    map[string]*app.DirectoryWatch
	noteWatchNames []string
	// noteTreeWatches follows each linked folder, noteScans reads them.
	noteTreeWatches  map[string]*app.DirectoryWatch
	noteScans        map[string]*noteFolderScanState
	noteExit         *noteExitRequest
	noteTarget       *notesUI
	snippets         snippetsUI
	snippetGroups    snippetGroupsUI
	commands         commandsUI
	snippetSend      snippetSender
	snippetPrompt    snippetPromptState
	snippetVarValues map[string]map[string]string
	history          historyUI
	completion       completionUI
	// broadcastTabs are the tabs whose panes type together, kept per workspace
	// so switching tabs preserves a workspace's broadcast state.
	broadcastTabs map[layoutcore.WorkspaceID]struct{}
	// broadcastAll sends typing to the panes the user picked, of any tab, or to
	// every pane while broadcastPanes is nil.
	broadcastAll bool
	// broadcastPanes narrows broadcastAll to those panes, as session IDs; nil is
	// every pane of the window.
	broadcastPanes []uint32
	// broadcastPaused are the panes whose broadcast is paused: they neither
	// receive broadcast input nor send it to the other panes until resumed.
	broadcastPaused map[uint32]struct{}
	// broadcastRows is the picker's pane order: every pane's session, tab by
	// tab. It is rebuilt while the picker is open and reused between paints.
	broadcastRows []uint32
	broadcastMenu broadcastMenu
	encodingMenu  encodingMenu
	forwardMenu   forwardMenu

	// wrapped is scratch for text broken into lines while painting.
	wrapped [failureLines]string
	// sessionBodies is the declaration scratch of each session pane, indexed by
	// pane slot: a split declares every visible pane's connection, restored or
	// desktop body in the workbench page in one paint.
	sessionBodies [maxRestoredSessions + 1]sessionPaneUI
	// area: terminal and workspace panes

	// area: files panel and transfers
	// filesRowIcons is scratch for the visible rows of the list.
	filesRowIcons []ui.Box
	// hostKeyRows is the host-key dialog's lines, kept between paints so the
	// dialog does not rebuild its list every frame.
	hostKeyRows []hostKeyRow
	// hostKeySelection is what the user selected of those lines, to copy it.
	hostKeySelection ui.TextSelectionState

	// area: keychain, palette, import and the rest
	// hostGridPaint is the card grid's declaration: one control paints the cards
	// and group headers, including the reorder surface around its items.
	hostGridPaint hostGridPaintState
	// hostGridHandlers owns the grid control's page identity. The cards and headers
	// keep their application hit identities, so clicks still reach the central
	// dispatch; the control gives the grid its focus and drag routing.
	hostGridHandlers ui.Handlers
	// dev is the development-only component gallery's state; a release build
	// keeps none of it (see debug.go and debug_release.go).
	dev devState
	// viewport and the terminal cell are the layout inputs of the last paint,
	// kept so a resize can work out how many rows and columns fit.
	viewport gfx.Size
	// pixelScale is the device pixels per logical pixel of the display, as the last
	// paint saw it; zero before the first. snapScale is the explicit display scale
	// Canvas.SnapScale reports (zero when no scale was set on the canvas).
	pixelScale, snapScale float32
	// titlebarLeading and titlebarTrailing are how much of the window bar the
	// window buttons cover, as the last paint's canvas reported them: none in
	// full screen.
	titlebarLeading, titlebarTrailing float32
	cellWidth, cellHeight             float32
	// cellPixelWidth and cellPixelHeight are one cell in device pixels as last
	// handed to the screens and shells; see syncCellPixels.
	cellPixelWidth, cellPixelHeight int
	panes                           []Pane
	paneSplits                      []PaneSplit
	paneSplitters                   []paneSplitterUI
	paneRatioUnsaved                bool             // a keyboard resize changed a pane ratio the store does not have yet
	paneRatioChangedAt              time.Duration    // when the last keyboard resize changed it
	terminalDrop                    terminalDrop     // the terminal that files being dragged over would be uploaded from
	terminalPathDrop                terminalPathDrop // the terminal a file window's drag would type the row's path into
	terminalUploads                 []terminalUploadBatch
	deck                            layoutcore.Deck
	workspaceViewCacheID            layoutcore.WorkspaceID
	workspaceViewRevision           uint64
	workspaceViewTabbed             bool
	workspaceViewBuilds             uint64
	workspaceStatusPanes            [layoutcore.MaxPanes]layoutcore.Pane
	pendingWorkspace                layoutcore.WorkspaceID
	pendingPane                     layoutcore.PaneID
	// pendingDirectory is where the shell of the next session starts: set by a
	// split from the directory of the pane it came from, taken by the session
	// that opens in the new pane.
	pendingDirectory string
	// pendingUsername is the login the next session's username prompt starts
	// with, taken by that session (see openSessionLogHost).
	pendingUsername string
	// pendingLocalCommand is the command the next local terminal types once its
	// shell is ready: set by a launch request, taken by the session that opens.
	pendingLocalCommand string
	// pendingContainerSudo is the sudo authorization the next command tab starts
	// with: set by a container shell while the tools' switch holds one, taken by
	// the session that opens. A tab clears it once its shell starts or fails.
	pendingContainerSudo         bool
	pendingContainerSudoPassword string
	// pendingContainer and pendingContainerTools are the container and
	// the tools window the next command tab is a shell for.
	pendingContainer      *sftpContainerTarget
	pendingContainerTools *remoteToolsWindow
	pendingContainerArgv  []string
	// pendingCommandSeesHostFiles is the next command tab's commandSeesHostFiles.
	pendingCommandSeesHostFiles bool
	// pendingMux is the multiplexer session the next command tab attaches to,
	// and the tab it is opened from.
	pendingMux pendingMuxTab
	// pendingSplitFrom is the source session for the next split or terminal copy.
	pendingSplitFrom uint32
	pendingDuplicate tabDuplicate

	// Prompt state, filled when a connection asks a question.
	hostKeyDescription          string
	passwordFields              []text.Editor
	sudoSFTP                    sudoSFTPDialog
	passwordInputs              []dialogField
	passwordQuestions           []sshconn.Question
	passwordBaseIndex           int // base password field for this round; -1 when none
	passwordVerificationOnly    bool
	passwordContextScratch      []string
	passwordError               string
	passwordDescription         string
	passwordCredential          string
	passwordCredentialOpen      bool
	passwordCredentialAnchor    gfx.Rect
	keyPassphrase               text.Editor
	keyPassphraseError          string
	keyPassphraseErrorSelection ui.TextSelectionState // what the user selected of keyPassphraseError, to copy it
	keyPassphraseDescription    string
	keyPassphraseInput          dialogField
	sshUsernamePrompt           sshUsernamePrompt
	clipboardRequest            remoteClipboardRequest
	autofillRules               autofillUI
	bitwarden                   bitwardenState
	triggers                    triggerUI
	credentialForm              credentialUI
	proxyProfileForm            proxyProfileUI
	// proxyProfileReturn is the modal the profile dialog returns to when the
	// host proxy dialog opened it to make a profile for itself; modalNone otherwise.
	proxyProfileReturn modalKind
	// credentialReturn is the modal the identity dialog returns to when the host
	// form opened it to make an identity for itself; modalNone otherwise.
	credentialReturn modalKind
	commandPalette   commandPalette
	// sessionLogs is this window's local connection journal; it is off only
	// when the user disabled metadata capture in the settings.
	sessionLogs    sessionLogs
	sessionLogsOff bool
	// ai is the built-in assistant; see ai_state.go.
	ai                 aiState
	localProxyPort     uint16
	localProxyPortSet  bool
	localProxyUI       localProxyUI
	localProxyOnce     sync.Once
	localProxyFallback *localProxyManager
	// Pending credential copy confirmation and clipboard auto-clear state.
	copyCredentialConfirm copyCredentialConfirm
	secretClipboard       secretClipboardState
	secretClipboardTTL    time.Duration
	// callbacksClosed prevents process-owned workers from reading UI-thread
	// close state when they wake windows after their owner has gone away.
	callbacksClosed atomic.Bool
}

// Close releases connections, transfers, monitors, and forwards owned by this
// window. It is idempotent and is called by app.Config.OnClosed.
func (state *State) Close() {
	if state == nil || state.closed {
		return
	}
	if state.cancelLockAction != nil {
		state.cancelLockAction()
	}
	state.stopTriggerCommands()
	state.resumeSuspendedGlobalShortcut()
	state.cancelProfileSync()
	state.cancelTailscaleScan()
	state.abandonProfileRetry()
	state.keepAwakeForDesktop(false)
	state.flushNoteDraft()
	state.noteActiveLocalDirectory()
	_ = state.saveWithResult()
	state.closeNoteWatches()
	state.notes.clearNotePreview()
	for id := range state.noteSidebars {
		state.closeNoteSidebar(id)
	}
	clear(state.ai.openWorkspaces)
	state.callbacksClosed.Store(true)
	state.stopVaultSSHAgent()
	state.vaultSSHAgentEnabled = false
	state.closed = true
	state.closeTabPreview()
	state.remote.auto.enabled = false
	state.closeRemoteProcessDetails()
	state.closeRemoteContainerDetails()
	state.remote.serial++
	state.closeDashboard()
	state.closeFontPickerPage()
	state.flushTerminalDirectories()
	state.closeRemoteToolsWindows()
	state.closeDetachedModules()
	state.closeFileWindows()
	state.closeX11Access()
	if x11 := state.currentX11(); x11 != nil {
		x11.closeAll()
	}
	state.closeSFTPWindows()
	if run := state.currentUpdateRun(); run.cancel != nil &&
		(state.options.Group == nil || !state.options.Group.hasOtherUpdateWindow(state)) {
		// Another open window carries the download on; the last one stops it.
		run.cancel()
		run.cancel = nil
		run.serial++
		*run = updateRun{serial: run.serial, autoTried: run.autoTried}
	}
	state.closeCompletionWorkers()
	state.stopUpdateCheck()
	state.closeLocalProxySessions()
	state.releaseTerminalPrimaryOwner()
	if state.options.Group != nil {
		state.options.Group.leave(state)
	}
	state.shutdownX11RemoteOnClose()
	if state.stopAppearanceWatch != nil {
		state.stopAppearanceWatch()
	}
	state.stopNetworkWatch()
	state.closeWindowChrome()
	// The window's save above already carried any applied font size, so a wheel
	// save still waiting is dropped rather than fired after the store closes.
	state.stopTerminalZoomSave()
	state.stopInlineSnippetSave()
	state.clearSecretClipboardNow()
	state.closeAI()
	state.closeHistory()
	state.stopSyncTimer()
	if state.hasStore() {
		state.store().Close()
	}
	state.dropExternalEdits(0)
	for index := range state.sessions {
		session := &state.sessions[index]
		session.mcpDuplicate.report(errAIClosed)
		state.stopSessionOnlyForwards(session, false)
		session.stopLatency()
		session.closeSSHBrowser()
		session.stopRemoteLogs()
		state.cancelReconnect(session)
		state.closeCompletionPath(session)
		state.closeSFTP(session)
		state.stopRemoteStats(session)
		if session.term != nil {
			// The window is going away without another pump pass: hand the
			// output log its buffered tail and close the file here, or the
			// shell's release below would drop the last chunks unwritten.
			state.stopTerminalOutputLog(session.term)
			if session.term.screen != nil {
				session.term.screen.DiscardPendingImages()
			}
		}
		if session.term != nil && session.term.shell != nil {
			releaseShell(session.term.shell)
		}
		session.term.abandonShell()
		session.term.stopIdleKeepAlive()
		session.endConnection()
	}
	for _, writer := range state.finishingLogs {
		<-writer.done
		if writer.err != nil && state.options.Log != nil {
			fmt.Fprintf(state.options.Log, "terminal output log: %v\n", writer.err)
		}
	}
	state.finishingLogs = nil
	// A window that closes ends its sessions; their rows say so before the
	// journal is flushed and closed.
	for index := range state.sessions {
		state.finishSessionLog(&state.sessions[index], sessionlog.StatusEnded, sessionlog.ReasonUserClosed)
	}
	state.closeSessionLogs()
	for index := range state.forwards {
		state.forwards[index].stop()
	}
	state.closeForwardTunnels()
	state.closeWebBrowsers()
	if p := state.appProtection; p != nil && (state.appLockEnabled() || p.busy) && len(state.profileWindows()) == 0 {
		state.sealProfile()
	}
	memoryTrim.request()
}

// New returns the workspace. Options wire it to the outside world: where
// trusted host keys and the saved hosts live, how connections are dialed, and
// how a background change reaches the window. The saved hosts and the user's
// language and theme choices are loaded here.
func New(options Options) *State {
	messages := i18n.For(i18n.English)
	state := &State{
		notes:                        notesUI{noteDraft: &noteDraft{}},
		options:                      options.withDefaults(),
		post:                         options.Post,
		setMenuBar:                   options.SetMenuBar,
		windowID:                     max(1, options.WindowID),
		sizedForLink:                 options.SizedForLink,
		elevated:                     options.Elevated,
		elevatedShell:                options.StartShell,
		revealResults:                make(chan revealResult, 1),
		nextSessionID:                1,
		nextHostID:                   1,
		nextIdentityID:               1,
		nextForwardID:                1,
		forwardStarts:                make(chan forwardStartResult, 16),
		nextProxyID:                  1,
		activeSection:                sectionHosts,
		language:                     i18n.English,
		messages:                     messages,
		status:                       messages.StatusReadyIdle,
		viewport:                     gfx.Size{Width: 1400, Height: 900},
		terminalFontSize:             termFontSize,
		terminalFontSizeBase:         termFontSize,
		terminalScrollback:           scrollbackLines,
		workspaceMaxPanes:            layoutcore.DefaultMaxPanes,
		pasteLineDelayMS:             defaultPasteLineDelayMS,
		terminalLineHeight:           ui.SliderState{Value: terminalLineHeightDefault},
		terminalCursorTrailDwell:     ui.SliderState{Value: cursorTrailDwellDefaultMS},
		terminalCursorTrailThreshold: ui.SliderState{Value: cursorTrailThresholdDefault},
		terminalCursorTrailFast:      ui.SliderState{Value: cursorTrailFastDefaultMS},
		terminalCursorTrailSlow:      ui.SliderState{Value: cursorTrailSlowDefaultMS},
		terminalFindPrefs:            defaultTerminalFindPreferences,
		tabTitleMode:                 tabTitleConnection,
		tabDoubleClick:               tabDoubleClickTerminal,
		startupReuse:                 false,
		startupEnabled:               true,
		// The defaults a fresh window starts from, before the saved state is
		// read: the same ones a state file that says nothing gets.
		hostCatalog:             hostCatalog{systemUser: systemLogin(), connectionTimeout: 10 * time.Second, connectionKeepAlive: defaultConnectionKeepAlive},
		defaultSSHPort:          defaultPort,
		sftpParallel:            DefaultSFTPParallel,
		sftpShowHidden:          true,
		filePreviewMB:           defaultFilePreviewMB,
		editorTabLimit:          defaultEditorTabLimit,
		sftpColumns:             defaultSFTPColumnPreferences(),
		sftpDownloadDirectory:   defaultDownloadDirectory(),
		defaultEditor:           editorMotty,
		defaultEditorOpensFiles: true,
		terminalClipboard:       defaultTerminalClipboard,
		terminalIntense:         defaultTerminalIntense,
		shortcuts:               defaultShortcuts(),
		closeOnEnd:              closeOnEndClean,
		terminalSchemes:         [2]string{defaultSchemeID, defaultSchemeID},
		localProxyPort:          defaultLocalProxyPort,
		lookupSystemProxy:       systemproxy.Lookup,
		syncDelay:               syncDelayDefault,
		syncRetryBase:           syncRetryBaseDefault,
		update:                  updateState{firstDelay: updateFirstDelayDefault, every: updateIntervalDefault, run: &updateRun{}},
		winChrome:               windowChrome{remember: options.RememberWindowFrame},
	}
	if options.Group != nil {
		state.update.run = options.Group.sharedUpdateRun()
	}
	state.hostCatalog.syncedHostKeys = state.syncedHostKeysNow
	state.restoreGlobalToggleShortcut(nil)
	if options.Group != nil {
		state.sshDebugLogProcess = &options.Group.sshDebugLog
	}
	state.localShellMenu.defaultWSLDistro = localshell.DefaultWSLDistro()
	state.localShellMenu.discover = options.InstalledShells
	state.fonts.symbol = state.options.TerminalSymbolFont
	state.refreshEditMenu()
	// The command drawer shows by default; a saved state may close it.
	// The reference cell stands in until the first paint measures the font on the
	// window's canvas (measureTerminalCell).
	state.cellWidth, state.cellHeight = (&gfx.Canvas{}).MonoCellSize(state.terminalFontSize, state.terminalFontFace)
	state.temporaryWorkspaceLayouts = make(map[layoutcore.WorkspaceID]layoutcore.LayoutSpec)
	state.managedWorkspaceLayouts = make(map[layoutcore.WorkspaceID]layoutcore.LayoutSpec)
	state.proxyChecked = make(map[uint32]bool)
	// An icon-only button names itself to the keyboard as well as the pointer.
	state.tooltip.ShowOnFocus()
	state.setAppearance(appearanceDark)
	state.highlighting.rules = defaultHighlightRules()
	state.recompileHighlights()
	state.attachProtection()
	if state.appLocked() {
		state.profileDeferred = true
		prefs, _ := configstore.ReadLocal(context.Background(), state.options.StatePath, configFormat, localKey)
		var saved savedState
		_ = json.Unmarshal(prefs, &saved)
		if state.winChrome.remember {
			window, _ := configstore.ReadLocal(context.Background(), state.options.StatePath, configFormat, windowKey(state.windowID, buildinfo.Development))
			if len(window) == 0 && state.windowID == 1 {
				window, _ = configstore.ReadLocal(context.Background(), state.options.StatePath, configFormat, discardedWindowPlacementKey())
			}
			state.restoreWindowPlacement(applyWindowState(saved, window, state.windowID))
		}
		state.restoreWindowAppearance(saved)
		// The system-wide show/hide hotkey is this device's own choice and is not
		// what the lock protects: the window registers it as it opens, before the
		// profile behind the lock can be read. Read it here with the placement
		// and appearance so the OS holds the user's chord instead of the default.
		state.restoreGlobalToggleShortcut(saved.GlobalToggleShortcut)
		state.initAI()
		state.stopAppearanceWatch = state.options.WatchSystemAppearance(state.systemAppearanceChanged)
		state.validateInterfaceFont()
		if err := state.appProtection.openErr; err != nil {
			state.lockUI.error = state.appLockErrorText(err)
		}
	} else {
		state.loadApplicationProfile()
	}
	if state.options.Group != nil {
		state.options.Group.join(state)
	}
	state.removeLegacyInstalledCatalog()
	return state
}

// loadApplicationProfile runs once per window, after the profile can be read.
func (state *State) loadApplicationProfile() {
	state.initKnownHosts()
	if !state.elevated {
		state.initSecrets()
	}
	state.starting = true
	// A fresh window's completion is the automatic list: the menu opens as the
	// user types, and the inline suggestion is a choice in Settings. Capturing
	// it here makes it part of the defaults, so a computer that changed nothing
	// writes no record for it.
	state.history.inlineOff = true
	state.keysRows.records = &state.identities
	state.initForwardList()
	state.initProxyList()
	state.initModuleWindows()
	state.pristine = state.snapshot()
	// The detailed SSH log is a process-wide runtime switch: a second window
	// opened while it is on must still restore its own page to the default off
	// state, not capture the shared value as that window's default.
	state.pristine.ConnectionDebugLog = false
	state.persisted.defaults = defaultsOf(state.pristine)
	state.finishProfileLoad(state.openProfile())
}

// finishProfileLoad applies both startup and retry results on the window thread.
// A retry restores the same settings and starts the same services as a normal
// open, but the session journal and assistant already belong to this window.
func (state *State) finishProfileLoad(config *configstore.Store, saved savedState, configBase *configBase, report loadReport, err error) {
	state.saveBlocked = report.outcome == loadBusy || report.outcome == loadTooNew
	if report.outcome == loadBusy {
		// Until we know the saved capture preference, do not record sessions.
		saved.SessionLogsOff = true
	}
	state.applyLoadedProfile(config, saved, configBase, report, err)
	// The metadata journal opens before the first Wake, which is when restored
	// tabs are dialed: recovery of a previous run's rows must happen first.
	if !state.elevated {
		if state.sessionLogs.done == nil {
			state.initSessionLogs()
		} else {
			state.setSessionLogsEnabled(!state.sessionLogsOff)
		}
	}
	// Dialing waits for the first Wake: the window does not exist yet, so the
	// connection's wake-ups would have nowhere to go and its progress would
	// never reach the screen.
	state.restorePending = state.startupWanted()
	state.forwardStartPending = state.claimAutoStartForwards()
	state.savedActiveWorkspace = state.deck.ActiveWorkspace()
	switch {
	case err != nil:
		state.status = fmt.Sprintf(state.messages.StatusSaveFailedFmt, err)
	case report.workspaceErr != nil:
		state.status = fmt.Sprintf(state.messages.DevelopmentWorkspaceRestoreFailedFmt, report.workspaceErr)
	default:
		state.status = state.messages.StatusReadyIdle
	}
	state.syncPending = state.sync.configured() && !state.sync.manual
	state.stateFileOutcome = report.describe()
	state.explainStateFile(report)
	state.explainFailedUpdate()
	state.explainPreviousCrash()
	state.syncVisible()
	state.refreshHostGroups()
	state.refreshHostSelection()
	if state.ai.inbox == nil {
		state.initAI()
	}
	state.restoreAssistantPanelModel()
	if state.bg.waiting {
		state.decodeBackground(state.bg.serial)
	}
	state.validateTerminalFont()
	state.validateInterfaceFont()
	state.loginOn = state.settingsLoginEnabled()
	state.starting = false
	state.sshSyncStart()
	state.offerDevelopmentImport()
}

func (state *State) applyLoadedProfile(config *configstore.Store, saved savedState, configBase *configBase, report loadReport, err error) {
	state.persisted.store, state.persisted.base = config, configBase
	if config != nil && state.secrets.vault != nil {
		state.secrets.vault.SetStamper(func() (string, error) {
			stamp, err := config.NextStamp()
			if err == nil {
				state.requestSync()
			}
			return string(stamp), err
		})
	}
	if config != nil {
		// A deletion is remembered for a sync window; start is the right moment to
		// let the ones past it go, since sync prunes only when it runs.
		_ = state.pruneTombstones()
	}
	if state.options.Blank {
		// Settings and hosts, but none of the tabs the last session left.
		saved.Sessions, saved.Deck, saved.ActiveSession, saved.Workspace = nil, nil, 0, ""
		saved.AssistantPanel = nil
	}
	// The user's schemes are part of the choices restore validates saved ids
	// against, so they are read before the saved state.
	state.loadDirSchemes()
	state.restore(saved)
	state.limitToElevatedTerminals()
	state.migrateSecretsToHosts(false)
	if report.outcome == loadOK && err == nil && !state.elevated {
		backupState(state.options.StatePath, config, saved)
	}
}

// setAppearance selects the palette and rebuilds the component theme once, so
// painting only reads it.
// resolveAppearance is the look the current mode asks for: the pinned one, or the
// system's, dark when the system does not say.
func (state *State) resolveAppearance() appearance {
	switch state.appearanceMode {
	case appearancePinnedLight:
		return appearanceLight
	case appearancePinnedDark:
		return appearanceDark
	case appearanceCustom:
		return state.applicationTheme.colorAppearance()
	}
	if state.options.SystemAppearance() == app.AppearanceLight {
		return appearanceLight
	}
	return appearanceDark
}

// chooseAppearanceMode makes the user's choice, pinning a look or following the
// system again, and reports whether anything changed.
func (state *State) chooseAppearanceMode(mode appearanceMode) bool {
	changed := state.appearanceMode != mode
	if mode == appearanceCustom && len(state.applicationTheme.BaseColors) == 0 {
		state.seedApplicationThemeFromTerminal()
	}
	state.appearanceMode = mode
	state.applicationThemeUI.opacity.Value = float32(state.applicationOpacity())
	state.syncNativeAppearance() // before the system is read: a pin hides it
	look := state.resolveAppearance()
	lookChanged := look != state.appearance
	state.setAppearance(look)
	return changed || lookChanged
}

// syncNativeAppearance has what the system draws around the window (its buttons,
// menus, file dialogs, native text editing) follow a pinned look, or the system
// when the look is not pinned.
func (state *State) syncNativeAppearance() {
	switch state.appearanceMode {
	case appearancePinnedLight:
		state.options.SetNativeAppearance(app.AppearanceLight)
	case appearancePinnedDark:
		state.options.SetNativeAppearance(app.AppearanceDark)
	case appearanceCustom:
		if state.resolveAppearance() == appearanceLight {
			state.options.SetNativeAppearance(app.AppearanceLight)
		} else {
			state.options.SetNativeAppearance(app.AppearanceDark)
		}
	default:
		state.options.SetNativeAppearance(app.AppearanceUnknown)
	}
}

// systemAppearanceChanged is what the system's switch between light and dark
// comes to. A user who pinned a look keeps it.
func (state *State) systemAppearanceChanged() {
	if state.closed || state.appearanceMode != appearanceFollowSystem {
		return
	}
	if look := state.resolveAppearance(); look != state.appearance {
		state.setAppearance(look)
		if invalidate := state.options.Invalidate; invalidate != nil {
			invalidate()
		}
	}
}

func (state *State) setAppearance(appearance appearance) {
	if state.appearance != appearance {
		state.schemePreview.shown = ""
		state.schemePreview.hovered = ""
		state.schemePreview.sawHover = false
	}
	state.appearance = appearance
	state.pal = state.resolveApplicationPalette(appearance)
	state.theme = state.pal.theme()
	state.rebuildTerminalLook()
	state.invalidateContentWindows()
}

// invalidateContentWindows repaints every window this workbench opened beside
// its own. They draw with its palette and read its language, and none of them
// is painted by the main window's invalidator, so a change of look would
// otherwise stay unseen in them until something else repainted them.
func (state *State) invalidateContentWindows() {
	state.invalidateRemoteToolsWindows()
	state.invalidateDetachedModules()
	state.fileWindows.invalidate()
	if x11 := state.currentX11(); x11 != nil {
		x11.invalidate()
	}
}

// systemLogin is the account name SSH uses for a host that names none.
func systemLogin() string {
	if current, err := user.Current(); err == nil && current.Username != "" {
		return current.Username
	}
	return os.Getenv("USER")
}

// WindowColor is the color behind everything the workbench paints; the window
// is cleared with it so edges that are exposed before a repaint match.
func (state *State) WindowColor() gfx.Color {
	return state.pal.shell
}

// Messages exposes the active string catalog for the runtime text-input
// resolver without exposing the language field for mutation.
func (state *State) Messages() i18n.Messages {
	return state.messages
}

// EditorFor returns the editor behind a text field hit, or nil when the hit is
// not an open dialog's field. The runtime reports which hit holds keyboard
// focus; this maps it to the text it edits.
func (state *State) EditorFor(hit gfx.ID) *text.Editor {
	if state.appAccessBlocked() || state.modal == modalAppLock {
		return state.appLockEditor(hit)
	}
	if state.noteExit != nil {
		return nil
	}
	if hit.Scope() == hitComposeInput && state.commands.composer.open && state.modal == modalNone {
		if s := state.composerSession(); s != nil && hit == hitComposeInput.At(int(s.ID)) && s.term.commandDraft != nil {
			return s.term.commandDraft.GetEditor()
		}
	}
	if hit == hitWorkspaceInlineField && state.workspaceCommandEdit.template != "" && state.modal == modalNone && state.activeSection == sectionWorkspaces {
		return &state.workspaceCommandEdit.editor
	}
	if hit == hitTabInline && state.tabInlineActive() && state.modal == modalNone {
		return &state.tabInline.editor
	}
	if editor := state.noteEditor(hit); editor != nil {
		return editor
	}
	if editor := state.dashboardEditorFor(hit); editor != nil {
		return editor
	}
	if editor := state.agentHostsEditor(hit); editor != nil {
		return editor
	}
	if editor := state.tailscaleEditor(hit); editor != nil {
		return editor
	}
	if _, local, ok := state.decodePaneHit(hit); ok {
		hit = local
	}
	if editor := state.aiEditor(hit); editor != nil {
		return editor
	}
	switch state.modal {
	case modalNone:
		if editor := state.sftpEditor(hit); editor != nil {
			return editor
		}
		if hit == hitRemoteLogPath && state.terminalPage() {
			if session, ok := state.sessionByIDPointer(state.activeSessionID); ok {
				if view := session.remoteLogs; view != nil && (view.formMode == remoteLogFormAdd || view.formMode == remoteLogFormEdit) {
					return &view.path
				}
			}
		}
		if hit == hitSearch && state.activeSection == sectionHosts && !state.hostSort.enabled {
			return &state.search
		}
		if hit == hitSettingsSearch && state.activeSection == sectionSettings {
			return &state.settings.search
		}
		if hit == hitShortcutFilter && state.activeSection == sectionSettings && state.settingsCategory == settingsShortcuts {
			return &state.shortcutFilter
		}
		if hit == hitSettingsWordSeparators && state.activeSection == sectionSettings && state.settingsCategory == settingsTerminal {
			return &state.terminalWordEditor
		}
		if hit == hitSchemeSearch && state.activeSection == sectionSettings && state.settingsCategory == settingsTerminal && state.schemeBrowserOpen {
			return &state.schemeFilter
		}
		if hit == hitKnownHostsSearch && state.activeSection == sectionKnownHosts && state.knownHosts.action == knownHostsActionNone {
			return &state.knownHosts.search
		}
		if hit == hitSessionLogsSearch && state.activeSection == sectionSessionLogs {
			return &state.sessionLogs.view.search
		}
		if state.activeSection == sectionSnippets {
			switch hit {
			case hitSnippetTreeSearch:
				return &state.snippets.treeSearch
			case hitSnippetInlineName:
				return &state.snippets.inline.name
			case hitSnippetInlineCommand:
				return &state.snippets.inline.command
			case hitSnippetInlineNote:
				return &state.snippets.inline.note
			case hitSnippetInlineGroup:
				return &state.snippets.inline.groupPicker.Query
			}
		}
	case modalNewHost:
		if e := state.editor.stepInput(hit); e != nil {
			return e
		}
		if hit == hitDialogTags {
			return &state.hostTagPicker().control.Query
		}
		if hit == hitDialogGroup {
			return &state.hostGroupPicker().control.Query
		}
		if isDialogField(hit) {
			return state.editor.field(fieldForDialogHit(hit))
		}
		if state.editor.showsStartFolders() && state.editor.startFoldersOpen {
			switch hit {
			case hitDialogLocalStartFolder:
				return &state.editor.localStart
			case hitDialogRemoteStartFolder:
				return &state.editor.remoteStart
			}
		}
		if hit == hitDialogSharedFolder && state.editor.protocol == protocolRDP {
			return &state.editor.sharedFolder
		}
		if hit == hitDialogAlternateShell && state.editor.protocol == protocolRDP {
			return &state.editor.alternateShell
		}
		if hit == hitDialogAlgorithms && state.editor.protocol.usesSSH() && state.editor.algoMode == algoCustom {
			return &state.editor.algorithms
		}
		if hit == hitDialogSetEnv && state.editor.protocol == protocolSSH && !state.editor.bootTerminal() {
			return &state.editor.setEnv
		}
		if hit == hitDialogLoginCommand && state.editor.protocol == protocolSSH {
			return &state.editor.loginCommand
		}
		if hit == hitDialogLoginPassword && state.editor.loginPasswordShown() {
			return &state.editor.loginPassword
		}
		if hit == hitDialogLoginPrompt && state.hostLoginPromptShown() {
			return &state.editor.loginPrompt
		}
		if hit == hitDialogOTP && state.editor.protocol.supportsPasswordTOTP() {
			return &state.editor.otp
		}
		if state.editor.protocol == protocolWSL || state.editor.protocol == protocolLocal {
			switch hit {
			case hitDialogWSLUser:
				if state.editor.protocol == protocolWSL {
					return &state.editor.wslUser
				}
			case hitDialogStartupDirectory:
				return &state.editor.startupDirectory
			case hitDialogStartupCommand:
				return &state.editor.startupCommand
			}
		}
	case modalMoveHostGroup:
		if hit == hitMoveGroupField && state.groupActions.op != hostGroupRelocate && state.groupActions.op != hostGroupDelete {
			return &state.hostGroupEditor
		}
	case modalRenameTab:
		if hit == hitTabRenameField {
			return &state.tabRename.editor
		}
	case modalDesktopResolution:
		if hit == hitDesktopResolutionField {
			return &state.desktopResolution.editor
		}
	case modalLocalStartupCommand:
		dialog := &state.localStartupDialog
		switch hit {
		case hitLocalStartupField:
			return &dialog.commandEditor
		case hitLocalStartupArgsField:
			return &dialog.argsEditor
		case hitLocalStartupEnvField:
			return &dialog.envEditor
		case hitLocalStartupNameField:
			return &dialog.nameEditor
		case hitLocalStartupProgramField:
			return &dialog.programEditor
		}
	case modalAIRename:
		if hit == hitAIRenameField {
			return &state.ai.rename.editor
		}
	case modalNewProxy:
		if hit == hitProxyDialogRelay && state.proxyEditor.viaShell {
			return &state.proxyEditor.relay
		}
	case modalProxyBatchAssociate:
		switch hit {
		case hitProxyBatchSearch:
			return &state.proxyBatch.query
		}
	case modalNewForward:
		if hit == hitForwardDialogLabel || hit == hitForwardDialogBindAddress || hit == hitForwardDialogLocalPort ||
			hit == hitForwardDialogDestination || hit == hitForwardDialogDestinationPort {
			return state.forwardEditor.field(forwardDialogField(hit))
		}
		if hit == hitForwardDialogRelay && state.forwardEditor.viaShell {
			return state.forwardEditor.field(forwardDialogField(hit))
		}
	case modalPassword:
		if index, ok := hit.In(hitPasswordFields); ok && index >= 1 && index-1 < len(state.passwordFields) {
			return &state.passwordFields[index-1]
		}
	case modalSudoSFTP:
		if hit == hitSudoSFTPPassword {
			return &state.sudoSFTP.password
		}
	case modalKeyPassphrase:
		if hit == hitKeyPassphraseField {
			return &state.keyPassphrase
		}
	case modalSSHUsername:
		if hit == hitSSHUsernameField {
			return &state.sshUsernamePrompt.editor
		}
	case modalVaultUnlock:
		if hit == hitVaultUnlockField {
			return &state.secrets.unlock
		}
	case modalFontPicker:
		if hit == hitFontPickerSearch {
			return &state.fonts.search
		}
	case modalOutboundProxy:
		switch hit {
		case hitOutboundProxyAddress:
			return &state.proxyForm.address
		case hitOutboundProxyUser:
			return &state.proxyForm.user
		case hitOutboundProxyPassword:
			return &state.proxyForm.password
		case hitOutboundProxyBypass:
			return &state.proxyForm.bypass
		}
	case modalPasteReview:
		if hit == hitPasteReviewEditor && !state.pasteReview.readOnly {
			return &state.pasteReview.editor
		}
	case modalForm:
		return state.formEditor(hit)
	case modalCredential:
		switch hit {
		case hitCredentialName:
			return &state.credentialForm.name
		case hitCredentialUser:
			return &state.credentialForm.user
		case hitCredentialPassword:
			return &state.credentialForm.password
		}
	case modalProxyProfile:
		switch hit {
		case hitProxyProfileName:
			return &state.proxyProfileForm.name
		case hitProxyProfileAddress:
			return &state.proxyProfileForm.address
		case hitProxyProfileUser:
			return &state.proxyProfileForm.user
		case hitProxyProfilePassword:
			return &state.proxyProfileForm.password
		case hitProxyProfileTarget:
			return &state.proxyProfileForm.testTarget
		}
	case modalTriggerRule:
		switch hit {
		case hitTriggerName:
			return &state.triggers.name
		case hitTriggerPattern:
			return &state.triggers.pattern
		case hitTriggerText:
			return &state.triggers.send
		case hitTriggerScope:
			return &state.triggers.scope
		case hitTriggerDelay:
			return &state.triggers.delay
		}
	case modalAutofillRule:
		switch hit {
		case hitAutofillName:
			return &state.autofillRules.name
		case hitAutofillPattern:
			return &state.autofillRules.pattern
		case hitAutofillFixed:
			return &state.autofillRules.fixed
		case hitAutofillScope:
			return &state.autofillRules.scope
		}
	case modalHighlightRule:
		switch hit {
		case hitHighlightPattern:
			return &state.highlighting.pattern
		case hitHighlightName:
			return &state.highlighting.name
		}
	case modalSnippetGroupRename:
		if hit == hitSnippetGroupRenameField {
			return &state.snippetGroups.editor
		}
	case modalSnippetVariables:
		if idx, ok := hit.In(hitSnippetVarList); ok && idx >= 0 && idx < len(state.snippetPrompt.editors) {
			return &state.snippetPrompt.editors[idx]
		}
	case modalCommandPalette:
		if hit == hitCommandPaletteSearch {
			return &state.commandPalette.search
		}
		if hit == hitSnippetSendInput && state.commandPalette.snippets {
			return &state.snippetSend.input
		}
	case modalWorkspaceDraft:
		if index, ok := hit.In(hitWorkspaceDraftPaneField); ok && index < len(state.workspaceDraft.order) {
			key := state.workspaceDraft.order[index]
			if _, copy := state.workspaceDraft.copyHosts[key]; copy {
				return state.workspaceDraft.commandEditor(key)
			}
		}
		if index, ok := hit.In(hitWorkspaceCommandField); ok {
			for _, host := range state.workspaceHosts() {
				if int(host.ID) == index && workspaceCommandHost(host) && state.workspaceDraft.selected[host.CatalogID] {
					return state.workspaceDraft.commandEditor(host.CatalogID)
				}
			}
		}
		switch hit {
		case hitWorkspaceDraftName:
			return &state.workspaceDraft.name
		case hitWorkspaceDraftSearch:
			return &state.workspaceDraft.query
		}
	case modalWorkspaceSave:
		if hit == hitWorkspaceSaveName {
			return &state.workspaceSave.name
		}
	case modalLocalProxy:
		if hit == hitLocalProxyPort && !state.localProxyUIPortLocked() {
			return &state.localProxyUI.port
		}
	}
	if editor := state.terminalFindEditor(hit); editor != nil {
		return editor
	}
	if editor := state.devEditorFor(hit); editor != nil {
		return editor
	}
	return nil
}

// Theme returns the component theme for the current appearance. It is built
// when the appearance changes, not per paint.
func (state *State) Theme() gfx.Theme {
	return state.theme
}

// WindowControlsStyle styles the minimize, maximize and close buttons Viva draws
// on Windows and Linux: the bar's own colors and the current language's names.
// The window reads it at every paint, so a theme or language change shows.
func (state *State) WindowControlsStyle() app.WindowControlsStyle {
	pal, m := state.pal, state.messages
	appearance := app.WindowControlsAppearanceDesktop
	if state.windowButtons == windowButtonsTrafficLights {
		appearance = app.WindowControlsAppearanceTrafficLights
	}
	return app.WindowControlsStyle{
		Foreground: pal.text, Hover: pal.tabHover, Pressed: pal.tabActive,
		Minimize: m.LabelWindowMinimize, Maximize: m.LabelWindowMaximize,
		Restore: m.LabelWindowRestore, CloseName: m.LabelWindowClose,
		Appearance: appearance,
	}
}

// Click applies one stable hit action and plays the motion of the row's icon.
func (state *State) Click(id gfx.ID) {
	state.cancelCtrlCArm()
	defer state.syncWindowTitle()
	if state.appAccessBlocked() || state.modal == modalAppLock {
		state.clickAppLock(id)
		return
	}
	if state.clickAppLock(id) {
		return
	}
	if !state.clickNoteExit(id) {
		state.click(id, true)
		state.keepKeyboardOnDesktop()
	}
}

// click applies one stable hit action. feedback is false for a hit the user did
// not make on the control itself, such as a command palette entry standing for a
// sidebar row: that row's icon stays still, because the row was not chosen.
func (state *State) click(id gfx.ID, feedback bool) {
	if state.clickWorkspaceInline(id) {
		return
	}
	if !workspaceInlineOwns(id) {
		state.workspaceCommandEdit = workspaceCommandInline{}
	}
	// The pointer path above already ends the edit on a press; this catches the
	// clicks no press made, such as the ones keys synthesize. The click the first
	// press of a double click leaves behind activates the tab being renamed, and
	// must not close the field the second press just opened.
	if state.tabInlineActive() && id != hitTabInline && id != hitTabList.At(int(state.tabInline.workspace)) {
		state.commitTabInline()
	}
	// Settle a typed number before handling clicks outside its stepper.
	if state.editorTabLimitEdit.editing && id != hitSettingsEditorTabLimitValue && id != hitSettingsEditorTabLimitMinus && id != hitSettingsEditorTabLimitPlus {
		state.commitEditorTabLimitEdit()
	}
	if state.filePreviewEdit.editing && id != hitSettingsPreviewValue && id != hitSettingsPreviewMinus && id != hitSettingsPreviewPlus {
		state.commitFilePreviewEdit()
	}
	if state.pasteLineDelayEdit.editing && id != hitSettingsPasteLineDelayValue {
		state.commitPasteLineDelayEdit()
	}
	if state.scrollbackEdit.editing && id != hitSettingsScrollbackValue && id != hitSettingsScrollbackMinus && id != hitSettingsScrollbackPlus {
		state.commitScrollbackEdit()
	}
	if state.autoLogFileSizeEdit.editing && id != hitAutoLogSegmentValue && id != hitAutoLogSegmentMinus && id != hitAutoLogSegmentPlus {
		state.commitAutoLogFileSizeEdit()
	}
	if state.autoLogKeepEdit.editing && id != hitAutoLogKeepValue && id != hitAutoLogKeepMinus && id != hitAutoLogKeepPlus {
		state.commitAutoLogKeepEdit()
	}
	if state.syncKeepEdit.editing && id != hitSyncKeepValue && id != hitSyncKeepMinus && id != hitSyncKeepPlus {
		state.commitSyncKeepEdit()
	}
	if state.workspacePanesEdit.editing && id != hitSettingsWorkspacePanesValue && id != hitSettingsWorkspacePanesMinus && id != hitSettingsWorkspacePanesPlus {
		state.commitWorkspacePanesEdit()
	}
	if state.sshPortEdit.editing && id != hitSettingsSSHDefaultPort {
		state.commitSSHPortEdit()
	}
	if state.connectionTimeoutEdit.editing && id != hitSettingsConnectionTimeout {
		state.commitConnectionTimeoutEdit()
	}
	if state.x11DisplayEdit.editing && id != hitSettingsX11Display {
		state.commitX11DisplayEdit()
	}
	if state.clickDashboard(id) {
		return
	}
	if state.clickAgentHosts(id) {
		return
	}
	if state.clickRemoteLogs(id) {
		return
	}
	if state.clickSessionLogs(id) {
		return
	}
	if state.fileNotices.click(id) {
		return
	}
	if state.clickSecretReveal(id) {
		return
	}
	defer state.runLaunches()
	defer state.sshSyncCheck()
	if state.clickAutofillPick(id) {
		return
	}
	if state.clickCompletion(id) {
		return
	}
	// The badge beside an inline suggestion is a part of the terminal control;
	// its press is handled there, and this is the path an assistive press or a
	// keyboard activation takes to the same menu.
	if session := state.terminalPageSession(id); session != nil && session.term != nil && id == session.term.parts.At(terminalPartGhostHint) {
		state.openGhostMenu(session)
		return
	}
	if session, local, ok := state.decodePaneHit(id); ok {
		if state.activeSessionID != session.ID && state.ActivatePane(session.ID) {
			state.save()
		}
		id = local
	}
	messages := state.messages
	if state.clickTransferCenter(id) {
		return
	}
	if state.clickRunningTransfer(id) || state.clickDesktopFileCancel(id) || state.clickDesktopReceiveAccept(id) {
		return
	}
	if state.aiClick(id) {
		return
	}
	if state.knownHosts.action != knownHostsActionNone {
		state.clickKnownHostsDialog(id)
		return
	}
	if state.clickTerminalInput(id) {
		return
	}
	if state.clickLocalShellPickerSetup(id) || state.clickLocalShellPickerElevated(id) {
		return
	}
	// A detached panel window's action belongs to its own window: the main
	// window's modal must not capture the hits it dispatches.
	modal := state.modal
	if state.moduleWindows.detachedInput {
		modal = modalNone
	}
	switch modal {
	case modalPasteReview:
		state.clickPasteReview(id)
		return
	case modalNewHost:
		state.clickHostDialog(id)
		return
	case modalDesktopSecurity:
		state.clickDesktopSecurity(id)
		return
	case modalDeleteHost:
		state.clickDeleteHostDialog(id)
		return
	case modalMoveHostGroup:
		state.clickMoveHostGroupDialog(id)
		return
	case modalRenameTab:
		state.clickTabRenameDialog(id)
		return
	case modalLocalStartupCommand:
		state.clickLocalStartupCommandDialog(id)
		return
	case modalDesktopResolution:
		state.clickDesktopResolutionDialog(id)
		return
	case modalAIRename:
		state.clickAIRenameDialog(id)
		return
	case modalCloseTabs:
		state.clickCloseTabsDialog(id)
		return
	case modalQuitKeepWindows:
		state.clickQuitKeepWindows(id)
		return
	case modalConnectionTimings:
		state.clickConnectionTimings(id)
		return
	case modalSessionLink:
		state.clickSessionLinkDialog(id)
		return
	case modalHostImportResult:
		state.clickHostImportResult(id)
		return
	case modalRecordingPlayback:
		state.clickRecordingPlayback(id)
		return
	case modalSessionImportPreview:
		state.clickSessionImportPreview(id)
		return
	case modalMobaEncoding:
		state.clickMobaEncoding(id)
		return
	case modalFileZillaEncryption:
		state.clickFileZillaEncryption(id)
		return
	case modalNewForward:
		state.clickForwardDialog(id)
		return
	case modalNewProxy:
		state.clickProxyDialog(id)
		return
	case modalProxyDeleteConfirm:
		state.clickProxyDeleteConfirm(id)
		return
	case modalProxyBatchAssociate:
		state.clickProxyBatchDialog(id)
		return
	case modalHostKey:
		state.clickHostKey(id)
		return
	case modalHostKeyDeploy:
		state.clickHostKeyDeployment(id)
		return
	case modalPassword:
		state.clickPassword(id)
		return
	case modalKeyPassphrase:
		state.clickKeyPassphrase(id)
		return
	case modalSSHUsername:
		state.clickSSHUsername(id)
		return
	case modalVaultUnlock:
		state.clickVaultUnlock(id)
		return
	case modalHighlightRule:
		state.clickHighlightDialog(id)
		return
	case modalRuleManager:
		state.clickRuleManager(id)
		return
	case modalTriggerAlert:
		if id == hitTriggerAlertClose {
			state.closeModal()
		}
		return
	case modalTriggerRule:
		state.clickTriggerDialog(id)
		return
	case modalSettingsManage:
		state.clickSettingsManage(id)
		return
	case modalAutofillRule:
		state.clickAutofillDialog(id)
		return
	case modalCredential:
		state.clickCredentialDialog(id)
		return
	case modalProxyProfile:
		state.clickProxyProfileDialog(id)
		return
	case modalAutofillConfirm:
		state.clickAutofillConfirm(id)
		return
	case modalDeleteRule:
		if !state.clickKeychainDeleteReview(id) {
			state.clickDeleteRuleDialog(id)
		}
		return
	case modalSnippetDelete:
		state.clickSnippetDeleteDialog(id)
		return
	case modalSnippetGroups:
		state.clickSnippetGroups(id)
		return
	case modalQuickSave:
		state.clickQuickSaveDialog(id)
		return
	case modalSnippetMoveGroup:
		state.clickSnippetMoveGroupDialog(id)
		return
	case modalSnippetGroupRename, modalSnippetGroupDelete:
		state.clickSnippetGroupDialog(id)
		return
	case modalSnippetVariables:
		state.clickSnippetVariablesDialog(id)
		return
	case modalImportSessions:
		state.clickImportSessions(id)
		return
	case modalImportAgent:
		state.clickImportAgent(id)
		return
	case modalTailscale:
		state.clickTailscale(id)
		return
	case modalFontPicker:
		state.clickFontPicker(id)
		return
	case modalThemeEditor:
		state.clickThemeEditor(id)
		return
	case modalOutboundProxy:
		state.clickOutboundProxy(id)
		return
	case modalForm:
		state.clickForm(id)
		return
	case modalRemoteTools:
		// Its controls are page elements and act during the page's paint.
		return
	case modalModuleWindows:
		state.clickModuleWindowsDialog(id)
		return
	case modalSFTPColumns:
		state.clickSFTPColumnSettings(id)
		return
	case modalSudoSFTP:
		state.clickSudoSFTP(id)
		return
	case modalVaultForget:
		state.clickVaultForget(id)
		return
	case modalRemoteClipboard:
		state.clickRemoteClipboard(id)
		return
	case modalFileTransfer:
		state.clickTransfer(id)
		return
	case modalXYTransfer:
		state.clickXYSetup(id)
		return
	case modalOpenLink:
		state.clickLaunchDialog(id)
		return
	case modalStateNotice:
		state.clickStateNotice(id)
		return
	case modalDevelopmentImport:
		state.clickDevelopmentImport(id)
		return
	case modalUpdate:
		state.clickUpdateDialog(id)
		return
	case modalUpdateProgress:
		state.clickUpdateProgress(id)
		return
	case modalFileProperties:
		state.clickFileProperties(id)
		return
	case modalCommandPalette:
		state.clickCommandPalette(id)
		return
	case modalShortcutCapture:
		state.clickShortcutCapture(id)
		return
	case modalWorkspaceDraft:
		state.clickWorkspaceDraft(id)
		return
	case modalWorkspaceSave:
		state.clickWorkspaceSave(id)
		return
	case modalWorkspaceTemplateDelete:
		state.clickWorkspaceTemplateDelete(id)
		return
	case modalLocalProxy:
		state.clickLocalProxy(id)
		return
	case modalCopyCredentialConfirm:
		state.clickCopyCredentialConfirmDialog(id)
		return
	case modalX11Access:
		state.clickX11Access(id)
		return
	}
	if state.clickHostOrder(id) || state.clickHostFields(id) || state.clickHostsPanel(id) || state.clickQuickConnectHint(id) || state.clickToolbarDockMenu(id) || state.clickWorkspaceTemplateManagement(id) ||
		state.clickHostGroupActions(id) || state.clickTabMenu(id) {
		return
	}
	if state.clickExpectCancel(id) || state.clickCancelTOTPWait(id) || state.clickPasteStop(id) || state.clickWorkspaceCommand(id) {
		return
	}
	if state.clickCommandsDrawer(id) {
		return
	}
	if state.clickFindPreferences(id) || state.clickTerminalFind(id) {
		return
	}
	if id == hitComposeToggle {
		if state.modal == modalNone && state.composerSession() != nil {
			state.toggleComposer()
		}
		return
	}
	if id == hitTerminalSnippets {
		// One button, one meaning: the picker, whatever the command bar's state.
		// Its own checkbox above the search field is the way back while hidden.
		state.openSnippetPicker()
		return
	}
	if id == hitLocalProxyOpen {
		session, _ := state.sessionByIDPointer(state.activeSessionID)
		state.openLocalProxy(session)
		return
	}
	if state.clickRemoteStats(id) || state.clickMux(id) {
		return
	}
	if state.clickMonitor(id) {
		return
	}
	if state.clickDesktop(id) {
		return
	}
	if state.clickHostManagement(id) {
		return
	}
	if state.clickSettingsCategory(id) {
		return
	}
	if state.clickFilesSettings(id) {
		return
	}
	if state.clickLaunchSettings(id) {
		return
	}
	if state.clickTerminalTools(id) || state.clickBackupSettings(id) || state.clickRemoteToolsOpen(id) || state.clickHostView(id) || state.clickBackground(id) {
		return
	}
	if state.clickWorkspaceHeader(id) {
		return
	}
	if state.clickWorkspaceLibrary(id) {
		return
	}

	switch {
	case id == hitTerminalRecord:
		if session, ok := state.sessionByIDPointer(state.activeSessionID); ok {
			state.toggleTerminalRecording(session)
		}
	case id == hitTerminalSaveOutput:
		if session, ok := state.sessionByIDPointer(state.activeSessionID); ok {
			state.saveTerminalOutput(session)
		}
	case id == hitTerminalRecordingExport:
		if session, ok := state.sessionByIDPointer(state.activeSessionID); ok {
			state.exportTerminalRecording(session)
		}
	case id.Scope() == connHits:
		state.clickConnection(id)
	case id == hitHosts || id == hitHome:
		if session, ok := state.sessionByIDPointer(state.activeSessionID); ok {
			state.suspendIdleSFTP(session)
		}
		state.clearBroadcast()
		state.setActiveSection(sectionHosts)
		state.save()
	case id == hitPinnedSFTP:
		if !state.pinnedSFTPTabVisible() {
			break
		}
		if session, ok := state.sessionByIDPointer(state.activeSessionID); ok {
			state.suspendIdleSFTP(session)
		}
		state.openPinnedSFTPTab()
	case id == hitPinnedSFTPClose:
		state.closePinnedSFTPTab()
	case id == hitCommandPaletteSFTP:
		state.openSFTPFromCommandPalette()
	case id == hitWorkspaces:
		if session, ok := state.sessionByIDPointer(state.activeSessionID); ok {
			state.suspendIdleSFTP(session)
		}
		state.clearBroadcast()
		state.setActiveSection(sectionWorkspaces)
		state.save()
	case id == hitNewTab || id == hitVerticalTabsNew:
		if state.terminalOnly {
			state.openLocalTerminal()
			state.pendingFocus = state.activeTerminalFocusHit()
		} else {
			state.openConnectPicker()
		}
	case id == hitTerminalOnlyToggle:
		state.chooseTerminalOnly(!state.terminalOnly)
	case id == hitWindowBarTabsList:
		state.toggleWindowTabPicker()
	case id == hitWindowBarTabsPrevious:
		state.scrollWindowBarTabs(-1)
	case id == hitWindowBarTabsNext:
		state.scrollWindowBarTabs(1)
	case id == hitVerticalTabsPin:
		state.setVerticalTabsAutoHide(!state.verticalTabs.autoHide)
		state.save()
	case id == hitNewWindow:
		state.openNewWindow()
	case id == hitSearch:
		// Pressing the box only focuses it; the runtime already did.
	case id == hitKeychain:
		state.clearBroadcast()
		state.setActiveSection(sectionKeys)
		state.save()
	case id == hitProxies:
		state.clearBroadcast()
		state.setActiveSection(sectionProxies)
		state.save()
	case id == hitPortForwarding:
		state.clearBroadcast()
		state.setActiveSection(sectionForwards)
		state.save()
	case state.documentTabClick(id):
	case state.remoteToolPanelClick(id):
	case state.clickNotes(id):
	case id == hitSnippets:
		state.clearBroadcast()
		state.setActiveSection(sectionSnippets)
		state.save()
	case id == hitKnownHosts:
		state.openKnownHosts()
	case state.devClick(id):
		// The development-only component gallery handled it; a release build has
		// no such page, so this is never its click.
	case id == hitAppNavigation:
		state.toggleAppNavigation()
	case id == hitSettings || id == hitWindowSettings:
		state.openSettings()
	case id == hitShortcutClearAll:
		state.shortcuts.unbindAll()
		state.unbindGlobalToggleShortcut()
		state.save()
	case id == hitSettingsRestoreDefaults:
		state.confirmRestoreSettingsDefaults()
	case id == hitShortcutReset:
		state.shortcuts = defaultShortcuts()
		state.terminalShortcutPriority = false
		state.terminalCtrlWCloseTab = false
		state.desktopCommandCtrlOff = false
		state.resetGlobalToggleShortcut()
		state.dropSnippetChordsTaken()
		state.save()
	case id == hitShortcutGlobalToggle:
		state.openGlobalShortcutCapture()
	case id == hitShortcutPriority:
		state.terminalShortcutPriority = !state.terminalShortcutPriority
		state.save()
	case id == hitShortcutCtrlWCloseTab:
		state.terminalCtrlWCloseTab = !state.terminalCtrlWCloseTab
		state.save()
	case id == hitShortcutDesktopCtrl:
		state.desktopCommandCtrlOff = !state.desktopCommandCtrlOff
		state.save()
	case id == hitConnect:
		if state.typedQuery() == "" {
			if !state.hostSort.enabled {
				state.chrome.quickConnectHintOpen = true
				state.chrome.quickConnectHintIndex = 0
			}
		} else {
			state.submitHostsPageSearch()
		}
	case id == hitAddHost || id == hitAddHostEmpty:
		state.openNewHostDialog()
	case id == hitAddHostGroup || id == hitNewHostGroup || id == hitHostsPanelNewGroup:
		state.openNewHostGroup()
	case id == hitImportSSHConfig:
		state.importSSHConfig()
	case id == hitLocalTerminalElevated:
		state.startElevatedTerminal("")
	case id == hitWindowLocalTerminal || id == hitHostsLocalTerminal:
		state.openLocalTerminal()
	case id == hitReopenLocalTab:
		state.reopenLocalTab()
	case id == hitGitHub:
		state.openExternal(aboutRepoURL)
	case id == hitTheme:
		// The button flips the look that is showing, which is a choice.
		if state.appearance.toggled() == appearanceLight {
			state.chooseAppearanceMode(appearancePinnedLight)
		} else {
			state.chooseAppearanceMode(appearancePinnedDark)
		}
		state.save()
	case id == hitCommandPalette:
		state.openCommandPalette()
	case id == hitHistoryOpen:
		state.toggleHistoryPanel()
		if state.historyPanelVisible() {
			state.pendingFocus = hitHistoryPanelSearch
		}
	case id == hitSettingsHistoryToggle:
		state.toggleHistory()
	case id == hitSettingsCompletionHint:
		state.history.acceptHintOff = !state.history.acceptHintOff
		if state.history.acceptHintOff {
			state.ghostMenu.open = false
		}
		state.save()
	case id == hitSettingsCompletionTab:
		state.history.tabCycle = !state.history.tabCycle
		state.save()
	case id == hitSettingsHistoryClear:
		state.askClearHistory()
	case id == hitPanePrevious:
		if state.activateRelativePane(-1) {
			state.save()
		}
	case id == hitPaneNext:
		if state.activateRelativePane(1) {
			state.save()
		}
	case id == hitPaneSplitHorizontal:
		state.splitWithCurrentHost(layoutcore.Horizontal)
	case id == hitPaneSplitVertical:
		state.splitWithCurrentHost(layoutcore.Vertical)
	case id.Scope() == hitWorkspaceFocusTab:
		state.selectWorkspaceFocusTab(layoutcore.PaneID(item(id)), true)
	case id == hitPaneMaximize:
		state.togglePaneMaximized(0)
	case id.Scope() == hitPaneMaximizeList:
		state.togglePaneMaximized(layoutcore.PaneID(item(id)))
	case id == hitPaneClose:
		state.closeActivePane()
	case state.clickSwitchConnection(id):
	case id == hitPaneRename:
		state.renameActiveTerminal()
	case state.clickNewTabPage(id), state.clickConnectPick(id):
	case id.Scope() == hitCommandSessionList:
		state.ActivatePane(uint32(item(id)))
		state.save()
	case id.Scope() == hitPaneBarCloseList:
		// The bar names the pane it closes; pressing one does not move focus to
		// it first, so closing the pane the user is not in leaves the keyboard
		// where it was.
		state.requestCloseSession(uint32(item(id)))
	case id.Scope() == hitPaneBroadcastPauseList:
		state.toggleBroadcastPause(uint32(item(id)))
	case id.Scope() == hitEmptyPaneBarCloseList:
		state.closeEmptyPane(layoutcore.PaneID(item(id)))
	case id.Scope() == hitPaneActivateList:
		index := item(id)
		state.refreshWorkspaceViews()
		if index < len(state.panes) && state.activatePane(state.deck.ActiveWorkspace(), state.panes[index].ID) {
			state.save()
		}
	case id.Scope() == hitHostList:
		if state.hostSort.enabled {
			break
		}
		hostID := uint32(item(id))
		if _, ok := state.hostByID(hostID); ok {
			state.selectedHostID = hostID
			state.status = messages.StatusSelected + state.hostLabel(hostID)
		}
	case tree.Within(id.Scope(), knownHostsHits):
		state.clickKnownHosts(id)
	case id.Scope() == hitShortcutRowList:
		state.openShortcutCapture(shortcutAction(uint32(item(id))) + 1)
	case tree.Within(id.Scope(), proxiesHits):
		state.clickProxies(id)
	case state.clickSnippetsPage(id):
	case state.clickCredentialPage(id):
	case id == hitInterfaceFontChoose:
		state.openInterfaceFontPicker()
	case state.clickSettingsSheet(id):
	case tree.Within(id.Scope(), settingsHits) || tree.Within(id.Scope(), toolbarSettingsHits):
		state.clickSettings(id)
	case tree.Within(id.Scope(), forwardsHits):
		state.clickForwards(id)
	case tree.Within(id.Scope(), keysHits):
		state.clickKeys(id)
	case id == hitADBMirror:
		state.clickADBMirror()
	case tree.Within(id.Scope(), sftpHits):
		// While a file-manager tab is in front it is the only sftp view painted,
		// so its overlays' window-named rows go to its window; otherwise the
		// docked panel takes them.
		if w := state.activeSFTPWindow(); w != nil && !w.closed {
			w.click(id)
		} else {
			state.clickSFTP(id)
		}
	case tree.Within(id.Scope(), filePropertiesHits):
		// The docked panel's properties dialog is one of the workbench modals
		// dispatched above. A file-manager tab declares its own in the same page
		// with the same identities, so its window has to act on it.
		if w := state.activeSFTPWindow(); w != nil && !w.closed && w.fileProperties.open {
			w.click(id)
		}
	case tree.Within(id.Scope(), sftpWindowHits):
		// The hand-painted controls of the file-manager tab keep the window's
		// own identities; the workbench page routes the press to its window.
		// The docked panel's favorite editor is declared in this page with the
		// same identities, and goes to the panel when no tab is in front.
		if w := state.activeSFTPWindow(); w != nil && !w.closed {
			w.click(id)
		} else if session, ok := state.sessionByIDPointer(state.activeSessionID); ok && session.files != nil {
			if state.panelContainerMenu.open && state.panelContainerMenu.sessionID == session.ID {
				state.clickSFTP(id)
			} else if session.files.bookmark.open {
				sftpPlaceBrowser{owner: state, session: session, view: session.files}.clickBookmarkEditor(id)
			}
		}
	case id.Scope() == hitTabCloseList:
		state.closeWorkspace(layoutcore.WorkspaceID(uint32(item(id))))
	case id.Scope() == hitTabList:
		workspaceID := layoutcore.WorkspaceID(uint32(item(id)))
		if workspaceID != 0 {
			if state.activateWorkspace(workspaceID) {
				state.save()
			}
		}
	case id.Scope() == docTabCloseList:
		if doc := state.documentTabByID(uint32(item(id))); doc != nil {
			state.requestCloseDocumentTab(doc)
		}
	case id.Scope() == docTabList:
		state.activateDocumentTab(uint32(item(id)))
	case id == hitSettingsTabClose:
		state.closeSettingsTab()
	case id == hitSettingsTab:
		state.activateSettingsTab()
	}
}

func (state *State) openNewWindow() {
	if state.options.NewWindow == nil {
		return
	}
	if err := state.options.NewWindow(); err != nil {
		state.showActionFailure(state.messages.NewWindow, err, state.messages.ActionFeedback.NewWindowFailed)
	}
}

// Cancel first: closing the picture can wait for I/O on the connection's tunnel.
func (session *Session) endConnection() {
	if session.conn != nil {
		session.conn.Cancel()
	}
	session.closeDesktop()
}

// closeSession ends a tab: its connection and shell are released and the
// neighbouring tab, or the host list when it was the last, takes over.
func (state *State) closeSession(id uint32) {
	state.endSession(id, false)
}

// endSession releases a session's connection and shell. keepPane leaves its
// pane in the split, empty, for the session that switches in (see
// switchConnection); otherwise the pane closes with it, as closeSession says.
func (state *State) endSession(id uint32, keepPane bool) {
	// The tab may be the last live one: after it is gone the watcher has
	// nothing left to report on.
	defer state.syncLinkWatch()
	if workspace, _, ok := state.deck.PaneForSession(layoutcore.SessionID(id)); ok && !keepPane &&
		state.deck.Locked(workspace) && len(state.deck.Panes(workspace, nil)) == 1 {
		state.askCloseLockedTab(workspace)
		return
	}
	defer state.syncRemoteToolsWindows()
	state.closeDetachedPanelsForSession(id)
	delete(state.broadcastPaused, id)
	index := -1
	for at := range state.sessions {
		if state.sessions[at].ID == id {
			index = at
		}
	}
	if index < 0 {
		return
	}
	defer state.save()
	defer memoryTrim.request()
	session := &state.sessions[index]
	session.mcpDuplicate.report(errNoSession)
	session.stopLatency()
	if session.term != nil {
		state.releaseTerminalPrimary(session.term)
	}
	session.closeSSHBrowser()
	session.stopRemoteLogs()
	state.leaveLocalProxy(session)
	if session.transferBusy() {
		state.abandonTransfer(session)
	}
	// Closing a tab cancels its connection and deletes the Session in this call,
	// so the terminal PhaseClosed is never observed; the row is finalized here.
	state.finishSessionLog(session, sessionlog.StatusEnded, sessionlog.ReasonUserClosed)
	state.cancelReconnect(session)
	state.stopBitwardenLookup(session.ID)
	if state.bitwarden.unlockSession == session.ID {
		state.stopBitwardenUnlock()
	}
	state.stopSessionForwards(session.ID, false)
	state.stopSessionOnlyForwards(session, false)
	if session.term != nil {
		// Closing removes the session before the next pump can report shell
		// termination. Complete any waiter and start background result expiry.
		session.term.finishExec(endShell)
		if session.term.screen != nil {
			session.term.screen.DiscardPendingImages()
		}
		if session.term.shell != nil {
			session.term.recording.stop()
			releaseShell(session.term.shell)
			session.term.shell = nil
		}
		state.stopTerminalOutputLog(session.term)
	}
	session.term.abandonShell()
	session.term.stopIdleKeepAlive()
	state.dropExternalEdits(session.ID)
	state.closeSFTPTabForSource(session.ID)
	state.closeCompletionPath(session)
	state.closeSFTP(session)
	state.stopRemoteStats(session)
	state.forgetMuxLogin(session.ID)
	session.endConnection()
	if state.modalSession == id {
		state.closeModal()
	}
	removedPlace := -1
	wasActiveWorkspace := false
	if workspaceID, paneID, ok := state.deck.PaneForSession(layoutcore.SessionID(id)); ok && keepPane {
		_, _ = state.deck.Unbind(workspaceID, paneID)
	} else if ok {
		_, _ = state.deck.ClosePane(workspaceID, paneID)
		// The last pane of a tab takes the tab with it.
		remaining := len(state.deck.Panes(workspaceID, nil))
		if remaining == 0 {
			state.workspaceTabs = state.deck.Workspaces(state.workspaceTabs[:0])
			removedPlace = state.windowTabIndex(windowTab{kind: windowTabWorkspace, id: uint32(workspaceID)})
			wasActiveWorkspace = state.activeSection == sectionTerminal && state.deck.ActiveWorkspace() == workspaceID
			_, _ = state.deck.RemoveWorkspace(workspaceID, nil)
			delete(state.temporaryWorkspaceLayouts, workspaceID)
			delete(state.managedWorkspaceLayouts, workspaceID)
			delete(state.ai.openWorkspaces, workspaceID)
			state.clearWorkspaceBroadcast(workspaceID)
		} else if remaining < 2 {
			state.setTabBroadcast(workspaceID, false)
			state.nameCollapsedWorkspace(workspaceID)
		}
		if remaining > 0 {
			state.syncWorkspaceAutoTitle(workspaceID)
		}
	}
	// Delete rather than truncating an append: the vacated slot must not keep
	// the closed session's terminal and scrollback reachable.
	if session.notifyUnread {
		defer state.options.Group.refreshTerminalDockBadge()
	}
	state.sessions = slices.Delete(state.sessions, index, index+1)
	state.aiForgetClosedSession(id)
	state.syncActiveSession()
	state.fitTerminals()
	state.fitSFTP(state.viewport)
	state.rebuildTabOptions()
	if removedPlace >= 0 && wasActiveWorkspace {
		if !state.activateTabAfterClose(removedPlace) {
			state.setActiveSection(sectionHosts)
		}
	} else if state.deck.ActiveWorkspace() == 0 && state.activeSection == sectionTerminal {
		state.setActiveSection(sectionHosts)
	}
	if keepPane || state.activeSessionID != 0 && state.activeSessionID != id {
		return
	}
	if len(state.sessions) == 0 {
		state.activeSessionID = 0
		if state.deck.ActiveWorkspace() == 0 && state.activeSection == sectionTerminal {
			state.setActiveSection(sectionHosts)
		}
		return
	}
	state.activeSessionID = state.sessions[min(index, len(state.sessions)-1)].ID
}

// closeActivePane is what Close Pane does to the pane in front. The settings
// page stands where the panes would, as a tab of its own, so the command takes
// that page away there; any other page in front leaves no pane to close, and
// the terminal tab kept behind it must not be reached from there.
func (state *State) closeActivePane() {
	if state.activeSection == sectionSettings {
		state.closeSettingsTab()
		return
	}
	if !state.terminalPage() {
		return
	}
	workspaceID := state.deck.ActiveWorkspace()
	if state.deck.Locked(workspaceID) && len(state.deck.Panes(workspaceID, nil)) == 1 {
		state.closeWorkspace(workspaceID)
		return
	}
	paneID := state.deck.ActivePane(workspaceID)
	pane, ok := state.deck.Pane(workspaceID, paneID)
	if !ok {
		return
	}
	if pane.SessionID != 0 {
		state.requestCloseSession(uint32(pane.SessionID))
		return
	}
	state.closeEmptyPane(paneID)
}

// closeEmptyPane closes an empty split pane directly without moving focus away
// when another pane holds the keyboard.
func (state *State) closeEmptyPane(paneID layoutcore.PaneID) {
	if !state.terminalPage() {
		return
	}
	workspaceID := state.deck.ActiveWorkspace()
	pane, ok := state.deck.Pane(workspaceID, paneID)
	if !ok || pane.SessionID != 0 {
		return
	}
	activeBefore := state.deck.ActivePane(workspaceID)
	if _, err := state.deck.ClosePane(workspaceID, paneID); err != nil {
		return
	}
	remaining := len(state.deck.Panes(workspaceID, nil))
	if remaining < 2 {
		state.setTabBroadcast(workspaceID, false)
		state.nameCollapsedWorkspace(workspaceID)
	}
	if remaining > 0 {
		state.syncWorkspaceAutoTitle(workspaceID)
	}
	state.syncActiveSession()
	state.refreshWorkspaceViews()
	state.fitWorkspaceTerminals(workspaceID)
	state.fitSFTP(state.viewport)
	state.rebuildTabOptions()
	if activeBefore == paneID && remaining > 0 {
		state.workspaceHeaderFocusPending = state.activePaneContentFocus()
	}
	state.save()
}

// closeActivePaneOrTab is what Command+W does: in a split workspace it closes
// the active pane, and a workspace of one pane closes its tab. A page with no
// terminal on show (the host list, with or without tabs open behind it) has
// nothing of that kind to close, so the window closes instead.
func (state *State) closeActivePaneOrTab() {
	// The page in front, not its bar tab: with the tabs in the sidebar the bar
	// shows none, yet the page is still what Command+W closes.
	if state.activeSection == sectionSettings {
		state.closeSettingsTab()
		return
	}
	if state.activeSection == sectionSFTP {
		if w := state.activeSFTPWindow(); w != nil {
			if w.anyModalOpen() || w.subtabInlineActive() {
				return
			}
			if tab := w.activeSideTab(); tab != nil {
				if side, ok := w.sideOfTab(tab); ok {
					w.requestClosePaneTab(side, tab.id)
				}
			}
		}
		return
	}
	if state.activeSection == sectionDocument {
		if doc := state.activeDocumentTabWindow(); doc != nil {
			state.requestCloseDocumentTab(doc)
		}
		return
	}
	workspaceID := state.deck.ActiveWorkspace()
	if workspaceID == 0 || state.activeSection != sectionTerminal {
		if state.options.CloseWindow != nil {
			state.options.CloseWindow()
		}
		return
	}
	if len(state.deck.Panes(workspaceID, nil)) > 1 {
		state.closeActivePane()
		return
	}
	state.closeWorkspace(workspaceID)
}

func (state *State) closeWorkspace(id layoutcore.WorkspaceID) {
	if state.deck.Locked(id) {
		state.askCloseLockedTab(id)
		return
	}
	state.askCloseTabs(0, func(position int) bool { return state.workspaceTabs[position].ID == id })
}

// closeWorkspaceNow releases a tab after the caller has handled confirmation.
func (state *State) closeWorkspaceNow(id layoutcore.WorkspaceID) {
	state.workspaceTabs = state.deck.Workspaces(state.workspaceTabs[:0])
	state.rememberClosedLocalTab(id)
	place := state.windowTabIndex(windowTab{kind: windowTabWorkspace, id: uint32(id)})
	previousSection := state.activeSection
	wasActive := previousSection == sectionTerminal && state.deck.ActiveWorkspace() == id
	sessions, err := state.deck.RemoveWorkspace(id, nil)
	if err != nil {
		return
	}
	state.closeNoteSidebar(id)
	delete(state.ai.openWorkspaces, id)
	delete(state.temporaryWorkspaceLayouts, id)
	delete(state.managedWorkspaceLayouts, id)
	state.clearWorkspaceBroadcast(id)
	for _, sessionID := range sessions {
		state.closeSession(uint32(sessionID))
	}
	state.syncActiveSession()
	state.rebuildTabOptions()
	if wasActive {
		if !state.activateTabAfterClose(place) {
			state.setActiveSection(sectionHosts)
		}
	} else if state.activeSection != previousSection {
		// Closing a background tab leaves the page in front where it was, even
		// when its last session was also the last one in the window.
		state.setActiveSection(previousSection)
	}
	state.save()
	state.leaveClosedTerminalOnly()
}

// canReconnect reports whether a tab has nothing live left to talk to.
// redialable reports whether the tab can be dialed again when it ends. A tab
// that runs its own shell can. A command tab borrowed another tab's connection
// for one command; it can when that command only reattaches to something that
// outlives the connection on the host, as a named multiplexer session does, so
// attaching again brings the same session back. A container's shell is gone
// with its exec, and a session opened with no name cannot be found again: their
// tabs are not dialed again.
func (session *Session) redialable() bool {
	return !session.duplicatePending && (session.containerCommand == "" || session.muxName != "")
}

func (state *State) canReconnect(session *Session) bool {
	return session.redialable() && (session.restored || session.term != nil && session.term.shell == nil &&
		(session.term.ended || session.phase == sshconn.PhaseFailed || session.phase == sshconn.PhaseClosed))
}

// reconnect dials a tab's host again in the same tab.
func (state *State) reconnect(session *Session) {
	if !session.redialable() {
		return
	}
	session.pendingExecute = pendingSFTPExecute{}
	if session.muxName != "" {
		// Connect is the user's: it dials on its own if it has to, and may
		// ask. A look already on its way for the restore answers to it.
		session.muxRestoring, session.autoRestore = false, false
		if session.muxChecking {
			session.muxManual = true
		}
		state.reattachMux(session)
		return
	}
	state.startConnection(session, session.host)
	state.status = state.messages.StatusOpened + session.Title
}

// clickHostDialog handles the New Host dialog. Clicks on its fields only move
// focus, which the runtime already did; clicks anywhere else are swallowed.
func (state *State) clickHostDialog(id gfx.ID) {
	if state.clickExpect(id) || state.clickHostGroupPicker(id) {
		return
	}
	if state.clickHostTags(id) {
		return
	}
	if state.clickHostType(id) {
		return
	}
	switch id {
	case hitDialogClose, hitDialogCancel:
		state.cancelHostTest()
		state.editor.password, state.editor.passphrase = text.Editor{}, text.Editor{}
		state.dialogError = ""
		state.status = state.messages.StatusEditCanceled
		state.restoreAfterHostDialog()
	case hitDialogSubmit:
		state.submitHostDialog()
	case hitDialogVaultForget:
		state.openVaultForgetFromDialog()
	case hitDialogTest:
		state.startHostTest()
	case hitHostProxyConfigure:
		if state.editor.protocol != protocolSerial && state.editor.protocol != protocolWSL && state.editor.protocol != protocolLocal {
			state.openHostProxyDialog()
		}
	case hitHostJumpConfigure:
		state.openHostJumpRoute()
	default:
		state.clickHostProtocol(id)
	}
}

// openNewHostDialog opens the New Host dialog directly on its form (defaulting
// to SSH) with the grouped connection-type sidebar beside it on desktop-width
// windows so SSH and RDP users need no extra modal step.
func (state *State) openNewHostDialog() {
	state.openHostDialog()
}

// openHostDialog resets the form and shows the modal on the form itself, for a
// prefilled target, a host being edited or copied, and the dialogs that add a
// host for something else.
func (state *State) openHostDialog() {
	state.cancelHostTest()
	state.editor.newSSHPort = state.defaultSSHPort
	state.editor.reset()
	defaults := state.sshHostDefaults
	state.editor.sshDefaults = &defaults
	state.editor.applySSHDefaults(state.editor.protocol == protocolSSH)
	state.editor.agentAccess = state.effectiveAgentHostMode() == agentHostModeAll
	state.hostDialogMode = hostDialogAdd
	state.hostDialogID = 0
	state.hostDialogOriginal = nil
	state.dialogError = ""
	state.modal = modalNewHost
}

// clearSearch clears the hosts page's search query and restores the visible host list.
func (state *State) clearSearch() {
	state.search = text.Editor{}
	state.syncVisible()
}

// syncVisible rebuilds the list of hosts the search box lets through when the
// text or the host list changed since it was last built, and does nothing
// otherwise, so painting an unchanged window stays free of work.
func (state *State) syncVisible() {
	query := state.search.String()
	hostsChanged := state.visible == nil || len(state.hosts) != state.visibleHosts
	if hostsChanged {
		state.refreshHostTagChoices()
	}
	filterChanged := state.hostSearchType != state.hostSearchGroups.kind ||
		!strings.EqualFold(state.hostSearchTag, state.hostSearchGroups.tag) ||
		state.exactSearch != state.hostSearchGroups.exact
	if !hostsChanged && !filterChanged && query == state.visibleQuery {
		return
	}
	state.visibleQuery, state.visibleHosts = query, len(state.hosts)
	if filterChanged {
		// As with a group filter, a batch action must not keep old targets.
		state.hostSelections = state.hostSelections[:0]
		state.hostsScroll = 0
	}
	if filterChanged || hostsChanged && state.hostSearchTag != "" {
		if host, ok := state.selectedHost(); ok && !state.matchesSearchScope(host) {
			state.selectedHostID = 0
		}
	}
	state.hostSearchGroups.setExact(state.exactSearch)
	state.hostSearchGroups.setQuery(query, state.hostSearchType, state.hostSearchTag)
	state.visible = state.visible[:0]
	if state.visible == nil {
		state.visible = make([]int, 0, len(state.hosts))
	}
	for index, host := range state.hosts {
		if state.hostSearchGroups.matches(host) {
			state.visible = append(state.visible, index)
		}
	}
	state.sortVisibleHosts()
	state.refreshHostSelection()
	state.rebuildHostTreeRows()
}

// hostIsVisible reports whether the search box currently lets a host through.
func (state *State) hostIsVisible(id uint32) bool {
	for _, index := range state.visible {
		if state.hosts[index].ID == id {
			return true
		}
	}
	return false
}

// typedQuery is the text in the search box without surrounding blanks.
func (state *State) typedQuery() string {
	return strings.TrimSpace(state.search.String())
}

// connectTyped connects to what the search box holds: a saved host named
// exactly by its label or address, the single or selected visible host matching
// a filter query, or else a target written as [user@]host[:port]. Text that is
// neither shows a warning and connects nowhere.
func (state *State) connectTyped() {
	query := state.typedQuery()
	if query == "" {
		return
	}
	state.syncVisible()
	scope := state.hostsPageConnectionScope()
	if host, handled := state.filteredHostsPageTarget(query, scope); handled {
		if host.ID != 0 {
			state.selectedHostID = host.ID
			state.activateHostRow(host)
		}
		return
	}
	state.connectQuery(query, scope)
}

// connectQuery connects to what a search box holds for a host list narrowed by
// type, group and tag: a saved host named exactly by its label or address, or
// else a target the text spells out (see parseConnection). Text that is neither
// shows a warning and connects nowhere. The hosts page and the session manager
// share it so their search boxes open a typed target the same way.
func (state *State) connectQuery(query string, scope quickConnectScope) {
	if query == "" {
		return
	}
	var named []Host
	hiddenMatch := false
	for _, host := range state.hosts {
		if strings.EqualFold(host.Label, query) || strings.EqualFold(host.Address, query) {
			if !scope.matches(host) {
				hiddenMatch = true
				continue
			}
			named = append(named, host)
		}
	}
	if len(named) > 0 {
		chosen := named[0]
		for _, host := range named {
			if host.ID == state.selectedHostID {
				chosen = host
			}
		}
		state.selectedHostID = chosen.ID
		state.activateHostRow(chosen)
		return
	}
	if hiddenMatch {
		state.showActionWarning(state.messages.Connect, state.messages.NoMatches)
		return
	}
	parsed, err := parseConnection(query)
	if err != nil {
		state.showActionWarning(state.messages.Connect, state.messages.ActionFeedback.InvalidConnection)
		return
	}
	scope.applyProtocol(&parsed)
	state.connectParsedInScope(parsed, scope.matches, false)
}

func (state *State) matchesSearchScope(host Host) bool {
	return state.hostsPageConnectionScope().matches(host)
}

// connectParsed opens a target that was typed or came from outside: the saved
// host it spells out, or else a temporary one. A link's password rides on the
// copy for this connection only.
func (state *State) connectParsed(parsed connection) {
	state.connectParsedInScope(parsed, nil, false)
}

// setLinkPassword gives host the one-time password a link carried and starts a
// new link origin for it. The origin outlives the password, which is cleared
// once answered, so the connection still knows it is a ticket's own. The
// credential is the login the link asked for, so an SSH connection offers the
// password methods directly instead of probing keys or an agent first;
// a restricted gateway may end the connection over that probe.
func (state *State) setLinkPassword(host *Host, password string) {
	host.linkPassword = password
	if password == "" {
		return
	}
	if host.Protocol.usesSSH() {
		host.Auth = authPassword
	}
	state.nextLinkOrigin++
	host.linkOrigin = state.nextLinkOrigin
}

// connectParsedInNewTab is connectParsed for the new-tab picker, where choosing
// a target always opens a separate session even when reuse is enabled.
func (state *State) connectParsedInNewTab(parsed connection) {
	state.connectParsedInScope(parsed, nil, true)
}

func (state *State) connectParsedInScope(parsed connection, allowed func(Host) bool, newTab bool) {
	if state.sizedLinkWindow(&parsed, func(window *State, target connection) {
		window.aiPost(func(window *State) { window.connectParsedInScope(target, allowed, newTab) })
	}) {
		return
	}
	hiddenMatch := false
	open := func(host Host) bool {
		if allowed != nil && !allowed(host) {
			hiddenMatch = true
			return false
		}
		chosen := host
		state.setLinkPassword(&chosen, parsed.password)
		if parsed.alternateShell != "" {
			chosen.AlternateShell = parsed.alternateShell
		}
		if parsed.desktopSize != (desktopSize{}) {
			chosen.DesktopWidth, chosen.DesktopHeight = parsed.desktopSize.width, parsed.desktopSize.height
		}
		if parsed.interactiveOnly {
			chosen.InteractiveOnly = true
			chosen.InteractiveSFTP = parsed.interactiveSFTP && !chosen.DeviceConsole
		}
		if parsed.idleKeepAlive > 0 {
			chosen.IdleKeepAlive = parsed.idleKeepAlive
		}
		state.selectedHostID = chosen.ID
		state.openParsedHost(chosen, parsed.files, newTab)
		return true
	}
	// Typing out a saved host in full is opening that host.
	parsed = state.resolveFileTarget(parsed)
	for _, host := range state.hosts {
		if targetNamesHost(host, parsed) && (host.Protocol != protocolFTP || host.FTPMode == parsed.ftpMode) && open(host) {
			return
		}
	}
	// A target typed without naming its protocol also opens a saved host of
	// another protocol at that endpoint: the search box's bare address already
	// does, and a remote desktop's card prints its address without "ssh://".
	if !parsed.explicitProtocol {
		for _, host := range state.hosts {
			if strings.EqualFold(host.Address, parsed.host) && host.Port == parsed.port &&
				(parsed.user == "" || parsed.user == host.User) && open(host) {
				return
			}
		}
	}
	if hiddenMatch {
		state.showActionWarning(state.messages.Connect, state.messages.NoMatches)
		return
	}
	user, port := parsed.user, parsed.port
	if parsed.quickConnect && user == "" {
		user, port = state.quickConnectAccount(parsed.protocol, parsed.host, parsed.port, parsed.explicitPort, !parsed.files)
	}
	if parsed.protocol == protocolRDP && user == "" {
		// A saved RDP host carries its own account, but a typed target has to
		// name it: the server never asks for the Windows login itself.
		state.showActionWarning(state.messages.Connect, state.messages.Desktop.ErrRDPUser)
		return
	}
	adhoc := Host{
		Label: parsed.host, Address: parsed.host, User: user, Port: port,
		Protocol: parsed.protocol, Terminal: parsed.terminal, ViaSSH: parsed.viaSSH,
		AlternateShell: parsed.alternateShell,
		DesktopWidth:   parsed.desktopSize.width, DesktopHeight: parsed.desktopSize.height,
		InteractiveOnly: parsed.interactiveOnly, InteractiveSFTP: parsed.interactiveSFTP, FTPMode: parsed.ftpMode, quickConnect: parsed.quickConnect,
	}
	state.setLinkPassword(&adhoc, parsed.password)
	adhoc.applyNewHostDefaults()
	// Only a target the user typed takes the new-SSH-host defaults: a link, a
	// launch argument or an address picked from terminal output must not turn
	// on agent or X11 forwarding.
	if adhoc.quickConnect && adhoc.Protocol == protocolSSH {
		state.sshHostDefaults.applyTo(&adhoc)
	}
	if parsed.idleKeepAlive > 0 {
		adhoc.IdleKeepAlive = parsed.idleKeepAlive
	}
	adhoc.finish()
	adhoc.Label = adhoc.target
	if parsed.label != "" {
		adhoc.Label = parsed.label
	}
	state.openParsedHost(adhoc, parsed.files, newTab)
}

// quickConnectAccount is the account and port a temporary connection uses when
// the typed target named no account: the saved quick-connect credential for
// that address and protocol when there is one, otherwise the protocol's
// default login. With no default SSH username set, an SSH terminal leaves the
// account empty instead of using root when the user asked to be prompted for
// it; the tab then asks before it dials.
func (state *State) quickConnectAccount(protocol hostProtocol, address string, port uint16, explicitPort, terminal bool) (string, uint16) {
	if user, savedPort, ok := state.rememberedQuickConnectAccount(protocol, address, port, explicitPort); ok {
		return user, savedPort
	}
	if (terminal && protocol == protocolSSH || protocol == protocolSFTP) && state.sshPromptUsername && strings.TrimSpace(state.defaultSSHUsername) == "" {
		return "", port
	}
	return state.quickConnectDefaultUser(protocol), port
}

// quickConnectDefaultUser is the account a temporary connection uses when the
// typed target named none: the configured new-SSH-host username, or root for
// SSH; Windows' built-in Administrator for RDP, which has no server-side login
// prompt. Other protocols leave the account empty.
func (state *State) quickConnectDefaultUser(protocol hostProtocol) string {
	switch protocol {
	case protocolSSH, protocolSFTP:
		if username := strings.TrimSpace(state.defaultSSHUsername); username != "" {
			return username
		}
		return "root"
	case protocolRDP:
		return "administrator"
	}
	return ""
}

// openParsedHost opens the terminal a target asked for, or the file window when
// the request came from an Xftp or sftp link. The user's Files setting decides
// how a window appears; when files are set to live in the session panel, the
// link opens the session that owns one. newTab always creates a separate
// session instead of reusing one for the same host.
func (state *State) openParsedHost(host Host, files, newTab bool) {
	if (files || host.Protocol.filesOnly()) && host.fileEndpoint() && state.sftpManagersAvailable() {
		state.openHostSFTPWindow(host)
		return
	}
	if newTab {
		state.newHostSession(host)
		return
	}
	state.openHostSession(host)
}

// hostForRow maps a host row's hit identity back to its host. The cards and the
// other pages name a row with hitHostList; the list view's rows are named by its
// Tree, whose keys the page maps back to the visible rows.
func (state *State) hostForRow(id gfx.ID) (Host, bool) {
	if id.Scope() == hitHostList {
		return state.hostByID(uint32(item(id)))
	}
	if entry, ok := state.hostListRowFromHit(id); ok && entry.Kind == hostTreeHost {
		return state.hosts[entry.HostIndex], true
	}
	return Host{}, false
}

// Pointer handles the pointer events the runtime does not turn into clicks. A
// double click on a host row connects to it.
func (state *State) Pointer(event gfx.PointerEvent) (outcome gfx.EventResult) {
	if event.Kind == gfx.PointerDown {
		state.cancelCtrlCArm()
	}
	if state.trackTabHover(event) {
		defer func() { outcome.Repaint = true }()
	}
	if state.modal == modalAppLock && !state.appAccessBlocked() {
		if appLockOwns(event.Target) {
			return gfx.EventResult{}
		}
		return gfx.EventResult{Handled: true}
	}
	if state.appAccessBlocked() {
		if appLockOwns(event.Target) {
			return gfx.EventResult{}
		}
		return gfx.EventResult{Handled: true}
	}
	// A drag owns the pointer from the press it captures to its release: the
	// panes may change size on every motion, and the shells wait for the end.
	switch event.Kind {
	case gfx.PointerDown, gfx.PointerMove:
		if event.Captured {
			state.pointerHeld = true
		}
	case gfx.PointerUp, gfx.PointerExit:
		if state.pointerHeld {
			state.pointerHeld = false
			state.flushShellSizes()
		}
	}
	if state.noteExit != nil {
		if isNoteExitHit(event.Target) {
			return gfx.EventResult{}
		}
		return gfx.EventResult{Handled: true}
	}
	defer state.afterEvent(&outcome)
	if state.activeSection == sectionSettings && state.settingsDemoPointer(event) {
		defer func() { outcome.Repaint = true }()
	}
	// A middle click that dismissed the files drawer must not also paste
	// into the terminal underneath on the next press of the same sequence.
	if state.sftpDrawerMiddleClick && event.Kind == gfx.PointerDown {
		if event.Button == gfx.PointerButtonMiddle && event.ClickCount > 1 {
			return gfx.EventResult{Handled: true}
		}
		state.sftpDrawerMiddleClick = false
	}
	if result := state.sftpRenameClick(nil, event); result.Handled {
		return result
	}
	if event.Kind == gfx.PointerDown && event.Target.IsZero() {
		// A press on bare ground blurs the window; with a desktop holding the keyboard the
		// keyboard stays the desktop's, as after a click on one of Motty's controls.
		defer func() {
			if outcome.Focus.IsZero() && !outcome.Blur && state.desktopHoldsTheKeyboard() {
				outcome.Focus = state.activeTerminalFocusHit()
			}
		}()
	}
	if state.modal == modalPasteReview {
		return state.pasteReview.code.Pointer(event)
	}
	if state.trackHostListBar(event) {
		defer func() { outcome.Repaint = true }()
	}
	// A fullscreen desktop's unpinned bar appears while the pointer reaches the
	// edge it is docked to, before the pointer's press can land on the picture
	// there.
	if state.trackDesktopFullscreenBar(event) {
		defer func() { outcome.Repaint = true }()
	}
	// A press on the bar itself moves it, before the picture can take the press.
	if result, handled := state.desktopBarPointer(event); handled {
		return result
	}
	if event.Kind == gfx.PointerDown && !workspaceInlineOwns(event.Target) {
		state.workspaceCommandEdit = workspaceCommandInline{}
	}
	// A press anywhere but on the tab-name field applies the drafted name, the
	// way an in-place edit ends when its surface loses the pointer. The press
	// then goes on to what it hit, with the tab already named.
	if event.Kind == gfx.PointerDown && state.tabInlineActive() && event.Target != hitTabInline {
		if !state.commitTabInline() {
			return gfx.EventResult{Handled: true, Focus: hitTabInline, Repaint: true}
		}
	}
	if event.Kind == gfx.PointerDown && state.modal == modalNone && event.Target != hitSFTPSubtabInline {
		if w := state.activeSFTPWindow(); w != nil && w.subtabInlineActive() && !w.anyModalOpen() {
			if !w.commitSubtabInline() {
				return gfx.EventResult{Handled: true, Focus: hitSFTPSubtabInline, Repaint: true}
			}
		}
	}
	if result := state.remoteLogResize(event); result.Handled {
		return result
	}
	if result := state.commandsDrawerResize(event); result.Handled {
		return result
	}
	if result, handled := state.remoteLogPointer(event); handled {
		return result
	}
	if state.activeDocumentTabWindow() == nil {
		if result := state.notesPointer(event); result.Handled {
			return result
		}
	}
	if result := state.toolbarDockPointer(event); result.Handled {
		return result
	}
	if result := state.dockHandlePointer(event); result.Handled {
		return result
	}
	if result, handled := state.dockDividerPointer(event); handled {
		return result
	}
	if result, handled := state.hostsPanelPointer(event); handled {
		return result
	}
	// A mouse toggle changes input routing; return typing to its source terminal.
	// Leave the click unhandled so the runtime still activates the switch.
	if event.Kind == gfx.PointerUp && (event.Target == hitWorkspaceHeaderBroadcast || event.Target == hitWorkspaceHeaderLayoutDismiss) &&
		(event.Button == gfx.PointerButtonPrimary || event.Button == gfx.PointerButtonNone) {
		return gfx.EventResult{Focus: state.activeTerminalFocusHit(), Repaint: true}
	}
	if result, handled := state.workspaceCardsPointer(event); handled {
		return result
	}
	if result, handled := state.workspaceLibraryPointer(event); handled {
		return result
	}
	if state.modal == modalFileProperties {
		if event.Target == hitFilePropertiesClose || event.Target == hitFilePropertiesDismiss {
			return gfx.EventResult{}
		}
		return gfx.EventResult{Handled: true}
	}
	if state.modal == modalNone {
		if w := state.activeSFTPWindow(); w != nil && w.fileProperties.open {
			// A file-manager tab's properties dialog is modal for its tab, not a
			// workbench modal: only its own close actions reach the runtime.
			if event.Target == hitFilePropertiesClose || event.Target == hitFilePropertiesDismiss {
				return gfx.EventResult{}
			}
			return gfx.EventResult{Handled: true}
		}
	}
	if result, handled := state.localProxyPointer(event); handled {
		return result
	}
	if state.trackVerticalTabs(event) {
		defer func() { outcome.Repaint = true }()
	}
	if result := state.verticalTabsResizePointer(event); result.Handled {
		return result
	}
	if result, handled := state.verticalTabsScrollPointer(event); handled {
		return result
	}
	if state.trackWindowBarScroll(event) {
		defer func() { outcome.Repaint = true }()
	}
	if result, handled := state.windowBarScrollPointer(event); handled {
		return result
	}
	if state.aiTrackPointer(event) {
		defer func() { outcome.Repaint = true }()
	}
	if result, handled := state.commandPalettePointer(event); handled {
		return result
	}
	// The menu opens where the pointer is in the window, which the pane
	// translation below would otherwise hide.
	state.terminalMenu.pointer = gfx.Point{X: event.X, Y: event.Y}
	if result, handled := state.devEditorPointer(event); handled {
		return result
	}
	if result, handled := state.menuPointer(event); handled {
		return result
	}
	if result, handled := state.paneTitleMenuPointer(event); handled {
		return result
	}
	if result, handled := state.paneTabsDoubleClick(event); handled {
		return result
	}
	if result, handled := state.tabMiddlePointer(event); handled {
		return result
	}
	if result, handled := state.workspaceFocusTabsPointer(event); handled {
		return result
	}
	if result, handled := state.tabDragPointer(event); handled {
		return result
	}
	state.hostPressPointer(event)
	if result, handled := state.hostSortPointer(event); handled {
		return result
	}
	if result, handled := state.hostListBarPointer(event); handled {
		return result
	}
	if result, handled := state.hostSidePointer(event); handled {
		return result
	}
	if result, handled := state.hostListPointer(event); handled {
		return result
	}
	if state.fileTabVerticalRailAt(event.X, event.Y) {
		if w := state.activeSFTPWindow(); w != nil && w.drag.active {
			w.cancelDrag()
			return gfx.EventResult{Handled: true, Repaint: true}
		}
		// Blank rail surface (and any stray file-tab hit behind an expanded
		// auto-hide rail) stops here; interactive controls painted on the
		// vertical rail (tabs, close buttons, group headers, new-tab, menus)
		// return unhandled so Viva delivers clicks and right-clicks normally
		// without falling through to sftpTabPointer.
		if event.Target.IsZero() || event.Target == hitVerticalTabs || state.fileTabHit(event.Target) {
			return gfx.EventResult{Handled: true}
		}
		return gfx.EventResult{}
	}
	// An assistant drawer is painted over the page when the window is too narrow
	// to dock it. It therefore owns pointer input before a full-page file tab.
	if result, handled := state.aiPointer(event); handled {
		return result
	}
	if result, handled := state.stepperPointer(event, settingsFiles, hitSettingsEditorTabLimitValue, state.beginEditorTabLimitEdit); handled {
		return result
	}
	if result, handled := state.stepperPointer(event, settingsFiles, hitSettingsPreviewValue, state.beginFilePreviewEdit); handled {
		return result
	}
	if result, handled := state.stepperPointer(event, settingsTerminal, hitSettingsPasteLineDelayValue, state.beginPasteLineDelayEdit); handled {
		return result
	}
	if result, handled := state.stepperPointer(event, settingsTerminal, hitSettingsScrollbackValue, state.beginScrollbackEdit); handled {
		return result
	}
	if result, handled := state.stepperPointer(event, settingsTerminal, hitAutoLogSegmentValue, state.beginAutoLogFileSizeEdit); handled {
		return result
	}
	if result, handled := state.stepperPointer(event, settingsTerminal, hitAutoLogKeepValue, state.beginAutoLogKeepEdit); handled {
		return result
	}
	if result, handled := state.stepperPointer(event, settingsBackup, hitSyncKeepValue, state.beginSyncKeepEdit); handled {
		return result
	}
	if result, handled := state.stepperPointer(event, settingsGeneral, hitSettingsWorkspacePanesValue, state.beginWorkspacePanesEdit); handled {
		return result
	}
	if result, handled := state.stepperPointer(event, settingsConnection, hitSettingsSSHDefaultPort, state.beginSSHPortEdit); handled {
		return result
	}
	if result, handled := state.stepperPointer(event, settingsConnection, hitSettingsConnectionTimeout, state.beginConnectionTimeoutEdit); handled {
		return result
	}
	if result, handled := state.stepperPointer(event, settingsConnection, hitSettingsX11Display, state.beginX11DisplayEdit); handled {
		return result
	}
	if state.modal == modalNone {
		if result, handled := state.sftpTabPointer(event); handled {
			return result
		}
		if result, handled := state.documentTabPointer(event); handled {
			return result
		}
		if result, handled := state.remoteToolPanelPointer(event); handled {
			return result
		}
	}
	if result, handled := state.monitorPointer(event); handled {
		return result
	}
	// A press on a pane's own ground switches to that pane, and the keyboard goes
	// with it: the pane the window shows as active is the pane keys and IME text
	// reach. Nothing focusable was under the press, so the page says where the
	// keyboard belongs; a page with no such place leaves the keyboard nowhere,
	// since a keystroke still aimed at the pane it was in would switch back.
	if event.Kind == gfx.PointerDown {
		if session, ok := state.paneGround(event.Target); ok {
			changed := state.activeSessionID != session.ID
			state.ActivatePane(session.ID)
			result := gfx.EventResult{Handled: true, Repaint: true}
			if target := state.paneGroundFocus(session); target.IsZero() {
				result.Blur = true
			} else {
				result.Focus = state.paneIdentity(session, target)
			}
			if changed {
				state.save()
			}
			return result
		}
	}
	if session, local, ok := state.decodePaneHit(event.Target); ok {
		mount, _ := tree.MountOf(event.Target.Scope())
		// A pane becomes the active one when it is pressed, not when the pointer
		// merely passes over it.
		changed := false
		if event.Kind == gfx.PointerDown {
			changed = state.activeSessionID != session.ID
			state.ActivatePane(session.ID)
		}
		event.Target = local
		result := state.pointer(event)
		result.Focus = tree.MountID(mount, result.Focus)
		result.Repaint = result.Repaint || changed
		if changed && event.Kind == gfx.PointerDown {
			state.save()
		}
		return result
	}
	// The pane bodies are part of the workbench page, so their identities and
	// coordinates are already the window's; the page routes the event. A press
	// still makes the pane under it the active one.
	if session := state.terminalPageSession(event.Target); session != nil {
		changed := false
		if event.Kind == gfx.PointerDown {
			changed = state.activeSessionID != session.ID
			state.ActivatePane(session.ID)
		}
		result := state.pointer(event)
		result.Repaint = result.Repaint || changed
		if changed && event.Kind == gfx.PointerDown {
			state.save()
		}
		return result
	}
	if session := state.terminalSession(event.Target); session != nil {
		// A remote desktop's picture names the session itself; pressing it also
		// makes its pane the active one.
		changed := false
		if event.Kind == gfx.PointerDown && state.activeSection == sectionTerminal && state.modal == modalNone {
			changed = state.activeSessionID != session.ID
			state.ActivatePane(session.ID)
		}
		result := state.pointer(event)
		result.Repaint = result.Repaint || changed
		if changed {
			state.save()
		}
		return result
	}
	return state.pointer(event)
}

func (state *State) pointer(event gfx.PointerEvent) gfx.EventResult {
	if result, handled := state.dashboardSimpleColumnPointer(event); handled {
		return result
	}
	if state.modal == modalNone && state.activeSection == sectionSnippets && event.Kind == gfx.PointerDown {
		state.snippets.inline.abandonOther(event.Target)
	}
	if result, handled := state.snippetGroupPointer(event); handled {
		return result
	}
	if result, handled := state.snippetBlankPointer(event); handled {
		return result
	}
	if result, handled := state.updateDialogPointer(event); handled {
		return result
	}
	if result, handled := state.remoteProcessDetailsTextPointer(event); handled {
		return result
	}
	if result, handled := state.remoteContainerDetailsTextPointer(event); handled {
		return result
	}
	if result, handled := state.remoteContainerDetailsScrollPointer(event); handled {
		return result
	}
	if result, handled := state.remoteProcessDetailsScrollPointer(event); handled {
		return result
	}
	if state.chipMenu.open {
		if result := state.chipMenu.tree.Pointer(event); result.Handled {
			return result
		}
	}
	if state.hostGroupMenu {
		if menu := state.moveGroupTree(); menu != nil {
			if result := menu.Pointer(event); result.Handled {
				return result
			}
		}
	}
	if state.modal == modalNewHost && state.editor.groupPicker.control.Open {
		if event.Kind == gfx.PointerDown && event.Button == gfx.PointerButtonPrimary && !isHostGroupPickerTarget(event.Target) {
			state.editor.groupPicker.control.Open = false
			return gfx.EventResult{Handled: true, Repaint: true}
		}
		if result := state.editor.groupPicker.control.Pointer(event); result.Handled {
			return result
		}
	}
	if state.modal == modalNewHost && state.editor.tagPicker.control.Open {
		// A press outside the open tag picker closes only the picker. The
		// popup is painted inside the form's scroll area, so its dismiss
		// backdrop is clipped to that area and cannot own a press that lands
		// anywhere else; the press is swallowed here so the dialog stays.
		if event.Kind == gfx.PointerDown && event.Button == gfx.PointerButtonPrimary && !isHostTagsTarget(event.Target) {
			state.editor.tagPicker.control.Open = false
			return gfx.EventResult{Handled: true, Repaint: true}
		}
		if result := state.editor.tagPicker.control.Pointer(event); result.Handled {
			return result
		}
	}
	if result, handled := state.terminalFindPointer(event); handled {
		return result
	}
	if session := state.terminalPageSession(event.Target); session != nil && state.modal == modalNone && state.activeSection == sectionTerminal {
		if result, handled := state.terminalPagePointer(session, event); handled {
			return result
		}
	}
	if session := state.terminalSession(event.Target); session != nil && state.modal == modalNone && state.activeSection == sectionTerminal {
		if session.desk != nil {
			return state.desktopPointer(session, event)
		}
	}
	return state.sftpPanelPointer(event)
}

func (state *State) sftpPanelPointer(event gfx.PointerEvent) gfx.EventResult {
	state.terminalMenu.pointer = gfx.Point{X: event.X, Y: event.Y}
	if result, handled := state.sftpMarqueePointer(event); handled {
		return result
	}
	if result, handled := state.sftpMenuPointer(event); handled {
		return result
	}
	if result, handled := state.sftpColumnPointer(event); handled {
		return result
	}
	if result, handled := state.sftpHistoryPointer(event); handled {
		return result
	}
	if result, handled := state.sftpRowPointer(event); handled {
		return result
	}
	if result, handled := state.sftpPathPointer(event); handled {
		return result
	}
	return gfx.EventResult{}
}

// isHostTagsTarget reports whether a press belongs to the open tag picker.
func isHostTagsTarget(id gfx.ID) bool {
	switch {
	case id == hitDialogTags, id == hitHostTagsTrigger, id == hitHostTagsScroll:
		return true
	case id.Scope() == hitHostTagOptions, id.Scope() == hitHostTagRemove:
		return true
	}
	return false
}

// isDialogField reports whether a hit is one of the New Host dialog's text fields.
func isDialogField(id gfx.ID) bool {
	switch id {
	case hitDialogLabel, hitDialogAddress, hitDialogUser, hitDialogPassword, hitDialogPassphrase, hitDialogGroup, hitDialogPort, hitDialogETPort, hitDialogTags,
		hitDialogIdleInterval, hitDialogIdleCustomInput, hitDialogResolution, hitDialogNotes:
		return true
	}
	return false
}

// fieldForDialogHit maps a dialog hit id back to its form field.
func fieldForDialogHit(id gfx.ID) hostField {
	switch id {
	case hitDialogLabel:
		return fieldLabel
	case hitDialogAddress:
		return fieldAddress
	case hitDialogUser:
		return fieldUser
	case hitDialogPassword:
		return fieldPassword
	case hitDialogPassphrase:
		return fieldPassphrase
	case hitDialogGroup:
		return fieldGroup
	case hitDialogTags:
		return fieldTags
	case hitDialogIdleInterval:
		return fieldIdleInterval
	case hitDialogIdleCustomInput:
		return fieldIdleInputCustom
	case hitDialogResolution:
		return fieldResolution
	case hitDialogNotes:
		return fieldNotes
	case hitDialogETPort:
		return fieldETPort
	default:
		return fieldPort
	}
}

// Key provides roving keyboard focus for terminal tabs.
func (state *State) Key(event gfx.KeyEvent) (outcome gfx.EventResult) {
	state.observeCtrlCKey(event)
	// A key press belongs to the tab in front, not to a hover that has not
	// fired yet; typing or switching tabs must not be undone by its timer.
	state.tabHover = windowTabHover{}
	state.cancelSettingsDemoHover()
	if result := state.appLockShortcut(event, nil); result.Handled {
		return result
	}
	if state.modal == modalAppLock && !state.appAccessBlocked() {
		return state.appLockFormKey(event)
	}
	if state.appAccessBlocked() {
		result := state.appLockKey(event)
		result.Handled = true
		return result
	}
	if state.noteExit != nil {
		return state.noteExitKey(event)
	}
	defer state.afterEvent(&outcome)
	// A form is dismissed by Escape. Viva's escape target reaches the page's
	// pointer handler on native windows, but a browser build paints hits without
	// consuming them there, so handle it here for every surface.
	if state.modal == modalForm && event.Key == gfx.KeyEscape && !event.Release && !event.Repeat {
		state.clickForm(hitFormClose)
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	// The resource monitor's process details are layered over the terminal page
	// without a modal behind them: take the keys the dialog owns, and nothing
	// else, so the shell underneath does not read them.
	if state.remote.processDetails.fromMonitor {
		if result, handled := state.remoteProcessDetailsKey(event); handled {
			return result
		}
	}
	if state.modal == modalNone && state.terminalPage() {
		if event.Target.Scope() == hitComposeInput {
			return state.composerKey(event)
		}
		if view := state.workspaceRemoteLogs(state.deck.ActiveWorkspace()); view != nil && view.formMode == remoteLogFormNone {
			if event.Target == hitRemoteLogOutput {
				if event.Key == gfx.KeyEscape && !event.Repeat && !view.selection.Empty() {
					view.selection.Clear()
					return gfx.EventResult{Handled: true, Repaint: true}
				}
				if result := view.keyLogOutput(event); result.Handled {
					return result
				}
			}
			if view.logcat == nil {
				if result := view.pathSplit.Key(event); result.Handled {
					return result
				}
			}
		}
	}
	if event.Key == gfx.KeyEscape && !event.Release && state.cancelPanelDockDrag() {
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if result := state.toolbarDockKey(event); result.Handled {
		return result
	}
	if result, handled := state.desktopFullscreenKey(event); handled {
		return result
	}
	if result, handled := state.keyShortcut(event); handled {
		return result
	}
	if result := state.workspaceFocusTabsKey(event); result.Handled {
		return result
	}
	if result := state.workspacePaneTabsKey(event); result.Handled {
		return result
	}
	if result, handled := state.quickConnectHintKeyPress(event); handled {
		return result
	}
	if result, handled := state.hostsPanelKeyPress(event); handled {
		return result
	}
	if state.tabDrag.active && event.Key == gfx.KeyEscape {
		state.cancelTabDrag()
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if state.modal == modalNone {
		if result, handled := state.sftpTabKey(event); handled {
			return result
		}
		if result, handled := state.sftpBookmarkKey(event); handled {
			return result
		}
		if result, handled := state.documentTabKey(event); handled {
			return result
		}
		if result, handled := state.remoteToolPanelKey(event); handled {
			return result
		}
	}
	if result, handled := state.modalFilePropertiesKey(event); handled {
		return result
	}
	if result := state.verticalTabsResizeKey(event); result.Handled {
		return result
	}
	var mount gfx.Scope
	// Only a press aims the keyboard at a pane. A release carries the identity of
	// the press it ends, so after a tab switch it still names the terminal the
	// press began on; activating that one would pull the user back to the tab
	// they just left. The release still routes to that terminal: the program
	// that asked for releases must see the end of a press it already saw.
	if session, local, ok := state.decodePaneHit(event.Target); ok {
		if !event.Release {
			state.ActivatePane(session.ID)
		}
		mount, _ = tree.MountOf(event.Target.Scope())
		event.Target = local
	} else if session := state.terminalPageSession(event.Target); session != nil {
		// A terminal pane is part of the workbench page; its identity and focus
		// are already the window's. A key there makes that pane the active one.
		if !event.Release {
			state.ActivatePane(session.ID)
		}
	} else if event.Target.IsZero() && state.sftpHeaderMenuOwns(state.popups.owner) {
		// Opening an embedded menu can temporarily leave its focus trap empty.
		// Its first keyboard-selected row still belongs to the file panel, and the
		// row identities are already mounted where the menu was painted.
		mount = 0
	}
	if state.ai.login != nil && event.Target == hitAICLILoginTerminal {
		// The sign-in terminal is painted inside the page's dialog: its keys go
		// to the shell, not to the page's overlay hold; Escape ends the login.
		if event.Key == gfx.KeyEscape {
			state.aiStopCLILogin()
			return gfx.EventResult{Handled: true, Repaint: true}
		}
		return state.aiCLILoginKey(event)
	}
	result := state.key(event)
	result.Focus = tree.MountID(mount, result.Focus)
	return result
}

func (state *State) key(event gfx.KeyEvent) gfx.EventResult {
	if result, handled := state.workspaceInlineKey(event); handled {
		return result
	}
	if result, handled := state.tabInlineKey(event); handled {
		return result
	}
	if state.activeDocumentTabWindow() == nil {
		if result := state.notesKey(event); result.Handled {
			return result
		}
	}
	if result, handled := state.workspaceCardsKey(event); handled {
		return result
	}
	if result, handled := state.workspaceArrangementKey(event); handled {
		return result
	}
	if result, handled := state.tabMenuColorKey(event); handled {
		return result
	}
	if result, handled := state.pasteReviewKey(event); handled {
		return result
	}
	if result, handled := state.terminalInputKey(event); handled {
		return result
	}
	if result, handled := state.autofillPickKey(event); handled {
		return result
	}
	if result, handled := state.completionKey(event); handled {
		return result
	}
	if result := state.dashboardKey(event); result.Handled {
		return result
	}
	if result := state.agentHostsKey(event); result.Handled {
		return result
	}
	if result := state.tailscaleKey(event); result.Handled {
		return result
	}
	if result, handled := state.remoteProcessDetailsKey(event); handled {
		return result
	}
	if result, handled := state.remoteContainerDetailsKey(event); handled {
		return result
	}
	if (event.Key == gfx.KeyEnter || event.Key == gfx.KeySpace) && !event.Repeat && state.clickRemoteTableSort(event.Target) {
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if result := state.workspaceDraftKey(event); result.Handled {
		return result
	}
	if result, handled := state.workspaceSaveKey(event); handled {
		return result
	}
	if result, handled := state.workspaceLibraryKey(event); handled {
		return result
	}
	if result, handled := state.workspaceTemplateLauncherKey(event); handled {
		return result
	}
	if result := state.workspaceHeaderKey(event); result.Handled {
		return result
	}
	if result := state.remoteSearchKey(event); result.Handled {
		return result
	}
	if result, handled := state.dockDividerKey(event); handled {
		return result
	}
	if result, handled := state.monitorKey(event); handled {
		return result
	}
	if result, handled := state.hostGroupPickerKey(event); handled {
		return result
	}
	if result, handled := state.forwardListKey(event); handled {
		return result
	}
	if result, handled := state.proxyListKey(event); handled {
		return result
	}
	if result, handled := state.snippetGroupKey(event); handled {
		return result
	}
	if result, handled := state.settingsSheetKey(event); handled {
		return result
	}
	if result := state.settingsManageKey(event); result.Handled {
		return result
	}
	if result := state.moduleWindowsDialogKey(event); result.Handled {
		return result
	}
	if result := state.sftpColumnSettingsKey(event); result.Handled {
		return result
	}
	if result, handled := state.hostTagsKey(event); handled {
		return result
	}
	if result := state.hostFormKey(event); result.Handled {
		return result
	}
	if result := state.hostTypeKey(event); result.Handled {
		return result
	}
	if result, handled := state.transferCenterKey(event); handled {
		return result
	}
	if result, handled := state.hostMoveGroupKey(event); handled {
		return result
	}
	// A tooltip is the topmost transient thing when no popup menu is open:
	// Escape hides it before it can reach a dialog or the page.
	if event.Key == gfx.KeyEscape && state.openMenuScroll() == nil && !state.aiMenuShown() && state.tooltip.Dismiss() {
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if result, handled := state.workspaceTemplateDeleteKey(event); handled {
		return result
	}
	if result, handled := state.menuKey(event); handled {
		return result
	}
	if result, handled := state.historyPanelKey(event); handled {
		return result
	}
	if result, handled := state.devEditorKey(event); handled {
		return result
	}
	if result, handled := state.selectTypeaheadKey(event); handled {
		return result
	}
	if result, handled := state.restoredPageKey(event); handled {
		return result
	}
	if state.modal == modalNone && state.activeSection == sectionSnippets && state.snippets.inline.capturing && event.Key == gfx.KeyEscape && !event.Repeat {
		state.snippets.inline.capturing = false
		state.refreshInlineShortcutLabel()
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if result, handled := state.snippetTreeKeyEvent(event); handled {
		return result
	}
	if result, handled := state.aiKey(event); handled {
		return result
	}
	if result, handled := state.localProxyKey(event); handled {
		return result
	}
	if result, handled := state.commandPaletteKey(event); handled {
		return result
	}
	if result, handled := state.knownHostsKey(event); handled {
		return result
	}
	if result, handled := state.sessionLogsKey(event); handled {
		return result
	}
	if result, handled := state.updateKey(event); handled {
		return result
	}
	if state.modal == modalDesktopSecurity && event.Target == hitDesktopSecurityText && state.desktopSecurity.scroll.Valid() {
		return state.desktopSecurity.scroll.ScrollState().Key(event, 0)
	}
	if result, handled := state.launchKey(event); handled {
		return result
	}
	if result, handled := state.hostManagementKey(event); handled {
		return result
	}
	if result := state.hostKeyDeployKey(event); result.Handled {
		return result
	}
	if state.modal == modalNewHost && event.Key == gfx.KeyEnter && event.Modifiers == 0 && event.Target != hitDialogLoginCommand && event.Target != hitDialogSetEnv && event.Target != hitDialogNotes && state.EditorFor(event.Target) != nil {
		_, composing := state.EditorFor(event.Target).Composition()
		if !event.Repeat && !composing {
			state.submitHostDialog()
		}
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if result, handled := state.aiRenameKey(event); handled {
		return result
	}
	if result, handled := state.localStartupCommandKey(event); handled {
		return result
	}
	if result, handled := state.desktopResolutionKey(event); handled {
		return result
	}
	if result, handled := state.tabRenameKey(event); handled {
		return result
	}
	if result, handled := state.closeTabsKey(event); handled {
		return result
	}
	if result, handled := state.connectionTimingsKey(event); handled {
		return result
	}
	if result, handled := state.sessionLinkKey(event); handled {
		return result
	}
	if result, handled := state.copyCredentialConfirmKey(event); handled {
		return result
	}
	if result, handled := state.x11AccessKey(event); handled {
		return result
	}
	if result, handled := state.terminalFindKey(event); handled {
		return result
	}
	if result, handled := state.filePropertiesKey(event); handled {
		return result
	}
	if result, handled := state.sftpKey(event); handled {
		return result
	}
	if result, handled := state.fontPickerKey(event); handled {
		return result
	}
	if result, handled := state.settingsKey(event); handled {
		return result
	}
	if state.modal == modalNone && state.activeSection == sectionTerminal {
		if session, ok := state.sessionByIDPointer(state.activeSessionID); ok {
			if result, handled := state.terminalToolbarKey(session, event); handled {
				return result
			}
		}
	}
	if session := state.terminalSession(event.Target); session != nil && state.modal == modalNone {
		if session.desk != nil {
			return state.desktopKey(session, event)
		}
	}
	if session := state.terminalPageSession(event.Target); session != nil && state.modal == modalNone {
		if result, handled := state.terminalPageKey(session, event); handled {
			return result
		}
	}
	if result, handled := state.settingsSearchKey(event); handled {
		return result
	}
	if result, handled := state.hostsKey(event); handled {
		return result
	}
	if state.modal == modalNewForward && event.Key == gfx.KeyEnter && state.EditorFor(event.Target) != nil && !event.Repeat {
		state.submitForwardDialog()
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if state.modal == modalPassword && event.Key == gfx.KeyEnter && !event.Repeat &&
		(event.Target.Scope() == hitPasswordFields || (event.Target == hitPasswordCredentialValue && !state.passwordCredentialOpen)) {
		state.submitPassword()
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if state.modal == modalSudoSFTP && event.Key == gfx.KeyEnter && !event.Repeat && event.Target == hitSudoSFTPPassword {
		state.submitSudoSFTP()
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if state.modal == modalVaultUnlock && event.Key == gfx.KeyEnter && event.Target == hitVaultUnlockField && !event.Repeat {
		state.submitVaultUnlock()
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if state.modal == modalOutboundProxy && event.Key == gfx.KeyEnter && !event.Repeat &&
		(event.Target == hitOutboundProxyAddress || event.Target == hitOutboundProxyUser || event.Target == hitOutboundProxyPassword || event.Target == hitOutboundProxyBypass) {
		state.submitOutboundProxy()
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if state.modal == modalForm && event.Key == gfx.KeyEnter && !event.Repeat && state.formEditor(event.Target) != nil && state.multilineField(event.Target) == nil {
		state.submitForm()
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if state.modal == modalTriggerRule && event.Key == gfx.KeyEnter && !event.Repeat &&
		(event.Target == hitTriggerName || event.Target == hitTriggerPattern || event.Target == hitTriggerScope || event.Target == hitTriggerDelay) {
		state.submitTriggerRule()
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if state.modal == modalAutofillRule && event.Key == gfx.KeyEnter && !event.Repeat &&
		(event.Target == hitAutofillName || event.Target == hitAutofillPattern || event.Target == hitAutofillFixed || event.Target == hitAutofillScope) {
		state.submitAutofillRule()
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if state.modal == modalCredential && event.Key == gfx.KeyEnter && !event.Repeat &&
		(event.Target == hitCredentialName || event.Target == hitCredentialUser || event.Target == hitCredentialPassword) {
		state.submitCredential()
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if state.modal == modalProxyProfile && event.Key == gfx.KeyEnter && !event.Repeat &&
		(event.Target == hitProxyProfileName || event.Target == hitProxyProfileAddress || event.Target == hitProxyProfileUser ||
			event.Target == hitProxyProfilePassword || event.Target == hitProxyProfileTarget) {
		state.submitProxyProfile(false)
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if state.modal == modalHighlightRule && event.Key == gfx.KeyEnter && (event.Target == hitHighlightPattern || event.Target == hitHighlightName) && !event.Repeat {
		state.submitHighlightRule()
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if state.modal == modalQuickSave && event.Key == gfx.KeyEnter && event.Target == hitQuickName && !event.Repeat {
		state.clickQuickSaveDialog(hitQuickConfirm)
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if state.modal == modalSnippetGroupRename && event.Key == gfx.KeyEnter && event.Target == hitSnippetGroupRenameField && !event.Repeat {
		state.submitSnippetGroupRename()
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if state.modal == modalSnippetVariables && event.Key == gfx.KeyEnter && event.Target.Scope() == hitSnippetVarList && !event.Repeat {
		state.submitSnippetVariables()
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if state.modal == modalKeyPassphrase && event.Key == gfx.KeyEnter && event.Target == hitKeyPassphraseField && !event.Repeat {
		state.submitKeyPassphrase()
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if result, handled := state.sshUsernameKey(event); handled {
		return result
	}
	if result, handled := state.verticalTabGroupKey(event); handled {
		return result
	}
	tabScope := event.Target.Scope()
	pageTab := tabScope == docTabList || event.Target == hitSettingsTab
	if tabScope != hitTabList && !pageTab {
		return gfx.EventResult{}
	}
	options, orientation := state.tabOptions, components.TabsHorizontal
	switch {
	case tabScope == hitTabList && state.tabOrientation == tabsVertical:
		orientation = components.TabsVertical
	case pageTab && state.tabOrientation == tabsVertical:
		options = state.fileTabOptions
	default:
		options = state.windowTabOptionsOrdered()
	}
	next, handled := components.TabsKeyDown(
		event.Target,
		options,
		orientation,
		components.DirectionLTR,
		event.Key,
	)
	if !handled {
		return gfx.EventResult{}
	}
	// Base UI tabs move focus on arrows and wait for Enter or Space to activate
	// the focused tab; the runtime's activation delivers that click.
	return gfx.EventResult{Focus: next, FocusVisible: true, Handled: true, Repaint: true}
}

func (state *State) openHostSession(host Host) *Session {
	if host.Protocol.filesOnly() {
		state.openHostSFTPWindow(host)
		return nil
	}
	if host.isWeb() {
		state.openWebHost(host)
		return nil
	}
	// A serial device is one console, not one connection per tab: two sessions
	// on it each read part of what the device sends, so the tab in front can sit
	// blank while an older, hidden one takes the output. Opening the host again
	// returns to the tab already on the device; an explicit new tab or another
	// program is then refused by the port itself.
	if host.Protocol == protocolSerial && state.pendingPane == 0 {
		if existing := state.sessionOnSerialDevice(host.Address); existing != nil {
			if state.ActivatePane(existing.ID) {
				state.pendingFocus = state.activeTerminalFocusHit()
				state.status = state.messages.StatusReused + existing.Title
				state.save()
				return existing
			}
		}
	}
	address := state.sessionAddress(host)
	// "All hosts" on an empty pane leaves a target for the next connection.
	if !state.startupReuse || state.pendingPane != 0 {
		return state.createHostSession(host, address)
	}
	route, routeValid := state.reuseRouteFor(host)
	if host.isWSL() && host.Address == "" {
		if distro := localshell.DefaultWSLDistro(); distro != "" {
			address = host.wslTarget(distro)
		}
	}
	var existing *Session
	for index := range state.sessions {
		session := &state.sessions[index]
		// Match the catalog entry and the dialed address. An edit can leave
		// the old connection running, and different entries can share an address.
		// A link-originated transport is reused only within its own origin.
		if session.containerCommand != "" || session.HostID != host.ID || session.host.linkOrigin != host.linkOrigin {
			continue
		}
		if !session.restored && (session.dialedProtocol != host.Protocol || session.dialedTerminal != host.Terminal) {
			continue
		}
		// A failed session keeps the address it last dialed, but reconnecting it
		// below rewrites the address from the current host before dialing. Live
		// sessions still require an exact endpoint match so distinct hosts cannot
		// share a transport accidentally.
		// A tab that was asked for its login dialed the host under that login.
		dialed, dialedAddress := host, address
		if session.host.askedUser {
			dialed = state.withAskedUser(session.host, host)
			dialedAddress = state.sessionAddress(dialed)
		}
		if session.Address != dialedAddress && (host.ID == 0 || !state.canReconnect(session)) {
			continue
		}
		// Prefer an open connection (including one still dialing) over a retry,
		// and keep the active matching session when several were opened explicitly.
		if !state.canReconnect(session) {
			if !routeValid || !session.matchesDialedPolicy(host, dialed, route) {
				continue
			}
			if existing == nil || state.canReconnect(existing) || session.ID == state.activeSessionID {
				existing = session
			}
			if session.ID == state.activeSessionID {
				break
			}
			continue
		}
		if existing == nil {
			existing = session
		}
	}
	if existing == nil || !state.ActivatePane(existing.ID) {
		return state.createHostSession(host, address)
	}
	if state.canReconnect(existing) {
		state.startConnection(existing, host)
		state.status = state.messages.StatusOpened + existing.Title
	} else {
		state.status = state.messages.StatusReused + existing.Title
	}
	state.pendingFocus = state.activeTerminalFocusHit()
	state.save()
	return existing
}

// sessionOnSerialDevice is the session that already holds device, whether it is
// still dialing or connected. A line is one console: a second session on it
// would read part of what the device sends, so the first tab would go silent
// while an older, hidden one took the bytes. A session that ended or failed no
// longer holds the line and does not count.
func (state *State) sessionOnSerialDevice(device string) *Session {
	for index := range state.sessions {
		session := &state.sessions[index]
		if session.containerCommand != "" || session.host.Protocol != protocolSerial || session.Address != device {
			continue
		}
		if session.disconnected || session.term == nil || session.term.ended {
			continue
		}
		if session.phase == sshconn.PhaseFailed || session.phase == sshconn.PhaseClosed {
			continue
		}
		return session
	}
	return nil
}

// matchesDialedPolicy compares the route and connection options in effect
// when the session was opened with the ones a new connection would use.
func (session *Session) matchesDialedPolicy(host, dialed Host, route connectionRoute) bool {
	if !session.reuseRouteValid || session.reusePolicy != reusePolicyFor(dialed) || !session.reuseRoute.equal(route) {
		return false
	}
	// An active SSH session still has the authentication and probe
	// policy it dialed with, even after the saved host has been edited.
	algoMode, algoList := host.savedAlgo()
	if (host.isSSH() && host.ID != localHostID || host.isDesktop()) && (session.dialedAlgoMode != algoMode || session.dialedAlgoList != algoList ||
		(host.isSSH() && (session.interactiveOnly != host.InteractiveOnly || session.interactiveSFTP != host.InteractiveSFTP || session.deviceConsole != host.DeviceConsole)) ||
		!session.reuseOptions.Equal(host.SSHOptions) ||
		session.dialedHostAuth != host.Auth ||
		session.dialedHostIdentity != host.Identity ||
		session.dialedHostCredential != host.Credential ||
		session.dialedHostIdentitiesOnly != host.IdentitiesOnly) {
		return false
	}
	return true
}

// openWebHost opens a web-link host: through its jump route in the isolated
// SSH browser when one applies, and otherwise in the system browser.
func (state *State) openWebHost(host Host) {
	state.selectedHostID = host.ID
	if !state.openRoutedWebHost(host) {
		state.openExternal(host.Address)
	}
	if state.options.Invalidate != nil {
		state.options.Invalidate()
	}
}

// newHostSession always opens a separate session for explicit new-tab actions.
func (state *State) newHostSession(host Host) *Session {
	if host.isWeb() {
		state.openWebHost(host)
		return nil
	}
	address := state.sessionAddress(host)
	return state.createHostSession(host, address)
}

func (state *State) createHostSession(host Host, address string) *Session {
	return state.createHostSessionWithConnection(host, address, nil, "", nil, nil)
}

func (state *State) createHostSessionWithConnection(host Host, address string, conn Connection, command string, relay *notifyRelay, pending *boundSnippet) *Session {
	if host.Protocol.filesOnly() {
		state.openHostSFTPWindow(host)
		return nil
	}
	title := state.autoSessionTitle(host.Label)
	workspaceID := state.pendingWorkspace
	paneID := state.pendingPane
	state.pendingWorkspace, state.pendingPane = 0, 0
	directory := state.pendingDirectory
	state.pendingDirectory = ""
	localCommand := state.pendingLocalCommand
	state.pendingLocalCommand = ""
	sudo, sudoPassword := state.pendingContainerSudo, state.pendingContainerSudoPassword
	state.pendingContainerSudo, state.pendingContainerSudoPassword = false, ""
	container, containerTools := state.pendingContainer, state.pendingContainerTools
	containerArgv := state.pendingContainerArgv
	state.pendingContainer, state.pendingContainerTools, state.pendingContainerArgv = nil, nil, nil
	seesHostFiles := state.pendingCommandSeesHostFiles
	state.pendingCommandSeesHostFiles = false
	mux := state.pendingMux
	state.pendingMux = pendingMuxTab{}
	splitFrom := state.pendingSplitFrom
	state.pendingSplitFrom = 0
	duplicate := state.pendingDuplicate
	state.pendingDuplicate = tabDuplicate{}
	if pane, ok := state.deck.Pane(workspaceID, paneID); !ok || pane.SessionID != 0 {
		var err error
		workspaceID, paneID, err = state.deck.Create(title)
		if err != nil {
			return nil
		}
	}
	session := state.bindSessionToPane(workspaceID, paneID, host, address, title, conn, command, relay)
	if session == nil {
		return nil
	}
	session.commandSeesHostFiles = seesHostFiles && command != ""
	if command != "" && mux.name != "" {
		session.muxName, session.muxKind, session.muxSource, session.muxHost = mux.name, mux.kind, mux.source, mux.host
	}
	session.setStartDirectory(directory)
	session.splitFrom = splitFrom
	session.duplicatePending = duplicate.workspace != 0
	session.duplicateReturnWorkspace = duplicate.workspace
	session.duplicateReturnSession = duplicate.source
	session.mcpDuplicate = duplicate.request
	session.localLaunchCommand = localCommand
	session.pendingSnippet = pending
	if command != "" && sudo {
		session.containerSudo, session.containerSudoPassword = true, sudoPassword
	}
	if command != "" {
		session.containerTools = containerTools
		session.containerArgv = containerArgv
		if container != nil {
			session.containerName = container.name
			if !sudo {
				session.initialContainer = container
			}
		}
	}
	state.activeSessionID = session.ID
	state.setActiveSection(sectionTerminal)
	state.status = state.messages.StatusOpened + session.Title
	if conn == nil {
		state.startConnection(session, host)
	} else {
		// A container shell borrows an already connected transport: no dial
		// happens, so its row starts here as an active session.
		state.startSharedSessionLog(session, host)
		state.finishStartingConnection(session, false)
		state.apply(session, conn.Status())
		state.pump(session)
	}
	state.fitTerminals()
	state.fitSFTP(state.viewport)
	state.rebuildTabOptions()
	if !state.preparingInitialLocal {
		state.save()
	}
	return session
}

// bindWorkspaceSession creates a Session and binds it to an existing empty pane
// without dialing. Batch startup installs every structure first, then starts
// the independent connections.
func (state *State) bindWorkspaceSession(workspaceID layoutcore.WorkspaceID, paneID layoutcore.PaneID, host Host, address string) *Session {
	title := state.autoSessionTitle(host.Label)
	session := state.bindSessionToPane(workspaceID, paneID, host, address, title, nil, "", nil)
	if session == nil {
		return nil
	}
	state.activeSessionID = session.ID
	state.setActiveSection(sectionTerminal)
	state.status = state.messages.StatusOpened + session.Title
	return session
}

// startWorkspaceSession starts a Session that has already been bound to its
// pane. It contains no UI restructuring and no save of its own.
func (state *State) startWorkspaceSession(session *Session, host Host) {
	state.startConnection(session, host)
}

func (state *State) bindSessionToPane(workspaceID layoutcore.WorkspaceID, paneID layoutcore.PaneID, host Host, address, title string, conn Connection, command string, relay *notifyRelay) *Session {
	pane, ok := state.deck.Pane(workspaceID, paneID)
	if !ok || pane.SessionID != 0 {
		return nil
	}
	customTitle := false
	if state.deck.Named(workspaceID) && len(state.deck.Panes(workspaceID, nil)) == 1 {
		for _, workspace := range state.deck.Workspaces(nil) {
			if workspace.ID == workspaceID {
				title = workspace.Title
				customTitle = true
				break
			}
		}
	}
	state.sessions = append(state.sessions, Session{
		ID:               state.nextSessionID,
		HostID:           host.ID,
		Title:            title,
		Mention:          state.uniqueMentionName(title, state.nextSessionID),
		Address:          address,
		paneSlot:         state.claimPaneSlot(),
		conn:             conn,
		shared:           conn != nil,
		host:             host,
		relay:            relay,
		containerCommand: command,
		customTitle:      customTitle,
	})
	session := &state.sessions[len(state.sessions)-1]
	if err := state.deck.Bind(workspaceID, paneID, layoutcore.SessionID(session.ID)); err != nil {
		state.sessions = state.sessions[:len(state.sessions)-1]
		return nil
	}
	state.nextSessionID++
	state.syncWorkspaceAutoTitle(workspaceID)
	state.initializeSFTPPanel(workspaceID, false)
	return session
}

func (state *State) rebuildTabOptions() {
	state.workspaceTabs = state.deck.Workspaces(state.workspaceTabs[:0])
	if cap(state.tabOptions) < len(state.workspaceTabs) {
		state.tabOptions = make([]components.TabOption, len(state.workspaceTabs))
	} else {
		state.tabOptions = state.tabOptions[:len(state.workspaceTabs)]
	}
	for index, workspace := range state.workspaceTabs {
		state.tabOptions[index] = components.TabOption{ID: hitTabList.At(int(workspace.ID)), Label: workspace.Title}
	}
	state.pruneTabHostTitles()
}

func (state *State) selectedHost() (Host, bool) {
	return state.hostByID(state.selectedHostID)
}

func (state *State) sessionByID(id uint32) (Session, bool) {
	for _, session := range state.sessions {
		if session.ID == id {
			return session, true
		}
	}
	return Session{}, false
}

func (state *State) hostLabel(id uint32) string {
	host, _ := state.hostByID(id)
	return host.Label
}

func (state *State) sessionTitle(id uint32) string {
	session, _ := state.sessionByID(id)
	return session.Title
}

// hostsKey handles the keys the host list owns: Enter connects, and Escape
// empties the search box. It reports whether it took the key.
func (state *State) hostsKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if state.modal != modalNone || state.activeSection != sectionHosts || event.Repeat {
		return gfx.EventResult{}, false
	}
	handled := gfx.EventResult{Handled: true, Repaint: true}
	switch event.Key {
	case gfx.KeyEscape:
		if event.Target == hitSearch && state.search.RuneCount() > 0 {
			state.clearSearch()
			return handled, true
		}
	case gfx.KeyEnter:
		switch {
		case event.Target == hitSearch:
			state.submitHostsPageSearch()
			return handled, true
		case state.isHostRow(event.Target):
			host, _ := state.hostForRow(event.Target)
			state.selectedHostID = host.ID
			state.activateHostRow(host)
			return handled, true
		case event.Target.IsZero():
			if state.connectSelectedHost() {
				return handled, true
			}
		}
	}
	return gfx.EventResult{}, false
}

// connectSelectedHost connects the selected host unless a search or group filter
// hides it, and reports whether a session started.
func (state *State) connectSelectedHost() bool {
	host, ok := state.selectedHost()
	if !ok || !state.hostIsVisible(host.ID) || !state.inHostFilter(host) {
		return false
	}
	state.activateHostRow(host)
	return true
}

func (state *State) isHostRow(id gfx.ID) bool {
	_, ok := state.hostForRow(id)
	return ok
}
