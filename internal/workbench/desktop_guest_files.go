package workbench

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"motty/internal/desktop"
)

// A drop is an upload with its own lifetime. Paste instead grants read
// access until the copy changes or this desktop loses clipboard ownership.
type guestUpload struct {
	cancel   context.CancelFunc
	progress chan desktop.FileProgress
	done     chan uploadResult
}

type uploadResult struct {
	sent int
	err  error
}

type guestPaste struct {
	copy   desktopClipboardCopy
	cancel context.CancelFunc
	ready  chan error
}

// File-less text clipboards report ErrNoFiles. A temporarily busy clipboard
// must not let file names through the text fallback.
func guestFilesReadFailed(err error) bool {
	return err != nil && !errors.Is(err, app.ErrNoFiles) && !errors.Is(err, app.ErrUnsupported)
}

func (f *desktopFiles) revokePaste() {
	if f.paste != nil {
		f.paste.cancel()
		f.paste = nil
	}
}

func (f *desktopFiles) stopGuestFiles() {
	f.revokePaste()
	if f.upload != nil {
		f.upload.cancel()
	}
}

func (state *State) sendGuestFiles(view *desktopView, guest desktop.GuestFiles, paths []string) {
	m := state.messages.Tools
	f := &view.files
	if !view.clipboard || f.upload != nil {
		message := m.DesktopFilesClipboardOff
		if f.upload != nil {
			message = m.GuestSendBusy
		}
		state.fileOpenNotice(nil, m.TransferSendTitle, message, components.ToastWarning)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	job := &guestUpload{cancel: cancel, progress: make(chan desktop.FileProgress, 1), done: make(chan uploadResult, 1)}
	f.upload = job
	f.progress = desktop.FileProgress{Size: -1}
	f.transferring = true
	invalidate := state.options.Invalidate
	go func() {
		defer cancel()
		var last time.Time
		sent, err := guest.SendDroppedFiles(ctx, paths, func(p desktop.FileProgress) {
			if p.Done != p.Size && time.Since(last) < 50*time.Millisecond {
				return
			}
			select {
			case job.progress <- p:
				last = time.Now()
				if invalidate != nil {
					invalidate()
				}
			default:
			}
		})
		job.done <- uploadResult{sent, err}
		if invalidate != nil {
			invalidate()
		}
	}()
}

func (state *State) pasteGuestFiles(view *desktopView, guest desktop.GuestFiles, paths []string, copy desktopClipboardCopy) {
	view.sentClip = ""
	view.releaseMetaBeforeTyping()
	ctx, cancel := context.WithCancel(context.Background())
	p := &guestPaste{copy: copy, cancel: cancel, ready: make(chan error, 1)}
	view.files.paste = p
	paths = slices.Clone(paths)
	invalidate := state.options.Invalidate
	go func() {
		p.ready <- guest.OfferPasteFiles(ctx, paths)
		if invalidate != nil {
			invalidate()
		}
	}()
}

func (state *State) pumpGuestFiles(view *desktopView) {
	f := &view.files
	m := state.messages.Tools
	if job := f.upload; job != nil {
		select {
		case f.progress = <-job.progress:
			state.reportTransferProgress()
		default:
		}
		select {
		case result := <-job.done:
			f.upload = nil
			f.transferring = false
			state.reportTransferProgress()
			message, kind := fmt.Sprintf(m.TransferSentFmt, result.sent), components.ToastSuccess
			if result.err != nil {
				message, kind = state.guestFileError(result.err, m.GuestSendUnavailable), components.ToastError
				if errors.Is(result.err, context.Canceled) {
					message, kind = m.TransferCancelled, components.ToastWarning
				}
				if result.sent > 0 {
					message = fmt.Sprintf(m.TransferSentFmt, result.sent) + " " + message
				}
			}
			state.fileOpenNotice(nil, m.TransferSendTitle, message, kind)
		default:
		}
	}
	if p := f.paste; p != nil {
		if view.ended || !state.ownsDesktopClipboard(view) || !state.pasteCopyCurrent(p.copy) {
			f.revokePaste()
			return
		}
		select {
		case err := <-p.ready:
			p.ready = nil
			if err != nil {
				f.revokePaste()
				state.fileOpenNotice(nil, m.DesktopFilesTitle, state.guestFileError(err, m.GuestPasteUnavailable), components.ToastWarning)
				return
			}
			state.queueDesktopPaste(view)
		default:
		}
	}
}

func (state *State) pasteCopyCurrent(copy desktopClipboardCopy) bool {
	if copy.sequence != 0 {
		return state.options.ClipboardSequence() == copy.sequence
	}
	return copy.generation == state.clipboardGeneration.Load()
}

func (state *State) guestFileError(err error, unavailable string) string {
	if errors.Is(err, desktop.ErrFilesUnsupported) {
		return unavailable
	}
	if errors.Is(err, desktop.ErrPathTooLong) {
		return state.messages.Tools.GuestPathTooLong
	}
	return state.desktopFilesError(err, desktop.FileOffer{})
}
