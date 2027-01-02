package workbench

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"motty/internal/portforward"
	"motty/internal/sshconn"
)

func liveAuxBastionSession(t *testing.T) (*State, *Session, *world, *fakeConn) {
	t.Helper()
	world, options := newWorld(t)
	options.Invalidate = func() {}
	state := newTestState(t, options)
	state.hosts[0].InteractiveOnly = true
	state.hosts[0].InteractiveAuxConn = true
	terminalConn := connect(t, state, world)
	terminalConn.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseConnected
		status.Method = "publickey"
		status.ServerVersion = "SSH-2.0-bhostssh-1.0"
	})
	state.Wake()
	shell := terminalConn.shell(t)
	shell.say("\x1b[0m")
	state.Wake()
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || !session.usesAuxiliaryConnection() {
		t.Fatalf("expected active session using auxiliary connections, got ok=%v aux=%v", ok, ok && session.usesAuxiliaryConnection())
	}
	return state, session, world, terminalConn
}

func TestInteractiveAuxConnHostEditorPersistenceAndOverrides(t *testing.T) {
	state, world, _ := launchTestState(t)
	state.editor.load(state.hosts[0])
	state.clickHostProtocol(hitDialogInteractiveOnly)
	state.clickHostProtocol(hitDialogInteractiveSFTP)
	if !state.editor.interactiveSFTP || state.editor.interactiveAuxConn {
		t.Fatal("expected InteractiveSFTP on and InteractiveAuxConn off")
	}
	// Enabling InteractiveAuxConn turns off InteractiveSFTP (mutually exclusive).
	state.clickHostProtocol(hitDialogInteractiveAuxConn)
	if state.editor.interactiveSFTP || !state.editor.interactiveAuxConn {
		t.Fatal("enabling InteractiveAuxConn must clear InteractiveSFTP")
	}
	// Enabling InteractiveSFTP clears InteractiveAuxConn.
	state.clickHostProtocol(hitDialogInteractiveSFTP)
	if !state.editor.interactiveSFTP || state.editor.interactiveAuxConn {
		t.Fatal("enabling InteractiveSFTP must clear InteractiveAuxConn")
	}
	// Enable InteractiveAuxConn and round-trip through savedTransport.
	state.clickHostProtocol(hitDialogInteractiveAuxConn)
	saved := state.editor.host(state.hosts[0].ID).transport()
	host := &state.hosts[0]
	if !host.applyTransport(saved) || !host.InteractiveOnly || !host.InteractiveAuxConn || host.InteractiveSFTP {
		t.Fatalf("saved interactive aux host lost its policy: %+v", host)
	}
	// Strict --interactive-only launch overrides saved InteractiveAuxConn for
	// that session only without mutating the saved host.
	state.Launch([]string{"--interactive-only", "deploy@prod.example.com"})
	state.Wake()
	if len(world.configs) != 1 || !world.configs[0].InteractiveOnly || !host.InteractiveAuxConn {
		t.Fatalf("strict launch failed or mutated saved host: configs=%d saved=%v", len(world.configs), host.InteractiveAuxConn)
	}
	if state.sessions[0].usesAuxiliaryConnection() {
		t.Fatal("strict --interactive-only launch must not inherit saved InteractiveAuxConn")
	}
	// DeviceConsole clears InteractiveAuxConn.
	saved.DeviceConsole = true
	if !host.applyTransport(saved) || host.InteractiveAuxConn {
		t.Fatal("device console must never opt into InteractiveAuxConn")
	}
}

