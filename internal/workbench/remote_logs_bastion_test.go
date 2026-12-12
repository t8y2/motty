//go:build darwin || windows || linux

package workbench

import (
	"context"
	"errors"
	"testing"
	"time"

	"motty/internal/sshconn"

	"github.com/vivaui/viva/ui"
)

// waitRemoteLogSnapshot polls the view's buffer until done, returning the last
// snapshot. Tests use it because the stream runs on its own goroutine.
func waitRemoteLogSnapshot(t testing.TB, view *remoteLogView) remoteLogSnapshot {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for {
		var snapshot remoteLogSnapshot
		view.buffer.snapshot(&snapshot)
		if snapshot.done {
			return snapshot
		}
		if time.Now().After(deadline) {
			t.Fatal("the log stream did not finish")
		}
		time.Sleep(time.Millisecond)
	}
}

// A JumpServer/KoKo in interactive menu mode accepts the auxiliary command
// channel and prints "No PTY requested." instead of running the command. That
// text is the gateway's own message, not a log line, and the panel must say the
// server only offers interactive sessions rather than show it as content
// (issue #2881).
func TestRemoteLogsJumpServerPseudoAcceptedExecShowsGuidance(t *testing.T) {
	state, _, fake, _ := liveSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	session.serverVersion = "SSH-2.0-Go"
	fake.streamCommand = func(_ context.Context, _ string, _ int, line func([]byte) bool) error {
		line([]byte("No PTY requested.\n"))
		return nil
	}

	path := remoteLogPath{Name: "App", Path: "/var/log/app.log"}
	view := &remoteLogView{follow: true, height: 360, pathSplit: ui.SplitterState{Pos: 280}}
	session.remoteLogs = view
	state.followRemoteLog(session, view, path)
	defer session.stopRemoteLogs()

	snapshot := waitRemoteLogSnapshot(t, view)
	if !errors.Is(snapshot.err, sshconn.ErrCommandRefused) {
		t.Fatalf("log stream error = %v, want a command refusal", snapshot.err)
	}
	if len(snapshot.lines) != 0 {
		t.Fatalf("the gateway's own text leaked into the log: %q", snapshot.lines)
	}

	view.buffer.snapshot(&view.snapshot)
	status, _, retry, shown := state.remoteLogStatus(session, view)
	if !shown || retry {
		t.Fatalf("refusal status shown=%v retry=%v, want shown without retry", shown, retry)
	}
	if status != state.messages.RemoteLogs.Unavailable {
		t.Fatalf("status = %q, want the bastion guidance %q", status, state.messages.RemoteLogs.Unavailable)
	}
}

// A server that refuses the command channel outright reports the same guidance,
// whatever its banner names.
func TestRemoteLogsCommandRefusedShowsGuidance(t *testing.T) {
	state, _, fake, _ := liveSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	fake.streamCommand = func(context.Context, string, int, func([]byte) bool) error {
		return sshconn.ErrCommandRefused
	}

	path := remoteLogPath{Name: "App", Path: "/var/log/app.log"}
	view := &remoteLogView{follow: true, height: 360, pathSplit: ui.SplitterState{Pos: 280}}
	session.remoteLogs = view
	state.followRemoteLog(session, view, path)
	defer session.stopRemoteLogs()

	snapshot := waitRemoteLogSnapshot(t, view)
	if !errors.Is(snapshot.err, sshconn.ErrCommandRefused) {
		t.Fatalf("log stream error = %v, want a command refusal", snapshot.err)
	}
	view.buffer.snapshot(&view.snapshot)
	if status, _, retry, _ := state.remoteLogStatus(session, view); status != state.messages.RemoteLogs.Unavailable || retry {
		t.Fatalf("status = %q retry=%v, want the bastion guidance without retry", status, retry)
	}
}

// A known gateway that does run the command (a banner named "Go" but a real
// exec channel) must keep showing its log: only a stream that never reaches the
// file is treated as a refusal.
func TestRemoteLogsGatewayThatRunsTheCommandStillFollows(t *testing.T) {
	state, _, fake, _ := liveSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	session.serverVersion = "SSH-2.0-Go"
	fake.streamCommand = func(ctx context.Context, _ string, _ int, line func([]byte) bool) error {
		line([]byte("\n"))
		line([]byte("real log line\n"))
		<-ctx.Done()
		return ctx.Err()
	}

	path := remoteLogPath{Name: "App", Path: "/var/log/app.log"}
	view := &remoteLogView{follow: true, height: 360, pathSplit: ui.SplitterState{Pos: 280}}
	session.remoteLogs = view
	state.followRemoteLog(session, view, path)
	defer session.stopRemoteLogs()

	deadline := time.Now().Add(time.Second)
	for {
		var snapshot remoteLogSnapshot
		view.buffer.snapshot(&snapshot)
		if snapshot.err != nil {
			t.Fatalf("a working gateway log was refused: %v", snapshot.err)
		}
		if snapshot.ready && len(snapshot.lines) == 1 && snapshot.lines[0] == "real log line" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the log line did not reach the panel: %q", snapshot.lines)
		}
		time.Sleep(time.Millisecond)
	}
}
