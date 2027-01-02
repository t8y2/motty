package workbench

import (
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"motty/internal/charset"
	"motty/internal/cmdhistory"
	"motty/internal/localshell"
	"motty/internal/shellkind"
	"motty/internal/sshconn"
	"motty/internal/term"
)

// terminalFileDirectory prefers the most recent accepted report for a remote
// session. A token-bound report updates reportedDirectory without updating the
// screen's OSC 7 cache. Local sessions keep the raw report so a nested SSH
// login can still prevent relative links from opening files on this computer.
func (session *Session) terminalFileDirectory() (term.Cwd, bool) {
	t := session.term
	if !session.isLocal() && t.reportedDirectory.Path != "" {
		return t.reportedDirectory, true
	}
	if cwd, ok := t.screen.WorkingDirectory(); ok {
		return cwd, true
	}
	return t.reportedDirectory, t.reportedDirectory.Path != ""
}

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
	if !ok || session.term == nil {
		return
	}
	// A terminal inside a container reports that container's folders. They are
	// recorded so a file view of the same container can follow them; what follows
	// the host ignores them.
	inContainer := session.containerCommand != "" && !session.commandSeesHostFiles && session.muxName == ""
	if inContainer && !validSyncDirectory(cwd.Path) {
		return
	}
	if replay && session.term.injection.childDirectory {
		// Opening the panel or turning following back on can replay a raw
		// OSC 7 from a nested program. Use only the child's accepted report.
		if accepted := session.term.reportedDirectory; validSyncDirectory(accepted.Path) {
			state.acceptTerminalDirectory(session, accepted, true)
		}
		return
	}
	if session.term.folderIntegrationSeen && !session.term.promptStarted {
		return // a running program or nested login is not this shell's prompt
	}
	if inContainer {
		// The host's start folder and the local mirror stay as they were.
	} else if session.isLocal() {
		// A nested SSH login's OSC 7 must not replace the local startup path.
		if !localDirectoryHost(cwd.Host) || !validLocalDirectory(cwd.Path) {
			return
		}
		if !replay && session.term.folderIntegrationSeen && session.term.promptStarted {
			directory := filepath.Clean(cwd.Path)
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
		if !replay && session.hasServer() && session.term.folderIntegrationSeen && session.term.promptStarted {
			if directory := path.Clean(cwd.Path); directory != session.startDirectory {
				session.startDirectory = directory
				state.terminalDirectoryDirty = true
			}
		}
	}
	state.acceptTerminalDirectory(session, cwd, replay)
}

