package sftpclient

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"golang.org/x/crypto/ssh"
)

// A shared channel can end while one download is reading and another is still
// waiting for its metadata or its first open reply. An ordinary file download
// gets one replacement subsystem, shared by everything that lost the channel.
func TestInitialDownloadStagesShareOneReplacement(t *testing.T) {
	root, content := fileTree(t)
	for _, test := range []struct {
		name    string
		request string
	}{
		{"reading", "read 131072"},
		{"metadata", "lstat big.bin"},
		{"open", "openfile big.bin"},
	} {
		t.Run(test.name, func(t *testing.T) {
			saved := t.TempDir()
			synctest.Test(t, func(t *testing.T) {
				var held *heldRequest
				peer, client := newScriptedPeer(t, root, func(peer *scriptedPeer) {
					peer.maxChannels = 1
					held = peer.holdFirst(test.request)
				})
				panel := openFilePanel(t, client, openRecoverable)
				panel.QueueDownload("big.bin", filepath.Join(saved, "first"), false, ExistingFail)
				<-held.reached
				// With the server working on one channel at a time, this download
				// waits behind the held request for its own metadata or open reply.
				panel.QueueDownload("big.bin", filepath.Join(saved, "second"), false, ExistingFail)
				synctest.Wait()
				peer.channel(1).close()
				panel.requireBig(content, 2, 0)
				peer.requireCounts(t, 2, 1)
			})
		})
	}
}

// The initial scan and open consume the same single allowance as the read loop.
// Once a download has replaced its subsystem there, losing the replacement must
// fail it instead of opening another channel.
func TestInitialRecoveryGetsNoSecondReplacement(t *testing.T) {
	root, _ := fileTree(t)
	for _, test := range []struct {
		name    string
		request string
	}{
		{"metadata", "lstat big.bin"},
		{"open", "openfile big.bin"},
	} {
		t.Run(test.name, func(t *testing.T) {
			saved := t.TempDir()
			synctest.Test(t, func(t *testing.T) {
				var first, read *heldRequest
				peer, client := newScriptedPeer(t, root, func(peer *scriptedPeer) {
					peer.maxChannels = 1
					first = peer.holdFirst(test.request)
					read = peer.holdFirst("read 131072")
				})
				panel := openFilePanel(t, client, openRecoverable)
				target := filepath.Join(saved, "saved")
				if _, ok := panel.QueueDownload("big.bin", target, false, ExistingFail); !ok {
					t.Fatal("download not queued")
				}
				<-first.reached
				peer.channel(1).close()
				synctest.Wait()
				select {
				case <-read.reached:
				default:
					t.Fatal("the replacement did not reach its first read")
				}
				peer.channel(2).close()
				synctest.Wait()
				result := panel.next("download", panel.changes)
				if !isSubsystemLost(result.Err) {
					t.Errorf("download error = %v, want the lost subsystem after its one recovery", result.Err)
				}
				if opened, _ := peer.counts(); opened != 2 {
					t.Errorf("opened %d channels, want 2 and no second replacement", opened)
				}
				if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("final file exists after the failed recovery: %v", err)
				}
			})
		})
	}
}

// A replacement is only allowed while the SSH transport is still alive. With
// the transport gone, an initial open failure is reported and nothing is opened.
func TestInitialRecoveryRequiresLiveSSH(t *testing.T) {
	root, _ := fileTree(t)
	saved := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		var alive atomic.Bool
		alive.Store(true)
		var held *heldRequest
		peer, client := newScriptedPeer(t, root, func(peer *scriptedPeer) {
			peer.maxChannels = 1
			held = peer.holdFirst("openfile big.bin")
		})
		panel := openFilePanel(t, client, func(ctx context.Context, client *ssh.Client) (Remote, error) {
			opened, err := OpenWithin(ctx, client)
			return WithLiveness(opened, func() bool { return alive.Load() }), err
		})
		if _, ok := panel.QueueDownload("big.bin", filepath.Join(saved, "saved"), false, ExistingFail); !ok {
			t.Fatal("download not queued")
		}
		<-held.reached
		alive.Store(false)
		peer.channel(1).close()
		synctest.Wait()
		result := panel.next("download", panel.changes)
		if !isSubsystemLost(result.Err) {
			t.Errorf("download error = %v, want the lost subsystem", result.Err)
		}
		if opened, _ := peer.counts(); opened != 1 {
			t.Errorf("opened %d channels with SSH gone, want 1", opened)
		}
	})
}

