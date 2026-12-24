package sftpclient

import (
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pkg/sftp"
)

// folderModes are the folders of a transfer into /dst/tree, each holding a file.
// Those with a mode of their own were there before, most of them closed to
// writing and the root even to entering, so that putting a parent back too early
// shuts out the folders below it. The others are made by the transfer, and the
// server gives them 0755.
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

func writesForeignFile(method, name string) bool {
	return method == "Write" && path.Dir(name) == path.Dir(foreignFile)
}

type folderTransfer struct {
	server *attrServer
	worker *Worker
	start  func() (uint64, bool)
	// synthetic says the modes of the source mean nothing, as on Windows.
	synthetic bool
}

// eachFolderTransfer runs test on a copy between servers and on an upload.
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
	t.Run("copy", func(t *testing.T) {
		source := newAttrServer(1000, 1000)
		for name, mode := range folderModes {
			folder := path.Join("/tree", name)
			source.folder(folder, mode.source)
			source.file(folder+"/file", "new", 0o600, 1000, 1000)
		}
		transfer := prepare(t)
		transfer.start = func() (uint64, bool) {
			return transfer.worker.QueueRemoteCopy(RemoteCopyRequest{
				Source: source.open, SourceRoot: "/", Sources: []string{"/tree"},
				Destination: "/dst", Recursive: true, Policy: ExistingReplace,
			})
		}
		test(t, transfer)
	})
	t.Run("upload", func(t *testing.T) {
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
		transfer.synthetic = !localPermissionBits()
		transfer.start = func() (uint64, bool) {
			return transfer.worker.QueueUpload(source, "/dst/tree", true, ExistingReplace)
		}
		test(t, transfer)
	})
}

func (transfer *folderTransfer) run(t *testing.T) error {
	t.Helper()
	if _, queued := transfer.start(); !queued {
		t.Fatal("the transfer was not queued")
	}
	return resultWithin(t, transfer.worker, 10*time.Second).Err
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
		if finished {
			want = mode.finished
		}
		if transfer.synthetic && mode.existing == 0 {
			want = 0o755
		}
		if got := transfer.server.node(path.Join("/dst/tree", name)).mode; got != os.ModeDir|want {
			t.Errorf("folder %q is left with %v, want %v", name, got, os.ModeDir|want)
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
	for stage, at := range map[string]func(method, name string) bool{
		"writing":        writesForeignFile,
		"making folders": func(method, name string) bool { return method == "Mkdir" && name == "/dst/tree/private/in" },
	} {
		t.Run(stage, func(t *testing.T) {
			eachFolderTransfer(t, func(t *testing.T, transfer *folderTransfer) {
				generation := transfer.worker.snapshot()
				transfer.cancel(t, at, func(string, string) {})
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
					// A copy whose source never opens is active without a request of
					// its own that the silence could hold up.
					transfer.worker.QueueRemoteCopy(RemoteCopyRequest{
						Source: func() (Remote, error) { <-silence; return nil, os.ErrClosed }, SourceRoot: "/",
						Sources: []string{"/other"}, Destination: "/dst",
					})
				}
				// Only requests for folders go unanswered. The steps that finish a
				// file have a longer deadline, and one that the cancel happens to
				// catch would hide how long the folders take.
				transfer.cancel(t, writesForeignFile, func(method, name string) {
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
			if writesForeignFile(method, name) {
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
		remote := OpenFTP(func() (FTPAccount, error) { return server, nil })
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
