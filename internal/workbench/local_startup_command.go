package workbench

import (
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/localshell"
	"motty/internal/shellkind"
)

var (
	hitSettingsLocalStartupOpen = tree.ID(settingsHits, "settings-local-startup-open")
	hitLocalStartupClose        = tree.ID(settingsHits, "local-startup-close")
	hitLocalStartupCancel       = tree.ID(settingsHits, "local-startup-cancel")
	hitLocalStartupSubmit       = tree.ID(settingsHits, "local-startup-submit")
	hitLocalStartupDelete       = tree.ID(settingsHits, "local-startup-delete")
	hitLocalStartupDeleteCancel = tree.ID(settingsHits, "local-startup-delete-cancel")
	hitLocalStartupDeleteOK     = tree.ID(settingsHits, "local-startup-delete-confirm")
	hitLocalStartupField        = tree.ID(settingsHits, "local-startup-field")
	hitLocalStartupArgsField    = tree.ID(settingsHits, "local-startup-args-field")
	hitLocalStartupEnvField     = tree.ID(settingsHits, "local-startup-env-field")
	hitLocalStartupNameField    = tree.ID(settingsHits, "local-startup-name-field")
	hitLocalStartupProgramField = tree.ID(settingsHits, "local-startup-program-field")
)

// localShellEnvHeight is the room the environment variables area takes: its
// label and a few lines of NAME=value pairs.
const localShellEnvHeight = float32(104)

// localStartupWrongField names the field the dialog's error belongs to.
type localStartupWrongField uint8

const (
	localStartupWrongNone localStartupWrongField = iota
	localStartupWrongName
	localStartupWrongProgram
	localStartupWrongArgs
	localStartupWrongEnv
	localStartupWrongCommand
)

// localStartupDialog edits how one shell starts and, for a custom shell,
// what it is called, which program it runs and its icon. It is a dialog rather
// than rows of the settings page so the page stays short, and so all of it is
// changed in one place from either entry: the terminal settings and the Local
// Terminal menu.
type localStartupDialog struct {
	shell    localshell.Choice
	custom   bool // the shell is (or is becoming) one the user added
	creating bool // the custom shell has not been saved yet
	// confirmingDelete is the delete confirmation step of a saved custom shell.
	confirmingDelete bool
	// icon is the chosen icon of a custom shell; hostIconAuto follows the program.
	icon        hostIcon
	iconChoice  hostIcon
	iconChoices []hostIcon
	iconIcons   []gfx.Icon
	iconField   ui.FormFieldState
	// The drafts. They are not restricted: an invalid line stays visible with
	// an error instead of being silently rewritten, and Save refuses it.
	name          dialogField
	nameEditor    text.Editor
	program       dialogField
	programEditor text.Editor
	args          dialogField
	argsEditor    text.Editor
	env           dialogField
	envEditor     text.Editor
	command       dialogField
	commandEditor text.Editor
	wrong         localStartupWrongField
}

// takesArguments reports whether the dialog's shell is started as a program
// with arguments and an environment. A WSL distribution is started by wsl.exe,
// which owns how its login shell begins, so it has none to set.
func (dialog *localStartupDialog) takesArguments() bool {
	_, wsl := localshell.WSLDistro(dialog.shell.Path)
	return !wsl
}

// localStartupKey names a shell's settings in the saved maps. Windows
// executable paths and distribution names are case-insensitive; Unix paths
// keep their case so distinct installed programs do not share a command.
func localStartupKey(program string) string {
	if program != "" {
		if _, wsl := localshell.WSLDistro(program); !wsl {
			program = filepath.Clean(program)
		}
	}
	if runtime.GOOS == "windows" {
		return strings.ToLower(program)
	}
	return program
}

// localStartupCommand is the line typed once into a new shell of program, or "".
func (state *State) localStartupCommand(program string) string {
	command := state.localStartupCommands[localStartupKey(program)]
	if !validSingleLineCommand(command) {
		return ""
	}
	return strings.TrimSpace(command)
}

