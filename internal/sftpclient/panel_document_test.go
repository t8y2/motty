package sftpclient

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/crypto/ssh"
)

func readGuide(t *testing.T, doc *Worker) Result {
	t.Helper()
	result := requireQueuedResult(t, doc.OpenDocument("docs/guide.txt", MaxEditFileBytes), doc, OperationOpenDocument)
	if result.Err != nil || string(result.Data) != "guide" {
		t.Fatalf("read guide = %q, %v", result.Data, result.Err)
	}
	return result
}

// A server with room only for the listing channel must still be able to
// open files. Closing the last document leaves the panel ready for the next.
func TestDocumentsReuseListingChannel(t *testing.T) {
	root, _ := fileTree(t)
	synctest.Test(t, func(t *testing.T) {
		peer, client := newScriptedPeer(t, root, func(p *scriptedPeer) { p.maxChannels = 1 })
		panel := openFilePanel(t, client, OpenWithin)
		panel.refresh(1)
		pool := NewShared(panel.Worker, func() (Remote, error) { return Open(client) })
		for i := range 2 {
			doc := NewWorker(pool.Acquire, nil)
			readGuide(t, doc)
			panel.refresh(uint64(i + 2))
			doc.Close()
			synctest.Wait()
		}
		panel.Close()
		peer.requireCounts(t, 1, 1)
	})
}

// A panel operation whose cancellation must close its channel cannot
// interrupt a document, even when the document opened first.
func TestDocumentSurvivesCanceledPanelTransfer(t *testing.T) {
	root, _ := fileTree(t)
	saved := filepath.Join(t.TempDir(), "copy")
	synctest.Test(t, func(t *testing.T) {
		var read *heldRequest
		peer, client := newScriptedPeer(t, root, func(p *scriptedPeer) { read = p.holdFirst("read 131072") })
		panel := openFilePanel(t, client, OpenWithin)
		panel.refresh(1)
		pool := NewShared(panel.Worker, func() (Remote, error) { return Open(client) })
		doc := NewWorker(pool.Acquire, nil)
		first := readGuide(t, doc)
		id, ok := panel.QueueDownload("big.bin", saved, false, ExistingFail)
		if !ok {
			t.Fatal("download not queued")
		}
		waitSignal(t, "download", read.reached)
		panel.CancelTransfer(id)
		if result := panel.next("download", panel.changes); !errors.Is(result.Err, ErrCanceled) {
			t.Fatal(result.Err)
		}
		if readGuide(t, doc).ClientEpoch != first.ClientEpoch {
			t.Fatal("document lost its original channel")
		}
		doc.Close()
		panel.Close()
		peer.requireCounts(t, 2, 2)
	})
}

// Giving up the only document waiting on a silent channel ends the read.
// A later listing must not queue behind it.
func TestCancelStalledDocumentReleasesPanelChannel(t *testing.T) {
	root, _ := fileTree(t)
	synctest.Test(t, func(t *testing.T) {
		var read *heldRequest
		peer, client := newScriptedPeer(t, root, func(p *scriptedPeer) { read = p.holdFirst("read 0") })
		panel := openFilePanel(t, client, OpenWithin)
		panel.refresh(1)
		pool := NewShared(panel.Worker, func() (Remote, error) { return Open(client) })
		doc := NewWorker(pool.Acquire, nil)
		doc.OpenDocument("docs/guide.txt", MaxEditFileBytes)
		waitSignal(t, "document", read.reached)
		doc.Close()
		waitSignal(t, "canceled document", doc.Done())
		panel.refresh(2)
		panel.Close()
		peer.requireCounts(t, 2, 2)
	})
}

type changedFileEndpoint struct{ endpointVerifierStub }

func (changedFileEndpoint) NeedsReverify(bool) bool { return true }

// A bastion may have switched hosts since the listing. Use the ordinary
// verified opener so neither the read nor the revision uses the old endpoint.
func TestDocumentReopensUnverifiedPanelEndpoint(t *testing.T) {
	root, _ := fileTree(t)
	_, client := newScriptedPeer(t, root, func(*scriptedPeer) {})
	panel := openFilePanel(t, client, func(ctx context.Context, c *ssh.Client) (Remote, error) {
		r, err := OpenWithin(ctx, c)
		return WithEndpoint(r, changedFileEndpoint{endpointVerifierStub{"old"}}), err
	})
	panel.refresh(1)
	pool := NewShared(panel.Worker, func() (Remote, error) {
		r, err := Open(client)
		return WithEndpoint(r, endpointVerifierStub{"current"}), err
	})
	doc := NewWorker(pool.Acquire, nil)
	defer doc.Close()
	if got := readGuide(t, doc).EndpointIdentity; got != "current" {
		t.Fatalf("document bound to %q", got)
	}
}

