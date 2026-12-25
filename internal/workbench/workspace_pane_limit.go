package workbench

import (
	"fmt"

	"github.com/vivaui/viva/ui"
	layoutcore "motty/internal/workspace"
)

// The pane ceiling of one workspace is a setting rather than a constant: the
// launcher, docking a tab, duplicating a terminal and the deck itself all ask
// workspacePanes, while layoutcore.MaxPanes only bounds what a build can hold
// and sizes the scratch arrays.

// workspacePanes is the configured ceiling of panes in one workspace.
func (state *State) workspacePanes() int {
	return normalizeWorkspacePanes(state.workspaceMaxPanes)
}

// setWorkspaceMaxPanes stores the ceiling and applies it to the live deck. A
// workspace that already holds more panes than the new limit keeps them until
// they are closed; only adding panes is refused.
func (state *State) setWorkspaceMaxPanes(limit int) bool {
	limit = normalizeWorkspacePanes(limit)
	changed := limit != state.workspacePanes()
	state.workspaceMaxPanes = limit
	state.deck.SetPaneLimit(limit)
	return changed
}

// normalizeWorkspacePanes maps what a state file or a setting holds onto the
// range a deck accepts. Zero is "never chosen", which reads as the default.
func normalizeWorkspacePanes(limit int) int {
	if limit == 0 {
		return layoutcore.DefaultMaxPanes
	}
	return min(max(limit, layoutcore.MinMaxPanes), layoutcore.MaxPanes)
}

// stepWorkspacePanes moves the ceiling by delta, settling a typed number// first, and reports whether the setting changed.
func (state *State) stepWorkspacePanes(delta int) bool {
	state.commitWorkspacePanesEdit()
	limit := state.workspacePanes() + delta
	if limit > layoutcore.MaxPanes || limit < layoutcore.MinMaxPanes {
		return false
	}
	if !state.setWorkspaceMaxPanes(limit) {
		return false
	}
	state.save()
	return true
}

// workspaceLimitMessage renders the "up to N terminals" line for the limit in
// force, so the draft, the duplicate warning and the launcher agree.
func (state *State) workspaceLimitMessage() string {
	return fmt.Sprintf(state.messages.WorkspaceDraftLimit, state.workspacePanes())
}

// workspaceDraftDescription renders the launcher's subtitle for the limit in
// force.
func (state *State) workspaceDraftDescription() string {
	return fmt.Sprintf(state.messages.WorkspaceDraftDescription, state.workspacePanes())
}

// The pane ceiling row is a stepper: a two-digit field between its buttons, in
// a control as wide as the page's other steppers.
const (
	workspacePanesValueWidth   = float32(72)
	workspacePanesStepperWidth = float32(190)
)

// paintWorkspacePanesSetting declares the General page's pane-ceiling row.
func (state *State) paintWorkspacePanesSetting(page *settingsPage) {
	m := state.messages
	page.editing("workspace_max_panes")
	page.lineWith(m.SettingsWorkspaceMaxPanes, m.SettingsWorkspaceMaxPanesDescription, workspacePanesStepperWidth, func() {
		ui.Row().Gap(6).Shrink(0).Items(ui.Center).Children(func() {
			page.button(hitSettingsWorkspacePanesMinus, "\u2212", aiButtonOutline, state.workspacePanes() <= layoutcore.MinMaxPanes)
			state.declareWorkspacePanesField()
			page.button(hitSettingsWorkspacePanesPlus, "+", aiButtonOutline, state.workspacePanes() >= layoutcore.MaxPanes)
		})
	})
}

// beginWorkspacePanesEdit opens the count for typing, seeded with the stored
// one, so the first digit replaces it.
func (state *State) beginWorkspacePanesEdit() {
	state.workspacePanesEdit.begin(state.workspacePanes(), 2)
}

// commitWorkspacePanesEdit stores a typed count, clamped to what a deck
// accepts, and applies it to the workspaces already open.
func (state *State) commitWorkspacePanesEdit() {
	if value, ok := state.workspacePanesEdit.commit(); ok {
		if state.setWorkspaceMaxPanes(value) {
			state.save()
		}
	}
}

// declareWorkspacePanesField paints the count between the − and + buttons.
func (state *State) declareWorkspacePanesField() ui.Box {
	return state.workspacePanesEdit.declare(hitSettingsWorkspacePanesValue, state.messages.SettingsWorkspaceMaxPanes, workspacePanesValueWidth, state.workspacePanes(), 2)
}