// setLocalStartupCommand stores the command for program, or forgets it when
// empty.
func (state *State) setLocalStartupCommand(program, command string) {
	if !validLocalShell(program) || !validSingleLineCommand(command) {
		return
	}
	program = localStartupKey(program)
	command = strings.TrimSpace(command)
	if state.localStartupCommands[program] == command {
		return
	}
	if command == "" {
		delete(state.localStartupCommands, program)
	} else {
		if state.localStartupCommands == nil {
			state.localStartupCommands = make(map[string]string)
		}
		state.localStartupCommands[program] = command
	}
	state.save()
}

// cleanLocalStartupCommands keeps the commands that could have come from the
// dialog. A shell this computer no longer detects is kept: it may be installed
// again, and a saved tab may still name it.
func cleanLocalStartupCommands(commands map[string]string) map[string]string {
	var kept map[string]string
	for program, command := range commands {
		if !validLocalShell(program) || !validSingleLineCommand(command) {
			continue
		}
		command = strings.TrimSpace(command)
		if command == "" {
			continue
		}
		if kept == nil {
			kept = make(map[string]string)
		}
		kept[localStartupKey(program)] = command
	}
	return kept
}

// localShellArgsLine is the line of launch arguments saved for program, or "".
func (state *State) localShellArgsLine(program string) string {
	line := state.localShellArgs[localStartupKey(program)]
	if _, err := localshell.ParseUserArgs(line); err != nil {
		return ""
	}
	return strings.TrimSpace(line)
}

// localShellArguments is the argv a new shell of program is launched with on
// top of its own startup arguments. A shell Motty starts through wsl.exe has
// none, whatever a saved line says.
func (state *State) localShellArguments(program string) []string {
	if _, wsl := localshell.WSLDistro(program); wsl {
		return nil
	}
	args, err := localshell.ParseUserArgs(state.localShellArgsLine(program))
	if err != nil {
		return nil
	}
	return args
}

// setLocalShellArgs stores the argument line for program, or forgets it when
// empty. A line that is not valid arguments, or a program that cannot take
// them, changes nothing.
func (state *State) setLocalShellArgs(program, line string) {
	if _, wsl := localshell.WSLDistro(program); wsl || !validLocalShell(program) {
		return
	}
	if _, err := localshell.ParseUserArgs(line); err != nil {
		return
	}
	program, line = localStartupKey(program), strings.TrimSpace(line)
	if state.localShellArgs[program] == line {
		return
	}
	if line == "" {
		delete(state.localShellArgs, program)
	} else {
		if state.localShellArgs == nil {
			state.localShellArgs = make(map[string]string)
		}
		state.localShellArgs[program] = line
	}
	state.save()
}

// cleanLocalShellArgs keeps the argument lines that could have come from the
// dialog, for programs, not distributions. As with the startup commands, a shell
// this computer no longer lists is kept: it may be installed again.
func cleanLocalShellArgs(lines map[string]string) map[string]string {
	var kept map[string]string
	for program, line := range lines {
		if _, wsl := localshell.WSLDistro(program); wsl || !validLocalShell(program) {
			continue
		}
		if _, err := localshell.ParseUserArgs(line); err != nil {
			continue
		}
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		if kept == nil {
			kept = make(map[string]string)
		}
		kept[localStartupKey(program)] = line
	}
	return kept
}

// normalizeLocalShellEnv is an environment block as it is saved: one line per
// variable, with no trailing carriage returns or surrounding blank lines.
func normalizeLocalShellEnv(block string) string {
	return strings.Trim(strings.ReplaceAll(block, "\r\n", "\n"), "\r\n")
}

// localShellEnvText is the environment block saved for program, or "".
func (state *State) localShellEnvText(program string) string {
	block := state.localShellEnv[localStartupKey(program)]
	if _, err := localshell.ParseEnv(block); err != nil {
		return ""
	}
	return normalizeLocalShellEnv(block)
}

// localShellEnvironment is the variables a new shell of program is launched
// with on top of what it inherits. A WSL distribution gets none, for the same
// reason it takes no arguments.
func (state *State) localShellEnvironment(program string) []string {
	if _, wsl := localshell.WSLDistro(program); wsl {
		return nil
	}
	entries, err := localshell.ParseEnv(state.localShellEnvText(program))
	if err != nil {
		return nil
	}
	return entries
}