// A stalled listing must not block a new editor behind it on a server that
// processes one request at a time.
func TestDocumentBypassesStalledPanel(t *testing.T) {
	root, _ := fileTree(t)
	synctest.Test(t, func(t *testing.T) {
		var listing *heldRequest
		peer, client := newScriptedPeer(t, root, func(p *scriptedPeer) { listing = p.holdFirst("opendir docs") })
		panel := openFilePanel(t, client, OpenWithin)
		panel.ListWithID("docs", 1)
		waitSignal(t, "listing", listing.reached)
		pool := NewShared(panel.Worker, func() (Remote, error) { return Open(client) })
		doc := NewWorker(pool.Acquire, nil)
		readGuide(t, doc)
		panel.CancelListing(1)
		panel.requireCanceled(1)
		doc.Close()
		panel.Close()
		peer.requireCounts(t, 2, 2)
	})
}

type growingDocumentRemote struct{ remote }

func (g growingDocumentRemote) Stat(name string) (os.FileInfo, error) {
	return memInfo{name: name, size: 1}, nil
}

// A size observed before Open is only a hint. A short read would give the
// editor an incomplete revision, and a growing file still has to fit the limit.
func TestOpenDocumentThatGrewSinceStat(t *testing.T) {
	worker, root := newProtocolWorkerOn(t, nil, func(r remote) Remote { return growingDocumentRemote{r} })
	if err := os.WriteFile(filepath.Join(root, "file"), []byte("new data"), 0600); err != nil {
		t.Fatal(err)
	}
	result := requireQueuedResult(t, worker.OpenDocument("file", 8), worker, OperationOpenDocument)
	if result.Err != nil || string(result.Data) != "new data" {
		t.Fatalf("open = %q, %v", result.Data, result.Err)
	}
	result = requireQueuedResult(t, worker.OpenDocument("file", 7), worker, OperationOpenDocument)
	if !errors.Is(result.Err, ErrPreviewFileTooLarge) {
		t.Fatalf("over-limit open = %v", result.Err)
	}
}

// Opening a copy streams far more than the 32 MiB an external edit allows:
// the copy is never sent back, so the bound only guards disk. A file the old
// limit refused opens at MaxOpenDocumentBytes, and one over that bound is
// refused with the copy's own error and leaves no temporary file behind.
func TestOpenDocumentLimitAllowsLargeFiles(t *testing.T) {
	largeRemote := &largeStatRemote{fakeRemote: fakeRemote{closed: make(chan struct{}), files: map[string][]byte{}}, infos: map[string]os.FileInfo{}}
	worker := NewWorker(func() (Remote, error) { return largeRemote, nil }, nil)
	defer worker.Close()

	content := bytes.Repeat([]byte("x"), 40<<20)
	largeRemote.files["big.csv"] = content
	largeRemote.infos["big.csv"] = fakeInfo{name: "big.csv", size: int64(len(content))}
	copyPath := filepath.Join(t.TempDir(), "big.csv")
	result := requireQueuedResult(t, worker.OpenCopy("big.csv", copyPath), worker, OperationOpenCopy)
	if result.Err != nil {
		t.Fatalf("40 MiB copy = %v, want a read past the 32 MiB external edit limit", result.Err)
	}
	if len(result.Data) != 0 {
		t.Fatalf("copy kept %d bytes in memory, want a streamed file", len(result.Data))
	}
	if result.LocalPath != copyPath || result.Bytes != int64(len(content)) {
		t.Fatalf("copy result = path %q, %d bytes; want %q, %d", result.LocalPath, result.Bytes, copyPath, len(content))
	}
	if copied, err := os.ReadFile(copyPath); err != nil || !bytes.Equal(copied, content) {
		t.Fatalf("streamed copy = %d bytes, %v; want %d equal bytes", len(copied), err, len(content))
	}

	largeRemote.infos["huge.csv"] = fakeInfo{name: "huge.csv", size: MaxOpenDocumentBytes + 1}
	overPath := filepath.Join(t.TempDir(), "huge.csv")
	result = requireQueuedResult(t, worker.OpenCopy("huge.csv", overPath), worker, OperationOpenCopy)
	if !errors.Is(result.Err, ErrOpenDocumentTooLarge) {
		t.Fatalf("over-limit copy = %v, want ErrOpenDocumentTooLarge", result.Err)
	}
	if _, err := os.Stat(overPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("over-limit copy left %s behind: %v", overPath, err)
	}
}

