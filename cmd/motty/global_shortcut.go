//go:build darwin || windows || linux

package main

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"motty/internal/snippetimport"
	"motty/internal/workbench"
)

// toggleWindow is the part of a window that the global show/hide hotkey
// controls. *app.Window implements it directly and contentToggleWindow adapts
// *app.ContentWindow.
type toggleWindow interface {
	Show()
	Hide()
	Hidden() bool
	Minimized() bool
	Closed() bool
}

// contentWindowControl is the part of *app.ContentWindow that
// contentToggleWindow drives.
type contentWindowControl interface {
	Show()
	SetConcealed(bool)
	Minimized() bool
	Closed() bool
}

// contentToggleWindow adapts *app.ContentWindow to toggleWindow while
// respecting application-lock concealment: while the profile is locked,
// standalone SFTP/editor windows stay concealed and are never revealed by the
// global toggle hotkey.
type contentToggleWindow struct {
	content contentWindowControl
	locked  func() bool
	hidden  atomic.Bool
}

func (w *contentToggleWindow) isLocked() bool {
	return w != nil && w.locked != nil && w.locked()
}

func (w *contentToggleWindow) noteShown() {
	if w != nil {
		w.hidden.Store(false)
	}
}

func (w *contentToggleWindow) Hidden() bool {
	if w == nil || w.content == nil || w.content.Closed() {
		return true
	}
	return w.hidden.Load() || w.isLocked()
}

func (w *contentToggleWindow) Minimized() bool {
	return w != nil && w.content != nil && w.content.Minimized()
}

func (w *contentToggleWindow) Closed() bool {
	return w == nil || w.content == nil || w.content.Closed()
}

func (w *contentToggleWindow) Hide() {
	if w == nil || w.content == nil || w.content.Closed() || w.isLocked() {
		return
	}
	if w.hidden.Swap(true) {
		return
	}
	w.content.SetConcealed(true)
}

func (w *contentToggleWindow) Show() {
	if w == nil || w.content == nil || w.content.Closed() || w.isLocked() {
		return
	}
	if w.hidden.Swap(false) {
		w.content.SetConcealed(false)
		return
	}
	w.content.Show()
}

type toggleEntry struct {
	window toggleWindow
	active bool
}

// globalToggle owns the process's single system-wide show/hide hotkey and
// tracks every application window (workbench windows and standalone content
// windows such as SFTP, editor, diff, notes and remote tools).
type globalToggle struct {
	mu          sync.Mutex
	post        func(func())
	register    func(app.GlobalShortcut, func(), func(app.GlobalShortcutResult)) (func(), error)
	generation  uint64
	onUnbind    func()
	stop        func()
	bound       app.GlobalShortcut
	hasBound    bool
	result      *app.GlobalShortcutResult
	pending     func(app.GlobalShortcutResult)
	windows     []*toggleEntry
	lastActive  *toggleEntry
	hiddenGroup []*toggleEntry
	hiding      bool
}

func newGlobalToggle(post func(func()), onUnbind func()) *globalToggle {
	return &globalToggle{
		post:     post,
		register: app.RegisterGlobalShortcutWithResult,
		onUnbind: onUnbind,
	}
}

// Match Viva's portal routing, including Wayland sessions running XWayland.
func (g *globalToggle) portal() *workbench.GlobalShortcutPortal {
	if g == nil || runtime.GOOS != "linux" {
		return nil
	}
	session := os.Getenv("XDG_SESSION_TYPE")
	wayland := strings.EqualFold(session, "wayland") || session == "" && os.Getenv("WAYLAND_DISPLAY") != ""
	if !wayland && os.Getenv("DISPLAY") != "" {
		return nil
	}
	return &workbench.GlobalShortcutPortal{Request: g.bind, Binding: gnomeToggleBinding}
}

// GNOME's trigger_description is localized. Read the accelerator GNOME
// actually registered, which can differ from the requested one.
func gnomeToggleBinding() (keymap.Chord, bool) {
	if !slices.Contains(strings.Split(os.Getenv("XDG_CURRENT_DESKTOP"), ":"), "GNOME") {
		return keymap.Chord{}, false
	}
	const schema = "org.gnome.settings-daemon.global-shortcuts"
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	// A different portal app ID would make this path return a default empty array.
	apps, err := exec.CommandContext(ctx, "gsettings", "get", schema, "applications").Output()
	if err != nil || !strings.Contains(string(apps), "'"+applicationID+"'") {
		return keymap.Chord{}, false
	}
	const path = schema + ".application:/org/gnome/settings-daemon/global-shortcuts/" + applicationID + "/"
	out, err := exec.CommandContext(ctx, "gsettings", "get", path, "shortcuts").Output()
	if err != nil {
		return keymap.Chord{}, false
	}
	return gnomeToggleChord(string(out)), true
}