// Canceling a download that waits for its initial open must not replace the
// subsystem for it. The request ends as canceled, not as a recoverable loss.
func TestCanceledInitialOpenDoesNotReplaceTheSubsystem(t *testing.T) {
	root, _ := fileTree(t)
	saved := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		var held *heldRequest
		peer, client := newScriptedPeer(t, root, func(peer *scriptedPeer) {
			peer.maxChannels = 1
			held = peer.holdFirst("openfile big.bin")
		})
		panel := openFilePanel(t, client, openRecoverable)
		target := filepath.Join(saved, "saved")
		id, ok := panel.QueueDownload("big.bin", target, false, ExistingFail)
		if !ok {
			t.Fatal("download not queued")
		}
		<-held.reached
		if !panel.CancelTransfer(id) {
			t.Fatal("cancel refused")
		}
		result := panel.next("download", panel.changes)
		if !errors.Is(result.Err, ErrCanceled) {
			t.Errorf("download error = %v, want canceled", result.Err)
		}
		synctest.Wait()
		if opened, _ := peer.counts(); opened != 1 {
			t.Errorf("opened %d channels for a canceled download, want 1", opened)
		}
		if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("final file exists after cancellation: %v", err)
		}
	})
}

// A replacement after a lost open may only continue the file the initial scan
// planned. A changed size is rejected before anything is written or committed.
func TestInitialOpenRecoveryChecksThePlannedFile(t *testing.T) {
	root, content := fileTree(t)
	saved := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		var held *heldRequest
		peer, client := newScriptedPeer(t, root, func(peer *scriptedPeer) {
			peer.maxChannels = 1
			held = peer.holdFirst("openfile big.bin")
		})
		panel := openFilePanel(t, client, openRecoverable)
		target := filepath.Join(saved, "saved")
		if _, ok := panel.QueueDownload("big.bin", target, false, ExistingFail); !ok {
			t.Fatal("download not queued")
		}
		<-held.reached
		if err := os.WriteFile(filepath.Join(root, "big.bin"), append(content, 'x'), 0o600); err != nil {
			t.Fatal(err)
		}
		peer.channel(1).close()
		synctest.Wait()
		result := panel.next("download", panel.changes)
		if !errors.Is(result.Err, ErrResumeMismatch) {
			t.Errorf("download error = %v, want %v", result.Err, ErrResumeMismatch)
		}
		if opened, _ := peer.counts(); opened != 2 {
			t.Errorf("opened %d channels, want the initial one and one replacement", opened)
		}
		if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("final file exists after the changed source was rejected: %v", err)
		}
	})
}

// A directory download scans many entries and must not start over. Losing its
// listing reports the error and leaves the initial subsystem as the only one.
func TestDirectoryDownloadDoesNotReplaceALostSubsystem(t *testing.T) {
	root, _ := fileTree(t)
	saved := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		var held *heldRequest
		peer, client := newScriptedPeer(t, root, func(peer *scriptedPeer) {
			peer.maxChannels = 1
			held = peer.holdFirst("opendir docs")
		})
		panel := openFilePanel(t, client, openRecoverable)
		if _, ok := panel.QueueDownload("docs", filepath.Join(saved, "out"), true, ExistingFail); !ok {
			t.Fatal("download not queued")
		}
		<-held.reached
		peer.channel(1).close()
		synctest.Wait()
		result := panel.next("download", panel.changes)
		if !isSubsystemLost(result.Err) {
			t.Errorf("download error = %v, want the lost subsystem", result.Err)
		}
		if opened, _ := peer.counts(); opened != 1 {
			t.Errorf("opened %d channels for a directory download, want 1", opened)
		}
	})
}