type writerToCopySource struct {
	content []byte
	wrote   bool
}

func (source *writerToCopySource) Read([]byte) (int, error) { return 0, io.EOF }
func (*writerToCopySource) Close() error                    { return nil }
func (source *writerToCopySource) WriteTo(destination io.Writer) (int64, error) {
	source.wrote = true
	var total int64
	for len(source.content) > 0 {
		chunk := source.content[:min(len(source.content), 64<<10)]
		n, err := destination.Write(chunk)
		total += int64(n)
		if err != nil {
			return total, err
		}
		if n != len(chunk) {
			return total, io.ErrShortWrite
		}
		source.content = source.content[n:]
	}
	return total, nil
}

type writerToCopyRemote struct {
	largeStatRemote
	source io.ReadCloser
}

func (remote *writerToCopyRemote) Open(string) (io.ReadCloser, error) { return remote.source, nil }

// A pipelined transfer source writes through WriterTo; the copy still lands
// on disk without filling Result.Data and reports the streamed byte count.
func TestOpenCopyStreamsWriterToToDisk(t *testing.T) {
	content := bytes.Repeat([]byte("streamed copy\n"), 40<<10)
	source := &writerToCopySource{content: content}
	remote := &writerToCopyRemote{
		largeStatRemote: largeStatRemote{
			fakeRemote: fakeRemote{closed: make(chan struct{})},
			infos:      map[string]os.FileInfo{"big.bin": fakeInfo{name: "big.bin", size: int64(len(content))}},
		},
		source: source,
	}
	worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
	defer worker.Close()
	copyPath := filepath.Join(t.TempDir(), "big.bin")
	result := requireQueuedResult(t, worker.OpenCopy("big.bin", copyPath), worker, OperationOpenCopy)
	if result.Err != nil || result.Bytes != int64(len(content)) || len(result.Data) != 0 {
		t.Fatalf("copy result = %d bytes, data %d, %v", result.Bytes, len(result.Data), result.Err)
	}
	if !source.wrote {
		t.Fatal("copy did not stream through WriterTo")
	}
	if copied, err := os.ReadFile(copyPath); err != nil || !bytes.Equal(copied, content) {
		t.Fatalf("streamed copy = %d bytes, %v; want %d equal bytes", len(copied), err, len(content))
	}
}

func TestBoundedFileRefusesPastLimit(t *testing.T) {
	file, err := os.CreateTemp(t.TempDir(), "bounded-*")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	sink := &boundedFile{worker: &Worker{}, limit: 5, tooLarge: ErrOpenDocumentTooLarge, file: file}
	if n, err := sink.Write([]byte("abc")); n != 3 || err != nil {
		t.Fatalf("first write = %d, %v", n, err)
	}
	if n, err := sink.Write([]byte("def")); n != 0 || !errors.Is(err, ErrOpenDocumentTooLarge) {
		t.Fatalf("over-limit write = %d, %v", n, err)
	}
	if sink.written != 3 {
		t.Fatalf("written = %d, want 3", sink.written)
	}
}

