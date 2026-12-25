package workbench

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
	"motty/internal/term"
	"motty/internal/update"
	layoutcore "motty/internal/workspace"
)

// What the file panel does beyond listing, moving and editing: links, bookmarks,
// extracting archives, following the terminal's folder, and the settings that
// shape transfers.

// The panel's ids live in the file panel's range, which clickSFTP serves.
var (
	hitSFTPNewLink            = tree.ID(sftpHits, "sftp-new-link")
	hitSFTPSaveLinkAs         = tree.ID(sftpHits, "sftp-save-link-as")
	hitSFTPBookmarkToggle     = tree.ID(sftpHits, "sftp-bookmark-toggle")
	hitSFTPBookmarkList       = tree.ID(sftpHits, "sftp-bookmark-list")
	hitSFTPCopyAddress        = tree.ID(sftpHits, "sftp-copy-address")
	hitSFTPBookmarkDismiss    = tree.ID(sftpHits, "sftp-bookmark-dismiss")
	hitSFTPExtract            = tree.ID(sftpHits, "sftp-extract")
	hitSFTPCompressionCancel  = tree.ID(sftpHits, "compression-cancel")
	hitSFTPExtractDirect      = tree.ID(sftpHits, "sftp-extract-direct")
	hitSFTPCompress           = tree.ID(sftpHits, "sftp-compress")
	hitSFTPLocateFromTerminal = tree.ID(sftpHits, "sftp-locate-from-terminal")
	hitSFTPLocateTerminal     = tree.ID(sftpHits, "sftp-locate-terminal")
	hitSFTPDialogField2       = tree.ID(sftpHits, "sftp-dialog-field2")
)

var (
	hitSettingsParallel1            = tree.ID(sftpHits, "settings-parallel1")
	hitSettingsParallel2            = tree.ID(sftpHits, "settings-parallel2")
	hitSettingsParallel4            = tree.ID(sftpHits, "settings-parallel4")
	hitSettingsKeepTimesToggle      = tree.ID(sftpHits, "settings-keep-times")
	hitSettingsCompressFolders      = tree.ID(sftpHits, "settings-compress-folders")
	hitSettingsFollowToggle         = tree.ID(sftpHits, "settings-follow")
	hitSettingsTerminalFollowToggle = tree.ID(sftpHits, "settings-terminal-follow")
	hitSettingsPathBreadcrumbs      = tree.ID(sftpHits, "settings-path-breadcrumbs")
	hitSettingsPathInput            = tree.ID(sftpHits, "settings-path-input")
	hitSettingsFollowSetup          = tree.ID(sftpHits, "settings-follow-setup")
	hitSettingsPanelAutoOpen        = tree.ID(sftpHits, "settings-panel-auto-open")
	hitSettingsClearCompleted       = tree.ID(sftpHits, "settings-clear-completed")
	hitSettingsTransferAutoOpen     = tree.ID(sftpHits, "settings-transfer-auto-open")
	hitSettingsPinnedSFTPTab        = tree.ID(sftpHits, "settings-pinned-sftp-tab")
	hitSettingsDirectoryTree        = tree.ID(sftpHits, "settings-directory-tree")
	hitSettingsPanelLeft            = tree.ID(sftpHits, "settings-panel-left")
	hitSettingsPanelRight           = tree.ID(sftpHits, "settings-panel-right")
	hitSettingsWindowLocalLeft      = tree.ID(sftpHits, "settings-window-local-left")
	hitSettingsWindowRemoteLeft     = tree.ID(sftpHits, "settings-window-remote-left")
	hitSettingsOpenWindow           = tree.ID(sftpHits, "settings-open-window")
	hitSettingsOpenTab              = tree.ID(sftpHits, "settings-open-tab")
	hitSettingsCustomEditorChoose   = tree.ID(sftpHits, "settings-custom-editor-choose")
	hitSettingsCustomEditorClear    = tree.ID(sftpHits, "settings-custom-editor-clear")
	hitSettingsConfigureColumns     = tree.ID(sftpHits, "settings-configure-columns")
	hitSettingsDownloadDirectory    = tree.ID(sftpHits, "settings-download-directory")
	hitSettingsDownloadByHostDate   = tree.ID(sftpHits, "settings-download-by-host-date")
	hitSettingsDownloadAsk          = tree.ID(sftpHits, "settings-download-ask")
	hitSettingsReceiveQuiet         = tree.ID(sftpHits, "settings-receive-quiet")
	hitSettingsSZOverwrite          = tree.ID(sftpHits, "settings-sz-overwrite")
	hitSettingsDropRZ               = tree.ID(sftpHits, "settings-drop-rz")
	hitSettingsEditorTabLimitMinus  = tree.ID(sftpHits, "settings-editor-tab-limit-minus")
	hitSettingsEditorTabLimitValue  = tree.ID(sftpHits, "settings-editor-tab-limit-value")
	hitSettingsEditorTabLimitPlus   = tree.ID(sftpHits, "settings-editor-tab-limit-plus")
	hitSettingsPreviewMinus         = tree.ID(sftpHits, "settings-preview-minus")
	hitSettingsPreviewValue         = tree.ID(sftpHits, "settings-preview-value")
	hitSettingsPreviewPlus          = tree.ID(sftpHits, "settings-preview-plus")
)

var (
	hitSFTPBookmarkItemList   = tree.Sub(sftpHits, tree.Name("sftp-bookmark-item")) // + index of a bookmark of the host
	hitSFTPBookmarkRemoveList = tree.Sub(sftpHits, tree.Name("sftp-bookmark-remove"))
)