// setLocalShellEnv stores the environment block for program, or forgets it
// when empty. A block that is not valid NAME=value lines, or a program that
// cannot take one, changes nothing.
func (state *State) setLocalShellEnv(program, block string) {
	if _, wsl := localshell.WSLDistro(program); wsl || !validLocalShell(program) {
		return
	}
	block = normalizeLocalShellEnv(block)
	if _, err := localshell.ParseEnv(block); err != nil {
		return
	}
	program = localStartupKey(program)
	if state.localShellEnv[program] == block {
		return
	}
	if block == "" {
		delete(state.localShellEnv, program)
	} else {
		if state.localShellEnv == nil {
			state.localShellEnv = make(map[string]string)
		}
		state.localShellEnv[program] = block
	}
	state.save()
}

// cleanLocalShellEnv keeps the environment blocks that could have come from
// the dialog, for programs, not distributions. As with the arguments, a shell
// this computer no longer lists is kept: it may be installed again.
func cleanLocalShellEnv(blocks map[string]string) map[string]string {
	var kept map[string]string
	for program, block := range blocks {
		if _, wsl := localshell.WSLDistro(program); wsl || !validLocalShell(program) {
			continue
		}
		block = normalizeLocalShellEnv(block)
		if _, err := localshell.ParseEnv(block); err != nil || block == "" {
			continue
		}
		if kept == nil {
			kept = make(map[string]string)
		}
		kept[localStartupKey(program)] = block
	}
	return kept
}

// localShellSettingChoice is the shell the Default local shell row shows: the
// configured one when it is set, else this computer's detected default.
func (state *State) localShellSettingChoice() localshell.Choice {
	if index := state.localShellSelected(); index >= 0 {
		return state.localShellMenu.choices[index]
	}
	if state.localShell != "" {
		name := filepath.Base(state.localShell)
		if distro, ok := localshell.WSLDistro(state.localShell); ok {
			name = localshell.WSLName(distro)
		}
		return localshell.Choice{Name: name, Path: state.localShell}
	}
	return state.defaultShellChoice()
}

// shellListed reports whether this computer currently offers program.
func (state *State) shellListed(program string) bool {
	key := localStartupKey(program)
	for _, choice := range state.localShellMenu.choices {
		if localStartupKey(choice.Path) == key {
			return true
		}
	}
	return false
}

func insertAtEnd(editor *text.Editor, value string) {
	editor.Insert(value)
	editor.SetSelection(text.Range{End: editor.RuneCount()})
}

// beginLocalShellDialog resets the dialog for shell and opens it.
func (state *State) beginLocalShellDialog(shell localshell.Choice, custom, creating bool, icon hostIcon) {
	if !state.localShellMenu.loaded {
		state.refreshLocalShells()
	}
	dialog := &state.localStartupDialog
	*dialog = localStartupDialog{shell: shell, custom: custom, creating: creating, icon: icon, iconChoice: icon}
	dialog.iconChoices = append(dialog.iconChoices[:0], hostIconChoices()...)
	if !creating {
		state.localShellMenu.startup = shell
	}
	state.localShellMenu.open = false
	state.dialogError = ""
	state.modal = modalLocalStartupCommand
}