func gnomeToggleChord(settings string) keymap.Chord {
	_, entry, _ := strings.Cut(settings, "('global-shortcut', {")
	entry, _, _ = strings.Cut(entry, "})")
	_, values, ok := strings.Cut(entry, "'shortcuts': <['")
	if !ok {
		return keymap.Chord{}
	}
	// Use the first accelerator in the array, e.g. <Control><Alt>m.
	accel, _, _ := strings.Cut(values, "'")
	chord, _ := snippetimport.ParseChord(strings.NewReplacer("<", "", ">", "+").Replace(accel))
	return chord
}

// OpenWindow wraps Viva's Application.OpenWindow boundary so activation,
// deactivation and closure of a workbench window are tracked for global
// show/hide toggling.
func (g *globalToggle) OpenWindow(
	open func(app.Config, *gfx.Canvas) (*app.Window, error),
	config app.Config,
	canvas *gfx.Canvas,
	startHidden bool,
) (*app.Window, error) {
	if g == nil {
		return open(config, canvas)
	}
	var entry *toggleEntry
	var pendingActive bool

	onActivate := config.OnActivate
	config.OnActivate = func() {
		if entry != nil {
			g.Activate(entry)
		} else {
			pendingActive = true
		}
		if onActivate != nil {
			onActivate()
		}
	}
	onDeactivate := config.OnDeactivate
	config.OnDeactivate = func() gfx.EventResult {
		if entry != nil {
			g.Deactivate(entry)
		} else {
			pendingActive = false
		}
		if onDeactivate != nil {
			return onDeactivate()
		}
		return gfx.EventResult{}
	}
	onClosed := config.OnClosed
	config.OnClosed = func() {
		if entry != nil {
			g.Remove(entry)
		}
		if onClosed != nil {
			onClosed()
		}
	}

	window, err := open(config, canvas)
	if err != nil || window == nil {
		return window, err
	}
	entry = g.Add(window)
	if pendingActive && !startHidden {
		g.Activate(entry)
	}
	return window, nil
}

// WrapOpenContentWindow wraps Viva's Application.OpenContentWindow boundary so
// every standalone window (SFTP, file editor, comparison, notes, remote tools)
// participates in global show/hide toggling and focus tracking.
func (g *globalToggle) WrapOpenContentWindow(
	open func(app.Config, *gfx.Canvas) (*app.ContentWindow, error),
	locked func() bool,
) func(app.Config, *gfx.Canvas) (*app.ContentWindow, error) {
	if g == nil || open == nil {
		return open
	}
	return func(config app.Config, canvas *gfx.Canvas) (*app.ContentWindow, error) {
		var entry *toggleEntry
		var adapter *contentToggleWindow
		var pendingActive bool

		onActivate := config.OnActivate
		config.OnActivate = func() {
			if entry != nil {
				g.Activate(entry)
			} else {
				pendingActive = true
			}
			if onActivate != nil {
				onActivate()
			}
		}
		onDeactivate := config.OnDeactivate
		config.OnDeactivate = func() gfx.EventResult {
			if entry != nil {
				g.Deactivate(entry)
			} else {
				pendingActive = false
			}
			if onDeactivate != nil {
				return onDeactivate()
			}
			return gfx.EventResult{}
		}
		onShow := config.OnShow
		config.OnShow = func() {
			if adapter != nil {
				adapter.noteShown()
			}
			if onShow != nil {
				onShow()
			}
		}
		onClosed := config.OnClosed
		config.OnClosed = func() {
			if entry != nil {
				g.Remove(entry)
			}
			if onClosed != nil {
				onClosed()
			}
		}

		content, err := open(config, canvas)
		if err != nil || content == nil {
			return content, err
		}
		adapter = &contentToggleWindow{content: content, locked: locked}
		entry = g.Add(adapter)
		if pendingActive {
			g.Activate(entry)
		}
		return content, nil
	}
}

func (g *globalToggle) Add(window toggleWindow) *toggleEntry {
	if g == nil || window == nil {
		return nil
	}
	entry := &toggleEntry{window: window}
	g.mu.Lock()
	g.windows = append(g.windows, entry)
	if g.lastActive == nil {
		g.lastActive = entry
	}
	g.mu.Unlock()
	return entry
}

func (g *globalToggle) Remove(entry *toggleEntry) {
	if g == nil || entry == nil {
		return
	}
	g.mu.Lock()
	g.windows = slices.DeleteFunc(g.windows, func(candidate *toggleEntry) bool {
		return candidate == entry
	})
	g.hiddenGroup = slices.DeleteFunc(g.hiddenGroup, func(candidate *toggleEntry) bool {
		return candidate == entry
	})
	if g.lastActive == entry {
		g.lastActive = nil
		for i := len(g.windows) - 1; i >= 0; i-- {
			if !g.windows[i].window.Closed() {
				g.lastActive = g.windows[i]
				break
			}
		}
	}
	g.mu.Unlock()
}