const (
	// The file limit steppers: a field wide enough for seven digits between its two
	// buttons, in a control as wide as the other choice rows.
	fileLimitValueWidth   = float32(84)
	fileLimitStepperWidth = float32(180)

	maxBookmarksPerHost = 40
	maxBookmarks        = 500
	maxExtractOutput    = 4096
	extractTimeout      = 10 * time.Minute
	sftpDownloadAsk     = "ask"
)

// sftpBookmark is a favorite folder kept for a host, which the host's catalog id
// names: path is the server's folder, and local, when set, is this computer's
// folder beside it, so that opening the favorite moves both panes and sync
// restores synchronized browsing between them. A shared favorite has no host
// and is offered to every connection; name is the label it is listed under.
type sftpBookmark struct {
	host, path   string
	name, local  string
	shared, sync bool
}

// clickSFTPExtra handles the presses this file adds to the panel.
func (state *State) clickSFTPExtra(session *Session, view *sftpView, id gfx.ID) bool {
	switch {
	case id == hitSFTPFollowToggle:
		state.toggleSFTPFollow(session)
	case id == hitSFTPLocateFromTerminal:
		state.locateSFTPFromTerminal(view)
	case id == hitSFTPLocateTerminal:
		state.locateSFTPTerminal(view)
	case id == hitSFTPPaneToggle:
		state.toggleSFTPPane(view)
	case id == hitSFTPNewLink && !view.busy:
		state.openSFTPLinkDialog(view)
	case id == hitSFTPSaveLinkAs && !view.busy:
		state.openSFTPSaveLinkAs(view)
	case id == hitSFTPBookmarkToggle, id == hitSFTPLocalStar:
		// The star keeps the folder a side shows: the editor opens on the
		// favorite that keeps it already, or on a new one for it.
		sftpPlaceBrowser{owner: state, session: session, view: view}.editFolderFavorite(id == hitSFTPLocalStar)
	case id == hitSFTPCopyAddress:
		state.copySFTPCurrentPath(view)
	case id == hitSFTPBookmarkList:
		sftpPlaceBrowser{owner: state, session: session, view: view}.openDirectoryPlaces(false)
	case id == hitSFTPLocalPlaces:
		sftpPlaceBrowser{owner: state, session: session, view: view}.openDirectoryPlaces(true)
	case id == hitSFTPBookmarkDismiss:
		view.bookmarksOpen = false
	case id == hitSFTPExtract && !view.busy && !view.extracting:
		state.openSFTPExtractDialog(view)
	case id == hitSFTPCompress && !view.busy && !view.extracting:
		state.openSFTPCompressDialog(view)
	default:
		return false
	}
	return true
}

// ---- symbolic links ----

func (state *State) openSFTPLinkDialog(view *sftpView) {
	state.openSFTPLinkDialogNow(view)
}

func (state *State) openSFTPLinkDialogNow(view *sftpView) {
	view.dialogEditor, view.dialogEditor2 = text.Editor{}, text.Editor{}
	view.dialogEntry = sftpclient.Entry{}
	view.linkSourcePath = ""
	view.dialogError = ""
	if entry, ok := state.selectedSFTPEntry(view); ok {
		view.dialogEditor2.Insert(view.displayFilename(entry.Name)) // a link to what is selected is the usual wish
	}
	view.dialog = sftpDialogSymlink
}

func (state *State) openSFTPSaveLinkAs(view *sftpView) {
	state.openSFTPSaveLinkAsNow(view)
}

func (state *State) openSFTPSaveLinkAsNow(view *sftpView) {
	entry, ok := state.selectedSFTPEntry(view)
	if !ok || view.local || view.approximate || !entry.IsLink() || view.worker == nil {
		return
	}
	// A directory listing need not have resolved this link yet.
	if !view.worker.ReadLink(path.Join(view.path, entry.Name)) {
		view.errorText = state.messages.SFTPUnavailable
		return
	}
	view.busy, view.operation = true, sftpclient.OperationReadLink
}

func (state *State) showSFTPSaveLinkAs(view *sftpView, result sftpclient.Result) {
	entry, ok := state.selectedSFTPEntry(view)
	if !ok || view.local || view.dialog != sftpDialogNone || !entry.IsLink() || path.Join(view.path, entry.Name) != result.Path {
		return
	}
	entry.LinkTarget = result.Destination
	view.dialogEntry = entry
	view.linkSourcePath = result.Path
	view.dialogEditor = *text.NewEditor(view.displayFilename(entry.Name))
	view.dialogEditor2 = *text.NewEditor(view.displayFilename(entry.LinkTarget))
	view.dialogError = ""
	view.dialog = sftpDialogSymlink
}

