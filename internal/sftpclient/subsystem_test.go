package sftpclient

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// openRecoverable opens a subsystem whose connection is known to stay up, so a
// download that loses it goes on with another one.
func openRecoverable(ctx context.Context, client *ssh.Client) (Remote, error) {
	remote, err := OpenWithin(ctx, client)
	return WithLiveness(remote, func() bool { return true }), err
}

// queueBig asks for big.bin that many times and returns the first download.
func (panel *filePanel) queueBig(folder string, copies int) (first uint64) {
	for i := range copies {
		id, _ := panel.QueueDownload("big.bin", filepath.Join(folder, fmt.Sprint(i)), false, ExistingFail)
		if i == 0 {
			first = id
		}
	}
	synctest.Wait()
	return first
}

// requireBig waits for that many downloads to end and for all but the canceled
// ones to have brought the whole file.
func (panel *filePanel) requireBig(content []byte, downloads, canceled int) {
	panel.t.Helper()
	for range downloads {
		result := panel.next("download", panel.changes)
		if errors.Is(result.Err, ErrCanceled) {
			canceled--
			continue
		}
		if got, err := os.ReadFile(result.LocalPath); result.Err != nil || err != nil || !bytes.Equal(got, content) {
			panel.t.Errorf("download %d: %v, saved %d bytes of %d, %v", result.TransferID, result.Err, len(got), len(content), err)
		}
	}
	if canceled != 0 {
		panel.t.Errorf("%d more downloads were to end as canceled", canceled)
	}
}

func (peer *scriptedPeer) requireCounts(t *testing.T, opened, closed int) {
	t.Helper()
	synctest.Wait()
	if gotOpened, gotClosed := peer.counts(); gotOpened != opened || gotClosed != closed {
		t.Errorf("%d channels opened and %d closed, want %d and %d", gotOpened, gotClosed, opened, closed)
	}
}

// A download that lost its subsystem has the next one in use like any other
// transfer. Canceling it ends the read it waits on there, and neither another
// download that is canceled nor a listing that is given up takes it away.
func TestARecoveredDownloadUsesTheNextSubsystem(t *testing.T) {
	root, content := fileTree(t)
	for _, test := range []struct {
		name                string
		downloads, canceled int
		// act finds the downloads waiting for a read on channel 2.
		act            func(panel *filePanel, first uint64, answer func())
		opened, closed int
	}{
		{"canceled", 1, 1, func(panel *filePanel, first uint64, _ func()) {
			panel.CancelTransfer(first)
		}, 2, 2},
		{"beside another that is canceled", 2, 1, func(panel *filePanel, first uint64, answer func()) {
			panel.CancelTransfer(first)
			answer()
		}, 2, 1},
		{"beside a listing that is given up", 1, 0, func(panel *filePanel, _ uint64, answer func()) {
			panel.ListWithID("docs", 1)
			synctest.Wait()
			panel.CancelListing(1)
			panel.requireCanceled(1)
			panel.refresh(2)
			answer()
		}, 3, 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			saved := t.TempDir()
			synctest.Test(t, func(t *testing.T) {
				var read *heldRequest
				peer, client := newScriptedPeer(t, root, func(peer *scriptedPeer) {
					read = peer.holdFirst("read 131072")
					peer.holdFirst("read 131072") // comes first, and never has an answer
				})
				panel := openFilePanel(t, client, openRecoverable)
				first := panel.queueBig(saved, test.downloads)
				peer.channel(1).close()
				synctest.Wait()
				test.act(panel, first, func() { close(read.answer) })
				panel.requireBig(content, test.downloads, test.canceled)
				peer.requireCounts(t, test.opened, test.closed)
			})
		})
	}
}

