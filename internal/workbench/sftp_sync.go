package workbench

import (
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"motty/internal/charset"
	"motty/internal/shellkind"
	"motty/internal/sshconn"
	"motty/internal/term"
)

// Reports may arrive before the panel opens or while a listing/editor owns it.
// Consume only the latest one, once, rather than losing it or snapping back on
// every frame after the user has deliberately browsed somewhere else.
func (state *State) terminalDirectory(sessionID uint32, cwd term.Cwd) {
	state.recordTerminalDirectory(sessionID, cwd, true)
}

// Explicit panel opening replays the latest directory, whereas prompt reports
// are deduplicated so they do not undo manual browsing in an open panel.
func (state *State) recordTerminalDirectory(sessionID uint32, cwd term.Cwd, replay bool) {
	session, ok := state.sessionByIDPointer(sessionID)
	if !ok || session.term == nil || session.containerCommand != "" {
		return
	}
	if session.term.folderIntegrationSeen && !session.term.promptStarted {
		return // a running program or nested login is not this shell's prompt
	}
	if session.isLocal() {
		// A nested SSH login's OSC 7 must not replace the local startup path.
		if !localDirectoryHost(cwd.Host) || !validLocalDirectory(cwd.Path) {
			return
		}
		if directory := filepath.Clean(cwd.Path); session.term.folderIntegrationSeen && session.term.promptStarted {
			if directory != session.localDirectory {
				session.localDirectory = directory
				state.terminalDirectoryDirty = true
			}
			if session.HostID == localHostID {
				state.noteLocalDirectory(directory)
			}
		}
	} else {
		if !validSyncDirectory(cwd.Path) {
			// Native Windows OSC 9;9 reports are useful locally, but are not
			// POSIX SFTP paths. Keep remote following's existing path contract.
			return
		}
		// Only the shell integration's prompt proves this is the shell's own
		// directory, rather than a program or nested login reporting one.
		if session.hasServer() && session.term.folderIntegrationSeen && session.term.promptStarted {
			if directory := path.Clean(cwd.Path); directory != session.startDirectory {
				session.startDirectory = directory
				state.terminalDirectoryDirty = true
			}
		}
	}
	// Deduplicate accepted reports, rather than the terminal's raw reports. A
	// repeated prompt must not undo manual browsing, but its first trusted
	// report still counts after a running program reported the same path.
	if !replay && cwd == session.term.reportedDirectory {
		return
	}
	session.term.reportedDirectory = cwd
	if !session.canBrowseFiles() || state.sftpFollowOff {
		return
	}
	session.term.followPath = cwd.Path
	session.term.followSeq++
}

// followedTerminalDirectory is the remote folder a file view opened from this
// terminal starts in: the last report following accepted from its shell, while
// following is on.
func (state *State) followedTerminalDirectory(session *Session) (string, bool) {
	if state.sftpFollowOff || session == nil || session.term == nil || session.containerCommand != "" || !session.hasServer() {
		return "", false
	}
	directory := session.term.reportedDirectory.Path
	if !validSyncDirectory(directory) {
		return "", false
	}
	return path.Clean(directory), true
}

func (state *State) navigateSFTPDirectory(view *sftpView, directory string) {
	state.navigateSFTPDirectoryNavigation(view, directory, sftpNavigationManual, 0)
}

func (state *State) navigateSFTPDirectoryNavigation(view *sftpView, directory string, kind sftpNavigationKind, index int) {
	directory = path.Clean(directory)
	nav := state.beginSFTPNavigation(view, false, directory, kind, index)
	// A reveal that began at the terminal's own text must not type into it.
	state.prepareTerminalDirectory(view, directory, false, nav.reveal.shellStays)
	if view.terminalPath != "" {
		// A cached listing is optimistic UI, not proof that this directory
		// still exists. Reverse commands require a fresh successful read.
		state.queueSFTPListing(view, directory, nav)
		if !view.busy {
			view.terminalPath = ""
		}
		return
	}
	state.openSFTPDirectoryNavigation(view, directory, nav)
}

func validSyncDirectory(directory string) bool {
	return path.IsAbs(directory) && strings.IndexFunc(directory, func(r rune) bool { return r < 0x20 || r == 0x7f }) < 0
}

// Only explicit navigation or the locate action owns a reverse request.
// Refreshes and shell reports cannot form a feedback loop.
func (state *State) requestTerminalDirectory(view *sftpView, directory string) {
	state.prepareTerminalDirectory(view, directory, false, false)
}