func (g *globalToggle) Activate(entry *toggleEntry) {
	if g == nil || entry == nil {
		return
	}
	var restoreContent []toggleWindow
	g.mu.Lock()
	if slices.Contains(g.hiddenGroup, entry) && (g.hiding || entry.window.Hidden()) {
		g.mu.Unlock()
		return
	}
	for _, candidate := range g.windows {
		candidate.active = candidate == entry
	}
	g.lastActive = entry
	if slices.Contains(g.hiddenGroup, entry) {
		// If the user manually brought one hidden window back (for example via
		// the tray icon), unconceal any standalone content windows that the
		// global toggle concealed alongside it so they are never stranded.
		for _, candidate := range g.hiddenGroup {
			if candidate == nil || candidate == entry || candidate.window == nil || candidate.window.Closed() {
				continue
			}
			if cw, ok := candidate.window.(*contentToggleWindow); ok && cw.hidden.Load() && !cw.isLocked() {
				restoreContent = append(restoreContent, cw)
			}
		}
	}
	g.hiddenGroup = nil
	g.mu.Unlock()

	if len(restoreContent) > 0 {
		for _, w := range restoreContent {
			w.Show()
		}
		if entry.window != nil && !entry.window.Closed() {
			entry.window.Show()
		}
	}
}

func (g *globalToggle) Deactivate(entry *toggleEntry) {
	if g == nil || entry == nil {
		return
	}
	g.mu.Lock()
	entry.active = false
	g.mu.Unlock()
}

// ShowHidden restores every tracked window that is currently hidden (respecting
// profile-lock concealment on standalone content windows).
func (g *globalToggle) ShowHidden() {
	if g == nil {
		return
	}
	var toShow []toggleWindow
	g.mu.Lock()
	for _, entry := range g.windows {
		if entry == nil || entry.window == nil || entry.window.Closed() {
			continue
		}
		if cw, ok := entry.window.(*contentToggleWindow); ok && cw.isLocked() {
			continue
		}
		if entry.window.Hidden() {
			toShow = append(toShow, entry.window)
		}
	}
	g.hiddenGroup = nil
	g.mu.Unlock()

	for _, w := range toShow {
		w.Show()
	}
}

// Set registers, replaces or clears the system-wide hotkey. When replacing an
// existing hotkey with a different one, the new registration is attempted
// first so a rejected binding does not drop the previous working one.
func (g *globalToggle) Set(shortcut app.GlobalShortcut, enabled bool) error {
	if g == nil {
		return nil
	}
	if !enabled {
		g.mu.Lock()
		stop := g.stop
		pending := g.pending
		hadBound := g.hasBound
		g.stop = nil
		g.bound = app.GlobalShortcut{}
		g.hasBound = false
		g.result, g.pending = nil, nil
		onUnbind := g.onUnbind
		g.mu.Unlock()
		if stop != nil {
			stop()
		}
		g.cancelPending(pending)
		if hadBound && onUnbind != nil {
			onUnbind()
		}
		return nil
	}

	return g.bind(shortcut, nil)
}

func (g *globalToggle) bind(shortcut app.GlobalShortcut, completed func(app.GlobalShortcutResult)) error {
	g.mu.Lock()
	if g.hasBound && g.bound == shortcut {
		var previous func(app.GlobalShortcutResult)
		if completed != nil {
			previous, g.pending = g.pending, completed
		}
		result, generation := g.result, g.generation
		g.mu.Unlock()
		g.cancelPending(previous)
		if completed != nil && result != nil {
			g.deliver(func() { g.finishBind(generation, *result) })
		}
		return nil
	}
	register := g.register
	generation := g.generation + 1
	g.mu.Unlock()

	if register == nil {
		return app.ErrUnsupported
	}
	// Some backends complete synchronously, before register returns.
	var ready bool
	var early *app.GlobalShortcutResult
	result := func(r app.GlobalShortcutResult) {
		g.mu.Lock()
		if !ready {
			early = &r
			g.mu.Unlock()
			return
		}
		g.mu.Unlock()
		g.deliver(func() { g.finishBind(generation, r) })
	}
	stop, err := register(shortcut, g.handlePress, result)
	if err != nil {
		return err
	}

	g.mu.Lock()
	previous := g.stop
	pending := g.pending
	ready = true
	earlyResult := early
	g.generation = generation
	g.stop = stop
	g.bound = shortcut
	g.hasBound = true
	g.result, g.pending = nil, completed
	g.mu.Unlock()

	if previous != nil {
		previous()
	}
	g.cancelPending(pending)
	if earlyResult != nil {
		g.deliver(func() { g.finishBind(generation, *earlyResult) })
	}
	return nil
}

