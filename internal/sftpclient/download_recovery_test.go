package sftpclient

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/pkg/sftp"
)

// A gateway can lose just its file channel while the SSH session stays up.
// Cut the stream between DATA replies, leaving several reads outstanding.
type cutDownload struct {
	net.Conn
	replies int
}

func (c *cutDownload) Write(p []byte) (int, error) {
	if len(p) >= 32<<10 { // a full DATA reply
		if c.replies == 0 {
			c.Close()
			return 0, net.ErrClosed
		}
		c.replies--
	}
	return c.Conn.Write(p)
}

type downloadReadCounter struct {
	net.Conn
	reads *atomic.Int32
	first <-chan struct{}
}

func (c downloadReadCounter) Write(p []byte) (int, error) {
	if len(p) >= 5 && p[4] == 5 { // SSH_FXP_READ
		if c.reads.Add(1) == 1 && c.first != nil {
			<-c.first
		}
	}
	return c.Conn.Write(p)
}

func TestDownloadLostSubsystem(t *testing.T) {
	const block = 32 << 10
	for _, tc := range []struct {
		name          string
		dead, change  bool
		pause, cancel bool
		secondCut     int
		wantErr       error
	}{
		{name: "live transport"},
		{name: "resume during verification", pause: true},
		{name: "cancel during verification", pause: true, cancel: true, wantErr: ErrCanceled},
		{name: "lost transport", dead: true, wantErr: sftp.ErrSSHFxConnectionLost},
		{name: "lost during verification", secondCut: 2, wantErr: sftp.ErrSSHFxConnectionLost},
		{name: "lost after verification", secondCut: 6, wantErr: sftp.ErrSSHFxConnectionLost},
		{name: "changed prefix", change: true, wantErr: ErrResumeMismatch},
	} {
		run := func(t *testing.T) {
			dir := t.TempDir()
			_, data := randomFile(t, 12*block+17)
			path := filepath.Join(dir, "file")
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			modTime := sourceModTime(t, path)
			var opens, reads atomic.Int32
			var first chan struct{}
			if tc.pause {
				first = make(chan struct{})
			}
			w := NewWorker(func() (Remote, error) {
				n := opens.Add(1)
				if n > 3 {
					return nil, errors.New("too many opens")
				}
				if n == 2 && tc.change {
					altered := bytes.Clone(data)
					altered[0] ^= 1
					if err := os.WriteFile(path, altered, 0600); err != nil {
						return nil, err
					}
					if err := os.Chtimes(path, modTime, modTime); err != nil {
						return nil, err
					}
				}
				a, b := net.Pipe()
				if n == 1 {
					b = &cutDownload{Conn: b, replies: 4}
				} else if n == 2 {
					a = downloadReadCounter{a, &reads, first}
					if tc.secondCut > 0 {
						b = &cutDownload{Conn: b, replies: tc.secondCut}
					}
				}
				srv, err := sftp.NewServer(b, sftp.WithServerWorkingDirectory(dir), sftp.ReadOnly())
				if err != nil {
					return nil, err
				}
				go func() { defer srv.Close(); _ = srv.Serve() }()
				client, err := sftp.NewClientPipe(a, a)
				if err != nil {
					a.Close()
					return nil, err
				}
				if n == 2 && tc.secondCut > 0 {
					// The next request can arrive before the asynchronous
					// Wait watcher has marked the second subsystem dead.
					r := remote{Client: client, liveness: &remoteLiveness{}}
					return WithLiveness(r, func() bool { return true }), nil
				}
				r, err := openedRemote(context.Background(), client, nil, nil)
				return WithLiveness(r, func() bool { return !tc.dead }), err
			}, nil)
			defer w.Close()
			target := filepath.Join(t.TempDir(), "saved")
			id, ok := w.QueueDownload("file", target, false, ExistingReplace)
			if !ok {
				t.Fatal("download not queued")
			}
			if tc.pause {
				synctest.Wait() // first prefix read in flight
				paused := w.Pause(id)
				close(first)
				synctest.Wait()
				if got := reads.Load(); !paused || got != 1 {
					t.Errorf("paused=%v, issued %d reads, want only the in-flight read", paused, got)
				}
				if tc.cancel {
					if !w.CancelTransfer(id) {
						t.Fatal("cancel refused")
					}
				} else if !w.Resume(id) {
					t.Fatal("resume refused")
				}
			}
			result := resultWithin(t, w, 5*time.Second)
			if tc.wantErr != nil {
				if !errors.Is(result.Err, tc.wantErr) {
					t.Fatalf("got %v, want %v", result.Err, tc.wantErr)
				}
				if tc.secondCut != 0 && errors.Is(result.Err, ErrResumeMismatch) {
					t.Fatalf("lost channel reported as a corrupt partial: %v", result.Err)
				}
				requireExists(t, target, false)
				partial, err := os.ReadFile(localPartialPath(target))
				if err != nil || !bytes.Equal(partial, data[:max(4, tc.secondCut)*block]) {
					t.Fatalf("partial %d bytes, err %v", len(partial), err)
				}
			} else {
				if result.Err != nil || result.Resumed != 4*block || result.Bytes != int64(len(data)) {
					t.Fatalf("download bytes=%d resumed=%d err=%v", result.Bytes, result.Resumed, result.Err)
				}
				got, err := os.ReadFile(target)
				if err != nil || !bytes.Equal(got, data) {
					t.Fatalf("downloaded %d bytes, err %v", len(got), err)
				}
				requireExists(t, localPartialPath(target), false)
				// 12 full blocks (including the verified prefix), the tail and EOF.
				// WriteTo would have issued speculative reads beyond EOF again.
				if got := reads.Load(); got != 14 {
					t.Fatalf("recovery sent %d read requests, want 14", got)
				}
			}
			wantOpens := int32(2)
			if tc.dead {
				wantOpens = 1
			}
			if got := opens.Load(); got != wantOpens {
				t.Fatalf("opened %d subsystems, want %d", got, wantOpens)
			}
			if tc.secondCut > 0 {
				next := filepath.Join(t.TempDir(), "next")
				if !w.Download("file", next) {
					t.Fatal("next download not queued")
				}
				if result := resultWithin(t, w, 5*time.Second); result.Err != nil {
					t.Fatalf("next download failed: %v", result.Err)
				}
				if got, err := os.ReadFile(next); err != nil || !bytes.Equal(got, data) || opens.Load() != 3 {
					t.Fatalf("next download: %d bytes, %v, %d opens", len(got), err, opens.Load())
				}
			}
		}
		t.Run(tc.name, func(t *testing.T) {
			if tc.pause {
				synctest.Test(t, run)
			} else {
				run(t)
			}
		})
	}
}