func (state *State) submitSFTPLink(view *sftpView) bool {
	m := state.messages.Tools
	name := strings.TrimSpace(view.dialogEditor.String())
	target := strings.TrimSpace(view.dialogEditor2.String())
	savingAs := view.linkSourcePath != ""
	if savingAs {
		name, target = view.dialogEditor.String(), view.dialogEditor2.String()
		if !validRemoteBaseName(name) {
			view.dialogError = m.LinkErrorName
			return false
		}
	}
	switch {
	case name == "":
		view.dialogError = m.LinkErrorName
		return false
	case target == "":
		view.dialogError = m.LinkErrorTarget
		return false
	case strings.ContainsRune(name, 0) || strings.ContainsRune(target, 0):
		view.dialogError = m.LinkErrorTarget
		return false
	}
	remoteName, err := view.remoteFilenameFromInput(name, view.dialogEntry.Name)
	if err != nil {
		view.dialogError = state.sftpNameEncodingError(view, name)
		return false
	}
	if savingAs && remoteName == view.dialogEntry.Name {
		view.dialogError = m.LinkErrorSameName
		return false
	}
	remoteTarget, err := view.remoteFilenameFromInput(target, view.dialogEntry.LinkTarget)
	if err != nil {
		view.dialogError = state.sftpNameEncodingError(view, target)
		return false
	}
	linkPath := sftpRemotePath(view.path, remoteName)
	var queued bool
	op := sftpclient.OperationSymlink
	if savingAs {
		op = sftpclient.OperationSaveLinkAs
		linkPath = path.Join(path.Dir(view.linkSourcePath), remoteName)
		queued = view.worker.SaveLinkAs(linkPath, remoteTarget)
	} else {
		queued = view.worker.Symlink(linkPath, remoteTarget)
	}
	if !queued {
		view.dialogError = state.messages.SFTPUnavailable
		return false
	}
	state.closeSFTPDialog(view)
	view.busy = true
	view.operation = op
	view.status = sftpStatus{text: fmt.Sprintf(m.LinkCreatingFmt, name, target)}
	view.errorText = ""
	return true
}

// ---- extracting archives ----

// archiveKind is how an archive's name says it is packed.
type archiveKind uint8

const (
	archiveNone archiveKind = iota
	archiveZip
	archiveTar
)

// archiveKindOf recognizes ZIP and tar in its common compressions. The command
// checks that the server has the required unpacker before creating a directory.
func archiveKindOf(name string) archiveKind {
	lower := strings.ToLower(name)
	switch {
	case strings.HasSuffix(lower, ".zip"):
		return archiveZip
	case strings.HasSuffix(lower, ".tar"), strings.HasSuffix(lower, ".tar.gz"), strings.HasSuffix(lower, ".tgz"),
		strings.HasSuffix(lower, ".tar.bz2"), strings.HasSuffix(lower, ".tbz2"), strings.HasSuffix(lower, ".tar.xz"), strings.HasSuffix(lower, ".txz"):
		return archiveTar
	}
	return archiveNone
}

// archiveFolderName is the folder an archive unpacks into: its name without the
// archive extension.
func archiveFolderName(name string) string {
	lower := strings.ToLower(name)
	for _, suffix := range []string{".tar.gz", ".tar.bz2", ".tar.xz", ".tgz", ".tbz2", ".txz", ".tar", ".zip"} {
		if strings.HasSuffix(lower, suffix) {
			return name[:len(name)-len(suffix)]
		}
	}
	return name
}

// shellQuote makes one word of s for a POSIX shell.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// extractSetup returns the server tool/locale checks and unpack command for kind.
func extractSetup(kind archiveKind, archive string) (checks, unpack string, ok bool) {
	var tool string
	switch kind {
	case archiveZip:
		tool = "unzip"
		unpack = "unzip -q -n -- " + shellQuote(archive)
	case archiveTar:
		tool = "tar"
		unpack = "tar -xf " + shellQuote(archive)
	default:
		return "", "", false
	}
	checks = archiveToolCheck(tool)
	if kind == archiveZip {
		checks += archiveUTF8Locale()
	}
	return checks, unpack, true
}

// extractCommand is the command that unpacks archive into a new folder next to
// it. Check the unpacker before creating anything, and refuse an existing
// destination, including a dangling symbolic link. ZIP never prompts for input.
func extractCommand(kind archiveKind, archive, folder string) string {
	checks, unpack, ok := extractSetup(kind, archive)
	if !ok {
		return ""
	}
	return "( " + checks + archiveDestinationCheck(folder) +
		"mkdir -- " + shellQuote(folder) + " && cd -- " + shellQuote(folder) + " || exit; " +
		unpack + "; result=$?; if [ \"$result\" -ne 0 ]; then rmdir -- " + shellQuote(folder) +
		" 2>/dev/null || :; fi; exit \"$result\" ) 2>&1"
}

// extractCurrentCommand unpacks archive directly inside directory without
// creating a wrapper folder. Check the unpacker before entering directory.
func extractCurrentCommand(kind archiveKind, archive, directory string) string {
	checks, unpack, ok := extractSetup(kind, archive)
	if !ok {
		return ""
	}
	return "( " + checks + "cd -- " + shellQuote(directory) + " || exit; " + unpack + " ) 2>&1"
}

func (state *State) selectedArchive(session *Session, view *sftpView) (sftpclient.Entry, bool) {
	entry, ok := state.selectedSFTPEntry(view)
	// The unpack runs as a host command, so a container's archive is left alone:
	// its paths would name host files.
	if !ok || view.container || entry.IsDir() || session.host.System == sshconn.SystemWindows {
		return sftpclient.Entry{}, false
	}
	return entry, archiveKindOf(entry.Name) != archiveNone
}

func (state *State) openSFTPExtractDialog(view *sftpView) {
	// The unpack runs on the host, so a container view has nothing to offer.
	if view == nil || view.container {
		return
	}
	state.openSFTPExtractDialogNow(view)
}