// Canceling a copy closes its temporary file and removes it.
func TestCancelOpenCopyRemovesTemporaryFile(t *testing.T) {
	remote := &fakeRemote{
		closed: make(chan struct{}), opened: make(chan struct{}), block: true,
		files: map[string][]byte{"blocked.bin": []byte("unused")},
	}
	worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
	defer worker.Close()
	copyPath := filepath.Join(t.TempDir(), "blocked.bin")
	if !worker.OpenCopy("blocked.bin", copyPath) {
		t.Fatal("copy was not queued")
	}
	select {
	case <-remote.opened:
	case <-time.After(time.Second):
		t.Fatal("copy did not open the remote file")
	}
	deadline := time.Now().Add(time.Second)
	for {
		if _, err := os.Stat(copyPath); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("copy did not create its temporary file")
		}
		time.Sleep(time.Millisecond)
	}
	worker.Cancel()
	result := waitResult(t, worker)
	if !errors.Is(result.Err, ErrCanceled) {
		t.Fatalf("canceled copy = %v, want ErrCanceled", result.Err)
	}
	if _, err := os.Stat(copyPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("canceled copy left %s behind: %v", copyPath, err)
	}
}

// A preview's limit is just a number the caller chose: matching another
// operation's bound (1 MiB, 32 MiB or 1 GiB) must not report that operation's
// error to the file window.
func TestOpenDocumentPreviewLimitErrorDoesNotDependOnItsValue(t *testing.T) {
	largeRemote := &largeStatRemote{
		fakeRemote: fakeRemote{closed: make(chan struct{}), files: map[string][]byte{}},
		infos: map[string]os.FileInfo{
			"huge.csv": fakeInfo{name: "huge.csv", size: MaxOpenDocumentBytes + 1},
		},
	}
	worker := NewWorker(func() (Remote, error) { return largeRemote, nil }, nil)
	defer worker.Close()

	for _, limit := range []int{10, MaxEditFileBytes, MaxExternalEditBytes, MaxOpenDocumentBytes} {
		result := requireQueuedResult(t, worker.OpenDocument("huge.csv", limit), worker, OperationOpenDocument)
		if !errors.Is(result.Err, ErrPreviewFileTooLarge) {
			t.Fatalf("preview limit %d = %v, want ErrPreviewFileTooLarge", limit, result.Err)
		}
	}
}

// largeStatRemote stats files itself but serves their bytes from memory, so a
// test can claim sizes no fixture should really allocate. The transfer stubs
// make it a transferRemote, which is what lets readFileBytes stat before open.
type largeStatRemote struct {
	fakeRemote
	infos map[string]os.FileInfo
}

func (remote *largeStatRemote) Stat(name string) (os.FileInfo, error) {
	if info, ok := remote.infos[name]; ok {
		return info, nil
	}
	return nil, os.ErrNotExist
}

func (remote *largeStatRemote) Lstat(name string) (os.FileInfo, error) { return remote.Stat(name) }
func (remote *largeStatRemote) OpenTransferFile(string, int) (TransferFile, error) {
	return nil, os.ErrInvalid
}
func (remote *largeStatRemote) Mkdir(string) error               { return os.ErrInvalid }
func (remote *largeStatRemote) Rename(string, string) error      { return os.ErrInvalid }
func (remote *largeStatRemote) PosixRename(string, string) error { return os.ErrInvalid }
func (remote *largeStatRemote) Remove(string) error              { return os.ErrInvalid }
func (remote *largeStatRemote) Chmod(string, os.FileMode) error  { return os.ErrInvalid }

type shellInputEndpoint struct {
	id       string
	inputGen uint64
	current  *atomic.Uint64
}

func (e shellInputEndpoint) NeedsReverify(atInitialHome bool) bool {
	return atInitialHome && e.inputGen != e.current.Load()
}

func (e shellInputEndpoint) EndpointIdentity() string { return e.id }