func (state *State) prepareTerminalDirectory(view *sftpView, directory string, locate, shellStays bool) {
	view.terminalPath, view.terminalSyncSkipped, view.terminalLocate = "", false, false
	session, ok := state.sftpSession(view)
	if !ok || view.local || view.detached != nil || session.term == nil || session.containerCommand != "" || !session.hasServer() {
		return
	}
	t := session.term
	t.followPath = ""
	if !locate && (!state.sftpTerminalFollow || shellStays) {
		return
	}
	if t.takeOutput != nil {
		t.takeOutput()
	}
	ready := state.terminalDirectoryReady(session)
	if locate {
		ready = state.terminalLocateReady(session)
	}
	if !validSyncDirectory(directory) || !ready {
		view.terminalSyncSkipped = true
		return
	}
	view.terminalPath, view.terminalPromptVersion = path.Clean(directory), t.promptVersion
	view.terminalLocate = locate
	view.terminalScreenVersion = t.screen.Version()
}

// familiarShellPrompt matches a familiar empty shell prompt: the shape a
// terminal may trust on the screen where the shell's own prompt marker cannot
// speak. The locate action uses it to type a cd into an ordinary POSIX shell;
// the assistant uses it to prove a nested shell's prompt is back (#2152). Each
// caller keeps its own guard: the locate action never types after this
// session's integration has taken ownership, because a child shell reports no
// directory, and the assistant only accepts it on a terminal that has stayed
// quiet.
//
// Bash-family prompts end in `$` or `#`, optionally behind a known user/host
// shape. zsh's default prompt ends in `%` after the host name (`#` for root),
// so those bare-word forms accept only `%` or `#`; a word followed by `$` is
// still not a prompt. The terminator is required and trailing spaces are
// anchored, so an echoed command line cannot match.
var familiarShellPrompt = regexp.MustCompile(
	`^(?:\([^\r\n()]+\)[ \t]+)*(?:(?:[^\s@]+@[^\s:]+:[^\r\n#$]*|\[[^\r\n]*@[^\r\n]*\]|(?:ba|z|da|k)?sh(?:-[0-9.]+)?)?[#$]|(?:[^\s@]+@[^\s:]+[ \t]+[^\s#$%]+[ \t]+|[A-Za-z][A-Za-z0-9._-]*)[%#])[ \t]*$`)

func (state *State) terminalLocateReady(session *Session) bool {
	if state.terminalDirectoryReady(session) {
		return true
	}
	t := session.term
	if !session.hasServer() || session.containerCommand != "" || session.phase != sshconn.PhaseConnected ||
		t == nil || t.shell == nil || t.ended || t.folderIntegrationSeen || t.commandReporting || t.promptDirty ||
		t.exec != nil || t.transferHoldsInput || session.transferBusy() || t.injection.holding() || len(t.rx) != 0 ||
		t.screen.Modes().AltScreen || t.screen.ViewOffset() != 0 || t.screen.KeyboardFlags() != 0 || t.screen.Modes().Win32Input ||
		session.host.System == sshconn.SystemWindows {
		return false
	}
	if kind := t.shellKind(); kind != shellkind.Unknown && kind != shellkind.POSIX {
		return false
	}
	// Input without a subsequent remote echo must not reuse the old prompt.
	if t.screen.Version() <= t.inputScreenVersion {
		return false
	}
	cursor := t.screen.Cursor()
	prompt, ok := t.screen.AppendCellText(nil, cursor.Y, 0, cursor.X)
	return ok && strings.TrimSpace(t.screen.RowText(cursor.Y)) == strings.TrimSpace(string(prompt)) &&
		familiarShellPrompt.Match(prompt)
}

// The toolbar targets the displayed remote folder, not a selected child or an
// unfinished path draft. A fresh read validates even a previously cached path.
func (state *State) canLocateSFTPTerminal(view *sftpView) bool {
	if view == nil || view.local || view.localOnly || view.detached != nil || view.worker == nil || view.busy || !validSyncDirectory(view.path) {
		return false
	}
	session, ok := state.sftpSession(view)
	return ok && session.hasServer() && session.host.System != sshconn.SystemWindows &&
		session.containerCommand == "" && session.phase == sshconn.PhaseConnected &&
		session.term != nil && session.term.shell != nil && !session.term.ended
}

