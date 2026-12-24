package sftpclient

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pkg/sftp"
)

// A replacement is a new file, so it has to be given the owner of the one it
// takes the place of. Where the server refuses that, or does not say who the
// owner is, the file already there stays.
func TestUploadKeepsTheOwnerOfAReplacedFile(t *testing.T) {
	type owner struct {
		uid, gid uint32
		hidden   bool // the server's replies leave this owner out
	}
	for _, test := range []struct {
		name             string
		original, staged owner
		refused          bool
		chown            string
		kept             bool
	}{
		{name: "same account", original: owner{uid: 1000, gid: 1000}, staged: owner{uid: 1000, gid: 1000}},
		{name: "both root"},
		{name: "another account", original: owner{uid: 4242, gid: 4343}, chown: "4242:4343"},
		{name: "another group", original: owner{uid: 1000, gid: 4343}, staged: owner{uid: 1000, gid: 1000}, chown: "1000:4343"},
		{name: "root's file", staged: owner{uid: 1000, gid: 1000}, chown: "0:0"},
		{name: "refused", original: owner{uid: 4242, gid: 4343}, staged: owner{uid: 1000, gid: 1000}, refused: true, kept: true},
		{name: "original not reported", original: owner{4242, 4343, true}, kept: true},
		{name: "staged not reported", original: owner{uid: 4242, gid: 4343}, staged: owner{hidden: true}, chown: "4242:4343"},
		{name: "root's file, staged not reported", staged: owner{1000, 1000, true}, chown: "0:0"},
		{name: "neither reported", original: owner{4242, 4343, true}, staged: owner{hidden: true}, kept: true},
	} {
		for _, shape := range []string{"file", "file with a leftover partial", "folder", "folder with a bare listing"} {
			t.Run(test.name+"/"+shape, func(t *testing.T) {
				source := t.TempDir()
				local, remote, folder := filepath.Join(source, "app.conf"), "/etc/app.conf", strings.HasPrefix(shape, "folder")
				if err := os.WriteFile(local, []byte("after"), 0o600); err != nil {
					t.Fatal(err)
				}
				server := newAttrServer(test.staged.uid, test.staged.gid)
				server.folder("/etc", 0o755)
				server.file(remote, "before", 0o640, test.original.uid, test.original.gid)
				if shape == "file with a leftover partial" {
					server.file(remotePartialPath(remote, local), "an earlier try", 0o644, test.staged.uid, test.staged.gid)
				}
				server.ownerless = func(name string, listing bool) bool {
					if listing && shape == "folder with a bare listing" {
						return true
					}
					if strings.HasSuffix(name, ".part") {
						return test.staged.hidden
					}
					return test.original.hidden
				}
				server.before = func(method, _ string) error {
					if method == "Chown" && test.refused {
						return sftp.ErrSSHFxPermissionDenied
					}
					return nil
				}
				if folder {
					local, remote = source, "/etc"
				}
				worker := server.worker(t)
				worker.QueueUpload(local, remote, folder, ExistingReplace)
				result := resultWithin(t, worker, 10*time.Second)
				if errors.Is(result.Err, errOwnerUnpreserved) != test.kept || result.Err != nil && !test.kept {
					t.Fatalf("upload error = %v, original kept = %v", result.Err, test.kept)
				}
				want := attrNode{mode: 0o640, uid: test.original.uid, gid: test.original.gid, data: "after"}
				if test.kept {
					want.data = "before"
				}
				if got := server.node("/etc/app.conf"); got != want {
					t.Errorf("file = %+v, want %+v", got, want)
				}
				if chown := strings.Join(server.chowns, " "); chown != test.chown {
					t.Errorf("owner changes = %q, want %q", chown, test.chown)
				}
				if left := server.children("/etc"); len(left) != 1 {
					t.Errorf("a staged file was left behind: %v", left)
				}
			})
		}
	}
}

// An editor can write into the file itself, which keeps its owner whoever that
// is, so a save goes through where an upload has to stop.
func TestEditorSaveKeepsAnOwnerTheServerDoesNotReport(t *testing.T) {
	server := newAttrServer(1000, 1000)
	server.folder("/etc", 0o755)
	server.file("/etc/app.conf", "before", 0o664, 4242, 4343)
	server.ownerless = func(string, bool) bool { return true }
	worker := server.worker(t)
	worker.OpenText("/etc/app.conf")
	opened := resultWithin(t, worker, 10*time.Second)
	if opened.Err != nil {
		t.Fatal(opened.Err)
	}
	worker.SaveText("/etc/app.conf", "after", opened.Document.Revision, false)
	if saved := resultWithin(t, worker, 10*time.Second); saved.Err != nil {
		t.Fatal(saved.Err)
	}
	if got, want := server.node("/etc/app.conf"), (attrNode{0o664, 4242, 4343, "after"}); got != want {
		t.Errorf("file = %+v, want %+v", got, want)
	}
	if left := server.children("/etc"); len(left) != 1 {
		t.Errorf("a staged file was left behind: %v", left)
	}
}
