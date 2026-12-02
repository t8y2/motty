//go:build darwin || windows || linux

package workbench

import (
	"fmt"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
)

// A window full of documents reads them through one SSH channel. The server
// bounds the sessions one connection may carry (OpenSSH's MaxSessions), and a
// subsystem per document ran into that bound while the document limit was still
// far away.
func TestDocumentWindowReadsThroughOneSharedSubsystem(t *testing.T) {
	host := &documentTestHost{}
	app.UseApplicationRunner(func(start func(app.Host) error) error { return start(host) })
	t.Cleanup(func() { host.Quit(); app.UseApplicationRunner(nil) })
	if err := app.RunApplication(func(application *app.Application) error {
		state, session, fake, remote := openTestSFTP(t)
		state.options.OpenContentWindow = application.OpenContentWindow
		remote.files["/home/test/other.txt"] = []byte("other\n")
		remote.entries["/home/test"] = append(remote.entries["/home/test"],
			workbenchFileInfo{name: "other.txt", size: 6, mode: 0o644, when: time.Unix(1_700_000_300, 0)})
		until := func(what string, done func() bool) {
			t.Helper()
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) {
				state.Wake()
				if done() {
					return
				}
				time.Sleep(time.Millisecond)
			}
			t.Fatalf("%s did not settle", what)
		}
		ready := func() bool {
			if len(state.fileWindows.order) != 3 {
				return false
			}
			for _, key := range state.fileWindows.order {
				if document := state.fileWindows.documents[key]; document == nil || !document.ready {
					return false
				}
			}
			return true
		}
		for _, path := range []string{"/home/test/notes.txt", "/home/test/docs/guide.md", "/home/test/other.txt"} {
			state.openFileWindow(session.files, path, false)
		}
		until("three documents", ready)
		// One subsystem for the panel's listing, one for all three documents.
		fake.mu.Lock()
		opens := fake.sftpOpens
		fake.mu.Unlock()
		if opens != 2 {
			t.Fatalf("three documents opened %d subsystems, want the panel's one and theirs", opens)
		}
		// Closing every document gives the subsystem back.
		for len(state.fileWindows.order) > 0 {
			state.fileWindows.closeTab(0)
			state.Wake()
		}
		until("the shared subsystem to close", func() bool {
			remote.mu.Lock()
			defer remote.mu.Unlock()
			return remote.closed
		})
		// The next document opens a subsystem of its own again.
		state.openFileWindow(session.files, "/home/test/notes.txt", false)
		until("the next document", func() bool {
			document := state.fileWindows.documents[sessionIDKey(session.ID, "/home/test/notes.txt")]
			return document != nil && document.ready
		})
		fake.mu.Lock()
		opens = fake.sftpOpens
		fake.mu.Unlock()
		if opens != 3 {
			t.Fatalf("a document after the pool emptied opened %d subsystems, want 3", opens)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// sessionIDKey names the document a file opens as: the session and location
// pair openFileWindow files it under.
func sessionIDKey(session uint32, location string) string {
	return fmt.Sprintf("%d:false:%s", session, location)
}
