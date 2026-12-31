package workbench

import (
	"fmt"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

var hostJumpHits = tree.Feature("host-jump")

var hitHostJumpConfigure = tree.ID(hostJumpHits, "host-jump-configure")

// hostJumpDescription also previews a route inherited by an unsaved copy.
// The configure button stays disabled until the copy has its own route.
func (state *State) hostJumpDescription() string {
	messages := state.messages.Tools
	if state.hostDialogMode == hostDialogCopy {
		if route, ok := state.hostCopyRoute(Host{Protocol: state.editor.protocol}); ok {
			return fmt.Sprintf(messages.HostJumpDescriptionFmt, state.hostPickerName(route.JumpID))
		}
		return messages.HostJumpDescriptionUnsaved
	}
	host, ok := state.hostByID(state.hostDialogID)
	if state.hostDialogMode != hostDialogEdit || !ok || !host.isRouteTarget() {
		return messages.HostJumpDescriptionUnsaved
	}
	if route, ok := state.proxyRouteForTarget(host.ID); ok {
		jump, found := state.hostByID(route.JumpID)
		if !found {
			return messages.HostJumpDescriptionMissing
		}
		return fmt.Sprintf(messages.HostJumpDescriptionFmt, jump.Label)
	}
	if host.isSSH() {
		if state.sshHostCount() < 2 {
			return messages.HostJumpDescriptionUnavailable
		}
	} else if state.sshHostCount() == 0 {
		// A remote desktop or web link needs only the jump host the route signs in to.
		return messages.HostJumpDescriptionUnavailableDesktop
	}
	return messages.HostJumpDescriptionDirect
}

// hostJumpConfigureEnabled reports whether the row's button can open a route:
// the host must be saved and reachable by a route, with a jump host available.
func (state *State) hostJumpConfigureEnabled() bool {
	host, ok := state.hostByID(state.hostDialogID)
	if state.hostDialogMode != hostDialogEdit || !ok || !host.isRouteTarget() {
		return false
	}
	if _, ok := state.proxyRouteForTarget(host.ID); ok {
		return true
	}
	if host.isSSH() {
		return state.sshHostCount() >= 2
	}
	return state.sshHostCount() >= 1
}

// A saved or inherited route owns the desktop connection, so the
// same-machine ViaSSH switch cannot also apply.
func (state *State) desktopRouteConfigured() bool {
	if state.hostDialogMode == hostDialogCopy {
		_, ok := state.hostCopyRoute(Host{Protocol: state.editor.protocol})
		return ok
	}
	if state.hostDialogMode != hostDialogEdit {
		return false
	}
	_, ok := state.proxyRouteForTarget(state.hostDialogID)
	return ok
}

// openHostJumpRoute opens the route dialog for the host the form edits, and
// marks it so closing the route dialog returns to the form rather than to the
// page. An existing route opens for editing; otherwise a new one starts with
// this host as its target.
func (state *State) openHostJumpRoute() {
	if !state.hostJumpConfigureEnabled() {
		return
	}
	targetID := state.hostDialogID
	if route, ok := state.proxyRouteForTarget(targetID); ok {
		state.openEditProxyID(route.ID)
		state.proxyEditor.fromHostForm = true
		return
	}
	state.openProxyDialogForHost(targetID, true)
}

// declareHostJumpRow declares the host form's Jump route row: a form field
// whose control is the route summary and its Configure button.
func (state *State) declareHostJumpRow() ui.Box {
	messages, form := state.messages.Tools, &state.editor.form
	field := ui.FormField(&form.jumpField, messages.HostJumpRow).Height(float32(hostFormRowHeight))
	field.Children(func() {
		// The summary sits in a box like the other fields' inputs, with its
		// button inside, so the row has the same edge and height as they do.
		form.body.jumpRow = ui.Row().Fill().Items(ui.Center).Gap(8).PadSides(0, 4, 0, 12).
			Background(state.pal.surface).Border(1, state.pal.line).Radius(radius.control).Children(func() {
			ui.Text(state.hostJumpDescription()).FontSize(metrics.FontSizeS).Color(state.pal.muted).Ellipsis().Grow(1)
			form.body.jumpAction = ui.Button(messages.ProxyConfigure).XSmall().Outline().Shrink(0).
				Hit(hitHostJumpConfigure, messages.ProxyConfigure).Disabled(!state.hostJumpConfigureEnabled())
		})
	})
	return field
}

// paintHostJumpRow keeps the Configure button in the form's tab ring once the page has
// laid it out. A disabled control is not a tab stop: cycling into it would leave the
// form's focus where it was and skip the fields after it.
func (state *State) paintHostJumpRow(canvas *gfx.Canvas) {
	if state.hostJumpConfigureEnabled() {
		state.rememberHostControl(hitHostJumpConfigure, state.editor.form.body.jumpAction.Rect())
	}
}