// openLocalStartupCommandDialog edits shell's settings. An empty shell names
// the last one edited, or the settings' default, so a row with no shell of its
// own still opens on something useful.
func (state *State) openLocalStartupCommandDialog(shell localshell.Choice) {
	if state.modal != modalNone {
		return
	}
	if shell.Path == "" {
		shell = state.localShellMenu.startup
	}
	if shell.Path == "" || !state.shellListed(shell.Path) {
		if !state.localShellMenu.loaded {
			state.refreshLocalShells()
		}
		shell = state.defaultShellChoice()
	}
	if custom, ok := state.localCustomShellFor(shell.Path); ok {
		icon, valid := parseHostIcon(custom.Icon)
		if !valid {
			icon = hostIconAuto
		}
		state.beginLocalShellDialog(localshell.Choice{Name: custom.Name, Path: custom.Path}, true, false, icon)
		dialog := &state.localStartupDialog
		insertAtEnd(&dialog.nameEditor, custom.Name)
		insertAtEnd(&dialog.programEditor, custom.Path)
		insertAtEnd(&dialog.argsEditor, state.localShellArgsLine(custom.Path))
		insertAtEnd(&dialog.envEditor, state.localShellEnvText(custom.Path))
		insertAtEnd(&dialog.commandEditor, state.localStartupCommand(custom.Path))
		return
	}
	state.beginLocalShellDialog(shell, false, false, hostIconAuto)
	dialog := &state.localStartupDialog
	insertAtEnd(&dialog.argsEditor, state.localShellArgsLine(shell.Path))
	insertAtEnd(&dialog.envEditor, state.localShellEnvText(shell.Path))
	insertAtEnd(&dialog.commandEditor, state.localStartupCommand(shell.Path))
}

// openNewCustomShellDialog starts adding a shell Motty does not detect.
func (state *State) openNewCustomShellDialog() {
	if state.modal != modalNone {
		return
	}
	state.beginLocalShellDialog(localshell.Choice{}, true, true, hostIconAuto)
}

// customShellIconValue is the icon as it is saved: empty for automatic.
func customShellIconValue(icon hostIcon) string {
	if icon == hostIconAuto {
		return ""
	}
	return icon.String()
}

// submitLocalStartupCommandDialog saves the draft and closes the dialog. The
// first field with a value that cannot be saved keeps the dialog open and
// shows the error under that field.
func (state *State) submitLocalStartupCommandDialog() {
	dialog := &state.localStartupDialog
	messages := state.messages
	fail := func(field localStartupWrongField, message string) {
		dialog.wrong = field
		state.dialogError = message
	}
	ownPath := ""
	if dialog.custom && !dialog.creating {
		ownPath = dialog.shell.Path
	}
	name := strings.TrimSpace(dialog.nameEditor.String())
	program := strings.TrimSpace(dialog.programEditor.String())
	if dialog.custom {
		if !validLocalCustomShellName(name) || state.shellNameTaken(name, ownPath) {
			fail(localStartupWrongName, messages.SettingsLocalShellNameInvalid)
			return
		}
		if _, wsl := localshell.WSLDistro(program); wsl || !validLocalShell(program) {
			fail(localStartupWrongProgram, messages.SettingsLocalShellProgramInvalid)
			return
		}
		program = filepath.Clean(program)
		if state.shellPathTaken(program, ownPath) {
			fail(localStartupWrongProgram, messages.SettingsLocalShellProgramInvalid)
			return
		}
	}
	args := strings.TrimSpace(dialog.argsEditor.String())
	env := normalizeLocalShellEnv(dialog.envEditor.String())
	if dialog.takesArguments() {
		if _, err := localshell.ParseUserArgs(args); err != nil {
			fail(localStartupWrongArgs, messages.SettingsLocalStartupArgsInvalid)
			return
		}
		if _, err := localshell.ParseEnv(env); err != nil {
			fail(localStartupWrongEnv, messages.SettingsLocalShellEnvInvalid)
			return
		}
	}
	command := strings.TrimSpace(dialog.commandEditor.String())
	if !validSingleLineCommand(command) {
		fail(localStartupWrongCommand, messages.SettingsLocalStartupInvalid)
		return
	}
	dialog.wrong = localStartupWrongNone
	state.dialogError = ""
	if dialog.custom {
		if dialog.creating {
			state.localCustomShells = append(state.localCustomShells, localCustomShell{Name: name, Path: program, Icon: customShellIconValue(dialog.icon)})
		} else {
			state.updateCustomShell(dialog.shell.Path, localCustomShell{Name: name, Path: program, Icon: customShellIconValue(dialog.icon)})
		}
		state.setLocalShellArgs(program, args)
		state.setLocalShellEnv(program, env)
		state.setLocalStartupCommand(program, command)
		state.rebuildLocalShellMenu()
		state.save()
		dialog.shell = localshell.Choice{Name: name, Path: program}
		state.localShellMenu.startup = dialog.shell
	} else {
		if dialog.takesArguments() {
			state.setLocalShellArgs(dialog.shell.Path, args)
			state.setLocalShellEnv(dialog.shell.Path, env)
		}
		state.setLocalStartupCommand(dialog.shell.Path, command)
		state.localShellMenu.startup = dialog.shell
	}
	state.modal = modalNone
}

