package workbench

import (
	"errors"
	"fmt"
	"strings"

	layoutcore "motty/internal/workspace"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
)

var (
	hitWorkspaceSaveDismiss = tree.ID(workspaceHits, "save-dismiss")
	hitWorkspaceSaveClose   = tree.ID(workspaceHits, "save-close")
	hitWorkspaceSaveCancel  = tree.ID(workspaceHits, "save-cancel")
	hitWorkspaceSaveSubmit  = tree.ID(workspaceHits, "save-submit")
	hitWorkspaceSaveName    = tree.ID(workspaceHits, "save-name")
)

// workspaceSave is the small dialog that turns one running temporary workspace
// into a reusable template. The workspace remains open after saving.
type workspaceSave struct {
	workspace      layoutcore.WorkspaceID
	layout         layoutcore.LayoutSpec
	name           text.Editor
	error          string
	errorSelection ui.TextSelectionState // what the user selected of error, to copy it
	// nameField is the page's handle on the same editor the dialog reads.
	nameField ui.Field
}

func (state *State) openWorkspaceSave(workspace layoutcore.WorkspaceID) {
	if _, temporary := state.temporaryWorkspaceLayouts[workspace]; !temporary {
		return
	}
	index, ok := state.workspaceTab(workspace)
	if !ok {
		return
	}
	state.workspaceSave = workspaceSave{workspace: workspace, layout: state.workspaceLayoutSpec(workspace)}
	state.workspaceSave.nameField.Bind(&state.workspaceSave.name)
	state.workspaceSave.name.Insert(state.tabBaseLabel(state.workspaceTabs[index]))
	state.workspaceSave.name.SetSelection(text.Range{End: state.workspaceSave.name.RuneCount()})
	state.modal = modalWorkspaceSave
}

func (state *State) clickWorkspaceSave(id gfx.ID) {
	switch id {
	case hitWorkspaceSaveDismiss, hitWorkspaceSaveClose, hitWorkspaceSaveCancel:
		state.closeModal()
	case hitWorkspaceSaveSubmit:
		state.submitWorkspaceSave()
	}
}

// submitWorkspaceSave records only terminal references, their current visual
// order, and the temporary workspace's live layout.
func (state *State) submitWorkspaceSave() {
	save := &state.workspaceSave
	hostIDs, err := state.workspaceSaveHostCatalogIDs(save.workspace)
	if err != nil {
		save.error = state.workspaceSaveCompositionError(err)
		return
	}
	save.layout = state.workspaceLayoutSpec(save.workspace)
	template, err := NewWorkspaceTemplate(strings.TrimSpace(save.name.String()), hostIDs, save.layout)
	if err != nil {
		save.error = state.workspaceSaveTemplateError(err)
		return
	}
	template.Commands = make(map[string]WorkspaceCommand)
	for _, pane := range state.deck.Panes(save.workspace, nil) {
		if session, ok := state.sessionByIDPointer(uint32(pane.SessionID)); ok && workspaceCommandHost(session.host) && session.workspaceCommand.Command != "" {
			template.Commands[workspaceHostReference(session.host)] = session.workspaceCommand
		}
	}
	if len(template.Commands) == 0 {
		template.Commands = nil
	}
	previousTemplates := state.templates
	previousSelected := state.selectedWorkspaceTemplateID
	previousExpanded := state.workspaceLibraryExpanded
	previousTemporaryLayout, hadTemporary := state.temporaryWorkspaceLayouts[save.workspace]
	state.templates = append(state.templates, template)
	state.selectedWorkspaceTemplateID = template.ID
	state.workspaceLibraryExpanded = true
	delete(state.temporaryWorkspaceLayouts, save.workspace)
	previousBroadcast := state.broadcastScope()
	previousStatus := state.status
	state.clearBroadcast()
	state.status = state.messages.Tools.StatusBroadcastOff
	previousSection := state.activeSection
	state.setActiveSection(sectionWorkspaces)
	if !state.saveResult() {
		state.templates = previousTemplates
		state.selectedWorkspaceTemplateID = previousSelected
		state.workspaceLibraryExpanded = previousExpanded
		if hadTemporary {
			state.temporaryWorkspaceLayouts[save.workspace] = previousTemporaryLayout
		}
		state.restoreBroadcast(previousBroadcast)
		state.status = previousStatus
		state.setActiveSection(previousSection)
		save.error = state.messages.WorkspaceSaveFailed
		return
	}
	if session, ok := state.sessionByIDPointer(state.activeSessionID); ok {
		state.releaseIdleSFTP(session)
	}
	state.closeModal()
	state.showActionInfo(
		state.messages.WorkspaceLibraryTitle,
		fmt.Sprintf(state.messages.WorkspaceDraftSavedFmt, template.Name),
	)
}

func (state *State) workspaceSaveCompositionError(err error) string {
	switch {
	case errors.Is(err, ErrWorkspaceSaveEmptyPane):
		return state.messages.WorkspaceDraftEmptyPane
	case errors.Is(err, ErrWorkspaceSaveMissingSession):
		return state.messages.WorkspaceDraftMissingSession
	case errors.Is(err, ErrWorkspaceSaveMissingHost):
		return state.messages.WorkspaceDraftMissingHost
	case errors.Is(err, ErrWorkspaceSaveDuplicateHost):
		return state.messages.WorkspaceDraftDuplicateHost
	default:
		return state.messages.WorkspaceSaveFailed
	}
}

