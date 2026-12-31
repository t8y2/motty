package sftpclient

import (
	"errors"
	"maps"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/sftp"
)

// folderModes are the folders of a transfer into /dst/tree, each holding a file.
// Those with a mode of their own were there before, most of them closed to
// writing and the root even to entering, so that putting a parent back too early
// shuts out the folders below it. The others are made by the transfer, and the
// server gives them 0755 where a test does not choose something else.
var folderModes = map[string]struct{ source, existing, unfinished, finished os.FileMode }{
	"":           {source: 0o755, existing: 0o444, unfinished: 0o444, finished: 0o444},
	"shared":     {source: 0o755, existing: os.ModeSetgid | 0o555, unfinished: os.ModeSetgid | 0o555, finished: os.ModeSetgid | 0o555},
	"z":          {source: 0o700, existing: os.ModeSticky | 0o777, unfinished: os.ModeSticky | 0o777, finished: os.ModeSticky | 0o777},
	"z/in":       {source: 0o700, existing: 0o755, unfinished: 0o755, finished: 0o755},
	"private":    {source: 0o700, unfinished: 0o700, finished: 0o700},
	"private/in": {source: 0o500, unfinished: 0o500, finished: 0o500},
	"open":       {source: 0o777, unfinished: 0o755, finished: 0o777},
}

// foreignFile is there before the transfer and belongs to another account. It is
// the last file a copy reaches.
const foreignFile = "/dst/tree/z/in/file"

type folderTransfer struct {
	server *attrServer
	worker *Worker
	start  func() (uint64, bool)
	id     uint64 // of the last one started
	// synthetic says the modes of the source mean nothing, as on Windows.
	synthetic bool
	// archive says the files are unpacked beside the folders and moved into them.
	archive bool
}

// late picks a request of a transfer that has made all its folders and is not done yet.
func (transfer *folderTransfer) late(method, name string) bool {
	if transfer.archive {
		return method == "Rename" && name == "/dst/tree/z/file"
	}
	return method == "Write" && path.Dir(name) == path.Dir(foreignFile)
}

// eachFolderTransfer runs test on a copy between servers and on an upload, plain and
// as an archive of the folder alone and of it and a file. It runs once more on a copy
// to a server whose own account can fill a new folder but not read it.
func eachFolderTransfer(t *testing.T, test func(*testing.T, *folderTransfer)) {
	prepare := func(t *testing.T) *folderTransfer {
		server := newAttrServer(1000, 1000)
		server.folder("/dst", 0o755)
		for name, mode := range folderModes {
			if mode.existing != 0 {
				server.folder(path.Join("/dst/tree", name), mode.existing)
			}
		}
		server.file(foreignFile, "old", 0o600, 4242, 4343)
		return &folderTransfer{server: server, worker: server.worker(t)}
	}
	for name, made := range map[string]os.FileMode{"copy": 0o755, "copy into 0355": 0o355} {
		t.Run(name, func(t *testing.T) {
			source := newAttrServer(1000, 1000)
			for name, mode := range folderModes {
				folder := path.Join("/tree", name)
				source.folder(folder, mode.source)
				source.file(folder+"/file", "new", 0o600, 1000, 1000)
			}
			transfer := prepare(t)
			transfer.server.made = made
			transfer.start = func() (uint64, bool) {
				return transfer.worker.QueueRemoteCopy(RemoteCopyRequest{
					Source: source.open, SourceRoot: "/", Sources: []string{"/tree"},
					Destination: "/dst", Recursive: true, Policy: ExistingReplace,
				})
			}
			test(t, transfer)
		})
	}
	for way, start := range map[string]func(transfer *folderTransfer, source string) (uint64, bool){
		"upload": func(transfer *folderTransfer, source string) (uint64, bool) {
			return transfer.worker.QueueUpload(source, "/dst/tree", true, ExistingReplace)
		},
		"archive": func(transfer *folderTransfer, source string) (uint64, bool) {
			return transfer.worker.queueCompressedUpload(source, "/dst/tree", true, ExistingReplace, false, transfer.server.shell)
		},
		"archive of several": func(transfer *folderTransfer, source string) (uint64, bool) {
			sources := []string{source, filepath.Join(source, "file")}
			return transfer.worker.queueCompressedUploads(sources, "/dst", true, ExistingReplace, transfer.server.shell)
		},
	} {
		t.Run(way, func(t *testing.T) {
			source := filepath.Join(t.TempDir(), "tree")
			for name := range folderModes {
				folder := filepath.Join(source, name)
				if err := errors.Join(os.MkdirAll(folder, 0o700), os.WriteFile(filepath.Join(folder, "file"), []byte("new"), 0o600)); err != nil {
					t.Fatal(err)
				}
			}
			for name, mode := range folderModes {
				folder := filepath.Join(source, name)
				if err := os.Chmod(folder, mode.source); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(folder, 0o700) })
			}
			transfer := prepare(t)
			transfer.synthetic, transfer.archive = !localPermissionBits(), way != "upload"
			transfer.start = func() (uint64, bool) { return start(transfer, source) }
			test(t, transfer)
		})
	}
}

