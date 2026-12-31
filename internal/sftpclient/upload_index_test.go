package sftpclient

import (
	"bufio"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"motty/internal/scpclient"
)

func TestFolderMergeKeepsOldIndexWhenAssetFails(t *testing.T) {
	for _, indexName := range []string{"index.html", "Index.html", "INDEX.HTML"} {
		for _, mode := range []string{"ordinary", "compressed", "bundle"} {
			t.Run(indexName+"/"+mode, func(t *testing.T) {
				var worker *Worker
				var parent string
				var run ArchiveCommand
				if mode == "ordinary" {
					worker, parent = newProtocolWorker(t)
					// Force walk order so an early index replacement is deterministic.
					worker.latchSerial(worker.generation)
				} else {
					worker, parent, run = archiveTestServer(t)
				}
				local := t.TempDir()
				src, dst := filepath.Join(local, "site"), filepath.Join(parent, "site")
				for _, dir := range []string{src, filepath.Join(dst, "main.js")} {
					if err := os.MkdirAll(dir, 0o755); err != nil {
						t.Fatal(err)
					}
				}
				index := filepath.Join(dst, indexName)
				extra := filepath.Join(local, "readme")
				for name, body := range map[string]string{
					index: "old", extra: "extra",
					filepath.Join(src, indexName): "new",
					filepath.Join(src, "main.js"): "script",
				} {
					if err := os.WriteFile(name, []byte(body), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				var id uint64
				var queued bool
				switch mode {
				case "ordinary":
					id, queued = worker.QueueUpload(src, "site", true, ExistingReplace)
				case "compressed":
					id, queued = worker.QueueCompressedUpload(src, dst, true, run)
				case "bundle":
					id, queued = worker.QueueCompressedUploads([]string{src, extra}, parent, true, run)
				}
				if mode != "ordinary" {
					if result := queueResult(t, id, queued, worker); !errors.Is(result.Err, ErrDestinationExists) {
						t.Fatalf("initial conflict: %v", result.Err)
					}
					queued = worker.Retry(id, ExistingReplace)
				}
				if result := queueResult(t, id, queued, worker); !errors.Is(result.Err, ErrDestinationExists) {
					t.Fatalf("expected file/directory conflict at main.js, got %v", result.Err)
				}
				if data, err := os.ReadFile(index); err != nil || string(data) != "old" {
					t.Fatalf("index after failed merge = %q, %v", data, err)
				}
			})
		}
	}
}

// Check final names when the first write to the staged index begins. A
// concurrent queue with index.html merely sorted last can still get here early.
type siteUploadRemote struct {
	remote
	indexPartial string
}

func (r siteUploadRemote) OpenTransferFile(name string, flags int) (TransferFile, error) {
	if name == r.indexPartial {
		for _, asset := range []string{"site/app.css", "site/main.js"} {
			if _, err := r.Lstat(asset); err != nil {
				return nil, errors.New("index started before " + asset + " was published")
			}
		}
	}
	return r.remote.OpenTransferFile(name, flags)
}

func TestFolderUploadWaitsForAssetsBeforeIndex(t *testing.T) {
	for _, indexName := range []string{"index.html", "Index.html", "INDEX.HTML"} {
		t.Run(indexName, func(t *testing.T) {
			src := t.TempDir()
			for _, name := range []string{indexName, "main.js", "app.css"} {
				if err := os.WriteFile(filepath.Join(src, name), []byte(name), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			worker, root := newProtocolWorkerOn(t, nil, func(r remote) Remote {
				return siteUploadRemote{remote: r, indexPartial: remotePartialPath("site/"+indexName, filepath.Join(src, indexName))}
			})
			id, queued := worker.QueueUpload(src, "site", true, ExistingFail)
			if result := queueResult(t, id, queued, worker); result.Err != nil {
				t.Fatal(result.Err)
			}
			if data, err := os.ReadFile(filepath.Join(root, "site", indexName)); err != nil || string(data) != indexName {
				t.Fatalf("published index = %q, %v", data, err)
			}
			files := snapshotOf(worker, id).Files
			if last, ok := files.At(2); !ok || last.Path != indexName || last.State != TransferCompleted {
				t.Fatalf("last transfer detail = %+v", last)
			}
		})
	}
}

func TestSCPFolderUploadSendsRootIndexLast(t *testing.T) {
	for _, indexName := range []string{"index.html", "Index.html", "INDEX.HTML"} {
		t.Run(indexName, func(t *testing.T) {
			src := t.TempDir()
			if err := os.Mkdir(filepath.Join(src, "assets"), 0o755); err != nil {
				t.Fatal(err)
			}
			for name, body := range map[string]string{
				indexName:                    "index",
				"main.js":                    "script",
				"app.css":                    "style",
				filepath.Join("assets", "x"): "asset",
			} {
				if err := os.WriteFile(filepath.Join(src, name), []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			var mu sync.Mutex
			var sent []string
			worker := NewWorker(func() (Remote, error) {
				return NewSCP(func(command string) (scpclient.Channel, error) {
					return startSCPOrderChannel(command, func(name string) {
						mu.Lock()
						sent = append(sent, name)
						mu.Unlock()
					})
				}), nil
			}, nil)
			t.Cleanup(func() {
				worker.Close()
				select {
				case <-worker.Done():
				case <-time.After(5 * time.Second):
					t.Error("SCP worker did not close")
				}
			})
			id, queued := worker.QueueUpload(src, "site", true, ExistingFail)
			if result := queueResult(t, id, queued, worker); result.Err != nil {
				t.Fatal(result.Err)
			}
			mu.Lock()
			got := append([]string(nil), sent...)
			mu.Unlock()
			if len(got) == 0 || got[len(got)-1] != indexName {
				t.Fatalf("SCP send order = %v, want %s last", got, indexName)
			}
			for _, name := range got[:len(got)-1] {
				if !strings.Contains(name, "/") && strings.EqualFold(name, "index.html") {
					t.Fatalf("SCP send order = %v, root index sent before remaining assets", got)
				}
			}
		})
	}
}

type scpPipeChannel struct {
	in   *io.PipeReader
	out  *io.PipeWriter
	done chan struct{}
	err  error
}

func (c *scpPipeChannel) Read(p []byte) (int, error)  { return c.in.Read(p) }
func (c *scpPipeChannel) Write(p []byte) (int, error) { return c.out.Write(p) }
func (c *scpPipeChannel) CloseWrite() error           { return c.out.Close() }
func (c *scpPipeChannel) Wait() error {
	<-c.done
	return c.err
}
func (c *scpPipeChannel) Close() error {
	_ = c.out.Close()
	_ = c.in.Close()
	return nil
}
func (c *scpPipeChannel) Stderr() string { return "" }

func startSCPOrderChannel(command string, record func(string)) (scpclient.Channel, error) {
	clientRead, serverWrite := io.Pipe()
	serverRead, clientWrite := io.Pipe()
	ch := &scpPipeChannel{in: clientRead, out: clientWrite, done: make(chan struct{})}
	go func() {
		defer close(ch.done)
		defer serverWrite.Close()
		defer serverRead.Close()
		if strings.Contains(command, "scp -t") {
			ch.err = serveSCPOrderSink(serverRead, serverWrite, record)
			return
		}
		_, _ = io.Copy(io.Discard, serverRead)
	}()
	return ch, nil
}

func serveSCPOrderSink(r io.Reader, w io.Writer, record func(string)) error {
	if _, err := w.Write([]byte{0}); err != nil {
		return err
	}
	br := bufio.NewReader(r)
	var dirs []string
	for {
		line, err := br.ReadString('\n')
		if err == io.EOF && line == "" {
			return nil
		}
		if err != nil {
			return err
		}
		line = strings.TrimSuffix(line, "\n")
		if line == "" {
			continue
		}
		switch line[0] {
		case 'T':
			if _, err := w.Write([]byte{0}); err != nil {
				return err
			}
		case 'E':
			if len(dirs) > 0 {
				dirs = dirs[:len(dirs)-1]
			}
			if _, err := w.Write([]byte{0}); err != nil {
				return err
			}
		case 'D':
			_, name, ok := strings.Cut(line, " ")
			if !ok {
				return errors.New("bad scp directory header")
			}
			_, name, ok = strings.Cut(name, " ")
			if !ok {
				return errors.New("bad scp directory header")
			}
			dirs = append(dirs, name)
			if _, err := w.Write([]byte{0}); err != nil {
				return err
			}
		case 'C':
			_, rest, ok := strings.Cut(line[1:], " ")
			if !ok {
				return errors.New("bad scp file header")
			}
			sizeText, name, ok := strings.Cut(rest, " ")
			if !ok {
				return errors.New("bad scp file header")
			}
			size, err := strconv.ParseInt(sizeText, 10, 64)
			if err != nil {
				return err
			}
			if len(dirs) > 1 {
				record(strings.Join(append(dirs[1:], name), "/"))
			} else {
				record(name)
			}
			if _, err := w.Write([]byte{0}); err != nil {
				return err
			}
			if _, err := io.CopyN(io.Discard, br, size); err != nil {
				return err
			}
			if _, err := br.ReadByte(); err != nil {
				return err
			}
			if _, err := w.Write([]byte{0}); err != nil {
				return err
			}
		default:
			return errors.New("unexpected scp message " + line)
		}
	}
}
