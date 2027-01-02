package workbench

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"motty/internal/i18n"
	"motty/internal/localshell"
	"motty/internal/remotestats"
	"motty/internal/remotetools"
	"motty/internal/shellkind"
	"motty/internal/sshconn"
	"motty/internal/systemproxy"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

func TestShellFailureLineNamesUnsupportedPseudoConsole(t *testing.T) {
	state := &State{messages: i18n.For(i18n.English)}
	unsupported := fmt.Errorf("wrapped: %w", localshell.ErrPseudoConsoleUnsupported)
	if got, want := state.shellFailureLine(unsupported), state.messages.ConnLocalShellUnsupported; got != want {
		t.Fatalf("unsupported ConPTY failure = %q, want %q", got, want)
	}
	other := errors.New("program missing")
	if got, want := state.shellFailureLine(other), fmt.Sprintf(state.messages.ConnShellFailedFmt, other); got != want {
		t.Fatalf("other shell failure = %q, want %q", got, want)
	}
}

func TestLocalShellOpeningDoesNotBlockTheWindow(t *testing.T) {
	conn := newLocalConn("shell", networkProxyDirect)
	conn.backgroundShell = true
	opener, ok := interface{}(conn).(slowShellOpener)
	if !ok || !opener.opensShellSlowly() {
		t.Fatal("local shell opening must use the background shell path")
	}
}

func TestInitialLocalRestorePublishesTextInputBeforeTheFirstWindowWake(t *testing.T) {
	options := testOptions(t)
	previous := newTestState(t, options)
	ids := previous.restoreSessions([]savedSession{{Local: true}}, 1)
	previous.restoreWorkspaceDeck(nil, ids)
	previous.activeSection = sectionTerminal
	previous.save()
	state := newTestState(t, options)
	closeShells(t, state)
	state.PrepareInitialLocalSessions()
	session := &state.sessions[0]
	if session.restored || session.term == nil {
		t.Fatalf("initial local session = restored %v, term %v", session.restored, session.term != nil)
	}
	// openWorkbenchWindow prepaints the canvas before passing it to Viva.
	var canvas gfx.Canvas
	size := gfx.Size{Width: 1400, Height: 900}
	state.Paint(&canvas, size)
	driver, err := app.NewDriver(state.WindowConfig(app.Config{
		Width: 1400, Height: 900, Paint: state.Paint, Tree: Tree(), TextInput: state.TerminalInput,
	}), &canvas)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(driver.Close)
	if focus := driver.Snapshot().Focused; focus.IsZero() || focus != state.activeTerminalFocusHit() {
		t.Fatalf("first frame focused %v, want the restored terminal %v", focus, state.activeTerminalFocusHit())
	}
	if session.term.shell != nil {
		t.Fatal("the first frame waited for the shell")
	}
	session.term.recording.start(state.now())
	if err := driver.Compose("ni"); err != nil {
		t.Fatalf("first frame cannot start composition: %v", err)
	}
	if preedit := session.term.preedit; !preedit.Composing || preedit.Value != "ni" {
		t.Fatalf("first frame composition = %+v", preedit)
	}
	waitUntil(t, state, "local shell attachment", func() bool { return session.term.shell != nil || session.err != nil })
	if session.err != nil {
		t.Fatal(session.err)
	}
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if preedit := session.term.preedit; !preedit.Composing || preedit.Value != "ni" {
		t.Fatalf("shell attachment changed composition: %+v", preedit)
	}
	if err := driver.Type("你"); err != nil {
		t.Fatal(err)
	}
	var input strings.Builder
	for i, e := range session.term.recording.events {
		if e.direction == terminalRecordingInput {
			input.Write(session.term.recording.eventData(i))
		}
	}
	if got := input.String(); got != "你" {
		t.Fatalf("input accepted by the shell = %q, want one committed character", got)
	}
}

