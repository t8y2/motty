package workbench

import (
	"sync"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/internal/desktop"
)

type desktopNotesRecorder struct {
	*followingDesktop
	mu     sync.Mutex
	wheels []desktop.Wheel
	keys   []desktop.KeyEvent
}

func (r *desktopNotesRecorder) SendWheel(_, _ int, wheel desktop.Wheel, _ desktop.Buttons) error {
	r.mu.Lock()
	r.wheels = append(r.wheels, wheel)
	r.mu.Unlock()
	return nil
}

func (r *desktopNotesRecorder) SendKey(event desktop.KeyEvent) error {
	r.mu.Lock()
	r.keys = append(r.keys, event)
	r.mu.Unlock()
	return nil
}

func (r *desktopNotesRecorder) takeWheels() []desktop.Wheel {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.wheels
	r.wheels = nil
	return out
}

func (r *desktopNotesRecorder) takeKeys() []desktop.KeyEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.keys
	r.keys = nil
	return out
}

// desktopNotesState opens a live remote desktop with two notes in the library.
func desktopNotesState(t *testing.T) (*State, *desktopNotesRecorder, *Session, gfx.Size) {
	t.Helper()
	state := newTestState(t, testOptions(t))
	state.hosts[0].Protocol = protocolRDP
	openHost(state)
	session := &state.sessions[0]
	session.term.live = true
	remote := &desktopNotesRecorder{followingDesktop: newFollowingDesktop(800, 600, false)}
	session.desk = newDesktopView(remote, false)
	state.notes.list = []savedNote{
		{ID: "note-one", Title: "First note", Body: "First body", Pinned: true},
		{ID: "note-two", Title: "Second note", Body: "Second body", Pinned: true},
	}
	size := gfx.Size{Width: 1400, Height: 900}
	state.Resize(size)
	return state, remote, session, size
}