func (state *State) workspaceSaveTemplateError(err error) string {
	switch {
	case errors.Is(err, ErrWorkspaceTemplateName):
		return state.messages.WorkspaceDraftNameRequired
	case errors.Is(err, ErrWorkspaceTemplateDupID):
		return state.messages.WorkspaceDraftDuplicateHost
	case errors.Is(err, ErrWorkspaceTemplateHosts), errors.Is(err, ErrWorkspaceTemplateHostID):
		return state.messages.WorkspaceDraftHostsRequired
	default:
		return state.messages.WorkspaceSaveFailed
	}
}

func (state *State) workspaceSaveHostCatalogIDs(workspace layoutcore.WorkspaceID) ([]string, error) {
	hostIDs := make([]string, 0, maxWorkspaceTemplateHosts)
	seen := make(map[string]struct{}, maxWorkspaceTemplateHosts)
	for _, pane := range state.deck.Panes(workspace, nil) {
		if pane.SessionID == 0 {
			return nil, ErrWorkspaceSaveEmptyPane
		}
		session, ok := state.sessionByIDPointer(uint32(pane.SessionID))
		if !ok {
			return nil, ErrWorkspaceSaveMissingSession
		}
		hostID := workspaceHostReference(session.host)
		if hostID == "" {
			return nil, ErrWorkspaceSaveMissingHost
		}
		if _, duplicate := seen[hostID]; duplicate {
			return nil, ErrWorkspaceSaveDuplicateHost
		}
		seen[hostID] = struct{}{}
		hostIDs = append(hostIDs, hostID)
	}
	if len(hostIDs) == 0 {
		return nil, ErrWorkspaceTemplateHosts
	}
	if len(hostIDs) > state.workspacePanes() {
		return nil, ErrWorkspaceTemplateHosts
	}
	return hostIDs, nil
}

// workspaceSaveBodyHeight is the dialog's body: the name field with its label
// and the room for the error under it.
const workspaceSaveBodyHeight = 92

// declareWorkspaceSave declares the save-as-template dialog in the window
// page: the name field and its buttons are page controls, so the page reads
// their clicks, the field serves the platform editor and the close/backdrop
// report the dismissal.
func (state *State) declareWorkspaceSave(c ui.C) {
	if state.modal != modalWorkspaceSave {
		return
	}
	messages := state.messages
	save := &state.workspaceSave
	description := ""
	if index, ok := state.workspaceTab(save.workspace); ok {
		description = fmt.Sprintf(messages.WorkspaceSaveDescriptionFmt, state.tabBaseLabel(state.workspaceTabs[index]),
			len(state.deck.Panes(save.workspace, nil)))
	}
	const width float32 = 500
	dialog := ui.Dialog(c, ui.DialogSpec{
		Title: messages.WorkspaceSaveTitle, Description: description,
		Width: width, Layer: dialogLayer,
		Scope: dialogScope, DismissID: hitWorkspaceSaveDismiss, CloseID: hitWorkspaceSaveClose,
		InitialFocusID: hitWorkspaceSaveName,
	})
	dialog.Body(func() {
		theme, metrics := c.Theme(), c.Theme().Metrics
		gap := metrics.GapItem / 2
		ui.Column(c).Height(workspaceSaveBodyHeight).Children(func() {
			ui.Column(c).Height(62).Children(func() {
				ui.Text(c, messages.WorkspaceDraftName).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).
					Color(theme.Foreground).LineHeight(metrics.FontSizeM + 4).Ellipsis()
				ui.TextField(c, &save.nameField, messages.WorkspaceDraftName, messages.WorkspaceDraftNamePlaceholder, ui.WithID(hitWorkspaceSaveName)).
					Height(metrics.ControlHeight).MarginSides(gap, 0, 0, 0)
				if save.error != "" {
					ui.TextSelectionArea(c, &save.errorSelection).Children(func() {
						ui.Text(c, save.error).FontSize(metrics.FontSizeM).Color(theme.Danger).
							LineHeight(metrics.FontSizeM+7).MarginSides(gap, 0, 0, 0)
					})
				}
			})
		})
	})
	dialog.Footer(func() {
		if ui.Button(c, messages.Cancel).Secondary().Shrink(0).Clicked() {
			c.After(func() { state.clickWorkspaceSave(hitWorkspaceSaveCancel) })
		}
		if ui.Button(c, messages.WorkspaceDraftSave).Shrink(0).Clicked() {
			c.After(func() { state.clickWorkspaceSave(hitWorkspaceSaveSubmit) })
		}
	})
	if dialog.Dismissed() {
		state.closeModal()
	}
}

func (state *State) workspaceSaveKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if state.modal != modalWorkspaceSave {
		return gfx.EventResult{}, false
	}
	if event.Key == gfx.KeyEscape && !event.Repeat {
		state.closeModal()
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	if event.Key != gfx.KeyEnter || event.Repeat ||
		(event.Target != hitWorkspaceSaveName && event.Target != hitWorkspaceSaveSubmit) {
		return gfx.EventResult{}, false
	}
	if editor := state.EditorFor(event.Target); editor != nil {
		if _, composing := editor.Composition(); composing {
			return gfx.EventResult{}, false
		}
	}
	state.submitWorkspaceSave()
	return gfx.EventResult{Handled: true, Repaint: true}, true
}
