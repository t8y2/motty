//go:build darwin || windows || linux

package main

import (
	"errors"
	"slices"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

type fakeToggleWindow struct {
	name      string
	hidden    bool
	minimized bool
	closed    bool
	shows     int
	hides     int
	log       *[]string
}

func (w *fakeToggleWindow) Show() {
	if w.closed {
		return
	}
	w.hidden = false
	w.minimized = false
	w.shows++
	if w.log != nil {
		*w.log = append(*w.log, "show:"+w.name)
	}
}

func (w *fakeToggleWindow) Hide() {
	if w.closed {
		return
	}
	w.hidden = true
	w.hides++
	if w.log != nil {
		*w.log = append(*w.log, "hide:"+w.name)
	}
}

func (w *fakeToggleWindow) Hidden() bool    { return w.hidden }
func (w *fakeToggleWindow) Minimized() bool { return w.minimized }
func (w *fakeToggleWindow) Closed() bool    { return w.closed }

func TestGlobalToggleShowsAndHidesSingleWindow(t *testing.T) {
	var events []string
	w := &fakeToggleWindow{name: "main", log: &events}
	toggle := newGlobalToggle(nil, nil)
	entry := toggle.Add(w)
	toggle.Activate(entry)

	// Focused & visible -> hides.
	toggle.Toggle()
	if !w.hidden || w.hides != 1 || w.shows != 0 {
		t.Fatalf("after first toggle: hidden=%v hides=%d shows=%d", w.hidden, w.hides, w.shows)
	}

	// Hidden -> shows & raises.
	toggle.Toggle()
	if w.hidden || w.shows != 1 {
		t.Fatalf("after second toggle: hidden=%v shows=%d", w.hidden, w.shows)
	}

	// Visible on screen, but behind another application (unfocused) -> shows & focuses instead of hiding.
	toggle.Deactivate(entry)
	toggle.Toggle()
	if w.hidden || w.shows != 2 || w.hides != 1 {
		t.Fatalf("unfocused visible window should be raised, not hidden: hidden=%v shows=%d hides=%d", w.hidden, w.shows, w.hides)
	}

	// Minimized -> shows & restores.
	toggle.Activate(entry)
	w.minimized = true
	toggle.Toggle()
	if w.hidden || w.minimized || w.shows != 3 || w.hides != 1 {
		t.Fatalf("minimized window should be restored: hidden=%v minimized=%v shows=%d hides=%d", w.hidden, w.minimized, w.shows, w.hides)
	}
}

func TestGlobalToggleMultiWindowHidesAllAndRestoresActiveLast(t *testing.T) {
	var events []string
	w1 := &fakeToggleWindow{name: "w1", log: &events}
	w2 := &fakeToggleWindow{name: "w2", log: &events}
	toggle := newGlobalToggle(nil, nil)
	toggle.Add(w1)
	e2 := toggle.Add(w2)
	toggle.Activate(e2)

	// Press once while w2 is active: hides both visible windows.
	toggle.Toggle()
	if !w1.hidden || !w2.hidden {
		t.Fatalf("expected both windows hidden, got w1=%v w2=%v", w1.hidden, w2.hidden)
	}

	// Press again: restores w1 first, then w2 last so w2 takes foreground focus.
	events = nil
	toggle.Toggle()
	want := []string{"show:w1", "show:w2"}
	if !slices.Equal(events, want) {
		t.Fatalf("restore order = %v, want %v", events, want)
	}

	// Hide again, close w2, then restore: only w1 is shown.
	toggle.Activate(e2)
	toggle.Toggle()
	w2.closed = true
	toggle.Remove(e2)
	events = nil
	toggle.Toggle()
	if !slices.Equal(events, []string{"show:w1"}) {
		t.Fatalf("restore after closing active window = %v, want [show:w1]", events)
	}
}

func TestGlobalToggleReplaceKeepsPreviousOnErrorAndUnbindsCleanly(t *testing.T) {
	stopped := map[string]int{}
	failKey := ""
	unbinds := 0

	toggle := newGlobalToggle(nil, func() { unbinds++ })
	toggle.register = func(s app.GlobalShortcut, _ func()) (func(), error) {
		if s.Key == failKey {
			return nil, errors.New("already taken")
		}
		key := s.Key
		return func() { stopped[key]++ }, nil
	}

	a := app.GlobalShortcut{Modifiers: gfx.ModifierControl | gfx.ModifierAlt, Key: "A"}
	b := app.GlobalShortcut{Modifiers: gfx.ModifierControl | gfx.ModifierAlt, Key: "B"}
	c := app.GlobalShortcut{Modifiers: gfx.ModifierControl | gfx.ModifierAlt, Key: "C"}

	if err := toggle.Set(a, true); err != nil {
		t.Fatalf("register A: %v", err)
	}
	// Setting the same binding again is a no-op.
	if err := toggle.Set(a, true); err != nil || stopped["A"] != 0 {
		t.Fatalf("re-register same shortcut: err=%v stopped=%v", err, stopped)
	}

	// Failing replacement leaves A active.
	failKey = "B"
	if err := toggle.Set(b, true); err == nil {
		t.Fatal("expected registration error for B")
	}
	if stopped["A"] != 0 {
		t.Fatalf("failed replacement stopped previous shortcut A: %v", stopped)
	}

	// Successful replacement stops A cleanly.
	failKey = ""
	if err := toggle.Set(c, true); err != nil {
		t.Fatalf("register C: %v", err)
	}
	if stopped["A"] != 1 || stopped["C"] != 0 {
		t.Fatalf("after replacing A with C: stopped=%v", stopped)
	}

	// Unbinding stops C and notifies onUnbind.
	if err := toggle.Set(app.GlobalShortcut{}, false); err != nil {
		t.Fatalf("unbind: %v", err)
	}
	if stopped["C"] != 1 || unbinds != 1 {
		t.Fatalf("after unbind: stopped=%v unbinds=%d", stopped, unbinds)
	}

	// Close is idempotent.
	if err := toggle.Set(a, true); err != nil {
		t.Fatalf("re-register A: %v", err)
	}
	toggle.Close()
	toggle.Close()
	if stopped["A"] != 2 {
		t.Fatalf("after Close: stopped=%v", stopped)
	}
}

func TestGlobalToggleWithVivaDriver(t *testing.T) {
	driver, err := app.NewDriver(app.Config{Width: 160, Height: 100}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer driver.Close()

	posted := 0
	toggle := newGlobalToggle(func(fn func()) {
		posted++
		fn()
	}, nil)
	defer toggle.Close()

	w := &fakeToggleWindow{name: "driver"}
	entry := toggle.Add(w)
	toggle.Activate(entry)

	shortcut := app.GlobalShortcut{Modifiers: gfx.ModifierControl | gfx.ModifierAlt, Key: "SPACE"}
	if err := toggle.Set(shortcut, true); err != nil {
		t.Fatalf("Set(%+v): %v", shortcut, err)
	}

	if ok, err := driver.PressGlobalShortcut(shortcut); !ok || err != nil {
		t.Fatalf("first PressGlobalShortcut: ok=%v err=%v", ok, err)
	}
	if posted != 1 || !w.hidden {
		t.Fatalf("after first press: posted=%d hidden=%v", posted, w.hidden)
	}

	if ok, err := driver.PressGlobalShortcut(shortcut); !ok || err != nil {
		t.Fatalf("second PressGlobalShortcut: ok=%v err=%v", ok, err)
	}
	if posted != 2 || w.hidden || w.shows != 1 {
		t.Fatalf("after second press: posted=%d hidden=%v shows=%d", posted, w.hidden, w.shows)
	}

	if err := toggle.Set(app.GlobalShortcut{}, false); err != nil {
		t.Fatalf("clear shortcut: %v", err)
	}
	if ok, err := driver.PressGlobalShortcut(shortcut); ok || err != nil {
		t.Fatalf("cleared shortcut still fired: ok=%v err=%v", ok, err)
	}
}
