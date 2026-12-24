package workbench

import (
	"fmt"
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
)

// TestNotesSidebarPreviewKeepsScrollAcrossModal verifies that opening and
// closing a main-window modal (such as the multiline paste review triggered
// when pasting a copied code block with a trailing newline) preserves the
// notes sidebar preview's scroll position instead of jumping back to the top.
func TestNotesSidebarPreviewKeepsScrollAcrossModal(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.options.SetClipboardText = func(string) error { return nil }
	openHost(state)
	session := &state.sessions[0]
	session.term.live = true
	session.term.shell = &fakeShell{done: make(chan struct{})}

	var body strings.Builder
	for i := 1; i <= 40; i++ {
		fmt.Fprintf(&body, "## Step %d\n\nSome explanatory text for step %d.\n\n```sh\necho step-%d\n```\n\n", i, i, i)
	}
	hostTag := encodeNoteHost(noteHost{CatalogID: session.host.CatalogID})
	state.notes.list = []savedNote{
		{ID: "note-long", Title: "Long Runbook", Body: body.String(), Tags: []string{hostTag}},
	}

	size := gfx.Size{Width: 1400, Height: 900}
	state.Resize(size)
	driver := desktopNotesDriver(t, state, size)

	n := openDesktopNotesSidebar(t, state, driver)
	selectSidebarRow(t, state, driver, n, 0)
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}

	// Scroll down into the middle of the preview.
	px := n.previewBounds.X + n.previewBounds.Width/2
	py := n.previewBounds.Y + n.previewBounds.Height/2
	for i := 0; i < 6; i++ {
		if err := driver.Scroll(gfx.ScrollEvent{X: px, Y: py, DeltaY: 120, Viewport: size}); err != nil {
			t.Fatal(err)
		}
	}
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	afterScroll := n.previewScroll
	if afterScroll <= 100 {
		t.Fatalf("expected preview to scroll down, got %v", afterScroll)
	}

	// Click a visible copy-code button.
	var copyHit gfx.Hit
	found := false
	for _, h := range driver.Snapshot().Hits {
		if _, ok := h.ID.In(hitNoteCodeCopies); ok {
			copyHit = h
			found = true
			break
		}
	}
	if !found {
		t.Fatal("no visible copy-code hit found")
	}
	clickSidebarHit(t, driver, copyHit)

	// Open multiline paste review (triggered by trailing newline from copied code).
	if !state.reviewTerminalPaste(session, "echo step-6 && id\n") {
		t.Fatal("reviewTerminalPaste returned false")
	}
	// Force paints while the modal is open so noteSidebarVisible() is false
	// and Viva drops the preview scroll area's state.
	if err := driver.Move(10, 10); err != nil {
		t.Fatal(err)
	}
	if err := driver.Move(20, 20); err != nil {
		t.Fatal(err)
	}
	if state.noteSidebarVisible() {
		t.Fatal("expected notes sidebar to be hidden while modalPasteReview is open")
	}

	// Dismiss the modal and repaint.
	if err := driver.Key(gfx.KeyEscape, 0); err != nil {
		t.Fatal(err)
	}
	if err := driver.Move(30, 30); err != nil {
		t.Fatal(err)
	}
	if !state.noteSidebarVisible() {
		t.Fatal("expected notes sidebar to be visible again after modal closed")
	}
	if n.previewScroll < afterScroll-1 {
		t.Fatalf("preview scroll jumped after modal closed: got %v, want %v", n.previewScroll, afterScroll)
	}
	if got := n.page.previewArea.ScrollState().Offset; got < afterScroll-1 {
		t.Fatalf("preview scroll state offset jumped after modal closed: got %v, want %v", got, afterScroll)
	}
}
