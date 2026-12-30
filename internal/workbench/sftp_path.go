package workbench

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strings"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"
)

var (
	hitSFTPPath     = tree.ID(sftpHits, "sftp-path")
	hitSFTPPathEdit = tree.ID(sftpHits, "sftp-path-edit")
)

// Each side keeps its own draft. A refreshed listing of the same folder must
// not replace text the user is still editing.
type sftpPathField struct {
	path   string
	editor text.Editor
}

func (folder *sftpFolder) pathInput() *text.Editor {
	if folder.pathField.path != folder.path {
		folder.resetPathInput()
	}
	return &folder.pathField.editor
}

func (folder *sftpFolder) resetPathInput() {
	folder.pathField.path = folder.path
	folder.pathField.editor = *text.NewEditor(folder.displayFilename(folder.path))
}

func (state *State) sftpPathVisible(folder *sftpFolder) bool {
	return state.sftpPathInput || folder.pathEditing
}

func (state *State) startSFTPPathEditing(view *sftpView) gfx.EventResult {
	if view == nil || !view.local && view.busy {
		return gfx.EventResult{}
	}
	folder := view.active()
	if !folder.pathEditing {
		folder.resetPathInput()
	}
	folder.pathEditing = true
	// Clicking the path asks for the whole path (#3549): the editor opens
	// with everything selected so a copy or an overwrite is one step.
	app.TextEvent{Kind: app.TextCommandEvent, Command: app.TextSelectAll}.Apply(folder.pathInput())
	return gfx.EventResult{Handled: true, Repaint: true, Focus: hitSFTPPath, FocusVisible: true}
}

func (state *State) sftpPathShortcut(target gfx.ID) (gfx.EventResult, bool) {
	session, local, ok := state.decodePaneHit(target)
	if !ok {
		if panelSession, panelOK := state.contextPanelSession(target); panelOK {
			session, local, ok = panelSession, target, true
		} else {
			session = state.terminalSession(target)
			if session == nil {
				session = state.terminalPageSession(target)
			}
			local = target
			ok = session != nil
		}
	}
	if !ok || session.files == nil || session.ID != state.activeSessionID || state.activeSection != sectionTerminal || state.modalBlocksPanel() {
		return gfx.EventResult{}, false
	}
	if local != hitSFTPPath && local != hitSFTPPathEdit && local != hitSFTPFilter &&
		local.Scope() != hitSFTPBreadcrumbList && !session.files.active().onListSurface(local) {
		return gfx.EventResult{}, false
	}
	context, ok := state.deck.Context(state.activePanelWorkspace())
	if !ok || !context.Open || context.Kind != layoutcore.ContextSFTP || session.files.dialogOpen() || !session.files.local && session.files.busy {
		return gfx.EventResult{}, false
	}
	result := state.startSFTPPathEditing(session.files)
	if !result.Handled {
		return gfx.EventResult{}, false
	}
	return result, true
}

func (state *State) sftpPathKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if event.Target != hitSFTPPath || state.activeSection != sectionTerminal || state.modalBlocksPanel() {
		return gfx.EventResult{}, false
	}
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || session.files == nil || session.files.dialogOpen() {
		return gfx.EventResult{}, false
	}
	view := session.files
	folder := view.active()
	if !state.sftpPathVisible(folder) {
		return gfx.EventResult{}, false
	}
	editor := folder.pathInput()
	_, composing := editor.Composition()
	switch event.Key {
	case gfx.KeyEnter:
		if event.Modifiers == 0 && !event.Repeat && !composing && (view.local || !view.busy) {
			state.submitSFTPPath(view)
		}
	case gfx.KeyEscape:
		if !event.Repeat && !composing {
			if view.local && folder.navigation.id != 0 {
				state.cancelSFTPLocalNavigation(view)
			}
			if view.busy && view.pathRequest != "" {
				// Escape cancels the navigation it started, not just the text.
				view.abandonedPath = view.pathRequest
				state.cancelSFTPNavigation(view)
			}
			folder.resetPathInput()
			if !state.sftpPathInput {
				folder.pathEditing = false
			}
		}
	default:
		return gfx.EventResult{}, false
	}
	return gfx.EventResult{Handled: true, Repaint: true}, true
}

// A copied path can be wrapped in quotes (e.g. Windows Copy as path).
// Strip just the matching pair. Backslashes and spaces are path characters.
func unquoteSFTPPath(input string) string {
	if len(input) >= 2 && (input[0] == '"' || input[0] == '\'') && input[len(input)-1] == input[0] {
		return input[1 : len(input)-1]
	}
	return input
}

// isWindowsRemoteDrivePath reports whether p is a Windows SFTP server path
// with a leading slash and drive prefix (for example "/C:" or "/C:/Users").
func isWindowsRemoteDrivePath(p string) bool {
	return len(p) >= 3 && p[0] == '/' && isASCIILetter(p[1]) && p[2] == ':' && (len(p) == 3 || p[3] == '/')
}

func (folder *sftpFolder) hasDrivePath() bool {
	if isWindowsRemoteDrivePath(folder.path) {
		return true
	}
	for _, visit := range folder.history.entries {
		if isWindowsRemoteDrivePath(visit.path) {
			return true
		}
	}
	return false
}