func (state *State) locateSFTPTerminal(view *sftpView) {
	if !state.canLocateSFTPTerminal(view) {
		return
	}
	state.prepareTerminalDirectory(view, view.path, true, false)
	if view.terminalPath == "" {
		view.terminalSyncSkipped = false
		view.status = state.messages.Tools.FilesLocateTerminalSkipped
		return
	}
	nav := state.beginSFTPNavigation(view, false, view.terminalPath, sftpNavigationPassive, 0)
	state.queueSFTPListing(view, view.terminalPath, nav)
	if !view.busy {
		view.terminalPath, view.terminalLocate = "", false
		view.status = state.messages.Tools.FilesLocateTerminalSkipped
	}
}

func (state *State) terminalDirectoryReady(session *Session) bool {
	t := session.term
	return session.hasServer() && session.containerCommand == "" && session.phase == sshconn.PhaseConnected &&
		t != nil && t.shell != nil && !t.ended && t.promptReady && !t.promptDirty && t.exec == nil &&
		!t.screen.Modes().AltScreen && !session.transferBusy()
}

// The successful listing is the commit point. A failed/obsolete listing must
// never cause a cd, and typing or a new prompt while I/O ran invalidates it.
func (state *State) syncTerminalDirectory(view *sftpView) {
	if view.terminalSyncSkipped {
		view.terminalSyncSkipped = false
		if state.sftpTerminalFollow {
			view.status = state.terminalFollowSkippedText(view)
		}
	}
	if view.terminalPath == "" || path.Clean(view.path) != view.terminalPath {
		return
	}
	directory, version, locate := view.terminalPath, view.terminalPromptVersion, view.terminalLocate
	view.terminalPath, view.terminalLocate = "", false
	if !state.sftpTerminalFollow && !locate || view.local || view.detached != nil {
		return
	}
	session, ok := state.sftpSession(view)
	if ok && session.term != nil && session.term.takeOutput != nil {
		session.term.takeOutput()
	}
	argument := view.displayFilename(directory)
	raw, encodeErr := charset.EncodeFilename(argument, view.filenameEncoding)
	ready, command := false, "builtin cd -- "+shellQuote(argument)+"\r"
	if ok && session.term != nil {
		ready = state.terminalDirectoryReady(session)
		if locate {
			ready = state.terminalLocateReady(session)
			if !session.term.folderIntegrationSeen {
				// POSIX sh/dash do not have Bash's `builtin` command.
				command = "command cd -- " + shellQuote(argument) + "\r"
				ready = ready && session.term.screen.Version() == view.terminalScreenVersion
			}
		}
	}
	// Output was drained above; a second drain after validating the snapshot
	// could change the prompt between checking and sending the command.
	if !ready || encodeErr != nil || raw != directory || session.term.promptVersion != version || session.term.transferHoldsInput ||
		!session.term.sendInput([]byte(command), false, true) {
		view.status = state.terminalFollowSkippedText(view)
		if locate {
			view.status = state.messages.Tools.FilesLocateTerminalSkipped
		}
		return
	}
	if session.term.folderIntegrationSeen {
		session.term.syncCommandPending = true
	}
}

// terminalFollowSkippedText says why the terminal was left where it was. A shell
// that reports its prompt but never the start of a command (its DEBUG trap was
// replaced, say) can never be proven idle, so asking the user to finish a command would send
// them looking for something that is not there.
func (state *State) terminalFollowSkippedText(view *sftpView) string {
	if session, ok := state.sftpSession(view); ok && session.term != nil && session.term.folderIntegrationSeen && !session.term.commandReporting {
		return state.messages.Tools.FilesTerminalFollowUnsupported
	}
	return state.messages.Tools.FilesTerminalFollowSkipped
}

func (state *State) followTerminalDirectory(session *Session) {
	t := session.term
	if t == nil {
		return
	}
	refresh := t.sftpRefreshPending
	t.sftpRefreshPending = false
	if !refresh && t.followPath == "" {
		return
	}
	if !session.canBrowseFiles() || session.containerCommand != "" {
		t.followPath = ""
		return
	}
	if session.isLocal() {
		prevPath := ""
		if session.files != nil {
			prevPath = session.files.lfolder.path
		}
		if t.followPath != "" {
			if state.sftpFollowOff {
				t.followPath = ""
			} else {
				state.followLocalTerminalDirectory(session, session.files)
			}
		}
		if refresh && state.canRefreshLocalSFTPView(session, session.files) && session.files.lfolder.path == prevPath {
			_ = state.refreshLocalDirectory(session.files)
		}
		return
	}
	docked := session.files
	window := state.sftpWindows[session.ID]
	dockedCanRefresh := refresh && state.canRefreshDockedSFTPView(session, docked)
	windowCanRefresh := refresh && window.canRefreshRemote()
	dockedPrevPath, windowPrevPath := "", ""
	if dockedCanRefresh {
		dockedPrevPath = docked.path
	}
	if windowCanRefresh {
		windowPrevPath = window.view.path
	}
	if t.followPath != "" {
		if state.sftpFollowOff {
			t.followPath = ""
		} else if state.followSFTPViews(session, t.followPath) {
			// Nothing can take the folder yet (a listing, a dialog, an edit is in
			// the way). Keep the report for the next pump instead of dropping it.
			t.followPath = ""
		}
	}
	// What was remembered is dropped only when the refresh is issued, so a
	// view that cannot take it now keeps its cache and its directory tree.
	if dockedCanRefresh && state.canRefreshDockedSFTPView(session, docked) && docked.path == dockedPrevPath {
		docked.forgetListings()
		state.refreshSFTPDirectory(docked, docked.path)
	}
	if windowCanRefresh && window.canRefreshRemote() && window.view.path == windowPrevPath {
		window.view.forgetListings()
		state.refreshSFTPDirectory(window.view, window.view.path)
	}
}

