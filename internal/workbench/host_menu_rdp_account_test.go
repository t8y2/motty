package workbench

import (
	"context"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/desktop"
)

func TestRDPHostMenuConnectsWithEditedAccountAfterDesktopSettingChange(t *testing.T) {
	for _, setting := range []string{"clipboard", "quality"} {
		t.Run(setting, func(t *testing.T) {
			host := Host{Label: "Windows", Address: "win.example.com", User: "Alice", Protocol: protocolRDP}
			state, alice := openedDesktopSession(t, host, newPictureOnly())
			state.startupReuse = true
			originalID, originalConn := alice.ID, alice.conn
			edited := alice.host
			edited.User = "Bob"
			state.replaceHost(state.hostIndex(edited.ID), alice.host, edited)
			switch setting {
			case "clipboard":
				state.toggleDesktopClipboard(alice)
			case "quality":
				state.setDesktopQuality(alice, func(host *Host) { host.ColorDepth = 16 })
				state.Click(hitSessionLinkCancel)
			}

			state.Click(hitHosts)
			rightClickHost(state, edited.ID)
			canvas, _ := paintedTexts(state)
			if hit, ok := hitByLabelRoleLast(canvas, state.messages.Connect, gfx.RoleMenuItem); !ok || hit.Disabled {
				t.Fatal("Connect is unavailable for Bob while Alice is connected")
			}
			if hit, ok := hitByLabelRoleLast(canvas, state.messages.MenuDisconnect, gfx.RoleMenuItem); !ok || !hit.Disabled {
				t.Fatal("Bob's menu offers to disconnect Alice")
			}

			dialed := make(chan string, 1)
			state.dialDesktop = func(_ context.Context, request desktopRequest) (desktop.Session, error) {
				dialed <- request.Host.User
				return newPictureOnly(), nil
			}
			clickPageMenuRow(t, state, state.messages.Connect)
			if state.activeSessionID == originalID {
				t.Fatal("Connect reused Alice's desktop")
			}
			bob, ok := state.sessionByIDPointer(state.activeSessionID)
			if !ok {
				t.Fatal("missing Bob's desktop")
			}
			waitUntil(t, state, "Bob's desktop", func() bool { return state.canDisconnect(bob) })
			if account := <-dialed; account != "Bob" {
				t.Fatalf("connected as %q, want Bob", account)
			}
			alice, ok = state.sessionByIDPointer(originalID)
			if !ok || alice.conn != originalConn || !state.canDisconnect(alice) {
				t.Fatal("Alice's original desktop was interrupted")
			}
		})
	}
}
