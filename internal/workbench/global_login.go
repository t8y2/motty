package workbench

var hitSettingsGlobalLogin = tree.ID(settingsHits, "global-login-command")

func (state *State) openGlobalLoginForm() {
	var validationMessage string
	form := state.openForm(formDialog{
		refreshLabels: func(form *formDialog) {
			m := &state.messages.Tools
			form.title, form.description, form.submit = m.GlobalLoginCommand, m.GlobalLoginDescription, state.messages.KeySavePassphraseSubmit
			form.fields[0].label, form.fields[0].placeholder = m.LoginCommandField, m.LoginCommandPlaceholder
			// Only refresh our own validation result if it hasn't been replaced.
			if validationMessage != "" && form.dialogError == validationMessage {
				validationMessage = m.ErrLoginCommand
				form.dialogError = validationMessage
			}
		},
		run: func(state *State, form *formDialog) string {
			value := normalizeLoginCommand(form.value(0))
			if !validLoginCommand(value) {
				validationMessage = state.messages.Tools.ErrLoginCommand
				return validationMessage
			}
			if value != state.globalLoginCommand {
				state.globalLoginCommand = value
				state.save()
			}
			return ""
		},
	}, formField{multiline: true})
	form.refreshLabels(form)
	form.set(0, state.globalLoginCommand)
}

func (state *State) showGlobalLoginChoice() bool {
	e := &state.editor
	return e.protocol == protocolSSH && !e.bootTerminal() && !e.expect.enabled && !e.interactiveOnly && !e.deviceConsole &&
		(e.skipGlobalLogin || hasLoginCommand(state.globalLoginCommand))
}

// A host with only inherited commands may also need a custom prompt.
func (state *State) hostLoginPromptShown() bool {
	return state.editor.loginPromptShown() || (!state.editor.skipGlobalLogin && state.showGlobalLoginChoice())
}

// A quick connection can also have a catalog key. Only the actual saved
// host may inherit automatic input, never a menu, device or one-time link.
func (h Host) savedShellTarget() bool {
	return h.ID != 0 && h.CatalogID != "" && workspaceCommandHost(h) && !h.quickConnect &&
		h.linkOrigin == 0 && !h.interactiveOnly() && h.loginSteps == (savedLoginSteps{})
}

func (state *State) globalLoginFor(s *Session) string {
	if state.globalLoginCommand == "" || s.host.SkipGlobalLogin || !s.host.savedShellTarget() ||
		s.usesLoginSteps() || s.containerCommand != "" || s.mcpOwner != "" || s.mcpDuplicate != nil {
		return ""
	}
	h, ok := state.hostByCatalogID(s.host.CatalogID)
	if !ok || h.ID != s.host.ID || !h.savedShellTarget() || h.SkipGlobalLogin || !sameEndpoint(state.withAskedUser(s.host, h), s.host) {
		return ""
	}
	return state.globalLoginCommand
}