// After shell input marks the panel subsystem stale, the first document opens
// a freshly verified channel. Closing the last editor hands that channel back
// to the panel when the verified endpoint identity matches, so the next open
// reuses it instead of reopening and reprobing again.
func TestClosingDocumentAdoptsVerifiedPanelChannel(t *testing.T) {
	root, _ := fileTree(t)
	synctest.Test(t, func(t *testing.T) {
		var shellGen atomic.Uint64
		var poolOpens int
		peer, client := newScriptedPeer(t, root, func(*scriptedPeer) {})
		panel := openFilePanel(t, client, func(ctx context.Context, c *ssh.Client) (Remote, error) {
			r, err := OpenWithin(ctx, c)
			return WithEndpoint(r, shellInputEndpoint{
				id:       "host-a",
				inputGen: shellGen.Load(),
				current:  &shellGen,
			}), err
		})
		panel.refresh(1)

		// User submits a command in the shell.
		shellGen.Add(1)

		pool := NewShared(panel.Worker, func() (Remote, error) {
			poolOpens++
			r, err := Open(client)
			return WithEndpoint(r, shellInputEndpoint{
				id:       "host-a",
				inputGen: shellGen.Load(),
				current:  &shellGen,
			}), err
		})

		doc1 := NewWorker(pool.Acquire, nil)
		r1 := readGuide(t, doc1)
		doc2 := NewWorker(pool.Acquire, nil)
		r2 := readGuide(t, doc2)
		doc1.Close()
		doc2.Close()
		synctest.Wait()

		// Opening again after closing the editor borrows the adopted channel.
		doc3 := NewWorker(pool.Acquire, nil)
		r3 := readGuide(t, doc3)
		doc3.Close()
		synctest.Wait()
		panel.Close()

		if poolOpens != 1 {
			t.Fatalf("poolOpens = %d, want 1 (epochs %d, %d, %d)", poolOpens, r1.ClientEpoch, r2.ClientEpoch, r3.ClientEpoch)
		}
		peer.requireCounts(t, 2, 2)
	})
}

// A replacement subsystem that landed on a different or unverifiable endpoint,
// or went stale again before close, must not replace the panel channel.
func TestClosingDocumentDoesNotAdoptMismatchedOrStaleChannel(t *testing.T) {
	cases := []struct {
		name     string
		oldID    string
		newID    string
		bumpLate bool
	}{
		{name: "different identity", oldID: "host-a", newID: "host-b"},
		{name: "empty identity", oldID: "", newID: ""},
		{name: "stale again before close", oldID: "host-a", newID: "host-a", bumpLate: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root, _ := fileTree(t)
			synctest.Test(t, func(t *testing.T) {
				var shellGen atomic.Uint64
				var poolOpens int
				peer, client := newScriptedPeer(t, root, func(*scriptedPeer) {})
				panel := openFilePanel(t, client, func(ctx context.Context, c *ssh.Client) (Remote, error) {
					r, err := OpenWithin(ctx, c)
					return WithEndpoint(r, shellInputEndpoint{
						id:       tc.oldID,
						inputGen: shellGen.Load(),
						current:  &shellGen,
					}), err
				})
				panel.refresh(1)
				shellGen.Add(1)

				pool := NewShared(panel.Worker, func() (Remote, error) {
					poolOpens++
					r, err := Open(client)
					return WithEndpoint(r, shellInputEndpoint{
						id:       tc.newID,
						inputGen: shellGen.Load(),
						current:  &shellGen,
					}), err
				})

				doc1 := NewWorker(pool.Acquire, nil)
				readGuide(t, doc1)
				if tc.bumpLate {
					shellGen.Add(1)
				}
				doc1.Close()
				synctest.Wait()

				doc2 := NewWorker(pool.Acquire, nil)
				readGuide(t, doc2)
				doc2.Close()
				synctest.Wait()
				panel.Close()

				if poolOpens != 2 {
					t.Fatalf("poolOpens = %d, want 2", poolOpens)
				}
				peer.requireCounts(t, 3, 3)
			})
		})
	}
}

// Once Shared.Close revokes a pool, an in-flight adoption must not install the
// pool's channel into the panel worker.
func TestAdoptFromDocumentsSkipsClosedPool(t *testing.T) {
	root, _ := fileTree(t)
	synctest.Test(t, func(t *testing.T) {
		var shellGen atomic.Uint64
		peer, client := newScriptedPeer(t, root, func(*scriptedPeer) {})
		panel := openFilePanel(t, client, func(ctx context.Context, c *ssh.Client) (Remote, error) {
			r, err := OpenWithin(ctx, c)
			return WithEndpoint(r, shellInputEndpoint{
				id:       "host-a",
				inputGen: shellGen.Load(),
				current:  &shellGen,
			}), err
		})
		panel.refresh(1)
		fromEpoch, ok := panel.idleEpochForDocuments()
		if !ok {
			t.Fatal("expected panel epoch")
		}
		shellGen.Add(1)

		pool := NewShared(panel.Worker, func() (Remote, error) { return Open(client) })
		_ = pool.Close()

		fresh, err := Open(client)
		if err != nil {
			t.Fatal(err)
		}
		fresh = WithEndpoint(fresh, shellInputEndpoint{
			id:       "host-a",
			inputGen: shellGen.Load(),
			current:  &shellGen,
		})
		if panel.adoptFromDocuments(pool, fresh, fromEpoch) {
			t.Fatal("adopted channel from a closed pool")
		}
		_ = fresh.Close()
		if got, _ := panel.idleEpochForDocuments(); got != fromEpoch {
			t.Fatalf("panel epoch changed from %d to %d", fromEpoch, got)
		}
		panel.Close()
		peer.requireCounts(t, 2, 2)
	})
}

