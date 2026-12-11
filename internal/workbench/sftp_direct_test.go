package workbench

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"motty/internal/sftpclient"
	"motty/internal/sshconn"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// directTestConn is a fake connection that can run agent-forwarded commands,
// the way a live SSH connection can: it answers the capability probe, takes the
// host-key records and streams back scripted rsync progress.
type directTestConn struct {
	*fakeConn
	mu               sync.Mutex
	probeCmd         string
	probeOut         string
	probeFails       bool
	agentUnavailable bool
	inputCmd         string
	inputCmds        []string
	onInput          func(command string)
	records          string
	streamCmd        string
	streamOut        []string
	streamErr        error
	streamCalled     bool
}

// AgentForwardAvailable stands in for the local ssh-agent probe: the default
// fake connection can forward, and agentUnavailable models a machine with no
// reachable agent.
func (conn *directTestConn) AgentForwardAvailable() bool { return !conn.agentUnavailable }

func (conn *directTestConn) ExecAgentForwarded(ctx context.Context, command string, limit int) (sshconn.ExecResult, error) {
	conn.mu.Lock()
	defer conn.mu.Unlock()
	conn.probeCmd = command
	if conn.probeFails {
		return sshconn.ExecResult{ExitCode: 1}, nil
	}
	out := conn.probeOut
	if out == "" {
		out = "motty-direct-ssh\nmotty-direct-rsync\nmotty-direct-tar\n"
	}
	return sshconn.ExecResult{Stdout: []byte(out)}, nil
}

func (conn *directTestConn) RunCommandInput(ctx context.Context, command string, input []byte, limit int) ([]byte, error) {
	conn.mu.Lock()
	if conn.inputCmd == "" {
		conn.inputCmd = command
		conn.records = string(input)
	}
	conn.inputCmds = append(conn.inputCmds, command)
	onInput := conn.onInput
	conn.mu.Unlock()
	if onInput != nil {
		onInput(command)
	}
	return []byte("/tmp/.motty-known_hosts.test\n"), nil
}

func (conn *directTestConn) StreamCommandAgentForwarded(ctx context.Context, command string, limit int, line func([]byte) bool) error {
	conn.mu.Lock()
	conn.streamCalled = true
	conn.streamCmd = command
	out := append([]string(nil), conn.streamOut...)
	err := conn.streamErr
	conn.mu.Unlock()
	for _, text := range out {
		if !line([]byte(text + "\n")) {
			return nil
		}
	}
	return err
}