func (state *State) openSFTPExtractDialogNow(view *sftpView) {
	session, ok := state.sftpSession(view)
	if !ok || view.extracting {
		return
	}
	entry, ok := state.selectedArchive(session, view)
	if !ok {
		return
	}
	view.dialogEditor, view.dialogEditor2 = text.Editor{}, text.Editor{}
	view.dialogEntry = entry
	view.archiveDirectory = view.path
	view.extractIntoCurrent = false
	view.dialogError = ""
	view.dialogEditor.Insert(archiveFolderName(view.displayFilename(entry.Name)))
	view.dialog = sftpDialogExtract
}

func (state *State) submitSFTPExtract(view *sftpView) bool {
	session, ok := state.sftpSession(view)
	m := state.messages.Tools
	if !ok || session.conn == nil {
		return false
	}
	entry := view.dialogEntry
	kind := archiveKindOf(entry.Name)
	directory := view.archiveDirectory
	if directory == "" {
		directory = view.path
	}
	if view.extractIntoCurrent {
		command := extractCurrentCommand(kind, path.Join(directory, entry.Name), directory)
		if command == "" {
			return false
		}
		state.startSFTPArchive(session, view, directory, []string{entry.Name}, directory, command, false)
		return true
	}
	folder := strings.TrimSpace(view.dialogEditor.String())
	if folder == "" || strings.ContainsAny(folder, "/\x00") || folder == "." || folder == ".." {
		view.dialogError = m.ExtractErrorFolder
		return false
	}
	remoteFolder, err := view.remoteFilename(folder)
	if err != nil {
		view.dialogError = state.sftpNameEncodingError(view, folder)
		return false
	}
	command := extractCommand(kind, path.Join(directory, entry.Name), path.Join(directory, remoteFolder))
	if command == "" {
		return false
	}
	state.startSFTPArchive(session, view, directory, []string{entry.Name}, remoteFolder, command, false)
	return true
}

// firstLines is the first n lines of s, joined on one line.
func firstLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[:n]
	}
	return strings.Join(lines, " · ")
}

// ---- following the terminal's folder ----

func (state *State) toggleSFTPFollow(session *Session) bool {
	state.sftpFollowOff = !state.sftpFollowOff
	if !state.saveResult() {
		state.sftpFollowOff = !state.sftpFollowOff
		return false
	}
	if state.sftpFollowOff {
		return true
	}
	if session == nil {
		session, _ = state.sessionByIDPointer(state.chrome.sftpPanel.sessionID)
	}
	if session == nil {
		session, _ = state.sessionByIDPointer(state.activeSessionID)
	}
	if session != nil && session.term != nil {
		if cwd, ok := session.term.screen.WorkingDirectory(); ok {
			state.terminalDirectory(session.ID, cwd)
			state.followTerminalDirectory(session)
		} else if session.term.reportedDirectory != (term.Cwd{}) {
			state.terminalDirectory(session.ID, session.term.reportedDirectory)
			state.followTerminalDirectory(session)
		}
	}
	return true
}

// followSetupCommand is what a shell is given to report its folder at every
// prompt. It is for bash and zsh, which between them are most shells.
const followSetupCommand = `if [ -n "$ZSH_VERSION" ]; then precmd() { printf '\e]7;file://%s%s\a' "$HOST" "$PWD"; }; else PROMPT_COMMAND='printf "\e]7;file://%s%s\a" "$HOSTNAME" "$PWD"'; fi`

// ---- the settings ----

// The values behind the Files page's choices; the ...Options functions above
// name them for the widths.
var (
	settingsParallelChoices         = [...]int{1, 2, 4}
	settingsPathChoices             = [...]bool{false, true} // breadcrumbs, then the input
	settingsLocalDoubleClickChoices = [...]string{"", localDoubleClickSystem, localDoubleClickUpload}
)

func (state *State) settingsParallelLabel(count int) string { return strconv.Itoa(count) }

// beginFilePreviewEdit opens the stepper's field for typing, seeded with the
// stored number and selected whole, so the first digit replaces it.
func (state *State) beginFilePreviewEdit() {
	state.filePreviewEdit.begin(state.filePreviewMB, 7)
}

// commitFilePreviewEdit stores what was typed in the field, if it is a number,
// and closes the edit. An empty or malformed value leaves the setting alone.
func (state *State) commitFilePreviewEdit() {
	if mb, ok := state.filePreviewEdit.commit(); ok {
		state.setFilePreviewMB(mb)
	}
}

// setFilePreviewMB stores the chosen size and saves the state file.
func (state *State) setFilePreviewMB(value int) {
	value = normalizeFilePreviewMB(value)
	if value == state.filePreviewMB {
		return
	}
	state.filePreviewMB = value
	state.save()
}

// stepFilePreview moves the size by delta, committing a field edit first.
func (state *State) stepFilePreview(delta int) {
	state.commitFilePreviewEdit()
	state.setFilePreviewMB(state.filePreviewMB + delta)
}

func (state *State) beginEditorTabLimitEdit() {
	state.editorTabLimitEdit.begin(state.editorTabLimit, 7)
}

func (state *State) commitEditorTabLimitEdit() {
	state.stepEditorTabLimit(0)
}

func (state *State) stepEditorTabLimit(delta int) {
	value := state.editorTabLimit
	if typed, ok := state.editorTabLimitEdit.commit(); ok {
		value = max(1, typed)
	}
	value = min(max(1, value+delta), maxEditorTabLimit)
	if value != state.editorTabLimit {
		state.editorTabLimit = value
		state.save()
	}
}

