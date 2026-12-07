package workbench

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"motty/internal/desktop"
	"motty/internal/sshconn"
)

func TestRDPHostDisconnectConfirmationTargetsItsWindowAndConnection(t *testing.T) {
	for _, action := range []string{"cancel", "confirm", "close tab", "close window", "move", "reconnect"} {
		t.Run(action, func(t *testing.T) {
			host := Host{Label: "Original", Address: "rdp.example", Protocol: protocolRDP}
			origin, local := openedDesktopSession(t, host, newPictureOnly())
			host.Label = "Remote target"
			owner, target := openedDesktopSession(t, host, newPictureOnly())
			group := NewGroup()
			origin.options.Group, owner.options.Group = group, group
			origin.windowID, owner.windowID = 1, 2
			target.Mention = "target-session"
			group.join(origin)
			group.join(owner)
			if local.ID != target.ID {
				t.Fatal("fixture needs colliding window-local session IDs")
			}
			origin.askRDPHostDisconnect(owner, target)
			if origin.modal != modalSessionLink || owner.modal != modalNone {
				t.Fatal("confirmation must open in the requesting window")
			}
			_, texts := paintedTexts(origin)
			name := fmt.Sprintf(origin.messages.RDPWindowSessionFmt, target.Mention, owner.windowID)
			if !contains(texts, fmt.Sprintf(origin.messages.DisconnectTitleFmt, name)) || !strings.Contains(strings.Join(texts, " "), origin.messages.RDPDisconnectDescription) {
				t.Fatalf("confirmation omitted the selected desktop or RDP description: %#v", texts)
			}
			switch action {
			case "cancel":
				origin.Click(hitSessionLinkCancel)
				if !owner.canDisconnect(target) || !origin.canDisconnect(local) {
					t.Fatal("cancel disconnected a desktop")
				}
				return
			case "confirm":
				origin.Click(hitSessionLinkConfirm)
				if owner.canDisconnect(target) || !owner.canReconnect(target) || !origin.canDisconnect(local) {
					t.Fatal("confirmation did not disconnect only the selected session")
				}
				return
			case "close tab":
				owner.closeSession(target.ID)
			case "close window":
				owner.Close()
			case "move":
				payload, ok := owner.detachWorkspace(owner.deck.ActiveWorkspace())
				if !ok || !origin.attachPayload(payload, tabDrop{}) {
					t.Fatal("could not move desktop")
				}
				moved := &origin.sessions[len(origin.sessions)-1]
				origin.Click(hitSessionLinkConfirm)
				if !origin.canDisconnect(moved) || !origin.canDisconnect(&origin.sessions[0]) {
					t.Fatal("stale confirmation disconnected a desktop after moving it")
				}
				return
			case "reconnect":
				oldConn := target.conn
				owner.dialDesktop = func(context.Context, desktopRequest) (desktop.Session, error) { return newPictureOnly(), nil }
				owner.reconnect(target)
				waitUntil(t, owner, "the replacement picture", func() bool {
					return target.conn != oldConn && target.desk != nil && !target.desk.ended && target.phase == sshconn.PhaseConnected
				})
			}
			origin.Click(hitSessionLinkConfirm)
			if !origin.canDisconnect(local) || (action == "reconnect" && !owner.canDisconnect(target)) {
				t.Fatal("stale confirmation disconnected a different connection")
			}
		})
	}
}
