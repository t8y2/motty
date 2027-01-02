package workbench

import (
	"fmt"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/sessionlog"
	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"
)

// The confirmation before a live session is reconnected or disconnected.
var (
	hitSessionLinkDismiss = tree.ID(tabMenuHits, "session-link-dismiss")
	hitSessionLinkClose   = tree.ID(tabMenuHits, "session-link-close")
	hitSessionLinkCancel  = tree.ID(tabMenuHits, "session-link-cancel")
	hitSessionLinkConfirm = tree.ID(tabMenuHits, "session-link-confirm")
)

// sessionLink is the action a confirmation is about: which session, and whether
// its connection is to be ended or made again.
type sessionLink struct {
	session    uint32
	sessions   []uint32 // a workspace-wide reconnect or disconnect
	disconnect bool
	// A host may have desktops in other windows. Their IDs are window-local,
	// and reconnecting a tab replaces the connection without changing its ID.
	rdpOwner *State
	rdpConn  Connection
	rdpTitle string
}

// canDisconnect reports whether a tab has a connection to end: a running
// session, which is what the menu cannot reconnect and a stuck program needs
// stopped without closing the tab.
func (state *State) canDisconnect(session *Session) bool {
	return session != nil && session.term != nil && !session.term.ended && session.phase == sshconn.PhaseConnected
}

// canReconnectLive reports whether a session that is still running can be
// connected again in its tab.
func (state *State) canReconnectLive(session *Session) bool {
	return state.canDisconnect(session) && session.containerCommand == ""
}

// askSessionLink confirms ending or restarting a live session.
func (state *State) askSessionLink(session *Session, disconnect bool) {
	state.sessionLink = sessionLink{session: session.ID, disconnect: disconnect}
	if disconnect && session.dialedProtocol == protocolRDP {
		state.sessionLink.rdpOwner = state
		state.sessionLink.rdpConn = session.conn
		state.sessionLink.rdpTitle = session.Title
	}
	state.modal = modalSessionLink
}

