package workbench

import (
	"fmt"
	"time"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/ui"
)

var hitHostMenuDisconnect = tree.ID(hostMenuHits, "host-menu-disconnect")

type rdpMenuTarget struct {
	owner   *State
	session uint32
	conn    Connection
	name    string
}

// A second RDP login can evict the first. Double-click or Enter on a host row
// visits its desktop even when general tab reuse is off. An explicitly
// requested new pane still gets its own session.
func (state *State) activateHostRow(host Host) {
	if state.pendingPane == 0 && host.Protocol == protocolRDP && state.focusRDPHost(host) {
		return
	}
	state.openHostSession(host)
}

func (state *State) focusRDPHost(host Host) bool {
	route, valid := state.reuseRouteFor(host)
	if !valid {
		return false
	}
	var owner *State
	var target *Session
	state.eachRDPHostSession(host, func(window *State, session *Session) {
		if session.host.linkOrigin != host.linkOrigin {
			return
		}
		if session.reconnectPending {
			if !window.matchesRDPHostRetry(session.host, host, route) {
				return
			}
		} else if !session.matchesDialedPolicy(host, host, route) {
			return
		}
		// Prefer this window and keep the active pane among duplicates.
		if owner == nil || window == state && (owner != state || session.ID == state.activeSessionID) {
			owner, target = window, session
		}
	})
	if owner == nil || !owner.ActivatePane(target.ID) {
		return false
	}
	owner.requestActiveWorkspaceFocus()
	if owner != state && owner.options.Raise != nil {
		owner.options.Raise()
	}
	owner.invalidateWindow()
	return true
}

// A pending retry dials the session's current host through its owner's catalog.
func (state *State) matchesRDPHostRetry(next, host Host, route connectionRoute) bool {
	if reusePolicyFor(next) != reusePolicyFor(host) || !next.SSHOptions.Equal(host.SSHOptions) ||
		next.Auth != host.Auth || next.Identity != host.Identity ||
		next.Credential != host.Credential || next.IdentitiesOnly != host.IdentitiesOnly {
		return false
	}
	nextAlgoMode, nextAlgoList := next.savedAlgo()
	algoMode, algoList := host.savedAlgo()
	if nextAlgoMode != algoMode || nextAlgoList != algoList {
		return false
	}
	nextRoute, valid := state.reuseRouteFor(next)
	return valid && nextRoute.equal(route)
}

func (state *State) rdpHostMenuSessions(host Host) (live []rdpMenuTarget, busy bool) {
	state.eachRDPHostSession(host, func(owner *State, session *Session) {
		busy = true
		if !session.reconnectPending && owner.canDisconnect(session) {
			live = append(live, rdpMenuTarget{owner: owner, session: session.ID, conn: session.conn, name: sessionMentionName(session)})
		}
	})
	return
}

// Visit established, connecting and retrying desktops for this saved host.
// Host and session numbers are local to each window. The catalog ID follows
// a host across windows.
func (state *State) eachRDPHostSession(host Host, visit func(*State, *Session)) {
	if host.Protocol != protocolRDP {
		return
	}
	windows := []*State{state}
	if group := state.options.Group; group != nil {
		windows = group.windows()
	}
	address := state.sessionAddress(host)
	for _, owner := range windows {
		if owner.closed {
			continue
		}
		for i := range owner.sessions {
			session := &owner.sessions[i]
			if owner == state {
				if session.HostID != host.ID {
					continue
				}
			} else if host.CatalogID == "" || session.host.CatalogID != host.CatalogID {
				continue
			}
			// A scheduled retry dials the saved profile, which may have been edited
			// since the last connection. It already owns the next attempt.
			if session.reconnectPending {
				next := session.host
				if next.Protocol == protocolRDP && next.Address == host.Address && next.Port == host.Port && next.User == host.User {
					visit(owner, session)
				}
				continue
			}
			if session.dialedProtocol != protocolRDP || session.Address != address || session.reusePolicy.user != host.User ||
				session.conn == nil || session.disconnected || owner.canReconnect(session) {
				continue
			}
			visit(owner, session)
		}
	}
}

func (state *State) addRDPDisconnectRow(rows *menuRows, live []rdpMenuTarget, several bool) {
	// A desktop can disconnect in another window while this menu stays open.
	if group := state.options.Group; group != nil && len(group.windows()) > 1 {
		ui.Canvas().RequestFrameIn(time.Second)
	}
	item := components.ContextMenuItem{ID: hitHostMenuDisconnect, Label: state.messages.MenuDisconnect, Icon: lucideIcons[iconPlug], Disabled: several || len(live) == 0}
	if several || len(live) < 2 {
		rows.add(item)
		return
	}
	// A host may already have multiple tabs from an explicit new session.
	// Let the user choose exactly which remote desktop to disconnect.
	rows.addSubmenu(item, func(sub *ui.MenuItems) {
		sub.RowHeight(contextMenuRow)
		for _, target := range live {
			name := target.name
			if live[0].owner != live[len(live)-1].owner {
				name = fmt.Sprintf(state.messages.RDPWindowSessionFmt, name, target.owner.windowID)
			}
			if sub.Item(name).Clicked() {
				ui.After(func() { state.confirmRDPMenuTarget(target) })
			}
		}
	})
}

func (state *State) confirmRDPMenuTarget(target rdpMenuTarget) {
	session, ok := target.owner.sessionByIDPointer(target.session)
	if ok && !target.owner.closed && session.conn == target.conn && target.owner.canDisconnect(session) {
		state.askRDPHostDisconnect(target.owner, session)
	}
}
