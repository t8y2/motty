package workbench

// declareMenus declares the context menus that are open, in the window's page, over
// the dialogs. A menu is declared only while its state says it is open.
func (state *State) declareMenus() {
	state.declareHostMenu()
	state.declareHostGroupActions()
	state.declareHostBlankMenu()
	state.declareTerminalMenu()
	state.declareGhostMenu()
	state.declareSFTPMenu()
	state.declareTabMenu()
	state.declareWindowTabPicker()
	state.declareWorkspacePaneTools()
	state.declareToolbarDockMenu()
	state.declareAppNavigationMenu()
	state.declarePanelDockMenu()
	state.declareHistoryPanelMenu()
	state.declarePinnedSFTPMenu()
	state.declareSnippetMenu()
	state.declareLocalShellPicker()
	state.declareBroadcastMenu()
	state.declareEncodingMenu()
	state.declareWorkspaceTemplateMenu()
}
