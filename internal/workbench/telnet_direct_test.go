package workbench

import (
	"context"
	"net"
	"testing"
	"time"
)

// A page has no network stack of its own: its Telnet console must dial through
// Options.DialDirect, as SSH, remote desktops and remote-forward destinations
// do. The browser build previously fell back to Go's fake js/wasm net and
// failed every device with ECONNREFUSED.
func TestTelnetStreamDialsThroughTheClientNetwork(t *testing.T) {
	_, options := newWorld(t)
	options.Invalidate = func() {}
	dialed := make(chan []string, 1)
	options.DialDirect = func(_ context.Context, network, address string) (net.Conn, error) {
		dialed <- []string{network, address}
		client, server := net.Pipe()
		t.Cleanup(func() { server.Close() })
		return client, nil
	}
	state := newTestState(t, options)
	addStreamHost(state, Host{
		Label: "Switch", Address: "switch.invalid", Port: 2323,
		Protocol: protocolTelnet,
	})
	openHost(state)
	select {
	case got := <-dialed:
		if got[0] != "tcp" || got[1] != "switch.invalid:2323" {
			t.Fatalf("DialDirect called with %q %q, want tcp switch.invalid:2323", got[0], got[1])
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Telnet stream did not dial through Options.DialDirect")
	}
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	waitUntil(t, state, "the Telnet shell", func() bool {
		return session.term != nil && session.term.shell != nil
	})
}
