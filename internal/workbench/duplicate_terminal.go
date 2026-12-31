package workbench

import (
	"errors"

	"github.com/vivaui/viva/gfx"
	"golang.org/x/crypto/ssh"
	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"
)

// hasTerminalSource reports whether a session identifies a terminal, including default WSL.
func hasTerminalSource(session *Session) bool {
	return session != nil && session.term != nil && (session.host.Address != "" || session.host.isWSL() || session.host.isLocalShell())
}

// duplicateTerminal 在新标签页中复制聚焦的终端。
func (state *State) duplicateTerminal(target gfx.ID) gfx.EventResult {
	return state.duplicateTerminalSession(state.focusedShortcutTerminal(target))
}

// duplicateTerminalRestriction checks the source without opening another tab.
func duplicateTerminalRestriction(state *State, session *Session) string {
	m := state.messages
	var reason string
	switch {
	// A multiplexer tab runs on the host itself: its copy is a plain shell
	// there, on the same connection, as a split of it is. A command or
	// container tab has no such shell to copy.
	case session.containerCommand != "" && !session.commandSeesHostFiles:
		reason = m.ConnDuplicateCommandUnsupported
	case session.host.bootTerminal() && !session.isLocal():
		reason = m.ConnDuplicateBootUnsupported
	case !session.isLocal() && !session.host.isSSH():
		reason = m.ConnDuplicateUnsupported
	}
	return reason
}

// duplicateTerminalSession opens a tab next to the source without a second SSH login.
func (state *State) duplicateTerminalSession(session *Session) gfx.EventResult {
	if !hasTerminalSource(session) {
		return gfx.EventResult{}
	}
	workspace, _, ok := state.deck.PaneForSession(layoutcore.SessionID(session.ID))
	if !ok {
		return gfx.EventResult{}
	}
	result := gfx.EventResult{Handled: true, Repaint: true}
	reason := duplicateTerminalRestriction(state, session)
	if reason != "" {
		state.showActionError(state.messages.ShortcutDuplicateTerminal, reason)
		return result
	}
	if copySessionToTab(state, workspace, session, true, nil) != nil {
		result.Focus = state.activeTerminalFocusHit()
	}
	return result
}

// closeFailedDuplicate cleans up a failed copy and restores focus if it was still active.
func closeFailedDuplicate(state *State, session *Session, ended bool) {
	id, previous, err := session.ID, session.duplicateReturnWorkspace, session.err
	// Detach before endSession so it cannot replace a refusal with "no session".
	request := session.mcpDuplicate
	session.mcpDuplicate = nil
	workspace, pane, ok := state.deck.PaneForSession(layoutcore.SessionID(id))
	restore := ok && state.activeSection == sectionTerminal && state.deck.ActiveWorkspace() == workspace && state.deck.ActivePane(workspace) == pane
	// Close a failed in-workspace copy in the background. Otherwise the
	// deck focuses its right neighbor, which can be an unrelated host.
	if restore && session.duplicateReturnSession != 0 {
		if owner, source, found := state.deck.PaneForSession(layoutcore.SessionID(session.duplicateReturnSession)); found && owner == previous {
			state.activatePane(owner, source)
		}
	}
	if ok && state.deck.Locked(workspace) && len(state.deck.Panes(workspace, nil)) == 1 {
		// Respect a tab the user locked while the shell was opening.
		state.disconnect(session)
		session.conn = nil
		session.duplicatePending = false
		session.splitFrom = 0
		session.duplicateReturnWorkspace = 0
		session.duplicateReturnSession = 0
	} else if ended {
		state.closeEndedSession(id)
	} else {
		state.closeSession(id)
	}
	if restore && previous != 0 {
		state.activateWorkspace(previous)
	}
	if request == nil {
		reportDuplicateFailure(state, err)
		return
	}
	// Do not expose arbitrary server-supplied text to the MCP client.
	var refused *ssh.OpenChannelError
	switch {
	case errors.As(err, &refused):
		request.report(errors.New("the SSH server refused another terminal on this connection"))
	case errors.Is(err, errSharedShellOpenTimeout):
		request.report(errSharedShellOpenTimeout)
	default:
		request.report(errors.New("could not open another SSH terminal on the source connection"))
	}
}

// reportDuplicateFailure distinguishes a refused SSH channel from other errors.
func reportDuplicateFailure(state *State, err error) {
	m := state.messages
	detail := m.ConnShareUnavailable
	var refused *ssh.OpenChannelError
	if errors.As(err, &refused) {
		detail = m.ConnDuplicateRefused
	} else if err != nil && !errors.Is(err, sshconn.ErrNotShareable) {
		state.showActionFailure(m.ShortcutDuplicateTerminal, err, m.ConnDuplicateFailed)
		return
	}
	state.showActionError(m.ShortcutDuplicateTerminal, detail)
}

// focusedShortcutTerminal 解析快捷键的终端焦点，排除其他页面和工作区。
func (state *State) focusedShortcutTerminal(target gfx.ID) *Session {
	if state.activeSection != sectionTerminal {
		return nil
	}
	if _, local, embedded := state.decodePaneHit(target); embedded {
		target = local
	}
	session := state.terminalSession(target)
	if session == nil {
		session = state.terminalPageSession(target)
	}
	// 原生快捷键没有目标标识时，使用当前选中的终端。
	if session == nil && target.IsZero() {
		session, _ = state.sessionByIDPointer(state.activeSessionID)
	}
	if !hasTerminalSource(session) {
		return nil
	}
	workspaceID, _, ok := state.deck.PaneForSession(layoutcore.SessionID(session.ID))
	if !ok || workspaceID != state.deck.ActiveWorkspace() {
		return nil
	}
	return session
}
