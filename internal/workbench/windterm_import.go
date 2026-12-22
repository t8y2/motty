//go:build !js

package workbench

import (
	"errors"
	"fmt"

	"github.com/vivaui/viva/app"
	"motty/internal/sessionimport"
)

func (state *State) importWindTerm() {
	m := state.messages.Tools
	state.modal = modalNone
	title := fmt.Sprintf(m.ImportPickerFmt, importClientName(sessionimport.WindTerm))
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
		state.readSessionImport(sessionimport.WindTerm, paths, sessionimport.ParseOptions{}, false)
		return
	}
	source, err := sessionimport.OpenWindTermSessions(paths[0])
	if err != nil {
		state.showFileReadFailure(title, err, fmt.Sprintf(state.messages.ActionFeedback.ImportSessionsFailedFmt, "WindTerm"))
		return
	}
	if source.RequiresUnlock() {
		state.promptWindTermUnlock(source)
		return
	}
	state.importWindTermSessions(source)
}

func (state *State) importWindTermSessions(source *sessionimport.WindTermSessions) {
	result, err := source.Read()
	if err != nil {
		m := state.messages.Tools
		state.showFileReadFailure(fmt.Sprintf(m.ImportPickerFmt, "WindTerm"), err,
			fmt.Sprintf(state.messages.ActionFeedback.ImportSessionsFailedFmt, "WindTerm"))
		return
	}
	state.prepareSessionImport(sessionimport.WindTerm, result, false)
}

func (state *State) promptWindTermUnlock(source *sessionimport.WindTermSessions) {
	m := state.messages.Tools
	form := formDialog{
		title: m.WindTermVaultTitle, description: m.WindTermVaultDescription, submit: m.WindTermVaultUnlock,
		run: func(state *State, form *formDialog) string {
			master := []byte(form.value(0))
			form.set(0, "")
			defer clear(master)
			if len(master) == 0 {
				return m.WindTermVaultPassword
			}
			result, err := source.Unlock(master)
			if errors.Is(err, sessionimport.ErrWindTermUnlock) {
				return m.WindTermVaultUnlockFailed
			}
			if err != nil {
				return m.WindTermVaultReadFailed
			}
			state.closeModal()
			state.prepareSessionImport(sessionimport.WindTerm, result, false)
			return ""
		},
	}
	form.backLabel = m.WindTermVaultSkip
	form.back = func(state *State, _ *formDialog) {
		state.importWindTermSessions(source)
	}
	state.openForm(form, formField{label: m.WindTermVaultPassword, secure: true})
}