func TestInteractiveAuxConnSFTPPanelLifecycle(t *testing.T) {
	state, session, world, terminalConn := liveAuxBastionSession(t)
	state.sftpPanelAutoOpen = true

	// Opening the file panel dials a separate auxiliary SSH connection directly,
	// without ever touching the terminal transport.
	state.Click(hitSFTPOpen)
	waitUntil(t, state, "auxiliary SFTP connection dial", func() bool { return len(world.configs) == 2 })
	auxCfg := world.configs[1]
	if !auxCfg.Auxiliary || !auxCfg.NoProbes || auxCfg.PrimaryShell || auxCfg.InteractiveOnly || !auxCfg.KeepAlive.UseTCP {
		t.Fatalf("unexpected auxiliary SFTP config: %+v", auxCfg)
	}
	terminalConn.mu.Lock()
	termSFTPOpens, termSCPOpens := terminalConn.sftpOpens, terminalConn.scpOpens
	terminalConn.mu.Unlock()
	if termSFTPOpens != 0 || termSCPOpens != 0 {
		t.Fatalf("terminal transport received file requests: sftp=%d scp=%d", termSFTPOpens, termSCPOpens)
	}

	auxConn := world.conns[1]
	auxConn.mu.Lock()
	auxConn.sftp = separateConnectionRemote()
	auxConn.mu.Unlock()
	auxConn.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.busy && view.ownConnection() && sftpRowIndexOrNegative(view, "alpha.txt") >= 0
	})

	// Closing the file panel disconnects the auxiliary SFTP connection immediately
	// while keeping the terminal session alive.
	state.Click(hitSFTPClose)
	auxConn.mu.Lock()
	auxCanceled := auxConn.canceled
	auxConn.mu.Unlock()
	terminalConn.mu.Lock()
	termCanceled := terminalConn.canceled
	terminalConn.mu.Unlock()
	if auxCanceled != 1 {
		t.Fatalf("auxiliary SFTP connection canceled %d times on panel close, want 1", auxCanceled)
	}
	if termCanceled != 0 || session.phase != sshconn.PhaseConnected {
		t.Fatalf("closing auxiliary file panel affected terminal: canceled=%d phase=%v", termCanceled, session.phase)
	}

	// Reopen file panel, connect a fresh auxiliary connection, then disconnect
	// the terminal: the auxiliary connection must close together with the terminal.
	state.Click(hitSFTPOpen)
	waitUntil(t, state, "second auxiliary SFTP dial", func() bool { return len(world.configs) == 3 })
	auxConn2 := world.conns[2]
	auxConn2.mu.Lock()
	auxConn2.sftp = separateConnectionRemote()
	auxConn2.mu.Unlock()
	auxConn2.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.busy && view.ownConnection() && sftpRowIndexOrNegative(view, "alpha.txt") >= 0
	})

	state.disconnect(session)
	auxConn2.mu.Lock()
	aux2Canceled := auxConn2.canceled
	auxConn2.mu.Unlock()
	if aux2Canceled != 1 {
		t.Fatalf("auxiliary SFTP connection canceled %d times on terminal disconnect, want 1", aux2Canceled)
	}
}

func TestInteractiveAuxConnMonitorLifecycle(t *testing.T) {
	state, session, world, terminalConn := liveAuxBastionSession(t)
	var termCommands atomic.Int32
	terminalConn.mu.Lock()
	terminalConn.runCommand = func(context.Context, string, int) ([]byte, error) {
		termCommands.Add(1)
		return nil, sshconn.ErrCommandRefused
	}
	terminalConn.mu.Unlock()

	// autoOpenMonitor must not silently dial a second connection on connect.
	state.monitorPanelAutoOpen = true
	state.autoOpenMonitor(session)
	if len(world.configs) != 1 {
		t.Fatalf("autoOpenMonitor dialed %d connections on interactive-only host, want 1", len(world.configs))
	}

	// Opening the resource monitor explicitly dials an independent auxiliary connection.
	state.showMonitor()
	waitUntil(t, state, "auxiliary monitor connection dial", func() bool { return len(world.configs) == 2 })
	auxCfg := world.configs[1]
	if !auxCfg.Auxiliary || !auxCfg.NoProbes || auxCfg.PrimaryShell || auxCfg.InteractiveOnly {
		t.Fatalf("unexpected auxiliary monitor config: %+v", auxCfg)
	}
	auxConn := world.conns[1]
	var auxStreamCalled atomic.Bool
	auxConn.mu.Lock()
	auxConn.streamCommand = func(ctx context.Context, _ string, _ int, _ func([]byte) bool) error {
		auxStreamCalled.Store(true)
		<-ctx.Done()
		return ctx.Err()
	}
	auxConn.mu.Unlock()
	auxConn.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	waitUntil(t, state, "auxiliary monitor worker started", func() bool {
		return session.stats != nil && session.stats.aux != nil && session.stats.aux.ready && session.stats.worker != nil && auxStreamCalled.Load()
	})
	if termCommands.Load() != 0 {
		t.Fatalf("terminal transport ran %d monitor commands, want 0", termCommands.Load())
	}

	// Closing the monitor panel disconnects its auxiliary connection without affecting the terminal.
	state.closeMonitor()
	auxConn.mu.Lock()
	auxCanceled := auxConn.canceled
	auxConn.mu.Unlock()
	if auxCanceled != 1 {
		t.Fatalf("monitor auxiliary connection canceled %d times on closeMonitor, want 1", auxCanceled)
	}
	if session.phase != sshconn.PhaseConnected {
		t.Fatalf("terminal phase = %v after closing monitor, want PhaseConnected", session.phase)
	}

	// Reopening and then disconnecting the terminal closes the monitor's auxiliary connection too.
	state.showMonitor()
	waitUntil(t, state, "second auxiliary monitor dial", func() bool { return len(world.configs) == 3 })
	auxConn2 := world.conns[2]
	auxConn2.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	terminalConn.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseClosed })
	state.Wake()
	auxConn2.mu.Lock()
	aux2Canceled := auxConn2.canceled
	auxConn2.mu.Unlock()
	if aux2Canceled != 1 {
		t.Fatalf("monitor auxiliary connection canceled %d times on terminal disconnect, want 1", aux2Canceled)
	}
}