func (page *settingsPage) fileLimitRow(label, description string, minus, value, plus gfx.ID, edit *numberStepperEdit, current, minimum int, atMax bool) {
	page.lineWith(label, description, fileLimitStepperWidth, func() {
		ui.Row().Gap(6).Shrink(0).Items(ui.Center).Children(func() {
			page.button(minus, "−", aiButtonOutline, current <= minimum)
			edit.declare(value, label, fileLimitValueWidth, current, 7)
			page.button(plus, "+", aiButtonOutline, atMax)
		})
	})
}

func (state *State) settingsPathLabel(input bool) string {
	if input {
		return state.messages.Tools.FilesPathInput
	}
	return state.messages.Tools.FilesPathBreadcrumbs
}

func (state *State) localDoubleClickLabel(action string) string {
	switch action {
	case localDoubleClickSystem:
		return state.messages.Tools.FilesOpenLocally
	case localDoubleClickUpload:
		return state.messages.Tools.FilesDoubleClickUpload
	default:
		return state.messages.Tools.FilesOpenInMotty
	}
}

func (state *State) paintFilesSettings(page *settingsPage) {
	m := state.messages.Tools
	downloadDescription, downloadActions := state.sftpFilesDownloadSetting()
	sec := state.messages
	page.groups(func() {
		page.group(sec.SettingsSecSFTPPanel, func() {
			page.editing("sftp_panel_auto_open")
			page.toggleRow(m.FilesPanelAutoOpen, "", state.sftpPanelAutoOpen, hitSettingsPanelAutoOpen)
			page.editing("sftp_follow")
			page.demoToggleRow(settingsDemoFollow, m.FilesFollow, m.FilesFollowDescription, !state.sftpFollowOff, hitSettingsFollowToggle)
			if state.sftpTerminalFollow {
				page.demoHint = m.FilesTerminalFollowHint
			}
			page.editing("sftp_terminal_follow")
			page.demoToggleRow(settingsDemoTerminalFollow, m.FilesTerminalFollow, m.FilesTerminalFollowDescription, state.sftpTerminalFollow, hitSettingsTerminalFollowToggle)
			page.actionRow(m.FilesFollowSetup, "", false,
				components.ButtonAction{ID: hitSettingsFollowSetup, Label: m.FilesFollowSetupCopy, Variant: components.ButtonDefault})
		})
		page.group(sec.SettingsSecDualPane, func() {
			page.editing("sftp_directory_tree")
			page.toggleRow(m.FilesDirectoryTree, "", state.sftpDirectoryTree, hitSettingsDirectoryTree)
			page.editing("sftp_pinned_tab")
			page.toggleRow(m.FilesPinnedTab, "", state.sftpPinnedTab, hitSettingsPinnedSFTPTab)
		})
		page.group(sec.SettingsSecFileList, func() {
			page.editing("sftp_path_input")
			settingsPictureRow(page, hitSettingsPicturePath, m.FilesPathStyle, "", &state.sftpPathInput, settingsPathChoices[:], state.settingsPathLabel,
				settingsPictureCard, state.picturePath, func() { state.save() })
			page.editing("sftp_columns")
			page.valueActionRow(m.FilesColumns, "", state.sftpFilesColumnsSummary(), false,
				components.ButtonAction{ID: hitSettingsConfigureColumns, Label: m.FilesColumnsCustomize, Variant: components.ButtonDefault})
			labels := [...]string{m.FilesSortName, m.FilesSortCreatedDesc, m.FilesSortCreatedAsc, m.FilesSortModifiedDesc, m.FilesSortModifiedAsc, m.FilesSortSizeAsc, m.FilesSortSizeDesc}
			page.editing("sftp_default_sort")
			settingsSelectRow(page, m.FilesDefaultSort, "", &state.sftpDefaultSort, []int{0, 1, 2, 3, 4, 5, 6}, func(i int) string { return labels[i] }, nil, state.save)
			page.editing("sftp_rename_on_click")
			page.toggleRow(sec.SettingsFileRenameOnClick, "", state.sftpRenameOnClick, hitSettingsSFTPRenameOnClick)
			page.editing("sftp_local_double_click")
			settingsChoiceRow(page, m.FilesLocalDoubleClick, "", &state.sftpLocalDoubleClick, settingsLocalDoubleClickChoices[:], state.localDoubleClickLabel, state.save, nil)
			page.editing("file_preview_mb")
			page.fileLimitRow(m.FilesPreviewLimit, m.FilesPreviewLimitDescription, hitSettingsPreviewMinus, hitSettingsPreviewValue, hitSettingsPreviewPlus,
				&state.filePreviewEdit, state.filePreviewMB, minFilePreviewMB, false)
		})
		page.group(sec.SettingsSecEditor, func() {
			page.fileLimitRow(m.FilesEditorTabLimit, m.FilesEditorTabLimitDescription, hitSettingsEditorTabLimitMinus, hitSettingsEditorTabLimitValue, hitSettingsEditorTabLimitPlus,
				&state.editorTabLimitEdit, state.editorTabLimit, 1, state.editorTabLimit >= maxEditorTabLimit)
			if !browserPlatform() {
				state.paintEditorSetting(page)
				if state.customEditorSettingVisible() {
					path := state.customEditorPath
					description := m.FilesCustomEditorNotSet
					if !customEditorChoice() {
						description = m.FilesCustomEditorUnavailable
					}
					if path != "" {
						description = path
					}
					var actions []components.ButtonAction
					if customEditorChoice() {
						actions = append(actions, components.ButtonAction{
							ID: hitSettingsCustomEditorChoose, Label: m.FilesCustomEditorChoose, Variant: components.ButtonDefault,
						})
					}
					if path != "" {
						actions = append(actions, components.ButtonAction{
							ID: hitSettingsCustomEditorClear, Label: m.FilesCustomEditorClear, Variant: components.ButtonGhost,
						})
					}
					page.editing("custom_editor_path")
					page.actionRow(m.FilesCustomEditor, description, false, actions...)
				}
			}
		})
		page.group(sec.SettingsSecRemoteDesktop, func() {
			page.editing("rdp_confirm_files")
			page.toggleRow(sec.SettingsRDPConfirmFiles, sec.SettingsRDPConfirmFilesDescription, state.rdpConfirmFiles, hitSettingsRDPConfirmFiles)
		})
		page.group(sec.SettingsSecTransfer, func() {
			page.editing("sftp_transfer_auto_open_off")
			page.toggleRow(m.FilesTransferAutoOpen, "", !state.sftpTransferAutoOpenOff, hitSettingsTransferAutoOpen)
			page.editing("sftp_clear_uploads")
			page.toggleRow(m.FilesClearCompleted, "", state.sftpClearCompleted, hitSettingsClearCompleted)
			page.editing("sftp_parallel")
			settingsChoiceRow(page, m.FilesParallel, "", &state.sftpParallel, settingsParallelChoices[:], state.settingsParallelLabel,
				func() { state.applySFTPSettings(); state.save() }, nil)
			page.editing("sftp_keep_times")
			page.toggleRow(m.FilesKeepTimes, "", !state.sftpKeepTimesOff, hitSettingsKeepTimesToggle)
			page.editing("sftp_compress_folders")
			page.toggleRow(m.FilesCompressFolders, m.FilesCompressFoldersDescription, state.sftpCompressFolders, hitSettingsCompressFolders)
			page.editing("sftp_drop_rz_off")
			page.toggleRow(m.FilesDropRZ, m.FilesDropRZDescription, !state.sftpDropRZOff, hitSettingsDropRZ)
		})
		page.group(sec.SettingsSecDownload, func() {
			page.editing("sftp_download_directory")
			page.actionRow(m.FilesDownloadDirectory, downloadDescription, false, downloadActions...)
			if state.sftpDownloadDirectory != "" {
				page.editing("terminal_receive_quiet")
				page.toggleRow(m.FilesReceiveQuiet, m.FilesReceiveQuietDescription, state.terminalReceiveQuiet, hitSettingsReceiveQuiet)
			}
			page.editing("sz_overwrite")
			page.toggleRow(m.FilesSZOverwrite, "", state.szOverwrite, hitSettingsSZOverwrite)
			page.editing("sftp_download_by_host_date")
			page.toggleRow(m.FilesDownloadByHostDate, "", state.sftpDownloadByHostDate, hitSettingsDownloadByHostDate)
		})
	})
}

