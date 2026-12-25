package workbench

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vivaui/viva/app"
)

// openDetachedLocalDocument opens a local file in the standalone document
// window every editor opens by default and returns that window.
func openDetachedLocalDocument(t *testing.T, state *State, host *remoteWindowHost, name, content string, want int) *remoteNativeWindow {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	view := (*sftpView)(nil)
	for index := range state.sessions {
		if state.sessions[index].files != nil && state.sessions[index].files.localOnly {
			view = state.sessions[index].files
			break
		}
	}
	if view == nil {
		_, session := addConnectedTestSession(t, state, 251, "local", "127.0.0.1")
		session.files = &sftpView{local: true, localOnly: true}
		view = session.files
	}
	state.openFileWindow(view, path, true)
	host.until(t, func() bool {
		state.pumpFileWindows()
		return state.fileWindows.window != nil && len(state.fileWindows.order) == want
	})
	for index := len(host.windows) - 1; index >= 0; index-- {
		if !host.windows[index].done && host.windows[index].config.OnCloseRequest != nil {
			return host.windows[index]
		}
	}
	t.Fatal("detached document window not found")
	return nil
}

func makeDocumentDirty(doc *fileDocument) {
	doc.editor.MoveTo(doc.editor.RuneCount(), false)
	doc.editor.Insert("!")
	if !doc.dirty() {
		panic("test document did not become dirty")
	}
}

// discardDocument simulates the confirmation dialog's discard action.
func discardDocument(doc *fileDocument) {
	doc.closeAllowed()
}

// cancelDocumentClose simulates the confirmation dialog's cancel action.
func cancelDocumentClose(doc *fileDocument) {
	cancel := doc.closeCanceled
	if doc.confirm == "close" {
		doc.closeCanceled = nil
	}
	doc.confirm = ""
	doc.confirmCloseAfter = false
	doc.allowClose = nil
	doc.afterClosed = nil
	doc.closeAfter = false
	if cancel != nil {
		cancel()
	}
}

// TestDetachedDocumentWindowKeepsDocumentUntilClosed covers the window's close
// button: a clean document must stay in the still-open window until Viva
// destroys the native window and reports OnClosed. Disposing it inside
// OnCloseRequest left the close path's last frame with no active document,
// text input or accessibility controls.
func TestDetachedDocumentWindowKeepsDocumentUntilClosed(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, _ := newModuleWindowTestState(t, application)
		openMainWindowForTest(t, state, application)
		window := openDetachedLocalDocument(t, state, host, "hello.txt", "hello motty", 1)
		doc := state.fileWindows.activeDocument()
		if doc == nil {
			t.Fatal("missing active document")
		}

		allowed := 0
		window.config.OnCloseRequest(func() {
			allowed++
			if state.fileWindows.activeDocument() != doc || doc.closed {
				t.Fatalf("document was disposed before the native close: active=%v closed=%t", state.fileWindows.activeDocument() == doc, doc.closed)
			}
			if len(state.fileWindows.order) != 1 || state.fileWindows.documents[doc.cacheKey] != doc {
				t.Fatalf("document left the open window before it closed: order=%d inMap=%v", len(state.fileWindows.order), state.fileWindows.documents[doc.cacheKey] == doc)
			}
			if state.fileWindows.textInput(app.TextInputContext{ID: hitDocumentInput}) == nil {
				t.Fatal("native text input disappeared before the native window closed")
			}
			window.Close()
		})
		if allowed != 1 {
			t.Fatalf("native close allowed %d times, want 1", allowed)
		}
		if !window.done {
			t.Fatal("native document window was not closed")
		}
		if !doc.closed || state.fileWindows.window != nil || len(state.fileWindows.documents) != 0 || len(state.fileWindows.order) != 0 {
			t.Fatalf("document window state outlived close: closed=%t window=%v docs=%d order=%d", doc.closed, state.fileWindows.window != nil, len(state.fileWindows.documents), len(state.fileWindows.order))
		}
		if len(host.windows) == 0 || host.windows[0].done {
			t.Fatal("closing the document window closed the main window")
		}
	})
}