// workspaceSessionIDs lists the sessions bound to one workspace, in pane order.
func (state *State) workspaceSessionIDs(workspaceID layoutcore.WorkspaceID) []uint32 {
	var ids []uint32
	var seen map[uint32]struct{}
	for _, pane := range state.deck.Panes(workspaceID, nil) {
		id := uint32(pane.SessionID)
		if id == 0 {
			continue
		}
		if _, ok := state.sessionByIDPointer(id); !ok {
			continue
		}
		if seen != nil {
			if _, ok := seen[id]; ok {
				continue
			}
		} else {
			seen = make(map[uint32]struct{}, 1)
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	return ids
}

// workspaceHasMultipleSessions reports whether a workspace has more than one
// session, the case where workspace-wide connection actions differ from the
// active pane's own.
func (state *State) workspaceHasMultipleSessions(workspaceID layoutcore.WorkspaceID) bool {
	first := uint32(0)
	for _, pane := range state.deck.Panes(workspaceID, nil) {
		id := uint32(pane.SessionID)
		if id == 0 {
			continue
		}
		if _, ok := state.sessionByIDPointer(id); !ok {
			continue
		}
		if first == 0 {
			first = id
		} else if id != first {
			return true
		}
	}
	return false
}

// workspaceLinkSessionIDs lists the sessions a workspace-wide reconnect or
// disconnect can act on.
func (state *State) workspaceLinkSessionIDs(workspaceID layoutcore.WorkspaceID, disconnect bool) []uint32 {
	var ids []uint32
	for _, id := range state.workspaceSessionIDs(workspaceID) {
		session, ok := state.sessionByIDPointer(id)
		if !ok {
			continue
		}
		if disconnect {
			if state.canDisconnect(session) {
				ids = append(ids, id)
			}
		} else if state.canReconnect(session) || state.canReconnectLive(session) {
			ids = append(ids, id)
		}
	}
	return ids
}

// askWorkspaceLink asks before a workspace-wide reconnect or disconnect, unless
// every reconnectable session is already down and reconnecting only dials it.
func (state *State) askWorkspaceLink(workspaceID layoutcore.WorkspaceID, disconnect bool) {
	ids := state.workspaceLinkSessionIDs(workspaceID, disconnect)
	if len(ids) == 0 {
		return
	}
	state.activateWorkspace(workspaceID)
	if !disconnect {
		live := false
		for _, id := range ids {
			if session, ok := state.sessionByIDPointer(id); ok && state.canReconnectLive(session) {
				live = true
				break
			}
		}
		if !live {
			for _, id := range ids {
				if session, ok := state.sessionByIDPointer(id); ok && state.canReconnect(session) {
					state.reconnect(session)
				}
			}
			state.save()
			return
		}
	}
	state.sessionLink = sessionLink{sessions: ids, disconnect: disconnect}
	state.modal = modalSessionLink
}

func (state *State) askRDPHostDisconnect(owner *State, session *Session) {
	if owner == nil || owner.closed || !owner.canDisconnect(session) || session.dialedProtocol != protocolRDP {
		return
	}
	if owner != state && (state.options.Group == nil || owner.options.Group != state.options.Group) {
		return
	}
	state.askSessionLink(session, true)
	state.sessionLink.rdpOwner = owner
	state.sessionLink.rdpTitle = sessionMentionName(session)
	if owner != state {
		state.sessionLink.rdpTitle = fmt.Sprintf(state.messages.RDPWindowSessionFmt, state.sessionLink.rdpTitle, owner.windowID)
	}
}

func (state *State) clickSessionLinkDialog(id gfx.ID) {
	switch id {
	case hitSessionLinkDismiss, hitSessionLinkClose, hitSessionLinkCancel:
		state.modal = modalNone
		state.sessionLink = sessionLink{}
	case hitSessionLinkConfirm:
		pending := state.sessionLink
		state.modal = modalNone
		state.sessionLink = sessionLink{}
		owner := state
		if pending.rdpOwner != nil {
			owner = pending.rdpOwner
			if owner.closed {
				return
			}
		}
		if len(pending.sessions) > 0 {
			for _, id := range pending.sessions {
				session, ok := owner.sessionByIDPointer(id)
				if !ok {
					continue
				}
				if pending.disconnect {
					if owner.canDisconnect(session) {
						owner.disconnect(session)
					}
				} else if owner.canReconnect(session) || owner.canReconnectLive(session) {
					owner.reconnect(session)
				}
			}
			owner.save()
			if owner != state {
				owner.invalidateWindow()
			}
			return
		}
		session, ok := owner.sessionByIDPointer(pending.session)
		if !ok || (pending.rdpOwner != nil && session.conn != pending.rdpConn) {
			return
		}
		if pending.disconnect {
			if owner.canDisconnect(session) {
				owner.disconnect(session)
			}
		} else if owner.canReconnectLive(session) {
			owner.reconnect(session)
		}
		owner.save()
		if owner != state {
			owner.invalidateWindow()
		}
	}
}

// sessionLinkKey makes Enter on the confirm button confirm.
func (state *State) sessionLinkKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if state.modal != modalSessionLink || event.Key != gfx.KeyEnter || event.Target != hitSessionLinkConfirm || event.Repeat {
		return gfx.EventResult{}, false
	}
	state.clickSessionLinkDialog(hitSessionLinkConfirm)
	return gfx.EventResult{Handled: true, Repaint: true}, true
}

// declareSessionLinkDialog declares the question before a tab's connection is
// ended or made again.
func (state *State) declareSessionLinkDialog() {
	messages := state.messages
	title, description, confirm := messages.ReconnectTitleFmt, messages.ReconnectDescription, messages.ReconnectConfirm
	if state.sessionLink.disconnect {
		title, description, confirm = messages.DisconnectTitleFmt, messages.DisconnectDescription, messages.DisconnectConfirm
	}
	if len(state.sessionLink.sessions) > 0 {
		if state.sessionLink.disconnect {
			title, description, confirm = messages.DisconnectAllTitle, messages.DisconnectAllDescription, messages.MenuDisconnectAll
		} else {
			title, description, confirm = messages.ReconnectAllTitle, messages.ReconnectAllDescription, messages.MenuReconnectAll
		}
	} else {
		name := ""
		if state.sessionLink.rdpOwner != nil {
			description = messages.RDPDisconnectDescription
			name = state.sessionLink.rdpTitle
		} else if session, ok := state.sessionByIDPointer(state.sessionLink.session); ok {
			name = session.Title
		}
		title = fmt.Sprintf(title, name)
	}
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), dialogViewport(), 520, description, 0)
	dialog := ui.Dialog(ui.DialogSpec{
		Title: title, Description: description, Width: 520, Height: height, Layer: dialogLayer,
		Scope: dialogScope, DismissID: hitSessionLinkDismiss, CloseID: hitSessionLinkClose, InitialFocusID: hitSessionLinkCancel,
	})
	dialog.Footer(func() {
		state.dialogActionFooter(components.ButtonAction{ID: hitSessionLinkCancel, Label: messages.Cancel, Variant: components.ButtonSecondary},
			components.ButtonAction{ID: hitSessionLinkConfirm, Label: confirm, Variant: components.ButtonDanger},
		)
	})
}

// disconnect ends a session's connection and what runs over it and leaves the
// tab open, as it is when the server hangs up: the screen stays, the light goes
// idle, and the tab can connect again.
func (state *State) disconnect(session *Session) {
	if session.term == nil {
		return
	}
	session.disconnected = true
	session.closeSSHBrowser()
	session.stopRemoteLogs()
	state.cancelReconnect(session)
	state.finishSessionLog(session, sessionlog.StatusEnded, sessionlog.ReasonUserClosed)
	state.stopSessionForwards(session.ID, true)
	state.stopSessionOnlyForwards(session, true)
	state.closeSFTP(session)
	state.stopRemoteStats(session)
	if state.remote.session == session.ID {
		state.stopAuxConnection(&state.remote.aux)
	}
	if session.conn != nil {
		session.conn.Cancel()
	}
	state.endDesktop(session)
	state.closeDisconnectedShell(session)
	session.term.abandonShell()
	// Not every connection reports its own end (a local shell has no peer), and
	// the shell is already gone, so the tab is ended here rather than by a status.
	session.term.ended = true
	// The screen stays, as it does when a shell ends by itself: a silent serial
	// line would otherwise hand the window back to the connection page, which
	// would call this deliberate end a failed connection.
	state.goLive(session)
	session.pendingSecretName, session.pendingSecretValue = "", ""
	session.tone = toneBusy
	if session.finished == 0 {
		session.finished = state.now()
	}
	if session.term.told < toldEnded {
		state.tell(session, toldEnded, sshconn.Status{Phase: sshconn.PhaseClosed})
		if session.redialable() {
			session.term.say(sgrMuted, state.reconnectHint())
		}
	}
	state.describe(session)
	state.status = state.messages.ConnClosed
}