// updateCustomShell replaces the saved custom shell whose path is old with
// shell, carrying everything saved under old over to its new path: the
// arguments, environment and command in the dialog replace them afterwards,
// while the default choice, the startup choice and the hidden flag follow the
// renamed program.
func (state *State) updateCustomShell(old string, shell localCustomShell) {
	oldKey, newKey := localStartupKey(old), localStartupKey(shell.Path)
	index := -1
	for i, saved := range state.localCustomShells {
		if localStartupKey(saved.Path) == oldKey {
			index = i
			break
		}
	}
	if index < 0 {
		state.localCustomShells = append(state.localCustomShells, shell)
		return
	}
	state.localCustomShells[index] = shell
	if oldKey == newKey {
		return
	}
	delete(state.localShellArgs, oldKey)
	delete(state.localShellEnv, oldKey)
	delete(state.localStartupCommands, oldKey)
	if localStartupKey(state.localShell) == oldKey {
		state.localShell = shell.Path
	}
	if localStartupKey(state.startupShell) == oldKey {
		state.startupShell = shell.Path
	}
	if state.localShellMenu.startup.Path != "" && localStartupKey(state.localShellMenu.startup.Path) == oldKey {
		state.localShellMenu.startup = localshell.Choice{Name: shell.Name, Path: shell.Path}
	}
	hidden := false
	kept := state.hiddenShells[:0]
	for _, path := range state.hiddenShells {
		switch localStartupKey(path) {
		case oldKey:
			hidden = true
		case newKey:
		default:
			kept = append(kept, path)
		}
	}
	state.hiddenShells = kept
	if hidden {
		state.hiddenShells = append(state.hiddenShells, shell.Path)
	}
}

// requestDeleteCustomShell asks before deleting a saved custom shell.
func (state *State) requestDeleteCustomShell() {
	dialog := &state.localStartupDialog
	if !dialog.custom || dialog.creating || dialog.confirmingDelete {
		return
	}
	dialog.confirmingDelete = true
	dialog.wrong = localStartupWrongNone
	state.dialogError = ""
}

func (state *State) cancelDeleteCustomShell() {
	state.localStartupDialog.confirmingDelete = false
	state.dialogError = ""
}

// deleteCustomShell removes a saved custom shell and the settings kept under
// its path. Tabs already open keep running; a new terminal no longer offers
// it.
func (state *State) deleteCustomShell() {
	dialog := &state.localStartupDialog
	if !dialog.custom || dialog.creating {
		return
	}
	key := localStartupKey(dialog.shell.Path)
	state.localCustomShells = slices.DeleteFunc(state.localCustomShells, func(shell localCustomShell) bool {
		return localStartupKey(shell.Path) == key
	})
	delete(state.localShellArgs, key)
	delete(state.localShellEnv, key)
	delete(state.localStartupCommands, key)
	state.hiddenShells = slices.DeleteFunc(state.hiddenShells, func(path string) bool {
		return localStartupKey(path) == key
	})
	if localStartupKey(state.localShell) == key {
		state.localShell = ""
	}
	if localStartupKey(state.startupShell) == key {
		state.startupShell = ""
	}
	if state.localShellMenu.startup.Path != "" && localStartupKey(state.localShellMenu.startup.Path) == key {
		state.localShellMenu.startup = localshell.Choice{}
	}
	state.rebuildLocalShellMenu()
	state.save()
	state.localStartupDialog = localStartupDialog{}
	state.dialogError = ""
	state.modal = modalNone
}

