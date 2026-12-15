package sshconn

import (
	"sync"
	"testing"
	"time"
)

// shareNotifier counts the status changes a shared Conn reports.
type shareNotifier struct {
	mu    sync.Mutex
	count int
}

func (notifier *shareNotifier) notify() {
	notifier.mu.Lock()
	notifier.count++
	notifier.mu.Unlock()
}

func (notifier *shareNotifier) seen() int {
	notifier.mu.Lock()
	defer notifier.mu.Unlock()
	return notifier.count
}

func waitFor(t *testing.T, description string, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ready() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", description)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// share is Share, with the share let go when the test ends: a connection lives
// until every tab on it has, and the test server waits for it to end.
func share(t *testing.T, conn *Conn, notify func()) *Conn {
	t.Helper()
	child, err := conn.Share(notify)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(child.Close)
	return child
}

func openSharedShell(t *testing.T, conn *Conn) *shellWatcher {
	t.Helper()
	return openShell(t, &harness{t: t, conn: conn}, 80, 24)
}
