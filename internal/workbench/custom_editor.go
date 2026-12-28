package workbench

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
)

// customEditorChoice is customEditorSupported with a seam for the paint
// goldens: the Files page has a row for a custom executable only where one can
// be chosen, and a golden renders one platform's page everywhere. Choosing and
// running a custom editor stays limited to the platform build that supports it.
var customEditorChoice = customEditorSupported

func (state *State) chooseCustomEditor() bool {
	return chooseCustomEditorContext(state, context.Background())
}

// chooseCustomEditorContext ignores a selection after the requesting call ends.
func chooseCustomEditorContext(state *State, ctx context.Context) bool {
	if !customEditorSupported() {
		state.status = state.messages.Tools.FilesCustomEditorUnavailable
		return false
	}
	request := app.OpenFileOptions{Title: state.messages.Tools.FilesCustomEditorPicker}
	if pattern := customEditorFilterPattern(); pattern != "" {
		request.Filters = []app.FileFilter{{Name: state.messages.Tools.FilesCustomEditorFilter, Pattern: pattern}}
	}
	paths, err := state.options.OpenFiles(request)
	if errors.Is(err, app.ErrCanceled) {
		return false
	}
	if err != nil {
		state.status = state.messages.Tools.FilesCustomEditorPickerFailed
		return false
	}
	if len(paths) != 1 {
		return false
	}
	path := strings.TrimSpace(paths[0])
	if !validCustomEditorPath(path) {
		state.status = state.messages.Tools.FilesCustomEditorInvalid
		return false
	}
	if callEnded(ctx) {
		return false
	}
	previousPath, previousEditor, previousOpens := state.customEditorPath, state.defaultEditor, state.defaultEditorOpensFiles
	state.customEditorPath, state.defaultEditor, state.defaultEditorOpensFiles = path, editorCustom, true
	if !state.saveResult() {
		state.customEditorPath, state.defaultEditor, state.defaultEditorOpensFiles = previousPath, previousEditor, previousOpens
		return false
	}
	state.status = state.messages.Tools.FilesCustomEditorSaved
	return true
}

func (state *State) clearCustomEditor() {
	wasCustom := state.defaultEditor == editorCustom
	state.customEditorPath = ""
	if wasCustom {
		state.defaultEditor = editorMotty
		state.defaultEditorOpensFiles = true
	}
	state.save()
}

func validCustomEditorPath(value string) bool {
	if value == "" || !filepath.IsAbs(value) ||
		customEditorSupported() && !customEditorPathAllowed(value) {
		return false
	}
	for _, char := range value {
		if char < ' ' || char == '\x7f' {
			return false
		}
	}
	return true
}

func customEditorPathAllowed(value string) bool {
	return customEditorExtension() == "" || strings.EqualFold(filepath.Ext(value), customEditorExtension())
}

// openWithConfiguredEditor hands path to the editor the settings name. The
// answer is whether the handoff was set up: a custom executable is started
// detached, so neither this call nor the window thread its caller runs on waits
// for another application, and a start that fails afterwards is a toast instead
// of a return value nothing is there to read.
func (state *State) openWithConfiguredEditor(path string, origin *sftpWindow) error {
	switch state.defaultEditor {
	case editorCustom:
		if !customEditorChoice() {
			return errors.New(state.messages.Tools.FilesCustomEditorUnavailable)
		}
		if !validCustomEditorPath(state.customEditorPath) {
			return errors.New(state.messages.Tools.FilesCustomEditorInvalid)
		}
		state.startCustomEditor(state.customEditorPath, path, origin)
		return nil
	case editorVSCode, editorZed:
		return state.openFileInSchemeEditor(path, origin)
	default:
		return state.options.OpenPath(path)
	}
}

// openFileInSchemeEditor hands a local copy to VS Code or Zed. The URL uses the
// same file scheme as a local folder, and the launch runs in the background so
// the window thread does not wait on the other application.
func (state *State) openFileInSchemeEditor(path string, origin *sftpWindow) error {
	info, ok := editorByID(state.defaultEditor)
	if !ok {
		return state.options.OpenPath(path)
	}
	link, err := editorURI(state.defaultEditor, "", path)
	if err != nil {
		return err
	}
	open := state.options.OpenSchemeURL
	m := state.messages.Tools
	name := state.defaultEditor.name(m)
	title := fmt.Sprintf(m.FilesEditorOpenFailedTitleFmt, name)
	go func() {
		err := open(info.scheme, link)
		if err == nil {
			return
		}
		state.aiPost(func(*State) {
			state.fileOpenPathReason(origin, title, m.FilesEditorOpenFailedFmt, path, firstLines(err.Error(), 3), components.ToastError)
		})
	}()
	return nil
}

// startCustomEditor asks the launcher for the program in the background. The
// window thread must never spend another application's launch time: the launcher
// reports what the platform says about starting a program, and on macOS that is
// the handoff to an application that may be busy for as long as it likes.
func (state *State) startCustomEditor(executable, path string, origin *sftpWindow) {
	launch := state.options.LaunchCustomEditor
	m := state.messages.Tools
	name := state.defaultEditor.name(m)
	title := fmt.Sprintf(m.FilesEditorOpenFailedTitleFmt, name)
	go func() {
		err := launch(executable, path)
		if err == nil {
			return
		}
		state.aiPost(func(*State) {
			state.fileOpenPathReason(origin, title, m.FilesEditorOpenFailedFmt, path, firstLines(err.Error(), 3), components.ToastError)
		})
	}()
}