func (state *State) clickLocalStartupCommandDialog(id gfx.ID) {
	switch id {
	case hitLocalStartupClose:
		if state.localStartupDialog.confirmingDelete {
			state.cancelDeleteCustomShell()
			return
		}
		state.modal = modalNone
		state.dialogError = ""
	case hitLocalStartupCancel:
		if state.localStartupDialog.confirmingDelete {
			state.cancelDeleteCustomShell()
			return
		}
		state.modal = modalNone
		state.dialogError = ""
	case hitLocalStartupSubmit:
		if !state.localStartupDialog.confirmingDelete {
			state.submitLocalStartupCommandDialog()
		}
	case hitLocalStartupDelete:
		state.requestDeleteCustomShell()
	case hitLocalStartupDeleteCancel:
		state.cancelDeleteCustomShell()
	case hitLocalStartupDeleteOK:
		state.deleteCustomShell()
	}
}

// localStartupCommandKey makes Enter in a single-line field, or on the button,
// save. The environment area is not one: Enter there starts another variable.
// The delete confirmation keeps its focus between Cancel and Delete and leaves
// with Escape without closing the editor behind it.
func (state *State) localStartupCommandKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if state.modal != modalLocalStartupCommand || event.Repeat || event.Release {
		return gfx.EventResult{}, false
	}
	dialog := &state.localStartupDialog
	if dialog.confirmingDelete {
		switch event.Key {
		case gfx.KeyEscape:
			state.cancelDeleteCustomShell()
			return gfx.EventResult{Handled: true, Repaint: true}, true
		case gfx.KeyTab:
			next := hitLocalStartupDeleteOK
			if event.Target == hitLocalStartupDeleteOK {
				next = hitLocalStartupDeleteCancel
			}
			if event.Modifiers&gfx.ModifierShift != 0 {
				next = hitLocalStartupDeleteCancel
				if event.Target == hitLocalStartupDeleteCancel {
					next = hitLocalStartupDeleteOK
				}
			}
			return gfx.EventResult{Handled: true, Repaint: true, Focus: next, FocusVisible: true}, true
		case gfx.KeyEnter, gfx.KeySpace:
			if event.Modifiers != 0 {
				return gfx.EventResult{}, false
			}
			switch event.Target {
			case hitLocalStartupDeleteCancel:
				state.cancelDeleteCustomShell()
				return gfx.EventResult{Handled: true, Repaint: true}, true
			case hitLocalStartupDeleteOK:
				state.deleteCustomShell()
				return gfx.EventResult{Handled: true, Repaint: true}, true
			}
		}
		return gfx.EventResult{}, false
	}
	if event.Key != gfx.KeyEnter {
		return gfx.EventResult{}, false
	}
	switch event.Target {
	case hitLocalStartupField, hitLocalStartupArgsField, hitLocalStartupNameField, hitLocalStartupProgramField, hitLocalStartupSubmit:
	default:
		return gfx.EventResult{}, false
	}
	state.clickLocalStartupCommandDialog(hitLocalStartupSubmit)
	return gfx.EventResult{Handled: true, Repaint: true}, true
}

