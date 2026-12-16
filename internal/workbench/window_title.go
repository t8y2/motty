package workbench

import (
	"strings"

	layoutcore "motty/internal/workspace"
)

// windowTitleControl keeps native title changes off the paint path and avoids
// posting the same title repeatedly while the terminal is receiving output.
type windowTitleControl struct {
	product              string
	set                  func(string) error
	label, administrator string
	known                bool
}

// WindowTitle is the name the system gives this window in its taskbar and
// window list. Follow the active tab's label, retaining the product name and
// the administrator indicator even though the window has no native title bar.
func (state *State) WindowTitle(product string) string {
	label, administrator := state.windowTitleParts()
	return composeWindowTitle(product, label, administrator)
}

func composeWindowTitle(product, label, administrator string) string {
	if label != "" {
		product = label + " - " + product
	}
	if administrator != "" {
		product += " (" + administrator + ")"
	}
	return product
}

func (state *State) windowTitleParts() (label, administrator string) {
	if state.elevated {
		administrator = state.messages.Administrator
	}
	if state.appAccessBlocked() || state.activeSection != sectionTerminal {
		return
	}
	active := state.deck.ActiveWorkspace()
	if active == 0 {
		return
	}
	var tabs [layoutcore.MaxWorkspaces]layoutcore.WorkspaceInfo
	for _, tab := range state.deck.Workspaces(tabs[:0]) {
		if tab.ID == active {
			// Native titles must be valid UTF-8 without NUL. An OSC title
			// can originate from an arbitrary program in the terminal.
			label = strings.TrimSpace(strings.ToValidUTF8(strings.ReplaceAll(state.tabLabel(tab), "\x00", ""), "�"))
			break
		}
	}
	return
}

// SetWindowTitleControl connects the title of this workbench to its native
// window once the window has been opened.
func (state *State) SetWindowTitleControl(product string, set func(string) error) {
	state.windowTitle = windowTitleControl{product: product, set: set}
	state.syncWindowTitle()
}

func (state *State) syncWindowTitle() {
	control := &state.windowTitle
	if control.set == nil || state.closed {
		return
	}
	label, administrator := state.windowTitleParts()
	if control.known && label == control.label && administrator == control.administrator {
		return
	}
	// A host may not support changing titles. Remember the attempted value
	// rather than repeatedly queuing the same unsupported native operation.
	control.label, control.administrator, control.known = label, administrator, true
	_ = control.set(composeWindowTitle(control.product, label, administrator))
}