func localShellOutput(t *testing.T, state *State, session *Session, want string) {
	t.Helper()
	deadline := time.Now().Add(waitBudget())
	for time.Now().Before(deadline) {
		state.Wake()
		if session.term != nil && strings.Contains(screenText(state, 0), want) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("local terminal never showed %q; screen: %q", want, screenText(state, 0))
}

func openLocal(t testing.TB) (*State, *Session) {
	t.Helper()
	skipWithoutUnixShell(t)
	state := newTestState(t, testOptions(t))
	state.options.Invalidate = func() {}
	state.Click(hitHostsLocalTerminal)
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok {
		t.Fatal("no local session opened")
	}
	t.Cleanup(func() {
		if session.term != nil && session.term.shell != nil {
			session.term.shell.Close()
		}
	})
	return state, session
}

func TestLocalTerminalRunsAShellOnThisComputerWithoutDialing(t *testing.T) {
	skipWithoutUnixShell(t)
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.Click(hitHostsLocalTerminal)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	if session == nil || !session.isLocal() {
		t.Fatalf("session = %+v", session)
	}
	if len(world.conns) != 0 {
		t.Fatalf("a local terminal dialed %d connections", len(world.conns))
	}
	if session.phase != sshconn.PhaseConnected && session.conn.Status().Phase != sshconn.PhaseConnected {
		t.Fatal("a local terminal is not connected from the start")
	}
	t.Cleanup(func() {
		if session.term != nil && session.term.shell != nil {
			session.term.shell.Close()
		}
	})
	state.Wake()
	if session.term == nil || session.term.shell == nil {
		t.Fatal("no shell was started")
	}
	session.term.send([]byte("echo local-$((20+22))\n"))
	localShellOutput(t, state, session, "local-42")
}

func TestLocalTerminalGetsVaultSSHAgentEnvironment(t *testing.T) {
	conn := newLocalConn("/bin/sh", networkProxyDirect)
	conn.sshAgentAddress = "/tmp/motty-agent.sock"
	if got := conn.shellConfig(sshconn.ShellConfig{}, "linux").Env; !slices.Contains(got, "SSH_AUTH_SOCK=/tmp/motty-agent.sock") {
		t.Fatalf("local shell environment = %q", got)
	}
	conn.shell = localshell.WSLShell("Ubuntu")
	if got := conn.shellConfig(sshconn.ShellConfig{}, "windows").Env; got != nil {
		t.Fatalf("WSL shell inherited a host agent socket: %q", got)
	}
}

func TestLocalTerminalNetworkProxyEnvironment(t *testing.T) {
	direct := newLocalConn("", networkProxyDirect)
	direct.lookupSystemProxy = func() systemproxy.Settings {
		t.Fatal("direct mode read the system proxy")
		return systemproxy.Settings{}
	}
	// Direct sets nothing, so what the shell inherits stays.
	if got := direct.shellConfig(sshconn.ShellConfig{}, "windows").Env; got != nil {
		t.Fatalf("direct environment = %q, want none", got)
	}

	system := newLocalConn("", networkProxySystem)
	called := false
	proxy := systemproxy.Settings{HTTP: "http://127.0.0.1:10808", HTTPS: "http://127.0.0.1:10808", Bypass: "localhost"}
	system.lookupSystemProxy = func() systemproxy.Settings {
		called = true
		return proxy
	}
	if got, want := system.shellConfig(sshconn.ShellConfig{}, "windows").Env, systemproxy.Environment(proxy); !called || !slices.Equal(got, want) {
		t.Fatalf("system environment = %q, want %q; lookup called = %v", got, want, called)
	}

	// No system proxy leaves what the shell inherits (a user's own
	// HTTP_PROXY, say) alone instead of clearing it.
	proxy = systemproxy.Settings{Bypass: "localhost"}
	if got := system.shellConfig(sshconn.ShellConfig{}, "windows").Env; got != nil {
		t.Fatalf("environment without a system proxy = %q", got)
	}

	for _, mode := range []networkProxyMode{networkProxySystem, networkProxyDirect} {
		wsl := newLocalConn(localshell.WSLShell("Ubuntu"), mode)
		wsl.lookupSystemProxy = func() systemproxy.Settings {
			t.Fatal("a WSL terminal read the system proxy")
			return systemproxy.Settings{}
		}
		if got := wsl.shellConfig(sshconn.ShellConfig{}, "windows").Env; got != nil {
			t.Fatalf("WSL environment in %v mode = %q", mode, got)
		}
	}
}

func TestLocalContainerShellConfig(t *testing.T) {
	unix := newLocalConn("/bin/zsh", networkProxyDirect)
	config := unix.shellConfig(sshconn.ShellConfig{Command: "docker exec -it web sh"}, "darwin")
	if config.Shell != "/bin/sh" || !slices.Equal(config.Args, []string{"-c", "exec docker exec -it web sh"}) {
		t.Fatalf("unix container shell config = %q %q", config.Shell, config.Args)
	}

	win := newLocalConn("powershell.exe", networkProxyDirect)
	win.args = []string{"-NoLogo"}
	config = win.shellConfig(sshconn.ShellConfig{Command: "docker exec -it web sh"}, "windows")
	if config.Shell != "powershell.exe" || !slices.Equal(config.Args, []string{"-NoProfile", "-Command", "docker exec -it web sh"}) || len(config.UserArgs) != 0 {
		t.Fatalf("windows container shell config = %q %q userArgs=%q", config.Shell, config.Args, config.UserArgs)
	}

	dockerExe := `C:\Program Files\Docker\Docker\resources\bin\docker.exe`
	argv := []string{dockerExe, "exec", "-it", "0123456789ab", "sh", "-c", "echo it's ok"}
	config = win.shellConfig(sshconn.ShellConfig{Command: `docker exec -it 0123456789ab sh -c 'echo it'\''s ok'`, CommandArgv: argv}, "windows")
	if config.Shell != dockerExe || !slices.Equal(config.Args, argv[1:]) || len(config.UserArgs) != 0 {
		t.Fatalf("windows direct container shell config = %q %q userArgs=%q", config.Shell, config.Args, config.UserArgs)
	}
}

func TestLocalContainerShellOpensContainerFilesystemFirst(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("local container files require a POSIX host")
	}
	hostHome := localFixture(t)
	t.Setenv("HOME", hostHome)
	state, source := openLocal(t)
	state.Wake()
	source.term.live = true

	// A fake container engine that fails with a distinct error so we verify
	// that opening Files targets the container (never the host home directory)
	// and surfaces container connection errors in the panel.
	fakeEngine := filepath.Join(t.TempDir(), "docker")
	if err := os.WriteFile(fakeEngine, []byte("#!/bin/sh\necho 'container local-demo is not running' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatalf("write fake engine: %v", err)
	}
	target := sftpContainerTarget{
		id:   "0123456789abcdef",
		name: "local-demo",
		engine: sftpContainerEngine{
			program: fakeEngine,
			runtime: remotetools.RuntimeDocker,
		},
	}
	if err := state.openContainerTab(source.ID, target, fakeEngine+" exec -it "+target.id+" sh"); err != nil {
		t.Fatalf("openContainerTab: %v", err)
	}
	containerSession, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || containerSession.ID == source.ID {
		t.Fatalf("expected new local container shell tab")
	}
	if containerSession.initialContainer == nil || containerSession.initialContainer.id != target.id {
		t.Fatalf("initialContainer = %+v, want %q", containerSession.initialContainer, target.id)
	}

	state.openSFTP(containerSession)
	view := containerSession.files
	if view == nil || !view.container || view.local {
		t.Fatalf("Files opened host filesystem instead of container: %+v", view)
	}
	if containerSession.filesContainer == nil || containerSession.filesContainer.id != target.id {
		t.Fatalf("filesContainer = %+v, want %q", containerSession.filesContainer, target.id)
	}
	if containerSession.initialContainer != nil {
		t.Fatal("initialContainer should be consumed on first open")
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		state.Wake()
		if view.errorText != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(view.errorText, "container local-demo is not running") {
		t.Fatalf("container connection error not surfaced in Files panel: errorText=%q", view.errorText)
	}
}

func TestContainerSupportForLocalSessions(t *testing.T) {
	state := &State{}
	local := &Session{
		host: Host{Protocol: protocolLocal, System: sshconn.SystemDarwin},
		conn: newLocalConn("/bin/zsh", networkProxyDirect),
	}
	if !containerShellSupported(local) || !state.sessionContainerSupported(local) {
		t.Fatal("local POSIX terminal should support container shells and files")
	}
	remoteWindows := &Session{
		host: Host{Protocol: protocolSSH, System: sshconn.SystemWindows},
		conn: &fakeConn{},
	}
	if containerShellSupported(remoteWindows) || state.sessionContainerSupported(remoteWindows) {
		t.Fatal("remote Windows host should not offer POSIX container shells or files")
	}
	localWindows := &Session{
		host: Host{Protocol: protocolLocal, System: sshconn.SystemWindows},
		conn: newLocalConn("powershell.exe", networkProxyDirect),
	}
	if !containerShellSupported(localWindows) {
		t.Fatal("local Windows terminal should support container shells through PowerShell")
	}
	if state.sessionContainerSupported(localWindows) {
		t.Fatal("local Windows terminal should not offer POSIX container files")
	}
	localWSL := &Session{
		host: Host{Protocol: protocolWSL, Address: "Ubuntu", System: sshconn.SystemWindows},
		conn: newLocalConn(localshell.WSLShell("Ubuntu"), networkProxyDirect),
	}
	if !containerShellSupported(localWSL) {
		t.Fatal("WSL terminal should support container shells")
	}
	if state.sessionContainerSupported(localWSL) {
		t.Fatal("WSL terminal should not use host /bin/sh local container files executor")
	}

	localContainer := &Session{
		host:             Host{Protocol: protocolLocal, System: sshconn.SystemDarwin},
		conn:             newLocalConn("/bin/zsh", networkProxyDirect),
		containerCommand: "docker exec -it web sh",
		term:             &terminal{shell: &fakeShell{}},
	}
	if sftpPathDropAllowed(true, localContainer) {
		t.Fatal("local container shell must not accept host file paths")
	}
	if !sftpPathDropAllowed(false, localContainer) {
		t.Fatal("local container shell should accept container file paths")
	}
	if state.canPasteImage(localContainer) {
		t.Fatal("local container shell must not paste host-cached image paths")
	}
}

func TestLocalTerminalOffersTheMonitorAndContainerTools(t *testing.T) {
	state, session := openLocal(t)
	state.Wake()
	session.term.live = true
	if _, _, offered := state.remoteStatsToggle(session); !offered {
		t.Fatal("the resource monitor is not offered for this computer")
	}
	if !state.remoteToolsOffered(session) || !containerShellSupported(session) {
		t.Fatal("the container tools are not offered for this computer")
	}
	// The local connection refuses every command, so a local monitor must run
	// its own and never ask the connection to.
	if _, ok := commandRunnerFor(session).(remotestats.Local); !ok {
		t.Fatalf("a local terminal is monitored through %T", commandRunnerFor(session))
	}
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if hit, ok := hitByID(&canvas, hitSFTPOpen); !ok || hit.Disabled {
		t.Fatalf("Files should be offered for this computer's files: %+v, %v", hit, ok)
	}
}

func TestLocalTerminalPowerShellImagePaste(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	session.HostID = localHostID
	session.term.shell = kindShell{shell, shellkind.PowerShell}

	state.finishPasteImage(session.ID, "/cache/Pat's files/$HOME/paste.png", nil)
	if got, want := shell.typed(), "'/cache/Pat''s files/$HOME/paste.png' "; got != want {
		t.Fatalf("image paste wrote %q, want %q", got, want)
	}
	before := shell.typed()
	state.finishPasteImage(session.ID, "/cache/a\nb/paste.png", nil)
	if got := shell.typed(); got != before {
		t.Fatalf("image path with a control character changed input to %q", got)
	}
}

func TestLocalTerminalExtractRequiresPOSIX(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	session.HostID = localHostID
	item := detected{kind: actionExtract, target: extractLine("docs.zip")}
	session.term.shell = kindShell{shell, shellkind.POSIX}
	if state.actionAvailable(session, item) != (runtime.GOOS != "windows") {
		t.Fatal("unexpected Extract availability for a POSIX shell")
	}
	session.term.shell = kindShell{shell, shellkind.PowerShell}
	if state.actionAvailable(session, item) {
		t.Fatal("PowerShell offered a POSIX Extract command")
	}
	// The shell can change between opening the menu and choosing the action.
	state.runAction(session, item)
	if got := shell.typed(); got != "" {
		t.Fatalf("stale Extract action wrote %q to PowerShell", got)
	}
}

func TestLocalTerminalBrowsesThisComputersFilesAndTypesPathsIntoTheShell(t *testing.T) {
	dir := localFixture(t)
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	state, session := openLocal(t)
	state.Wake()

	state.Click(hitSFTPOpen)
	view := session.files
	if view == nil || !view.localOnly || !view.local || view.worker != nil {
		t.Fatalf("a local terminal's panel = %+v", view)
	}
	if view.lfolder.path != dir || len(view.lfolder.rows) != 3 || view.lfolder.rows[0].entry.Name != "photos" {
		t.Fatalf("the panel shows %q with %d rows", view.lfolder.path, len(view.lfolder.rows))
	}
	state.Wake() // pumping a panel without a server must not touch a worker

	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	for _, id := range []gfx.ID{hitSFTPPaneToggle, hitSFTPUpload, hitSFTPBookmarkToggle} {
		if _, ok := hitByID(&canvas, contextID(id)); ok {
			t.Fatalf("hit %d is a server tool, shown for this computer", id)
		}
	}
	if parent, ok := hitByID(&canvas, contextID(hitSFTPParentRow)); !ok || parent.Disabled {
		t.Fatal("a local folder below its volume root should offer the parent row")
	}

	// A plain press selects a row; the panel then offers to type its path.
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 1, Target: contextID(hitSFTPEntryList.At(1))})
	canvas.Reset()
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if _, ok := hitByID(&canvas, contextID(hitSFTPInsertPath)); !ok {
		t.Fatal("no way to type the selected path into the terminal")
	}
	state.Click(contextID(hitSFTPInsertPath))
	localShellOutput(t, state, session, "ort.txt'") // the quoted path, wrapped by the screen

	// A middle click types the folder's path without entering it.
	pressSFTPMiddleRow(state, 0, 0)
	want := shellQuote(filepath.Join(dir, "photos"))
	waitUntil(t, state, "the quoted folder path", func() bool {
		// The shell wraps a long path at the terminal width; a newline in the
		// retained text is display wrapping, not part of what was typed.
		text := strings.ReplaceAll(string(session.term.screen.AppendRetainedText(nil)), "\n", "")
		return strings.Contains(text, want)
	})

	// Going into a folder and back up.
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 2, Target: contextID(hitSFTPEntryList.At(0))})
	if view.lfolder.path != filepath.Join(dir, "photos") {
		t.Fatalf("after opening a folder: %q", view.lfolder.path)
	}
	state.Click(contextID(hitSFTPUp))
	if view.lfolder.path != dir {
		t.Fatalf("after going up: %q", view.lfolder.path)
	}
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 2, Target: contextID(hitSFTPParentRow)})
	if view.lfolder.path != filepath.Dir(dir) {
		t.Fatalf("after opening the parent row: %q", view.lfolder.path)
	}

	state.Click(contextID(hitSFTPClose))
	if session.files != nil {
		t.Fatal("closing the panel kept the list")
	}
}

