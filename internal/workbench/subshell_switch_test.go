package workbench

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"

	"motty/internal/shellkind"
	"motty/internal/sshconn"
)

// switchProberConn answers the subshell re-injection probes and remembers
// which channel each shell received: an uploaded integration file for root, or
// the pty-typed directory hook for an account that cannot read that file.
type switchProberConn struct {
	*fakeConn
	mu        sync.Mutex
	userShell string
	ptyOK     bool
	probed    []string
	uploads   []switchUpload
	ptyCalls  []switchPtyCall
	order     []string
}

type switchUpload struct {
	shellPath, token, directory string
}

type switchPtyCall struct {
	token, directory string
}

func (c *switchProberConn) ProbeUserShell(_ context.Context, user string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.probed = append(c.probed, user)
	c.order = append(c.order, "probe:"+user)
	return c.userShell
}

func (c *switchProberConn) UploadIntegration(_ context.Context, shellPath, token, directory string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.uploads = append(c.uploads, switchUpload{shellPath, token, directory})
	c.order = append(c.order, "upload:"+shellPath)
	return switchActivationLine(token, "/tmp/motty/upload"), nil
}

func (c *switchProberConn) PtyShellIntegration(token, directory string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ptyCalls = append(c.ptyCalls, switchPtyCall{token, directory})
	c.order = append(c.order, "pty")
	if !c.ptyOK {
		return "", false
	}
	return switchActivationLine(token, "/tmp/motty/ptyhook"), true
}

func (c *switchProberConn) snapshot() (probed []string, uploads []switchUpload, ptys []switchPtyCall, order []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.probed...),
		append([]switchUpload(nil), c.uploads...),
		append([]switchPtyCall(nil), c.ptyCalls...),
		append([]string(nil), c.order...)
}

func switchActivationLine(token, script string) string {
	return " : motty-" + token + "; . " + script + "; printf '\\033]7777;motty-ready;" + token + "\\007'\n"
}

func switchSession(t *testing.T, loginUser string) (*State, *Session, *switchProberConn, *fakeShell, *time.Duration) {
	t.Helper()
	world, options := newWorld(t)
	hosts := append([]savedHost(nil), sampleHosts...)
	hosts[0].User = loginUser
	if err := saveState(options.StatePath, savedState{Hosts: hosts}); err != nil {
		t.Fatal(err)
	}
	now := new(time.Duration)
	options.Now = func() time.Duration { return *now }
	options.Invalidate = func() {}
	state := newTestState(t, options)
	fake := connect(t, state, world)
	fake.set(func(s *sshconn.Status) {
		s.Phase = sshconn.PhaseConnected
		s.ServerVersion = "SSH-2.0-Test"
		s.Method = "password"
	})
	state.Wake()
	shell := fake.shell(t)
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || session.term == nil {
		t.Fatal("the connected session has no terminal")
	}
	prober := &switchProberConn{fakeConn: fake, userShell: "/bin/bash", ptyOK: true}
	session.conn = prober
	session.host.User = loginUser
	tr := session.term
	if tr.folderToken == "" {
		t.Fatal("fixture has no folder token")
	}
	tr.integrated = true
	tr.commandReporting = true
	tr.folderIntegrationSeen = true
	tr.injection = terminalInjection{
		phase: injectionDone,
		token: tr.folderToken,
		probe: shellProbe{path: "/bin/bash", kind: shellkind.POSIX},
	}
	// Echo what the user types the way a shell's line editor does; the
	// activation lines are echoed by the tests that install them.
	shell.onWrite = func(p []byte) {
		s := string(p)
		if strings.Contains(s, "motty-") {
			return
		}
		shell.say(strings.ReplaceAll(s, "\r", "\r\n"))
	}
	return state, session, prober, shell, now
}

func sayIntegratedPrompt(shell *fakeShell, session *Session, cwd, prompt string) {
	token := session.term.folderToken
	shell.say("\x1b]133;A;motty=" + token + "\x07" +
		"\x1b]7;file://box" + cwd + "\x07" +
		prompt + "\x1b]133;B;motty=" + token + "\x07")
}

func submitLine(t *testing.T, state *State, shell *fakeShell, line string) {
	t.Helper()
	for _, r := range line {
		state.terminalText(state.activeSessionID, app.TextEvent{Kind: app.TextInsert, Text: string(r)})
	}
	state.Wake()
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnter})
	state.Wake()
}

func waitInjectionPhase(t *testing.T, state *State, session *Session, want injectionPhase) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		state.Wake()
		got := session.term.injection.phase
		if got == want {
			return
		}
		if got == injectionFailed {
			t.Fatalf("injection failed while waiting for phase %v", want)
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for injection phase %v (got %v)", want, session.term.injection.phase)
}

