package workbench

import (
	"fmt"

	"github.com/vivaui/viva/ui"
)

// maxLoginSnippet bounds the snippet loaded at login: it is uploaded with the
// shell integration, which has a few seconds to reach the server.
const maxLoginSnippet = 128 << 10

// loginSnippet is the text of the snippet the host loads into its shells, or
// why it cannot be loaded.
func (state *State) loginSnippet(host Host) (script, problem string) {
	if host.LoginSnippet == "" {
		return "", ""
	}
	m := state.messages.Tools
	index := state.snippetIndexByRecordID(host.LoginSnippet)
	if index < 0 {
		return "", m.LoginSnippetMissing
	}
	// Binding a snippet to a host makes it that host's alone, whichever hosts
	// chose it before.
	if state.snippets.list[index].BoundHost != "" {
		return "", m.LoginSnippetBound
	}
	script = state.snippets.list[index].Command
	if len(script) > maxLoginSnippet {
		return "", fmt.Sprintf(m.LoginSnippetTooLargeFmt, maxLoginSnippet>>10)
	}
	return script, ""
}

// declareHostLoginSnippet declares the host form's login snippet row. A host
// that takes no shell integration keeps its choice, with the reason it is off.
func (state *State) declareHostLoginSnippet(rowHeight float32) {
	m, editor := state.messages.Tools, &state.editor
	form := &editor.form
	label := m.LoginSnippetField
	disabled := state.shellIntegrationOff || editor.noShellIntegration || editor.interactiveOnly || editor.deviceConsole || editor.expect.enabled
	if disabled {
		label = m.LoginSnippetUnavailable
	}
	ui.FormField(&form.snippetField, label).FillWidth().Height(rowHeight).Children(func() {
		form.snippetBox = state.declareLoginSnippetPicker(&editor.loginSnippet, label).
			Hit(hitDialogLoginSnippet, label).Disabled(disabled)
		if form.snippetBox.Changed() {
			state.dialogError = ""
		}
	})
}

// declareLoginSnippetPicker offers the snippets by name, with their group. One
// bound to a host is for that host alone and is not offered. A chosen snippet
// that was deleted, or was not synced to this device, stays in the list under a
// name that says so.
func (state *State) declareLoginSnippetPicker(value *string, label string) ui.Box {
	choices := make([]string, 0, len(state.snippets.list)+1)
	found := *value == ""
	for i := range state.snippets.list {
		entry := &state.snippets.list[i]
		if entry.BoundHost == "" || entry.recordID == *value {
			choices = append(choices, entry.recordID)
			found = found || entry.recordID == *value
		}
	}
	if !found {
		choices = append(choices, *value)
	}
	m := state.messages.Tools
	return ui.Combobox(value, choices, nil, label).
		Describe(func(i int) ui.ComboboxOption {
			index := state.snippetIndexByRecordID(choices[i])
			if index < 0 {
				return ui.ComboboxOption{Label: m.LoginSnippetMissing}
			}
			entry := &state.snippets.list[index]
			return ui.ComboboxOption{Label: entry.Name, Detail: entry.Group}
		}).
		Placeholder(m.LoginSnippetPlaceholder).Empty(m.SnippetPickerEmpty).Clearable()
}