func TestLocalFilePanelRefreshesAfterPageSwitch(t *testing.T) {
	dir := localFixture(t)
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	state, session := openLocal(t)
	state.Wake()
	state.Click(hitSFTPOpen)
	view := session.files
	state.Click(hitHosts)
	if err := os.WriteFile(filepath.Join(dir, "arrived.txt"), []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}

	workspaceID := state.deck.ActiveWorkspace()
	paneID := state.deck.ActivePane(workspaceID)
	if !state.activatePane(workspaceID, paneID) {
		t.Fatal("the local tab did not come back")
	}
	if session.files != view || !slices.ContainsFunc(view.lfolder.rows, func(row *sftpRow) bool { return row.entry.Name == "arrived.txt" }) {
		t.Fatalf("the retained local panel did not refresh its listing: same view=%t rows=%v", session.files == view, view.lfolder.rows)
	}
}

// Painting must never read the folder again: the deck is checked on every
// paint, and a listing from there read the disk on every frame and threw away
// what the panel was showing.
func TestPaintingDoesNotListTheLocalFolderAgain(t *testing.T) {
	dir := localFixture(t)
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	state, session := openLocal(t)
	state.Wake()
	state.Click(hitSFTPOpen)
	view := session.files
	listed := view.localSeq
	for range 3 {
		state.Paint(new(gfx.Canvas), gfx.Size{Width: 1400, Height: 900})
	}
	if view.localSeq != listed {
		t.Fatalf("painting listed the local folder %d more times", view.localSeq-listed)
	}
}