func TestInteractiveAuxConnRemoteToolsLifecycle(t *testing.T) {
	state, session, world, terminalConn := liveAuxBastionSession(t)
	var termExecs atomic.Int32
	terminalConn.mu.Lock()
	terminalConn.exec = func(context.Context, string, int) (sshconn.ExecResult, error) {
		termExecs.Add(1)
		return sshconn.ExecResult{}, sshconn.ErrCommandRefused
	}
	terminalConn.runCommand = func(context.Context, string, int) ([]byte, error) {
		termExecs.Add(1)
		return nil, sshconn.ErrCommandRefused
	}
	terminalConn.mu.Unlock()

	// Open Server Tools (Processes) in modal mode.
	state.openRemoteToolsTab(session, remoteProcesses, true)
	waitUntil(t, state, "auxiliary remote tools dial", func() bool { return len(world.configs) == 2 })
	auxCfg := world.configs[1]
	if !auxCfg.Auxiliary || !auxCfg.NoProbes || auxCfg.PrimaryShell || auxCfg.InteractiveOnly {
		t.Fatalf("unexpected auxiliary remote tools config: %+v", auxCfg)
	}
	auxConn := world.conns[1]
	auxCommands := make(chan string, 8)
	auxConn.mu.Lock()
	auxConn.runCommand = func(_ context.Context, cmd string, _ int) ([]byte, error) {
		select {
		case auxCommands <- cmd:
		default:
		}
		return []byte("1 0 root 0.1 0.2 1024 00:01:00 S init\n"), nil
	}
	auxConn.exec = func(_ context.Context, cmd string, _ int) (sshconn.ExecResult, error) {
		select {
		case auxCommands <- cmd:
		default:
		}
		return sshconn.ExecResult{Stdout: []byte("1 0 root 0.1 0.2 1024 00:01:00 S init\n")}, nil
	}
	auxConn.mu.Unlock()
	auxConn.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()

	select {
	case <-auxCommands:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for server tools command on auxiliary connection")
	}
	if termExecs.Load() != 0 {
		t.Fatalf("terminal transport ran %d server tools commands, want 0", termExecs.Load())
	}

	// Closing server tools disconnects its auxiliary connection without affecting the terminal.
	state.closeRemoteToolsSurface()
	auxConn.mu.Lock()
	auxCanceled := auxConn.canceled
	auxConn.mu.Unlock()
	if auxCanceled != 1 {
		t.Fatalf("server tools auxiliary connection canceled %d times on close, want 1", auxCanceled)
	}
	if session.phase != sshconn.PhaseConnected {
		t.Fatalf("terminal phase = %v after closing server tools, want PhaseConnected", session.phase)
	}

	// Also verify docked remoteToolsWindow lifecycle: opening dials an independent
	// auxiliary connection, and disconnecting the terminal closes the window and
	// cancels its auxiliary connection.
	state.setModuleWindowMode(moduleProcesses, moduleModeMain)
	state.openRemoteToolsWindowTab(session, remoteProcesses, true)
	waitUntil(t, state, "windowed auxiliary remote tools dial", func() bool { return len(world.configs) == 3 })
	winAux := world.conns[2]
	if len(state.remoteWindows) != 1 || state.remoteWindows[0].aux == nil {
		t.Fatalf("expected 1 docked remote tools window with auxiliary connection, got %d", len(state.remoteWindows))
	}
	winAux.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	if !state.remoteWindows[0].aux.ready {
		t.Fatal("docked remote tools window auxiliary connection did not become ready")
	}
	// Closing the terminal session closes the tool window and cancels its aux connection.
	terminalConn.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseClosed })
	state.Wake()
	winAux.mu.Lock()
	winAuxCanceled := winAux.canceled
	winAux.mu.Unlock()
	if winAuxCanceled != 1 || len(state.remoteWindows) != 0 {
		t.Fatalf("terminal disconnect did not close remote tools window and aux conn: canceled=%d windows=%d", winAuxCanceled, len(state.remoteWindows))
	}
}

