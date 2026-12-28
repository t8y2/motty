package workbench

import (
	"slices"

	"github.com/vivaui/viva/ui"
	"motty/internal/localshell"
)

// hitDialogLocalShell chooses the shell program a local host starts. The
// startup folder and command controls are shared with the WSL host form.
var hitDialogLocalShell = tree.ID(hostProtocolUiHits, "local-shell")

// declareLocalHostEndpoint declares the shell choice of a local shell host in
// the endpoint block. It offers the shells this computer has that are not WSL
// distributions: those have their own protocol and form.
func (state *State) declareLocalHostEndpoint(slots *hostEndpointSlots, height float32) {
	editor, m := &state.editor, state.messages.LocalShell
	form := &editor.form
	if !state.localShellMenu.loaded {
		state.refreshLocalShells()
	}
	choices := append(form.localShellChoices[:0], "")
	seen := func(program string) bool {
		key := localStartupKey(program)
		return slices.ContainsFunc(choices, func(choice string) bool { return localStartupKey(choice) == key })
	}
	for _, choice := range state.localShellMenu.choices {
		if choice.Path == "" || seen(choice.Path) {
			continue
		}
		if _, wsl := localshell.WSLDistro(choice.Path); wsl {
			continue
		}
		choices = append(choices, choice.Path)
	}
	// A host synced from another computer may keep a shell this one does not
	// list; it stays selectable and fails only when its tab starts.
	if editor.localShell != "" && !seen(editor.localShell) {
		choices = append(choices, editor.localShell)
	}
	form.localShellChoices = choices
	ui.Row().Height(height).Gap(8).Children(func() {
		slots.address = ui.Slot().Grow(1)
		slots.address.Children(func() {
			ui.FormField(&form.localShellField, m.Shell).FillWidth().Height(height).Children(func() {
				form.localShellBox = ui.Select(&editor.localShell, choices, state.localShellChoiceLabel).Label(m.Shell)
				if form.localShellBox.Changed() {
					state.dialogError = ""
				}
			})
		})
	})
}

// localShellChoiceLabel names a shell program in the local host form: the
// default shell for empty, otherwise the name this computer's shell menus give
// it, or its file name for one that is not listed.
func (state *State) localShellChoiceLabel(program string) string {
	if program == "" {
		return state.messages.LocalShell.DefaultShell
	}
	key := localStartupKey(program)
	for _, choice := range state.localShellMenu.choices {
		if localStartupKey(choice.Path) == key {
			return choice.Name
		}
	}
	return localShellBaseName(program)
}

// declareLocalStartupFields declares the startup folder and startup command
// rows shared by local shell and WSL hosts.
func (state *State) declareLocalStartupFields(height float32, directoryLabel, directoryHint, commandLabel string) {
	editor, form := &state.editor, &state.editor.form
	directory := ui.Slot().Height(height)
	// The folder is a path: the keyboard's entry into it selects the whole
	// value, so a paste replaces it (#3549).
	state.declareHostPathField(directory, &form.startupDirectoryField, hitDialogStartupDirectory, &editor.startupDirectory, directoryLabel, directoryHint, height)
	command := ui.Slot().Height(height)
	state.declareHostTextField(command, &form.startupCommandField, hitDialogStartupCommand, &editor.startupCommand, commandLabel, "", false, height)
}

// declareLocalHostAdvanced declares the Advanced rows of a local shell host:
// its startup folder and command, and the recording switches.
func (state *State) declareLocalHostAdvanced(height float32) {
	m := state.messages.LocalShell
	state.declareLocalStartupFields(height, m.Directory, m.DirectoryHint, m.StartupCommand)
	state.declareDialogCheck(hitDialogNoHistory, state.messages.History.HostNoRecord, state.editor.noHistory, 6, 6)
	state.declareDialogCheck(hitDialogAutoRecord, state.messages.Tools.AutoRecord, state.editor.autoRecord, 6, 6)
}