func TestLocalTerminalIsSavedAndRestoredAsLocalNotAsAHost(t *testing.T) {
	skipWithoutUnixShell(t)
	_, options := newWorld(t)
	first := newTestState(t, options)
	first.Click(hitHostsLocalTerminal)
	local, _ := first.sessionByIDPointer(first.activeSessionID)
	t.Cleanup(func() {
		if local.term != nil && local.term.shell != nil {
			local.term.shell.Close()
		}
	})
	first.save()

	saved, _, err := loadState(options.StatePath)
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.Sessions) != 1 || !saved.Sessions[0].Local || saved.Sessions[0].Address != "" {
		t.Fatalf("saved sessions = %+v", saved.Sessions)
	}

	second := newTestState(t, options)
	if len(second.sessions) != 1 || !second.sessions[0].isLocal() || !second.sessions[0].restored {
		t.Fatalf("restored sessions = %+v", second.sessions)
	}
	if second.sessions[0].term != nil && second.sessions[0].term.shell != nil {
		t.Fatal("restoring started a shell before it was asked for")
	}
}

func TestLocalTerminalLaunchRunsCommandInItsShell(t *testing.T) {
	skipWithoutUnixShell(t)
	state := newTestState(t, testOptions(t))
	state.options.Invalidate = func() {}
	closeShells(t, state)
	shell := state.resolveLocalShell(Host{})
	state.localStartupCommands = map[string]string{localStartupKey(shell): "echo saved-$((1+1))"}
	state.openInitialLocalTerminal(LocalTerminalLaunch{Command: "echo launch-$((40+2))"})
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || !session.isLocal() || session.term == nil {
		t.Fatal("the launch request did not open a local terminal")
	}
	localShellOutput(t, state, session, "launch-42")
	session.term.send([]byte("echo still-$((1+1))\n"))
	localShellOutput(t, state, session, "still-2")
	if got := screenText(state, 0); strings.Contains(got, "saved-2") {
		t.Fatalf("the saved startup command also ran: %q", got)
	}
	if session.localLaunchCommand != "" {
		t.Fatal("the launch command was not consumed")
	}
}

