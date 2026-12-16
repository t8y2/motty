package workbench

import (
	"path"
	"strings"

	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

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

// sftpEntryExecutable reports whether a remote SFTP entry can be executed from
// the right-click menu on a POSIX SSH host (either it has an execute permission
// bit set, or it has a recognized script extension such as .sh).
func sftpEntryExecutable(session *Session, entry sftpclient.Entry) bool {
	if session == nil || !session.hasServer() || session.host.Protocol != protocolSSH ||
		session.host.isWSL() || session.host.System == sshconn.SystemWindows {
		return false
	}
	if entry.Name == "" || entry.IsDir() || entry.LinkBroken || entry.LinkDir {
		return false
	}
	if entry.Mode&0o111 != 0 {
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
	if entry.Mode&0o111 != 0 {
		return "cd -- " + shellQuote(dir) + " && " + shellQuote(target)
	}
	if interpreter, ok := sftpScriptInterpreter(entry.Name); ok {
		return "cd -- " + shellQuote(dir) + " && " + interpreter + " -- " + shellQuote(target)
	}
	return "cd -- " + shellQuote(dir) + " && " + shellQuote(target)
}

func (state *State) canExecuteRemoteSFTP(session *Session, view *sftpView) bool {
	if session == nil || view == nil || view.local || view.path == "" {
		return false
	}
	if view.detached != nil && view.paneTab != nil {
		return view.paneTab.connected()
	}
	return session.term != nil && session.term.shell != nil && !session.term.transferHoldsInput
}

func (state *State) findExecutableTerminalSession(tab *sftpPaneTab) *Session {
	if tab == nil {
		return nil
	}
	if tab.sourceSessionID != 0 {
		if src, ok := state.sessionByIDPointer(tab.sourceSessionID); ok &&
			src.phase == sshconn.PhaseConnected && src.term != nil && src.term.shell != nil && !src.term.transferHoldsInput {
			return src
		}
	}
	for i := range state.sessions {
		s := &state.sessions[i]
		if s.phase != sshconn.PhaseConnected || s.term == nil || s.term.shell == nil || s.term.transferHoldsInput {
			continue
		}
		if tab.hostID != 0 && s.HostID == tab.hostID {
			return s
		}
		if tab.session.host.CatalogID != "" && s.host.CatalogID == tab.session.host.CatalogID {
			return s
		}
		if tab.session.Address != "" && s.Address == tab.session.Address {
			return s
		}
	}
	return nil
}

// executeRemoteSFTP runs the currently selected remote executable or script in
// the corresponding SSH terminal, switching focus to that terminal so the user
// can watch live output and interact with it.
func (state *State) executeRemoteSFTP(session *Session, view *sftpView) {
	if session == nil || view == nil || view.local || view.path == "" {
		return
	}
	entry, ok := state.selectedSFTPEntry(view)
	if !ok || !sftpEntryExecutable(session, entry) {
		return
	}
	displayEntry := entry
	displayEntry.Name = view.displayFilename(entry.Name)
	command := sftpExecuteCommand(view.displayFilename(view.path), displayEntry)

	if view.detached != nil && view.paneTab != nil {
		if target := state.findExecutableTerminalSession(view.paneTab); target != nil {
			state.ActivatePane(target.ID)
			state.pendingFocus = state.activeTerminalFocusHit()
			target.term.sendInput([]byte(command+"\r"), true, true)
			if state.options.Invalidate != nil {
				state.options.Invalidate()
			}
			return
		}
		hostCopy := view.paneTab.session.host
		if strings.TrimSpace(hostCopy.LoginCommand) != "" {
			hostCopy.LoginCommand = strings.TrimSpace(hostCopy.LoginCommand) + "\n" + command
		} else {
			hostCopy.LoginCommand = command
		}
		state.createHostSession(hostCopy, state.sessionAddress(hostCopy))
		if state.options.Invalidate != nil {
			state.options.Invalidate()
		}
		return
	}

	if session.term == nil || session.term.shell == nil || session.term.transferHoldsInput {
		return
	}
	session.term.sendInput([]byte(command+"\r"), true, true)
	state.pendingFocus = state.activeTerminalFocusHit()
}