func (state *State) declareLocalStartupCommandDialog() {
	dialog := &state.localStartupDialog
	if dialog.confirmingDelete {
		state.declareLocalCustomShellDeleteDialog(dialog)
		return
	}
	messages := state.messages
	description := dialog.shell.Name
	if description == "" {
		description = dialog.shell.Path
	}
	title, width := messages.SettingsLocalStartupCommands, float32(480)
	if dialog.custom {
		title, description, width = messages.SettingsLocalCustomShell, "", 520
	}
	fieldError := func(field localStartupWrongField) string {
		if dialog.wrong == field {
			return state.dialogError
		}
		return ""
	}
	pageTheme := ui.PageTheme()
	theme := *pageTheme
	row := dialogRowHeight(pageTheme)
	bodyHeight := float32(0)
	if dialog.custom {
		bodyHeight += withError(row, fieldError(localStartupWrongName))
		bodyHeight += withError(row, fieldError(localStartupWrongProgram))
		bodyHeight += row // icon select
	}
	if dialog.takesArguments() {
		bodyHeight += withError(row, fieldError(localStartupWrongArgs))
		bodyHeight += withError(localShellEnvHeight, fieldError(localStartupWrongEnv))
	}
	bodyHeight += withError(row, fieldError(localStartupWrongCommand))
	focus := hitLocalStartupField
	if dialog.custom {
		focus = hitLocalStartupNameField
	} else if dialog.takesArguments() {
		focus = hitLocalStartupArgsField
	}
	// No scrim dismiss: a press beside the form must not discard its input.
	viewport := dialogViewport()
	height := dialogContentHeight(ui.Canvas(), theme, viewport, width, description, bodyHeight)
	box := ui.Dialog(ui.DialogSpec{
		Title: title, Description: description,
		Width: width, Height: height, Layer: dialogLayer,
		Scope: dialogScope, CloseID: hitLocalStartupClose, InitialFocusID: focus,
	})
	box.Body(func() {
		ui.Scroll().Grow(1).MinHeight(0).FillWidth().Scrollbars().Children(func() {
			ui.Column().FillWidth().Children(func() {
				if dialog.custom {
					nameError := fieldError(localStartupWrongName)
					dialog.name.declare(state, &dialog.nameEditor, dialogFieldSpec{
						ID: hitLocalStartupNameField, Label: messages.SettingsLocalShellName,
						Error: nameError, Height: withError(row, nameError),
					})
					programError := fieldError(localStartupWrongProgram)
					dialog.program.declare(state, &dialog.programEditor, dialogFieldSpec{
						ID: hitLocalStartupProgramField, Label: messages.SettingsLocalShellProgram,
						Placeholder: customShellProgramPlaceholder(),
						Error:       programError, Height: withError(row, programError),
					})
					dialog.iconChoice = dialog.icon
					dialog.iconIcons = dialog.iconIcons[:0]
					program := strings.TrimSpace(dialog.programEditor.String())
					for _, choice := range dialog.iconChoices {
						dialog.iconIcons = append(dialog.iconIcons, state.localShellIconArt(program, choice))
					}
					ui.FormField(&dialog.iconField, messages.FieldIcon).FillWidth().Height(row).Children(func() {
						selector := ui.Select(&dialog.iconChoice, dialog.iconChoices, state.hostIconLabel).
							Label(messages.FieldIcon).Icons(dialog.iconIcons)
						if selector.Changed() {
							dialog.icon = dialog.iconChoice
						}
					})
				}
				if dialog.takesArguments() {
					argsError := fieldError(localStartupWrongArgs)
					dialog.args.declare(state, &dialog.argsEditor, dialogFieldSpec{
						ID: hitLocalStartupArgsField, Label: messages.SettingsLocalStartupArgs,
						Placeholder: startupArgsExample(dialog.shell.Path), Error: argsError,
						Height: withError(row, argsError),
					})
					envError := fieldError(localStartupWrongEnv)
					dialog.env.declare(state, &dialog.envEditor, dialogFieldSpec{
						ID: hitLocalStartupEnvField, Label: messages.SettingsLocalShellEnv,
						Placeholder: messages.SettingsLocalShellEnvPlaceholder,
						Multiline:   true, Error: envError, Height: withError(localShellEnvHeight, envError),
					})
				}
				commandError := fieldError(localStartupWrongCommand)
				dialog.command.declare(state, &dialog.commandEditor, dialogFieldSpec{
					ID: hitLocalStartupField, Label: messages.SettingsLocalStartupCommand,
					Placeholder: startupCommandExample(dialog.shell.Path),
					Error:       commandError, Height: withError(row, commandError),
				})
			})
		})
	})
	box.Footer(func() {
		cancel := components.ButtonAction{ID: hitLocalStartupCancel, Label: messages.Cancel, Variant: components.ButtonSecondary}
		save := components.ButtonAction{ID: hitLocalStartupSubmit, Label: messages.SettingsLocalStartupSave, Variant: components.ButtonPrimary}
		if dialog.custom && !dialog.creating {
			remove := components.ButtonAction{ID: hitLocalStartupDelete, Label: messages.SettingsLocalShellDelete, Variant: components.ButtonDanger}
			state.dialogActionFooter(remove, cancel, save)
			return
		}
		state.dialogActionFooter(cancel, save)
	})
}