func TestLocalTerminalReconnectsWithANewShellAfterItEnds(t *testing.T) {
	state, session := openLocal(t)
	state.closeOnEnd = closeOnEndKeep // a clean exit would close the tab this test reconnects
	state.Wake()
	session.term.send([]byte("exit 0\n"))
	deadline := time.Now().Add(waitBudget())
	for session.term.shell != nil && time.Now().Before(deadline) {
		state.Wake()
		time.Sleep(5 * time.Millisecond)
	}
	if session.term.shell != nil {
		t.Fatal("the shell did not end")
	}
	if !state.canReconnect(session) {
		t.Fatal("an ended local terminal cannot be started again")
	}
	state.reconnect(session)
	// A local shell can fail to start (a sandbox without pty access, for one);
	// wait for the attempt instead of assuming it succeeded by the next Wake, and
	// say why if it did not.
	deadline = time.Now().Add(waitBudget())
	for session.term.shell == nil && session.err == nil && time.Now().Before(deadline) {
		state.Wake()
		time.Sleep(5 * time.Millisecond)
	}
	if session.term.shell == nil {
		t.Fatalf("reconnecting did not start a new shell: %v", session.err)
	}
	session.term.send([]byte("echo again-$((1+1))\n"))
	localShellOutput(t, state, session, "again-2")
}