func TestInteractiveAuxConnAuthPromptWorksWithoutAffectingTerminal(t *testing.T) {
	state, session, world, _ := liveAuxBastionSession(t)

	// Opening the monitor dials an auxiliary connection that asks for a password.
	state.showMonitor()
	waitUntil(t, state, "monitor aux dial", func() bool { return len(world.configs) == 2 })
	auxConn := world.conns[1]
	auxConn.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhasePasswordPrompt
		status.Attempt = 1
		status.Prompt = 1
		status.Questions = []sshconn.Question{{Text: "OTP:"}}
	})
	state.Wake()
	if state.modal != modalPassword || state.promptSession() != &session.stats.aux.session {
		t.Fatalf("expected password prompt for monitor aux session, got modal=%v promptSession=%v", state.modal, state.promptSession())
	}
	// Canceling the auth prompt fails the aux connection without affecting the terminal.
	state.Click(hitPasswordCancel)
	state.Wake()
	if state.modal != modalNone {
		t.Fatalf("expected modal closed after cancel, got %v", state.modal)
	}
	auxConn.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseClosed
		status.Err = sshconn.ErrCanceled
	})
	state.Wake()
	if session.stats == nil || session.stats.state != remoteStatsAuxFailed {
		t.Fatalf("expected remoteStatsAuxFailed after canceled auth, got %+v", session.stats)
	}
	if session.phase != sshconn.PhaseConnected {
		t.Fatalf("canceling aux auth affected terminal: phase=%v", session.phase)
	}
}

func TestInteractiveAuxConnForwardsAndDesktopTunnel(t *testing.T) {
	state, session, world, terminalConn := liveAuxBastionSession(t)

	// 1. Saved port forward must NOT borrow the interactive-only terminal session;
	// it dials a dedicated auxiliary forwardTunnel instead.
	if got := state.connectedSessionForHost(state.hosts[0], session); got != nil {
		t.Fatal("connectedSessionForHost must not return an interactive-aux terminal session")
	}
	state.forwards = []forwardRecord{{
		ID:              1,
		Label:           "web",
		HostAddress:     state.hosts[0].Address,
		HostPort:        state.hosts[0].Port,
		HostUser:        state.hosts[0].User,
		Mode:            portforward.ModeLocal,
		BindAddress:     "127.0.0.1",
		LocalPort:       0,
		DestinationHost: "127.0.0.1",
		DestinationPort: 8080,
		Resume:          true,
	}}
	if !state.beginForwardStart(&state.forwards[0], session) {
		t.Fatal("expected saved forward to dial a dedicated tunnel")
	}
	if len(world.configs) != 2 {
		t.Fatalf("expected 2 total dials (terminal + forward tunnel), got %d", len(world.configs))
	}
	fwdCfg := world.configs[1]
	if !fwdCfg.Auxiliary || !fwdCfg.NoProbes || fwdCfg.PrimaryShell || fwdCfg.InteractiveOnly {
		t.Fatalf("unexpected auxiliary forward tunnel config: %+v", fwdCfg)
	}
	// Rejecting the forward tunnel must not retry and must not touch the terminal.
	fwdConn := world.conns[1]
	fwdConn.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseFailed
		status.Err = errors.New("connection refused")
	})
	state.Wake()
	if len(state.forwardTunnels) != 0 {
		t.Fatalf("rejected auxiliary forward tunnel stayed scheduled for retry: %d", len(state.forwardTunnels))
	}
	if !strings.Contains(state.forwards[0].lastError, "connection refused") {
		t.Fatalf("forward lastError = %q, want clear rejection error", state.forwards[0].lastError)
	}
	if session.phase != sshconn.PhaseConnected {
		t.Fatal("rejected forward tunnel affected terminal session")
	}

	// 2. Session-only forward dials session.forwards.aux and closes it when stopped.
	session.forwards = &sessionForwards{
		open:   true,
		nextID: 2,
		rules: []forwardRecord{{
			ID:              1,
			Label:           "sess-fwd",
			Mode:            portforward.ModeLocal,
			BindAddress:     "127.0.0.1",
			LocalPort:       0,
			DestinationHost: "127.0.0.1",
			DestinationPort: 9090,
			sessionOnly:     true,
		}},
	}
	state.startSessionForward(session, &session.forwards.rules[0])
	if len(world.configs) != 3 || !world.configs[2].Auxiliary || !world.configs[2].NoProbes {
		t.Fatalf("session-only forward did not dial auxiliary connection: configs=%d", len(world.configs))
	}
	sessFwdConn := world.conns[2]
	state.toggleSessionForward(session.ID, 1)
	sessFwdConn.mu.Lock()
	sessFwdCanceled := sessFwdConn.canceled
	sessFwdConn.mu.Unlock()
	if sessFwdCanceled != 1 {
		t.Fatalf("stopping session-only forward canceled aux connection %d times, want 1", sessFwdCanceled)
	}
	terminalConn.mu.Lock()
	termCanceled := terminalConn.canceled
	terminalConn.mu.Unlock()
	if termCanceled != 0 {
		t.Fatalf("terminal was canceled %d times", termCanceled)
	}

	// 3. VNC over SSH targeting the same gateway uses Auxiliary + NoProbes.
	vncHost := Host{
		ID:       99,
		Label:    "VNC",
		Protocol: protocolVNC,
		Address:  state.hosts[0].Address,
		Port:     5900,
		User:     state.hosts[0].User,
		ViaSSH:   true,
	}
	vncSession := &Session{ID: 99, HostID: 99, host: vncHost}
	dc := state.newDesktopConn(vncSession, vncHost, desktopTarget{width: 800, height: 600, scale: 1}, nil)
	defer dc.Cancel()
	if len(world.configs) != 4 || !world.configs[3].Auxiliary || !world.configs[3].NoProbes || world.configs[3].InteractiveOnly {
		t.Fatalf("desktop ViaSSH tunnel did not use auxiliary config: %+v", world.configs[len(world.configs)-1])
	}
}