func (state *State) acceptTerminalDirectory(session *Session, cwd term.Cwd, replay bool) {
	// Even an unchanged path confirms the current prompt. Reopening the file
	// panel only replays an old report and must not renew that confirmation.
	t := session.term
	if !replay || cwd != t.reportedDirectory {
		// Plain OSC 7 can come from a nested login. It can drive panel
		// following, but only the owning prompt can authorize a drop.
		// ADB and manual su reports are already bound to the shell token.
		t.directoryConfirmed = !replay && (session.host.Protocol == protocolADB ||
			t.injection.childDirectory || t.folderIntegrationSeen && t.promptStarted)
	}
	// A redraw must not undo manual browsing. A submitted ADB command,
	// however, follows its next device prompt even at the same path.
	adbCommand := session.host.Protocol == protocolADB && t.submittedLines > 0
	if !replay && !adbCommand && cwd == t.reportedDirectory {
		return
	}
	t.reportedDirectory = cwd
	if !session.canBrowseFiles() || state.sftpFollowOff {
		return
	}
	t.followPath = cwd.Path
	t.followSeq++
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

// terminalStartupDirectory is the remote folder the terminal currently sits in
// when a file transfer is opened from it. Unlike followedTerminalDirectory this
// is a one-shot lookup for an explicit open action: it is not gated by automatic
// folder following, and it also falls back to the last directory the shell's own
// prompt confirmed when no live report is available.
func (state *State) terminalStartupDirectory(session *Session) (string, bool) {
	if session == nil || session.term == nil || session.containerCommand != "" || !session.hasServer() {
		return "", false
	}
	candidates := []string{session.term.reportedDirectory.Path, session.startDirectory}
	if session.host.System == sshconn.SystemWindows {
		// recordTerminalDirectory refuses native Windows OSC 9;9 reports
		// (C:\...) because they are not POSIX SFTP paths, so they never reach
		// reportedDirectory or startDirectory. The terminal keeps the last
		// report for lookups like this one, where it can be normalized.
		if session.term.screen != nil {
			if cwd, ok := session.term.screen.WorkingDirectory(); ok {
				candidates = append(candidates, cwd.Path)
			}
		}
	}
	for _, candidate := range candidates {
		if directory, ok := sftpDirectoryFromTerminal(candidate, session.host.System); ok {
			return directory, true
		}
	}
	return "", false
}

// sftpDirectoryFromTerminal converts a directory reported by a remote shell
// into the path form the host's SFTP server uses. PowerShell integration already
// reports /C:/..., but plain OSC 9;9 on a Windows host reports C:\..., which is
// not a POSIX SFTP path.
func sftpDirectoryFromTerminal(directory string, system sshconn.RemoteSystem) (string, bool) {
	if system == sshconn.SystemWindows && len(directory) >= 2 && directory[1] == ':' &&
		('a' <= directory[0] && directory[0] <= 'z' || 'A' <= directory[0] && directory[0] <= 'Z') {
		rest := directory[2:]
		switch {
		case rest == "" || rest == "\\" || rest == "/":
			directory = "/" + string(directory[0]) + ":/"
		case rest[0] == '\\' || rest[0] == '/':
			directory = "/" + string(directory[0]) + ":" + strings.ReplaceAll(rest, "\\", "/")
		default:
			return "", false
		}
	}
	if !validSyncDirectory(directory) {
		return "", false
	}
	return path.Clean(directory), true
}

func (state *State) navigateSFTPDirectory(view *sftpView, directory string) {
	state.navigateSFTPDirectoryNavigation(view, directory, sftpNavigationManual, 0)
}

// terminalInContainer reports whether the terminal runs inside the container the
// id or name names. A container shell tab records the container it was opened
// for, which settles the name exactly; only a tab without that record falls back
// to the command it was started with. A command that sees the host's files, as a
// multiplexer attach does, is never a container's shell.
func terminalInContainer(session *Session, id, name string) bool {
	if session == nil || session.containerCommand == "" || session.commandSeesHostFiles || session.muxName != "" {
		return false
	}
	if name != "" && session.containerName != "" {
		if session.containerName == name {
			return true
		}
		// A shell opened for one container is never inside another, even when
		// that container's name or id appears in the command as an argument.
		return false
	}
	fields := strings.FieldsFunc(session.containerCommand, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\'' || r == '"' || r == '=' || r == ';'
	})
	if id != "" {
		for _, field := range fields {
			// The command may name the container by its full id or by the short
			// id the CLI prints; an argument is never a substring of the id.
			if field == id || (len(field) >= 12 && strings.HasPrefix(id, field)) {
				return true
			}
		}
	}
	if name == "" {
		return false
	}
	// The name is one word of the command, so a container called web is not found
	// in the shell of web-1 or in /bin/sh.
	for _, field := range fields {
		if field == name {
			return true
		}
	}
	return false
}

// containerTerminalDirectory is the folder the terminal reports from inside the
// container location names, and whether it runs there at all.
func (state *State) containerTerminalDirectory(session *Session, location *sftpContainerLocation) (string, bool) {
	if session == nil || session.term == nil || location == nil ||
		!terminalInContainer(session, location.id, location.name) {
		return "", false
	}
	cwd, ok := session.term.screen.WorkingDirectory()
	if !ok || !validSyncDirectory(cwd.Path) {
		return "", false
	}
	return path.Clean(cwd.Path), true
}

// followContainerTerminalDirectory moves the file views of the container the
// terminal runs in to the folder it reports. A view of another container, or of
// the host, is left alone: entering a container is the user's choice, and only a
// view already inside the same one follows.
func (state *State) followContainerTerminalDirectory(session *Session, directory string) bool {
	directory = path.Clean(directory)
	if !validSyncDirectory(directory) {
		return false
	}
	followed := false
	if view := session.files; view != nil && view.detached == nil && state.canFollowContainerView(session, view) {
		if location := sessionContainerLocation(session, view); location != nil &&
			terminalInContainer(session, location.id, location.name) && view.path != directory {
			state.navigateSFTPDirectory(view, directory)
			followed = true
		}
	}
	if w := state.sftpWorkspace; w != nil && !w.closed {
		if tab, _ := w.findOpenTabForSession(session); tab != nil && tab.container != nil &&
			state.canFollowContainerView(session, tab.view) {
			if terminalInContainer(session, tab.container.id, tab.container.name) && tab.view.path != directory {
				state.navigateSFTPDirectory(tab.view, directory)
				followed = true
			}
		}
	}
	return followed
}

