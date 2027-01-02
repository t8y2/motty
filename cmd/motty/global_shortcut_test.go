//go:build darwin || windows || linux

package main

import (
	"errors"
	"runtime"
	"slices"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/internal/workbench"
)

func TestGlobalToggleGNOMEBinding(t *testing.T) {
	settings := "[('global-shortcut', {'description': <'Global shortcut'>, 'shortcuts': <['<Control><Alt>m']>})]"
	if chord := gnomeToggleChord(settings); chord.Char != 'm' || chord.Modifiers != gfx.ModifierControl|gfx.ModifierAlt {
		t.Fatalf("wrong binding: %+v", chord)
	}
	// GNOME spells punctuation by its X key name.
	for name, char := range map[string]byte{
		"grave":        '`',
		"minus":        '-',
		"equal":        '=',
		"bracketleft":  '[',
		"bracketright": ']',
		"backslash":    '\\',
		"semicolon":    ';',
		"apostrophe":   '\'',
		"comma":        ',',
		"period":       '.',
		"slash":        '/',
	} {
		settings := "[('global-shortcut', {'shortcuts': <['<Super>" + name + "']>})]"
		if chord := gnomeToggleChord(settings); chord.Char != char || chord.Modifiers != gfx.ModifierMeta {
			t.Errorf("%s: wrong binding: %+v", name, chord)
		}
	}
	empty := "[('global-shortcut', {'shortcuts': <@as []>}), ('other', {'shortcuts': <['<ctrl><alt>y']>})]"
	if gnomeToggleChord(empty).Valid() {
		t.Fatal("picked up another shortcut's accelerator")
	}
}

func TestGlobalTogglePortalRouting(t *testing.T) {
	toggle := newGlobalToggle(nil, nil)
	t.Setenv("DISPLAY", ":1")
	t.Setenv("WAYLAND_DISPLAY", "wayland-0")
	for _, session := range []string{"wayland", "", "x11"} {
		t.Setenv("XDG_SESSION_TYPE", session)
		want := runtime.GOOS == "linux" && session != "x11"
		if (toggle.portal() != nil) != want {
			t.Errorf("wrong portal choice for session %q", session)
		}
	}
}

type fakeToggleWindow struct {
	name      string
	hidden    bool
	minimized bool
	closed    bool
	shows     int
	hides     int
	log       *[]string
	onHide    func()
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
	if w.onHide != nil {
		w.onHide()
	}
}

func (w *fakeToggleWindow) Hidden() bool    { return w.hidden }
func (w *fakeToggleWindow) Minimized() bool { return w.minimized }
func (w *fakeToggleWindow) Closed() bool    { return w.closed }

type multiWindowToggleHost struct {
	windows []*multiWindowControl
	events  []string
}

type multiWindowControl struct {
	host   *multiWindowToggleHost
	title  string
	config app.Config
	closed func()
	hidden bool
	done   bool
}

func (w *multiWindowControl) Close() {
	if w.done {
		return
	}
	w.done = true
	if w.config.OnClosed != nil {
		w.config.OnClosed()
	}
	if w.closed != nil {
		w.closed()
	}
}

func (w *multiWindowControl) Hide() {
	if w.done {
		return
	}
	w.hidden = true
	w.host.events = append(w.host.events, "hide:"+w.title)
}

func (w *multiWindowControl) Show() {
	if w.done {
		return
	}
	w.hidden = false
	w.host.events = append(w.host.events, "show:"+w.title)
}

func (w *multiWindowControl) Frame() (gfx.Rect, bool) {
	return gfx.Rect{Width: float32(w.config.Width), Height: float32(w.config.Height)}, !w.done
}

func (w *multiWindowControl) activate() {
	if w.config.OnActivate != nil {
		w.config.OnActivate()
	}
}

func (w *multiWindowControl) deactivate() {
	if w.config.OnDeactivate != nil {
		w.config.OnDeactivate()
	}
}

func (h *multiWindowToggleHost) OpenWindow(config app.Config, _ *gfx.Canvas, closed func()) (app.WindowControl, error) {
	w := &multiWindowControl{host: h, title: config.Title, config: config, closed: closed}
	h.windows = append(h.windows, w)
	// Simulate native platforms that synchronously activate a newly shown window.
	w.activate()
	return w, nil
}

func (h *multiWindowToggleHost) AddStatusItem(app.StatusItemConfig) (app.StatusItemControl, error) {
	return nil, errors.New("not used")
}
func (h *multiWindowToggleHost) SetDockBadge(string) {}
func (h *multiWindowToggleHost) SetProgress(float32) {}
func (h *multiWindowToggleHost) Post(fn func()) {
	if fn != nil {
		fn()
	}
}
func (h *multiWindowToggleHost) Quit() {
	for _, w := range h.windows {
		w.Close()
	}
}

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

