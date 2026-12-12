package workbench

// openToolsWindow opens the containers management window on its primary tab.
func (state *State) openToolsWindow(session *Session) {
	state.openContainerToolsWindow(session)
}

// openContainerToolsWindow opens the dedicated Containers & Docker/Podman
// independent window for session.
func (state *State) openContainerToolsWindow(session *Session) {
	state.openRemoteToolsTab(session, remoteContainers, true)
}

// openProcessToolsWindow opens the dedicated Processes independent window for
// session.
func (state *State) openProcessToolsWindow(session *Session) {
	state.openRemoteToolsTab(session, remoteProcesses, true)
}