func (state *State) canRefreshDockedSFTPView(session *Session, view *sftpView) bool {
	if view == nil || view.detached != nil || view.worker == nil || view.local || view.path == "" || view.busy || view.dropping {
		return false
	}
	if state.followSFTPUserBusy(session, view) || !state.sftpNavigationReady(view, false) {
		return false
	}
	if state.sftpPathInput && view.pathField.path == view.path && view.pathField.editor.String() != view.path {
		return false
	}
	return true
}

func (state *State) canRefreshLocalSFTPView(session *Session, view *sftpView) bool {
	return view != nil && view.localOnly && state.canRefreshShownLocalFiles(session, view)
}

// canRefreshShownLocalFiles reports whether the local side of any files panel
// can be read again without moving the place the user left or stepping on a
// navigation.
func (state *State) canRefreshShownLocalFiles(session *Session, view *sftpView) bool {
	if view == nil || view.detached != nil || view.lfolder.path == "" || view.busy || view.localBusy || view.dropping {
		return false
	}
	if state.followSFTPUserBusy(session, view) {
		return false
	}
	if state.sftpPathInput && view.pathField.path == view.lfolder.path && view.pathField.editor.String() != view.lfolder.path {
		return false
	}
	return true
}

func (w *sftpWindow) canRefreshRemote() bool {
	return w != nil && !w.closed && w.connected() && w.view != nil && w.view.worker != nil && w.view.path != "" &&
		!w.view.busy && !w.view.dropping && !w.listBlocked() && !w.navigationBusy() &&
		!w.drag.armed && !w.drag.active && !w.foreign.active &&
		w.view.editPath == "" && !w.view.pathEditing && !w.view.lfolder.pathEditing && !w.ui.profileQuickOpen
}

// followSFTPViews moves every open file panel for the session to directory: the
// docked panel and, when the session also has a detached file-transfer window
// or tab, that window's own view. Both are real panels the user can be looking
// at, and the detached one was previously never moved at all. It reports
// whether every panel took the folder now, so a panel that is busy keeps the
// report for the next pump instead of the other panel's move dropping it.
func (state *State) followSFTPViews(session *Session, directory string) bool {
	seq := uint64(0)
	if session.term != nil {
		seq = session.term.followSeq
	}
	followed := false
	pending := false
	if view := session.files; view != nil && view.detached == nil {
		if state.followSFTPView(session, view, directory, seq) {
			followed = true
		} else {
			pending = true
		}
	}
	if window := state.sftpWindows[session.ID]; window != nil && !window.closed {
		if state.followSFTPView(session, window.view, directory, seq) {
			followed = true
		} else {
			pending = true
		}
	}
	return followed && !pending
}

