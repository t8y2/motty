package workbench

import (
	"slices"

	layoutcore "motty/internal/workspace"
)

const maxClosedLocalTabs = 10

// Keep only the data needed to start fresh shells in this window. Never
// retain a Session, its scrollback or a command from the closed tab.
type closedLocalTab struct {
	title    string
	identity workspaceLaunchIdentity
	layout   layoutcore.LayoutSpec
	panes    []closedLocalPane
}

type closedLocalPane struct {
	label, shell, directory string
}

func (state *State) rememberClosedLocalTab(id layoutcore.WorkspaceID) {
	index, ok := state.workspaceTab(id)
	if !ok {
		return
	}
	tab := state.workspaceTabs[index]
	panes := state.deck.Panes(id, nil)
	if len(panes) == 0 {
		return
	}
	closed := closedLocalTab{title: tab.Title}
	closed.identity.named = tab.Named
	for i, pane := range panes {
		session, ok := state.sessionByIDPointer(uint32(pane.SessionID))
		// A mixed tab would either reconnect a remote host or lose panes.
		if !ok || session.host.ID != localHostID || session.containerCommand != "" {
			return
		}
		closed.panes = append(closed.panes, closedLocalPane{
			label: session.host.Label, shell: session.host.localShell, directory: session.localDirectory,
		})
		if session.customTitle {
			if closed.identity.paneTitles == nil {
				closed.identity.paneTitles = make(map[int]string)
			}
			closed.identity.paneTitles[i] = session.Title
		}
	}
	// Use the live layout even if the user rearranged the original workspace.
	closed.layout = state.workspaceLayoutSpec(id)
	if state.workspaceManaged(id) {
		closed.identity.managedLayout = closed.layout
	}
	if _, temporary := state.temporaryWorkspaceLayouts[id]; temporary {
		closed.identity.temporary = true
		closed.identity.temporaryLayout = closed.layout
	}
	if len(state.closedLocalTabs) == maxClosedLocalTabs {
		state.closedLocalTabs = slices.Delete(state.closedLocalTabs, 0, 1)
	}
	state.closedLocalTabs = append(state.closedLocalTabs, closed)
}

func (state *State) reopenLocalTab() {
	last := len(state.closedLocalTabs) - 1
	if last < 0 {
		return
	}
	tab := state.closedLocalTabs[last]
	plan := WorkspaceLaunchPlan{Layout: tab.layout}
	for _, pane := range tab.panes {
		host := localHost(pane.label)
		host.localShell = pane.shell
		plan.Hosts = append(plan.Hosts, host)
		plan.localDirectories = append(plan.localDirectories, pane.directory)
	}
	id, _, err := state.launchWorkspaceWithIdentity(plan, tab.title, tab.identity)
	if err != nil {
		detail := state.messages.WorkspaceTemplateApplyFailed
		if err == ErrWorkspaceLaunchFull {
			detail = state.workspaceLimitMessage()
		}
		state.showActionFailure(state.messages.ReopenLocalTab, err, detail)
		return
	}
	state.closedLocalTabs = slices.Delete(state.closedLocalTabs, last, last+1)
	state.fitWorkspaceTerminals(id)
}
