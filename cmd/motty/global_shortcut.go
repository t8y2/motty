//go:build darwin || windows || linux

package main

import (
	"slices"
	"sync"

	"github.com/vivaui/viva/app"
)

// toggleWindow is the part of an *app.Window that the global show/hide hotkey
// controls. It is an interface so tests can drive every visibility state
// without opening native windows.
type toggleWindow interface {
	Show()
	Hide()
	Hidden() bool
	Minimized() bool
	Closed() bool
}

type toggleEntry struct {
	window toggleWindow
	active bool
}

// globalToggle owns the process's single system-wide show/hide hotkey and
// tracks which Motty windows are open, active or hidden by it.
type globalToggle struct {
	mu          sync.Mutex
	post        func(func())
	register    func(app.GlobalShortcut, func()) (func(), error)
	onUnbind    func()
	stop        func()
	bound       app.GlobalShortcut
	hasBound    bool
	windows     []*toggleEntry
	lastActive  *toggleEntry
	hiddenGroup []*toggleEntry
}

func newGlobalToggle(post func(func()), onUnbind func()) *globalToggle {
	return &globalToggle{
		post:     post,
		register: app.RegisterGlobalShortcut,
		onUnbind: onUnbind,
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
	g.mu.Lock()
	for _, candidate := range g.windows {
		candidate.active = candidate == entry
	}
	g.lastActive = entry
	g.hiddenGroup = nil
	g.mu.Unlock()
}

func (g *globalToggle) Deactivate(entry *toggleEntry) {
	if g == nil || entry == nil {
		return
	}
	g.mu.Lock()
	entry.active = false
	g.mu.Unlock()
}

// Set registers, replaces or clears the system-wide hotkey. When replacing an
// existing hotkey with a different one, the new registration is attempted
// first so a rejected binding does not drop the previous one.
func (g *globalToggle) Set(shortcut app.GlobalShortcut, enabled bool) error {
	if g == nil {
		return nil
	}
	if !enabled {
		g.mu.Lock()
		stop := g.stop
		g.stop = nil
		g.bound = app.GlobalShortcut{}
		g.hasBound = false
		onUnbind := g.onUnbind
		g.mu.Unlock()
		if stop != nil {
			stop()
		}
		if onUnbind != nil {
			onUnbind()
		}
		return nil
	}

	g.mu.Lock()
	if g.hasBound && g.bound == shortcut {
		g.mu.Unlock()
		return nil
	}
	register := g.register
	g.mu.Unlock()

	if register == nil {
		return app.ErrUnsupported
	}
	stop, err := register(shortcut, g.handlePress)
	if err != nil {
		return err
	}

	g.mu.Lock()
	previous := g.stop
	g.stop = stop
	g.bound = shortcut
	g.hasBound = true
	g.mu.Unlock()

	if previous != nil {
		previous()
	}
	return nil
}

// Close releases any active OS hotkey registration. It is safe to call more
// than once.
func (g *globalToggle) Close() {
	if g == nil {
		return
	}
	g.mu.Lock()
	stop := g.stop
	g.stop = nil
	g.bound = app.GlobalShortcut{}
	g.hasBound = false
	g.mu.Unlock()
	if stop != nil {
		stop()
	}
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

// Toggle hides Motty when one of its windows is currently focused and visible,
// or brings the last active window to the front and focuses it otherwise.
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
		for _, entry := range live {
			if !entry.window.Hidden() && !entry.window.Minimized() {
				entry.active = false
				g.hiddenGroup = append(g.hiddenGroup, entry)
				toHide = append(toHide, entry.window)
			}
		}
	} else if len(live) > 0 {
		target := g.lastActive
		if target == nil || target.window == nil || target.window.Closed() {
			target = live[len(live)-1]
			g.lastActive = target
		}
		// Restore any other windows hidden together on the previous toggle
		// first, and show target last so it takes foreground focus.
		seenTarget := false
		for _, entry := range g.hiddenGroup {
			if entry == nil || entry.window == nil || entry.window.Closed() {
				continue
			}
			if entry == target {
				seenTarget = true
				continue
			}
			toShow = append(toShow, entry.window)
		}
		if !seenTarget || len(toShow) > 0 || target != nil {
			toShow = append(toShow, target.window)
		}
		g.hiddenGroup = nil
	}
	g.mu.Unlock()

	for _, w := range toHide {
		w.Hide()
	}
	for _, w := range toShow {
		w.Show()
	}
}