func hoverTerminalDropDirectory(t *testing.T, state *State, session *Session) string {
	t.Helper()
	size := gfx.Size{Width: 1400, Height: 900}
	state.Paint(&gfx.Canvas{}, size)
	pane, ok := state.paneForSession(session.ID)
	if !ok {
		t.Fatalf("session %d has no pane", session.ID)
	}
	bounds := pixelBounds(state.workspacePixelBounds(size), pane.Bounds)
	event := gfx.FileDropEvent{
		Phase: gfx.FileDropOver,
		X:     bounds.X + bounds.Width/2,
		Y:     bounds.Y + bounds.Height/2,
	}
	if result := state.FileDrop(event); !result.Handled {
		t.Fatal("the terminal did not accept the drag hover")
	}
	if state.terminalDrop.session != session.ID {
		t.Fatalf("hovered session = %d, want %d", state.terminalDrop.session, session.ID)
	}
	return state.terminalDrop.directory
}

// Case 1: a login as the host's own user, with no shell switch at all. Folder
// reports are accepted and a drop targets the directory the shell reports.
func TestDragUploadUsesLoginUsersCurrentDirectory(t *testing.T) {
	state, session, prober, shell, now := switchSession(t, "alice")
	sayIntegratedPrompt(shell, session, "/home/alice", "alice@host:~$ ")
	state.Wake()
	if got := session.term.reportedDirectory.Path; got != "/home/alice" {
		t.Fatalf("reported directory = %q, want /home/alice", got)
	}

	submitLine(t, state, shell, "cd /opt/app")
	shell.say("\x1b]133;C;motty=" + session.term.folderToken + "\x07")
	shell.say("\x1b]133;D;0;motty=" + session.term.folderToken + "\x07")
	sayIntegratedPrompt(shell, session, "/opt/app", "alice@host:/opt/app$ ")
	state.Wake()
	*now += 500 * time.Millisecond
	state.Wake()

	if got := session.term.reportedDirectory.Path; got != "/opt/app" {
		t.Fatalf("reported directory after cd = %q, want /opt/app", got)
	}
	if got := hoverTerminalDropDirectory(t, state, session); got != "/opt/app" {
		t.Fatalf("drop hover directory = %q, want /opt/app", got)
	}
	if got := session.term.injection.subshell.pending; got {
		t.Fatal("a non-switching command armed subshell re-injection")
	}
	probed, uploads, ptys, _ := prober.snapshot()
	if len(probed) != 0 || len(uploads) != 0 || len(ptys) != 0 {
		t.Fatalf("unexpected shell switch probes: probed=%q uploads=%+v ptys=%+v", probed, uploads, ptys)
	}
}

// Case 2: login as alice, then a manual "su -" to root. Root can read the
// uploaded integration file, so it gets full re-injection and its folder
// reports replace the login user's directory.
func TestManualSuToRootReinjectsFullIntegration(t *testing.T) {
	state, session, prober, shell, now := switchSession(t, "alice")
	token := session.term.folderToken
	sayIntegratedPrompt(shell, session, "/home/alice", "alice@host:~$ ")
	state.Wake()
	*now += 200 * time.Millisecond

	for _, r := range "su -" {
		state.terminalText(state.activeSessionID, app.TextEvent{Kind: app.TextInsert, Text: string(r)})
	}
	state.Wake()
	if session.term.injection.subshell.pending {
		t.Fatal("subshell re-injection armed before the command was submitted")
	}
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnter})
	state.Wake()
	// The parent shell reports the command start and root draws its first,
	// unintegrated prompt.
	shell.say(folderSyncMarker(session, "C"))
	shell.say("root@host:/root# ")
	state.Wake()
	*now += injectionQuiet + time.Second
	state.Wake()
	waitInjectionPhase(t, state, session, injectionSuppressing)

	probed, uploads, ptys, _ := prober.snapshot()
	if len(probed) != 1 || probed[0] != "root" {
		t.Fatalf("probed users = %q, want [root]", probed)
	}
	if len(uploads) != 1 || uploads[0].shellPath != "/bin/bash" || uploads[0].token != token || uploads[0].directory != "" {
		t.Fatalf("uploads = %+v, want one bash upload with the folder token", uploads)
	}
	if len(ptys) != 0 {
		t.Fatalf("root should get the uploaded integration, got pty hooks %+v", ptys)
	}
	if !strings.Contains(shell.typed(), switchActivationLine(token, "/tmp/motty/upload")) {
		t.Fatalf("root shell was not sent the activation line: %q", shell.typed())
	}

	ready := string(sshconn.IntegrationReadyMarker(token))
	shell.say(" : motty-" + token + "; . /tmp/motty/upload; printf '\\033]7777;motty-ready;" + token + "\\007'\r\n" +
		folderSyncMarker(session, "C") + ready +
		"\x1b]133;A;motty=" + token + "\x07" +
		"\x1b]7;file://box/root/work\x07" +
		"root@host:/root# \x1b]133;B;motty=" + token + "\x07")
	state.Wake()
	*now += 500 * time.Millisecond
	state.Wake()

	if session.term.injection.phase != injectionDone {
		t.Fatalf("injection phase = %v, want done", session.term.injection.phase)
	}
	if !session.term.integrated || session.term.directoryOnlyShell {
		t.Fatalf("root shell state: integrated=%v directoryOnly=%v, want full integration", session.term.integrated, session.term.directoryOnlyShell)
	}
	if got := session.term.reportedDirectory.Path; got != "/root/work" {
		t.Fatalf("reported directory after su to root = %q, want /root/work", got)
	}
	if got := hoverTerminalDropDirectory(t, state, session); got != "/root/work" {
		t.Fatalf("drop hover directory after su to root = %q, want /root/work", got)
	}
}

