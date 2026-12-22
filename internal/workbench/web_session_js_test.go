//go:build js && wasm

package workbench

import (
	"testing"

	"motty/internal/shellkind"
	"motty/internal/websession"
)

func TestWebShellNotifiesOnReceiveAndWatchHandoff(t *testing.T) {
	notified := 0
	shell := newWebShell(nil, 1, shellkind.POSIX, func() { notified++ })

	shell.receive([]byte("prompt> "))
	if notified != 1 {
		t.Fatalf("notified after receive = %d, want 1", notified)
	}

	watched := 0
	shell.WatchOutput(func() { watched++ })
	if watched != 1 {
		t.Fatalf("watched with pending output = %d, want 1", watched)
	}

	shell.receive([]byte("tab-completion"))
	if notified != 1 || watched != 2 {
		t.Fatalf("after watched receive: notified=%d watched=%d, want 1 and 2", notified, watched)
	}

	// Unwatching with buffered output still waiting should wake notify.
	shell.WatchOutput(nil)
	if notified != 2 {
		t.Fatalf("notified after unwatch with pending output = %d, want 2", notified)
	}

	got := string(shell.Drain(nil))
	if got != "prompt> tab-completion" {
		t.Fatalf("drained = %q, want %q", got, "prompt> tab-completion")
	}

	shell.receive([]byte("next"))
	if notified != 3 || watched != 2 {
		t.Fatalf("after unwatched receive: notified=%d watched=%d, want 3 and 2", notified, watched)
	}
}

func TestWebShellNotifiesOnFinish(t *testing.T) {
	notified := 0
	doneClosedWhenNotified := false
	var shell *webShell
	shell = newWebShell(nil, 2, shellkind.POSIX, func() {
		notified++
		select {
		case <-shell.Done():
			doneClosedWhenNotified = true
		default:
		}
	})

	shell.finish(&websession.WireError{Message: "closed"})
	if notified != 1 {
		t.Fatalf("notified after finish = %d, want 1", notified)
	}
	if !doneClosedWhenNotified {
		t.Fatal("Done channel was not closed before notify ran")
	}
}
