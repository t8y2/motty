package workbench

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/vivaui/viva/app"

	"motty/internal/desktop"
)

// A remote desktop that copies files on Windows puts promises on this
// computer's clipboard: the file tree is described there, and the bytes are
// read from the server when a local application pastes it. Another remote
// desktop cannot read those promises through the platform clipboard — it asks
// this computer for paths — so the promises are saved into a staging
// directory when the user pastes them into another host.

// errPromiseGone says the clipboard no longer holds the copied files, so a
// paste waiting for them stops without a notice.
var errPromiseGone = errors.New("the copied files are no longer on the clipboard")

// desktopPromisedClipboard is the file promise currently put on this
// computer's clipboard, shared by the process's windows through Group.
type desktopPromisedClipboard struct {
	mu    sync.Mutex
	next  uint64
	seq   uint64
	files []app.FilePromise
	// clipboardSeq is the native clipboard sequence when the promise was put
	// there, zero when the platform cannot report one. A different current
	// sequence means another copy replaced the promise even before the
	// platform's release callback runs.
	clipboardSeq uint32
	// prep is the staging of the current promise for another remote desktop.
	prep *promiseStaging
}

// promiseStaging is one staging run of a promised file tree for another
// remote desktop, awaited by every paste that needs it.
type promiseStaging struct {
	seq          uint64
	cancel       context.CancelFunc
	done         chan struct{}
	paths        []string
	skipped      int
	firstSkipped string
	err          error
}

// nextSeq names a promise before the clipboard takes it.
func (p *desktopPromisedClipboard) nextSeq() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.next++
	if p.next == 0 {
		p.next++
	}
	return p.next
}

// install records the promise the clipboard now holds and abandons any staging
// of the previous one. The previous server data is released by its own
// release callback.
func (p *desktopPromisedClipboard) install(seq uint64, files []app.FilePromise, clipboardSeq uint32) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.prep != nil {
		p.prep.cancel()
		p.prep = nil
	}
	p.seq, p.files, p.clipboardSeq = seq, files, clipboardSeq
}

// release forgets the promise when the platform clipboard released it.
func (p *desktopPromisedClipboard) release(seq uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.seq != seq {
		return
	}
	p.seq, p.files, p.clipboardSeq = 0, nil, 0
	if p.prep != nil && p.prep.seq == seq {
		p.prep.cancel()
		p.prep = nil
	}
}

func (p *desktopPromisedClipboard) live() (seq uint64, clipboardSeq uint32, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.seq == 0 || len(p.files) == 0 {
		return 0, 0, false
	}
	return p.seq, p.clipboardSeq, true
}

// stage saves the promise named seq into a temporary directory once, sharing
// the download between every paste that waits for it. A failed staging is
// forgotten so the next paste tries again; a finished one stays on disk as the
// staging directories of files copied from a server do.
func (p *desktopPromisedClipboard) stage(seq uint64) (paths []string, skipped int, firstSkipped string, err error) {
	p.mu.Lock()
	if p.seq == 0 || p.seq != seq {
		p.mu.Unlock()
		return nil, 0, "", errPromiseGone
	}
	prep := p.prep
	if prep == nil || prep.seq != seq {
		ctx, cancel := context.WithCancel(context.Background())
		prep = &promiseStaging{seq: seq, cancel: cancel, done: make(chan struct{})}
		p.prep = prep
		files := p.files
		p.mu.Unlock()
		go func() {
			defer close(prep.done)
			defer cancel()
			prep.paths, prep.skipped, prep.firstSkipped, prep.err = stageFilePromises(ctx, files)
		}()
	} else {
		p.mu.Unlock()
	}
	<-prep.done
	paths, skipped, firstSkipped, err = prep.paths, prep.skipped, prep.firstSkipped, prep.err
	if err != nil {
		p.mu.Lock()
		if p.prep == prep {
			p.prep = nil
		}
		p.mu.Unlock()
	}
	return paths, skipped, firstSkipped, err
}