// A server that takes only so many reads at a time fails one of two downloads, which
// starts over once the other is done. When a listing was given up in between, new
// requests no longer go to the subsystem both were on, and neither does this one. What
// it has in use changes with that, because a cancel and the next listing that is given
// up go by it. The first has to do only if no other can be had.
func TestARetriedDownloadUsesTheNextSubsystem(t *testing.T) {
	root, content := fileTree(t)
	refresh := func(panel *filePanel, _ func()) { panel.refresh(2) }
	for _, test := range []struct {
		name        string
		maxChannels int  // that the server allows, 0 for any number
		ignored     bool // the server does not answer when asked for channel 2
		broken      bool // a read that failed on channel 1 fails there again
		// meanwhile runs once the listing on channel 1 is given up, while both downloads
		// are there. answer is the server's to that listing.
		meanwhile      func(panel *filePanel, answer func())
		opened, closed int // channels, when the download is reading again
		act            func(panel *filePanel, first uint64)
		canceled       int
	}{
		{name: "that a listing opened", broken: true, meanwhile: refresh, opened: 2, closed: 1},
		{name: "that it has to open", broken: true, opened: 2, closed: 1},
		{name: "or the first when that has answered", meanwhile: func(_ *filePanel, answer func()) { answer() }, opened: 1},
		{name: "or the first when the server refuses another", maxChannels: 1, opened: 2},
		{name: "or the first when the server ignores the open", ignored: true, opened: 2},
		{name: "and is canceled there", broken: true, meanwhile: refresh, opened: 2, closed: 1, act: func(panel *filePanel, first uint64) {
			panel.CancelTransfer(first)
			panel.CancelTransfer(first + 1)
		}, canceled: 1},
		{name: "and a listing is given up there", broken: true, meanwhile: refresh, opened: 2, closed: 1, act: func(panel *filePanel, _ uint64) {
			panel.ListWithID(".", 3)
			synctest.Wait()
			panel.CancelListing(3)
			panel.requireCanceled(3)
			panel.refresh(4)
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			saved := t.TempDir()
			synctest.Test(t, func(t *testing.T) {
				const read = "read 131072"
				var other, again, listing, open *heldRequest
				peer, client := newScriptedPeer(t, root, func(peer *scriptedPeer) {
					peer.atOnce, peer.maxChannels = true, test.maxChannels
					again, other = peer.holdFirst(read), peer.holdFirst(read) // the last comes first
					listing, _ = peer.holdFirst("opendir docs"), peer.holdFirst("opendir .")
					if test.ignored {
						open = peer.holdFirst("open 2")
					}
					var reads atomic.Int32
					peer.refuse = func(channel *peerChannel, request string) bool {
						if request != read || channel != peer.channel(1) {
							return false
						}
						n := reads.Add(1)
						return n == 2 || n > 2 && test.broken
					}
				})
				panel := openFilePanel(t, client, OpenWithin)
				first := panel.queueBig(saved, 2)
				panel.ListWithID("docs", 1)
				synctest.Wait()
				panel.CancelListing(1)
				panel.requireCanceled(1)
				if test.meanwhile != nil {
					test.meanwhile(panel, func() { close(listing.answer); synctest.Wait() })
				}
				close(other.answer)
				panel.requireBig(content, 1, 0)
				peer.requireCounts(t, test.opened, test.closed)
				if test.act != nil {
					test.act(panel, first)
				}
				close(again.answer)
				panel.requireBig(content, 1, test.canceled)
				synctest.Wait()
				panel.refresh(5)
				if test.ignored {
					close(open.answer) // for a channel nobody waits for any longer
				}
				panel.Close()
				synctest.Wait()
				if opened, closed := peer.counts(); closed != opened-peer.refused {
					t.Errorf("%d of %d channels closed in the end", closed, opened-peer.refused)
				}
			})
		})
	}
}

// A download that starts over stays on its subsystem only while that works. When
// another download has lost it and no other can be had, both failures are reported,
// even before the client of the lost one has noticed its end.
func TestARetriedDownloadHasNoSubsystemLeft(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newSubsystemBench(t)
		b.unwatched = true
		b.hold(t, 4*sharedBlock, ExistingReplace, "file")
		b.read = func(_ int, packet []byte, offset uint64) error {
			if offset >= 2*sharedBlock {
				packet[13] = 'x' // no such handle, which is SSH_FX_FAILURE
			}
			return nil
		}
		b.queue(t, "file", ExistingReplace)
		synctest.Wait()
		b.lose()
		refused := errors.New("no more sessions")
		b.settle(t, refused)
		b.requireKept(t, b.result(t), 4*sharedBlock, sftp.ErrSSHFxConnectionLost, refused)
		b.settle(t, refused)
		result := b.result(t)
		b.requireKept(t, result, 2*sharedBlock, refused)
		if !isConcurrentSFTPFailure(result.Err) {
			t.Errorf("the second download failed with %v, which does not say why it had to start over", result.Err)
		}
	})
}

// One download is the first to learn that the subsystem is lost, because it can send
// no more reads. The subsystem is then closed for the other as well, and before the
// next is asked for: the server may allow only one.
func TestALostSubsystemIsClosedForAll(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newSubsystemBench(t)
		b.hold(t, 4*sharedBlock, ExistingReplace, "file")
		b.read = func(subsystem int, _ []byte, _ uint64) error {
			if subsystem == 0 {
				return io.EOF
			}
			return nil
		}
		b.queue(t, "file", ExistingReplace)
		synctest.Wait()
		if got := b.opened() - 1; got != 1 {
			t.Errorf("opened %d replacements, want one for both downloads", got)
		}
		b.requireLive(t, 1)
		b.admit()
		for range 2 {
			b.requireSaved(t, b.result(t))
		}
	})
}

// A paused download does not notice that its subsystem is gone, but a listing does
// and opens the next one. Canceling the download must not close that.
func TestCancelingAPausedDownloadSparesTheNextSubsystem(t *testing.T) {
	root, _ := fileTree(t)
	saved := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		var read *heldRequest
		peer, client := newScriptedPeer(t, root, func(peer *scriptedPeer) { read = peer.holdFirst("read 131072") })
		panel := openFilePanel(t, client, openRecoverable)
		download := panel.queueBig(saved, 1)
		panel.Pause(download)
		close(read.answer)
		synctest.Wait()
		peer.channel(1).close()
		synctest.Wait()
		panel.refresh(1)
		panel.CancelTransfer(download)
		panel.requireBig(nil, 1, 1)
		panel.refresh(2)
		peer.requireCounts(t, 2, 1)
	})
}

