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

// rdpHostMenuSessions returns established desktops and whether a connection to
// this saved host is already open or being negotiated. Host and session numbers
// are local to each window; the catalog ID follows a host across windows.
func (state *State) rdpHostMenuSessions(host Host) (live []rdpMenuTarget, busy bool) {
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
					busy = true
				}
				continue
			}
			if session.dialedProtocol != protocolRDP || session.Address != address || session.reusePolicy.user != host.User ||
				session.conn == nil || session.disconnected || owner.canReconnect(session) {
				continue
			}
			busy = true
			if owner.canDisconnect(session) {
				live = append(live, rdpMenuTarget{owner: owner, session: session.ID, conn: session.conn, name: sessionMentionName(session)})
			}
		}
	}
	return
}

func (state *State) addRDPDisconnectRow(c ui.C, rows *menuRows, live []rdpMenuTarget, several bool) {
	// A desktop can disconnect in another window while this menu stays open.
	if group := state.options.Group; group != nil && len(group.windows()) > 1 {
		c.Canvas().RequestFrameIn(time.Second)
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
				c.After(func() { state.confirmRDPMenuTarget(target) })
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
