package workbench

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"motty/internal/desktop"
	"motty/internal/desktop/pins"
	"motty/internal/rfb"
	"motty/internal/sshconn"
)

func TestPinnedVNCRequiresServerKeyAndAllowsForgettingPin(t *testing.T) {
	store := pins.New(filepath.Join(t.TempDir(), rdpCertificatesFile))
	host := Host{Label: "Pinned VNC", Address: "127.0.0.1", Port: 5900, Protocol: protocolVNC}
	endpoint := pins.Endpoint{Protocol: pins.VNC, Address: "127.0.0.1:5900"}
	pinned := pins.Fingerprint([]byte("pinned-vnc-rsa-key"))
	if err := store.Remember(endpoint, pinned, ""); err != nil {
		t.Fatal(err)
	}

	// Pinned VNC endpoint must pass RequireServerKey=true and surface
	// ErrHostKeyChanged with Known populated so the user can forget the old pin.
	var sawRequire atomic.Bool
	done := make(chan struct{}, 4)
	conn := newDesktopConn(host, func() {
		select {
		case done <- struct{}{}:
		default:
		}
	}, func(_ context.Context, req desktopRequest) (desktop.Session, error) {
		sawRequire.Store(req.RequireServerKey)
		return nil, rfb.ErrServerKeyMissing
	}, 5*time.Second, nil, store)
	defer conn.Cancel()
	conn.startDirect()

	deadline := time.After(5 * time.Second)
	for {
		status := conn.Status()
		if status.Phase == sshconn.PhaseFailed {
			if !sawRequire.Load() {
				t.Fatal("pinned VNC endpoint did not set RequireServerKey")
			}
			if !errors.Is(status.Err, sshconn.ErrHostKeyChanged) || !errors.Is(status.Err, rfb.ErrServerKeyMissing) {
				t.Fatalf("status.Err = %v, want ErrHostKeyChanged wrapping ErrServerKeyMissing", status.Err)
			}
			if len(status.HostKey.Known) != 1 || status.HostKey.Known[0] != pinned || status.HostKey.Type != vncServerKeyType {
				t.Fatalf("status.HostKey = %+v, want known pin %q", status.HostKey, pinned)
			}
			if !canForgetServerIdentity(&Session{host: host, hostKey: status.HostKey}) {
				t.Fatalf("pinned downgrade does not allow forgetting server identity: %+v", status.HostKey)
			}
			break
		}
		select {
		case <-done:
		case <-deadline:
			t.Fatalf("timed out waiting for failure, last status: %+v", status)
		}
	}

	// After forgetting the pin, RequireServerKey must be false so non-RA2
	// servers remain reachable.
	if err := store.Forget(endpoint); err != nil {
		t.Fatal(err)
	}
	sawRequire.Store(true)
	unpinnedErr := errors.New("stop")
	conn2 := newDesktopConn(host, func() {
		select {
		case done <- struct{}{}:
		default:
		}
	}, func(_ context.Context, req desktopRequest) (desktop.Session, error) {
		sawRequire.Store(req.RequireServerKey)
		return nil, unpinnedErr
	}, 5*time.Second, nil, store)
	defer conn2.Cancel()
	conn2.startDirect()

	deadline = time.After(5 * time.Second)
	for {
		status := conn2.Status()
		if status.Phase == sshconn.PhaseFailed {
			if sawRequire.Load() {
				t.Fatal("unpinned VNC endpoint unexpectedly required RSA-AES server key")
			}
			if !errors.Is(status.Err, unpinnedErr) {
				t.Fatalf("status.Err = %v, want %v", status.Err, unpinnedErr)
			}
			break
		}
		select {
		case <-done:
		case <-deadline:
			t.Fatalf("timed out waiting for unpinned attempt, last status: %+v", status)
		}
	}
}
