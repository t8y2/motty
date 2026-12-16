package workbench

import (
	"context"
	"os"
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
	for _, want := range []string{"cd -- '/srv/dst'", "motty-direct-exists", "cp -pPR --", "trap 'cleanup"} {
		if !strings.Contains(script, want) {
			t.Fatalf("buildSameServerCopyScript missing %q in:\n%s", want, script)
		}
	}
}