// TestDetachedDocumentWindowDiscardSurvivesCancel checks that confirming one
// dirty document and cancelling another leaves both documents open until the
// window actually closes.
func TestDetachedDocumentWindowDiscardSurvivesCancel(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, _ := newModuleWindowTestState(t, application)
		openMainWindowForTest(t, state, application)
		window := openDetachedLocalDocument(t, state, host, "one.txt", "one", 1)
		openDetachedLocalDocument(t, state, host, "two.txt", "two", 2)
		if len(state.fileWindows.order) != 2 {
			t.Fatalf("open documents = %d, want 2", len(state.fileWindows.order))
		}
		first := state.fileWindows.tabDocument(0)
		second := state.fileWindows.tabDocument(1)
		makeDocumentDirty(first)
		makeDocumentDirty(second)

		allowed := false
		window.config.OnCloseRequest(func() { allowed = true })
		if first.confirm != "close" || state.fileWindows.activeDocument() != first {
			t.Fatalf("first dirty document was not asked first: confirm=%q active=%v", first.confirm, state.fileWindows.activeDocument() == first)
		}
		discardDocument(first)
		if second.confirm != "close" || state.fileWindows.activeDocument() != second {
			t.Fatalf("second dirty document was not asked next: confirm=%q active=%v", second.confirm, state.fileWindows.activeDocument() == second)
		}
		if first.closed || state.fileWindows.documents[first.cacheKey] != first || len(state.fileWindows.order) != 2 {
			t.Fatalf("first document left before the window closed: closed=%t inMap=%v order=%d", first.closed, state.fileWindows.documents[first.cacheKey] == first, len(state.fileWindows.order))
		}
		if first.confirm != "" || first.allowClose != nil {
			t.Fatalf("discarded document kept its close confirmation: confirm=%q allow=%v", first.confirm, first.allowClose != nil)
		}
		cancelDocumentClose(second)
		if allowed || first.closed || second.closed || len(state.fileWindows.order) != 2 || state.fileWindows.window == nil {
			t.Fatalf("cancelling the second document closed the window or a document: allowed=%t closed=%t/%t order=%d window=%v", allowed, first.closed, second.closed, len(state.fileWindows.order), state.fileWindows.window != nil)
		}
		if first.dirty() != true || second.dirty() != true {
			t.Fatal("cancelling the close discarded document edits")
		}

		window.config.OnCloseRequest(func() {
			allowed = true
			if first.closed || second.closed || state.fileWindows.documents[first.cacheKey] != first || state.fileWindows.documents[second.cacheKey] != second {
				t.Fatal("documents were disposed before the window closed")
			}
			window.Close()
		})
		discardDocument(first)
		if second.confirm != "close" {
			t.Fatalf("second document was not asked after the first was discarded: confirm=%q", second.confirm)
		}
		discardDocument(second)
		if !allowed || !window.done {
			t.Fatalf("window close allowed=%t done=%t, want both true", allowed, window.done)
		}
		if !first.closed || !second.closed || state.fileWindows.window != nil || len(state.fileWindows.documents) != 0 || len(state.fileWindows.order) != 0 {
			t.Fatalf("documents outlived close: closed=%t/%t window=%v docs=%d order=%d", first.closed, second.closed, state.fileWindows.window != nil, len(state.fileWindows.documents), len(state.fileWindows.order))
		}
		if len(host.windows) == 0 || host.windows[0].done {
			t.Fatal("closing the document window closed the main window")
		}
	})
}

// TestDetachedDocumentWindowSaveCloseClearsPendingClose checks that a document
// saved while the window is closing is no longer close-pending once its close
// is allowed. Otherwise cancelling a later document's confirmation leaves the
// saved document able to close the whole window (and discard the other dirty
// document without confirmation) on its next reload.
func TestDetachedDocumentWindowSaveCloseClearsPendingClose(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, _ := newModuleWindowTestState(t, application)
		openMainWindowForTest(t, state, application)
		window := openDetachedLocalDocument(t, state, host, "one.txt", "one", 1)
		openDetachedLocalDocument(t, state, host, "two.txt", "two", 2)
		first := state.fileWindows.tabDocument(0)
		second := state.fileWindows.tabDocument(1)
		makeDocumentDirty(first)
		makeDocumentDirty(second)

		window.config.OnCloseRequest(func() {})
		if first.confirm != "close" || state.fileWindows.activeDocument() != first {
			t.Fatalf("first dirty document was not asked first: confirm=%q active=%v", first.confirm, state.fileWindows.activeDocument() == first)
		}
		// "Save and close" on the first document, as the confirmation button does.
		first.saveDirect(true)
		host.until(t, func() bool {
			state.pumpFileWindows()
			return !first.busy && second.confirm == "close"
		})
		if first.closeAfter || first.closePending() {
			t.Fatalf("saved document kept a pending close: closeAfter=%t pending=%t", first.closeAfter, first.closePending())
		}
		if second.confirm != "close" || state.fileWindows.activeDocument() != second {
			t.Fatalf("second dirty document was not asked next: confirm=%q active=%v", second.confirm, state.fileWindows.activeDocument() == second)
		}

		// Cancel the second confirmation, then reload the saved document: the
		// window and the still-dirty second document must stay open.
		cancelDocumentClose(second)
		if first.closed || second.closed || state.fileWindows.window == nil {
			t.Fatalf("cancelling the second confirmation closed a document or window: closed=%t/%t window=%v", first.closed, second.closed, state.fileWindows.window != nil)
		}
		first.reload()
		host.until(t, func() bool {
			state.pumpFileWindows()
			return !first.busy
		})
		if first.closed || second.closed || state.fileWindows.window == nil || state.fileWindows.documents[second.cacheKey] != second || len(state.fileWindows.order) != 2 {
			t.Fatalf("reloading the saved document closed the window or discarded another document: closed=%t/%t window=%v order=%d", first.closed, second.closed, state.fileWindows.window != nil, len(state.fileWindows.order))
		}
	})
}