// trustDestination records the destination host's key in the known-hosts file,
// the way accepting its prompt would.
func trustDestination(t *testing.T, state *State, address string) {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	line := strings.TrimSuffix(knownhosts.Line([]string{knownhosts.Normalize(address)}, signer.PublicKey()), "\n")
	if err := os.WriteFile(state.options.KnownHostsPath, []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// revokeHostKey is a @revoked record for an older key of the address, the way
// a rotation alarm handled by revocation lands in the file.
func revokeHostKey(t *testing.T, state *State, address string) string {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	line := strings.TrimSuffix(knownhosts.Line([]string{knownhosts.Normalize(address)}, signer.PublicKey()), "\n")
	return "@revoked " + line
}

// twoRemoteViews opens two SSH servers with file panels, a file on the first,
// and returns the sessions and views: source first, destination second.
func twoRemoteViews(t *testing.T) (*State, *world, *Session, *sftpView, *Session, *sftpView, *workbenchSFTPRemote, *workbenchSFTPRemote) {
	t.Helper()
	state, world, fake, _ := liveSession(t)
	sourceSession := mustSession(t, state, state.sessions[0].ID)
	sourceRemote := &workbenchSFTPRemote{
		cwd: "/home/test",
		entries: map[string][]os.FileInfo{
			"/home/test": {workbenchFileInfo{name: "notes.txt", size: 11, mode: 0o644, when: time.Unix(1_700_000_000, 0)}},
		},
		files: map[string][]byte{"/home/test/notes.txt": []byte("hello world")},
	}
	fake.mu.Lock()
	fake.sftp = sourceRemote
	fake.mu.Unlock()
	state.openSFTP(sourceSession)
	waitSFTP(t, state, sourceSession, func(view *sftpView) bool { return !view.busy && len(view.rows) == 1 })
	sourceView := sourceSession.files
	sourceView.local = false

	destSession, destRemote := secondServer(t, state, world)
	destView := destSession.files
	destView.local = false
	return state, world, sourceSession, sourceView, destSession, destView, sourceRemote, destRemote
}

func TestSFTPDirectCopyRunsOnTheSourceServer(t *testing.T) {
	state, world, _, sourceView, destSession, destView, _, destRemote := twoRemoteViews(t)
	trustDestination(t, state, "staging.example.com:22")
	// A revoked record for the same host must travel to the source server too,
	// so its ssh refuses that key even while the plain trust remains.
	revokedLine := revokeHostKey(t, state, "staging.example.com:22")
	data, err := os.ReadFile(state.options.KnownHostsPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(state.options.KnownHostsPath, append(data, revokedLine+"\n"...), 0o600); err != nil {
		t.Fatal(err)
	}
	runner := &directTestConn{fakeConn: world.conns[0]}
	runner.streamOut = []string{"100 50% 0:00:02 0 12 3 (xfr#1, to-chk=1/2)"}
	sourceView.transport.use(runner)

	queued, rejected := state.queueRemoteCopies(destView, copySourceFromView(sourceView), "/home/test", "/home/test",
		[]sftpclient.Entry{{Name: "notes.txt", Size: 11, Mode: 0o644}})
	if queued != 1 || rejected != 0 {
		t.Fatalf("queued %d rejected %d", queued, rejected)
	}
	waitSFTP(t, state, destSession, func(view *sftpView) bool {
		return len(view.transfers) == 1 && view.transfers[0].State == sftpclient.TransferCompleted
	})
	snapshot := destView.transfers[0]
	if snapshot.Operation != sftpclient.OperationDirectCopy || snapshot.BytesDone != 100 ||
		snapshot.FilesDone != 1 || snapshot.FilesTotal != 2 {
		t.Fatalf("snapshot = %+v", snapshot)
	}
	runner.mu.Lock()
	probe, input, stream, records := runner.probeCmd, runner.inputCmd, runner.streamCmd, runner.records
	runner.mu.Unlock()
	if !strings.Contains(probe, "command -v ssh") || !strings.Contains(probe, "command -v rsync") || !strings.Contains(probe, "command -v tar") {
		t.Fatalf("probe = %q", probe)
	}
	if strings.Contains(probe, "command -v bash") {
		t.Fatalf("probe must not require bash: %q", probe)
	}
	if !strings.Contains(input, "mktemp") || !strings.Contains(records, "staging.example.com ") {
		t.Fatalf("host-key install: cmd %q records %q", input, records)
	}
	if !strings.Contains(records, revokedLine) {
		t.Fatalf("the revoked record did not travel to the source: %q", records)
	}
	if !strings.HasPrefix(stream, "sh -c ") {
		t.Fatalf("direct script must run via POSIX sh -c: %q", stream)
	}
	if !strings.Contains(stream, "rsync -s -a") || !strings.Contains(stream, "deploy@staging.example.com:/home/test") ||
		!strings.Contains(stream, "/home/test/notes.txt") || !strings.Contains(stream, "UserKnownHostsFile=") {
		t.Fatalf("rsync command = %q", stream)
	}
	if !strings.Contains(stream, "tar -cf -") || !strings.Contains(stream, "tar -xf -") ||
		!strings.Contains(stream, ".motty-direct-stage.") {
		t.Fatalf("script should include staged tar fallback branch: %q", stream)
	}
	if strings.Contains(stream, "PIPESTATUS") {
		t.Fatalf("script must not rely on bash PIPESTATUS: %q", stream)
	}
	// The batch refuses a taken top-level name before rsync runs, the way the
	// relayed ExistingFail route does. (The script is quoted once more for
	// sh -c, so only the unquoted fragments can be matched here.)
	if !strings.Contains(stream, "test ! -e") || !strings.Contains(stream, "motty-direct-exists") {
		t.Fatalf("the script misses the existence probe: %q", stream)
	}
	if strings.Contains(stream, "test ! -e --") {
		t.Fatalf("the existence probe uses the non-POSIX '--' form bash and dash reject: %q", stream)
	}
	// The direct job never touches the destination's SFTP or this computer's disk.
	destRemote.mu.Lock()
	_, relayed := destRemote.files["/home/test/notes.txt"]
	destRemote.mu.Unlock()
	if relayed {
		t.Fatal("the direct copy wrote through the destination file panel")
	}
	if len(sourceView.outgoingCopies) != 0 || len(state.directCopies) != 0 {
		t.Fatalf("leases outlived the copy: outgoing %+v fallbacks %d", sourceView.outgoingCopies, len(state.directCopies))
	}
}

// A minimal source server without bash or rsync must still copy directly over
// tar+ssh instead of failing with ErrDirectUnsupported and falling back to the
// slow client relay.
func TestSFTPDirectCopyUsesTarWhenBashAndRsyncAreAbsent(t *testing.T) {
	state, world, _, sourceView, destSession, destView, _, destRemote := twoRemoteViews(t)
	trustDestination(t, state, "staging.example.com:22")
	runner := &directTestConn{
		fakeConn: world.conns[0],
		probeOut: "motty-direct-ssh\nmotty-direct-tar\n",
	}
	sourceView.transport.use(runner)

	queued, rejected := state.queueRemoteCopies(destView, copySourceFromView(sourceView), "/home/test", "/home/test",
		[]sftpclient.Entry{{Name: "notes.txt", Size: 11, Mode: 0o644}})
	if queued != 1 || rejected != 0 {
		t.Fatalf("queued %d rejected %d", queued, rejected)
	}
	waitSFTP(t, state, destSession, func(view *sftpView) bool {
		return len(view.transfers) == 1 && view.transfers[0].State == sftpclient.TransferCompleted
	})
	snapshot := destView.transfers[0]
	if snapshot.Operation != sftpclient.OperationDirectCopy || snapshot.FilesDone != 1 ||
		snapshot.FilesTotal != 1 || snapshot.BytesDone != 11 || snapshot.BytesTotal != 11 {
		t.Fatalf("snapshot = %+v", snapshot)
	}
	runner.mu.Lock()
	stream := runner.streamCmd
	runner.mu.Unlock()
	if !strings.HasPrefix(stream, "sh -c ") {
		t.Fatalf("tar direct script must run via POSIX sh -c: %q", stream)
	}
	if strings.Contains(stream, "rsync") {
		t.Fatalf("tar-only source must not emit rsync branch: %q", stream)
	}
	if !strings.Contains(stream, "tar -cf -") || !strings.Contains(stream, "./notes.txt") ||
		!strings.Contains(stream, "motty-direct-tar-started") || !strings.Contains(stream, "tar -xf -") ||
		!strings.Contains(stream, ".motty-direct-stage.") {
		t.Fatalf("tar command missing expected parts: %q", stream)
	}
	destRemote.mu.Lock()
	_, relayed := destRemote.files["/home/test/notes.txt"]
	destRemote.mu.Unlock()
	if relayed {
		t.Fatal("the tar direct copy fell back to the relayed path")
	}
}

// Once the destination tar extraction has started, a midway failure may have
// left partial files on the target, so settleDirectCopy must NOT fall back to
// a relayed copy and must preserve the non-zero processed count.
func TestSFTPDirectCopyTarMidwayFailureDoesNotFallBack(t *testing.T) {
	state, world, _, sourceView, destSession, destView, _, destRemote := twoRemoteViews(t)
	trustDestination(t, state, "staging.example.com:22")
	runner := &directTestConn{
		fakeConn:  world.conns[0],
		probeOut:  "motty-direct-ssh\nmotty-direct-tar\n",
		streamOut: []string{"motty-direct-tar-started"},
		streamErr: errors.New("Process exited with status 2"),
	}
	sourceView.transport.use(runner)

	queued, rejected := state.queueRemoteCopies(destView, copySourceFromView(sourceView), "/home/test", "/home/test",
		[]sftpclient.Entry{{Name: "notes.txt", Size: 11, Mode: 0o644}})
	if queued != 1 || rejected != 0 {
		t.Fatalf("queued %d rejected %d", queued, rejected)
	}
	waitSFTP(t, state, destSession, func(view *sftpView) bool {
		return len(view.transfers) == 1 && view.transfers[0].State == sftpclient.TransferFailed
	})
	snapshot := destView.transfers[0]
	if snapshot.Operation != sftpclient.OperationDirectCopy || snapshot.FilesDone != 1 || snapshot.FilesTotal != 1 {
		t.Fatalf("midway tar failure snapshot = %+v", snapshot)
	}
	if len(state.directCopies) != 0 {
		t.Fatalf("fallback lease was not released: %d", len(state.directCopies))
	}
	if destView.status == state.messages.SFTPDirectFallback {
		t.Fatalf("midway tar failure unexpectedly fell back to relay")
	}
	destRemote.mu.Lock()
	_, relayed := destRemote.files["/home/test/notes.txt"]
	destRemote.mu.Unlock()
	if relayed {
		t.Fatal("midway tar failure wrote through the relayed path")
	}
}

// If ctx is canceled or the transfer script fails to start after known_hosts
// has been written on the source server, directCopyPlan.run must explicitly
// clean up the temporary known_hosts file instead of leaving it behind.
func TestSFTPDirectCopyCleansUpKnownHostsOnStartFailureAndCancel(t *testing.T) {
	t.Run("StartFailure", func(t *testing.T) {
		runner := &directTestConn{
			probeOut:  "motty-direct-ssh\nmotty-direct-tar\n",
			streamErr: errors.New("start command failed"),
		}
		plan := directCopyPlan{
			runner:    runner,
			sourceDir: "/home/test",
			sources:   []string{"/home/test/notes.txt"},
			target:    "deploy@staging.example.com",
			port:      22,
			records:   "staging.example.com ssh-ed25519 AAAA\n",
		}
		if err := plan.run(context.Background(), "/home/test", func(sftpclient.DirectProgress) {}); err == nil {
			t.Fatal("expected start failure error")
		}
		runner.mu.Lock()
		cmds := append([]string(nil), runner.inputCmds...)
		runner.mu.Unlock()
		if len(cmds) < 2 || !strings.Contains(cmds[1], "rm -f") || !strings.Contains(cmds[1], "/tmp/.motty-known_hosts.test") {
			t.Fatalf("expected known_hosts cleanup command after start failure, got %q", cmds)
		}
	})

	t.Run("CanceledBeforeStart", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		runner := &directTestConn{
			probeOut: "motty-direct-ssh\nmotty-direct-tar\n",
			onInput: func(command string) {
				if strings.Contains(command, "mktemp") {
					cancel()
				}
			},
		}
		plan := directCopyPlan{
			runner:    runner,
			sourceDir: "/home/test",
			sources:   []string{"/home/test/notes.txt"},
			target:    "deploy@staging.example.com",
			port:      22,
			records:   "staging.example.com ssh-ed25519 AAAA\n",
		}
		err := plan.run(ctx, "/home/test", func(sftpclient.DirectProgress) {})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		runner.mu.Lock()
		called := runner.streamCalled
		cmds := append([]string(nil), runner.inputCmds...)
		runner.mu.Unlock()
		if called {
			t.Fatal("transfer script must not start after ctx was canceled")
		}
		if len(cmds) < 2 || !strings.Contains(cmds[1], "rm -f") || !strings.Contains(cmds[1], "/tmp/.motty-known_hosts.test") {
			t.Fatalf("expected known_hosts cleanup command after cancel, got %q", cmds)
		}
	})
}

// When the destination lacks any matching transfer tool, direct copy reports
// ErrDirectUnsupported and falls back cleanly to the relayed route.
func TestSFTPDirectCopyFallsBackWhenDestinationLacksTools(t *testing.T) {
	state, world, _, sourceView, destSession, destView, _, destRemote := twoRemoteViews(t)
	trustDestination(t, state, "staging.example.com:22")
	runner := &directTestConn{
		fakeConn:  world.conns[0],
		probeOut:  "motty-direct-ssh\nmotty-direct-tar\n",
		streamOut: []string{"motty-direct-no-tool"},
		streamErr: errors.New("Process exited with status 1"),
	}
	sourceView.transport.use(runner)

	queued, rejected := state.queueRemoteCopies(destView, copySourceFromView(sourceView), "/home/test", "/home/test",
		[]sftpclient.Entry{{Name: "notes.txt", Size: 11, Mode: 0o644}})
	if queued != 1 || rejected != 0 {
		t.Fatalf("queued %d rejected %d", queued, rejected)
	}
	waitSFTP(t, state, destSession, func(view *sftpView) bool {
		for _, snapshot := range view.transfers {
			if snapshot.Operation == sftpclient.OperationDirectCopy && snapshot.State == sftpclient.TransferFailed &&
				strings.Contains(snapshot.Error, sftpclient.ErrDirectUnsupported.Error()) {
				return true
			}
		}
		return false
	})
	waitSFTP(t, state, destSession, func(view *sftpView) bool {
		for _, snapshot := range view.transfers {
			if snapshot.Operation == sftpclient.OperationRemoteCopy && snapshot.State == sftpclient.TransferCompleted {
				return true
			}
		}
		return false
	})
	destRemote.mu.Lock()
	body := string(destRemote.files["/home/test/notes.txt"])
	destRemote.mu.Unlock()
	if body != "hello world" {
		t.Fatalf("fallback file = %q", body)
	}
}

// A source server without rsync (or without an agent the destination accepts)
// must fall back to the relayed copy and land the file anyway.
func TestSFTPDirectCopyFallsBackToRelay(t *testing.T) {
	state, world, _, sourceView, destSession, destView, _, destRemote := twoRemoteViews(t)
	trustDestination(t, state, "staging.example.com:22")
	runner := &directTestConn{fakeConn: world.conns[0], probeFails: true}
	sourceView.transport.use(runner)

	queued, rejected := state.queueRemoteCopies(destView, copySourceFromView(sourceView), "/home/test", "/home/test",
		[]sftpclient.Entry{{Name: "notes.txt", Size: 11, Mode: 0o644}})
	if queued != 1 || rejected != 0 {
		t.Fatalf("queued %d rejected %d", queued, rejected)
	}
	waitSFTP(t, state, destSession, func(view *sftpView) bool {
		for _, snapshot := range view.transfers {
			if snapshot.Operation == sftpclient.OperationDirectCopy && snapshot.State == sftpclient.TransferFailed &&
				view.status == state.messages.SFTPDirectFallback {
				return true
			}
		}
		return false
	})
	waitSFTP(t, state, destSession, func(view *sftpView) bool {
		for _, snapshot := range view.transfers {
			if snapshot.Operation == sftpclient.OperationRemoteCopy && snapshot.State == sftpclient.TransferCompleted {
				return true
			}
		}
		return false
	})
	destRemote.mu.Lock()
	body := string(destRemote.files["/home/test/notes.txt"])
	destRemote.mu.Unlock()
	if body != "hello world" {
		t.Fatalf("fallback file = %q", body)
	}
	if len(sourceView.outgoingCopies) != 0 || len(state.directCopies) != 0 {
		t.Fatalf("leases outlived the fallback: outgoing %+v fallbacks %d", sourceView.outgoingCopies, len(state.directCopies))
	}
}

// Without a trusted key for the destination the copy cannot leave this
// computer on verified terms, so the relayed route is used from the start.
func TestSFTPDirectCopyNeedsATrustedDestinationKey(t *testing.T) {
	state, world, _, sourceView, destSession, destView, _, destRemote := twoRemoteViews(t)
	// No trustDestination call: KnownHostsPath holds nothing for the host.
	runner := &directTestConn{fakeConn: world.conns[0]}
	sourceView.transport.use(runner)

	queued, rejected := state.queueRemoteCopies(destView, copySourceFromView(sourceView), "/home/test", "/home/test",
		[]sftpclient.Entry{{Name: "notes.txt", Size: 11, Mode: 0o644}})
	if queued != 1 || rejected != 0 {
		t.Fatalf("queued %d rejected %d", queued, rejected)
	}
	waitSFTP(t, state, destSession, func(view *sftpView) bool {
		return len(view.transfers) == 1 && view.transfers[0].State == sftpclient.TransferCompleted
	})
	if destView.transfers[0].Operation != sftpclient.OperationRemoteCopy {
		t.Fatalf("operation = %v", destView.transfers[0].Operation)
	}
	runner.mu.Lock()
	probe := runner.probeCmd
	runner.mu.Unlock()
	if probe != "" {
		t.Fatalf("an untrusted destination was probed anyway: %q", probe)
	}
	destRemote.mu.Lock()
	body := string(destRemote.files["/home/test/notes.txt"])
	destRemote.mu.Unlock()
	if body != "hello world" {
		t.Fatalf("relayed file = %q", body)
	}
}

// A machine with no reachable ssh-agent must not queue a direct attempt that
// can only fail with "connect to the ssh-agent": the copy goes straight to the
// relayed route, so no failed direct card is left beside the real transfer.
func TestSFTPRemoteCopyUsesRelayWhenAgentIsUnreachable(t *testing.T) {
	state, world, _, sourceView, destSession, destView, _, destRemote := twoRemoteViews(t)
	trustDestination(t, state, "staging.example.com:22")
	runner := &directTestConn{fakeConn: world.conns[0], agentUnavailable: true}
	sourceView.transport.use(runner)

	queued, rejected := state.queueRemoteCopies(destView, copySourceFromView(sourceView), "/home/test", "/home/test",
		[]sftpclient.Entry{{Name: "notes.txt", Size: 11, Mode: 0o644}})
	if queued != 1 || rejected != 0 {
		t.Fatalf("queued %d rejected %d", queued, rejected)
	}
	waitSFTP(t, state, destSession, func(view *sftpView) bool {
		return len(view.transfers) == 1 && view.transfers[0].State == sftpclient.TransferCompleted
	})
	if op := destView.transfers[0].Operation; op != sftpclient.OperationRemoteCopy {
		t.Fatalf("operation = %v, want the relayed remote copy", op)
	}
	runner.mu.Lock()
	probe := runner.probeCmd
	runner.mu.Unlock()
	if probe != "" {
		t.Fatalf("a direct probe ran on a machine without an agent: %q", probe)
	}
	destRemote.mu.Lock()
	body := string(destRemote.files["/home/test/notes.txt"])
	destRemote.mu.Unlock()
	if body != "hello world" {
		t.Fatalf("relayed file = %q", body)
	}
}

// A name already on the destination must fail the direct attempt the way the
// relayed ExistingFail route does — never a silent skip reported as success.
// The zero-byte failure then falls back, where the clash is reported properly.
func TestSFTPDirectCopyRefusesAnExistingDestination(t *testing.T) {
	state, world, _, sourceView, destSession, destView, _, destRemote := twoRemoteViews(t)
	trustDestination(t, state, "staging.example.com:22")
	// The destination already holds the name: the direct route must refuse it
	// and the relayed fallback must report a conflict, not overwrite.
	destRemote.mu.Lock()
	destRemote.entries["/home/test"] = []os.FileInfo{workbenchFileInfo{name: "notes.txt", size: 8, mode: 0o644, when: time.Unix(1_700_000_000, 0)}}
	destRemote.files["/home/test/notes.txt"] = []byte("old text")
	destRemote.mu.Unlock()
	runner := &directTestConn{fakeConn: world.conns[0]}
	runner.streamOut = []string{"motty-direct-exists"}
	runner.streamErr = errors.New("Process exited with status 1")
	sourceView.transport.use(runner)

	queued, rejected := state.queueRemoteCopies(destView, copySourceFromView(sourceView), "/home/test", "/home/test",
		[]sftpclient.Entry{{Name: "notes.txt", Size: 11, Mode: 0o644}})
	if queued != 1 || rejected != 0 {
		t.Fatalf("queued %d rejected %d", queued, rejected)
	}
	waitSFTP(t, state, destSession, func(view *sftpView) bool {
		for _, snapshot := range view.transfers {
			if snapshot.Operation == sftpclient.OperationDirectCopy && snapshot.State == sftpclient.TransferFailed &&
				strings.Contains(snapshot.Error, "destination exists") {
				return true
			}
		}
		return false
	})
	// The relayed fallback reports the clash with the ordinary conflict actions.
	waitSFTP(t, state, destSession, func(view *sftpView) bool {
		for _, snapshot := range view.transfers {
			if snapshot.Operation == sftpclient.OperationRemoteCopy && snapshot.State == sftpclient.TransferFailed {
				return true
			}
		}
		return false
	})
	destRemote.mu.Lock()
	body := string(destRemote.files["/home/test/notes.txt"])
	destRemote.mu.Unlock()
	if body != "old text" {
		t.Fatalf("an existing destination file was written over: %q", body)
	}
}

func TestParseRsyncProgress(t *testing.T) {
	progress, ok := parseRsyncProgress("1024 25% 0:00:04 250.00kB/s 4096 (xfr#2, to-chk=6/8)")
	if !ok || progress.BytesDone != 1024 || progress.BytesTotal != 4096 || progress.FilesDone != 2 || progress.FilesTotal != 8 {
		t.Fatalf("progress = %+v, %t", progress, ok)
	}
	progress, ok = parseRsyncProgress("4096 100% 0:00:04 1.00MB/s 4096 (xfr#8, to-chk=0/8)")
	if !ok || progress.BytesDone != 4096 || progress.BytesTotal != 4096 || progress.FilesDone != 8 || progress.FilesTotal != 8 {
		t.Fatalf("final progress = %+v, %t", progress, ok)
	}
	progress, ok = parseRsyncProgress("1,048,576 100% 50.00MB/s 0:00:00 (xfr#1, to-chk=0/1)")
	if !ok || progress.BytesDone != 1048576 || progress.BytesTotal != 1048576 || progress.FilesDone != 1 || progress.FilesTotal != 1 {
		t.Fatalf("comma progress = %+v, %t", progress, ok)
	}
	if _, ok := parseRsyncProgress("sending incremental file list"); ok {
		t.Fatal("a banner is not progress")
	}
}

// TestDirectExistChecksRunUnderARealShell runs the generated existence probe
// through actual shells. The destination answers with its login shell's test
// builtin, and bash and dash reject the GNU-style 'test -e -- path'; a probe
// they cannot parse fails, which would silently route every direct copy back
// through the relay.
func TestDirectExistChecksRunUnderARealShell(t *testing.T) {
	dir := t.TempDir()
	existing := filepath.ToSlash(filepath.Join(dir, "present.txt"))
	if err := os.WriteFile(existing, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	absent := filepath.ToSlash(filepath.Join(dir, "gone.txt"))
	spaced := filepath.ToSlash(filepath.Join(dir, "with space.txt"))
	dangling := filepath.ToSlash(filepath.Join(dir, "dangling.txt"))
	hasDangling := runtime.GOOS != "windows" && os.Symlink(filepath.ToSlash(filepath.Join(dir, "missing-target")), dangling) == nil
	var shells []string
	if bash, err := exec.LookPath("bash"); err == nil {
		shells = append(shells, bash)
	}
	if runtime.GOOS != "windows" {
		shells = append(shells, "/bin/sh")
	}
	if len(shells) == 0 {
		t.Skip("no POSIX shell found")
	}
	checks := []struct {
		want  int
		paths []string
	}{
		{want: 0, paths: []string{absent}},
		{want: 0, paths: []string{spaced, absent}},
		{want: 1, paths: []string{existing, absent}},
		{want: 1, paths: []string{absent, existing}},
	}
	if hasDangling {
		checks = append(checks, struct {
			want  int
			paths []string
		}{want: 1, paths: []string{dangling}})
	}
	for _, shell := range shells {
		for _, check := range checks {
			err := exec.Command(shell, "-c", directExistChecks(check.paths)).Run()
			code := 0
			var exit *exec.ExitError
			if errors.As(err, &exit) {
				code = exit.ExitCode()
			} else if err != nil {
				t.Fatalf("%s: run: %v", shell, err)
			}
			if code != check.want {
				t.Errorf("%s: directExistChecks(%q) exited %d, want %d", shell, check.paths, code, check.want)
			}
		}
	}
}

// TestDirectCopyScriptExecutesUnderRealPOSIXShell runs the generated POSIX sh
// script end-to-end under /bin/sh using a local ssh shim that executes the
// destination command locally. It verifies that tar-over-ssh copies files with
// spaces, leading dashes, and nested directories without bash or rsync, refuses
// existing targets, cleans up temporary files, and preserves non-zero rsync
// exit codes without bash's PIPESTATUS.
func TestDirectCopyScriptExecutesUnderRealPOSIXShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX /bin/sh integration test runs on Unix")
	}
	if _, err := exec.LookPath("tar"); err != nil {
		t.Skip("tar not available")
	}

	root := t.TempDir()
	srcDir := filepath.Join(root, "src dir")
	dstDir := filepath.Join(root, "dst dir")
	fakeBin := filepath.Join(root, "bin")
	for _, dir := range []string{srcDir, filepath.Join(srcDir, "sub dir"), dstDir, fakeBin} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(srcDir, "my file.txt"), []byte("hello space"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "-dash.txt"), []byte("leading dash"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "sub dir", "nested.txt"), []byte("deep content"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Local ssh shim: skips options until "--", skips target, then joins the
	// remaining remote command args with spaces (matching OpenSSH) and runs
	// them via /bin/sh -c with stdin attached.
	sshShim := `#!/bin/sh
while [ $# -gt 0 ]; do
  if [ "$1" = "--" ]; then
    shift
    break
  fi
  shift
done
shift
exec /bin/sh -c "$*"
`
	if err := os.WriteFile(filepath.Join(fakeBin, "ssh"), []byte(sshShim), 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. tar-only transfer (no rsync, no bash) succeeds and cleans up temp files.
	knownHosts := filepath.Join(root, ".motty-known_hosts.tar")
	if err := os.WriteFile(knownHosts, []byte("host ssh-ed25519 AAAA\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	plan := directCopyPlan{
		sourceDir: srcDir,
		sources: []string{
			filepath.Join(srcDir, "my file.txt"),
			filepath.Join(srcDir, "-dash.txt"),
			filepath.Join(srcDir, "sub dir"),
		},
		target: "deploy@staging.example.com",
		port:   22,
	}
	script := plan.buildScript(dstDir, knownHosts, directSourceCaps{ssh: true, tar: true})
	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.Env = append(os.Environ(), "PATH="+fakeBin+":"+os.Getenv("PATH"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("tar direct copy failed: %v\noutput:\n%s", err, out)
	}
	for rel, want := range map[string]string{
		"my file.txt":        "hello space",
		"-dash.txt":          "leading dash",
		"sub dir/nested.txt": "deep content",
	} {
		got, err := os.ReadFile(filepath.Join(dstDir, rel))
		if err != nil {
			t.Fatalf("read copied %s: %v", rel, err)
		}
		if string(got) != want {
			t.Fatalf("%s = %q, want %q", rel, got, want)
		}
	}
	if _, err := os.Stat(knownHosts); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("known_hosts temp file was not removed: %v", err)
	}
	if _, err := os.Stat(knownHosts + ".rc"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("status temp file was not removed: %v", err)
	}

	// 2. Re-running against the now-populated destination reports motty-direct-exists.
	knownHosts2 := filepath.Join(root, ".motty-known_hosts.conflict")
	if err := os.WriteFile(knownHosts2, []byte("host ssh-ed25519 AAAA\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	script2 := plan.buildScript(dstDir, knownHosts2, directSourceCaps{ssh: true, tar: true})
	cmd2 := exec.Command("/bin/sh", "-c", script2)
	cmd2.Env = append(os.Environ(), "PATH="+fakeBin+":"+os.Getenv("PATH"))
	out2, err2 := cmd2.CombinedOutput()
	if err2 == nil || !strings.Contains(string(out2), "motty-direct-exists") {
		t.Fatalf("expected conflict marker and non-zero exit, got err=%v out=%q", err2, out2)
	}

	// 3. Non-zero rsync exit code survives the pipe to tr without bash PIPESTATUS.
	rsyncShim := `#!/bin/sh
printf '1024 50%% 0:00:01 1.00kB/s (xfr#1, to-chk=1/2)\r'
exit 23
`
	if err := os.WriteFile(filepath.Join(fakeBin, "rsync"), []byte(rsyncShim), 0o755); err != nil {
		t.Fatal(err)
	}
	dstDir3 := filepath.Join(root, "dst3")
	if err := os.MkdirAll(dstDir3, 0o755); err != nil {
		t.Fatal(err)
	}
	knownHosts3 := filepath.Join(root, ".motty-known_hosts.rsync")
	if err := os.WriteFile(knownHosts3, []byte("host ssh-ed25519 AAAA\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	script3 := plan.buildScript(dstDir3, knownHosts3, directSourceCaps{ssh: true, rsync: true, tar: true})
	cmd3 := exec.Command("/bin/sh", "-c", script3)
	cmd3.Env = append(os.Environ(), "PATH="+fakeBin+":"+os.Getenv("PATH"))
	out3, err3 := cmd3.CombinedOutput()
	var exitErr *exec.ExitError
	if !errors.As(err3, &exitErr) || exitErr.ExitCode() != 23 {
		t.Fatalf("rsync exit code = %v (out=%q), want exit 23", err3, out3)
	}
	if !strings.Contains(string(out3), "(xfr#1, to-chk=1/2)") {
		t.Fatalf("rsync progress line was lost through tr: %q", out3)
	}

	// 4. Interrupted tar extraction cleans up its staging directory and leaves
	// no partial files in the destination, so a retry succeeds cleanly.
	dstDir4 := filepath.Join(root, "dst4")
	if err := os.MkdirAll(dstDir4, 0o755); err != nil {
		t.Fatal(err)
	}
	failBin := filepath.Join(root, "failbin")
	if err := os.MkdirAll(failBin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(failBin, "ssh"), []byte(sshShim), 0o755); err != nil {
		t.Fatal(err)
	}
	realTar, err := exec.LookPath("tar")
	if err != nil {
		t.Fatal(err)
	}
	// Simulates a tar stream that partially extracts and is then interrupted:
	// on extraction (-xf), writes a partial file into the staging directory and
	// exits non-zero; on creation (-cf), delegates to real tar.
	tarFailShim := `#!/bin/sh
case "$*" in
  *-xf*)
    echo partial > partial.txt
    exit 1
    ;;
  *)
    exec ` + shellQuote(realTar) + ` "$@"
    ;;
esac
`
	if err := os.WriteFile(filepath.Join(failBin, "tar"), []byte(tarFailShim), 0o755); err != nil {
		t.Fatal(err)
	}
	knownHosts4 := filepath.Join(root, ".motty-known_hosts.interrupted")
	if err := os.WriteFile(knownHosts4, []byte("host ssh-ed25519 AAAA\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	script4 := plan.buildScript(dstDir4, knownHosts4, directSourceCaps{ssh: true, tar: true})
	cmd4 := exec.Command("/bin/sh", "-c", script4)
	cmd4.Env = append(os.Environ(), "PATH="+failBin+":"+os.Getenv("PATH"))
	if out4, err4 := cmd4.CombinedOutput(); err4 == nil {
		t.Fatalf("expected interrupted tar to fail, got success: %q", out4)
	}
	leftovers, err := os.ReadDir(dstDir4)
	if err != nil {
		t.Fatal(err)
	}
	if len(leftovers) != 0 {
		t.Fatalf("interrupted tar left partial output or staging dir in destination: %v", leftovers)
	}
	// Retrying the same direct copy into dstDir4 must pass conflict checks and succeed.
	knownHosts5 := filepath.Join(root, ".motty-known_hosts.retry")
	if err := os.WriteFile(knownHosts5, []byte("host ssh-ed25519 AAAA\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	script5 := plan.buildScript(dstDir4, knownHosts5, directSourceCaps{ssh: true, tar: true})
	cmd5 := exec.Command("/bin/sh", "-c", script5)
	cmd5.Env = append(os.Environ(), "PATH="+fakeBin+":"+os.Getenv("PATH"))
	if out5, err5 := cmd5.CombinedOutput(); err5 != nil {
		t.Fatalf("retry after interrupted tar failed: %v\noutput:\n%s", err5, out5)
	}
	for rel, want := range map[string]string{
		"my file.txt":        "hello space",
		"-dash.txt":          "leading dash",
		"sub dir/nested.txt": "deep content",
	} {
		got, err := os.ReadFile(filepath.Join(dstDir4, rel))
		if err != nil {
			t.Fatalf("retry missing %s: %v", rel, err)
		}
		if string(got) != want {
			t.Fatalf("retry %s = %q, want %q", rel, got, want)
		}
	}

	// 5. Source tar failure that still produces a valid archive read by
	// destination tar must NOT publish any entries and must clean up the
	// remote staging directory so retry succeeds.
	dstDir5 := filepath.Join(root, "dst5")
	srcFailBin := filepath.Join(root, "srcfailbin")
	for _, dir := range []string{dstDir5, srcFailBin} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(srcFailBin, "ssh"), []byte(sshShim), 0o755); err != nil {
		t.Fatal(err)
	}
	tarSrcFailShim := `#!/bin/sh
case "$*" in
  *-cf*)
    ` + shellQuote(realTar) + ` "$@"
    exit 2
    ;;
  *)
    exec ` + shellQuote(realTar) + ` "$@"
    ;;
esac
`
	if err := os.WriteFile(filepath.Join(srcFailBin, "tar"), []byte(tarSrcFailShim), 0o755); err != nil {
		t.Fatal(err)
	}
	knownHosts6 := filepath.Join(root, ".motty-known_hosts.srcfail")
	if err := os.WriteFile(knownHosts6, []byte("host ssh-ed25519 AAAA\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	script6 := plan.buildScript(dstDir5, knownHosts6, directSourceCaps{ssh: true, tar: true})
	cmd6 := exec.Command("/bin/sh", "-c", script6)
	cmd6.Env = append(os.Environ(), "PATH="+srcFailBin+":"+os.Getenv("PATH"))
	if out6, err6 := cmd6.CombinedOutput(); err6 == nil {
		t.Fatalf("expected source tar failure to fail, got success: %q", out6)
	}
	leftovers5, err := os.ReadDir(dstDir5)
	if err != nil {
		t.Fatal(err)
	}
	if len(leftovers5) != 0 {
		t.Fatalf("source tar failure published entries or left stage dir: %v", leftovers5)
	}

	// 6. Publishing never replaces a racing regular file or dangling symlink
	// and rolls back earlier published entries in the same batch.
	for _, kind := range []string{"file", "dangling-symlink"} {
		t.Run("PublishRace_"+kind, func(t *testing.T) {
			raceDir := filepath.Join(root, "race-"+kind)
			stageDir := filepath.Join(raceDir, ".motty-direct-stage.test")
			if err := os.MkdirAll(stageDir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(stageDir, "first.txt"), []byte("new1"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(stageDir, "second.txt"), []byte("new2"), 0o644); err != nil {
				t.Fatal(err)
			}
			// Inject a ln shim that creates the racing target right before
			// linking second.txt (after first.txt has already been published).
			raceBin := filepath.Join(root, "racebin-"+kind)
			if err := os.MkdirAll(raceBin, 0o755); err != nil {
				t.Fatal(err)
			}
			realLn, err := exec.LookPath("ln")
			if err != nil {
				t.Fatal(err)
			}
			createRace := `printf 'keep' > ./second.txt`
			if kind == "dangling-symlink" {
				createRace = shellQuote(realLn) + ` -s /nonexistent/motty-race ./second.txt`
			}
			lnShim := `#!/bin/sh
if [ "$2" = "./second.txt" ]; then
  ` + createRace + `
fi
exec ` + shellQuote(realLn) + ` "$@"
`
			if err := os.WriteFile(filepath.Join(raceBin, "ln"), []byte(lnShim), 0o755); err != nil {
				t.Fatal(err)
			}
			pubCmd := directTarPublishCommand(raceDir, []string{"first.txt", "second.txt"})
			cmd := exec.Command("/bin/sh", "-c", pubCmd, "_", "./.motty-direct-stage.test")
			cmd.Env = append(os.Environ(), "PATH="+raceBin+":"+os.Getenv("PATH"))
			out, err := cmd.CombinedOutput()
			if err == nil || !strings.Contains(string(out), "motty-direct-exists") {
				t.Fatalf("expected conflict on %s race, got err=%v out=%q", kind, err, out)
			}
			// first.txt must have been rolled back and stage dir removed.
			if _, statErr := os.Lstat(filepath.Join(raceDir, "first.txt")); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("first.txt was not rolled back: %v", statErr)
			}
			if _, statErr := os.Lstat(stageDir); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("stage dir was not removed: %v", statErr)
			}
			// second.txt must remain intact (not overwritten).
			if kind == "file" {
				got, readErr := os.ReadFile(filepath.Join(raceDir, "second.txt"))
				if readErr != nil || string(got) != "keep" {
					t.Fatalf("racing file was overwritten: %q (err=%v)", got, readErr)
				}
			} else {
				target, readErr := os.Readlink(filepath.Join(raceDir, "second.txt"))
				if readErr != nil || target != "/nonexistent/motty-race" {
					t.Fatalf("racing dangling symlink was overwritten: %q (err=%v)", target, readErr)
				}
			}
		})
	}

	// 7. Cancellation (SIGTERM) between publishes rolls back already-published
	// entries and removes the staging directory, so retry succeeds cleanly.
	cancelDir := filepath.Join(root, "cancel-between")
	cancelStage := filepath.Join(cancelDir, ".motty-direct-stage.cancel")
	cancelBin := filepath.Join(root, "cancelbin")
	for _, dir := range []string{cancelStage, cancelBin} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(cancelStage, "my file.txt"), []byte("hello space"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cancelStage, "-dash.txt"), []byte("leading dash"), 0o644); err != nil {
		t.Fatal(err)
	}
	realLn, err := exec.LookPath("ln")
	if err != nil {
		t.Fatal(err)
	}
	lnCancelShim := `#!/bin/sh
if [ "$2" = "./-dash.txt" ]; then
  kill -TERM "$PPID"
  exit 143
fi
exec ` + shellQuote(realLn) + ` "$@"
`
	if err := os.WriteFile(filepath.Join(cancelBin, "ln"), []byte(lnCancelShim), 0o755); err != nil {
		t.Fatal(err)
	}
	cancelPub := directTarPublishCommand(cancelDir, []string{"my file.txt", "-dash.txt"})
	cancelCmd := exec.Command("/bin/sh", "-c", cancelPub, "_", "./.motty-direct-stage.cancel")
	cancelCmd.Env = append(os.Environ(), "PATH="+cancelBin+":"+os.Getenv("PATH"))
	if out, err := cancelCmd.CombinedOutput(); err == nil {
		t.Fatalf("expected SIGTERM cancellation to fail, got success: %q", out)
	}
	leftoversCancel, err := os.ReadDir(cancelDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(leftoversCancel) != 0 {
		t.Fatalf("cancel between publishes left entries behind: %v", leftoversCancel)
	}
	// Retry into cancelDir must now succeed cleanly.
	knownHosts7 := filepath.Join(root, ".motty-known_hosts.cancelretry")
	if err := os.WriteFile(knownHosts7, []byte("host ssh-ed25519 AAAA\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	script7 := plan.buildScript(cancelDir, knownHosts7, directSourceCaps{ssh: true, tar: true})
	cmd7 := exec.Command("/bin/sh", "-c", script7)
	cmd7.Env = append(os.Environ(), "PATH="+fakeBin+":"+os.Getenv("PATH"))
	if out7, err7 := cmd7.CombinedOutput(); err7 != nil {
		t.Fatalf("retry after cancel between publishes failed: %v\noutput:\n%s", err7, out7)
	}
}