// canFollowContainerView reports whether a view showing a container may be moved
// now: the user is not working inside it, exactly as a host view behind a
// terminal report is held back.
func (state *State) canFollowContainerView(session *Session, view *sftpView) bool {
	if view == nil || !view.container || view.worker == nil || view.busy || view.dropping {
		return false
	}
	if state.followSFTPUserBusy(session, view) {
		return false
	}
	return state.sftpNavigationReady(view, false)
}

func (state *State) navigateSFTPDirectoryNavigation(view *sftpView, directory string, kind sftpNavigationKind, index int) {
	directory = path.Clean(directory)
	nav := state.beginSFTPNavigation(view, false, directory, kind, index)
	// A reveal that began at the terminal's own text must not type into it.
	state.prepareTerminalDirectory(view, directory, false, nav.reveal.shellStays)
	if view.terminalPath != "" {
		// A cached listing is optimistic UI, not proof that this directory
		// still exists. Reverse commands require a fresh successful read.
		if _, reverified := state.prepareSFTPReverify(view, directory, false); reverified {
			view.forgetListings()
		}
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

func (state *State) terminalDirectorySession(view *sftpView) (session *Session, local bool, ok bool) {
	if view == nil || view.container || view.detached != nil {
		return nil, false, false
	}
	session, ok = state.sftpSession(view)
	if !ok || session.term == nil || session.containerCommand != "" {
		return nil, false, false
	}
	if view.local {
		if !view.localOnly || !session.isLocal() {
			return nil, false, false
		}
		return session, true, true
	}
	if view.localOnly || !session.hasServer() {
		return nil, false, false
	}
	return session, false, true
}

// localTerminalDirectoryArgument names a file-panel folder for its local shell.
// WSL drive paths are translated by the shell integration when it changes
// directory, so they can follow the active distribution's mount layout.
func localTerminalDirectoryArgument(session *Session, directory string) (string, bool) {
	if distro := session.wslDistro(); distro != "" {
		argument := localshell.WSLDirectoryArgument(directory, distro)
		return argument, argument != ""
	}
	if !validLocalDirectory(directory) {
		return "", false
	}
	clean := filepath.Clean(directory)
	return clean, validSyncDirectory(clean)
}

func (state *State) prepareTerminalDirectory(view *sftpView, directory string, locate, shellStays bool) {
	view.terminalPath, view.terminalSyncSkipped, view.terminalLocate = "", false, false
	session, local, ok := state.terminalDirectorySession(view)
	if !ok {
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
	// Only remote shells have a fallback for unmarked prompts. Local
	// commands require the same integrated idle prompt as automatic sync.
	if locate && !local {
		ready = state.terminalLocateReady(session)
	}
	var target string
	var pathOK bool
	if local {
		_, pathOK = localTerminalDirectoryArgument(session, directory)
		target = filepath.Clean(directory)
	} else {
		pathOK = validSyncDirectory(directory)
		target = path.Clean(directory)
	}
	if !pathOK || !ready {
		view.terminalSyncSkipped = true
		return
	}
	view.terminalPath, view.terminalPromptVersion = target, t.promptVersion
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
	`^(?:\([^\r\n()]+\)[ \t]+)*(?:(?:[^\s@]+@[^\s:]+:[^\r\n#$]*|\[[^\s@\[\]]+@[^\s\[\]:]+(?:(?:[ \t]+|:)[^\r\n\[\]#$]*)?\][ \t]?|[A-Za-z][A-Za-z0-9._-]*:(?:~(?:/[^\s:#$]+)*|/(?:[^/\s:#$][^\s:#$]*)?)[ \t]?|(?:ba|z|da|k)?sh(?:-[0-9.]+)?)?[#$]|(?:[^\s@]+@[^\s:]+[ \t]+[^\s#$%]+[ \t]+|[A-Za-z][A-Za-z0-9._-]*)[%#])[ \t]*$`)

func (state *State) terminalLocateReady(session *Session) bool {
	return state.terminalLocateAllowed(session) && (!session.term.promptDirty || session.term.execQuiet(false))
}

// Check the prompt separately from the quiet interval so an early click
// can wait for time, never for a different edit or a missing echo.
func (state *State) terminalLocateAllowed(session *Session) bool {
	if !session.hasServer() {
		return false
	}
	if state.terminalDirectoryReady(session) {
		return true
	}
	t := session.term
	if session.containerCommand != "" || session.phase != sshconn.PhaseConnected ||
		t == nil || t.shell == nil || t.ended ||
		t.exec != nil || t.pasteQueue.active || t.transferHoldsInput || session.transferBusy() || t.injection.holding() || len(t.rx) != 0 ||
		t.screen.Modes().AltScreen || t.scrolledBack() || t.screen.KeyboardFlags() != 0 || t.screen.Modes().Win32Input ||
		session.host.System == sshconn.SystemWindows {
		return false
	}
	if kind := t.shellKind(); kind != shellkind.Unknown && kind != shellkind.POSIX {
		return false
	}
	// An explicit retry can use the same integrated prompt after the shell
	// echoed an erase. Automatic following still needs a fresh prompt.
	if t.folderIntegrationSeen || t.commandReporting {
		return t.promptDirty && t.commandReporting && !t.injection.sharedToken && !t.preedit.Composing &&
			t.inputGuard.active && t.inputGuard.eraseRequested && t.inputGuard.pendingEcho == 0 &&
			t.execEditedAtPrompt && t.execRowEchoed && t.submittedLines == 0 &&
			t.erasedPromptRestored() && !t.screen.InputContinuesBelow()
	}
	// Input without a subsequent remote echo must not reuse the old prompt.
	if t.promptDirty || t.screen.Version() <= t.inputScreenVersion {
		return false
	}
	cursor := t.screen.Cursor()
	prompt, ok := t.screen.AppendCellText(nil, cursor.Y, 0, cursor.X)
	return ok && strings.TrimSpace(t.screen.RowText(cursor.Y)) == strings.TrimSpace(string(prompt)) &&
		familiarShellPrompt.Match(prompt)
}

func (t *terminal) erasedPromptRestored() bool {
	if t.execUnsettled || t.initializing() || t.commandActive || t.execPendingText {
		return false
	}
	if t.inputGuard.promptRow == "" {
		return !t.execInputPending && t.screen.InputEmpty() && t.screenAtKnownPrompt()
	}
	// A right prompt keeps the general input check pending. Only an
	// explicit Locate with a matching echo may use the saved row instead.
	before, full, ok := t.screen.LiveCursorRow()
	return ok && t.folderIntegrationSeen && t.promptReturned && strings.TrimSpace(before) != "" &&
		full == t.inputGuard.promptRow && before == t.inputGuard.promptLeft &&
		!cmdhistory.PasswordPrompt(full) && t.screen.AtInputStart()
}

// terminalDirectoryForLocate returns the live directory reported by the
// terminal paired with view, independent of whether automatic following is on.
func (state *State) terminalDirectoryForLocate(session *Session, view *sftpView) (string, bool) {
	if session == nil || session.term == nil || session.containerCommand != "" || view == nil || view.detached != nil {
		return "", false
	}
	if view.localOnly {
		if !session.isLocal() {
			return "", false
		}
		if cwd := session.term.reportedDirectory; cwd.Path != "" && localDirectoryHost(cwd.Host) && validLocalDirectory(cwd.Path) {
			return filepath.Clean(cwd.Path), true
		}
		if cwd, ok := session.term.screen.WorkingDirectory(); ok && localDirectoryHost(cwd.Host) && validLocalDirectory(cwd.Path) {
			return filepath.Clean(cwd.Path), true
		}
		return "", false
	}
	if !session.hasServer() || session.phase != sshconn.PhaseConnected {
		return "", false
	}
	if dir := session.term.reportedDirectory.Path; validSyncDirectory(dir) {
		return path.Clean(dir), true
	}
	if !session.term.folderIntegrationSeen || session.term.promptStarted {
		if cwd, ok := session.term.screen.WorkingDirectory(); ok && validSyncDirectory(cwd.Path) {
			return path.Clean(cwd.Path), true
		}
	}
	return "", false
}

// canLocateSFTPFromTerminal reports whether the docked file panel can jump to
// the paired terminal's current working directory right now.
func (state *State) canLocateSFTPFromTerminal(view *sftpView) bool {
	if view == nil || view.detached != nil || view.dialog != sftpDialogNone || view.dropping {
		return false
	}
	session, ok := state.sftpSession(view)
	if !ok {
		return false
	}
	if view.container {
		// A view inside a container follows the terminal only when the terminal
		// runs in that same container; entering a container stays the user's
		// choice.
		location := sessionContainerLocation(session, view)
		if location == nil || view.worker == nil || view.busy {
			return false
		}
		_, ok := state.containerTerminalDirectory(session, location)
		return ok
	}
	if view.localOnly {
		if view.localBusy {
			return false
		}
	} else if view.local || view.worker == nil || view.busy {
		return false
	}
	_, ok = state.terminalDirectoryForLocate(session, view)
	return ok
}

// locateSFTPFromTerminal moves the docked file panel to the paired terminal's
// current directory on demand, even when automatic following is turned off.
func (state *State) locateSFTPFromTerminal(view *sftpView) {
	if !state.canLocateSFTPFromTerminal(view) {
		return
	}
	session, ok := state.sftpSession(view)
	if !ok {
		return
	}
	var dir string
	if view.container {
		location := sessionContainerLocation(session, view)
		dir, ok = state.containerTerminalDirectory(session, location)
		if !ok {
			return
		}
	} else if dir, ok = state.terminalDirectoryForLocate(session, view); !ok {
		return
	}
	if view.localOnly {
		if sameLocalFolder(view.lfolder.path, dir) {
			_ = state.refreshLocalDirectory(view)
			return
		}
		_ = state.listLocalNavigation(view, dir, sftpNavigationManual, 0, false, false)
		return
	}
	if path.Clean(view.path) == dir {
		view.forgetListings()
		state.refreshSFTPDirectory(view, dir)
		return
	}
	nav := state.beginSFTPNavigation(view, false, dir, sftpNavigationManual, 0)
	state.openSFTPDirectoryNavigation(view, dir, nav)
}

// The toolbar targets the displayed folder, never a selected child or a
// path draft. A fresh read validates even a previously cached path.
func (state *State) canLocateSFTPTerminal(view *sftpView) bool {
	session, local, ok := state.terminalDirectorySession(view)
	if !ok || session.phase != sshconn.PhaseConnected || session.term.shell == nil || session.term.ended || view.busy {
		return false
	}
	if local {
		if view.localBusy || view.lfolder.navigation.id != 0 || view.dropping || view.dialog != sftpDialogNone {
			return false
		}
		if kind := session.term.shellKind(); kind != shellkind.Unknown && kind != shellkind.POSIX {
			return false
		}
		_, valid := localTerminalDirectoryArgument(session, view.lfolder.path)
		return valid
	}
	return view.worker != nil && session.host.System != sshconn.SystemWindows && validSyncDirectory(view.path)
}

func (state *State) locateSFTPTerminal(view *sftpView) {
	if !state.canLocateSFTPTerminal(view) {
		return
	}
	state.prepareTerminalDirectory(view, view.active().path, true, false)
	if view.terminalPath == "" {
		view.terminalSyncSkipped = false
		if view.local || !state.waitForErasedLocate(view) {
			view.status = sftpStatus{text: state.messages.Tools.FilesLocateTerminalSkipped}
		}
		return
	}
	nav := state.beginSFTPNavigation(view, view.local, view.terminalPath, sftpNavigationPassive, 0)
	if view.local {
		_ = state.readLocalNavigation(view, nav, true)
		return
	}
	state.queueSFTPListing(view, view.terminalPath, nav)
	if !view.busy {
		view.terminalPath, view.terminalLocate = "", false
		view.status = sftpStatus{text: state.messages.Tools.FilesLocateTerminalSkipped}
	}
}

// A click just after an acknowledged erase need only wait out the quiet
// interval. Recheck the same edit and folder before starting the fresh read.
func (state *State) waitForErasedLocate(view *sftpView) bool {
	session, ok := state.sftpSession(view)
	if !ok || state.options.PostAfter == nil || !state.terminalLocateAllowed(session) {
		return false
	}
	t := session.term
	wait := max(t.lastShellOutput, t.idleLastInput) + aiPromptQuiet - t.recordingNow()
	if !t.promptDirty || wait <= 0 {
		return false
	}
	// The web host truncates timers to whole milliseconds. Never wake
	// just before the quiet deadline and discard the click.
	wait = (wait + time.Millisecond - 1).Truncate(time.Millisecond)
	prompt, screen := t.promptVersion, t.screen.Version()
	dir, nav, worker := view.path, view.navigationID, view.worker
	state.options.PostAfter(wait, func() {
		if state.callbacksClosed.Load() || state.appAccessBlocked() || state.modalBlocksPanel() ||
			state.activeSection != sectionTerminal || !state.filesPanelShown() {
			return
		}
		current, ok := state.sftpSession(view)
		if !ok || current.ID != state.activeSessionID || current.term != t ||
			view.path != dir || view.navigationID != nav || view.worker != worker ||
			view.dialogOpen() || !state.canRefreshDockedSFTPView(current, view) {
			return
		}
		if t.takeOutput != nil {
			t.takeOutput()
		}
		if t.promptVersion == prompt && t.screen.Version() == screen && t.execQuiet(false) {
			state.locateSFTPTerminal(view)
		}
	})
	return true
}

func (state *State) terminalDirectoryReady(session *Session) bool {
	if session == nil || (!session.hasServer() && !session.isLocal()) || session.containerCommand != "" || session.phase != sshconn.PhaseConnected {
		return false
	}
	t := session.term
	if t == nil || t.shell == nil || t.ended || !t.promptReady || t.promptDirty || t.exec != nil ||
		t.pasteQueue.active || t.screen.Modes().AltScreen || session.transferBusy() {
		return false
	}
	if kind := t.shellKind(); kind != shellkind.Unknown && kind != shellkind.POSIX {
		return false
	}
	return true
}

// The successful listing is the commit point. A failed/obsolete listing must
// never cause a cd, and typing or a new prompt while I/O ran invalidates it.
func (state *State) syncTerminalDirectory(view *sftpView) {
	if view.terminalSyncSkipped {
		view.terminalSyncSkipped = false
		if state.sftpTerminalFollow {
			view.status = sftpStatus{text: state.terminalFollowSkippedText(view)}
		}
	}
	if view.terminalPath == "" {
		return
	}
	if view.local {
		if !view.localOnly || !sameLocalFolder(view.lfolder.path, view.terminalPath) {
			return
		}
	} else if path.Clean(view.path) != view.terminalPath {
		return
	}
	directory, version, locate := view.terminalPath, view.terminalPromptVersion, view.terminalLocate
	view.terminalPath, view.terminalLocate = "", false
	if !state.sftpTerminalFollow && !locate {
		return
	}
	session, local, ok := state.terminalDirectorySession(view)
	if !ok {
		return
	}
	if session.term.takeOutput != nil {
		session.term.takeOutput()
	}
	var command string
	var pathOK bool
	ready := state.terminalDirectoryReady(session)
	if local {
		var target string
		target, pathOK = localTerminalDirectoryArgument(session, directory)
		command = "builtin cd -- " + shellQuote(target) + "\r"
		if pathOK && !path.IsAbs(target) {
			ready = ready && session.term.folderIntegrationSeen
			command = "__motty_wsl_cd " + shellQuote(target) + "\r"
		}
	} else {
		argument := view.displayFilename(directory)
		raw, encodeErr := charset.EncodeFilename(argument, view.filenameEncoding)
		pathOK = encodeErr == nil && raw == directory
		command = "builtin cd -- " + shellQuote(argument) + "\r"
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
	if !ready || !pathOK || session.term.promptVersion != version || session.term.transferHoldsInput ||
		!session.term.sendInput([]byte(command), false, true) {
		view.status = sftpStatus{text: state.terminalFollowSkippedText(view)}
		if locate {
			view.status = sftpStatus{text: state.messages.Tools.FilesLocateTerminalSkipped}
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
	if !session.canBrowseFiles() {
		t.followPath = ""
		return
	}
	if session.containerCommand != "" {
		if t.followPath != "" && !state.sftpFollowOff {
			state.followContainerTerminalDirectory(session, t.followPath)
		}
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
	var wsTab *sftpPaneTab
	if w := state.sftpWorkspace; w != nil && !w.closed {
		wsTab, _ = w.findOpenTabForSession(session)
	}
	dockedCanRefresh := refresh && state.canRefreshDockedSFTPView(session, docked)
	windowCanRefresh := refresh && wsTab.canRefreshRemoteTab()
	dockedPrevPath, windowPrevPath := "", ""
	if dockedCanRefresh {
		dockedPrevPath = docked.path
	}
	if windowCanRefresh {
		windowPrevPath = wsTab.view.path
	}
	if t.followPath != "" {
		if state.sftpFollowOff {
			t.followPath = ""
		} else if state.followSFTPViews(session, t.followPath) {
			t.followPath = ""
		}
	}
	if dockedCanRefresh && state.canRefreshDockedSFTPView(session, docked) && docked.path == dockedPrevPath {
		docked.forgetListings()
		state.refreshSFTPDirectory(docked, docked.path)
	}
	if windowCanRefresh && wsTab.canRefreshRemoteTab() && wsTab.view.path == windowPrevPath {
		wsTab.view.forgetListings()
		state.refreshSFTPDirectory(wsTab.view, wsTab.view.path)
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
	if view == nil || view.detached != nil || view.lfolder.path == "" || view.busy || view.localBusy || view.dropping || view.lfolder.navigation.id != 0 {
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

func (tab *sftpPaneTab) canRefreshRemoteTab() bool {
	if tab == nil || tab.closed || tab.isLocal() || !tab.connected() || tab.view == nil || tab.view.worker == nil || tab.view.path == "" {
		return false
	}
	w := tab.owner
	return w != nil && !w.closed && !tab.view.busy && !tab.view.dropping && !w.localListBlocked() && w.browse.pending == nil &&
		!w.drag.armed && !w.drag.active && !w.foreign.active &&
		!tab.view.pathEditing
}

func (state *State) followSFTPViews(session *Session, directory string) bool {
	seq := uint64(0)
	if session.term != nil {
		seq = session.term.followSeq
	}
	followed := false
	pending := false
	if view := session.files; view != nil && view.detached == nil && !view.container {
		if state.followSFTPView(session, view, directory, seq) {
			followed = true
		} else {
			pending = true
		}
	}
	if w := state.sftpWorkspace; w != nil && !w.closed {
		if tab, _ := w.findOpenTabForSession(session); tab != nil && !tab.isLocal() && tab.view != nil {
			if state.followSFTPView(session, tab.view, directory, seq) {
				followed = true
			} else {
				pending = true
			}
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
	if view == nil || view.container || view.worker == nil || (view.detached == nil && view.local) {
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
		if window := view.detached; window != nil && view.paneTab != nil {
			window.startBrowseNavigationForTab(view.paneTab, directory, sftpNavigationPassive, 0)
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
	if view.dialog != sftpDialogNone || view.pathEditing || view.lfolder.pathEditing || view.bookmarksOpen ||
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
	return window.listBlocked()
}

// followLocalTerminalDirectory moves a local terminal's panel to the folder its
// shell reported, once, unless the panel is in the middle of something else.
func (state *State) followLocalTerminalDirectory(session *Session, view *sftpView) {
	t := session.term
	if view == nil || !view.localOnly || view.detached != nil || view.busy ||
		view.dialog != sftpDialogNone || view.pathEditing || view.dropping {
		return
	}
	if state.sftpPathInput && view.pathField.path == view.lfolder.path && view.pathField.editor.String() != view.lfolder.path {
		return
	}
	directory := t.followPath
	t.followPath = ""
	if filepath.Clean(view.lfolder.path) != filepath.Clean(directory) {
		_ = state.listLocal(view, directory)
		return
	}
	// The terminal came back to the folder on show while a listing of another
	// folder is still pending; reread this folder so the stale answer cannot
	// land after the terminal has left it.
	if view.lfolder.navigation.id != 0 && filepath.Clean(view.lfolder.navigation.path) != filepath.Clean(directory) {
		_ = state.refreshLocalDirectory(view)
	}
}