// Case 3: login as alice, manual "su -" to root, then a manual "su - appuser"
// and cd into the application directory. appuser cannot read alice's uploaded
// file, so its new shell gets the pty directory hook. The drag hover and
// upload target must follow appuser's directory, not stay on root's /root.
func TestManualSuFromRootToBusinessUserFollowsItsDirectory(t *testing.T) {
	state, session, prober, shell, now := switchSession(t, "alice")
	token := session.term.folderToken
	sayIntegratedPrompt(shell, session, "/home/alice", "alice@host:~$ ")
	state.Wake()
	*now += 200 * time.Millisecond

	// Step 2: alice -> root.
	submitLine(t, state, shell, "su -")
	shell.say(folderSyncMarker(session, "C"))
	shell.say("root@host:/root# ")
	state.Wake()
	*now += injectionQuiet + time.Second
	state.Wake()
	waitInjectionPhase(t, state, session, injectionSuppressing)
	ready := string(sshconn.IntegrationReadyMarker(token))
	shell.say(" : motty-" + token + "; . /tmp/motty/upload; printf '\\033]7777;motty-ready;" + token + "\\007'\r\n" +
		folderSyncMarker(session, "C") + ready +
		"\x1b]133;A;motty=" + token + "\x07" +
		"\x1b]7;file://box/root\x07" +
		"root@host:~# \x1b]133;B;motty=" + token + "\x07")
	state.Wake()
	*now += 500 * time.Millisecond
	state.Wake()
	if !session.term.integrated || session.term.injection.phase != injectionDone {
		t.Fatalf("root integration not ready: integrated=%v phase=%v", session.term.integrated, session.term.injection.phase)
	}

	// Step 3: root -> appuser, a non-root account that is not the login user.
	submitLine(t, state, shell, "su - appuser")
	shell.say(folderSyncMarker(session, "C"))
	shell.say("appuser@host:~$ ")
	state.Wake()
	*now += injectionQuiet + time.Second
	state.Wake()
	waitInjectionPhase(t, state, session, injectionSuppressing)

	probed, uploads, ptys, _ := prober.snapshot()
	if len(probed) != 2 || probed[0] != "root" || probed[1] != "appuser" {
		t.Fatalf("probed users = %q, want [root appuser]", probed)
	}
	if len(uploads) != 1 {
		t.Fatalf("uploads = %+v, want only the root upload", uploads)
	}
	if len(ptys) != 1 || ptys[0].token != token || ptys[0].directory != "" {
		t.Fatalf("pty hooks = %+v, want one directory hook with the folder token", ptys)
	}
	if !strings.Contains(shell.typed(), switchActivationLine(token, "/tmp/motty/ptyhook")) {
		t.Fatalf("appuser shell was not sent the pty directory hook: %q", shell.typed())
	}

	// The pty hook reports only OSC 7 and a redrawn prompt, no OSC 133 marks.
	shell.say(" : motty-" + token + "; . /tmp/motty/ptyhook; printf '\\033]7777;motty-ready;" + token + "\\007'\r\n" +
		ready + "\x1b]7777;motty-first-prompt\x07\r\x1b[2K" +
		"\x1b]7;file://box/home/appuser\x07" +
		"appuser@host:~$ ")
	state.Wake()
	*now += 500 * time.Millisecond
	state.Wake()

	if session.term.injection.phase != injectionDone {
		t.Fatalf("appuser injection phase = %v, want done", session.term.injection.phase)
	}
	if !session.term.directoryOnlyShell || session.term.integrated {
		t.Fatalf("appuser shell state: directoryOnly=%v integrated=%v, want directory-only shell", session.term.directoryOnlyShell, session.term.integrated)
	}
	if availability := desktopTerminalReady(session.term); availability != "unconfirmed" {
		t.Fatalf("directory-only shell readiness = %q, want unconfirmed", availability)
	}
	if got := session.term.reportedDirectory.Path; got != "/home/appuser" {
		t.Fatalf("reported directory after su to appuser = %q, want /home/appuser", got)
	}

	// Enter the application directory. The hook's OSC 7 must still be accepted
	// even though the parent's prompt markers are gone.
	submitLine(t, state, shell, "cd /opt/app")
	shell.say("\x1b]7;file://box/opt/app\x07appuser@host:/opt/app$ ")
	state.Wake()
	*now += 500 * time.Millisecond
	state.Wake()

	if got := session.term.reportedDirectory.Path; got != "/opt/app" {
		t.Fatalf("reported directory after cd in appuser shell = %q, want /opt/app", got)
	}
	if !session.term.directoryOnlyShell || session.term.integrated {
		t.Fatalf("appuser shell state after cd: directoryOnly=%v integrated=%v", session.term.directoryOnlyShell, session.term.integrated)
	}
	if got := hoverTerminalDropDirectory(t, state, session); got != "/opt/app" {
		t.Fatalf("drop hover directory in appuser shell = %q, want /opt/app (not /root)", got)
	}
	if !state.terminalDropShellReady(session, false) {
		t.Fatal("directory-only appuser shell is not ready to receive an rz drop")
	}
	_, texts := paintedTexts(state)
	label := fmt.Sprintf(state.messages.Tools.DropTerminalUploadFmt, "/opt/app")
	if !contains(texts, label) {
		t.Fatalf("hover label %q missing from painted texts", label)
	}

	// Returning to the integrated root shell restores full prompt reporting.
	shell.say("\x1b]133;A;motty=" + token + "\x07" +
		"\x1b]7;file://box/root\x07" +
		"root@host:~# \x1b]133;B;motty=" + token + "\x07")
	state.Wake()
	if session.term.directoryOnlyShell || !session.term.integrated {
		t.Fatalf("after returning to root: directoryOnly=%v integrated=%v, want full integration", session.term.directoryOnlyShell, session.term.integrated)
	}
	if got := session.term.reportedDirectory.Path; got != "/root" {
		t.Fatalf("reported directory after returning to root = %q, want /root", got)
	}
}

