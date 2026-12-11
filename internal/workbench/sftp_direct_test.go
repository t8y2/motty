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
	probeFails       bool
	agentUnavailable bool
	inputCmd         string
	records          string
	streamCmd        string
	streamOut        []string
	streamErr        error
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
	return sshconn.ExecResult{Stdout: []byte("motty-direct-ok\n")}, nil
}

func (conn *directTestConn) RunCommandInput(ctx context.Context, command string, input []byte, limit int) ([]byte, error) {
	conn.mu.Lock()
	defer conn.mu.Unlock()
	conn.inputCmd = command
	conn.records = string(input)
	return []byte("/tmp/.motty-known_hosts.test\n"), nil
}

func (conn *directTestConn) StreamCommandAgentForwarded(ctx context.Context, command string, limit int, line func([]byte) bool) error {
	conn.mu.Lock()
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
	if !strings.Contains(probe, "command -v bash") {
		t.Fatalf("probe = %q", probe)
	}
	if !strings.Contains(input, "mktemp") || !strings.Contains(records, "staging.example.com ") {
		t.Fatalf("host-key install: cmd %q records %q", input, records)
	}
	if !strings.Contains(records, revokedLine) {
		t.Fatalf("the revoked record did not travel to the source: %q", records)
	}
	if !strings.Contains(stream, "rsync -a") || !strings.Contains(stream, "deploy@staging.example.com:") ||
		!strings.Contains(stream, "/home/test/notes.txt") || !strings.Contains(stream, "UserKnownHostsFile=") {
		t.Fatalf("rsync command = %q", stream)
	}
	// The batch refuses a taken top-level name before rsync runs, the way the
	// relayed ExistingFail route does. (The script is quoted once more for
	// bash, so only the unquoted fragments can be matched here.)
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
	for _, shell := range shells {
		for _, check := range []struct {
			want  int
			paths []string
		}{
			{want: 0, paths: []string{absent}},
			{want: 0, paths: []string{spaced, absent}},
			{want: 1, paths: []string{existing, absent}},
			{want: 1, paths: []string{absent, existing}},
		} {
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
