//go:build !js

package workbench

import (
	"errors"
	"fmt"

	"github.com/vivaui/viva/app"
	"motty/internal/sessionimport"
)

func (state *State) importUniterm() {
	m := state.messages.Tools
	state.modal = modalNone
	title := fmt.Sprintf(m.ImportPickerFmt, importClientName(sessionimport.UniTerm))
	paths, err := state.options.OpenFiles(app.OpenFileOptions{Title: title, AllowMultiple: true, ShowHiddenFiles: true})
	if errors.Is(err, app.ErrCanceled) || err == nil && len(paths) == 0 {
		state.status = m.ImportCanceled
		return
	}
	if err != nil {
		state.showActionFailure(title, err, state.messages.ActionFeedback.FilePickerFailed)
		return
	}
	if len(paths) > 1 {
		state.readSessionImport(sessionimport.UniTerm, paths, sessionimport.ParseOptions{}, false)
		return
	}
	source, err := sessionimport.OpenUnitermExport(paths[0])
	if err != nil {
		state.showFileReadFailure(title, err, fmt.Sprintf(state.messages.ActionFeedback.ImportSessionsFailedFmt, "UniTerm"))
		return
	}
	if source.RequiresUnlock() {
		state.promptUnitermUnlock(source)
		return
	}
	state.importUnitermConnections(source)
}

func (state *State) importUnitermConnections(source *sessionimport.UnitermExport) {
	result, err := source.ReadConnections()
	if err != nil {
		m := state.messages.Tools
		state.showFileReadFailure(fmt.Sprintf(m.ImportPickerFmt, "UniTerm"), err,
			fmt.Sprintf(state.messages.ActionFeedback.ImportSessionsFailedFmt, "UniTerm"))
		return
	}
	state.prepareSessionImport(sessionimport.UniTerm, result, false)
}

func (state *State) promptUnitermUnlock(source *sessionimport.UnitermExport) {
	m := state.messages.Tools
	form := formDialog{
		title: m.UnitermVaultTitle, description: m.UnitermVaultDescription, submit: m.UnitermVaultUnlock,
		run: func(state *State, form *formDialog) string {
			exportPassword := []byte(form.value(0))
			form.set(0, "")
			defer clear(exportPassword)
			if len(exportPassword) == 0 {
				return m.UnitermVaultPassword
			}
			result, err := source.Unlock(exportPassword)
			if errors.Is(err, sessionimport.ErrUnitermUnlock) {
				return m.UnitermVaultUnlockFailed
			}
			if err != nil {
				return m.UnitermVaultReadFailed
			}
			state.closeModal()
			state.prepareSessionImport(sessionimport.UniTerm, result, false)
			return ""
		},
	}
	form.backLabel = m.UnitermVaultSkip
	form.back = func(state *State, _ *formDialog) {
		state.importUnitermConnections(source)
	}
	state.openForm(form, formField{label: m.UnitermVaultPassword, secure: true})
}
