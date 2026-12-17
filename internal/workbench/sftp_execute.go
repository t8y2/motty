package workbench

import (
	"path"
	"slices"
	"strings"

	"motty/internal/cmdhistory"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

// pendingSFTPExecute holds a one-shot command queued for a newly opened
// terminal session. It is cleared immediately before it is sent (and on
// disconnect or reconnect) so a reconnect never replays it.
type pendingSFTPExecute struct {
	wire []byte
	text []byte
}

func sftpScriptInterpreter(name string) (string, bool) {
	switch strings.ToLower(path.Ext(name)) {
	case ".sh":
		return "sh", true
	case ".bash":
		return "bash", true
	case ".zsh":
		return "zsh", true
	case ".ksh":
		return "ksh", true
	case ".py":
		return "python3", true
	case ".pl":
		return "perl", true
	case ".rb":
		return "ruby", true
	default:
		return "", false
	}
}

func sftpEntryHasExecBit(entry sftpclient.Entry) bool {
	if entry.IsLink() {
		// Never treat the symlink's own mode bits (typically 0777) as the
		// target's execute permission.
		return entry.LinkMode != 0 && entry.LinkMode.IsRegular() && entry.LinkMode&0o111 != 0
	}
	return entry.Mode.IsRegular() && entry.Mode&0o111 != 0
}

func sftpEntryInterpreter(entry sftpclient.Entry) (string, bool) {
	if interpreter, ok := sftpScriptInterpreter(entry.Name); ok {
		return interpreter, true
	}
	if entry.IsLink() && entry.LinkTarget != "" {
		return sftpScriptInterpreter(path.Base(entry.LinkTarget))
	}
	return "", false
}

// sftpEntryExecutable reports whether a remote SFTP entry can be executed from
// the right-click menu on a POSIX SSH host (either the target file has an
// execute permission bit set, or it has a recognized script extension such as .sh).
func sftpEntryExecutable(session *Session, entry sftpclient.Entry) bool {
	if session == nil || !session.hasServer() || session.host.Protocol != protocolSSH ||
		session.host.isWSL() || session.host.System == sshconn.SystemWindows {
		return false
	}
	if entry.Name == "" || entry.IsDir() || entry.LinkBroken || entry.LinkDir {
		return false
	}
	if entry.IsLink() {
		if entry.LinkMode == 0 && entry.LinkTarget == "" {
			return false
		}
		if entry.LinkMode != 0 && !entry.LinkMode.IsRegular() {
			return false
		}
		if sftpEntryHasExecBit(entry) {
			return true
		}
		_, ok := sftpEntryInterpreter(entry)
		return ok
	}
	if !entry.Mode.IsRegular() {
		return false
	}
	if sftpEntryHasExecBit(entry) {
		return true
	}
	_, ok := sftpScriptInterpreter(entry.Name)
	return ok
}

// sftpExecuteCommand builds the POSIX shell command that changes into directory
// and runs entry. Files with an execute bit run directly via "./name"; scripts
// without an execute bit run through their matching interpreter.
func sftpExecuteCommand(directory string, entry sftpclient.Entry) string {
	dir := path.Clean(directory)
	if dir == "" || dir == "." {
		dir = "/"
	}
	target := "./" + entry.Name
	if sftpEntryHasExecBit(entry) {
		return "cd -- " + shellQuote(dir) + " && " + shellQuote(target)
	}
	if interpreter, ok := sftpEntryInterpreter(entry); ok {
		return "cd -- " + shellQuote(dir) + " && " + interpreter + " -- " + shellQuote(target)
	}
	return "cd -- " + shellQuote(dir) + " && " + shellQuote(target)
}

func hasASCIIControlByte(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func buildSFTPExecutePayload(view *sftpView, entry sftpclient.Entry) (pendingSFTPExecute, bool) {
	if view == nil || !path.IsAbs(view.path) || hasASCIIControlByte(view.path) {
		return pendingSFTPExecute{}, false
	}
	if entry.Name == "" || entry.Name == "." || entry.Name == ".." ||
		strings.ContainsRune(entry.Name, '/') || hasASCIIControlByte(entry.Name) {
		return pendingSFTPExecute{}, false
	}
	rawDir := path.Clean(view.path)
	wireCmd := sftpExecuteCommand(rawDir, entry)
	dispDir := path.Clean(view.displayFilename(rawDir))
	dispEntry := entry
	dispEntry.Name = view.displayFilename(entry.Name)
	textCmd := sftpExecuteCommand(dispDir, dispEntry)
	return pendingSFTPExecute{
		wire: []byte(wireCmd + "\r"),
		text: []byte(textCmd + "\r"),
	}, true
}

// terminalExecuteReady reports whether session is an idle POSIX host shell
// ready to accept a shell command line without interfering with running
// programs, password prompts, alt-screen applications, or dirty input lines.
func (state *State) terminalExecuteReady(session *Session) bool {
	if session == nil || !session.hasServer() || session.host.Protocol != protocolSSH ||
		session.host.isWSL() || session.host.System == sshconn.SystemWindows ||
		session.containerCommand != "" || session.muxName != "" ||
		session.phase != sshconn.PhaseConnected {
		return false
	}
	t := session.term
	if t == nil || t.shell == nil || t.ended || t.transferHoldsInput || t.injection.holding() ||
		t.login.hasPendingOrRunningLogin() || t.login.line != "" {
		return false
	}
	if t.screen != nil && cmdhistory.PasswordPrompt(strings.TrimSpace(t.screen.RowText(t.screen.Cursor().Y))) {
		return false
	}
	return state.terminalLocateReady(session)
}

func isHostExecuteShell(s *Session) bool {
	return s != nil && s.phase == sshconn.PhaseConnected && s.hasServer() &&
		s.host.Protocol == protocolSSH && !s.host.isWSL() && s.host.System != sshconn.SystemWindows &&
		s.containerCommand == "" && s.muxName == "" &&
		s.term != nil && s.term.shell != nil && !s.term.ended
}

func sameDialedSFTPRoute(a, b *Session) bool {
	return a != nil && b != nil &&
		a.Address != "" && a.Address == b.Address &&
		a.jumpPath == b.jumpPath && a.proxyRoute == b.proxyRoute &&
		slices.EqualFunc(a.jumpPolicies, b.jumpPolicies, jumpPolicy.equal)
}

// matchTerminalSessionForSFTPTab locates an existing host shell running on the
// same server and route as tab. It prefers the tab's source session, then an
// exact shared connection, and finally another host shell with the exact same
// dialed address, jump chain, and proxy route (excluding container and mux
// sessions). If matching sessions exist but none is idle, busy is true.
func (state *State) matchTerminalSessionForSFTPTab(tab *sftpPaneTab, drain bool) (idle *Session, busy bool) {
	if tab == nil {
		return nil, false
	}
	sawBusy := false
	check := func(s *Session) bool {
		if !isHostExecuteShell(s) {
			return false
		}
		if drain && s.term.takeOutput != nil {
			s.term.takeOutput()
		}
		if state.terminalExecuteReady(s) {
			idle = s
			return true
		}
		sawBusy = true
		return false
	}

	if tab.sourceSessionID != 0 {
		if src, ok := state.sessionByIDPointer(tab.sourceSessionID); ok && isHostExecuteShell(src) {
			if (tab.sourceConn != nil && src.conn == tab.sourceConn) || sameDialedSFTPRoute(&tab.session, src) {
				if check(src) {
					return idle, false
				}
			}
		}
	}

	tabConn := tab.session.conn
	if tabConn == nil {
		tabConn = tab.boundConn
	}
	if tabConn != nil {
		for i := range state.sessions {
			s := &state.sessions[i]
			if s.ID == tab.sourceSessionID {
				continue
			}
			if s.conn == tabConn && check(s) {
				return idle, false
			}
		}
	}

	for i := range state.sessions {
		s := &state.sessions[i]
		if s.ID == tab.sourceSessionID || (tabConn != nil && s.conn == tabConn) {
			continue
		}
		if sameDialedSFTPRoute(&tab.session, s) && check(s) {
			return idle, false
		}
	}

	return nil, sawBusy
}

func (state *State) canExecuteRemoteSFTP(session *Session, view *sftpView) bool {
	if session == nil || view == nil || view.local || view.container || view.path == "" {
		return false
	}
	if view.detached != nil && view.paneTab != nil {
		if !view.paneTab.connected() {
			return false
		}
		idle, sawBusy := state.matchTerminalSessionForSFTPTab(view.paneTab, false)
		return idle != nil || !sawBusy
	}
	return state.terminalExecuteReady(session)
}

func (state *State) sendEncodedExecuteCommand(session *Session, cmd pendingSFTPExecute, promptVersion, screenVersion uint64) bool {
	if session == nil || session.term == nil || len(cmd.wire) == 0 {
		return false
	}
	t := session.term
	if !state.terminalExecuteReady(session) || t.promptVersion != promptVersion || t.screen.Version() != screenVersion {
		return false
	}
	return t.deliverLogicalInput(injectionInput{
		bytes:   cmd.wire,
		logical: cmd.text,
		typing:  true,
		encoded: true,
	}, false)
}

// runPendingSFTPExecute delivers a one-shot SFTP Execute command once a newly
// opened terminal session reaches its first idle shell prompt.
func (state *State) runPendingSFTPExecute(session *Session) {
	if session == nil || len(session.pendingExecute.wire) == 0 {
		return
	}
	if session.phase == sshconn.PhaseFailed || session.phase == sshconn.PhaseClosed ||
		(session.term != nil && session.term.ended) {
		session.pendingExecute = pendingSFTPExecute{}
		return
	}
	if session.term == nil {
		return
	}
	if session.term.takeOutput != nil {
		session.term.takeOutput()
	}
	if !state.terminalExecuteReady(session) {
		return
	}
	promptVersion := session.term.promptVersion
	screenVersion := session.term.screen.Version()
	cmd := session.pendingExecute
	session.pendingExecute = pendingSFTPExecute{}
	_ = state.sendEncodedExecuteCommand(session, cmd, promptVersion, screenVersion)
}

// executeRemoteSFTP runs the currently selected remote executable or script in
// the corresponding SSH terminal, switching focus to that terminal so the user
// can watch live output and interact with it.
func (state *State) executeRemoteSFTP(session *Session, view *sftpView) {
	if session == nil || view == nil || view.local || view.path == "" {
		return
	}
	if view.containerReadOnly() && !view.readOnlyGrant {
		state.beginContainerWrite(view, func(allowOnce bool) {
			state.executeRemoteSFTPNow(session, view)
		})
		return
	}
	state.executeRemoteSFTPNow(session, view)
}

func (state *State) executeRemoteSFTPNow(session *Session, view *sftpView) {
	entry, ok := state.selectedSFTPEntry(view)
	if !ok || !sftpEntryExecutable(session, entry) {
		return
	}
	payload, ok := buildSFTPExecutePayload(view, entry)
	if !ok {
		return
	}

	if view.detached != nil && view.paneTab != nil {
		idle, sawBusy := state.matchTerminalSessionForSFTPTab(view.paneTab, true)
		if idle != nil {
			promptVersion := idle.term.promptVersion
			screenVersion := idle.term.screen.Version()
			if state.sendEncodedExecuteCommand(idle, payload, promptVersion, screenVersion) {
				state.focusTerminalAfterPathDrop(idle)
				return
			}
			sawBusy = true
		}
		if sawBusy {
			view.status = state.messages.SFTPExecuteTerminalBusy
			return
		}
		hostCopy := view.paneTab.session.host
		created := state.createHostSession(hostCopy, state.sessionAddress(hostCopy))
		if created != nil {
			created.pendingExecute = payload
			state.runPendingSFTPExecute(created)
			state.focusTerminalAfterPathDrop(created)
		}
		return
	}

	if session.term != nil && session.term.takeOutput != nil {
		session.term.takeOutput()
	}
	if !state.terminalExecuteReady(session) {
		view.status = state.messages.SFTPExecuteTerminalBusy
		return
	}
	promptVersion := session.term.promptVersion
	screenVersion := session.term.screen.Version()
	if !state.sendEncodedExecuteCommand(session, payload, promptVersion, screenVersion) {
		view.status = state.messages.SFTPExecuteTerminalBusy
		return
	}
	state.focusTerminalAfterPathDrop(session)
}
