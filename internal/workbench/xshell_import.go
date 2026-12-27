//go:build !js

package workbench

import (
	"errors"
	"fmt"
	"strings"

	"github.com/vivaui/viva/app"
	"motty/internal/sessionimport"
)

// xshellDefaultUserSID is a package seam so tests can verify both prefilled
// Windows credentials and manual entry without depending on the host OS.
var xshellDefaultUserSID = sessionimport.CurrentWindowsUserSID

func (state *State) importXshell(folder bool) {
	m := state.messages.Tools
	state.modal = modalNone
	name := importClientName(sessionimport.Xshell)
	var (
		paths []string
		title string
		err   error
	)
	if folder {
		title = fmt.Sprintf(m.ImportFolderPickerFmt, name)
		var dir string
		dir, err = state.options.OpenDirectory(app.OpenDirectoryOptions{Title: title, ShowHiddenFiles: true})
		if err == nil && dir != "" {
			paths = []string{dir}
		}
	} else {
		title = fmt.Sprintf(m.ImportPickerFmt, name)
		paths, err = state.options.OpenFiles(app.OpenFileOptions{
			Title: title, AllowMultiple: true, ShowHiddenFiles: true,
		})
	}
	if errors.Is(err, app.ErrCanceled) || err == nil && len(paths) == 0 {
		state.status = m.ImportCanceled
		return
	}
	if err != nil {
		state.showActionFailure(title, err, state.messages.ActionFeedback.FilePickerFailed)
		return
	}
	source, err := sessionimport.OpenXshell(paths)
	if err != nil {
		fallback := fmt.Sprintf(state.messages.ActionFeedback.ImportSessionsFailedFmt, name)
		if folder {
			fallback = fmt.Sprintf(state.messages.ActionFeedback.ImportFolderFailedFmt, name)
		}
		state.showFileReadFailure(fmt.Sprintf(m.ImportPickerFmt, name), err, fallback)
		return
	}
	if source.RequiresUnlock() {
		state.promptXshellUnlock(source)
		return
	}
	state.importXshellConnections(source)
}

func (state *State) importXshellConnections(source *sessionimport.XshellSessions) {
	result, err := source.Read()
	if err != nil {
		m := state.messages.Tools
		state.showFileReadFailure(fmt.Sprintf(m.ImportPickerFmt, "Xshell"), err,
			fmt.Sprintf(state.messages.ActionFeedback.ImportSessionsFailedFmt, "Xshell"))
		return
	}
	state.prepareSessionImport(sessionimport.Xshell, result, false)
}

func (state *State) promptXshellUnlock(source *sessionimport.XshellSessions) {
	m := state.messages.Tools
	form := formDialog{
		title: m.XshellVaultTitle, description: m.XshellVaultDescription, submit: m.XshellVaultUnlock,
		run: func(state *State, form *formDialog) string {
			master := []byte(form.value(0))
			form.set(0, "")
			defer clear(master)
			userName := strings.TrimSpace(form.value(1))
			sid := strings.TrimSpace(form.value(2))
			if len(master) == 0 && (userName == "" || sid == "") {
				return m.XshellVaultNeedCredentials
			}
			result, err := source.Unlock(sessionimport.XshellUnlockKey{
				MasterPassword: master,
				UserName:       userName,
				SID:            sid,
			})
			if errors.Is(err, sessionimport.ErrXshellUnlock) {
				return m.XshellVaultUnlockFailed
			}
			if err != nil {
				return m.XshellVaultReadFailed
			}
			state.closeModal()
			state.prepareSessionImport(sessionimport.Xshell, result, false)
			return ""
		},
	}
	form.backLabel = m.XshellVaultSkip
	form.back = func(state *State, _ *formDialog) {
		state.importXshellConnections(source)
	}
	opened := state.openForm(form,
		formField{label: m.XshellVaultMasterPassword, placeholder: m.XshellVaultMasterPlaceholder, secure: true},
		formField{label: m.XshellVaultUserName, placeholder: m.XshellVaultUserNamePlaceholder},
		formField{label: m.XshellVaultSID, placeholder: m.XshellVaultSIDPlaceholder},
	)
	if defaultUser, defaultSID := xshellDefaultUserSID(); defaultUser != "" || defaultSID != "" {
		if defaultUser != "" {
			opened.set(1, defaultUser)
		}
		if defaultSID != "" {
			opened.set(2, defaultSID)
		}
	}
}