// A document that could not borrow the stale panel channel can still get
// stuck reading its replacement. Cancellation must leave other leases alone,
// but the last release must close that channel, even if its SSH link is live.
func TestCancelStalledDocumentDoesNotAdoptReplacement(t *testing.T) {
	root, _ := fileTree(t)
	synctest.Test(t, func(t *testing.T) {
		var read *heldRequest
		peer, client := newScriptedPeer(t, root, func(p *scriptedPeer) { read = p.holdFirst("read 0") })
		endpoint := endpointVerifierStub{"host-a"}
		panel := openFilePanel(t, client, func(ctx context.Context, c *ssh.Client) (Remote, error) {
			r, err := OpenWithin(ctx, c)
			return WithEndpoint(r, changedFileEndpoint{endpoint}), err
		})
		panel.refresh(1)
		before, _ := panel.idleEpochForDocuments()
		pool := NewShared(panel.Worker, func() (Remote, error) {
			r, err := Open(client)
			return WithEndpoint(r, endpoint), err
		})
		other, err := pool.Acquire()
		if err != nil {
			t.Fatal(err)
		}
		doc := NewWorker(pool.Acquire, nil)
		doc.OpenDocument("docs/guide.txt", MaxEditFileBytes)
		waitSignal(t, "document", read.reached)
		doc.Close()
		peer.requireCounts(t, 2, 0)
		_ = other.Close()
		waitSignal(t, "canceled document", doc.Done())
		if got, _ := panel.idleEpochForDocuments(); got != before {
			t.Fatal("panel adopted a stalled channel")
		}
		panel.refresh(2)

		// Interrupting one generation must not poison a later healthy one.
		next := NewWorker(pool.Acquire, nil)
		readGuide(t, next)
		next.Close()
		synctest.Wait()
		if got, ok := panel.idleEpochForDocuments(); !ok || got == before {
			t.Fatal("panel did not adopt the next healthy channel")
		}
		panel.Close()
		peer.requireCounts(t, 3, 3)
	})
}

// A lease on a dead transport may outlive the new channel. Closing that
// worker must neither release nor disqualify the replacement.
func TestLateDocumentInterruptDoesNotAffectNewChannel(t *testing.T) {
	root, _ := fileTree(t)
	synctest.Test(t, func(t *testing.T) {
		peer, client := newScriptedPeer(t, root, func(*scriptedPeer) {})
		endpoint := endpointVerifierStub{"host-a"}
		panel := openFilePanel(t, client, func(ctx context.Context, c *ssh.Client) (Remote, error) {
			r, err := OpenWithin(ctx, c)
			return WithEndpoint(r, changedFileEndpoint{endpoint}), err
		})
		panel.refresh(1)
		before, _ := panel.idleEpochForDocuments()
		var lost atomic.Bool
		pool := NewShared(panel.Worker, func() (Remote, error) {
			r, err := Open(client)
			if !lost.Load() {
				r = WithLiveness(r, func() bool { return !lost.Load() })
			}
			return WithEndpoint(r, endpoint), err
		})
		old, err := pool.Acquire()
		if err != nil {
			t.Fatal(err)
		}
		lost.Store(true)
		next := NewWorker(pool.Acquire, nil)
		readGuide(t, next)
		old.(interface{ interruptLease() }).interruptLease()
		_ = old.Close()
		if got, _ := panel.idleEpochForDocuments(); got != before {
			t.Fatal("late release returned another worker's channel")
		}
		next.Close()
		synctest.Wait()
		if got, ok := panel.idleEpochForDocuments(); !ok || got == before {
			t.Fatal("late interrupt prevented adoption of the healthy replacement")
		}
		panel.Close()
		peer.requireCounts(t, 3, 3)
	})
}