func TestLocalTerminalHasOneEntryOnTheHostsToolbarAndTheCommandPalette(t *testing.T) {
	state := newTestState(t, testOptions(t))
	for _, size := range []gfx.Size{{Width: 1000, Height: 700}, {Width: 1400, Height: 900}, {Width: 1800, Height: 1000}} {
		var canvas gfx.Canvas
		state.Paint(&canvas, size)
		hit, ok := hitByID(&canvas, hitHostsLocalTerminal)
		if !ok || hit.Bounds.X < navigationWidth || hit.Bounds.Y+hit.Bounds.Height > size.Height {
			t.Fatalf("at %v the hosts toolbar's Local Terminal button is missing, in the sidebar or off screen: %+v, %v", size, hit, ok)
		}
		// The sidebar once repeated the entry above Settings; one thing keeps one way in.
		for _, other := range canvas.Hits() {
			if other.Label == state.messages.LocalTerminal && other.Bounds.X < navigationWidth {
				t.Fatalf("the sidebar still names %q: %+v", state.messages.LocalTerminal, other)
			}
		}
	}
	state.openCommandPalette()
	found := false
	palette := &state.commandPalette
	for index := 0; index < len(palette.entries); index++ {
		if palette.entries[index].target == hitHostsLocalTerminal {
			found = true
		}
	}
	if !found {
		t.Fatal("the command palette does not offer Local Terminal")
	}
}

