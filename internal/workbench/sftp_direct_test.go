package workbench

import (
	"context"
	"fmt"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

func TestSameServerDirectCopyUsesRemoteCpWithoutRelay(t *testing.T) {
	state, session, fake, remote := openTestSFTP(t)
	remote.mu.Lock()
	remote.entries["/home/test/target"] = nil
	remote.mu.Unlock()

	var execCommands []string
	fake.mu.Lock()
	fake.exec = func(_ context.Context, command string, _ int) (sshconn.ExecResult, error) {
		execCommands = append(execCommands, command)
		remote.mu.Lock()
		remote.entries["/home/test/target"] = []os.FileInfo{
			workbenchFileInfo{name: "docs", mode: os.ModeDir | 0o755, when: time.Unix(1_700_000_300, 0)},
		}
		remote.mu.Unlock()
		return sshconn.ExecResult{ExitCode: 0}, nil
	}
	fake.mu.Unlock()

	// Select "docs" in /home/test and copy it via the clipboard.
	clickSFTPRow(t, state, session.files, "docs")
	copied, err := state.copySFTPSelection(session.files)
	if err != nil || !copied {
		t.Fatalf("copySFTPSelection = (%v, %v), want (true, nil)", copied, err)
	}

	// Navigate to /home/test/target and paste.
	state.listSFTP(session.files, "/home/test/target")
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.busy && view.path == "/home/test/target" && len(view.prefetching) == 0
	})
	readsBeforePaste := remote.readCount("/home/test/docs")
	if !state.pasteSFTPClipboard(session.files) {
		t.Fatal("pasteSFTPClipboard returned false")
	}

	waitSFTP(t, state, session, func(view *sftpView) bool {
		if view.busy || len(view.rows) != 1 || view.rows[0].entry.Name != "docs" {
			return false
		}
		for _, entry := range state.transfers.entries {
			if entry.snapshot.Operation == sftpclient.OperationDirectCopy && entry.snapshot.State == sftpclient.TransferCompleted {
				return true
			}
		}
		return false
	})

	if len(execCommands) != 1 || !strings.Contains(execCommands[0], "cp -pPR --") {
		t.Fatalf("expected single server-side cp -pPR exec, got %v", execCommands)
	}
	if reads := remote.readCount("/home/test/docs"); reads != readsBeforePaste {
		t.Fatalf("expected no additional SFTP directory reads on /home/test/docs during direct copy (before=%d, after=%d)", readsBeforePaste, reads)
	}
	for _, entry := range state.transfers.entries {
		if entry.snapshot.Operation == sftpclient.OperationRemoteCopy {
			t.Fatalf("unexpected relayed OperationRemoteCopy queued: %+v", entry.snapshot)
		}
		if entry.snapshot.Operation == sftpclient.OperationDirectCopy {
			if entry.size != "—" {
				t.Fatalf("folder direct copy reported a byte size it does not know: %q", entry.size)
			}
		}
	}
	if want := fmt.Sprintf(state.messages.SFTPCopiedUnknownSizeFmt, "/home/test/target"); session.files.status != want {
		t.Fatalf("copy status = %q, want %q", session.files.status, want)
	}
}

func TestSameServerDirectCopyFallsBackWhenExecRefused(t *testing.T) {
	state, session, fake, remote := openTestSFTP(t)
	remote.mu.Lock()
	remote.entries["/home/test/target"] = nil
	remote.mu.Unlock()

	fake.mu.Lock()
	fake.exec = func(_ context.Context, _ string, _ int) (sshconn.ExecResult, error) {
		return sshconn.ExecResult{}, sshconn.ErrCommandRefused
	}
	fake.mu.Unlock()

	clickSFTPRow(t, state, session.files, "docs")
	copied, err := state.copySFTPSelection(session.files)
	if err != nil || !copied {
		t.Fatalf("copySFTPSelection = (%v, %v), want (true, nil)", copied, err)
	}

	state.listSFTP(session.files, "/home/test/target")
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.busy && view.path == "/home/test/target"
	})
	if !state.pasteSFTPClipboard(session.files) {
		t.Fatal("pasteSFTPClipboard returned false")
	}

	waitSFTP(t, state, session, func(view *sftpView) bool {
		for _, entry := range state.transfers.entries {
			if entry.snapshot.Operation == sftpclient.OperationRemoteCopy && entry.snapshot.State == sftpclient.TransferCompleted {
				return true
			}
		}
		return false
	})
	for _, entry := range state.transfers.entries {
		if entry.snapshot.Operation == sftpclient.OperationDirectCopy {
			t.Fatalf("superseded direct copy left a card behind: %+v", entry.snapshot)
		}
	}
}