// promiseFilesKey names the files promised by seq on the clipboard, so a paste
// into another host offers them again when the copy changes.
func promiseFilesKey(seq uint64) string {
	return "\x00promise-files:" + strconv.FormatUint(seq, 16)
}

// promisedFileClipboard is this window's clipboard file promise: the group's
// when windows share one, else the window's own.
func (state *State) promisedFileClipboard() *desktopPromisedClipboard {
	if group := state.options.Group; group != nil {
		return &group.desktopPromise
	}
	return &state.desktopPromise
}

// livePromisedFiles reports the file promise the local clipboard still holds
// from a remote desktop, if any.
func (state *State) livePromisedFiles() (*desktopPromisedClipboard, uint64, bool) {
	holder := state.promisedFileClipboard()
	seq, installedSeq, ok := holder.live()
	if !ok {
		return holder, 0, false
	}
	if installedSeq != 0 && state.options.ClipboardSequence != nil {
		if current := state.options.ClipboardSequence(); current != 0 && current != installedSeq {
			return holder, 0, false
		}
	}
	return holder, seq, true
}

// stageFilePromises saves the promised file tree under a new private directory
// and returns its top-level entries. Entries that cannot be read are counted
// and left out, as a download of a server's file list does.
func stageFilePromises(ctx context.Context, files []app.FilePromise) (paths []string, skipped int, firstSkipped string, err error) {
	root, err := os.MkdirTemp("", "motty-rdp-promise-")
	if err != nil {
		return nil, 0, "", err
	}
	keep := false
	defer func() {
		if !keep {
			_ = os.RemoveAll(root)
		}
	}()
	skip := func(name string) {
		skipped++
		if firstSkipped == "" {
			firstSkipped = name
		}
	}
	var walk func(parent string, promise app.FilePromise) (string, bool, error)
	walk = func(parent string, promise app.FilePromise) (string, bool, error) {
		if ctx.Err() != nil {
			return "", false, errPromiseGone
		}
		name := promise.Name
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") {
			skip(name)
			return "", false, nil
		}
		target := filepath.Join(parent, name)
		if promise.Directory {
			if err := os.MkdirAll(target, 0o700); err != nil {
				skip(name)
				return "", false, nil
			}
			children, listErr := promise.List()
			if listErr != nil {
				_ = os.RemoveAll(target)
				skip(name)
				return "", false, nil
			}
			for _, child := range children {
				if _, _, err := walk(target, child); err != nil {
					return "", false, err
				}
			}
			return target, true, nil
		}
		reader, openErr := promise.Open()
		if openErr != nil {
			skip(name)
			return "", false, nil
		}
		defer reader.Close()
		file, createErr := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if createErr != nil {
			skip(name)
			return "", false, nil
		}
		copyErr := copyPromisedFile(ctx, file, reader)
		closeErr := file.Close()
		if copyErr != nil {
			_ = os.Remove(target)
			if ctx.Err() != nil {
				return "", false, errPromiseGone
			}
			skip(name)
			return "", false, nil
		}
		if closeErr != nil {
			_ = os.Remove(target)
			skip(name)
			return "", false, nil
		}
		return target, true, nil
	}
	for _, top := range files {
		path, ok, walkErr := walk(root, top)
		if walkErr != nil {
			return nil, skipped, firstSkipped, walkErr
		}
		if ok {
			paths = append(paths, path)
		}
	}
	if ctx.Err() != nil {
		return nil, skipped, firstSkipped, errPromiseGone
	}
	if len(paths) == 0 {
		return nil, skipped, firstSkipped, desktop.ErrNothingToOffer
	}
	keep = true
	return paths, skipped, firstSkipped, nil
}

func copyPromisedFile(ctx context.Context, dst io.Writer, src io.Reader) error {
	buffer := make([]byte, 64<<10)
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		read, readErr := src.Read(buffer)
		if read > 0 {
			if _, writeErr := dst.Write(buffer[:read]); writeErr != nil {
				return writeErr
			}
		}
		if readErr == io.EOF {
			return nil
		}
		if readErr != nil {
			return readErr
		}
	}
}