func TestInteractiveAuxConnRejectedDoesNotRetryOrDisconnectTerminal(t *testing.T) {
	state, session, world, _ := liveAuxBastionSession(t)
	rejectErr := errors.New("max sessions reached")

	// 1. SFTP panel rejected -> clear error, no retry, terminal unaffected.
	state.Click(hitSFTPOpen)
	waitUntil(t, state, "sftp aux dial", func() bool { return len(world.configs) == 2 })
	world.conns[1].set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseFailed
		status.Err = rejectErr
	})
	state.Wake()
	if session.files == nil || !strings.Contains(session.files.errorText, rejectErr.Error()) {
		t.Fatalf("sftp error = %q, want rejection message containing %q", session.files.errorText, rejectErr.Error())
	}
	if len(world.configs) != 2 || session.phase != sshconn.PhaseConnected {
		t.Fatalf("sftp rejection retried or broke terminal: dials=%d phase=%v", len(world.configs), session.phase)
	}

	// 2. Resource monitor rejected -> remoteStatsAuxFailed, no retry scheduled, terminal unaffected.
	state.showMonitor()
	waitUntil(t, state, "monitor aux dial", func() bool { return len(world.configs) == 3 })
	world.conns[2].set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseFailed
		status.Err = rejectErr
	})
	state.Wake()
	if session.stats == nil || session.stats.state != remoteStatsAuxFailed || session.stats.retryAt != 0 {
		t.Fatalf("monitor state = %+v, want remoteStatsAuxFailed with no retry", session.stats)
	}
	if got := state.remoteStatsText(session.stats); !strings.Contains(got, rejectErr.Error()) {
		t.Fatalf("monitor error text = %q, want %q", got, rejectErr.Error())
	}
	if len(world.configs) != 3 || session.phase != sshconn.PhaseConnected {
		t.Fatalf("monitor rejection retried or broke terminal: dials=%d phase=%v", len(world.configs), session.phase)
	}

	// 3. Server tools rejected -> auxFailed, auto-refresh disabled, no retry, terminal unaffected.
	state.openRemoteToolsTab(session, remoteProcesses, true)
	waitUntil(t, state, "tools aux dial", func() bool { return len(world.configs) == 4 })
	world.conns[3].set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseFailed
		status.Err = rejectErr
	})
	state.Wake()
	if !state.remote.auxFailed || !state.remote.failed || !strings.Contains(state.remote.status, rejectErr.Error()) {
		t.Fatalf("remote tools state: auxFailed=%v failed=%v status=%q", state.remote.auxFailed, state.remote.failed, state.remote.status)
	}
	// Switching tabs or auto-refresh must not re-dial.
	state.remote.auto.enabled = true
	state.tickRemoteRefresh(state.now() + time.Minute)
	if len(world.configs) != 4 || session.phase != sshconn.PhaseConnected {
		t.Fatalf("remote tools rejection retried or broke terminal: dials=%d phase=%v", len(world.configs), session.phase)
	}
}

func TestNormalHostStillSharesTerminalConnection(t *testing.T) {
	state, world, fake, _ := liveSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	fake.mu.Lock()
	fake.sftp = separateConnectionRemote()
	fake.mu.Unlock()

	if session.usesAuxiliaryConnection() {
		t.Fatal("ordinary host must not enable auxiliary connection mode")
	}
	if got := state.connectedSessionForHost(state.hosts[0], session); got != session {
		t.Fatal("ordinary host must still share terminal session for port forwards")
	}
	state.Click(hitSFTPOpen)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.busy && sftpRowIndexOrNegative(view, "alpha.txt") >= 0
	})
	if len(world.configs) != 1 {
		t.Fatalf("ordinary host SFTP dialed %d connections, want 1 shared connection", len(world.configs))
	}
}