func (transfer *folderTransfer) run(t *testing.T) error {
	t.Helper()
	id, queued := transfer.start()
	if !queued {
		t.Fatal("the transfer was not queued")
	}
	transfer.id = id
	return transfer.wait(t)
}

// again is Retry on the last one started.
func (transfer *folderTransfer) again(t *testing.T) error {
	t.Helper()
	if !transfer.worker.Retry(transfer.id, ExistingReplace) {
		t.Fatal("the transfer was not queued again")
	}
	return transfer.wait(t)
}

func (transfer *folderTransfer) wait(t *testing.T) error {
	t.Helper()
	for {
		if result := resultWithin(t, transfer.worker, 10*time.Second); result.TransferID == transfer.id {
			return result.Err
		}
	}
}

// beside starts another transfer on the same connection, which is active until over is
// closed. It is a copy whose source does not open, so it has no request of its own.
func (transfer *folderTransfer) beside(t *testing.T, over <-chan struct{}) {
	t.Helper()
	active := make(chan struct{})
	start := sync.OnceFunc(func() { close(active) })
	transfer.worker.QueueRemoteCopy(RemoteCopyRequest{
		Source: func() (Remote, error) { start(); <-over; return nil, os.ErrClosed }, SourceRoot: "/",
		Sources: []string{"/other"}, Destination: "/dst",
	})
	waitSignal(t, "the other transfer to start", active)
}

// cancel gives the transfer up while the server is busy with the request that at
// picks. The server calls after for each request it gets from then on.
func (transfer *folderTransfer) cancel(t *testing.T, at func(method, name string) bool, after func(method, name string)) {
	t.Helper()
	reached, canceled := make(chan struct{}), make(chan struct{})
	transfer.server.before = func(method, name string) error {
		select {
		case <-canceled:
			after(method, name)
		default:
			if at(method, name) {
				close(reached)
				<-canceled
			}
		}
		return nil
	}
	id, _ := transfer.start()
	transfer.id = id
	waitSignal(t, "the transfer to get going", reached)
	transfer.worker.CancelTransfer(id)
	close(canceled)
	if result := resultWithin(t, transfer.worker, 5*time.Second); result.TransferID != id || !errors.Is(result.Err, ErrCanceled) {
		t.Fatalf("transfer %d ended with %v, want %d canceled", result.TransferID, result.Err, id)
	}
}

func (transfer *folderTransfer) check(t *testing.T, finished bool) {
	t.Helper()
	for name, mode := range folderModes {
		want := mode.unfinished
		if finished || transfer.archive {
			// An archive gives its folders their final mode even when it stops short.
			want = mode.finished
		}
		if transfer.synthetic && mode.existing == 0 {
			want = 0o755
		}
		if got := transfer.server.node(path.Join("/dst/tree", name)).mode; got != os.ModeDir|want {
			t.Errorf("folder %q is left with %v, want %v", name, got, os.ModeDir|want)
		}
	}
	transfer.checkStaged(t)
}

// checkStaged wants nothing left that the transfer had not put in place yet.
func (transfer *folderTransfer) checkStaged(t *testing.T) {
	t.Helper()
	transfer.server.mu.Lock()
	defer transfer.server.mu.Unlock()
	for name := range transfer.server.nodes {
		if strings.Contains(name, "/.motty") {
			t.Errorf("%s was left behind", name)
		}
	}
}

func TestFinishedTransferSetsFolderModes(t *testing.T) {
	eachFolderTransfer(t, func(t *testing.T, transfer *folderTransfer) {
		if err := transfer.run(t); err != nil {
			t.Fatal(err)
		}
		transfer.check(t, true)
	})
}