// Repro: typing at the new shell's prompt before the quiet window elapses must
// not cancel the pending re-injection.
func TestManualSuTypingAtNewPromptStillReinjects(t *testing.T) {
	state, session, prober, shell, now := switchSession(t, "alice")
	token := session.term.folderToken
	sayIntegratedPrompt(shell, session, "/home/alice", "alice@host:~$ ")
	state.Wake()
	*now += 200 * time.Millisecond

	// Step 2 root reinjection first.
	submitLine(t, state, shell, "su -")
	shell.say(folderSyncMarker(session, "C"))
	shell.say("root@host:/root# ")
	state.Wake()
	*now += injectionQuiet + time.Second
	state.Wake()
	waitInjectionPhase(t, state, session, injectionSuppressing)
	ready := string(sshconn.IntegrationReadyMarker(token))
	shell.say(" : motty-" + token + "; . /tmp/motty/upload; printf '\\033]7777;motty-ready;" + token + "\\007'\r\n" +
		folderSyncMarker(session, "C") + ready +
		"\x1b]133;A;motty=" + token + "\x07" +
		"\x1b]7;file://box/root\x07" +
		"root@host:~# \x1b]133;B;motty=" + token + "\x07")
	state.Wake()
	*now += 500 * time.Millisecond
	state.Wake()

	// Step 3: user submits su - appuser, the prompt appears, and the user
	// immediately types the next command before the quiet window elapses.
	submitLine(t, state, shell, "su - appuser")
	shell.say(folderSyncMarker(session, "C"))
	shell.say("appuser@host:~$ ")
	state.Wake()
	submitLine(t, state, shell, "cd /opt/app")
	state.Wake()
	if session.term.injection.phase == injectionDone {
		t.Fatalf("pending re-injection was dropped when the user typed at the new prompt; pty calls=%+v", prober)
	}
	_, _, ptys, _ := prober.snapshot()
	if len(ptys) != 1 {
		t.Fatalf("pty hooks = %+v, want one", ptys)
	}
	_ = ready
}
