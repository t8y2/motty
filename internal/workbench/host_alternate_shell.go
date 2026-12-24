package workbench

import (
	"github.com/vivaui/viva/ui"
)

var hitDialogAlternateShell = tree.ID(hostProtocolUiHits, "alternate-shell")

// alternateShellRowHeight is the room the alternate shell row takes in an RDP
// host's form: its gap above, then the field with its label.
const alternateShellRowHeight = 12 + hostFormRowHeight

// declareAlternateShellRow lays out an RDP host's startup program field.
func (state *State) declareAlternateShellRow() {
	editor, m := &state.editor, state.messages.Desktop
	form := &editor.form
	ui.Slot().Height(12)
	ui.Row().Height(hostFormRowHeight).Gap(8).Children(func() {
		field := ui.Slot().Grow(1)
		state.declareHostTextField(field, &form.alternateShellField, hitDialogAlternateShell, &editor.alternateShell, m.AlternateShell, m.AlternateShellPlaceholder, false, hostFormRowHeight)
	})
}