// A refused owner fails one file of the batch, after folders were opened and
// made. None of them may stay wider than it should be, not even once a second
// try takes the folders the first one made for ones that were always there.
func TestFailedTransferLeavesNoFolderOpen(t *testing.T) {
	eachFolderTransfer(t, func(t *testing.T, transfer *folderTransfer) {
		refused := false
		transfer.server.before = func(method, _ string) error {
			if method == "Chown" && !refused {
				refused = true
				return sftp.ErrSSHFxPermissionDenied
			}
			return nil
		}
		if err := transfer.run(t); !errors.Is(err, errOwnerUnpreserved) {
			t.Fatalf("transfer error = %v, want the refused owner", err)
		}
		transfer.check(t, false)
		if got, want := transfer.server.node(foreignFile), (attrNode{0o600, 4242, 4343, "old"}); got != want {
			t.Errorf("the file that was there is now %+v, want %+v", got, want)
		}
		if err := transfer.run(t); err != nil {
			t.Fatal(err)
		}
		transfer.check(t, false)
	})
}

// Giving up a transfer does not end the connection, so the folders are put back
// over it, whether the transfer was filling them or still making them.
func TestCanceledTransferLeavesNoFolderOpen(t *testing.T) {
	for stage, at := range map[string]func(transfer *folderTransfer, method, name string) bool{
		"writing": (*folderTransfer).late,
		"making folders": func(_ *folderTransfer, method, name string) bool {
			return method == "Mkdir" && name == "/dst/tree/private/in"
		},
	} {
		t.Run(stage, func(t *testing.T) {
			eachFolderTransfer(t, func(t *testing.T, transfer *folderTransfer) {
				generation := transfer.worker.snapshot()
				transfer.cancel(t, func(method, name string) bool { return at(transfer, method, name) }, func(string, string) {})
				if transfer.worker.canceled(generation) {
					t.Error("the connection was dropped although it answered")
				}
				transfer.check(t, false)
			})
		})
	}
}

// Putting the folders back must not hold a canceled transfer when the server stops
// answering, whether its connection can be dropped or another transfer needs it.
func TestCanceledTransferGivesUpOnASilentServer(t *testing.T) {
	for _, shared := range []bool{false, true} {
		name := map[bool]string{false: "alone", true: "shared connection"}[shared]
		t.Run(name, func(t *testing.T) {
			eachFolderTransfer(t, func(t *testing.T, transfer *folderTransfer) {
				transfer.worker.cancelGrace = 50 * time.Millisecond
				generation := transfer.worker.snapshot()
				silence := make(chan struct{})
				defer close(silence)
				if shared {
					transfer.beside(t, silence)
				}
				// Only requests for folders go unanswered. The steps that finish a
				// file have a longer deadline, and one that the cancel happens to
				// catch would hide how long the folders take.
				transfer.cancel(t, transfer.late, func(method, name string) {
					if method == "Chmod" && !strings.HasSuffix(name, ".part") {
						<-silence
					}
				})
				if dropped := transfer.worker.canceled(generation); dropped == shared {
					t.Errorf("connection dropped = %v, shared = %v", dropped, shared)
				}
			})
		})
	}
}

// Nothing can be put back over a connection that is gone, so a folder made from
// a private one has to be private before anything is in it.
func TestLostConnectionLeavesNewFoldersPrivate(t *testing.T) {
	eachFolderTransfer(t, func(t *testing.T, transfer *folderTransfer) {
		if transfer.synthetic {
			t.Skip("the source's modes mean nothing here")
		}
		transfer.server.before = func(method, name string) error {
			if transfer.late(method, name) {
				transfer.server.disconnect()
			}
			return nil
		}
		if err := transfer.run(t); err == nil {
			t.Fatal("the transfer survived its connection")
		}
		for name, mode := range folderModes {
			if got := transfer.server.node(path.Join("/dst/tree", name)).mode.Perm(); mode.existing == 0 && got&^(mode.source|0o700) != 0 {
				t.Errorf("folder %q is left with %v, wider than %v", name, got, mode.source)
			}
		}
	})
}

