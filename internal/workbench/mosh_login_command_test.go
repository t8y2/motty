package workbench

import (
	"encoding/base64"
	"net"
	"strings"
	"testing"
	"time"

	"motty/internal/mosh"
	"motty/internal/sshconn"
)

func TestBootTerminalLoginCommandRunsAfterOutput(t *testing.T) {
	for _, tc := range []struct {
		name     string
		terminal hostTerminal
		want     string
	}{
		{name: "mosh", terminal: terminalMosh, want: "echo mosh-ready\r"},
		{name: "et", terminal: terminalET, want: "echo et-ready\r"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			world, options := newWorld(t)
			now := 10 * time.Second
			options.Now = func() time.Duration { return now }
			options.Invalidate = func() {}
			state := newTestState(t, options)
			state.hosts[0].LoginCommand = strings.TrimSuffix(tc.want, "\r")

			connection := connect(t, state, world)
			connection.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
			state.Wake()
			shell := connection.shell(t)
			session := &state.sessions[0]
			session.host.Terminal = tc.terminal
			session.term.integrated = false
			session.workspaceCommand = WorkspaceCommand{Command: "echo ignored-workspace"}
			session.term.armInitialization(state, session)

			if !session.term.initializing() {
				t.Fatalf("%s login command was not armed", tc.name)
			}
			if session.term.login.workspace != "" {
				t.Fatalf("%s workspace command = %q, want empty", tc.name, session.term.login.workspace)
			}

			shell.say("deploy@prod:~$ ")
			state.Wake()
			now += loginCommandQuiet + 50*time.Millisecond
			state.Wake()

			if got := shell.typed(); !strings.Contains(got, tc.want) {
				t.Fatalf("%s shell input = %q, want %q", tc.name, got, tc.want)
			}
			if strings.Contains(shell.typed(), "ignored-workspace") {
				t.Fatalf("%s shell unexpectedly ran workspace command: %q", tc.name, shell.typed())
			}
		})
	}
}

func TestMoshMultiLineLoginCommandRunsInOrder(t *testing.T) {
	world, options := newWorld(t)
	now := 10 * time.Second
	options.Now = func() time.Duration { return now }
	options.Invalidate = func() {}
	state := newTestState(t, options)
	state.hosts[0].LoginCommand = "echo first\necho second"

	connection := connect(t, state, world)
	connection.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	shell := connection.shell(t)
	session := &state.sessions[0]
	session.host.Terminal = terminalMosh
	session.term.integrated = false
	session.term.armInitialization(state, session)

	shell.say("deploy@prod:~$ ")
	state.Wake()
	now += loginCommandQuiet + 50*time.Millisecond
	state.Wake()
	if got := shell.typed(); got != "echo first\r" {
		t.Fatalf("after first step input = %q, want %q", got, "echo first\r")
	}

	shell.say("echo first\r\nfirst\r\ndeploy@prod:~$ ")
	state.Wake()
	now += loginCommandQuiet + 50*time.Millisecond
	state.Wake()
	if got := shell.typed(); got != "echo first\recho second\r" {
		t.Fatalf("after second step input = %q, want %q", got, "echo first\recho second\r")
	}
}

