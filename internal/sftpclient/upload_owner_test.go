package sftpclient

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pkg/sftp"
)

// ownerReplies are the ways a server can say whose a file is: when it is asked
// about a path, as OpenSSH does and also in a listing, in one of the two only, as
// JumpServer in a listing, or not at all.
var ownerReplies = map[string]func(name string, listing bool) bool{
	"in every reply":  func(string, bool) bool { return false },
	"not in listings": func(_ string, listing bool) bool { return listing },
	"in listings":     func(_ string, listing bool) bool { return !listing },
	"nowhere":         func(string, bool) bool { return true },
}

// A replacement is a new file, so it has to be given the owner of the one it
// takes the place of. The file already there stays where the server does not say
// whose it is, and where it does not make the change, whether it says so or not.
func TestUploadKeepsTheOwnerOfAReplacedFile(t *testing.T) {
	type account struct{ uid, gid uint32 }
	for name, test := range map[string]struct{ session, original account }{
		"own file":        {account{1000, 1000}, account{1000, 1000}},
		"root's own file": {},
		"another account": {account{}, account{4242, 4343}},
		"another group":   {account{1000, 1000}, account{1000, 4343}},
		"root's file":     {account{1000, 1000}, account{}},
	} {
		for told, ownerless := range ownerReplies {
			for change, answer := range map[string]error{"made": nil, "refused": sftp.ErrSSHFxPermissionDenied, "ignored": errIgnored} {
				for _, folder := range []bool{false, true} {
					t.Run(fmt.Sprintf("%s/owner %s/change %s/folder=%v", name, told, change, folder), func(t *testing.T) {
						source := t.TempDir()
						local, remote := filepath.Join(source, "app.conf"), "/etc/app.conf"
						if err := os.WriteFile(local, []byte("after"), 0o600); err != nil {
							t.Fatal(err)
						}
						server := newAttrServer(test.session.uid, test.session.gid)
						server.folder("/etc", 0o755)
						server.file(remote, "before", 0o640, test.original.uid, test.original.gid)
						server.ownerless = ownerless
						server.before = func(method, _ string) error {
							if method == "Chown" {
								return answer
							}
							return nil
						}
						if folder {
							local, remote = source, "/etc"
						} else { // an earlier try left its staged file
							server.file(remotePartialPath(remote, local), "early", 0o644, test.session.uid, test.session.gid)
						}
						worker := server.worker(t)
						worker.QueueUpload(local, remote, folder, ExistingReplace)
						result := resultWithin(t, worker, 10*time.Second)

						known, needed := told != "nowhere", test.original != test.session
						want := attrNode{0o640, test.original.uid, test.original.gid, "after"}
						if !known || needed && change != "made" {
							want.data = "before"
						}
						if kept := errors.Is(result.Err, errOwnerUnpreserved); kept != (want.data == "before") || result.Err != nil && !kept {
							t.Errorf("upload error = %v, want the file to be %q", result.Err, want.data)
						}
						if got := server.node("/etc/app.conf"); got != want {
							t.Errorf("file = %+v, want %+v", got, want)
						}
						wantChange := ""
						if known && needed {
							wantChange = fmt.Sprintf("%d:%d", test.original.uid, test.original.gid)
						}
						if got := strings.Join(server.chowns, " "); got != wantChange {
							t.Errorf("owner changes = %q, want %q", got, wantChange)
						}
						if left := server.children("/etc"); len(left) != 1 {
							t.Errorf("a staged file was left behind: %v", left)
						}
					})
				}
			}
		}
	}
}

// A listing can be long, so a server that only tells there whose a file is must
// not be asked for one with every file of a folder.
func TestOwnersTakeFewListings(t *testing.T) {
	const files = 40
	source := newAttrServer(1000, 1000)
	source.folder("/etc", 0o755)
	local := filepath.Join(t.TempDir(), "etc")
	if err := os.Mkdir(local, 0o755); err != nil {
		t.Fatal(err)
	}
	server := newAttrServer(1000, 1000)
	server.ownerless = ownerReplies["in listings"]
	server.folder("/etc", 0o755)
	for index := range files {
		name := fmt.Sprintf("/file%d", index)
		source.file("/etc"+name, "after", 0o644, 1000, 1000)
		server.file("/etc"+name, "before", 0o644, 1000, 1000)
		if err := os.WriteFile(local+name, []byte("after"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	worker := server.worker(t)
	for name, queue := range map[string]func() (uint64, bool){
		"upload": func() (uint64, bool) { return worker.QueueUpload(local, "/etc", true, ExistingReplace) },
		"copy": func() (uint64, bool) {
			return worker.QueueRemoteCopy(RemoteCopyRequest{
				Source: source.open, SourceRoot: "/", Sources: []string{"/etc"}, Destination: "/", Recursive: true, Policy: ExistingReplace,
			})
		},
	} {
		server.mu.Lock()
		server.listings = 0
		server.mu.Unlock()
		queue()
		if result := resultWithin(t, worker, 20*time.Second); result.Err != nil || result.Files != files {
			t.Fatalf("%s: %d files, %v", name, result.Files, result.Err)
		}
		server.mu.Lock()
		if server.listings > 3 {
			t.Errorf("%s: %d files took %d listings of their folder", name, files, server.listings)
		}
		server.mu.Unlock()
	}
}

// An editor can write into the file itself, which keeps its owner whoever that
// is, so a save goes through where an upload has to stop.
func TestEditorSaveKeepsTheOwner(t *testing.T) {
	for told, ownerless := range ownerReplies {
		server := newAttrServer(1000, 1000)
		server.folder("/etc", 0o755)
		server.file("/etc/app.conf", "before", 0o664, 4242, 4343)
		server.ownerless = ownerless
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
			t.Errorf("owner told %s: file = %+v, want %+v", told, got, want)
		}
		if left := server.children("/etc"); len(left) != 1 {
			t.Errorf("owner told %s: a staged file was left behind: %v", told, left)
		}
	}
}

// The file panel shows no owner where the server does not tell one.
func TestListingTellsRootFromAnUnreportedOwner(t *testing.T) {
	server := newAttrServer(0, 0)
	server.file("/reported", "", 0o644, 0, 0)
	server.file("/unreported", "", 0o644, 0, 0)
	server.ownerless = func(name string, _ bool) bool { return name == "/unreported" }
	worker := server.worker(t)
	worker.List("/")
	result := resultWithin(t, worker, 10*time.Second)
	if result.Err != nil || len(result.Entries) != 2 {
		t.Fatalf("listing = %+v, %v", result.Entries, result.Err)
	}
	for _, entry := range result.Entries {
		if entry.HasOwner != (entry.Name == "reported") || entry.UID != 0 || entry.GID != 0 {
			t.Errorf("%s: owner known = %v, %d:%d", entry.Name, entry.HasOwner, entry.UID, entry.GID)
		}
	}
}