// A transfer can stop before it knows that a new folder is closed to the accounts its
// source shuts out. The folder is there when the transfer runs again, with Retry or by
// itself after a failure beside another one, and has to be closed before anything goes
// in.
func TestTransferThatRunsAgainClosesItsFoldersFirst(t *testing.T) {
	const folder = "/dst/tree/private"
	for _, reason := range []string{"lost connection", "silent server", "busy server"} {
		t.Run(reason, func(t *testing.T) {
			eachFolderTransfer(t, func(t *testing.T, transfer *folderTransfer) {
				if transfer.synthetic {
					t.Skip("the source's modes mean nothing here")
				}
				server, over := transfer.server, make(chan struct{})
				end := sync.OnceFunc(func() { close(over) })
				defer end()
				var last atomic.Value // request for the folder itself, once it is made
				last.Store("")
				request := func(method, name string) error {
					if got := server.node(folder).mode; strings.HasPrefix(name, folder+"/") && got != os.ModeDir|0o700 {
						t.Errorf("%s reached %s while its folder had %v", method, name, got)
					}
					if name != folder || method == "Mkdir" {
						return nil
					}
					switch before := last.Swap(method); {
					case reason == "busy server" && (method == "Rmdir" || before != "Chmod"):
						// It is too busy to close the folder, and to clean up after that.
						end()
						return sftp.ErrSSHFxFailure
					case reason != "busy server" && before == "":
						if reason == "silent server" {
							<-over
						}
						server.disconnect()
						return os.ErrClosed
					}
					return nil
				}
				server.before = request
				var err error
				switch reason {
				case "busy server":
					transfer.beside(t, over)
					err = transfer.run(t)
				case "silent server":
					transfer.worker.cancelGrace = 50 * time.Millisecond
					transfer.cancel(t, func(method, name string) bool {
						return method == "Mkdir" && name == folder
					}, func(method, name string) { _ = request(method, name) })
				case "lost connection":
					if transfer.run(t) == nil {
						t.Fatal("the transfer survived its connection")
					}
				}
				if reason != "busy server" {
					if got := server.node(folder).mode; got != os.ModeDir|server.made {
						t.Fatalf("the folder has %v before the transfer is tried again", got)
					}
					err = transfer.again(t)
				}
				if err != nil {
					t.Fatal(err)
				}
				if got, file := server.node(folder).mode, server.node(folder+"/file").data; got != os.ModeDir|0o700 || file != "new" {
					t.Errorf("the folder is left with %v, and its file holds %q", got, file)
				}
				transfer.checkStaged(t)
			})
		})
	}
}

// A server can make a new folder open to more accounts than its source, and refuse
// to close it to them. Nothing that belongs in the folder may reach it then. The
// folder is taken away again, as the next transfer would take it for one that was
// always there, and what has its name after that is left alone. Where the server keeps
// it, the same transfer must not take it for one either, when it runs again with Retry
// or by itself: a plain failure can mean too many requests at a time, so the folders
// are gone through once more after it, and beside another transfer all of it is. Once
// the server lets the folder be closed, Retry gets the transfer done.
func TestTransferStaysOutOfAFolderItCannotClose(t *testing.T) {
	for name, test := range map[string]struct {
		refusal      error
		kept, beside bool
	}{
		"denied":                         {refusal: sftp.ErrSSHFxPermissionDenied},
		"denied and kept":                {refusal: sftp.ErrSSHFxPermissionDenied, kept: true},
		"failed":                         {refusal: sftp.ErrSSHFxFailure},
		"failed and kept":                {refusal: sftp.ErrSSHFxFailure, kept: true},
		"failed and kept beside another": {refusal: sftp.ErrSSHFxFailure, kept: true, beside: true},
	} {
		for _, inside := range []string{"", "private"} {
			folder := path.Join("/dst/tree", inside)
			t.Run(path.Base(folder)+" "+name, func(t *testing.T) {
				eachFolderTransfer(t, func(t *testing.T, transfer *folderTransfer) {
					if transfer.synthetic {
						t.Skip("the source's modes mean nothing here")
					}
					server := transfer.server
					if folder == "/dst/tree" {
						server.made = 0o777
						maps.DeleteFunc(server.nodes, func(name string, _ *attrNode) bool { return strings.HasPrefix(name, folder) })
					}
					foreign := server.node(foreignFile)
					refused := make(chan struct{})
					refuse := sync.OnceFunc(func() { close(refused) })
					defer refuse()
					var last atomic.Value // request for the folder itself
					var allowed atomic.Bool
					server.before = func(method, name string) error {
						if allowed.Load() {
							return nil
						}
						if strings.HasPrefix(name, folder+"/") {
							t.Errorf("%s reached %s", method, name)
						}
						if name == folder {
							last.Store(method)
						}
						if name == folder && (method == "Chmod" || method == "Rmdir" && test.kept) {
							refuse()
							return test.refusal
						}
						return nil
					}
					if test.beside {
						transfer.beside(t, refused)
					}
					if transfer.archive && folder == "/dst/tree" {
						// It is unpacked with its mode and moved there as a whole.
						err := transfer.run(t)
						if got := server.node(folder).mode; err != nil || got != os.ModeDir|folderModes[""].source {
							t.Errorf("the folder has %v, %v", got, err)
						}
						return
					}
					tries := []func(*testing.T) error{transfer.run, transfer.again}
					if !test.kept {
						tries = append(tries, transfer.run)
					}
					for _, try := range tries {
						if err := try(t); err == nil || !strings.Contains(err.Error(), folder) {
							t.Errorf("transfer error = %v, want one about %s", err, folder)
						}
						if left := server.node(folder); (left != attrNode{}) != test.kept {
							t.Errorf("the folder is left as %+v, kept = %v", left, test.kept)
						}
						if method := last.Load(); !test.kept && method != "Rmdir" {
							t.Errorf("%v reached the path of the folder after it was taken away", method)
						}
					}
					if got := server.node(foreignFile); got != foreign {
						t.Errorf("the file that was there is now %+v, want %+v", got, foreign)
					}
					allowed.Store(true)
					if err := transfer.again(t); err != nil {
						t.Fatal(err)
					}
					want := os.ModeDir | folderModes[inside].source
					if got, file := server.node(folder).mode, server.node(folder+"/file").data; got != want || file != "new" {
						t.Errorf("the folder is left with %v, want %v, and its file holds %q", got, want, file)
					}
					for name, mode := range folderModes {
						if got := server.node(path.Join("/dst/tree", name)).mode; folder != "/dst/tree" && mode.existing != 0 && got != os.ModeDir|mode.existing {
							t.Errorf("folder %q was there and has %v now, want %v", name, got, os.ModeDir|mode.existing)
						}
					}
					transfer.checkStaged(t)
				})
			})
		}
	}
}