func TestMoshWaitingNoticeDoesNotTriggerLoginCommand(t *testing.T) {
	world, options := newWorld(t)
	now := 10 * time.Second
	options.Now = func() time.Duration { return now }
	options.Invalidate = func() {}
	state := newTestState(t, options)
	state.hosts[0].LoginCommand = "echo first\necho second"

	socket, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	blackhole, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		socket.Close()
		t.Fatal(err)
	}
	defer blackhole.Close()

	client, err := mosh.Dial(mosh.Config{
		Conn:   socket,
		Server: blackhole.LocalAddr().(*net.UDPAddr),
		Key:    "AAAAAAAAAAAAAAAAAAAAAA",
		Cols:   80,
		Rows:   24,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	connection := connect(t, state, world)
	connection.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	session := &state.sessions[0]
	session.host.Terminal = terminalMosh
	session.term.integrated = false
	oldShell := session.term.shell
	if oldShell != nil {
		oldShell.Close()
	}
	ms := newMoshShell(client, nil, state.messages.Tools)
	session.term.shell = ms
	session.term.armInitialization(state, session)

	ms.noticeIfSilent()
	state.Wake()
	now += loginCommandExecTimeout + time.Second
	state.Wake()

	if !session.term.initializing() {
		t.Fatal("local MoshWaiting notice prematurely consumed or aborted the pending login command")
	}
	if session.term.login.seen {
		t.Fatal("local MoshWaiting notice marked remote output as seen")
	}
	if session.term.login.armedAt != 0 {
		t.Fatalf("armedAt = %v while mosh link is still silent, want 0", session.term.login.armedAt)
	}
	if got := session.LoginCommandAborted(); got != "" {
		t.Fatalf("multi-line login command aborted before first UDP datagram: %q", got)
	}
	if !client.LastRecv().IsZero() {
		t.Fatal("expected no UDP response from silent peer")
	}
}

func TestMoshAckAfterWaitingNoticeWithoutRemoteOutputDoesNotTriggerLoginCommand(t *testing.T) {
	world, options := newWorld(t)
	now := 10 * time.Second
	options.Now = func() time.Duration { return now }
	options.Invalidate = func() {}
	state := newTestState(t, options)
	state.hosts[0].LoginCommand = "echo first\necho second"

	key := make([]byte, 16)
	keyB64 := base64.RawStdEncoding.EncodeToString(key)
	serverOCB, err := mosh.NewOCB(key)
	if err != nil {
		t.Fatal(err)
	}
	serverConn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer serverConn.Close()

	clientConn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	clientAddr := clientConn.LocalAddr().(*net.UDPAddr)

	client, err := mosh.Dial(mosh.Config{
		Conn:   clientConn,
		Server: serverConn.LocalAddr().(*net.UDPAddr),
		Key:    keyB64,
		Cols:   80,
		Rows:   24,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	connection := connect(t, state, world)
	connection.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	session := &state.sessions[0]
	session.host.Terminal = terminalMosh
	session.term.integrated = false
	if oldShell := session.term.shell; oldShell != nil {
		oldShell.Close()
	}
	ms := newMoshShell(client, nil, state.messages.Tools)
	session.term.shell = ms
	session.term.armInitialization(state, session)

	// Queue the local waiting notice while no remote datagrams have arrived.
	ms.noticeIfSilent()

	// Send a valid encrypted server state with a NEW state number (1) and no
	// visible screen content. The client's first presented state always emits
	// full-repaint escape sequences (clear/cursor), even when the screen is blank.
	server := mosh.NewTransport(serverOCB, true, nil)
	serverNow := time.Now()
	blankMsg := mosh.MarshalHostMessage([]mosh.HostInstruction{{Width: 80, Height: 24}})
	server.SetPending(serverNow, blankMsg)
	pkts := server.Tick(serverNow.Add(time.Second))
	if len(pkts) == 0 {
		t.Fatal("expected server blank state datagram")
	}
	for _, pkt := range pkts {
		if _, err := serverConn.WriteTo(pkt, clientAddr); err != nil {
			t.Fatal(err)
		}
	}

	deadline := time.Now().Add(2 * time.Second)
	for client.LastRecv().IsZero() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if client.LastRecv().IsZero() {
		t.Fatal("expected blank server state to update client.LastRecv()")
	}

	// Drain the queued local waiting notice and the blank full repaint, then
	// advance past both quiet and exec timeouts.
	state.Wake()
	now += loginCommandQuiet + 50*time.Millisecond
	state.Wake()
	now += loginCommandExecTimeout + time.Second
	state.Wake()

	if ms.hasRemoteOutput() {
		t.Fatal("blank state with new state number marked remote output as visible")
	}
	if session.term.login.seen {
		t.Fatal("blank state or local MoshWaiting notice marked remote output as seen")
	}
	if session.term.login.armedAt != 0 {
		t.Fatalf("armedAt = %v with no visible remote output, want 0", session.term.login.armedAt)
	}
	if !session.term.initializing() {
		t.Fatal("login command was prematurely consumed or aborted without visible remote output")
	}
	if got := session.LoginCommandAborted(); got != "" {
		t.Fatalf("multi-line login command aborted without visible remote output: %q", got)
	}
}

func TestMoshRealShellRunsLoginCommandAfterPrompt(t *testing.T) {
	world, options := newWorld(t)
	now := 10 * time.Second
	options.Now = func() time.Duration { return now }
	options.Invalidate = func() {}
	state := newTestState(t, options)
	state.hosts[0].LoginCommand = "echo mosh-prompt-ok"

	key := make([]byte, 16)
	keyB64 := base64.RawStdEncoding.EncodeToString(key)
	serverOCB, err := mosh.NewOCB(key)
	if err != nil {
		t.Fatal(err)
	}
	serverConn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer serverConn.Close()

	clientConn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	clientAddr := clientConn.LocalAddr().(*net.UDPAddr)

	client, err := mosh.Dial(mosh.Config{
		Conn:   clientConn,
		Server: serverConn.LocalAddr().(*net.UDPAddr),
		Key:    keyB64,
		Cols:   80,
		Rows:   24,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	connection := connect(t, state, world)
	connection.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	session := &state.sessions[0]
	session.host.Terminal = terminalMosh
	session.term.integrated = false
	if oldShell := session.term.shell; oldShell != nil {
		oldShell.Close()
	}
	ms := newMoshShell(client, nil, state.messages.Tools)
	session.term.shell = ms
	session.term.armInitialization(state, session)

	server := mosh.NewTransport(serverOCB, true, nil)
	serverNow := time.Now()
	promptMsg := mosh.MarshalHostMessage([]mosh.HostInstruction{{Hoststring: []byte("deploy@prod:~$ ")}})
	server.SetPending(serverNow, promptMsg)
	pkts := server.Tick(serverNow.Add(time.Second))
	if len(pkts) == 0 {
		t.Fatal("expected server prompt datagram")
	}
	for _, pkt := range pkts {
		if _, err := serverConn.WriteTo(pkt, clientAddr); err != nil {
			t.Fatal(err)
		}
	}

	// Wait until the real moshShell drains visible prompt text.
	deadline := time.Now().Add(2 * time.Second)
	for !ms.hasRemoteOutput() && time.Now().Before(deadline) {
		state.Wake()
		time.Sleep(5 * time.Millisecond)
	}
	if !ms.hasRemoteOutput() {
		t.Fatal("expected moshShell to report visible remote output after prompt frame")
	}
	if !session.term.login.seen {
		t.Fatal("expected login command to observe remote prompt output")
	}

	if !strings.Contains(session.term.screen.RowText(0), "deploy@prod:~$") {
		t.Fatalf("screen row 0 = %q, want prompt", session.term.screen.RowText(0))
	}

	now += loginCommandQuiet + 50*time.Millisecond
	state.Wake()

	if ms.LastInputID() != 1 {
		t.Fatalf("moshShell LastInputID = %d, want 1", ms.LastInputID())
	}
	if !session.term.inputSent {
		t.Fatal("expected session.term.inputSent to be true after login command send")
	}
	if session.term.initializing() {
		t.Fatal("expected single-line login command to finish initializing after send")
	}
	if session.term.login.paused {
		t.Fatal("expected login command not to be paused")
	}
	if got := session.LoginCommandAborted(); got != "" {
		t.Fatalf("login command unexpectedly aborted: %q", got)
	}
}

func TestBootTerminalLoginCommandYieldsToTyping(t *testing.T) {
	for _, kind := range []hostTerminal{terminalMosh, terminalET} {
		world, options := newWorld(t)
		now := 10 * time.Second
		options.Now = func() time.Duration { return now }
		options.Invalidate = func() {}
		state := newTestState(t, options)
		connection := connect(t, state, world)
		connection.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
		state.Wake()
		shell := connection.shell(t)
		session := &state.sessions[0]
		session.host.Terminal = kind
		session.host.LoginCommand = "echo ready"
		term := session.term
		term.integrated = false
		term.armInitialization(state, session)
		shell.say("deploy@prod:~$ ")
		state.Wake()
		if !term.initializing() || !term.send([]byte("echo ")) {
			t.Fatalf("%v: expected typing while login command pending", kind)
		}
		shell.say("echo ")
		state.Wake()
		now += loginCommandQuiet + time.Second
		state.Wake()
		if got := shell.typed(); got != "echo " || term.initializing() {
			t.Fatalf("%v: user input %q, still initializing=%v", kind, got, term.initializing())
		}
	}
}