// normalizeWindowsSFTPPath adapts paths typed in the address bar of a Windows
// SFTP server that exposes drives under a leading slash.
func normalizeWindowsSFTPPath(input string) string {
	if len(input) >= 2 && isASCIILetter(input[0]) && input[1] == ':' {
		if len(input) == 2 || input[2] == '\\' || input[2] == '/' {
			return "/" + strings.ReplaceAll(input, `\`, "/")
		}
		return input
	}
	if len(input) >= 3 && input[0] == '/' && isASCIILetter(input[1]) && input[2] == ':' && (len(input) == 3 || input[3] == '\\' || input[3] == '/') {
		return strings.ReplaceAll(input, `\`, "/")
	}
	if input != "" && input[0] != '\\' && strings.ContainsRune(input, '\\') {
		return strings.ReplaceAll(input, `\`, "/")
	}
	return input
}

func (state *State) usesWindowsSFTPDrivePaths(view *sftpView) bool {
	if view.container || !view.sftpFolder.hasDrivePath() {
		return false
	}
	session, ok := state.sftpSession(view)
	if !ok || session.host.Protocol != protocolSSH {
		return false
	}
	conn := view.fileConnection(session)
	if conn == nil {
		return false
	}
	// POSIX directories can look like drive paths. The active file transport
	// must identify Windows before that path shape is used.
	status := conn.Status()
	return status.Phase == sshconn.PhaseConnected && status.System == sshconn.SystemWindows
}

func (state *State) submitSFTPPath(view *sftpView) {
	folder := view.active()
	destination := unquoteSFTPPath(folder.pathInput().String())
	view.errorText = ""
	if destination == "" {
		state.fileOpenNotice(view.detached, state.messages.Tools.FilesPathErrorTitle, state.messages.Tools.FilesPathRequired, components.ToastError)
		return
	}
	if !view.local {
		if state.usesWindowsSFTPDrivePaths(view) {
			destination = normalizeWindowsSFTPPath(destination)
		}
		raw, err := folder.remotePathFromInput(destination)
		if err != nil {
			state.showSFTPPathErrorAt(view, destination, err)
			return
		}
		destination = raw
	}
	state.navigateSFTPPath(view, destination)
}

// navigateSFTPPath takes server bytes, including paths from history and
// bookmarks. Only text that came from the editor needs to be encoded.
func (state *State) navigateSFTPPath(view *sftpView, destination string) {
	folder := view.active()
	view.errorText = ""
	view.bookmarksOpen = false
	if !view.local {
		if !path.IsAbs(destination) {
			destination = path.Join(folder.path, destination)
		}
		destination = path.Clean(destination)
	}
	if view.detached != nil && view.paneTab != nil {
		if view.local {
			if !filepath.IsAbs(destination) {
				destination = filepath.Join(folder.path, destination)
			}
		}
		if side, ok := view.detached.sideOfTab(view.paneTab); ok && !view.local && !view.detached.sideNavigationBusy(side) {
			view.pathRequest = path.Clean(destination)
		}
		view.detached.navigateTab(view.paneTab, destination)
		return
	}
	if view.local {
		if !filepath.IsAbs(destination) {
			destination = filepath.Join(folder.path, destination)
		}
		destination = filepath.Clean(destination)
		if destination == folder.path {
			folder.resetPathInput()
		}
		if err := state.navigateLocalDirectory(view, destination); err != nil {
			view.errorText = ""
			state.showSFTPPathErrorAt(view, destination, err)
			return
		}
		if !state.sftpPathInput {
			folder.pathEditing = false
		}
		return
	}
	if view.worker == nil {
		state.showSFTPPathErrorAt(view, destination, errors.New(state.messages.SFTPUnavailable))
		return
	}
	if destination == folder.path {
		folder.resetPathInput()
	}
	// Manual entry validates the directory on the server, even if an older
	// listing is cached. A removed cached folder must not appear to open.
	view.pathRequest = destination
	nav := state.beginSFTPNavigation(view, false, destination, sftpNavigationManual, 0)
	state.requestTerminalDirectory(view, destination)
	state.queueSFTPListing(view, destination, nav)
	if !view.busy {
		view.pathRequest = ""
		view.terminalPath = ""
		state.showSFTPPathErrorAt(view, destination, errors.New(state.messages.SFTPUnavailable))
	}
}

func (state *State) showSFTPPathError(destination string, err error) {
	state.showSFTPPathErrorAt(nil, destination, err)
}

func (state *State) showSFTPPathErrorAt(view *sftpView, destination string, err error) {
	m := state.messages.Tools
	detail := fmt.Sprintf(m.FilesPathFailedFmt, destination, err)
	if sftpclient.IsPathNotFound(err) {
		detail = fmt.Sprintf(m.FilesPathNotFoundFmt, destination)
	}
	var origin *sftpWindow
	if view != nil {
		origin = view.detached
	}
	state.fileOpenNotice(origin, m.FilesPathErrorTitle, detail, components.ToastError)
}