// declareLocalCustomShellDeleteDialog asks before a saved custom shell and its
// settings are deleted.
func (state *State) declareLocalCustomShellDeleteDialog(dialog *localStartupDialog) {
	messages := state.messages
	description := fmt.Sprintf(messages.SettingsLocalCustomShellDeleteBodyFmt, dialog.shell.Name)
	viewport := dialogViewport()
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), viewport, 480, description, 0)
	box := ui.Dialog(ui.DialogSpec{
		Title: messages.SettingsLocalCustomShellDeleteTitle, Description: description,
		Width: 480, Height: height, Layer: dialogLayer,
		Scope: dialogScope, CloseID: hitLocalStartupClose, InitialFocusID: hitLocalStartupDeleteCancel,
	})
	box.Footer(func() {
		state.dialogActionFooter(
			components.ButtonAction{ID: hitLocalStartupDeleteCancel, Label: messages.Cancel, Variant: components.ButtonSecondary},
			components.ButtonAction{ID: hitLocalStartupDeleteOK, Label: messages.SettingsLocalShellDelete, Variant: components.ButtonDanger},
		)
	})
}

// paintLocalStartupSetting is the terminal settings row that opens the dialog
// for the default shell: one row instead of a list of every installed shell.
func (state *State) paintLocalStartupSetting(page *settingsPage) {
	messages := state.messages
	page.actionRow(messages.SettingsLocalStartupCommands, messages.SettingsLocalStartupDescription, false,
		components.ButtonAction{ID: hitSettingsLocalStartupOpen, Label: messages.SettingsLocalStartupEdit, Variant: components.ButtonDefault})
}

// clickLocalShellPickerSetup opens the dialog from the gear beside a shell in
// the Local Terminal menu.
func (state *State) clickLocalShellPickerSetup(id gfx.ID) bool {
	index, ok := id.In(hitLocalShellPickerSetup)
	if !ok || index < 0 || index >= len(state.localShellMenu.choices) {
		return false
	}
	choice := state.localShellMenu.choices[index]
	state.localShellPicker.open = false
	state.openLocalStartupCommandDialog(choice)
	return true
}

// paintLocalStartupGear is the gear that opens a shell's startup command from
// the Local Terminal menu.
func (state *State) paintLocalStartupGear(canvas *gfx.Canvas, id gfx.ID, slot gfx.Rect) {
	state.paintIconButton(canvas, id, iconSettings,
		gfx.Rect{X: slot.X + (slot.Width-24)/2, Y: slot.Y + (slot.Height-22)/2, Width: 24, Height: 22},
		state.messages.SettingsLocalStartupCommands, false, iconButtonQuiet, state.pal.surface)
}

// startupArgsExample is the placeholder of the arguments field: a switch of
// that shell, so the field shows it takes the program's own options.
func startupArgsExample(program string) string {
	if ext := strings.ToLower(filepath.Ext(program)); ext == ".cmd" || ext == ".bat" {
		return ""
	}
	switch shellkind.FromProgram(program) {
	case shellkind.PowerShell:
		return "-NoProfile"
	case shellkind.Cmd:
		return "/D"
	case shellkind.Fish:
		return "--no-config"
	case shellkind.Nushell:
		return "--no-config-file"
	}
	return "--norc"
}

// startupCommandExample is the placeholder the dialog shows: a command in the
// language of that shell, so the same dialog is useful to cmd.exe, PowerShell
// and a POSIX shell.
func startupCommandExample(program string) string {
	switch shellkind.FromProgram(program) {
	case shellkind.Cmd, shellkind.PowerShell:
		return "chcp 65001"
	case shellkind.Fish:
		return "set -gx LANG zh_CN.UTF-8"
	case shellkind.Nushell:
		return `$env.LANG = "zh_CN.UTF-8"`
	}
	return "export LANG=zh_CN.UTF-8"
}
