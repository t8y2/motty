//go:build darwin || windows || linux

package workbench

import (
	"errors"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/text"
	"motty/internal/filecontent"
)

func openMainDocumentTabWindow(t *testing.T, state *State, width, height int) *headless.Session {
	t.Helper()
	var nativeInput app.TextInput
	view, err := headless.Open(state.WindowConfig(app.Config{
		Width: width, Height: height, Tree: Tree(),
		Paint: state.Paint, OnResize: state.Resize, OnPointer: state.Pointer,
		OnKey: state.Key, OnShortcut: state.Shortcut, OnScroll: state.Scroll,
		TextInput: func(context app.TextInputContext) *app.TextInput {
			if input := state.DocumentTabInput(context); input != nil {
				return input
			}
			if input := state.SFTPTabInput(context); input != nil {
				return input
			}
			if input := state.AIPanelInput(context); input != nil {
				return input
			}
			editor := state.EditorFor(context.ID)
			if editor == nil {
				return nil
			}
			nativeInput = app.TextInput{Editor: editor, NavigationKeys: context.NavigationKeys}
			return &nativeInput
		},
	}), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { view.Close() })
	if err := view.Resize(width, height); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	return view
}

func findHitInView(view *headless.Session, id gfx.ID) (gfx.Hit, bool) {
	return findHitInSnapshot(view.Snapshot(), id)
}

func snapshotShowsFocusRing(snapshot app.Snapshot, id gfx.ID, color gfx.Color) bool {
	hit, ok := findHitInSnapshot(snapshot, id)
	if !ok {
		return false
	}
	margin := min(hit.Bounds.Width, hit.Bounds.Height) / 2
	area := gfx.Rect{
		X: hit.Bounds.X - margin, Y: hit.Bounds.Y - margin,
		Width: hit.Bounds.Width + margin*2, Height: hit.Bounds.Height + margin*2,
	}
	for _, primitive := range snapshot.Primitives {
		if primitive.Color != color {
			continue
		}
		if primitive.Kind == app.TrianglePrimitive {
			// A rounded ring is drawn as triangles, which carry their
			// vertices in Points and leave Bounds empty.
			for _, point := range primitive.Points {
				if point.X >= area.X && point.X <= area.Right() && point.Y >= area.Y && point.Y <= area.Bottom() {
					return true
				}
			}
			continue
		}
		bounds := primitive.Bounds
		if bounds.X < area.Right() && bounds.Right() > area.X &&
			bounds.Y < area.Bottom() && bounds.Bottom() > area.Y {
			return true
		}
	}
	return false
}

func findHitInSnapshot(snapshot app.Snapshot, id gfx.ID) (gfx.Hit, bool) {
	for _, hit := range snapshot.Hits {
		if hit.ID == id {
			return hit, true
		}
	}
	return gfx.Hit{}, false
}