func (state *State) customEditorSettingVisible() bool {
	return customEditorChoice() || state.defaultEditor == editorCustom || state.customEditorPath != ""
}

// clickFilesSettings handles the presses of the Files settings.
func (state *State) clickFilesSettings(id gfx.ID) bool {
	switch id {
	case hitSettingsEditorTabLimitMinus:
		state.stepEditorTabLimit(-1)
	case hitSettingsEditorTabLimitPlus:
		state.stepEditorTabLimit(1)
	case hitSettingsEditorTabLimitValue:
		state.beginEditorTabLimitEdit()
	case hitSettingsPreviewMinus:
		state.stepFilePreview(-1)
	case hitSettingsPreviewPlus:
		state.stepFilePreview(1)
	case hitSettingsPreviewValue:
		state.beginFilePreviewEdit()
	case hitSettingsPanelAutoOpen:
		state.sftpPanelAutoOpen = !state.sftpPanelAutoOpen
		state.save()
	case hitSettingsTransferAutoOpen:
		state.sftpTransferAutoOpenOff = !state.sftpTransferAutoOpenOff
		state.save()
	case hitSettingsClearCompleted:
		state.sftpClearCompleted = !state.sftpClearCompleted
		state.save()
	case hitSettingsPinnedSFTPTab:
		state.sftpPinnedTab = !state.sftpPinnedTab
		state.sftpPinnedTabDismissed = false
		if !state.sftpPinnedTab {
			// Turning the setting off hides the tab now, even while sub-tabs are
			// open; a later entry from a session, host or palette reveals it again.
			state.sftpPinnedTabRevealed = false
		}
		state.chrome.geometry.valid = false
		state.leaveHiddenPinnedSFTPTab()
		state.save()
	case hitSettingsDirectoryTree:
		state.sftpDirectoryTree = !state.sftpDirectoryTree
		state.save()
		if w := state.sftpWorkspace; w != nil && !w.closed {
			w.setDirectoryTreeDefault(state.sftpDirectoryTree)
		}
	case hitSettingsConfigureColumns:
		state.openSFTPColumnSettings()
	case hitSettingsDownloadDirectory:
		directory, err := state.options.OpenDirectory(app.OpenDirectoryOptions{Title: state.messages.Tools.FilesDownloadChoose})
		if errors.Is(err, app.ErrCanceled) {
			return true
		}
		if err != nil {
			state.status = state.messages.Tools.FilesDownloadChooseFailed
			return true
		}
		directory = filepath.Clean(directory)
		if !validSFTPDownloadDirectory(directory) {
			state.status = fmt.Sprintf(state.messages.Tools.FilesDownloadDirectoryInvalidFmt, directory)
			return true
		}
		state.sftpDownloadDirectory = directory
		state.status = fmt.Sprintf(state.messages.Tools.FilesDownloadDirectorySavedFmt, directory)
		state.save()
	case hitSettingsCustomEditorChoose:
		state.chooseCustomEditor()
	case hitSettingsCustomEditorClear:
		state.clearCustomEditor()
	case hitSettingsDownloadAsk:
		state.sftpDownloadDirectory = ""
		state.terminalReceiveQuiet = false
		state.status = state.messages.Tools.FilesDownloadAskSaved
		state.save()
	case hitSettingsSZOverwrite:
		state.szOverwrite = !state.szOverwrite
		state.save()
	case hitSettingsDropRZ:
		state.sftpDropRZOff = !state.sftpDropRZOff
		state.save()
	case hitSettingsReceiveQuiet:
		state.terminalReceiveQuiet = !state.terminalReceiveQuiet
		state.save()
	case hitSettingsDownloadByHostDate:
		state.sftpDownloadByHostDate = !state.sftpDownloadByHostDate
		state.save()
	case hitSettingsKeepTimesToggle:
		state.sftpKeepTimesOff = !state.sftpKeepTimesOff
		state.applySFTPSettings()
		state.save()
	case hitSettingsCompressFolders:
		state.sftpCompressFolders = !state.sftpCompressFolders
		state.save()
	case hitSettingsFollowToggle:
		session, _ := state.sessionByIDPointer(state.activeSessionID)
		state.toggleSFTPFollow(session)
	case hitSettingsTerminalFollowToggle:
		state.sftpTerminalFollow = !state.sftpTerminalFollow
		state.save()
	case hitSettingsFollowSetup:
		if err := state.options.SetClipboardText(followSetupCommand); err != nil {
			state.status = fmt.Sprintf(state.messages.StatusClipboardFailedFmt, err)
		} else {
			state.status = state.messages.Tools.FilesFollowSetupCopied
		}
	default:
		return false
	}
	return true
}