func TestSameServerDirectCopyGuardsSelfDescendantAndScriptShape(t *testing.T) {
	state, session, fake, _ := openTestSFTP(t)
	execCalled := false
	fake.mu.Lock()
	fake.exec = func(_ context.Context, _ string, _ int) (sshconn.ExecResult, error) {
		execCalled = true
		return sshconn.ExecResult{ExitCode: 0}, nil
	}
	fake.mu.Unlock()

	entries := []sftpclient.Entry{{Name: "docs", Mode: os.ModeDir | 0o755}}
	if state.queueSameServerCopies(session.files, copySourceFromView(session.files), "/home/test", "/home/test/docs/sub", entries) {
		t.Fatal("expected queueSameServerCopies to refuse copying a directory into its own descendant")
	}
	if execCalled {
		t.Fatal("exec should not be called when copying a directory into itself")
	}

	script := buildSameServerCopyScript("/srv/dst", []string{"/srv/src/big dir"})
	for _, want := range []string{"cd -- '/srv/dst'", "motty-direct-exists", "cp -pPR --", "mktemp -d ./.motty-direct-stage.XXXXXX", "motty-direct-tar-started"} {
		if !strings.Contains(script, want) {
			t.Fatalf("buildSameServerCopyScript missing %q in:\n%s", want, script)
		}
	}
	if strings.Contains(script, `rm -rf -- "./$name"`) {
		t.Fatalf("same-server script cleans up with a blind removal of destination names:\n%s", script)
	}
}

func TestSameServerDirectCopyConflictHandsOffToRelayedReplace(t *testing.T) {
	state, session, fake, remote := openTestSFTP(t)
	remote.mu.Lock()
	remote.entries["/home/test/target"] = []os.FileInfo{
		workbenchFileInfo{name: "docs", mode: os.ModeDir | 0o755, when: time.Unix(1_700_000_300, 0)},
	}
	remote.entries["/home/test/target/docs"] = []os.FileInfo{
		workbenchFileInfo{name: "old.txt", size: 3, mode: 0o644, when: time.Unix(1_700_000_300, 0)},
	}
	remote.files["/home/test/target/docs/old.txt"] = []byte("old")
	remote.mu.Unlock()

	fake.mu.Lock()
	fake.exec = func(_ context.Context, _ string, _ int) (sshconn.ExecResult, error) {
		return sshconn.ExecResult{ExitCode: 1, Stdout: []byte("motty-direct-exists\n")}, nil
	}
	fake.mu.Unlock()

	clickSFTPRow(t, state, session.files, "docs")
	copied, err := state.copySFTPSelection(session.files)
	if err != nil || !copied {
		t.Fatalf("copySFTPSelection = (%v, %v), want (true, nil)", copied, err)
	}
	state.listSFTP(session.files, "/home/test/target")
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.busy && view.path == "/home/test/target" && len(view.prefetching) == 0
	})
	if !state.pasteSFTPClipboard(session.files) {
		t.Fatal("pasteSFTPClipboard returned false")
	}
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return state.transferConflictView() == view && len(view.conflictPrompt.targets) == 1
	})
	target := state.transfers.capturedEntry(session.files.conflictPrompt.targets[0])
	if target == nil || target.snapshot.Operation != sftpclient.OperationRemoteCopy {
		t.Fatalf("conflict prompt target = %+v, want the relayed remote copy", target)
	}
	for _, entry := range state.transfers.entries {
		if entry.snapshot.Operation == sftpclient.OperationDirectCopy {
			t.Fatalf("superseded direct copy must leave no failed card behind: %+v conflict=%v", entry.snapshot, entry.conflict)
		}
	}
	state.Click(hitTransferConflictReplace)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		if state.transferConflictView() != nil || view.busy {
			return false
		}
		for _, entry := range state.transfers.entries {
			if entry.snapshot.Operation == sftpclient.OperationRemoteCopy && entry.snapshot.State == sftpclient.TransferCompleted {
				return true
			}
		}
		return false
	})
	for _, entry := range state.transfers.entries {
		if entry.snapshot.Operation == sftpclient.OperationDirectCopy {
			t.Fatalf("completed replacement still shows the superseded direct card: %+v", entry.snapshot)
		}
	}
	remote.mu.Lock()
	got := string(remote.files["/home/test/target/docs/guide.md"])
	remote.mu.Unlock()
	if got != "guide\n" {
		t.Fatalf("replaced copy content = %q, want %q", got, "guide\n")
	}
}