// deliver runs a shortcut result on the application thread.
func (g *globalToggle) deliver(fn func()) {
	if g.post != nil {
		g.post(fn)
	} else {
		fn()
	}
}

// cancelPending releases a waiter whose request has been replaced or closed.
func (g *globalToggle) cancelPending(pending func(app.GlobalShortcutResult)) {
	if pending != nil {
		g.deliver(func() {
			pending(app.GlobalShortcutResult{Status: app.GlobalShortcutCanceled, Err: workbench.ErrGlobalShortcutSuperseded})
		})
	}
}

// finishBind ignores replies from registrations that have already been replaced.
func (g *globalToggle) finishBind(generation uint64, result app.GlobalShortcutResult) {
	g.mu.Lock()
	if !g.hasBound || g.generation != generation {
		g.mu.Unlock()
		return
	}
	pending := g.pending
	g.pending = nil
	g.result = &result
	var stop func()
	if result.Status != app.GlobalShortcutBound {
		stop, g.stop = g.stop, nil
		g.bound, g.hasBound, g.result = app.GlobalShortcut{}, false, nil
	}
	g.mu.Unlock()
	if stop != nil {
		stop()
	}
	if pending != nil {
		pending(result)
	}
}

// Close releases any active OS hotkey registration. It is safe to call more
// than once.
func (g *globalToggle) Close() {
	if g == nil {
		return
	}
	g.mu.Lock()
	stop := g.stop
	pending := g.pending
	g.stop = nil
	g.bound = app.GlobalShortcut{}
	g.hasBound = false
	g.result, g.pending = nil, nil
	g.mu.Unlock()
	if stop != nil {
		stop()
	}
	g.cancelPending(pending)
}

func (g *globalToggle) handlePress() {
	if g == nil {
		return
	}
	if g.post != nil {
		g.post(g.Toggle)
		return
	}
	g.Toggle()
}

// Toggle hides Motty when any of its windows (workbench or standalone content)
// is currently focused and visible, or brings the last active window (and any
// windows hidden alongside it) to the front and focuses it otherwise.
func (g *globalToggle) Toggle() {
	if g == nil {
		return
	}
	var toHide []toggleWindow
	var toShow []toggleWindow

	g.mu.Lock()
	var live []*toggleEntry
	var activeEntry *toggleEntry
	for _, entry := range g.windows {
		if entry == nil || entry.window == nil || entry.window.Closed() {
			continue
		}
		live = append(live, entry)
		if entry.active && !entry.window.Hidden() && !entry.window.Minimized() {
			activeEntry = entry
		}
	}
	g.windows = live

	if activeEntry != nil {
		// Hide every currently visible window so another Motty window does not
		// pop into focus behind the one being dismissed, and remember them so
		// the next press restores the same set with activeEntry focused.
		g.lastActive = activeEntry
		g.hiddenGroup = g.hiddenGroup[:0]
		g.hiding = true
		for _, entry := range live {
			if !entry.window.Hidden() && !entry.window.Minimized() {
				entry.active = false
				g.hiddenGroup = append(g.hiddenGroup, entry)
				toHide = append(toHide, entry.window)
			}
		}
	} else if len(live) > 0 {
		target := g.lastActive
		if !toggleEntryCanShow(target) {
			target = nil
			for i := len(live) - 1; i >= 0; i-- {
				if toggleEntryCanShow(live[i]) {
					target = live[i]
					break
				}
			}
			g.lastActive = target
		}
		// Restore any other windows hidden together on the previous toggle
		// first, and show target last so it takes foreground focus.
		for _, entry := range g.hiddenGroup {
			if entry == nil || entry.window == nil || entry.window.Closed() || entry == target {
				continue
			}
			toShow = append(toShow, entry.window)
		}
		if target != nil {
			toShow = append(toShow, target.window)
		}
		g.hiddenGroup = nil
	}
	g.mu.Unlock()

	for _, w := range toHide {
		w.Hide()
	}
	if len(toHide) > 0 {
		g.mu.Lock()
		g.hiding = false
		g.mu.Unlock()
	}
	for _, w := range toShow {
		w.Show()
	}
}

func toggleEntryCanShow(entry *toggleEntry) bool {
	if entry == nil || entry.window == nil || entry.window.Closed() {
		return false
	}
	if content, ok := entry.window.(*contentToggleWindow); ok && content.isLocked() {
		return false
	}
	return true
}
