package sftpclient

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/pkg/sftp"
)

// sharedFixture counts the subsystems a pool opens and keeps the last one, so a
// test can tell a lease's Close from the subsystem's.
func sharedFixture(t *testing.T) (*Shared, *int, **sftp.Client) {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	opens := 0
	var opened *sftp.Client
	shared := NewShared(func() (Remote, error) {
		opens++
		client, err := startSFTPClient(root)
		if err != nil {
			return nil, err
		}
		opened = client
		return remote{Client: client}, nil
	})
	return shared, &opens, &opened
}

// A window with many documents holds one SSH channel: every lease is the same
// subsystem until the last one is released.
func TestSharedKeepsOneSubsystemForItsLeases(t *testing.T) {
	shared, opens, opened := sharedFixture(t)
	first, err := shared.Acquire()
	if err != nil {
		t.Fatal(err)
	}
	second, err := shared.Acquire()
	if err != nil {
		t.Fatal(err)
	}
	if *opens != 1 {
		t.Fatalf("two leases opened %d subsystems, want 1", *opens)
	}
	if _, err := first.Getwd(); err != nil {
		t.Fatalf("the first lease cannot read: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := second.Getwd(); err != nil {
		t.Fatalf("closing one lease ended the shared subsystem: %v", err)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := (*opened).Getwd(); err == nil {
		t.Fatal("the last lease left the subsystem open")
	}
	third, err := shared.Acquire()
	if err != nil {
		t.Fatal(err)
	}
	if *opens != 2 {
		t.Fatalf("an empty pool opened no subsystem again: %d opens", *opens)
	}
	if err := third.Close(); err != nil {
		t.Fatal(err)
	}
}

// Close ends the subsystem at once, because the connection it belongs to is
// gone; a lease still held closes without effect and Acquire refuses new ones.
func TestSharedCloseEndsTheSubsystemForLeasesStillHeld(t *testing.T) {
	shared, _, opened := sharedFixture(t)
	lease, err := shared.Acquire()
	if err != nil {
		t.Fatal(err)
	}
	if err := shared.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := (*opened).Getwd(); err == nil {
		t.Fatal("Close left the subsystem open")
	}
	if err := lease.Close(); err != nil {
		t.Fatalf("a lease closed after Close: %v", err)
	}
	if _, err := shared.Acquire(); !errors.Is(err, ErrSharedClosed) {
		t.Fatalf("Acquire after Close = %v, want ErrSharedClosed", err)
	}
}

// A refused open is not cached: the next document tries again, as a server that
// was at its session limit a moment ago may allow one now.
func TestSharedOpensAgainAfterAFailedOpen(t *testing.T) {
	opens := 0
	root := t.TempDir()
	shared := NewShared(func() (Remote, error) {
		opens++
		if opens == 1 {
			return nil, errors.New("ssh: rejected: connect failed (\"open failed\")")
		}
		client, err := startSFTPClient(root)
		if err != nil {
			return nil, err
		}
		return remote{Client: client}, nil
	})
	if _, err := shared.Acquire(); err == nil {
		t.Fatal("a failed open was cached")
	}
	lease, err := shared.Acquire()
	if err != nil {
		t.Fatal(err)
	}
	if opens != 2 {
		t.Fatalf("opens = %d, want 2", opens)
	}
	if err := lease.Close(); err != nil {
		t.Fatal(err)
	}
}

// A backend with nothing to share keeps one subsystem per caller, as it did
// before the pool existed.
type unshareableRemote struct {
	Remote
	closes int
}

func (remote *unshareableRemote) Close() error {
	remote.closes++
	return nil
}

func TestSharedLeavesAnUnshareableBackendAlone(t *testing.T) {
	opens := 0
	shared := NewShared(func() (Remote, error) {
		opens++
		return &unshareableRemote{}, nil
	})
	first, err := shared.Acquire()
	if err != nil {
		t.Fatal(err)
	}
	second, err := shared.Acquire()
	if err != nil {
		t.Fatal(err)
	}
	if opens != 2 || first == second {
		t.Fatalf("an unshareable backend was pooled: %d opens", opens)
	}
	if err := shared.Close(); err != nil {
		t.Fatal(err)
	}
	lease := first.(*unshareableRemote)
	if lease.closes != 0 {
		t.Fatal("the pool closed a backend it did not open")
	}
}

// Documents read at the same time through the one subsystem: pkg/sftp
// multiplexes their requests, so sharing costs them nothing.
func TestSharedServesConcurrentLeases(t *testing.T) {
	shared, opens, _ := sharedFixture(t)
	var leases []Remote
	for range 3 {
		lease, err := shared.Acquire()
		if err != nil {
			t.Fatal(err)
		}
		leases = append(leases, lease)
	}
	var wg sync.WaitGroup
	errs := make(chan error, len(leases))
	for _, lease := range leases {
		wg.Add(1)
		go func(lease Remote) {
			defer wg.Done()
			for range 20 {
				file, err := lease.Open("notes.txt")
				if err != nil {
					errs <- err
					return
				}
				buffer := make([]byte, 6)
				if _, err := file.Read(buffer); err != nil {
					file.Close()
					errs <- err
					return
				}
				if err := file.Close(); err != nil {
					errs <- err
					return
				}
			}
		}(lease)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent read through the shared subsystem: %v", err)
	}
	if *opens != 1 {
		t.Fatalf("concurrent leases opened %d subsystems, want 1", *opens)
	}
	for _, lease := range leases {
		if err := lease.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