func TestSameServerCopyReportsProgressOncePublishingStarts(t *testing.T) {
	plan := sameServerCopyPlan{
		exec: func(context.Context, string, int) (sshconn.ExecResult, error) {
			return sshconn.ExecResult{ExitCode: 1, Stdout: []byte("motty-direct-tar-started\ncp: disk full\n")}, nil
		},
		sources: []string{"/srv/src/docs"},
	}
	reported := false
	err := plan.run(context.Background(), "/srv/dst", func(p sftpclient.DirectProgress) {
		reported = p.FilesDone > 0
	})
	if err == nil {
		t.Fatal("expected the failed publish to return an error")
	}
	if !reported {
		t.Fatal("a failure after publishing started must report progress so the relay cannot overwrite the destination")
	}
	plan.exec = func(context.Context, string, int) (sshconn.ExecResult, error) {
		return sshconn.ExecResult{}, sshconn.ErrCommandRefused
	}
	reported = false
	if err := plan.run(context.Background(), "/srv/dst", func(p sftpclient.DirectProgress) {
		reported = p.FilesDone > 0
	}); err == nil {
		t.Fatal("expected a refused exec to return an error")
	}
	if reported {
		t.Fatal("a refused exec never touched the destination and must leave the relay fallback available")
	}
}

func TestSameRemoteCopyServerRequiresSameLiveEndpoint(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	newView := func(conn Connection, address, jump, proxy string) *sftpView {
		tab := &sftpPaneTab{session: Session{
			host:       Host{Protocol: protocolSSH},
			Address:    address,
			jumpPath:   jump,
			proxyRoute: proxy,
			conn:       conn,
		}}
		return &sftpView{paneTab: tab}
	}
	dest := newView(nil, "deploy@host:22", "", "")
	source := newView(nil, "deploy@host:22", "", "")
	if !sameRemoteCopyServer(state, copySourceFromView(source), dest) {
		t.Fatal("views dialed to the same address and route should share the server")
	}
	source.paneTab.session.jumpPath = "bastion"
	if sameRemoteCopyServer(state, copySourceFromView(source), dest) {
		t.Fatal("a different jump chain can reach a different server at the same address")
	}
	source.paneTab.session.jumpPath = ""
	source.paneTab.session.proxyRoute = "proxy-a"
	dest.paneTab.session.proxyRoute = "proxy-b"
	if sameRemoteCopyServer(state, copySourceFromView(source), dest) {
		t.Fatal("different proxy routes must not be treated as the same server")
	}
	// A live shared connection still means the same server even if one view's
	// host was edited since it was dialed.
	conn := session.conn
	if conn == nil {
		conn = &fakeConn{}
	}
	source.paneTab.session.conn = conn
	dest.paneTab.session.conn = conn
	if !sameRemoteCopyServer(state, copySourceFromView(source), dest) {
		t.Fatal("views sharing one live connection are on the same server")
	}
	source.paneTab.session.Address = "deploy@host:2200"
	if !sameRemoteCopyServer(state, copySourceFromView(source), dest) {
		t.Fatal("a shared live connection outranks the address saved on one tab")
	}
	source.paneTab.session.conn = nil
	dest.paneTab.session.conn = nil
	if sameRemoteCopyServer(state, copySourceFromView(source), dest) {
		t.Fatal("edited addresses on separate connections must not match")
	}
	if sameRemoteCopyServer(state, copySourceFromView(source), nil) {
		t.Fatal("a missing destination view cannot share a server")
	}
}

func TestSameServerCopySkipsSudoAndProbeRefusedViews(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	entries := []sftpclient.Entry{{Name: "docs", Mode: os.ModeDir | 0o755}}
	source := copySourceFromView(session.files)
	session.files.sudo = true
	if state.queueSameServerCopies(session.files, source, "/home/test", "/home/test/target", entries) {
		t.Fatal("sudo file session must use the relayed route")
	}
	session.files.sudo = false
	session.host.ProbesRefused = true
	if state.queueSameServerCopies(session.files, source, "/home/test", "/home/test/target", entries) {
		t.Fatal("a host that refuses probes must use the relayed route")
	}
	session.host.ProbesRefused = false
	if len(state.transfers.entries) != 0 {
		t.Fatalf("skipped direct copies still queued transfer cards: %+v", state.transfers.entries)
	}
}