// applySFTPSettings gives every open file panel the current transfer settings.
func (state *State) applySFTPSettings() {
	if w := state.sftpWorkspace; w != nil && !w.closed {
		for _, tab := range w.allTabs() {
			if !tab.isLocal() && tab.view != nil && tab.view.worker != nil {
				state.configureSFTPWorker(tab.view)
			}
		}
	}
	for index := range state.sessions {
		if view := state.sessions[index].files; view != nil && view.worker != nil {
			state.configureSFTPWorker(view)
		}
	}
}

func (state *State) configureSFTPWorker(view *sftpView) {
	view.worker.SetParallel(state.sftpParallel)
	view.worker.SetPreserveTimes(!state.sftpKeepTimesOff)
}

// ---- painting ----

// sftpDetails caches the line describing the selected item, so painting a
// panel that did not change builds no text.
type sftpDetails struct {
	entry sftpclient.Entry
	words string // the language the line was made in
	line  string
	ready bool
}

func (state *State) sftpDetailsLine(view *sftpView, entry sftpclient.Entry) string {
	cache := &view.details
	if !cache.ready || cache.entry != entry || cache.words != state.messages.Tools.LinkBroken {
		cache.entry, cache.words, cache.ready = entry, state.messages.Tools.LinkBroken, true
		cache.line = state.sftpDetails(entry)
	}
	return cache.line
}

// sftpDetails is the one line under the list describing the selected item.
func (state *State) sftpDetails(entry sftpclient.Entry) string {
	var parts [6]string
	count := 0
	add := func(value string) {
		if value != "" {
			parts[count] = value
			count++
		}
	}
	add(entry.Mode.String())
	if entry.HasOwner {
		owner, group := entry.Owner, entry.Group
		if owner == "" {
			owner = fmt.Sprint(entry.UID)
		}
		if group == "" {
			group = fmt.Sprint(entry.GID)
		}
		add(owner + ":" + group)
	}
	if !entry.IsDir() {
		add(formatBytes(entry.Size))
	}
	if entry.IsLink() {
		switch {
		case entry.LinkBroken:
			add("→ " + entry.LinkTarget + " (" + state.messages.Tools.LinkBroken + ")")
		case entry.LinkTarget != "":
			add("→ " + entry.LinkTarget)
		}
	}
	return strings.Join(parts[:count], "  ·  ")
}

// savedBookmark is a bookmark in the state file.
type savedBookmark struct {
	Host   string `json:"host"`
	Path   string `json:"path"`
	Name   string `json:"name,omitempty"`
	Local  string `json:"local,omitempty"`
	Shared bool   `json:"shared,omitempty"`
	Sync   bool   `json:"sync,omitempty"`
}