func TestGlobalTogglePreservesHiddenGroupDuringFocusChanges(t *testing.T) {
	var events []string
	first := &fakeToggleWindow{name: "first", log: &events}
	second := &fakeToggleWindow{name: "second", log: &events}
	toggle := newGlobalToggle(nil, nil)
	firstEntry := toggle.Add(first)
	secondEntry := toggle.Add(second)
	toggle.Activate(firstEntry)
	first.onHide = func() { toggle.Activate(secondEntry) }

	toggle.Toggle()
	if !first.hidden || !second.hidden {
		t.Fatal("both windows should be hidden")
	}
	// A delayed activation for a window already hidden must not change the group.
	toggle.Activate(secondEntry)
	events = nil
	toggle.Toggle()
	if want := []string{"show:second", "show:first"}; !slices.Equal(events, want) {
		t.Fatalf("restore after focus changes = %v, want %v", events, want)
	}
}

func TestGlobalToggleCoversWorkbenchAndStandaloneContentWindows(t *testing.T) {
	host := &multiWindowToggleHost{}
	app.UseApplicationRunner(func(start func(app.Host) error) error {
		return start(host)
	})
	defer app.UseApplicationRunner(nil)

	err := app.RunApplication(func(application *app.Application) error {
		locked := false
		var hotkeys *globalToggle
		hotkeys = newGlobalToggle(deliver(application), func() {
			hotkeys.ShowHidden()
		})
		defer hotkeys.Close()

		// Open a workbench window and two standalone content windows (SFTP + file editor)
		// through the Viva OpenWindow / OpenContentWindow boundaries.
		wbWin, err := hotkeys.OpenWindow(application.OpenWindow, app.Config{Title: "workbench", Width: 800, Height: 600}, nil, false)
		if err != nil {
			return err
		}
		openContent := hotkeys.WrapOpenContentWindow(application.OpenContentWindow, func() bool { return locked })
		sftpWin, err := openContent(app.Config{Title: "sftp", Width: 640, Height: 480}, nil)
		if err != nil {
			return err
		}
		editorWin, err := openContent(app.Config{Title: "editor", Width: 640, Height: 480}, nil)
		if err != nil {
			return err
		}
		wbCtrl, sftpCtrl, editorCtrl := host.windows[0], host.windows[1], host.windows[2]

		// Editor was opened last and activated synchronously -> Toggle hides ALL three windows.
		host.events = nil
		hotkeys.Toggle()
		if !wbCtrl.hidden || !sftpCtrl.hidden || !editorCtrl.hidden {
			t.Fatalf("expected all windows hidden, got wb=%v sftp=%v editor=%v", wbCtrl.hidden, sftpCtrl.hidden, editorCtrl.hidden)
		}
		// Native activation events can arrive after the hide was requested.
		sftpCtrl.activate()
		editorCtrl.activate()

		// Second press restores all three windows, focusing the standalone editor LAST.
		host.events = nil
		hotkeys.Toggle()
		wantRestore := []string{"show:workbench", "show:sftp", "show:editor"}
		if !slices.Equal(host.events, wantRestore) {
			t.Fatalf("restore order = %v, want %v", host.events, wantRestore)
		}
		editorCtrl.activate()

		// Editor loses focus to another app -> Toggle raises editor without hiding anything.
		editorCtrl.deactivate()
		host.events = nil
		hotkeys.Toggle()
		if !slices.Equal(host.events, []string{"show:editor"}) {
			t.Fatalf("unfocused editor toggle = %v, want [show:editor]", host.events)
		}
		editorCtrl.activate()

		// The last active standalone window cannot be shown while locked. The
		// shortcut must restore the workbench instead, without revealing content.
		wbWin.Hide()
		sftpWin.SetConcealed(true)
		editorWin.SetConcealed(true)
		locked = true
		editorCtrl.deactivate()
		host.events = nil
		hotkeys.Toggle()
		if !slices.Equal(host.events, []string{"show:workbench"}) || !sftpCtrl.hidden || !editorCtrl.hidden {
			t.Fatalf("locked fallback = %v (sftp hidden=%v, editor hidden=%v)", host.events, sftpCtrl.hidden, editorCtrl.hidden)
		}
		locked = false
		sftpWin.SetConcealed(false)
		editorWin.SetConcealed(false)
		editorCtrl.activate()

		// Closing the standalone editor removes it from tracking; subsequent toggles only affect workbench + SFTP.
		editorWin.Close()
		sftpCtrl.activate()
		host.events = nil
		hotkeys.Toggle()
		if !wbCtrl.hidden || !sftpCtrl.hidden {
			t.Fatalf("after closing editor, expected wb and sftp hidden: wb=%v sftp=%v", wbCtrl.hidden, sftpCtrl.hidden)
		}

		// Manually bringing back workbench (e.g. from the tray icon) unconceals SFTP so it is not stranded,
		// and keeps workbench shown last.
		host.events = nil
		wbWin.Show()
		wbCtrl.activate()
		if sftpCtrl.hidden {
			t.Fatal("standalone SFTP window remained concealed after workbench was manually restored")
		}
		if len(host.events) == 0 || host.events[len(host.events)-1] != "show:workbench" {
			t.Fatalf("manual workbench restore order = %v, want show:workbench last", host.events)
		}

		// While App Lock is active, child content windows are concealed by App Lock and must
		// NOT be hidden or unconcealed by the global toggle hotkey.
		sftpWin.SetConcealed(true)
		locked = true
		wbCtrl.activate()
		host.events = nil
		hotkeys.Toggle()
		if !slices.Equal(host.events, []string{"hide:workbench"}) {
			t.Fatalf("locked toggle hide = %v, want only [hide:workbench]", host.events)
		}
		host.events = nil
		hotkeys.Toggle()
		if !slices.Equal(host.events, []string{"show:workbench"}) || !sftpCtrl.hidden {
			t.Fatalf("locked toggle show = %v (sftp hidden=%v), must not unconceal locked SFTP window", host.events, sftpCtrl.hidden)
		}

		// Unlocking restores SFTP; hiding via toggle then unbinding restores both via ShowHidden.
		locked = false
		sftpWin.SetConcealed(false)
		wbCtrl.activate()
		hotkeys.register = func(app.GlobalShortcut, func(), func(app.GlobalShortcutResult)) (func(), error) {
			return func() {}, nil
		}
		if err := hotkeys.Set(app.GlobalShortcut{Modifiers: gfx.ModifierControl | gfx.ModifierAlt, Key: "M"}, true); err != nil {
			return err
		}
		hotkeys.Toggle()
		if !wbCtrl.hidden || !sftpCtrl.hidden {
			t.Fatalf("expected wb and sftp hidden before unbind, got wb=%v sftp=%v", wbCtrl.hidden, sftpCtrl.hidden)
		}
		if err := hotkeys.Set(app.GlobalShortcut{}, false); err != nil {
			return err
		}
		if wbCtrl.hidden || sftpCtrl.hidden {
			t.Fatalf("unbinding with no tray should restore all hidden windows, got wb=%v sftp=%v", wbCtrl.hidden, sftpCtrl.hidden)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestGlobalToggleReplaceKeepsPreviousOnErrorAndUnbindsCleanly(t *testing.T) {
	stopped := map[string]int{}
	failKey := ""
	unbinds := 0

	var replies []func()
	toggle := newGlobalToggle(func(fn func()) { replies = append(replies, fn) }, func() { unbinds++ })
	toggle.register = func(s app.GlobalShortcut, _ func(), done func(app.GlobalShortcutResult)) (func(), error) {
		if s.Key == failKey {
			return nil, errors.New("already taken")
		}
		if done != nil {
			done(app.GlobalShortcutResult{Status: app.GlobalShortcutCanceled})
		}
		key := s.Key
		return func() { stopped[key]++ }, nil
	}

	// Unbinding when nothing is bound should not trigger onUnbind.
	if err := toggle.Set(app.GlobalShortcut{}, false); err != nil || unbinds != 0 {
		t.Fatalf("unbind when idle: err=%v unbinds=%d", err, unbinds)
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

// TestGlobalTogglePendingRequests checks replacement and late portal replies.
func TestGlobalTogglePendingRequests(t *testing.T) {
	var posts []func()
	var native []func(app.GlobalShortcutResult)
	toggle := newGlobalToggle(func(fn func()) { posts = append(posts, fn) }, nil)
	toggle.register = func(_ app.GlobalShortcut, _ func(), done func(app.GlobalShortcutResult)) (func(), error) {
		native = append(native, done)
		return func() {}, nil
	}
	defer toggle.Close()
	drain := func() {
		for len(posts) > 0 {
			fn := posts[0]
			posts = posts[1:]
			fn()
		}
	}
	var results []app.GlobalShortcutResult
	done := func(r app.GlobalShortcutResult) { results = append(results, r) }
	a := app.GlobalShortcut{Modifiers: gfx.ModifierControl, Key: "A"}
	b := app.GlobalShortcut{Modifiers: gfx.ModifierControl, Key: "B"}
	for _, key := range []app.GlobalShortcut{a, a, b} {
		if err := toggle.bind(key, done); err != nil {
			t.Fatal(err)
		}
	}
	drain()
	if len(native) != 2 || len(results) != 2 || !errors.Is(results[0].Err, workbench.ErrGlobalShortcutSuperseded) || !errors.Is(results[1].Err, workbench.ErrGlobalShortcutSuperseded) {
		t.Fatalf("pending requests were not released: %+v", results)
	}
	native[0](app.GlobalShortcutResult{Status: app.GlobalShortcutCanceled})
	native[1](app.GlobalShortcutResult{Status: app.GlobalShortcutBound})
	drain()
	if len(results) != 3 || results[2].Status != app.GlobalShortcutBound || !toggle.hasBound {
		t.Fatalf("late reply changed the active binding: %+v", results)
	}
	if err := toggle.bind(b, done); err != nil {
		t.Fatal(err)
	}
	drain()
	if len(results) != 4 || results[3].Status != app.GlobalShortcutBound {
		t.Fatalf("confirmed binding did not complete: %+v", results)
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
	posted = 0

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
