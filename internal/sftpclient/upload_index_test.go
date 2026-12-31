package sftpclient

import (
	"bufio"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"motty/internal/scpclient"
)

func distinctIndexNames(t *testing.T) bool {
	t.Helper()
	dir := t.TempDir()
	upper, lower := filepath.Join(dir, "Index.html"), filepath.Join(dir, "index.html")
	if err := os.WriteFile(upper, []byte("A"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lower, []byte("B"), 0o600); err != nil {
		t.Fatal(err)
	}
	gotUpper, errUpper := os.ReadFile(upper)
	gotLower, errLower := os.ReadFile(lower)
	return errUpper == nil && errLower == nil && string(gotUpper) == "A" && string(gotLower) == "B"
}

func TestFolderMergeKeepsOldIndexWhenAssetFails(t *testing.T) {
	indexSets := [][]string{{"index.html"}, {"Index.html"}, {"INDEX.HTML"}}
	if distinctIndexNames(t) {
		indexSets = append(indexSets, []string{"Index.html", "index.html"})
	}
	for _, indexNames := range indexSets {
		for _, mode := range []string{"ordinary", "compressed", "bundle"} {
			t.Run(strings.Join(indexNames, "+")+"/"+mode, func(t *testing.T) {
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
				extra := filepath.Join(local, "readme")
				files := map[string]string{
					extra:                         "extra",
					filepath.Join(src, "main.js"): "script",
				}
				for _, indexName := range indexNames {
					files[filepath.Join(dst, indexName)] = "old-" + indexName
					files[filepath.Join(src, indexName)] = "new-" + indexName
				}
				for name, body := range files {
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
				for _, indexName := range indexNames {
					index := filepath.Join(dst, indexName)
					if data, err := os.ReadFile(index); err != nil || string(data) != "old-"+indexName {
						t.Fatalf("%s after failed merge = %q, %v", indexName, data, err)
					}
				}
			})
		}
	}
}

// Check final names when the first write to the staged index begins. A
// concurrent queue with index.html merely sorted last can still get here early.
type siteUploadRemote struct {
	remote
	indexPartials []string
}

func (r siteUploadRemote) OpenTransferFile(name string, flags int) (TransferFile, error) {
	for _, partial := range r.indexPartials {
		if name != partial {
			continue
		}
		for _, asset := range []string{"site/app.css", "site/main.js"} {
			if _, err := r.Lstat(asset); err != nil {
				return nil, errors.New("index started before " + asset + " was published")
			}
		}
		break
	}
	return r.remote.OpenTransferFile(name, flags)
}

func TestFolderUploadWaitsForAssetsBeforeIndex(t *testing.T) {
	indexSets := [][]string{{"index.html"}, {"Index.html"}, {"INDEX.HTML"}}
	if distinctIndexNames(t) {
		indexSets = append(indexSets, []string{"Index.html", "index.html"})
	}
	for _, indexNames := range indexSets {
		t.Run(strings.Join(indexNames, "+"), func(t *testing.T) {
			src := t.TempDir()
			for _, name := range append(append([]string{}, indexNames...), "main.js", "app.css") {
				if err := os.WriteFile(filepath.Join(src, name), []byte(name), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			partials := make([]string, len(indexNames))
			for i, indexName := range indexNames {
				partials[i] = remotePartialPath("site/"+indexName, filepath.Join(src, indexName))
			}
			worker, root := newProtocolWorkerOn(t, nil, func(r remote) Remote {
				return siteUploadRemote{remote: r, indexPartials: partials}
			})
			id, queued := worker.QueueUpload(src, "site", true, ExistingFail)
			if result := queueResult(t, id, queued, worker); result.Err != nil {
				t.Fatal(result.Err)
			}
			for _, indexName := range indexNames {
				if data, err := os.ReadFile(filepath.Join(root, "site", indexName)); err != nil || string(data) != indexName {
					t.Fatalf("published %s = %q, %v", indexName, data, err)
				}
			}
			files := snapshotOf(worker, id).Files
			seenIndex := false
			gotIndex := map[string]bool{}
			for i := 0; i < files.Len(); i++ {
				item, ok := files.At(i)
				if !ok || item.State != TransferCompleted {
					t.Fatalf("transfer detail %d = %+v", i, item)
				}
				isIndex := false
				for _, indexName := range indexNames {
					if item.Path == indexName {
						isIndex = true
						gotIndex[indexName] = true
						break
					}
				}
				if isIndex {
					seenIndex = true
					continue
				}
				if seenIndex {
					t.Fatalf("asset %s transferred after a root index: %+v", item.Path, item)
				}
			}
			for _, indexName := range indexNames {
				if !gotIndex[indexName] {
					t.Fatalf("missing transfer detail for %s", indexName)
				}
			}
		})
	}
}

func TestSCPFolderUploadSendsRootIndexLast(t *testing.T) {
	indexSets := [][]string{{"index.html"}, {"Index.html"}, {"INDEX.HTML"}}
	if distinctIndexNames(t) {
		indexSets = append(indexSets, []string{"Index.html", "index.html"})
	}
	assets := []string{"app.css", "assets/x", "main.js"}
	for _, indexNames := range indexSets {
		t.Run(strings.Join(indexNames, "+"), func(t *testing.T) {
			src := t.TempDir()
			if err := os.Mkdir(filepath.Join(src, "assets"), 0o755); err != nil {
				t.Fatal(err)
			}
			files := map[string]string{
				"main.js":                    "script",
				"app.css":                    "style",
				filepath.Join("assets", "x"): "asset",
			}
			for _, indexName := range indexNames {
				files[indexName] = "index"
			}
			for name, body := range files {
				if err := os.WriteFile(filepath.Join(src, name), []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			var mu sync.Mutex
			var sent []string
			worker := newSCPOrderWorker(t, func(command string) (scpclient.Channel, error) {
				return startSCPOrderChannel(command, func(name string) {
					mu.Lock()
					sent = append(sent, name)
					mu.Unlock()
				})
			})
			id, queued := worker.QueueUpload(src, "site", true, ExistingFail)
			if result := queueResult(t, id, queued, worker); result.Err != nil {
				t.Fatal(result.Err)
			}
			mu.Lock()
			got := append([]string(nil), sent...)
			mu.Unlock()
			pos := map[string]int{}
			for i, name := range got {
				pos[name] = i
			}
			firstIndex := len(got)
			for _, indexName := range indexNames {
				at, ok := pos[indexName]
				if !ok {
					t.Fatalf("SCP send order = %v, missing %s", got, indexName)
				}
				if at < firstIndex {
					firstIndex = at
				}
			}
			for _, asset := range assets {
				at, ok := pos[asset]
				if !ok {
					t.Fatalf("SCP send order = %v, missing asset %s", got, asset)
				}
				if at >= firstIndex {
					t.Fatalf("SCP send order = %v, asset %s sent after a root index", got, asset)
				}
			}
		})
	}
}

func TestSCPFolderUploadWaitsForLinkedAssets(t *testing.T) {
	requireSymlinkSupport(t)
	refused := errors.New("server refused symbolic link")
	for _, test := range []struct {
		name    string
		linkErr error
		want    []string
	}{
		{"linked asset", nil, []string{"main.js", "app.js", "index.html"}},
		{"refused link", refused, []string{"main.js", "app.js"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			src := t.TempDir()
			for _, name := range []string{"main.js", "index.html"} {
				if err := os.WriteFile(filepath.Join(src, name), []byte(name), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Symlink("main.js", filepath.Join(src, "app.js")); err != nil {
				t.Fatal(err)
			}
			var mu sync.Mutex
			var sent []string
			record := func(name string) {
				mu.Lock()
				defer mu.Unlock()
				sent = append(sent, name)
			}
			worker := newSCPOrderWorker(t, func(command string) (scpclient.Channel, error) {
				if strings.HasPrefix(command, "ln -s -- ") {
					record("app.js")
					if test.linkErr != nil {
						return nil, test.linkErr
					}
				}
				return startSCPOrderChannel(command, record)
			})
			id, queued := worker.QueueUpload(src, "site", true, ExistingReplace)
			if got := queueResult(t, id, queued, worker).Err; !errors.Is(got, test.linkErr) {
				t.Fatalf("upload error = %v, want %v", got, test.linkErr)
			}
			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(sent, test.want) {
				t.Fatalf("SCP send order = %v, want %v", sent, test.want)
			}
		})
	}
}

func newSCPOrderWorker(t *testing.T, start func(command string) (scpclient.Channel, error)) *Worker {
	t.Helper()
	worker := NewWorker(func() (Remote, error) { return NewSCP(start), nil }, nil)
	t.Cleanup(func() {
		worker.Close()
		select {
		case <-worker.Done():
		case <-time.After(5 * time.Second):
			t.Error("SCP worker did not close")
		}
	})
	return worker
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