func runSameServerCopyScript(t *testing.T, targetDir string, sources []string) (string, error) {
	t.Helper()
	cmd := osexec.Command("sh", "-c", buildSameServerCopyScript(targetDir, sources))
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestSameServerCopyScriptPublishesQuotedNamesAndRefusesConflicts(t *testing.T) {
	if _, err := osexec.LookPath("sh"); err != nil {
		t.Skip("POSIX sh is not available on this platform")
	}
	root := t.TempDir()
	src := filepath.Join(root, "源 目录's")
	if err := os.MkdirAll(filepath.Join(src, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "a b'c.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "sub", "nested.txt"), []byte("nested"), 0o600); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(root, "dst 'dir'")
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := runSameServerCopyScript(t, dst, []string{src})
	if err != nil {
		t.Fatalf("script failed: %v\n%s", err, out)
	}
	got, err := os.ReadFile(filepath.Join(dst, filepath.Base(src), "a b'c.txt"))
	if err != nil || string(got) != "hello" {
		t.Fatalf("copied file = %q, %v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(dst, filepath.Base(src), "sub", "nested.txt")); err != nil || string(got) != "nested" {
		t.Fatalf("nested file = %q, %v", got, err)
	}
	entries, err := os.ReadDir(dst)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != filepath.Base(src) {
		t.Fatalf("destination entries = %v, want only the copied source", entries)
	}

	// A second run must fail at the destination check without removing or
	// replacing what the first run published.
	extra := filepath.Join(root, "extra")
	if err := os.MkdirAll(extra, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(extra, "new.txt"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dst, filepath.Base(extra), "keep.txt"), []byte("keep"), 0o644); err != nil {
		if err := os.MkdirAll(filepath.Join(dst, filepath.Base(extra)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dst, filepath.Base(extra), "keep.txt"), []byte("keep"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out, err = runSameServerCopyScript(t, dst, []string{extra})
	if err == nil || !strings.Contains(out, "motty-direct-exists") {
		t.Fatalf("conflict run = (%v, %q), want motty-direct-exists failure", err, out)
	}
	if got, err := os.ReadFile(filepath.Join(dst, filepath.Base(extra), "keep.txt")); err != nil || string(got) != "keep" {
		t.Fatalf("concurrent destination file was changed: %q, %v", got, err)
	}
	entries, err = os.ReadDir(dst)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".motty-direct-stage.") {
			t.Fatalf("staging directory left behind: %s", entry.Name())
		}
	}
}

func TestSameServerCopyScriptPreservesSymlinksWhenSupported(t *testing.T) {
	if _, err := osexec.LookPath("sh"); err != nil {
		t.Skip("POSIX sh is not available on this platform")
	}
	probe := t.TempDir()
	if err := os.Symlink(".", filepath.Join(probe, "link")); err != nil {
		t.Skip("symlinks are unavailable on this platform")
	}
	if err := osexec.Command("ln", "-sT", ".", filepath.Join(probe, "probe")).Run(); err != nil {
		t.Skip("remote ln does not support -T; symlink entries use the relayed route")
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "target.txt"), []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(root, "link")
	if err := os.Symlink("target.txt", src); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(root, "dst")
	if err := os.Mkdir(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := runSameServerCopyScript(t, dst, []string{src}); err != nil {
		t.Fatalf("script failed: %v\n%s", err, out)
	}
	link := filepath.Join(dst, "link")
	info, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("copied entry is not a symlink: %v", info.Mode())
	}
	target, err := os.Readlink(link)
	if err != nil || target != "target.txt" {
		t.Fatalf("copied symlink target = %q, %v", target, err)
	}
}

func TestDirectCopyScriptsGuardSymlinksUnderFollowAndSkip(t *testing.T) {
	for _, mode := range []sftpclient.SymlinkMode{sftpclient.SymlinkFollow, sftpclient.SymlinkSkip} {
		same := buildSameServerCopyScriptWithMode("/dst", []string{"/src/dir"}, mode)
		if !strings.Contains(same, `find "$@" -type l`) {
			t.Fatalf("same-server script for mode %v missing symlink fallback check:\n%s", mode, same)
		}
		cross := (directCopyPlan{
			sourceDir:   "/src",
			sources:     []string{"/src/dir"},
			target:      "u@host",
			port:        22,
			symlinkMode: mode,
		}).buildScript("/dst", "/tmp/kh", directSourceCaps{rsync: true, tar: true})
		if !strings.Contains(cross, "-type l") {
			t.Fatalf("cross-server script for mode %v missing symlink fallback check:\n%s", mode, cross)
		}
	}
	preserveSame := buildSameServerCopyScriptWithMode("/dst", []string{"/src/dir"}, sftpclient.SymlinkPreserve)
	if strings.Contains(preserveSame, `find "$@" -type l`) {
		t.Fatalf("same-server script for Preserve should not reject symlinks:\n%s", preserveSame)
	}
	preserveCross := (directCopyPlan{
		sourceDir:   "/src",
		sources:     []string{"/src/dir"},
		target:      "u@host",
		port:        22,
		symlinkMode: sftpclient.SymlinkPreserve,
	}).buildScript("/dst", "/tmp/kh", directSourceCaps{rsync: true, tar: true})
	if strings.Contains(preserveCross, "-type l") {
		t.Fatalf("cross-server script for Preserve should not reject symlinks:\n%s", preserveCross)
	}
}
