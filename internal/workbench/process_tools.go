package workbench

// openToolsWindow opens the containers management window on its primary tab.
func (state *State) openToolsWindow(session *Session) {
	state.openContainerToolsWindow(session)
}

// openContainerToolsWindow opens or focuses the dedicated Containers &
// Docker/Podman surface for session.
func (state *State) openContainerToolsWindow(session *Session) {
	state.openRemoteToolsTab(session, remoteContainers, true)
}

// toggleContainerToolsWindow opens Containers, or toggles it closed when it is
// already docked and visible in the main window (toolbar button behavior).
func (state *State) toggleContainerToolsWindow(session *Session) {
	if state.toggleVisibleDockedRemoteTool(session, remoteModeContainers) {
		return
	}
	state.openRemoteToolsTab(session, remoteContainers, true)
}

// openProcessToolsWindow opens or focuses the dedicated Processes surface for
// session.
func (state *State) openProcessToolsWindow(session *Session) {
	state.openRemoteToolsTab(session, remoteProcesses, true)
}

// toggleProcessToolsWindow opens Processes, or toggles it closed when it is
// already docked and visible in the main window (toolbar button behavior).
func (state *State) toggleProcessToolsWindow(session *Session) {
	if state.toggleVisibleDockedRemoteTool(session, remoteModeProcesses) {
		return
	}
	state.openRemoteToolsTab(session, remoteProcesses, true)
}
