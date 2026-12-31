package workbench

import (
	"fmt"
	"slices"

	"github.com/vivaui/viva/ui"
)

// editorSelect chooses the editor for files and folders.
type editorSelect struct {
	// choices starts with Motty, followed by the system app and other editors on desktop.
	// Known editors stay visible so a URL scheme that registers on first launch
	// does not make the editor appear unsupported.
	choices []ExternalEditor
	loaded  bool
}

// refreshEditors lists every editor this build knows. Some applications, such as
// VS Code on Windows, register their URL scheme only after they have started;
// hiding them until then makes a supported editor look unavailable.
func (state *State) refreshEditors() {
	menu := &state.editorMenu
	menu.choices, menu.loaded = []ExternalEditor{editorMotty}, true
	if browserPlatform() {
		return
	}
	menu.choices = append(menu.choices, editorNone)
	for _, info := range editors {
		menu.choices = append(menu.choices, info.id)
	}
	if customEditorChoice() || state.defaultEditor == editorCustom {
		menu.choices = append(menu.choices, editorCustom)
	}
}

func (state *State) editorSelected() int {
	if _, known := editorByID(state.defaultEditor); !known && state.defaultEditor != editorNone && state.defaultEditor != editorCustom && state.defaultEditor != editorMotty {
		return -1
	}
	return slices.Index(state.editorMenu.choices, state.defaultEditor)
}

// editorChoiceName is how the select calls a choice.
func (state *State) editorChoiceName(editor ExternalEditor) string {
	if editor == editorNone {
		return state.messages.Tools.FilesEditorNone
	}
	if editor == editorMotty {
		return state.messages.Tools.FilesEditorMotty
	}
	return editor.name(state.messages.Tools)
}

// editorInstalled is false for a saved editor that the system has no application
// for.
func (state *State) editorInstalled(editor ExternalEditor) bool {
	info, known := editorByID(editor)
	if !known {
		return true
	}
	available, err := state.options.SchemeHandlerAvailable(info.scheme)
	return available || err != nil
}

func (state *State) settingsEditorDescription() string {
	_, known := editorByID(state.defaultEditor)
	if !state.defaultEditorOpensFiles && (known || state.defaultEditor == editorCustom) {
		return state.messages.Tools.FilesEditorReselect
	}
	if state.defaultEditor == editorCustom {
		return state.messages.Tools.FilesEditorCustomDescription
	}
	if known || state.defaultEditor == editorNone || state.defaultEditor == editorMotty {
		return state.messages.Tools.FilesEditorDescription
	}
	return fmt.Sprintf(state.messages.Tools.FilesEditorUnknownFmt, state.defaultEditor)
}

func (state *State) paintEditorSetting(page *settingsPage) {
	m, menu := state.messages.Tools, &state.editorMenu
	if !menu.loaded {
		state.refreshEditors()
	}
	previous, previousPath, previousOpens := state.defaultEditor, state.customEditorPath, state.defaultEditorOpensFiles
	hint := ""
	if state.editorSelected() >= 0 && !state.editorInstalled(state.defaultEditor) {
		hint = m.FilesEditorNotFound
	}
	// Confirming a choice here also records that the editor opens files, so the
	// row names both fields.
	page.editing("default_editor", "default_editor_opens_files")
	controlWidth := max(min(float32(300), max(float32(190), page.width*0.40)), 0)
	controlWidth = min(controlWidth, max(page.width-60, 0))
	page.lineWith(m.FilesEditor, state.settingsEditorDescription(), controlWidth, func() {
		selector := ui.Select(&state.defaultEditor, menu.choices, state.editorChoiceName).Label(m.FilesEditor).Width(controlWidth)
		if state.editorSelected() < 0 {
			selector = selector.Placeholder(string(state.defaultEditor))
		}
		selector = selector.Hint(hint)
		// A click on the editor already shown is still a choice: a migrated
		// profile keeps Motty for double-clicks until the user confirms this row.
		if _, picked := selector.Picked(); picked {
			ui.After(func() { state.confirmDefaultEditor(previous, previousPath, previousOpens) })
		}
	})
}

func (state *State) confirmDefaultEditor(previous ExternalEditor, previousPath string, previousOpens bool) {
	// The custom editor asks for a program first; without one the choice is undone.
	if state.defaultEditor == editorCustom && previous != editorCustom {
		if !state.chooseCustomEditor() {
			state.defaultEditor, state.customEditorPath, state.defaultEditorOpensFiles = previous, previousPath, previousOpens
		}
		return
	}
	if state.defaultEditor != previous || !state.defaultEditorOpensFiles {
		state.defaultEditorOpensFiles = true
		state.save()
	}
}
