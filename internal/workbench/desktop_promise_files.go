package workbench

import (
	"errors"
	"strconv"
	"sync"

	"github.com/vivaui/viva/app"

	"motty/internal/desktop"
)

// A remote desktop that copies files on Windows puts promises on this
// computer's clipboard: the file tree is described there, and the bytes are
// read from the server when a local application pastes it. Another remote
// desktop cannot read those promises through the platform clipboard — it asks
// this computer for paths — so the promise is offered to it as files whose
// contents are read from the source when that host pastes them: nothing is
// saved or read here until then.

// errPromiseGone says the clipboard no longer holds the copied files, so an
// offer waiting to name them stops without a notice.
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

// install records the promise the clipboard now holds. The previous server's
// data is released by its own release callback.
func (p *desktopPromisedClipboard) install(seq uint64, files []app.FilePromise, clipboardSeq uint32) {
	p.mu.Lock()
	defer p.mu.Unlock()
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
}

func (p *desktopPromisedClipboard) live() (seq uint64, clipboardSeq uint32, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.seq == 0 || len(p.files) == 0 {
		return 0, 0, false
	}
	return p.seq, p.clipboardSeq, true
}

// promised returns the file tree of the promise called seq, if that promise
// is still the one on the clipboard.
func (p *desktopPromisedClipboard) promised(seq uint64) ([]app.FilePromise, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.seq == 0 || p.seq != seq || len(p.files) == 0 {
		return nil, false
	}
	return p.files, true
}

// promiseFilesKey names the files promised by seq on the clipboard, so they
// are offered again when the copy changes.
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

// promiseFileSources lists a promised file tree as an offer to another remote
// desktop: each folder before what is in it, and each file with the Open that
// reads its bytes from the source desktop. Nothing is read or saved here.
func promiseFileSources(files []app.FilePromise) []desktop.FileSource {
	sources := make([]desktop.FileSource, 0, len(files))
	var walk func(prefix string, level []app.FilePromise)
	walk = func(prefix string, level []app.FilePromise) {
		for _, promise := range level {
			name := promise.Name
			if prefix != "" {
				name = prefix + `\` + name
			}
			if promise.Directory {
				sources = append(sources, desktop.FileSource{Name: name, Dir: true})
				if promise.List != nil {
					if children, err := promise.List(); err == nil {
						walk(name, children)
					}
				}
				continue
			}
			sources = append(sources, desktop.FileSource{Name: name, Size: promise.Size, Open: promise.Open})
		}
	}
	walk("", files)
	return sources
}
