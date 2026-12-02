//go:build !windows

package sftpclient

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// A save replaces the inode, so on a server that lets the account change
// ownership the staged file must be given the original owner before the rename.
// Only root can hand a file to another account, so this runs where the test
// process is root (CI containers or a throwaway root shell).
func TestWorkerKeepsTheOwnerOfAFileOwnedByAnotherAccount(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("changing a file's owner needs root")
	}
	worker, root := newProtocolWorker(t)
	remotePath := filepath.Join(root, "shared.conf")
	if err := os.WriteFile(remotePath, []byte("before\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	const owner, group = 4242, 4343
	if err := os.Chown(remotePath, owner, group); err != nil {
		t.Fatal(err)
	}
	if !worker.OpenText("shared.conf") {
		t.Fatal("open was not queued")
	}
	opened := waitResult(t, worker)
	if opened.Err != nil {
		t.Fatal(opened.Err)
	}
	if !worker.SaveText("shared.conf", "after\n", opened.Document.Revision, false) {
		t.Fatal("save was not queued")
	}
	if saved := waitResult(t, worker); saved.Err != nil {
		t.Fatalf("save = %+v", saved)
	}
	info, err := os.Stat(remotePath)
	if err != nil {
		t.Fatal(err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatalf("no POSIX stat: %T", info.Sys())
	}
	if stat.Uid != owner || stat.Gid != group {
		t.Fatalf("owner = %d:%d, want %d:%d", stat.Uid, stat.Gid, owner, group)
	}
	if content, err := os.ReadFile(remotePath); err != nil || string(content) != "after\n" {
		t.Fatalf("remote = %q, %v", content, err)
	}
}