func TestInteractiveAuxConnStandaloneFilesExtractionAndNilTransport(t *testing.T) {
	world, options := newWorld(t)
	options.Invalidate = func() {}
	state := newTestState(t, options)
	state.hosts[0].InteractiveOnly = true
	state.hosts[0].InteractiveAuxConn = true

	// Open standalone Files tab from Hosts (ownsConnection=true, view.dedicated=nil).
	state.openHostSFTPWindow(state.hosts[0])
	waitUntil(t, state, "standalone files tab dial", func() bool { return len(world.configs) == 1 })
	auxCfg := world.configs[0]
	if !auxCfg.Auxiliary || !auxCfg.NoProbes || auxCfg.InteractiveOnly {
		t.Fatalf("unexpected standalone files aux config: %+v", auxCfg)
	}
	w := state.sftpWorkspace
	tab := w.visibleTabOn(1)
	if tab == nil || !tab.ownsConnection {
		t.Fatal("expected an owned standalone Files tab")
	}

	var ranCommand atomic.Bool
	auxConn := world.conns[0]
	auxConn.mu.Lock()
	auxConn.sftp = separateConnectionRemote()
	auxConn.runCommand = func(_ context.Context, cmd string, _ int) ([]byte, error) {
		if strings.Contains(cmd, "bundle.zip") {
			ranCommand.Store(true)
			return nil, nil
		}
		return nil, errors.New("unexpected command: " + cmd)
	}
	auxConn.mu.Unlock()
	auxConn.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	waitSFTPWorkspace(t, state, func() bool {
		return tab.view != nil && !tab.view.busy && tab.view.worker != nil && len(tab.folder().rows) > 0
	})

	if got := tab.view.fileConnection(&tab.session); got != tab.session.conn {
		t.Fatalf("owned standalone Files tab fileConnection() = %v, want tab.session.conn", got)
	}

	// Extracting a remote ZIP must execute on the owned auxiliary connection
	// without panicking.
	state.startSFTPArchive(&tab.session, tab.view, "/home/test", []string{"bundle.zip"}, "/home/test", "unzip -o bundle.zip", false)
	waitSFTPWorkspace(t, state, func() bool {
		return ranCommand.Load() && !tab.view.extracting
	})

	// Unavailable (nil) command transports must fail cleanly without panicking.
	nilCmds := sftpCommands{}
	if _, err := nilCmds.RunCommand(context.Background(), "true", 1024); !errors.Is(err, sshconn.ErrCommandRefused) {
		t.Fatalf("nil RunCommand err = %v, want ErrCommandRefused", err)
	}
	if _, err := nilCmds.RunCommandInput(context.Background(), "true", []byte("in"), 1024); !errors.Is(err, sshconn.ErrCommandRefused) {
		t.Fatalf("nil RunCommandInput err = %v, want ErrCommandRefused", err)
	}
	var buf bytes.Buffer
	if _, err := nilCmds.ExecStream(context.Background(), "true", &buf); !errors.Is(err, sshconn.ErrCommandRefused) {
		t.Fatalf("nil ExecStream err = %v, want ErrCommandRefused", err)
	}
}