// restoreSFTPSettings reads the file panel's settings and bookmarks from a state.
func (state *State) restoreSFTPSettings(saved savedState) {
	state.sftpParallel = DefaultSFTPParallel
	switch saved.SFTPParallel {
	case 1, 2, 4:
		state.sftpParallel = saved.SFTPParallel
	}
	state.sftpKeepTimesOff = saved.SFTPKeepTimes == "off"
	state.sftpCompressFolders = saved.SFTPCompressFolders
	state.sftpFollowOff = saved.SFTPFollow == "off"
	state.sftpTerminalFollow = saved.SFTPTerminalFollow
	state.sftpPathInput = saved.SFTPPathInput
	state.sftpLocalDoubleClick = ""
	switch saved.SFTPLocalDoubleClick {
	case localDoubleClickSystem, localDoubleClickUpload:
		state.sftpLocalDoubleClick = saved.SFTPLocalDoubleClick
	}
	state.sftpPanelAutoOpen = saved.SFTPPanelAutoOpen
	state.sftpClearCompleted = saved.SFTPClearCompleted
	state.sftpTransferAutoOpenOff = saved.SFTPTransferAutoOpenOff
	state.sftpPinnedTab = saved.SFTPPinnedTab
	state.sftpPinnedTabRevealed = false
	state.sftpPinnedTabDismissed = false
	state.sftpDirectoryTree = saved.SFTPDirectoryTree
	state.chrome.geometry.valid = false
	state.leaveHiddenPinnedSFTPTab()
	state.sftpRenameOnClick = saved.SFTPRenameOnClick
	state.sftpShowHidden = !saved.SFTPHiddenOff
	state.sftpLocalShowHidden = saved.SFTPLocalShowHidden
	if saved.SFTPPanelWidth >= layoutcore.MinContextWidth && saved.SFTPPanelWidth <= layoutcore.MaxContextWidth {
		state.sftpPanelWidth = saved.SFTPPanelWidth
	}
	state.sftpColumns = restoreSFTPColumnPreferences(saved.SFTPColumns)
	state.sftpColumnNameMinWidth = 0
	state.sftpDownloadDirectory = restoreSFTPDownloadDirectory(saved.SFTPDownloadDirectory)
	// The switch only exists next to a folder, so a setting whose folder was
	// cleared (or never set) cannot leave terminal receives unasked.
	state.terminalReceiveQuiet = saved.TerminalReceiveQuiet && state.sftpDownloadDirectory != ""
	state.szOverwrite = saved.SZOverwrite
	state.sftpDropRZOff = saved.SFTPDropRZOff
	state.sftpDownloadByHostDate = saved.SFTPDownloadByHostDate
	if saved.SFTPTransferFilter >= transferFilterAll && saved.SFTPTransferFilter < transferFilterCount {
		state.transfers.filter = saved.SFTPTransferFilter
	}
	state.sftpDefaultSort = saved.SFTPDefaultSort
	if state.sftpDefaultSort < 0 || state.sftpDefaultSort >= len(sftpDefaultOrders) {
		state.sftpDefaultSort = 0
	}
	state.filePreviewMB = normalizeFilePreviewMB(saved.FilePreviewMB)
	state.editorTabLimit = normalizeEditorTabLimit(saved.EditorTabLimit)
	state.customEditorPath = strings.TrimSpace(saved.CustomEditorPath)
	if !validCustomEditorPath(state.customEditorPath) {
		state.customEditorPath = ""
	}
	if state.defaultEditor == editorCustom && state.customEditorPath == "" {
		state.defaultEditor = editorMotty
		state.defaultEditorOpensFiles = true
	}
	state.updateAtStart = saved.UpdateCheck != "off"
	state.updateAutoDownload = saved.UpdateAutoDownload
	state.update.source = update.ParseSource(saved.UpdateSource)
	state.closeAction = closeActionFromString(saved.CloseAction)
	state.keepWindows = keepWindowsPolicyFromString(saved.KeepWindowsOnExit)
	state.relaunchAction = relaunchActionFromString(saved.RelaunchAction)
	state.trayHintShown = saved.TrayHintShown
	state.trayIconOff = saved.TrayIconOff
	state.jmsHandlerPrevious = saved.JMSHandlerPrevious
	state.jmsHandlerPendingPrevious = saved.JMSHandlerPending
	state.jmsHandlerPendingHandler = saved.JMSHandlerPendingHandler
	state.update.skipped = saved.UpdateSkipped
	clear(state.sftpBookmarks)
	state.sftpBookmarks = state.sftpBookmarks[:0]
	perHost := map[string]int{}
	for _, entry := range saved.SFTPBookmarks {
		clean := path.Clean(entry.Path)
		if entry.Shared {
			entry.Host = ""
		}
		if entry.Host == "" && !entry.Shared || !path.IsAbs(clean) || len(clean) > 2048 || strings.ContainsRune(clean, 0) ||
			perHost[entry.Host] >= maxBookmarksPerHost || len(state.sftpBookmarks) >= maxBookmarks {
			continue
		}
		bookmark := sftpBookmark{host: entry.Host, path: clean, name: cleanBookmarkName(entry.Name), local: entry.Local, shared: entry.Shared, sync: entry.Sync}
		if !validSavedBookmarkLocal(bookmark.local) {
			bookmark.local = ""
		}
		if bookmark.local == "" {
			bookmark.sync = false
		}
		if slices.Contains(state.sftpBookmarks, bookmark) {
			continue
		}
		perHost[entry.Host]++
		state.sftpBookmarks = append(state.sftpBookmarks, bookmark)
	}
}

func savedSFTPDownloadDirectory(value string) string {
	if value == "" {
		return sftpDownloadAsk
	}
	return filepath.Clean(value)
}

func restoreSFTPDownloadDirectory(value string) string {
	switch value {
	case "", sftpDownloadAsk:
		if value == sftpDownloadAsk {
			return ""
		}
		return defaultDownloadDirectory()
	default:
		value = filepath.Clean(value)
		if validSFTPDownloadDirectory(value) {
			return value
		}
		return defaultDownloadDirectory()
	}
}

func validSFTPDownloadDirectory(value string) bool {
	return value != "" && len(value) <= 4096 && filepath.IsAbs(value) && !strings.ContainsRune(value, 0)
}

// DefaultSFTPParallel is how many transfers the file panel runs at once until
// the user says otherwise.
const DefaultSFTPParallel = 2