func desktopNotesDriver(t *testing.T, state *State, size gfx.Size) *app.Driver {
	t.Helper()
	driver, err := app.NewDriver(state.WindowConfig(app.Config{
		Title: "desktop-notes", Width: int(size.Width), Height: int(size.Height),
		Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key, OnShortcut: state.Shortcut,
		OnScroll: state.Scroll, OnResize: state.Resize, OnFullscreen: state.SetWindowFullscreen,
		TextInput: func(context app.TextInputContext) *app.TextInput {
			if context.Terminal {
				return state.TerminalInput(context)
			}
			return nil
		},
	}), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(driver.Close)
	state.SetFullscreenControl(driver.SetFullscreen)
	return driver
}

func snapshotHitCount(driver *app.Driver, id gfx.ID) int {
	count := 0
	for _, hit := range driver.Snapshot().Hits {
		if hit.ID == id {
			count++
		}
	}
	return count
}

func rectsOverlap(a, b gfx.Rect) bool {
	return a.X < b.X+b.Width && b.X < a.X+a.Width && a.Y < b.Y+b.Height && b.Y < a.Y+a.Height
}

// TestDesktopInfoBarNotesToggleOpensNotesSidebar: a remote desktop tab has the
// notes toggle in its info bar, the panel opens beside the picture and shrinks
// it, and both the toggle and the panel's close button close it again without
// leaving a second toggle in a rail.
func TestDesktopInfoBarNotesToggleOpensNotesSidebar(t *testing.T) {
	state, _, session, size := desktopNotesState(t)
	driver := desktopNotesDriver(t, state, size)
	desktopID := hitTerminalList.At(int(session.ID))
	before := hitOf(t, driver, desktopID)
	if state.noteSidebarVisible() {
		t.Fatal("notes sidebar should start closed")
	}
	if got := snapshotHitCount(driver, hitNotesPanel); got != 1 {
		t.Fatalf("notes toggles painted before opening = %d, want 1", got)
	}
	if _, ok := hitByIDInSnapshot(driver.Snapshot(), hitNoteSearch); ok {
		t.Fatal("notes panel painted while closed")
	}

	toggle := hitOf(t, driver, hitNotesPanel)
	if err := driver.Click(toggle.Bounds.X+toggle.Bounds.Width/2, toggle.Bounds.Y+toggle.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if !state.notesPanelOpen() || !state.noteSidebarVisible() {
		t.Fatalf("notes panel did not open from the desktop info bar (open=%v visible=%v)", state.notesPanelOpen(), state.noteSidebarVisible())
	}
	if got := snapshotHitCount(driver, hitNotesPanel); got != 1 {
		t.Fatalf("notes toggles painted while open = %d, want 1", got)
	}
	hitOf(t, driver, hitNoteSearch)
	after := hitOf(t, driver, desktopID)
	if after.Bounds.Width >= before.Bounds.Width {
		t.Fatalf("desktop picture width = %v after opening notes, want smaller than %v", after.Bounds.Width, before.Bounds.Width)
	}
	panel := state.noteSidebarState().bounds
	if panel.Width <= 0 || panel.Height <= 0 {
		t.Fatalf("notes panel has no bounds: %+v", panel)
	}
	if rectsOverlap(after.Bounds, panel) {
		t.Fatalf("desktop picture %+v overlaps notes panel %+v", after.Bounds, panel)
	}

	toggle = hitOf(t, driver, hitNotesPanel)
	if err := driver.Click(toggle.Bounds.X+toggle.Bounds.Width/2, toggle.Bounds.Y+toggle.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if state.notesPanelOpen() {
		t.Fatal("notes panel stayed open after clicking the toggle")
	}
	if _, ok := hitByIDInSnapshot(driver.Snapshot(), hitNoteSearch); ok {
		t.Fatal("notes panel painted after closing")
	}
	if restored := hitOf(t, driver, desktopID); restored.Bounds.Width != before.Bounds.Width {
		t.Fatalf("desktop picture width = %v after closing notes, want %v", restored.Bounds.Width, before.Bounds.Width)
	}

	toggle = hitOf(t, driver, hitNotesPanel)
	if err := driver.Click(toggle.Bounds.X+toggle.Bounds.Width/2, toggle.Bounds.Y+toggle.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	closeHit := hitOf(t, driver, hitNoteSideClose)
	if err := driver.Click(closeHit.Bounds.X+closeHit.Bounds.Width/2, closeHit.Bounds.Y+closeHit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if state.notesPanelOpen() {
		t.Fatal("notes panel stayed open after clicking its close button")
	}
}

// TestDesktopNotesSidebarKeepsFocusAndWheelOffDesktop: while the notes panel
// sits beside a remote desktop, its tree rows and preview keep the keyboard for
// themselves, leftover wheels inside the panel do not reach the remote, and the
// picture takes both back when clicked.
func TestDesktopNotesSidebarKeepsFocusAndWheelOffDesktop(t *testing.T) {
	state, remote, session, size := desktopNotesState(t)
	driver := desktopNotesDriver(t, state, size)
	desktopID := hitTerminalList.At(int(session.ID))

	toggle := hitOf(t, driver, hitNotesPanel)
	if err := driver.Click(toggle.Bounds.X+toggle.Bounds.Width/2, toggle.Bounds.Y+toggle.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	picture := hitOf(t, driver, desktopID)

	// Positive control: the wheel over the exposed picture reaches the remote.
	remote.takeWheels()
	if err := driver.Scroll(gfx.ScrollEvent{
		X: picture.Bounds.X + picture.Bounds.Width - 30, Y: picture.Bounds.Y + 30,
		DeltaY: 120, Viewport: size,
	}); err != nil {
		t.Fatal(err)
	}
	if got := remote.takeWheels(); len(got) == 0 {
		t.Fatal("positive control failed: wheel over the desktop picture did not reach the remote")
	}

	panel := state.noteSidebarState().bounds
	search := hitOf(t, driver, hitNoteSearch)
	list := hitOf(t, driver, hitNoteListScroll)
	spots := []struct {
		name string
		x, y float32
	}{
		{"panel header", panel.X + 40, panel.Y + 14},
		{"search field", search.Bounds.X + 20, search.Bounds.Y + search.Bounds.Height/2},
		{"empty list space", list.Bounds.X + 20, list.Bounds.Y + list.Bounds.Height - 8},
	}
	for _, spot := range spots {
		remote.takeWheels()
		if err := driver.Scroll(gfx.ScrollEvent{X: spot.x, Y: spot.y, DeltaY: 120, Viewport: size}); err != nil {
			t.Fatal(err)
		}
		if got := remote.takeWheels(); len(got) != 0 {
			t.Errorf("wheel over %s leaked to the remote desktop: %v", spot.name, got)
		}
	}

	// Put the keyboard on the remote, then click a notes tree row.
	if err := driver.Click(picture.Bounds.X+picture.Bounds.Width/2, picture.Bounds.Y+picture.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if got := driver.Snapshot().Focused; got != desktopID {
		t.Fatalf("focus after clicking the picture = %v, want the desktop %v", got, desktopID)
	}
	content := &state.noteSidebarState().content
	if len(content.view.treeScratch.rows) < 2 {
		t.Fatalf("notes tree has %d rows, want 2", len(content.view.treeScratch.rows))
	}
	row0 := content.page.tree.RowID(0)
	row1 := content.page.tree.RowID(1)
	rowHit := hitOf(t, driver, row0)
	if err := driver.Click(rowHit.Bounds.X+30, rowHit.Bounds.Y+rowHit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if got := driver.Snapshot().Focused; got != row0 {
		t.Fatalf("focus after clicking the first note row = %v, want %v", got, row0)
	}
	remote.takeKeys()
	if err := driver.Key(gfx.KeyDown, 0); err != nil {
		t.Fatal(err)
	}
	if keys := remote.takeKeys(); len(keys) != 0 {
		t.Fatalf("Down after clicking the notes row leaked to the remote desktop: %+v", keys)
	}
	if got := driver.Snapshot().Focused; got != row1 {
		t.Fatalf("focus after Down = %v, want the next note row %v", got, row1)
	}
	if content.selected == "" {
		t.Fatal("clicking the note row did not select a note")
	}

	preview := hitOf(t, driver, hitNotePreviewText)
	if err := driver.Click(preview.Bounds.X+20, preview.Bounds.Y+20); err != nil {
		t.Fatal(err)
	}
	if got := driver.Snapshot().Focused; got != hitNotePreviewText {
		t.Fatalf("focus after clicking the note preview = %v, want %v", got, hitNotePreviewText)
	}
	remote.takeKeys()
	if err := driver.Key(gfx.KeyDown, 0); err != nil {
		t.Fatal(err)
	}
	if keys := remote.takeKeys(); len(keys) != 0 {
		t.Fatalf("key press in the note preview leaked to the remote desktop: %+v", keys)
	}

	// Clicking the picture takes focus and typing back to the remote.
	picture = hitOf(t, driver, desktopID)
	if err := driver.Click(picture.Bounds.X+picture.Bounds.Width/2, picture.Bounds.Y+picture.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if got := driver.Snapshot().Focused; got != desktopID {
		t.Fatalf("focus after clicking the picture again = %v, want the desktop %v", got, desktopID)
	}
	remote.takeKeys()
	if err := driver.Key(gfx.KeyDown, 0); err != nil {
		t.Fatal(err)
	}
	if keys := remote.takeKeys(); len(keys) == 0 {
		t.Fatal("a key press after clicking the picture did not reach the remote desktop")
	}
}

// TestDesktopNotesSidebarHiddenInFullscreen: a fullscreen desktop owns the whole
// window, so an open notes panel stops being declared and routed while it is
// fullscreen and returns when the window leaves fullscreen.
func TestDesktopNotesSidebarHiddenInFullscreen(t *testing.T) {
	state, _, _, size := desktopNotesState(t)
	driver := desktopNotesDriver(t, state, size)
	toggle := hitOf(t, driver, hitNotesPanel)
	if err := driver.Click(toggle.Bounds.X+toggle.Bounds.Width/2, toggle.Bounds.Y+toggle.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if !state.noteSidebarVisible() {
		t.Fatal("notes sidebar did not open before entering fullscreen")
	}
	fullscreen := hitOf(t, driver, hitDesktopFullscreen)
	if err := driver.Click(fullscreen.Bounds.X+fullscreen.Bounds.Width/2, fullscreen.Bounds.Y+fullscreen.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if state.fullscreenDesktop() == nil {
		t.Fatal("desktop did not enter fullscreen")
	}
	if state.noteSidebarVisible() {
		t.Fatal("notes sidebar is still routable over a fullscreen desktop")
	}
	if _, ok := hitByIDInSnapshot(driver.Snapshot(), hitNoteSearch); ok {
		t.Fatal("notes sidebar was painted over the fullscreen desktop")
	}
	state.SetWindowFullscreen(false)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if !state.noteSidebarVisible() {
		t.Fatal("notes sidebar did not return after leaving fullscreen")
	}
	hitOf(t, driver, hitNoteSearch)
}