func TestInteractiveAuxConnStandaloneFilesReconnectAndRecoveryWithSharing(t *testing.T) {
	world, options := newWorld(t)
	options.Invalidate = func() {}
	state := newTestState(t, options)
	state.shareConnections = shareConnectionsOn
	state.connectionReconnect = reconnectForever
	state.hosts[0].InteractiveOnly = true
	state.hosts[0].InteractiveAuxConn = true

	// 1. Open terminal and standalone Files tab; both connect independently.
	termConn := connect(t, state, world)
	termConn.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseConnected
		status.Method = "publickey"
		status.ServerVersion = "SSH-2.0-bhostssh-1.0"
	})
	state.Wake()
	termConn.shell(t).say("\x1b[0m")
	state.Wake()

	state.openHostSFTPWindow(state.hosts[0])
	waitUntil(t, state, "standalone files aux dial", func() bool { return len(world.configs) == 2 })
	tab := state.sftpWorkspace.visibleTabOn(1)
	if tab == nil || !tab.ownsConnection || tab.session.shared {
		t.Fatalf("expected independent owned files tab, got tab=%v", tab)
	}
	fileConn1 := world.conns[1]
	fileConn1.mu.Lock()
	fileConn1.sftp = separateConnectionRemote()
	fileConn1.mu.Unlock()
	fileConn1.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()

	// Success must be recorded so established becomes true.
	if !tab.session.established {
		t.Fatal("standalone Files tab did not record established=true on first successful connection")
	}

	// 2. Network drop on both terminal and standalone Files tab.
	fileConn1.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseClosed
		status.Err = sshconn.ErrDisconnected
	})
	termConn.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseClosed
		status.Err = sshconn.ErrDisconnected
	})
	state.Wake()
	if !tab.session.reconnectPending {
		t.Fatal("established standalone Files tab did not queue reconnect after network drop")
	}

	// 3. Terminal reconnects first with shareConnectionsOn: recoverOwnedFrom must
	// dial an independent auxiliary connection instead of sharing the terminal's
	// single-channel transport.
	termSession := &state.sessions[0]
	state.startConnectionMode(termSession, termSession.host, true)
	waitUntil(t, state, "terminal reconnect dial", func() bool { return len(world.configs) == 3 })
	termConn2 := world.conns[2]
	termConn2.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseConnected
		status.Method = "publickey"
		status.ServerVersion = "SSH-2.0-bhostssh-1.0"
	})
	state.Wake()

	waitUntil(t, state, "standalone files independent recovery dial", func() bool { return len(world.configs) == 4 })
	recoveryCfg := world.configs[3]
	if !recoveryCfg.Auxiliary || !recoveryCfg.NoProbes || recoveryCfg.InteractiveOnly {
		t.Fatalf("standalone Files recovery did not dial auxiliary config: %+v", recoveryCfg)
	}
	if tab.session.shared {
		t.Fatal("standalone Files tab borrowed the terminal connection during recovery with sharing enabled")
	}
	fileConn2 := world.conns[3]
	fileConn2.mu.Lock()
	fileConn2.sftp = separateConnectionRemote()
	fileConn2.mu.Unlock()
	fileConn2.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	if !tab.session.established || tab.session.reconnectPending || tab.session.shared {
		t.Fatalf("standalone Files tab recovery state: established=%v reconnectPending=%v shared=%v",
			tab.session.established, tab.session.reconnectPending, tab.session.shared)
	}

	// 4. An initial rejection on a brand-new standalone Files tab still suppresses
	// retries and surfaces the auxiliary rejection message.
	rejectHost := Host{
		ID:                 99,
		CatalogID:          "reject-bastion",
		Label:              "Reject Bastion",
		Protocol:           protocolSSH,
		Address:            "reject.example.com",
		Port:               22,
		User:               "ops",
		InteractiveOnly:    true,
		InteractiveAuxConn: true,
	}
	state.hosts = append(state.hosts, rejectHost)
	state.openHostSFTPWindow(rejectHost)
	waitUntil(t, state, "rejected standalone files dial", func() bool { return len(world.configs) == 5 })
	rejectTab, _ := state.sftpWorkspace.findOpenTabForHost(rejectHost)
	if rejectTab == nil {
		t.Fatal("expected standalone Files tab for reject host")
	}
	world.conns[4].set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseFailed
		status.Err = errors.New("max sessions reached")
	})
	state.Wake()
	if rejectTab.session.reconnectPending {
		t.Fatal("initial auxiliary rejection on standalone Files tab must not queue reconnect")
	}
	if rejectTab.session.err == nil || !strings.Contains(rejectTab.session.err.Error(), "max sessions reached") {
		t.Fatalf("rejected standalone Files tab error = %v, want auxiliary rejection text", rejectTab.session.err)
	}
}