// skipWithoutUnixShell makes the tests that type POSIX commands run a POSIX
// shell, and leaves them out where there is none (Windows has its own tests in
// the localshell package, which can name cmd.exe).
func skipWithoutUnixShell(t testing.TB) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("these tests type POSIX shell commands")
	}
	t.Setenv("SHELL", "/bin/sh")
}

// The keyboard shortcut opens a shell on this computer like the sidebar,
// window bar and tray do.
func TestLocalTerminalShortcutOpensAShell(t *testing.T) {
	skipWithoutUnixShell(t)
	state := newTestState(t, testOptions(t))
	state.options.Invalidate = func() {}
	chord := state.shortcuts.chords.Chord(shortcutLocalTerminal)
	if !chord.Valid() {
		t.Fatalf("the local terminal shortcut is not a valid chord: %+v", chord)
	}
	result := state.Shortcut(gfx.KeyEvent{Modifiers: chord.Modifiers, Text: string([]byte{chord.Char})})
	if !result.Handled || !result.Repaint {
		t.Fatalf("shortcut result = %+v", result)
	}
	session, found := state.sessionByIDPointer(state.activeSessionID)
	if !found || !session.isLocal() {
		t.Fatalf("session after the shortcut = %+v", session)
	}
	t.Cleanup(func() {
		if session.term != nil && session.term.shell != nil {
			session.term.shell.Close()
		}
	})
	if state.activeSection != sectionTerminal || result.Focus != state.activeTerminalFocusHit() {
		t.Fatalf("the shortcut left section %d and focus %v, want the new terminal", state.activeSection, result.Focus)
	}
}

func TestWindowBarHasALocalTerminalButtonThatOpensAShell(t *testing.T) {
	skipWithoutUnixShell(t)
	state := newTestState(t, testOptions(t))
	state.options.Invalidate = func() {}
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	hit, ok := hitByID(&canvas, hitWindowLocalTerminal)
	if !ok || hit.Bounds.Y >= windowBarHeight || hit.Label != state.messages.LocalTerminal {
		t.Fatalf("window bar local terminal hit = %+v, ok %v", hit, ok)
	}
	state.Click(hitWindowLocalTerminal)
	session, found := state.sessionByIDPointer(state.activeSessionID)
	if !found || !session.isLocal() {
		t.Fatalf("session = %+v", session)
	}
	t.Cleanup(func() {
		if session.term != nil && session.term.shell != nil {
			session.term.shell.Close()
		}
	})
}

// Following the system proxy runs the platform's settings tool, so that mode
// opens its shell off the window's thread. Startup restores opt in separately;
// ordinary direct local terminals retain their synchronous path. A shell that
// cannot start still comes back as no shell at all, not as a nil pointer the
// caller would close.
func TestLocalTerminalOpensOffTheWindowWhenNeeded(t *testing.T) {
	if newLocalConn("", networkProxyDirect).opensShellSlowly() {
		t.Fatal("a direct terminal opens synchronously")
	}
	if !newLocalConn("", networkProxySystem).opensShellSlowly() {
		t.Fatal("a terminal that follows the system proxy must open slowly")
	}
	missing := newLocalConn(filepath.Join(t.TempDir(), "no-such-shell"), networkProxyDirect)
	if shell, err := missing.OpenShell(sshconn.ShellConfig{Cols: 80, Rows: 24}); err == nil || shell != nil {
		t.Fatalf("a missing shell opened as %v, %v", shell, err)
	}
}

// A shell the user gave arguments starts as itself with them: the startup
// script that reports a Bash or Zsh folder owns the shell's arguments, so it
// stays out of the way instead of dropping them.
func TestLocalShellWithUserArgsStartsWithoutTheIntegrationScript(t *testing.T) {
	report := sshconn.ShellConfig{IntegrateShell: true, IntegrationToken: "token"}
	plain := (&localConn{shell: "/bin/bash"}).shellConfig(report, "linux")
	if plain.Shell != "/bin/sh" {
		t.Fatalf("without arguments Bash starts through %q, want the integration script", plain.Shell)
	}
	custom := (&localConn{shell: "/bin/bash", args: []string{"--norc"}}).shellConfig(report, "linux")
	if custom.Shell != "/bin/bash" || !slices.Equal(custom.UserArgs, []string{"--norc"}) {
		t.Fatalf("with arguments Bash starts as %q %q, want itself with the user's arguments", custom.Shell, custom.UserArgs)
	}
}