// A folder that stays less open than its source is no reason to stop. An archive
// reports it once everything is in place.
func TestTransferGoesOnWithAFolderItCannotOpen(t *testing.T) {
	eachFolderTransfer(t, func(t *testing.T, transfer *folderTransfer) {
		transfer.server.before = func(method, name string) error {
			if method == "Chmod" && name == "/dst/tree/open" {
				return sftp.ErrSSHFxPermissionDenied
			}
			return nil
		}
		reported := transfer.archive && !transfer.synthetic
		if err := transfer.run(t); errors.Is(err, os.ErrPermission) != reported || err != nil && !reported {
			t.Fatalf("transfer error = %v, want the refusal = %v", err, reported)
		}
		if got := transfer.server.node("/dst/tree/open").mode; got != os.ModeDir|transfer.server.made {
			t.Errorf("the folder is left with %v", got)
		}
		for _, name := range []string{"/dst/tree/open/file", foreignFile} {
			if got := transfer.server.node(name).data; got != "new" {
				t.Errorf("%s holds %q", name, got)
			}
		}
	})
}

// modeFTP is an FTP server that sets the modes of folders too.
type modeFTP struct {
	*fakeFTP
	refuse bool // refuses to publish a file
}

func (server modeFTP) Chmod(name string, mode uint32) error {
	server.modes[name] = mode
	return nil
}

func (server modeFTP) Rename(from, to string) error {
	if server.refuse {
		return errors.New("ftp: 553 Could not rename")
	}
	return server.fakeFTP.Rename(from, to)
}

// FTP does not say what mode a new folder got, so that is set once, at the end.
func TestCopyToFTPSetsFolderModes(t *testing.T) {
	for _, refuse := range []bool{false, true} {
		source := newAttrServer(1000, 1000)
		source.folder("/tree", 0o770)
		source.folder("/tree/closed", 0)
		source.file("/tree/file", "new", 0o600, 1000, 1000)
		server := modeFTP{newFakeFTP(), refuse}
		remote := OpenFTP(func() (FTPAccount, error) { return server, nil }, "")
		worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
		defer worker.Close()
		worker.QueueRemoteCopy(RemoteCopyRequest{
			Source: source.open, SourceRoot: "/", Sources: []string{"/tree"}, Destination: "/in", Recursive: true,
		})
		if result := resultWithin(t, worker, 10*time.Second); (result.Err != nil) != refuse {
			t.Fatalf("copy error = %v, refused = %v", result.Err, refuse)
		}
		want := map[string]uint32{"/in/tree": 0o770, "/in/tree/closed": 0}
		if refuse {
			want["/in/tree"] = 0o750
		}
		for name, mode := range want {
			if got, set := server.modes[name]; !set || got != mode {
				t.Errorf("refused = %v: %s is left with %o, set = %v, want %o", refuse, name, got, set, mode)
			}
		}
	}
}