// TestInteractiveAuxConnMonitorRealStrictSingleChannelBastion exercises the
// actual workbench Resource Monitor (State.showMonitor + remotestats worker)
// against a real strict single-channel SSH server that tears down any TCP
// connection if a second session channel is opened on it.
func TestInteractiveAuxConnMonitorRealStrictSingleChannelBastion(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{
		NoClientAuth:  true,
		ServerVersion: "SSH-2.0-bhostssh-1.0",
	}
	cfg.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var connSeq, tornDown, maxChannelsPerConn atomic.Int32
	go func() {
		for {
			tc, err := ln.Accept()
			if err != nil {
				return
			}
			connSeq.Add(1)
			go func() {
				defer tc.Close()
				sc, chans, reqs, err := ssh.NewServerConn(tc, cfg)
				if err != nil {
					return
				}
				go ssh.DiscardRequests(reqs)
				var channelsOnConn atomic.Int32
				for nc := range chans {
					if nc.ChannelType() != "session" {
						_ = nc.Reject(ssh.UnknownChannelType, "unsupported")
						continue
					}
					n := channelsOnConn.Add(1)
					for {
						cur := maxChannelsPerConn.Load()
						if n <= cur || maxChannelsPerConn.CompareAndSwap(cur, n) {
							break
						}
					}
					if n > 1 {
						tornDown.Add(1)
						_ = nc.Reject(ssh.Prohibited, "single channel only")
						_ = sc.Close()
						return
					}
					ch, sreqs, err := nc.Accept()
					if err != nil {
						return
					}
					go func() {
						defer ch.Close()
						for req := range sreqs {
							switch req.Type {
							case "pty-req":
								_ = req.Reply(true, nil)
							case "shell":
								_ = req.Reply(true, nil)
								_, _ = io.WriteString(ch, "bastion$ ")
								go func() {
									buf := make([]byte, 256)
									for {
										if _, err := ch.Read(buf); err != nil {
											return
										}
									}
								}()
							case "exec":
								_ = req.Reply(true, nil)
								go func() {
									// Drain stdin (exec /bin/sh -s sends the script on stdin).
									_, _ = io.Copy(io.Discard, ch)
								}()
								// Stream combined metrics + details over the single exec channel.
								payload := "gop-stats-v2 3750 10000 1310720 655360 8388608 5242880 10.00\n" +
									"motty-details-begin\n" +
									"info\t4\t0.42\t0.30\t0.15\t11\t6.8.0\n" +
									"disk\t1048576\t524288\t524288\t50%\t0\t/\t100\t200\t1\n" +
									"net\teth0\t1000\t2000\n" +
									"proc\t42\t12.5\t3.0\t4096\tnginx\n" +
									"motty-details-end\n" +
									"gop-stats-v2 4125 11000 1441792 720896 8388608 5242880 11.00\n"
								_, _ = io.WriteString(ch, payload)
								// Keep the stream open until the client closes the monitor.
								_ = sc.Wait()
								return
							default:
								if req.WantReply {
									_ = req.Reply(false, nil)
								}
							}
						}
					}()
				}
			}()
		}
	}()

	hostAddr, portStr, _ := net.SplitHostPort(ln.Addr().String())
	var port uint16
	for _, c := range portStr {
		port = port*10 + uint16(c-'0')
	}

	_, options := newWorld(t)
	options.Dial = func(config sshconn.Config) Connection { return realConn{sshconn.Dial(config)} }
	options.Invalidate = func() {}
	state := newTestState(t, options)
	state.hosts = []Host{{
		ID:                 1,
		CatalogID:          "strict-bastion",
		Label:              "Strict Bastion",
		Protocol:           protocolSSH,
		Address:            hostAddr,
		Port:               port,
		User:               "tester",
		InteractiveOnly:    true,
		InteractiveAuxConn: true,
	}}
	state.openHostSession(state.hosts[0])
	waitUntil(t, state, "terminal live on strict bastion", func() bool {
		if state.modal == modalHostKey {
			state.Click(hitHostKeyTrust)
		}
		s, ok := state.sessionByIDPointer(state.activeSessionID)
		return ok && s.phase == sshconn.PhaseConnected && s.term != nil && s.term.live
	})
	session, _ := state.sessionByIDPointer(state.activeSessionID)

	// Open the real resource monitor against the strict single-channel bastion.
	state.showMonitor()
	waitUntil(t, state, "monitor ready with metrics and details", func() bool {
		if state.modal == modalHostKey {
			state.Click(hitHostKeyTrust)
		}
		return session.stats != nil && session.stats.state == remoteStatsReady && session.stats.panel.haveDetails
	})

	if session.stats.panel.worker != nil {
		t.Fatal("single-channel auxiliary monitor must not open a second DetailsWorker channel")
	}
	if session.stats.panel.data.CPUCount != 4 || len(session.stats.panel.data.Disks) != 1 {
		t.Fatalf("monitor details = %+v, want CPUCount=4 and 1 disk", session.stats.panel.data)
	}
	if maxChannelsPerConn.Load() != 1 || tornDown.Load() != 0 {
		t.Fatalf("strict single-channel violation: maxChannelsPerConn=%d tornDown=%d", maxChannelsPerConn.Load(), tornDown.Load())
	}
	if connSeq.Load() != 2 {
		t.Fatalf("connections opened = %d, want 2 (terminal + 1 monitor auxiliary)", connSeq.Load())
	}

	// Closing the monitor disconnects its auxiliary connection while keeping the terminal alive.
	state.closeMonitor()
	state.Wake()
	if session.phase != sshconn.PhaseConnected || session.conn.Status().Phase != sshconn.PhaseConnected {
		t.Fatalf("terminal disrupted after closing monitor: phase=%v", session.phase)
	}
}
