package workbench

import (
	"strings"
	"testing"

	"motty/internal/sshconn"
)

// A server that refuses a probe while the connection stays up confines the
// host as soon as the refusal is reported, not only when the transport later
// closes, and says so once on the screen.
func TestALiveProbeRefusalConfinesTheHostAtOnce(t *testing.T) {
	world, options := newWorld(t)
	options.Invalidate = func() {}
	state := newTestState(t, options)
	connection := connect(t, state, world)
	connection.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseConnected
		status.Method = "password"
		status.ServerVersion = "SSH-2.0-OpenSSH_9.6p1"
	})
	state.Wake()
	if state.hosts[0].InteractiveOnly {
		t.Fatal("the host was confined before the server refused a probe")
	}
	connection.set(func(status *sshconn.Status) { status.ProbeRefused = true })
	state.Wake()
	if !state.hosts[0].InteractiveOnly || !state.sessions[0].host.InteractiveOnly {
		t.Fatal("the refusal while connected did not confine the host")
	}
	screen := state.sessions[0].term.screen.Text()
	if !strings.Contains(screen, state.messages.ConnProbeRefused) {
		t.Fatalf("the user was not told why the host was confined: %q", screen)
	}
	if strings.Count(screen, state.messages.ConnProbeRefused) != 1 {
		t.Fatalf("the notice was written more than once: %q", screen)
	}
	again := New(state.options)
	defer again.Close()
	if len(again.hosts) == 0 || !again.hosts[0].InteractiveOnly {
		t.Fatal("the confinement was not saved")
	}
}

// The file panel explains that interactive-session-only mode does not open it
// instead of showing the raw internal error.
func TestSFTPPanelExplainsInteractiveOnlyMode(t *testing.T) {
	state, _, fake, _ := liveSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	fake.mu.Lock()
	fake.sftpErr = sshconn.ErrInteractiveOnly
	fake.mu.Unlock()
	state.Click(hitSFTPOpen)
	waitSFTP(t, state, session, func(view *sftpView) bool { return view.errorText != "" })
	want := strings.Replace(state.messages.SFTPErrorFmt, "%s", state.messages.SFTPErrInteractiveOnly, 1)
	if session.files.errorText != want {
		t.Fatalf("file panel error = %q, want %q", session.files.errorText, want)
	}
}
