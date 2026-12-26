package sftpclient

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/sftp"
)

// ownerReplies are the ways a server can say whose a file is: when it is asked
// about a path, as OpenSSH does and also in a listing, in one of the two only, as
// JumpServer in a listing, for the file that was there but not for the one staged to
// replace it, as JumpServer where its listings leave hidden files out, or not at all.
var ownerReplies = map[string]func(name string, listing bool) bool{
	"in every reply":  func(string, bool) bool { return false },
	"not in listings": func(_ string, listing bool) bool { return listing },
	"in listings":     func(_ string, listing bool) bool { return !listing },
	"of the original": func(name string, _ bool) bool { return name != "/etc/app.conf" },
	"nowhere":         func(string, bool) bool { return true },
}

// A replacement is a new file, so it has to be given the owner of the one it
// takes the place of. The file already there stays where the server does not say
// whose either of them is, and where it does not make the change, whether it says so
// or not.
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

						known, checked := told != "nowhere", told != "nowhere" && told != "of the original"
						needed := test.original != test.session || !checked
						want := attrNode{0o640, test.original.uid, test.original.gid, "after"}
						if !checked || needed && change != "made" {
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

// An earlier try can have left one of the staged files as another account, and a
// server can keep quiet about a single one. So what it says about the first file of
// a folder is no answer for the second.
func TestNoStagedFileVouchesForAnother(t *testing.T) {
	type account struct{ uid, gid uint32 }
	other := account{4242, 4343}
	for name, test := range map[string]struct {
		session, original account
		left              string // the file that other left staged
		cleared           bool   // that one is gone when the transfer opens it
		untold            bool   // the server does not tell whose the second staged file is
		answer            error  // what it says to a change of owner
		changes           string
		kept              bool // the second file stays what it was
	}{
		"second not told":                          {session: other, original: other, untold: true, changes: "4242:4343", kept: true},
		"second left by another account":           {left: "b", changes: "0:0"},
		"second left by another account for good":  {left: "b", answer: errIgnored, changes: "0:0", kept: true},
		"first left by the owner":                  {original: other, left: "a", changes: "4242:4343"},
		"first left by the owner, changes ignored": {original: other, left: "a", answer: errIgnored, changes: "4242:4343", kept: true},
		"second left by the owner and cleared":     {original: other, left: "b", cleared: true, changes: "4242:4343 4242:4343"},
	} {
		for _, way := range []string{"upload", "copy"} {
			t.Run(name+"/"+way, func(t *testing.T) {
				local, source := t.TempDir(), newAttrServer(0, 0)
				server := newAttrServer(test.session.uid, test.session.gid)
				server.folder("/etc", 0o755)
				staged := map[string]string{}
				for _, file := range []string{"a", "b"} {
					from := filepath.Join(local, file)
					if err := os.WriteFile(from, []byte("after"), 0o644); err != nil {
						t.Fatal(err)
					}
					if way == "copy" {
						from = "/" + file
						source.file(from, "after", 0o644, 0, 0)
					}
					staged[file] = remotePartialPath("/etc/"+file, from)
					server.file("/etc/"+file, "before", 0o644, test.original.uid, test.original.gid)
				}
				if test.left != "" {
					server.file(staged[test.left], "early", 0o644, other.uid, other.gid)
				}
				server.ownerless = func(name string, listing bool) bool {
					return !listing || test.untold && name == staged["b"]
				}
				server.before = func(method, name string) error {
					if method == "Chown" {
						return test.answer
					}
					if method == "Open" && name == staged["b"] && test.cleared {
						server.mu.Lock()
						delete(server.nodes, name)
						server.mu.Unlock()
					}
					return nil
				}
				worker := server.worker(t)
				// One file after the other, as a copy does anyway.
				worker.latchSerial(worker.snapshot())
				if way == "copy" {
					worker.QueueRemoteCopy(RemoteCopyRequest{
						Source: source.open, SourceRoot: "/", Sources: []string{"/a", "/b"}, Destination: "/etc", Policy: ExistingReplace,
					})
				} else {
					worker.QueueUpload(local, "/etc", true, ExistingReplace)
				}
				result := resultWithin(t, worker, 10*time.Second)

				if kept := errors.Is(result.Err, errOwnerUnpreserved); kept != test.kept || result.Err != nil && !kept {
					t.Errorf("transfer error = %v, want the second file to be kept = %v", result.Err, test.kept)
				}
				want := attrNode{0o644, test.original.uid, test.original.gid, "after"}
				if got := server.node("/etc/a"); got != want {
					t.Errorf("first file = %+v, want %+v", got, want)
				}
				if test.kept {
					want.data = "before"
				}
				if got := server.node("/etc/b"); got != want {
					t.Errorf("second file = %+v, want %+v", got, want)
				}
				if got := strings.Join(server.chowns, " "); got != test.changes {
					t.Errorf("owner changes = %q, want %q", got, test.changes)
				}
				if left := server.children("/etc"); len(left) != 2 {
					t.Errorf("a staged file was left behind: %v", left)
				}
			})
		}
	}
}

// A listing can be long. A server that tells whose a file is when it is asked about
// the path is not asked for any, and one that only tells there for no more than it
// takes to see each staged file, which is one for each that is ready on its own.
func TestOwnersTakeFewListings(t *testing.T) {
	const files = 40
	source := newAttrServer(1000, 1000)
	source.folder("/etc", 0o755)
	local := filepath.Join(t.TempDir(), "etc")
	if err := os.Mkdir(local, 0o755); err != nil {
		t.Fatal(err)
	}
	for index := range files {
		name := fmt.Sprintf("/file%d", index)
		source.file("/etc"+name, "after", 0o644, 1000, 1000)
		if err := os.WriteFile(local+name, []byte("after"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for told, want := range map[string]map[string]int{
		// An upload asks for one in any case, for the files that are there.
		"in every reply": {"upload": 1, "copy": 0},
		// A copy takes that one to know whose they are before it sends anything.
		"in listings": {"upload": 1 + files, "copy": 1 + files},
	} {
		server := newAttrServer(1000, 1000)
		server.ownerless = ownerReplies[told]
		server.folder("/etc", 0o755)
		for index := range files {
			server.file(fmt.Sprintf("/etc/file%d", index), "before", 0o644, 1000, 1000)
		}
		worker := server.worker(t)
		if told == "in listings" { // one file after the other, as a copy does anyway
			worker.latchSerial(worker.snapshot())
		}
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
				t.Fatalf("owner told %s: %s of %d files, %v", told, name, result.Files, result.Err)
			}
			server.mu.Lock()
			if server.listings != want[name] {
				t.Errorf("owner told %s: %s of %d files took %d listings of their folder, want %d", told, name, files, server.listings, want[name])
			}
			server.mu.Unlock()
		}
	}
}

// lateListing holds up its second listing, the first after an upload has its plan,
// until it was asked about each of so many staged files. Only one of them is there
// before that listing is on its way, so it is too old for all the others.
type lateListing struct {
	remote
	files            int
	opened, listings atomic.Int32
	begun, asked     chan struct{}
}

func (client *lateListing) OpenTransferFile(name string, flags int) (TransferFile, error) {
	if client.opened.Add(1) > 1 {
		<-client.begun
	}
	return client.remote.OpenTransferFile(name, flags)
}

func (client *lateListing) Lstat(name string) (os.FileInfo, error) {
	info, err := client.remote.Lstat(name)
	if strings.HasSuffix(name, ".part") {
		client.asked <- struct{}{}
	}
	return info, err
}

func (client *lateListing) ReadDir(name string) ([]os.FileInfo, error) {
	if client.listings.Add(1) == 2 {
		close(client.begun)
		for range client.files {
			<-client.asked
		}
	}
	return client.remote.ReadDir(name)
}

// Files that are ready while a listing is on its way all go by the next one. The
// last of them would otherwise have to wait for as many as there are files.
func TestFilesReadyTogetherShareAListing(t *testing.T) {
	const files = 20
	server := newAttrServer(1000, 1000)
	server.ownerless = ownerReplies["in listings"]
	server.folder("/etc", 0o755)
	local := t.TempDir()
	for index := range files {
		name := fmt.Sprintf("file%d", index)
		server.file("/etc/"+name, "before", 0o644, 1000, 1000)
		if err := os.WriteFile(filepath.Join(local, name), []byte("after"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	worker := workerOn(t, server, func(opened remote) Remote {
		return &lateListing{remote: opened, files: files, begun: make(chan struct{}), asked: make(chan struct{}, files)}
	})
	worker.QueueUpload(local, "/etc", true, ExistingReplace)
	if result := resultWithin(t, worker, 20*time.Second); result.Err != nil || result.Files != files {
		t.Fatalf("%d files, %v", result.Files, result.Err)
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	if server.listings != 3 { // to plan, the one that was held up, and the next
		t.Errorf("%d files took %d listings of their folder, want 3", files, server.listings)
	}
}

// unlistable is a connection on which no folder may be listed.
type unlistable struct{ remote }

func (unlistable) ReadDir(string) ([]os.FileInfo, error) { return nil, os.ErrPermission }

// Where a folder may not be listed, nothing tells whose the staged file is. It is
// taken away again, as the user could not even see that it was left there.
func TestUploadLeavesNothingInAFolderItMayNotList(t *testing.T) {
	server := newAttrServer(1000, 1000)
	server.folder("/etc", 0o755)
	server.file("/etc/app.conf", "before", 0o640, 1000, 1000)
	server.ownerless = ownerReplies["of the original"]
	worker := workerOn(t, server, func(opened remote) Remote { return unlistable{opened} })
	local := filepath.Join(t.TempDir(), "app.conf")
	if err := os.WriteFile(local, []byte("after"), 0o600); err != nil {
		t.Fatal(err)
	}
	worker.QueueUpload(local, "/etc/app.conf", false, ExistingReplace)
	if result := resultWithin(t, worker, 10*time.Second); !errors.Is(result.Err, errOwnerUnpreserved) {
		t.Errorf("upload error = %v, want the owner to be unknown", result.Err)
	}
	if got, want := server.node("/etc/app.conf"), (attrNode{0o640, 1000, 1000, "before"}); got != want {
		t.Errorf("file = %+v, want %+v", got, want)
	}
	if left := server.children("/etc"); len(left) != 1 {
		t.Errorf("a staged file was left behind: %v", left)
	}
}

// A server can refuse, fail or go away before a listing is complete. What it had sent
// by then is no answer, even with the staged file in it.
func TestUploadDoesNotGoByPartOfAListing(t *testing.T) {
	for end, answer := range map[string]error{
		"refused": sftp.ErrSSHFxPermissionDenied, "failed": sftp.ErrSSHFxFailure, "lost": sftp.ErrSSHFxConnectionLost,
	} {
		for _, known := range []bool{true, false} { // whose the original is, without a listing
			t.Run(fmt.Sprintf("%s/original known=%v", end, known), func(t *testing.T) {
				server := newAttrServer(1000, 1000)
				server.folder("/etc", 0o755)
				server.file("/etc/app.conf", "before", 0o640, 1000, 1000)
				server.ownerless = func(name string, listing bool) bool {
					return !listing && !(known && name == "/etc/app.conf")
				}
				server.cut = func() error {
					if end == "lost" {
						server.disconnect()
					}
					return answer
				}
				local := filepath.Join(t.TempDir(), "app.conf")
				if err := os.WriteFile(local, []byte("after"), 0o600); err != nil {
					t.Fatal(err)
				}
				worker := server.worker(t)
				worker.QueueUpload(local, "/etc/app.conf", false, ExistingReplace)
				result := resultWithin(t, worker, 10*time.Second)

				// Nothing is sent when the original's owner is not known. A staged file
				// that could not be looked at for another reason waits for the next try.
				unknown, left := !known || end == "refused", 2
				if unknown {
					left = 1
				}
				if result.Err == nil || errors.Is(result.Err, errOwnerUnpreserved) != unknown {
					t.Errorf("upload error = %v, want the owner to be unknown = %v", result.Err, unknown)
				}
				if got, want := server.node("/etc/app.conf"), (attrNode{0o640, 1000, 1000, "before"}); got != want {
					t.Errorf("file = %+v, want %+v", got, want)
				}
				if got := server.children("/etc"); len(got) != left {
					t.Errorf("the folder has %d files, want %d: %v", len(got), left, got)
				}
			})
		}
	}
}

// workerOn is server.worker for a connection that wrap changes.
func workerOn(t *testing.T, server *attrServer, wrap func(remote) Remote) *Worker {
	t.Helper()
	worker := NewWorker(func() (Remote, error) {
		opened, err := server.open()
		if err != nil {
			return nil, err
		}
		return wrap(opened.(remote)), nil
	}, nil)
	t.Cleanup(func() {
		worker.Close()
		server.disconnect()
		waitSignal(t, "the worker to close", worker.Done())
	})
	return worker
}

// An editor can write into the file itself, which keeps its owner whoever that
// is, so a save goes through where an upload has to stop.
func TestEditorSaveKeepsTheOwner(t *testing.T) {
	for told, ownerless := range ownerReplies {
		for change, answer := range map[string]error{"made": nil, "ignored": errIgnored} {
			server := newAttrServer(1000, 1000)
			server.folder("/etc", 0o755)
			server.file("/etc/app.conf", "before", 0o664, 4242, 4343)
			server.ownerless = ownerless
			server.before = func(method, _ string) error {
				if method == "Chown" {
					return answer
				}
				return nil
			}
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
				t.Errorf("owner told %s, change %s: file = %+v, want %+v", told, change, got, want)
			}
			if left := server.children("/etc"); len(left) != 1 {
				t.Errorf("owner told %s, change %s: a staged file was left behind: %v", told, change, left)
			}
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
