package workbench

import (
	"context"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"

	"motty/internal/portforward"
	"motty/internal/sshconn"
)

func TestSessionForwardPanelScopesRulesAndReleasesListeners(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.startupReuse = false
	first := connectToHost(t, state, world)
	first.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	firstID := state.sessions[0].ID
	second := connectToHost(t, state, world)
	second.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	secondID := state.sessions[1].ID
	echo := forwardEchoServer(t)
	target := echo.Addr().(*net.TCPAddr)
	first.mu.Lock()
	first.dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, address)
	}
	first.mu.Unlock()
	addForwardRule(t, state, "Dashboard", freePort(t), target.IP.String(), uint16(target.Port))
	state.activateTab(0)

	state.Click(hitForwardMenu)
	if !state.forwardMenu.open {
		t.Fatal("the saved host did not retain its forwarding menu")
	}
	state.clickForwardMenu(hitForwardMenuSession)
	state.openSessionForwardDialog(firstID, 0)
	if state.modal != modalNewForward || state.forwardEditor.sessionID != firstID {
		t.Fatal("the panel opened a dialog for the wrong scope")
	}
	port := freePort(t)
	replaceForwardField(state, hitForwardDialogLabel, "Dashboard")
	replaceForwardField(state, hitForwardDialogLocalPort, fmt.Sprint(port))
	replaceForwardField(state, hitForwardDialogDestination, target.IP.String())
	replaceForwardField(state, hitForwardDialogDestinationPort, fmt.Sprint(target.Port))
	windowKeyRoutes(state, gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitForwardDialogDestinationPort})
	if state.modal != modalNone {
		t.Fatalf("new session rule was not saved: %s", state.forwardDialogError)
	}
	panel := state.sessions[0].forwards
	if len(panel.rules) != 1 || panel.rules[0].runner == nil || len(state.forwards) != 1 {
		t.Fatalf("session rules = %d, saved rules = %d", len(panel.rules), len(state.forwards))
	}
	ruleID := panel.rules[0].ID
	listener := panel.rules[0].listenAddress()
	checkTraffic := func() {
		t.Helper()
		conn, err := net.DialTimeout("tcp", listener, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(time.Second))
		if _, err := io.WriteString(conn, "test"); err != nil {
			t.Fatal(err)
		}
		var reply [4]byte
		if _, err := io.ReadFull(conn, reply[:]); err != nil || string(reply[:]) != "TEST" {
			t.Fatalf("reply = %q, error = %v", reply, err)
		}
	}
	checkTraffic()

	state.openSessionForwardDialog(firstID, ruleID)
	replaceForwardField(state, hitForwardDialogLabel, "Renamed dashboard")
	windowKeyRoutes(state, gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitForwardDialogLabel})
	if state.modal != modalNone || panel.rules[0].Label != "Renamed dashboard" || state.forwards[0].Label != "Dashboard" {
		t.Fatal("editing the session rule did not stay within its session")
	}
	state.toggleSessionForward(firstID, ruleID)
	checkTraffic()

	state.activateTab(1)
	if state.sessions[1].forwards != nil {
		t.Fatal("another session to the same host inherited the panel")
	}
	state.closeSession(secondID)
	checkTraffic()

	state.activateTab(0)
	state.removeSessionForward(firstID, ruleID)
	if len(panel.rules) != 0 || len(state.forwards) != 1 {
		t.Fatal("removing a session rule affected the saved catalog")
	}
	if conn, err := net.DialTimeout("tcp", listener, time.Second); err == nil {
		conn.Close()
		t.Fatal("removing the rule left its listener open")
	}
	state.openSessionForwardDialog(firstID, 0)
	replaceForwardField(state, hitForwardDialogLabel, "Close with tab")
	replaceForwardField(state, hitForwardDialogLocalPort, fmt.Sprint(port))
	replaceForwardField(state, hitForwardDialogDestination, target.IP.String())
	replaceForwardField(state, hitForwardDialogDestinationPort, fmt.Sprint(target.Port))
	state.submitForwardDialog()
	checkTraffic()
	state.closeSession(firstID)
	if conn, err := net.DialTimeout("tcp", listener, time.Second); err == nil {
		conn.Close()
		t.Fatal("closing the owning terminal left its listener open")
	}
	if len(state.forwards) != 1 || state.forwards[0].Label != "Dashboard" {
		t.Fatal("closing the owning terminal changed the saved catalog")
	}
}

func TestSessionForwardClosesLateRemoteListener(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	conn := connectToHost(t, state, world)
	conn.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	session := &state.sessions[0]
	state.toggleSessionForwardPanel(session)
	listener := forwardEchoServer(t)
	started, finish := make(chan struct{}), make(chan struct{})
	defer close(finish)
	conn.mu.Lock()
	conn.listen = func(_, _ string) (net.Listener, error) {
		close(started)
		<-finish
		return listener, nil
	}
	conn.mu.Unlock()

	state.openSessionForwardDialog(session.ID, 0)
	state.forwardEditor.mode = portforward.ModeRemote
	replaceForwardField(state, hitForwardDialogLabel, "Pending remote rule")
	replaceForwardField(state, hitForwardDialogLocalPort, fmt.Sprint(listener.Addr().(*net.TCPAddr).Port))
	replaceForwardField(state, hitForwardDialogDestination, "127.0.0.1")
	state.submitForwardDialog()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("remote forward did not request a listener")
	}
	state.closeSession(session.ID)
	finish <- struct{}{}
	waitForward(t, state, func() bool {
		conn, err := net.DialTimeout("tcp", listener.Addr().String(), time.Second)
		if conn != nil {
			conn.Close()
		}
		return err != nil
	})
}