// A download that is canceled while it alone waits for a subsystem ends at once, and
// the next one asks for another: the server may leave the first open unanswered, and
// how that ends concerns nobody any longer.
func TestADownloadDoesNotWaitForAnOpenGivenUp(t *testing.T) {
	refused := errors.New("no more sessions")
	for name, late := range map[string]error{"refused": refused, "confirmed": nil} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := newSubsystemBench(t)
				ids := b.hold(t, 4*sharedBlock, ExistingReplace, "file", "file")
				b.Pause(ids[1]) // so that it does not notice the loss yet
				b.lose()
				b.CancelTransfer(ids[0])
				b.requireKept(t, b.result(t), 4*sharedBlock, ErrCanceled)
				b.Resume(ids[1])
				synctest.Wait()
				if got := b.opened() - 1; got != 2 {
					t.Fatalf("opened %d replacements, want one for each download", got)
				}
				b.settle(t, late) // the first
				b.requireLive(t, 2)
				b.settle(t, nil)
				b.requireSaved(t, b.result(t))
				b.requireLive(t, 2)
			})
		})
	}
}

// Downloads wait for one channel together and a listing asks for its own, so an
// open that the server does not answer holds up neither. What comes first serves
// them all.
func TestDownloadsAndAListingOpenBesideEachOther(t *testing.T) {
	root, content := fileTree(t)
	const downloads = DefaultParallel + 1 // the last waits for its turn
	holdFirstOpen := func(peer *scriptedPeer) *heldRequest { return peer.holdFirst("open 1") }
	for _, test := range []struct {
		name   string
		script func(*scriptedPeer) *heldRequest // returns the open that waits for answer
		act    func(peer *scriptedPeer, panel *filePanel, download, answer func())
		opened int
		closed int
	}{
		{"the downloads get no answer", holdFirstOpen, func(_ *scriptedPeer, panel *filePanel, download, _ func()) {
			download()
			panel.refresh(1)
		}, 2, 1},
		{"the listing is given up and the downloads get its channel", holdFirstOpen, func(_ *scriptedPeer, panel *filePanel, download, answer func()) {
			panel.ListWithID("docs", 1)
			synctest.Wait()
			download()
			panel.CancelListing(1)
			panel.requireCanceled(1)
			answer()
		}, 1, 0},
		{"the listing is given up and the next gets an answer", holdFirstOpen, func(_ *scriptedPeer, panel *filePanel, download, _ func()) {
			panel.ListWithID("docs", 1)
			synctest.Wait()
			download()
			panel.CancelListing(1)
			panel.requireCanceled(1)
			panel.refresh(2)
		}, 2, 1},
		// The listing is refused because the server is about to confirm the channel
		// of the downloads, and that is no reason to report it.
		{"the server allows one channel at a time", func(peer *scriptedPeer) *heldRequest {
			peer.maxChannels = 1
			peer.holdFirst("read 131072")
			return peer.holdFirst("open 2")
		}, func(peer *scriptedPeer, panel *filePanel, download, answer func()) {
			download()
			peer.channel(1).close()
			synctest.Wait()
			panel.ListWithID("docs", 1)
			synctest.Wait()
			answer()
			if result := panel.listing(1); !hasDocs(result) {
				panel.t.Errorf("listing = %d entries, %v", len(result.Entries), result.Err)
			}
		}, 3, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			saved := t.TempDir()
			synctest.Test(t, func(t *testing.T) {
				var open *heldRequest
				peer, client := newScriptedPeer(t, root, func(peer *scriptedPeer) { open = test.script(peer) })
				panel := openFilePanel(t, client, openRecoverable)
				answer := sync.OnceFunc(func() { close(open.answer) })
				test.act(peer, panel, func() { panel.queueBig(saved, downloads) }, answer)
				panel.requireBig(content, downloads, 0)
				answer() // a channel nobody waits for any longer is closed again
				peer.requireCounts(t, test.opened, test.closed)
			})
		})
	}
}

// A server that allows one session refuses the second because it is opening the
// first. Only when both are refused has the download or the listing failed.
func TestARefusedOpenBesideAnother(t *testing.T) {
	refused := errors.New("no more sessions")
	for name, other := range map[string]error{"that succeeds": nil, "that is refused too": refused} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := newSubsystemBench(t)
				b.gate = make(chan error)
				b.queue(t, "file", ExistingReplace)
				synctest.Wait()
				b.ListNames(".")
				synctest.Wait()
				if got := b.opened(); got != 2 {
					t.Fatalf("a download and a listing opened %d subsystems, want one each", got)
				}
				b.settle(t, refused)
				synctest.Wait()
				b.settle(t, other)
				for range 2 {
					if result := b.result(t); !errors.Is(result.Err, other) {
						t.Errorf("operation %d ended with %v, want %v", result.Operation, result.Err, other)
					}
				}
			})
		})
	}
}
