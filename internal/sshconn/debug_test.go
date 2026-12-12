package sshconn

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func TestConnectionDebugStatusDoesNotPrintCredentialsOrPrompts(t *testing.T) {
	status := Status{
		ConnectionGeneration: 7,
		Phase:                PhasePasswordPrompt,
		EndpointRole:         EndpointProxyJump,
		Attempt:              2,
		Round:                3,
		Exchange:             4,
		Method:               "password",
		ServerVersion:        "SSH-2.0-OpenSSH_9.9",
		Negotiated:           Negotiated{KeyExchange: "curve25519-sha256", HostKey: "ssh-ed25519", Cipher: "aes128-gcm@openssh.com"},
		Questions:            []Question{{Text: "Password for alice:", Context: "bastion.example", Secret: true}},
		Banner:               "private login banner",
		IdentityPath:         "/home/alice/.ssh/id_ed25519",
		AgentErr:             errors.New("dial unix /run/user/1000/agent.sock: permission denied"),
		Skipped:              []string{"/home/alice/.ssh/id_ed25519 (permission denied)"},
		Err:                  errors.New("authentication failed for alice at bastion.example.com via /Users/alice/.ssh/config"),
	}
	line := connectionDebugStatus(status)
	for _, private := range []string{"Password for alice", "bastion.example", "private login banner", "/home/alice", "/Users/alice", "authentication failed for alice", "agent.sock", "permission denied"} {
		if strings.Contains(line, private) {
			t.Errorf("debug line names %q: %s", private, line)
		}
	}
	for _, want := range []string{"gen=7", "phase=password-prompt", "role=jump", "attempt=2", "round=3", "exchange=4", "method=password", "server=SSH-2.0-OpenSSH_9.9", "agent=unavailable", "skipped=1", "error=other"} {
		if !strings.Contains(line, want) {
			t.Errorf("debug line lacks %q: %s", want, line)
		}
	}
}

func TestConnectionDebugStatusUsesKnownErrorKinds(t *testing.T) {
	for _, test := range []struct {
		err  error
		kind string
	}{
		{ErrCanceled, "canceled"},
		{ErrHostKeyRejected, "host-key-rejected"},
		{ErrHostKeyChanged, "host-key-changed"},
		{ErrAuthFailed, "auth-failed"},
		{ErrDisconnected, "disconnected"},
		{ErrKeepAliveTimeout, "keepalive-timeout"},
		{errors.New("private detail"), "other"},
	} {
		if got := errorKind(test.err); got != test.kind {
			t.Errorf("errorKind(%v) = %q, want %q", test.err, got, test.kind)
		}
	}
}

func TestConnectionDebugStatusNamesEveryPhase(t *testing.T) {
	for phase := PhaseConnecting; phase <= PhaseClosed; phase++ {
		if name := phaseName(phase); strings.HasPrefix(name, "phase-") {
			t.Errorf("phase %d has no name: %s", phase, name)
		}
	}
}

func TestNotifyWritesOneDebugLinePerStatusVersion(t *testing.T) {
	var lines []string
	conn := &Conn{config: Config{DebugLog: func(format string, args ...any) {
		lines = append(lines, format)
	}}}
	conn.update(func(status *Status) { status.Phase = PhaseConnecting })
	conn.notify() // no version change: no second line
	conn.update(func(status *Status) { status.Phase = PhaseConnected })
	if len(lines) != 2 {
		t.Fatalf("wrote %d lines, want one per status change: %v", len(lines), lines)
	}
}

func TestNotifyFollowsTheRuntimeSwitchPerLine(t *testing.T) {
	enabled := false
	var lines []string
	conn := &Conn{config: Config{
		DebugLog:     func(format string, args ...any) { lines = append(lines, format) },
		DebugEnabled: func() bool { return enabled },
	}}
	conn.update(func(status *Status) { status.Phase = PhaseConnecting })
	if len(lines) != 0 {
		t.Fatalf("wrote %d lines with logging off: %v", len(lines), lines)
	}
	enabled = true
	conn.update(func(status *Status) { status.Phase = PhaseConnected })
	if len(lines) != 1 {
		t.Fatalf("wrote %d lines after enabling: %v", len(lines), lines)
	}
	enabled = false
	conn.update(func(status *Status) { status.Phase = PhaseClosed })
	if len(lines) != 1 {
		t.Fatalf("wrote %d lines after disabling: %v", len(lines), lines)
	}
}

func TestDebugTraceKeepsOnlyTheRecentLinesForTheConnectionLog(t *testing.T) {
	conn := &Conn{config: Config{DebugLog: func(string, ...any) {}}}
	for index := 0; index <= maxDebugTraceLines+5; index++ {
		conn.update(func(status *Status) { status.ServerVersion = "v" + strconv.Itoa(index) })
	}
	trace := conn.DebugTrace()
	if len(trace) != maxDebugTraceLines {
		t.Fatalf("trace kept %d lines, want %d", len(trace), maxDebugTraceLines)
	}
	if !strings.Contains(trace[len(trace)-1], "v"+strconv.Itoa(maxDebugTraceLines+5)) {
		t.Fatalf("trace ends at %q", trace[len(trace)-1])
	}
}

func TestConcurrentNotifyWritesDebugLinesInVersionOrder(t *testing.T) {
	var mu sync.Mutex
	var written []string
	conn := &Conn{config: Config{DebugLog: func(format string, args ...any) {
		mu.Lock()
		written = append(written, fmt.Sprintf(format, args...))
		mu.Unlock()
	}}}
	const updates = 64
	var wg sync.WaitGroup
	for index := 0; index < updates; index++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			conn.update(func(status *Status) { status.Round++ })
		}()
	}
	wg.Wait()
	trace := conn.DebugTrace()
	if len(trace) != len(written) {
		t.Fatalf("trace has %d lines, writer saw %d", len(trace), len(written))
	}
	for index, line := range written {
		if line != trace[index] {
			t.Fatalf("writer line %d = %q, trace = %q", index, line, trace[index])
		}
	}
}