// followSFTPView moves one panel to directory unless it is busy or the user is
// working inside it. seq names the report so a kept report is not applied to a
// panel twice, which would drag it back after the user browsed away. It reports
// whether the panel has taken the folder now.
func (state *State) followSFTPView(session *Session, view *sftpView, directory string, seq uint64) bool {
	// A detached window keeps its local and remote panes in one view and
	// view.local names the active one; it can still navigate its remote pane,
	// so only the docked panel is held back while its local side is shown.
	if view == nil || view.worker == nil || (view.detached == nil && view.local) {
		return false
	}
	// Remember where this panel stood when the report first reached it, so a
	// report blocked by the user can be told apart from one the user has since
	// walked away from.
	if seq != 0 && view.followBaseSeq != seq {
		// Remember both where the panel is and where its pending listing is
		// heading: a report that arrives mid-load ends up at one of them, and
		// neither means the user walked away. A failed or cancelled listing
		// leaves the panel at the shown folder, so its report is kept.
		shown, pending := view.path, view.navigation.path
		if pending == "" {
			// A paired window can have the far side's target queued only in
			// the browse request while this side is already listing.
			if window := view.detached; window != nil && window.browse.pending != nil {
				pending = window.browse.pending.paths[1-window.browse.pending.side]
			}
		}
		if shown != "" || pending != "" {
			view.followBaseSeq, view.followBase, view.followPending = seq, shown, pending
		}
	}
	// A drag in progress is short-lived: keep the report until it ends instead
	// of navigating away and dropping whatever the drag was about to move.
	if window := view.detached; window != nil && (window.drag.armed || window.drag.active || window.foreign.active) {
		return false
	}
	// The user is working in this panel (a dialog, a path being edited, a
	// conflict to settle). Keep the report for now; the branch below decides
	// whether the user has since moved the panel somewhere else.
	if state.followSFTPUserBusy(session, view) {
		return false
	}
	// The panel moved while the user was busy: the report names a place the
	// user has left, so settle it instead of dragging them back there now.
	if seq != 0 && !view.busy && view.followSeq != seq && view.followBaseSeq == seq &&
		view.path != view.followBase && view.path != view.followPending {
		view.followSeq = seq
		return true
	}
	if view.dropping {
		return false
	}
	// A detached window carries its own dialogs and conflicts; navigation
	// readiness knows them, and also that the server is still there.
	if !state.sftpNavigationReady(view, false) {
		return false
	}
	if state.sftpPathInput && view.pathField.path == view.path && view.pathField.editor.String() != view.path {
		return false
	}
	if seq != 0 && view.followSeq == seq {
		return true
	}
	if path.Clean(view.path) != path.Clean(directory) {
		// A detached window navigates through its own entry so the dual-pane
		// sync underneath it keeps the local side in step (and can stop with
		// its warning when the folder leaves the paired roots). The docked
		// panel has no such pair and moves directly.
		if window := view.detached; window != nil {
			window.startBrowseNavigationHistory(false, directory, sftpNavigationPassive, 0)
		} else {
			state.openSFTPDirectory(view, directory)
		}
	}
	if seq != 0 {
		view.followSeq = seq
	}
	return true
}

// followSFTPUserBusy reports whether the user is working inside the panel, as
// opposed to it merely being busy with a listing or a connection.
func (state *State) followSFTPUserBusy(session *Session, view *sftpView) bool {
	if view.dialog != sftpDialogNone || view.editPath != "" || view.pathEditing || view.lfolder.pathEditing || view.bookmarksOpen ||
		view.sftpFolder.headerMenuOpen || view.lfolder.headerMenuOpen {
		return true
	}
	if state.sftpMenu.open && state.sftpMenu.session == session.ID {
		return true
	}
	window := view.detached
	if window == nil {
		return false
	}
	return window.listBlocked() || window.ui.profileQuickOpen
}

// cdSFTPToTerminal sends a cd command for the current remote directory to the
// session's terminal. With a single entry selected, it cd's into it when it is
// a directory, or into its parent when it is a file. With no selection it cd's
// into the panel's current path.
func (state *State) cdSFTPToTerminal(session *Session, view *sftpView) {
	if session.term == nil || session.term.shell == nil || session.term.ended || view.local {
		return
	}
	target := view.path
	if folder := view.active(); folder != nil {
		count, entry := selectedSFTP(view)
		if count == 1 {
			full := path.Join(folder.path, entry.Name)
			if entry.IsDir() {
				target = full
			} else {
				target = path.Dir(full)
			}
		}
	}
	if target == "" {
		return
	}
	command := "builtin cd -- " + shellQuote(target) + "\r"
	session.term.send([]byte(command))
}

// followLocalTerminalDirectory moves a local terminal's panel to the folder its
// shell reported, once, unless the panel is in the middle of something else.
func (state *State) followLocalTerminalDirectory(session *Session, view *sftpView) {
	t := session.term
	if view == nil || !view.localOnly || view.detached != nil || view.busy ||
		view.dialog != sftpDialogNone || view.editPath != "" || view.pathEditing || view.dropping {
		return
	}
	if state.sftpPathInput && view.pathField.path == view.lfolder.path && view.pathField.editor.String() != view.lfolder.path {
		return
	}
	directory := t.followPath
	t.followPath = ""
	if filepath.Clean(view.lfolder.path) != filepath.Clean(directory) {
		_ = state.listLocal(view, directory)
	}
}
