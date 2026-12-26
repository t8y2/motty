package workbench

import (
	"errors"
	"fmt"
	"slices"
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

// workspaceSave turns a tab into a reusable template without closing it.
type workspaceSave struct {
	workspace      layoutcore.WorkspaceID
	layout         layoutcore.LayoutSpec
	name           text.Editor
	error          string
	errorSelection ui.TextSelectionState // what the user selected of error, to copy it
	// nameField is the page's handle on the same editor the dialog reads.
	nameField ui.Field
}

// Temporary workspaces already have a Save action, with guidance for
// incomplete panes. Offer it on ordinary tabs when every pane can reopen.
func (state *State) canSaveWorkspace(workspace layoutcore.WorkspaceID) bool {
	if _, temporary := state.temporaryWorkspaceLayouts[workspace]; temporary {
		return true
	}
	if state.workspaceManaged(workspace) {
		return false
	}
	_, err := state.workspaceSaveComposition(workspace)
	return err == nil
}

func (state *State) openWorkspaceSave(workspace layoutcore.WorkspaceID) {
	if !state.canSaveWorkspace(workspace) {
		return
	}
	index, ok := state.workspaceTab(workspace)
	if !ok {
		return
	}
	state.workspaceSave = workspaceSave{workspace: workspace, layout: state.workspaceLayoutSpec(workspace)}
	state.workspaceSave.nameField.Bind(&state.workspaceSave.name)
	name := state.tabBaseLabel(state.workspaceTabs[index])
	state.workspaceSave.name.Insert(truncateRunes(name, maxWorkspaceTemplateNameRunes))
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

// submitWorkspaceSave records the live layout and per-pane startup settings.
func (state *State) submitWorkspaceSave() {
	save := &state.workspaceSave
	composition, err := state.workspaceSaveComposition(save.workspace)
	if err != nil {
		save.error = state.workspaceSaveCompositionError(err)
		return
	}
	save.layout = state.workspaceLayoutSpec(save.workspace)
	template, err := composition.template(strings.TrimSpace(save.name.String()), save.layout)
	if err != nil {
		save.error = state.workspaceSaveTemplateError(err)
		return
	}
	previousTemplates := state.templates
	previousSelected := state.selectedWorkspaceTemplateID
	previousExpanded := state.workspaceLibraryExpanded
	previousTemporaryLayout, hadTemporary := state.temporaryWorkspaceLayouts[save.workspace]
	state.templates = append(state.templates, template)
	state.selectedWorkspaceTemplateID = template.ID
	state.workspaceLibraryExpanded = true
	previousBroadcast := state.broadcastScope()
	previousStatus, previousSection := state.status, state.activeSection
	if hadTemporary {
		delete(state.temporaryWorkspaceLayouts, save.workspace)
		state.clearBroadcast()
		state.status = state.messages.Tools.StatusBroadcastOff
		state.setActiveSection(sectionWorkspaces)
	}
	if !state.saveResult() {
		state.templates = previousTemplates
		state.selectedWorkspaceTemplateID = previousSelected
		state.workspaceLibraryExpanded = previousExpanded
		if hadTemporary {
			state.temporaryWorkspaceLayouts[save.workspace] = previousTemporaryLayout
			state.restoreBroadcast(previousBroadcast)
			state.status = previousStatus
			state.setActiveSection(previousSection)
		}
		save.error = state.messages.WorkspaceSaveFailed
		return
	}
	if hadTemporary {
		if session, ok := state.sessionByIDPointer(state.activeSessionID); ok {
			state.releaseIdleSFTP(session)
		}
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
	case errors.Is(err, ErrWorkspaceTemplateDupID):
		return state.messages.WorkspaceDraftDuplicateHost
	default:
		return state.messages.WorkspaceSaveFailed
	}
}

func (state *State) workspaceSaveTemplateError(err error) string {
	switch {
	case errors.Is(err, ErrWorkspaceTemplateName):
		return state.messages.WorkspaceDraftNameRequired
	case errors.Is(err, ErrWorkspaceTemplateHosts), errors.Is(err, ErrWorkspaceTemplateHostID):
		return state.messages.WorkspaceDraftHostsRequired
	default:
		return state.messages.WorkspaceSaveFailed
	}
}

type workspaceComposition struct {
	hostIDs          []string
	commands         []WorkspaceCommand
	localDirectories []string
}

func (c workspaceComposition) template(name string, layout layoutcore.LayoutSpec) (WorkspaceTemplate, error) {
	template, err := NewWorkspaceTemplate(name, c.hostIDs, layout)
	if err != nil {
		return WorkspaceTemplate{}, err
	}
	template.setPaneCommands(c.commands)
	template.localDirectories = c.localDirectories
	return template, nil
}

func (state *State) workspaceSaveComposition(workspace layoutcore.WorkspaceID) (workspaceComposition, error) {
	panes := state.deck.Panes(workspace, nil)
	if len(panes) == 0 || len(panes) > state.workspacePanes() {
		return workspaceComposition{}, ErrWorkspaceTemplateHosts
	}
	_, temporary := state.temporaryWorkspaceLayouts[workspace]
	hostIDs := make([]string, 0, len(panes))
	commands := make([]WorkspaceCommand, 0, len(panes))
	var directories []string
	for i, pane := range panes {
		if pane.SessionID == 0 {
			return workspaceComposition{}, ErrWorkspaceSaveEmptyPane
		}
		session, ok := state.sessionByIDPointer(uint32(pane.SessionID))
		if !ok {
			return workspaceComposition{}, ErrWorkspaceSaveMissingSession
		}
		// Moving a typed connection between windows can remap HostID
		// by catalog ID. The original host still identifies a typed target.
		if session.host.ID == 0 || session.containerCommand != "" {
			return workspaceComposition{}, ErrWorkspaceSaveMissingHost
		}
		hostID := session.savedCatalogID()
		if session.host.ID == localHostID {
			hostID = workspaceHostReference(session.host)
			// Only the owning shell's trusted directory, never a file panel's path.
			if validLocalDirectory(session.localDirectory) {
				if directories == nil {
					directories = make([]string, len(panes))
				}
				directories[i] = session.localDirectory
			}
		} else {
			host, found := state.hostByCatalogID(hostID)
			if !found || (!temporary && (!workspaceHostEligible(session.host) || !workspaceHostEligible(host))) {
				return workspaceComposition{}, ErrWorkspaceSaveMissingHost
			}
			if !workspaceHostRepeatable(host) && slices.Contains(hostIDs, hostID) {
				return workspaceComposition{}, ErrWorkspaceTemplateDupID
			}
		}
		hostIDs = append(hostIDs, hostID)
		command := WorkspaceCommand{}
		if workspaceCommandHost(session.host) {
			command = session.workspaceCommand
		}
		commands = append(commands, command)
	}
	return workspaceComposition{hostIDs: hostIDs, commands: commands, localDirectories: directories}, nil
}

// workspaceSaveBodyHeight is the dialog's body: the name field with its label
// and the room for the error under it.
const workspaceSaveBodyHeight = 92

// declareWorkspaceSave declares the save-as-template dialog in the window
// page: the name field and its buttons are page controls, so the page reads
// their clicks, the field serves the platform editor and the close/backdrop
// report the dismissal.
func (state *State) declareWorkspaceSave() {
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
	dialog := ui.Dialog(ui.DialogSpec{
		Title: messages.WorkspaceSaveTitle, Description: description,
		Width: width, Layer: dialogLayer,
		Scope: dialogScope, DismissID: hitWorkspaceSaveDismiss, CloseID: hitWorkspaceSaveClose,
		InitialFocusID: hitWorkspaceSaveName,
	})
	dialog.Body(func() {
		theme, metrics := ui.PageTheme(), ui.PageTheme().Metrics
		gap := metrics.GapItem / 2
		ui.Column().Height(workspaceSaveBodyHeight).Children(func() {
			ui.Column().Height(62).Children(func() {
				ui.Text(messages.WorkspaceDraftName).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).
					Color(theme.Foreground).LineHeight(metrics.FontSizeM + 4).Ellipsis()
				ui.TextField(&save.nameField, messages.WorkspaceDraftName, messages.WorkspaceDraftNamePlaceholder, ui.WithID(hitWorkspaceSaveName)).
					Height(metrics.ControlHeight).MarginSides(gap, 0, 0, 0)
				if save.error != "" {
					ui.TextSelectionArea(&save.errorSelection).Children(func() {
						ui.Text(save.error).FontSize(metrics.FontSizeM).Color(theme.Danger).
							LineHeight(metrics.FontSizeM+7).MarginSides(gap, 0, 0, 0)
					})
				}
			})
		})
	})
	dialog.Footer(func() {
		if ui.Button(messages.Cancel).Secondary().Shrink(0).Clicked() {
			ui.After(func() { state.clickWorkspaceSave(hitWorkspaceSaveCancel) })
		}
		if ui.Button(messages.WorkspaceDraftSave).Primary().Shrink(0).Clicked() {
			ui.After(func() { state.clickWorkspaceSave(hitWorkspaceSaveSubmit) })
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
