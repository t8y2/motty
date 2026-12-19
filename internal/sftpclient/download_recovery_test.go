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
}

func (c downloadReadCounter) Write(p []byte) (int, error) {
	if len(p) >= 5 && p[4] == 5 { // SSH_FXP_READ
		c.reads.Add(1)
	}
	return c.Conn.Write(p)
}

func TestDownloadLostSubsystem(t *testing.T) {
	const block = 32 << 10
	for _, tc := range []struct {
		name         string
		dead, change bool
		secondCut    int
		wantErr      error
	}{
		{name: "live transport"},
		{name: "lost transport", dead: true, wantErr: sftp.ErrSSHFxConnectionLost},
		{name: "lost during verification", secondCut: 2, wantErr: sftp.ErrSSHFxConnectionLost},
		{name: "lost after verification", secondCut: 4, wantErr: sftp.ErrSSHFxConnectionLost},
		{name: "changed prefix", change: true, wantErr: ErrResumeMismatch},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			_, data := randomFile(t, 12*block+17)
			path := filepath.Join(dir, "file")
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			modTime := sourceModTime(t, path)
			var opens, reads atomic.Int32
			w := NewWorker(func() (Remote, error) {
				n := opens.Add(1)
				if n > 2 {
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
				} else {
					a = downloadReadCounter{a, &reads}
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
				r, err := openedRemote(context.Background(), client, nil, nil)
				return WithLiveness(r, func() bool { return !tc.dead }), err
			}, nil)
			defer w.Close()
			target := filepath.Join(t.TempDir(), "saved")
			if !w.Download("file", target) {
				t.Fatal("download not queued")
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
				if err != nil || !bytes.Equal(partial, data[:4*block]) {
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
		})
	}
}
