package workbench

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
	"golang.org/x/crypto/ssh"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

// A server that refuses a probe while the connection stays up stops receiving
// background commands as soon as the refusal is reported, is told so once, and
// keeps its file transfers: refusing exec does not prove SFTP is unavailable.
func TestALiveProbeRefusalStopsProbesButKeepsFiles(t *testing.T) {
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
	if state.hosts[0].ProbesRefused {
		t.Fatal("the host stopped probes before the server refused one")
	}
	connection.set(func(status *sshconn.Status) { status.ProbeRefused = true })
	state.Wake()
	if !state.hosts[0].ProbesRefused || !state.sessions[0].host.ProbesRefused {
		t.Fatal("the refusal while connected did not stop background probes")
	}
	if state.hosts[0].InteractiveOnly || state.sessions[0].host.InteractiveOnly {
		t.Fatal("a live exec refusal confined the host and disabled its file transfers")
	}
	screen := state.sessions[0].term.screen.Text()
	if !strings.Contains(screen, state.messages.ConnProbesRefused) {
		t.Fatalf("the user was not told the server refused probes: %q", screen)
	}
	if strings.Count(screen, state.messages.ConnProbesRefused) != 1 {
		t.Fatalf("the notice was written more than once: %q", screen)
	}
	again := New(state.options)
	defer again.Close()
	if len(again.hosts) == 0 || !again.hosts[0].ProbesRefused || again.hosts[0].InteractiveOnly {
		t.Fatal("the refused-probe fact was not saved without confining the host")
	}
}

// A remote listing that fails shows its error in the workspace's empty list
// instead of claiming the folder is empty.
func TestSFTPWorkspaceShowsListingErrorInsteadOfEmpty(t *testing.T) {
	state, source, fake, _ := openTestSFTP(t)
	localDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(localDir, "local.txt"), []byte("local\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	fake.sftpErr = sshconn.ErrInteractiveOnly
	fake.mu.Unlock()
	state.openSFTPWindow(source)
	w := state.sftpWorkspace
	local, remote := w.visibleTabOn(0), w.visibleTabOn(1)
	w.navigateTab(local, localDir)
	waitSFTPWorkspace(t, state, func() bool {
		return remote.view != nil && !remote.view.busy && local.pendingLocal == "" && len(local.folder().rows) == 1
	})
	want := strings.Replace(state.messages.SFTPErrorFmt, "%s", state.messages.SFTPErrInteractiveOnly, 1)
	if got := w.listingErrorText(remote); got != want {
		t.Fatalf("workspace listing error = %q, want %q", got, want)
	}
	var canvas gfx.Canvas
	prev := state.activeSection
	state.activeSection = sectionSFTP
	state.Paint(&canvas, gfx.Size{Width: 1280, Height: 800})
	state.activeSection = prev
	joined := ""
	for _, text := range canvas.Texts() {
		joined += text.Value + "\n"
	}
	if !strings.Contains(joined, want) {
		t.Fatalf("workspace did not show the listing error %q:\n%s", want, joined)
	}
	if strings.Contains(joined, state.messages.SFTPEmpty) {
		t.Fatalf("workspace showed the empty-directory label for a failed listing:\n%s", joined)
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

type interactiveSFTPConn struct{ *fakeConn }

func (interactiveSFTPConn) InteractiveSFTP() bool { return true }

func TestInteractiveSFTPRefusalDoesNotTrySCPOrRedial(t *testing.T) {
	refused := errors.New("subsystem request failed")
	for _, mode := range []transferMode{transferAuto, transferSCP, transferSFTP} {
		conn := interactiveSFTPConn{&fakeConn{sftpErr: refused}}
		if _, err := openRemoteFiles(conn, mode); err != refused || conn.sftpOpens != 1 || conn.scpOpens != 0 {
			t.Fatalf("mode %v: error %v, SFTP opens %d, SCP opens %d", mode, err, conn.sftpOpens, conn.scpOpens)
		}
	}
	state, world, _ := launchTestState(t)
	s := &Session{interactiveOnly: true, interactiveSFTP: true}
	view := &sftpView{transport: &filesTransport{}}
	result := sftpclient.Result{Operation: sftpclient.OperationList, Err: &ssh.OpenChannelError{Reason: ssh.Prohibited}}
	if !needsSeparateFileConnection(result) || state.separateFileConnection(s, view, result) || len(world.configs) != 0 {
		t.Fatal("a refused file channel on the gateway must not trigger a separate login")
	}
}

func TestInteractiveSFTPLaunchIsManualAndSessionScoped(t *testing.T) {
	for _, args := range [][]string{
		{"--interactive-only=sftp", "deploy@prod.example.com"},
		{"/SSH2", "prod.example.com", "/L", "deploy", "--interactive-only=sftp"},
		{"--interactive-only=sftp", "ssh://deploy@prod.example.com"},
	} {
		state, world, _ := launchTestState(t)
		state.sftpPanelAutoOpen = true
		state.Launch(args)
		state.Wake()
		if state.modal == modalOpenLink {
			state.Click(hitLaunchConnect)
			state.Wake()
		}
		if len(world.configs) != 1 || !world.configs[0].InteractiveOnly || !world.configs[0].InteractiveSFTP || !world.configs[0].KeepAlive.UseTCP {
			t.Fatalf("%v did not start an interactive SFTP session with TCP keepalive", args)
		}
		session := &state.sessions[0]
		if state.filesPanelShown() || session.needsFilePanelWorker() || state.pathCompletionFor(session) != nil {
			t.Fatal("an automatic panel or path completion could open the gateway's SFTP channel")
		}
		if state.hosts[0].InteractiveOnly || state.hosts[0].InteractiveSFTP || session.matchesFileHost(state.hosts[0]) {
			t.Fatal("temporary file policy leaked into the saved host or its connection pool")
		}
	}
}

func TestInteractiveSFTPHostRoundTripAndStrictOverride(t *testing.T) {
	state, world, _ := launchTestState(t)
	state.editor.load(state.hosts[0])
	state.clickHostProtocol(hitDialogInteractiveOnly)
	state.clickHostProtocol(hitDialogInteractiveSFTP)
	saved := state.editor.host(state.hosts[0].ID).transport()
	host := &state.hosts[0]
	if !host.applyTransport(saved) || !host.InteractiveOnly || !host.InteractiveSFTP {
		t.Fatal("saved interactive SFTP host lost its policy")
	}
	state.Launch([]string{"--interactive-only", "deploy@prod.example.com"})
	state.Wake()
	if len(world.configs) != 1 || !world.configs[0].InteractiveOnly || world.configs[0].InteractiveSFTP || !host.InteractiveSFTP {
		t.Fatal("a strict launch must override saved SFTP access for this session only")
	}
	saved.DeviceConsole = true
	if !host.applyTransport(saved) || host.InteractiveSFTP {
		t.Fatal("a device console must never opt into SFTP")
	}
}
