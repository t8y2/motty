package workbench

import (
	"time"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
)

// hitMenuScrollBar is the scrollbar of whichever popup menu is too tall for the
// window.
var hitMenuScrollBar = tree.ID(shellHits, "menu-scroll-bar")

// popupMenus is the scroll position of the popup menu that is open in one
// window. Only one is at a time in that window (each is modal: a press outside
// it closes it), so they share a position that is reset whenever a different
// menu takes it or none is painted. The main window and each detached panel
// window keep their own, so a repaint of one does not reset the other's list.
type popupMenus struct {
	scroll components.MenuScroll
	// typeahead is the typed prefix that highlights a row by name. It starts
	// over with the menu's scroll position.
	typeahead components.MenuTypeahead
	// owner is the dismiss identity of the menu the position belongs to.
	owner gfx.ID
	// surface is that menu's rectangle as last painted, where a wheel scrolls it.
	surface gfx.Rect
	// painted says some menu claimed the position in the paint under way.
	painted bool
}

// begin starts the painting of the popup menus of one frame.
func (popups *popupMenus) begin() { popups.painted = false }

// end ends it: a position no menu claimed is forgotten, so the next menu to
// open starts at its top.
func (popups *popupMenus) end() {
	if !popups.painted {
		*popups = popupMenus{}
	}
}

// scrollFor is the scroll position of the menu that id dismisses, handed to its
// options. A menu that is not the one that had it starts at the top.
func (popups *popupMenus) scrollFor(id gfx.ID) *components.MenuScroll {
	popups.painted = true
	if popups.owner != id {
		*popups = popupMenus{owner: id, painted: true}
		popups.scroll.BarID = hitMenuScrollBar
	}
	return &popups.scroll
}

// placed records where the menu was painted.
func (popups *popupMenus) placed(bounds gfx.Rect) { popups.surface = bounds }

// selectScroll is the scroll position of an open select popup. A closed select
// has none, so its trigger keeps the keyboard instead of the list.
func (popups *popupMenus) selectScroll(open bool, dismiss gfx.ID) *components.MenuScroll {
	if !open || dismiss.IsZero() {
		return nil
	}
	return popups.scrollFor(dismiss)
}

// wheel scrolls a menu when the pointer is over it. An open menu is modal, as
// Base UI's is, so a wheel gesture outside its surface is consumed rather than
// scrolling the page behind it; only the menu's own list moves.
func (popups *popupMenus) wheel(event gfx.ScrollEvent) (gfx.EventResult, bool) {
	if popups.owner.IsZero() {
		return gfx.EventResult{}, false
	}
	if !pointInRect(event.X, event.Y, popups.surface) {
		return gfx.EventResult{Handled: true}, true
	}
	return gfx.EventResult{Handled: true, Repaint: popups.scroll.Wheel(event)}, true
}

// openScroll is the scroll position of the menu that has the keyboard and the
// scrollbar, or nil when none is open.
func (popups *popupMenus) openScroll() *components.MenuScroll {
	if !popups.owner.IsZero() {
		return &popups.scroll
	}
	return nil
}

// pointer drags the thumb of the open menu's scrollbar. The press and the
// release are taken so they do not click: a press elsewhere dismisses the menu.
func (popups *popupMenus) pointer(event gfx.PointerEvent) (gfx.EventResult, bool) {
	scroll := popups.openScroll()
	if scroll == nil || event.Target != scroll.BarID && !scroll.Dragging() {
		return gfx.EventResult{}, false
	}
	return gfx.EventResult{Handled: true, Repaint: scroll.Drag(event)}, true
}

// menuScrollKey moves the keyboard through the open menu with the arrow, Home,
// End and Page keys, scrolling the item it reaches into view.
func (state *State) menuScrollKey(popups *popupMenus, event gfx.KeyEvent) (gfx.EventResult, bool) {
	scroll := popups.openScroll()
	if scroll == nil || event.Release {
		return gfx.EventResult{}, false
	}
	typeahead := &popups.typeahead
	// Tab leaves a dropdown or a select and continues through the page, as Base
	// UI does; a context menu keeps Tab inside itself (TabCloses is false).
	if event.Key == gfx.KeyTab && scroll.TabCloses {
		dismiss := popups.owner
		if !dismiss.IsZero() {
			state.Click(dismiss)
			return gfx.EventResult{Handled: true, Repaint: true, ContinueTraversal: true}, true
		}
	}
	if event.Text != "" && event.Modifiers&(gfx.ModifierControl|gfx.ModifierAlt|gfx.ModifierMeta) == 0 {
		now := time.Now()
		// Space continues a running query rather than activating the focused
		// row, even when the query then matches nothing.
		continuesQuery := event.Text == " " && typeahead.Typing(now)
		if id, ok := typeahead.Type(event.Text, now, scroll, event.Target); ok {
			return gfx.EventResult{Handled: true, Repaint: true, Focus: id, FocusVisible: true}, true
		}
		if continuesQuery {
			return gfx.EventResult{Handled: true}, true
		}
	}
	id, ok := scroll.Navigate(event.Key, event.Target, true)
	if !ok {
		return gfx.EventResult{}, false
	}
	return gfx.EventResult{Handled: true, Repaint: true, Focus: id, FocusVisible: true}, true
}

// beginMenus starts the painting of the main window's popup menus of one frame.
func (state *State) beginMenus() {
	state.popups.begin()
	// A file panel asks for its More menu while it is painted. Asking again each
	// frame is what keeps the request honest: one that nobody renewed is stale.
	state.sftpHeaderMenu = sftpHeaderMenuRequest{}
}

// endMenus ends it: a position no menu claimed is forgotten, so the next menu to
// open starts at its top.
func (state *State) endMenus() { state.popups.end() }

// menuScrollFor is the scroll position of the main window menu that id
// dismisses, handed to its options.
func (state *State) menuScrollFor(id gfx.ID) *components.MenuScroll {
	return state.popups.scrollFor(id)
}

// menuPlaced records where the main window menu was painted.
func (state *State) menuPlaced(bounds gfx.Rect) { state.popups.placed(bounds) }

// selectScroll is the scroll position of an open select popup in the main
// window.
func (state *State) selectScroll(open bool, dismiss gfx.ID) *components.MenuScroll {
	return state.popups.selectScroll(open, dismiss)
}

// menuWheel scrolls the main window's open menu when the pointer is over it.
func (state *State) menuWheel(event gfx.ScrollEvent) (gfx.EventResult, bool) {
	return state.popups.wheel(event)
}

// openMenuScroll is the scroll position of the main window's open menu, or nil
// when none is open.
func (state *State) openMenuScroll() *components.MenuScroll {
	return state.popups.openScroll()
}

// menuPointer drags the thumb of the main window's open menu scrollbar.
func (state *State) menuPointer(event gfx.PointerEvent) (gfx.EventResult, bool) {
	return state.popups.pointer(event)
}

// menuKey moves the keyboard through the main window's open menu.
func (state *State) menuKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if result, handled := state.terminalMenuKey(event); handled {
		return result, true
	}
	if state.sftpHeaderMenuOwns(state.popups.owner) {
		if w := state.activeSFTPWindow(); w != nil {
			tab := w.activeSideTab()
			if tab == nil || tab.view == nil || tab.view.dialog != sftpDialogNone || tab.view.editPath != "" {
				return gfx.EventResult{}, false
			}
		} else {
			session, ok := state.sessionByIDPointer(state.activeSessionID)
			if !ok || !state.sftpHeaderMenuAvailable(session.files) {
				return gfx.EventResult{}, false
			}
		}
	}
	return state.menuScrollKey(&state.popups, event)
}