func addPopupDocument(t *testing.T, state *State, key, name, location, source string) *fileDocument {
	t.Helper()
	d := &fileDocument{
		owner:    state,
		cacheKey: key,
		name:     name,
		location: location,
		source:   "local",
		local:    true,
	}
	decoded, err := filecontent.Decode([]byte(source), "", 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	d.setText(decoded, nil)
	if state.fileWindows.documents == nil {
		state.fileWindows.documents = make(map[string]*fileDocument)
	}
	state.fileWindows.documents[key] = d
	state.fileWindows.pending = key
	if err := state.fileWindows.present(d); err != nil {
		t.Fatal(err)
	}
	return d
}

func withDocumentTestHost(t *testing.T, run func(state *State)) {
	t.Helper()
	host := &documentTestHost{}
	app.UseApplicationRunner(func(start func(app.Host) error) error { return start(host) })
	t.Cleanup(func() {
		host.Quit()
		app.UseApplicationRunner(nil)
	})
	if err := app.RunApplication(func(application *app.Application) error {
		options := freshOptions(t)
		options.Invalidate = func() {}
		options.OpenContentWindow = application.OpenContentWindow
		state := New(options)
		defer state.Close()
		run(state)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestMoveActiveDocumentToMainTabMovesOnlyActiveAndPreservesState(t *testing.T) {
	withDocumentTestHost(t, func(state *State) {

		docA := addPopupDocument(t, state, "doc-a", "a.go", "/work/a.go", "package main\n")
		docB := addPopupDocument(t, state, "doc-b", "b.yaml", "/work/b.yaml", "host: localhost\n")
		state.fileWindows.activate(docA.cacheKey)

		// Make unsaved edits and selection on docA before moving it to a main-window tab.
		docA.editor.MoveTo(docA.editor.RuneCount(), false)
		docA.editor.Insert("func main() {}\n")
		docA.editor.SetSelection(text.Range{Start: 8, End: 12})
		wantText := docA.editor.String()
		wantSel := docA.editor.Selection()

		// Paint the shared popup window and verify the top-right move-to-tab button exists.
		var canvas gfx.Canvas
		state.fileWindows.paint(&canvas, gfx.Size{Width: 900, Height: 620})
		var moveHit gfx.Hit
		for _, hit := range canvas.Hits() {
			if hit.ID == hitDocumentMoveToTab {
				moveHit = hit
				break
			}
		}
		if moveHit.Bounds.Width <= 0 {
			t.Fatal("missing top-right move-to-tab button in file editor popup")
		}
		if moveHit.Bounds.X < 800 || moveHit.Bounds.Y > 120 {
			t.Fatalf("move-to-tab button %+v is not in the top-right corner", moveHit.Bounds)
		}

		// Click move-to-tab on docA: only docA moves; docB stays in the popup window.
		docA.click(hitDocumentMoveToTab)
		if !docA.inMainTab || docA.closed {
			t.Fatalf("docA did not move to main tab: inMainTab=%v closed=%v", docA.inMainTab, docA.closed)
		}
		if docB.inMainTab || docB.closed {
			t.Fatalf("docB should remain in popup: inMainTab=%v closed=%v", docB.inMainTab, docB.closed)
		}
		if state.activeSection != sectionDocument || state.activeDocumentTabWindow() != docA {
			t.Fatalf("main window did not activate docA tab: section=%d active=%v", state.activeSection, state.activeDocumentTabWindow())
		}
		if len(state.fileWindows.order) != 1 || state.fileWindows.activeDocument() != docB {
			t.Fatalf("popup should still hold docB active: order=%v active=%v", state.fileWindows.order, state.fileWindows.activeDocument())
		}
		if state.fileWindows.window == nil {
			t.Fatal("popup window should stay open while docB remains in it")
		}
		if docA.editor.String() != wantText || docA.editor.Selection() != wantSel || !docA.editor.CanUndo() || !docA.dirty() {
			t.Fatalf("moving docA lost buffer/selection/undo/dirty state")
		}
		if got := state.documentTabTitle(docA); got != "* a.go" {
			t.Fatalf("dirty tab title = %q, want %q", got, "* a.go")
		}

		// Closing the standalone popup window disposes docB but must NOT dispose docked docA.
		state.fileWindows.window.Close()
		if !docB.closed {
			t.Fatal("closing popup window did not close remaining popup docB")
		}
		if docA.closed || !docA.inMainTab || state.fileWindows.documents[docA.cacheKey] != docA {
			t.Fatal("closing popup window disturbed docked main-window docA")
		}
	})
}

func TestDocumentTabEditsPopOutAndRestoresStandaloneWindow(t *testing.T) {
	withDocumentTestHost(t, func(state *State) {

		doc := addPopupDocument(t, state, "doc-main", "main.go", "/work/main.go", "package main\n")
		state.moveDocumentToTab(doc)
		if state.fileWindows.window != nil {
			t.Fatal("popup window should close after moving its last document to a main tab")
		}

		view := openMainDocumentTabWindow(t, state, 1000, 720)
		// Verify the main-window tab exists and the top-right pop-out button is visible.
		if _, ok := findHitInView(view, documentTabID(doc.tabID)); !ok {
			t.Fatal("missing document tab in main window tab bar")
		}
		popOut, ok := findHitInView(view, hitDocumentPopOut)
		if !ok {
			t.Fatal("missing top-right pop-out button in docked document tab")
		}
		if popOut.Bounds.X < 900 || popOut.Bounds.Y > 120 {
			t.Fatalf("pop-out button %+v is not in the top-right corner", popOut.Bounds)
		}

		// Click inside the editor and type: edits should land directly in doc.editor.
		editorHit, ok := findHitInView(view, hitDocumentInput)
		if !ok {
			t.Fatal("missing code editor hit inside docked document tab")
		}
		if err := view.Click(editorHit.Bounds.X+30, editorHit.Bounds.Y+16); err != nil {
			t.Fatal(err)
		}
		if err := view.Type("// edited in tab\n"); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(doc.editor.String(), "// edited in tab") {
			t.Fatalf("typing inside main-window document tab did not edit document: %q", doc.editor.String())
		}
		editedText := doc.editor.String()

		// Click pop-out: document returns to standalone popup window with all edits intact.
		if err := view.Click(popOut.Bounds.X+popOut.Bounds.Width/2, popOut.Bounds.Y+popOut.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
		if doc.inMainTab || len(state.documentTabs) != 0 {
			t.Fatalf("document did not detach from main window tabs: inMainTab=%v tabs=%d", doc.inMainTab, len(state.documentTabs))
		}
		if state.activeSection == sectionDocument {
			t.Fatal("main window stayed on sectionDocument after popping out last document tab")
		}
		if state.fileWindows.window == nil || state.fileWindows.activeDocument() != doc {
			t.Fatalf("pop-out did not present doc in standalone window: window=%v active=%v", state.fileWindows.window, state.fileWindows.activeDocument())
		}
		if doc.editor.String() != editedText || !doc.editor.CanUndo() {
			t.Fatal("popping out lost edits or undo history")
		}
	})
}

func TestNoteDocumentMovesBetweenPopupAndMainTab(t *testing.T) {
	withDocumentTestHost(t, func(state *State) {

		state.notes.list = append(state.notes.list, savedNote{
			ID:    "note-1",
			Title: "Runbook",
			Body:  "# Steps\n1. Check logs\n",
		})
		state.openNoteWindow("note-1")
		doc := state.fileWindows.documents["note:note-1"]
		if doc == nil || doc.note == nil {
			t.Fatal("note window did not open")
		}

		// Verify move-to-tab button appears in the note popup window.
		var canvas gfx.Canvas
		state.fileWindows.paint(&canvas, gfx.Size{Width: 900, Height: 620})
		foundMove := false
		for _, hit := range canvas.Hits() {
			if hit.ID == hitDocumentMoveToTab {
				foundMove = true
				break
			}
		}
		if !foundMove {
			t.Fatal("missing move-to-tab button in note popup window")
		}

		// Move note to main-window tab.
		doc.click(hitDocumentMoveToTab)
		if !doc.inMainTab || state.activeDocumentTabWindow() != doc {
			t.Fatalf("note did not move to main-window tab: inMainTab=%v active=%v", doc.inMainTab, state.activeDocumentTabWindow())
		}

		// Re-opening the same note activates the docked tab instead of opening a duplicate.
		state.setActiveSection(sectionHosts)
		state.openNoteWindow("note-1")
		if state.activeSection != sectionDocument || state.activeDocumentTabWindow() != doc {
			t.Fatal("re-opening a docked note did not activate its main-window tab")
		}

		view := openMainDocumentTabWindow(t, state, 1000, 720)
		popOut, ok := findHitInView(view, hitDocumentPopOut)
		if !ok {
			t.Fatal("missing top-right pop-out button in docked note tab")
		}

		// Pop the note back out into a standalone window.
		if err := view.Click(popOut.Bounds.X+popOut.Bounds.Width/2, popOut.Bounds.Y+popOut.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
		if doc.inMainTab || state.fileWindows.activeDocument() != doc {
			t.Fatalf("note did not pop back out cleanly: inMainTab=%v active=%v", doc.inMainTab, state.fileWindows.activeDocument())
		}
	})
}

func TestDocumentTabDirtyCloseConfirmAndVerticalTabs(t *testing.T) {
	withDocumentTestHost(t, func(state *State) {

		doc := addPopupDocument(t, state, "doc-dirty", "config.yaml", "/etc/config.yaml", "port: 80\n")
		doc.editor.Insert("host: 0.0.0.0\n")
		state.moveDocumentToTab(doc)

		// Vertical tab mode shows the document title in the window bar and counts it in top tabs.
		state.tabOrientation = tabsVertical
		if got := state.windowBarTitle(); got != "* config.yaml" {
			t.Fatalf("vertical tab windowBarTitle = %q, want %q", got, "* config.yaml")
		}
		if state.fileTabCount() < 1 {
			t.Fatalf("fileTabCount = %d, want >= 1", state.fileTabCount())
		}

		// ConfirmDocumentClose must intercept exit when a docked document tab is dirty.
		allowed := false
		if !state.ConfirmDocumentClose(func() { allowed = true }) {
			t.Fatal("ConfirmDocumentClose ignored dirty docked document tab")
		}
		if doc.confirm != "close" || allowed {
			t.Fatalf("expected close confirmation on dirty docked tab: confirm=%q allowed=%v", doc.confirm, allowed)
		}

		// Discarding closes and disposes the tab cleanly and allows exit to proceed.
		doc.click(hitDocumentDiscard)
		if !doc.closed || len(state.documentTabs) != 0 || !allowed {
			t.Fatalf("discarding dirty docked tab did not clean up: closed=%v tabs=%d allowed=%v", doc.closed, len(state.documentTabs), allowed)
		}
	})
}

func TestPopOutFailureRollsBackPopupStateCompletely(t *testing.T) {
	withDocumentTestHost(t, func(state *State) {
		openWindow := state.options.OpenContentWindow
		docA := addPopupDocument(t, state, "doc-a", "a.go", "/work/a.go", "package main\n")
		state.moveDocumentToTab(docA)
		if state.fileWindows.window != nil || len(state.fileWindows.order) != 0 {
			t.Fatalf("expected empty popup state after moving last doc: window=%v order=%v", state.fileWindows.window, state.fileWindows.order)
		}

		// Force OpenContentWindow to fail during pop-out.
		state.options.OpenContentWindow = func(app.Config, *gfx.Canvas) (*app.ContentWindow, error) {
			return nil, errors.New("window creation failed")
		}
		state.popOutDocumentTab(docA)
		if !docA.inMainTab || docA.window != nil || state.activeDocumentTabWindow() != docA {
			t.Fatalf("failed pop-out did not restore main-window tab: inMainTab=%v window=%v active=%v",
				docA.inMainTab, docA.window, state.activeDocumentTabWindow())
		}
		if len(state.fileWindows.order) != 0 || state.fileWindows.active != "" || state.fileWindows.pending != "" {
			t.Fatalf("failed pop-out leaked popup manager state: order=%v active=%q pending=%q",
				state.fileWindows.order, state.fileWindows.active, state.fileWindows.pending)
		}

		// Subsequent popup open and close must leave the docked main-window document intact.
		state.options.OpenContentWindow = openWindow
		docB := addPopupDocument(t, state, "doc-b", "b.go", "/work/b.go", "package b\n")
		if len(state.fileWindows.order) != 1 || state.fileWindows.order[0] != docB.cacheKey {
			t.Fatalf("popup order after opening docB = %v, want [%s]", state.fileWindows.order, docB.cacheKey)
		}
		state.fileWindows.window.Close()
		if !docB.closed {
			t.Fatal("closing popup did not close docB")
		}
		if docA.closed || !docA.inMainTab || state.activeDocumentTabWindow() != docA || state.fileWindows.documents[docA.cacheKey] != docA {
			t.Fatalf("closing a later popup closed or detached docked docA: closed=%v inMainTab=%v active=%v",
				docA.closed, docA.inMainTab, state.activeDocumentTabWindow())
		}
	})
}

func TestMovingLastVisiblePopupDocKeepsPendingSlowLoadAlive(t *testing.T) {
	withDocumentTestHost(t, func(state *State) {
		docA := addPopupDocument(t, state, "doc-a", "a.go", "/work/a.go", "package main\n")

		// Register a slow-loading document that has not yet entered fileWindows.order.
		slow := &fileDocument{
			owner:    state,
			cacheKey: "doc-slow",
			name:     "slow.yaml",
			location: "/work/slow.yaml",
			source:   "remote",
			local:    false,
		}
		state.fileWindows.documents[slow.cacheKey] = slow
		state.fileWindows.pending = slow.cacheKey

		// Move the only visible popup document into a main-window tab.
		state.moveDocumentToTab(docA)
		if !docA.inMainTab || state.fileWindows.window != nil {
			t.Fatalf("docA did not move or popup did not close: inMainTab=%v window=%v", docA.inMainTab, state.fileWindows.window)
		}
		if slow.closed || state.fileWindows.documents[slow.cacheKey] != slow || state.fileWindows.pending != slow.cacheKey {
			t.Fatalf("moving last visible popup doc discarded slow-loading doc: closed=%v present=%v pending=%q",
				slow.closed, state.fileWindows.documents[slow.cacheKey] == slow, state.fileWindows.pending)
		}

		// When the slow load completes, it presents normally in a fresh popup without disturbing docA.
		state.postFileEvent(decodeFileEvent(slow, []byte("name: slow\n"), nil))
		state.Wake()
		if state.fileWindows.window == nil || state.fileWindows.activeDocument() != slow {
			t.Fatalf("slow-loading doc did not open once loaded: window=%v active=%v",
				state.fileWindows.window, state.fileWindows.activeDocument())
		}
		if !docA.inMainTab || state.activeDocumentTabWindow() != docA {
			t.Fatal("slow-loading doc completing disturbed docked docA")
		}
	})
}

func TestDocumentMoveAndPopOutButtonsAreKeyboardAccessible(t *testing.T) {
	withDocumentTestHost(t, func(state *State) {
		doc := addPopupDocument(t, state, "doc-kbd", "kbd.go", "/work/kbd.go", "package main\n")

		// 1. In the standalone popup window, Tab reaches hitDocumentMoveToTab and Enter moves doc to a main tab.
		popupCfg := state.fileWindows.config()
		popupCfg.Width, popupCfg.Height = 900, 620
		popupView, err := headless.Open(popupCfg, nil, headless.Options{Scale: 1})
		if err != nil {
			t.Fatal(err)
		}
		defer popupView.Close()
		if err := popupView.Rest(); err != nil {
			t.Fatal(err)
		}
		if _, ok := findHitInView(popupView, hitDocumentMoveToTab); !ok {
			t.Fatal("missing move-to-tab button in popup")
		}
		reached := false
		for range 40 {
			if popupView.Snapshot().Focused == hitDocumentMoveToTab {
				reached = true
				break
			}
			if err := popupView.Driver().Key(gfx.KeyTab, 0); err != nil {
				t.Fatal(err)
			}
		}
		if !reached {
			t.Fatalf("Tab navigation did not reach move-to-tab button (focused=%v)", popupView.Snapshot().Focused)
		}
		if !snapshotShowsFocusRing(popupView.Snapshot(), hitDocumentMoveToTab, withAlpha(state.pal.focus, 0.5)) {
			t.Fatal("move-to-tab button has no visible keyboard focus ring")
		}
		if err := popupView.Driver().Key(gfx.KeyEnter, 0); err != nil {
			t.Fatal(err)
		}
		if !doc.inMainTab || state.activeDocumentTabWindow() != doc {
			t.Fatalf("pressing Enter on move-to-tab did not move doc into main tab: inMainTab=%v active=%v",
				doc.inMainTab, state.activeDocumentTabWindow())
		}

		// 2. In the main window tab, Tab reaches hitDocumentPopOut and Space pops doc back to a popup window.
		mainView := openMainDocumentTabWindow(t, state, 1000, 720)
		if _, ok := findHitInView(mainView, hitDocumentPopOut); !ok {
			t.Fatal("missing pop-out button in docked document tab")
		}
		reached = false
		for range 80 {
			if mainView.Snapshot().Focused == hitDocumentPopOut {
				reached = true
				break
			}
			if err := mainView.Driver().Key(gfx.KeyTab, 0); err != nil {
				t.Fatal(err)
			}
		}
		if !reached {
			t.Fatalf("Tab navigation did not reach pop-out button (focused=%v)", mainView.Snapshot().Focused)
		}
		if !snapshotShowsFocusRing(mainView.Snapshot(), hitDocumentPopOut, withAlpha(state.pal.focus, 0.5)) {
			t.Fatal("pop-out button has no visible keyboard focus ring")
		}
		if err := mainView.Driver().Key(gfx.KeySpace, 0); err != nil {
			t.Fatal(err)
		}
		if doc.inMainTab || state.fileWindows.activeDocument() != doc {
			t.Fatalf("pressing Space on pop-out did not restore doc to popup window: inMainTab=%v active=%v",
				doc.inMainTab, state.fileWindows.activeDocument())
		}
	})
}

type delayedCloseDocumentHost struct {
	windows       []*delayedCloseDocumentWindow
	pendingClosed []func()
}

type delayedCloseDocumentWindow struct {
	host   *delayedCloseDocumentHost
	config app.Config
	closed func()
	done   bool
}

func (w *delayedCloseDocumentWindow) Close() {
	if w.done {
		return
	}
	w.done = true
	w.host.pendingClosed = append(w.host.pendingClosed, func() {
		if w.config.OnClosed != nil {
			w.config.OnClosed()
		}
		if w.closed != nil {
			w.closed()
		}
	})
}

func (w *delayedCloseDocumentWindow) Hide() {}
func (w *delayedCloseDocumentWindow) Show() {}
func (w *delayedCloseDocumentWindow) Frame() (gfx.Rect, bool) {
	return gfx.Rect{Width: float32(w.config.Width), Height: float32(w.config.Height)}, true
}

func (h *delayedCloseDocumentHost) OpenWindow(config app.Config, _ *gfx.Canvas, closed func()) (app.WindowControl, error) {
	w := &delayedCloseDocumentWindow{host: h, config: config, closed: closed}
	h.windows = append(h.windows, w)
	return w, nil
}

func (h *delayedCloseDocumentHost) AddStatusItem(app.StatusItemConfig) (app.StatusItemControl, error) {
	return nil, errors.New("not used")
}

func (h *delayedCloseDocumentHost) SetDockBadge(string) {}
func (h *delayedCloseDocumentHost) SetProgress(float32) {}
func (h *delayedCloseDocumentHost) Quit() {
	for _, w := range h.windows {
		w.Close()
	}
	h.flushClosed()
}
func (h *delayedCloseDocumentHost) Post(fn func()) {
	if fn != nil {
		fn()
	}
}

func (h *delayedCloseDocumentHost) flushClosed() {
	for len(h.pendingClosed) > 0 {
		fn := h.pendingClosed[0]
		h.pendingClosed = h.pendingClosed[1:]
		fn()
	}
}

func TestDelayedOldWindowClosedDoesNotDisposeReopenedPendingDocument(t *testing.T) {
	host := &delayedCloseDocumentHost{}
	app.UseApplicationRunner(func(start func(app.Host) error) error { return start(host) })
	t.Cleanup(func() {
		host.Quit()
		app.UseApplicationRunner(nil)
	})
	if err := app.RunApplication(func(application *app.Application) error {
		options := freshOptions(t)
		options.Invalidate = func() {}
		options.OpenContentWindow = application.OpenContentWindow
		state := New(options)
		defer state.Close()

		docA := addPopupDocument(t, state, "doc-a", "a.go", "/work/a.go", "package main\n")
		firstEpoch := state.fileWindows.windowEpoch
		if firstEpoch == 0 {
			t.Fatal("expected non-zero epoch for first popup window")
		}

		// Register a pending slow-loading document before moving the only visible doc.
		slow := &fileDocument{
			owner:    state,
			cacheKey: "doc-slow",
			name:     "slow.yaml",
			location: "/work/slow.yaml",
			source:   "remote",
			local:    false,
		}
		state.fileWindows.documents[slow.cacheKey] = slow
		state.fileWindows.pending = slow.cacheKey

		// Moving docA closes the first popup window, whose OnClosed stays queued (as on macOS).
		state.moveDocumentToTab(docA)
		if len(host.pendingClosed) != 1 {
			t.Fatalf("expected 1 queued OnClosed callback after detaching docA, got %d", len(host.pendingClosed))
		}

		// The pending document finishes loading and opens a new popup window before the queued close runs.
		state.postFileEvent(decodeFileEvent(slow, []byte("name: slow\n"), nil))
		state.Wake()
		secondEpoch := state.fileWindows.windowEpoch
		if state.fileWindows.window == nil || state.fileWindows.activeDocument() != slow {
			t.Fatalf("pending doc did not open new popup window: window=%v active=%v",
				state.fileWindows.window, state.fileWindows.activeDocument())
		}
		if secondEpoch <= firstEpoch {
			t.Fatalf("popup window epoch was reused: first=%d second=%d", firstEpoch, secondEpoch)
		}

		// Now deliver the old window's delayed OnClosed callback: it must NOT dispose slow or clear the new window.
		host.flushClosed()
		if slow.closed || state.fileWindows.window == nil || state.fileWindows.activeDocument() != slow || state.fileWindows.windowEpoch != secondEpoch {
			t.Fatalf("stale OnClosed disturbed reopened popup: closed=%v window=%v active=%v epoch=%d want=%d",
				slow.closed, state.fileWindows.window, state.fileWindows.activeDocument(), state.fileWindows.windowEpoch, secondEpoch)
		}
		if docA.closed || !docA.inMainTab || state.activeDocumentTabWindow() != docA {
			t.Fatalf("stale OnClosed disturbed docked docA: closed=%v inMainTab=%v active=%v",
				docA.closed, docA.inMainTab, state.activeDocumentTabWindow())
		}

		// Closing the second window still closes slow cleanly while keeping docked docA intact.
		state.fileWindows.window.Close()
		host.flushClosed()
		if !slow.closed || state.fileWindows.window != nil {
			t.Fatalf("closing second popup did not dispose slow: closed=%v window=%v", slow.closed, state.fileWindows.window)
		}
		if docA.closed || !docA.inMainTab || state.activeDocumentTabWindow() != docA {
			t.Fatalf("closing second popup disturbed docked docA: closed=%v inMainTab=%v active=%v",
				docA.closed, docA.inMainTab, state.activeDocumentTabWindow())
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestClosePendingDuringAsyncSaveBlocksPopOutAndMove(t *testing.T) {
	withDocumentTestHost(t, func(state *State) {
		// 1. Main-window tab awaiting close during an async save must not pop out into a standalone window.
		docA := addPopupDocument(t, state, "doc-a", "a.go", "/work/a.go", "package main\n")
		docA.editor.Insert("// unsaved\n")
		state.moveDocumentToTab(docA)

		// While close confirmation is open, pop-out is blocked.
		state.requestCloseDocumentTab(docA)
		if docA.confirm != "close" || !docA.closePending() {
			t.Fatalf("expected close confirmation pending: confirm=%q closePending=%v", docA.confirm, docA.closePending())
		}
		state.popOutDocumentTab(docA)
		if !docA.inMainTab || len(state.fileWindows.order) != 0 || state.fileWindows.active != "" {
			t.Fatalf("pop-out succeeded while close confirmation was pending: inMainTab=%v order=%v active=%q",
				docA.inMainTab, state.fileWindows.order, state.fileWindows.active)
		}

		// Transition into an in-flight async save awaiting close (simulating Save & Close before completion).
		docA.confirm = ""
		docA.busy = true
		docA.saveInFlight = true
		docA.pending = docA.editor.String()
		docA.closeAfter = true

		view := openMainDocumentTabWindow(t, state, 1000, 720)
		popOut, ok := findHitInView(view, hitDocumentPopOut)
		if !ok {
			t.Fatal("missing pop-out button hit while close-pending")
		}
		if !popOut.Disabled {
			t.Fatal("pop-out button should be disabled while close is pending")
		}

		docA.click(hitDocumentPopOut)
		state.popOutDocumentTab(docA)
		if !docA.inMainTab || len(state.documentTabs) != 1 || state.fileWindows.window != nil ||
			len(state.fileWindows.order) != 0 || state.fileWindows.active != "" {
			t.Fatalf("pop-out succeeded during async save close: inMainTab=%v tabs=%d window=%v order=%v active=%q",
				docA.inMainTab, len(state.documentTabs), state.fileWindows.window, state.fileWindows.order, state.fileWindows.active)
		}

		// Completing the async save removes the main-window tab cleanly with no stale popup state.
		state.postFileEvent(fileDocumentEvent{document: docA, data: []byte(docA.pending), saved: true})
		state.Wake()
		if !docA.closed || docA.inMainTab || len(state.documentTabs) != 0 ||
			len(state.fileWindows.order) != 0 || state.fileWindows.active != "" || state.fileWindows.window != nil {
			t.Fatalf("async save close left stale state: closed=%v inMainTab=%v tabs=%d order=%v active=%q window=%v",
				docA.closed, docA.inMainTab, len(state.documentTabs), state.fileWindows.order, state.fileWindows.active, state.fileWindows.window)
		}

		// 2. Popup document awaiting close during an async save must not move into a main-window tab,
		//    and becomes movable again if the save fails and cancels the pending close.
		docB := addPopupDocument(t, state, "doc-b", "b.go", "/work/b.go", "package b\n")
		docB.editor.Insert("// edit\n")
		docB.busy = true
		docB.saveInFlight = true
		docB.pending = docB.editor.String()
		state.fileWindows.closeActiveTab()
		if !docB.closePending() {
			t.Fatal("expected popup docB to have close pending while busy")
		}
		docB.click(hitDocumentMoveToTab)
		state.moveDocumentToTab(docB)
		if docB.inMainTab || len(state.documentTabs) != 0 || state.fileWindows.activeDocument() != docB {
			t.Fatalf("move-to-tab succeeded while popup doc close was pending: inMainTab=%v tabs=%d active=%v",
				docB.inMainTab, len(state.documentTabs), state.fileWindows.activeDocument())
		}

		// If the async save fails, close is canceled and moving to a main-window tab works again.
		state.postFileEvent(fileDocumentEvent{document: docB, err: errors.New("save failed"), saved: true})
		state.Wake()
		if docB.closed || docB.closePending() {
			t.Fatalf("failed save did not cancel pending close: closed=%v closePending=%v", docB.closed, docB.closePending())
		}
		state.moveDocumentToTab(docB)
		if !docB.inMainTab || state.activeDocumentTabWindow() != docB {
			t.Fatalf("move-to-tab did not work after failed save canceled close: inMainTab=%v active=%v",
				docB.inMainTab, state.activeDocumentTabWindow())
		}
	})
}
