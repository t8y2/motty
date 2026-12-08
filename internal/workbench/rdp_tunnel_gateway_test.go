package workbench

import (
	"context"
	"sync"
	"testing"

	"motty/internal/desktop"
	"motty/internal/sshconn"
)

// An RDP host names the Windows account, which is the SSH login of the same
// machine. A tunnel with no saved SSH host at the address must sign in as that
// account: this computer's account is not an account on another machine, and
// using it made the typed user look ignored.
func TestRDPTunnelWithoutASavedSSHHostUsesTheAccountTheFormNames(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.options.Invalidate = func() {}
	state.connectionReconnect = reconnectOff
	var mu sync.Mutex
	var requests []desktopRequest
	state.dialDesktop = func(_ context.Context, request desktopRequest) (desktop.Session, error) {
		mu.Lock()
		requests = append(requests, request)
		mu.Unlock()
		return newPictureOnly(), nil
	}
	addStreamHost(state, Host{Label: "Win", Address: "win.example.com", User: `CORP\alice`, Port: 63389, Protocol: protocolRDP, ViaSSH: true})
	openHost(state)
	if len(world.configs) != 1 {
		t.Fatalf("dials = %d, want the tunnel", len(world.configs))
	}
	hop := world.configs[0]
	if hop.Host != "win.example.com" || hop.Port != defaultPort || hop.User != `CORP\alice` {
		t.Fatalf("the hop dialed %s@%s:%d, want the RDP account on the SSH default port", hop.User, hop.Host, hop.Port)
	}
	if hop.User == state.hostCatalog.systemUser {
		t.Fatalf("the hop signed in as this computer's account %q", hop.User)
	}
	ssh := world.conns[0]
	ssh.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	hop.Notify()
	waitUntil(t, state, "the desktop dial", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(requests) == 1
	})
	mu.Lock()
	request := requests[0]
	mu.Unlock()
	if request.Host.User != `CORP\alice` || request.Host.Port != 63389 {
		t.Fatalf("the desktop dialed as %q on %d, want the RDP account and port", request.Host.User, request.Host.Port)
	}
	if request.Tunnel == nil {
		t.Fatal("the desktop was not dialed through the SSH hop")
	}
}

// The saved SSH host at the address is the tunnel: its port, algorithms and
// route apply, while the desktop keeps the account and port its own record
// names.
func TestRDPTunnelPrefersTheSavedSSHHostAtTheAddress(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.options.Invalidate = func() {}
	state.connectionReconnect = reconnectOff
	var mu sync.Mutex
	var requests []desktopRequest
	state.dialDesktop = func(_ context.Context, request desktopRequest) (desktop.Session, error) {
		mu.Lock()
		requests = append(requests, request)
		mu.Unlock()
		return newPictureOnly(), nil
	}
	host := addStreamHost(state, Host{Label: "Win", Address: "win.example.com", User: `CORP\alice`, Port: 63389, Protocol: protocolRDP, ViaSSH: true})
	jump := addStreamHost(state, Host{Label: "Gate", Address: "win.example.com", User: "ssh-ops", Port: 2222})
	state.selectedHostID = host.ID
	openHost(state)
	if len(world.configs) != 1 {
		t.Fatalf("dials = %d, want the tunnel", len(world.configs))
	}
	hop := world.configs[0]
	if hop.Host != jump.Address || hop.Port != jump.Port || hop.User != jump.User {
		t.Fatalf("the hop dialed %s@%s:%d, want the saved SSH host %s@%s:%d",
			hop.User, hop.Host, hop.Port, jump.User, jump.Address, jump.Port)
	}
	ssh := world.conns[0]
	ssh.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	hop.Notify()
	waitUntil(t, state, "the desktop dial", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(requests) == 1
	})
	mu.Lock()
	request := requests[0]
	mu.Unlock()
	if request.Host.User != `CORP\alice` || request.Host.Port != 63389 {
		t.Fatalf("the desktop dialed as %q on %d, want the RDP account and port", request.Host.User, request.Host.Port)
	}
}
