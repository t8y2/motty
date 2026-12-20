package workbench

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"motty/internal/i18n"
	"motty/internal/localshell"
	"motty/internal/sshconn"
)

func setupLocalShellMenu(state *State, detected, distros []localshell.Choice) {
	state.localShellMenu.loaded = true
	state.localShellMenu.discover = func() []localshell.Choice { return slices.Clone(detected) }
	state.localShellMenu.discoverWSL = func(context.Context) []localshell.Choice { return nil }
	state.localShellMenu.shells = slices.Clone(detected)
	state.localShellMenu.distros = slices.Clone(distros)
	state.rebuildLocalShellMenu()
}

func fillCustomShellDialog(state *State, name, program, args, env, command string, icon hostIcon) {
	dialog := &state.localStartupDialog
	insertAtEnd(&dialog.nameEditor, name)
	insertAtEnd(&dialog.programEditor, program)
	insertAtEnd(&dialog.argsEditor, args)
	insertAtEnd(&dialog.envEditor, env)
	insertAtEnd(&dialog.commandEditor, command)
	dialog.icon, dialog.iconChoice = icon, icon
}

func TestCustomShellIsOfferedEditedAndRemoved(t *testing.T) {
	root := t.TempDir()
	detected := filepath.Join(root, "detected-shell")
	customPath := filepath.Join(root, "msys2", "msys2_shell.cmd")
	otherPath := filepath.Join(root, "other-shell")
	state := newTestState(t, testOptions(t))
	setupLocalShellMenu(state,
		[]localshell.Choice{{Name: "sh", Path: detected, Default: true}},
		[]localshell.Choice{{Name: "Ubuntu", Path: "wsl:Ubuntu"}},
	)

	state.openNewCustomShellDialog()
	state.Paint(&gfx.Canvas{}, gfx.Size{Width: 960, Height: 620})
	if state.modal != modalLocalStartupCommand || !state.localStartupDialog.creating {
		t.Fatal("add custom shell did not open the new-shell dialog")
	}
	fillCustomShellDialog(state, "  MSYS2 Zsh  ", customPath, `-defterm -here`, "MSYSTEM=UCRT64\r\nLANG=en_US.UTF-8\r\n", "echo custom-ready", hostIconGlobe)
	state.Click(hitLocalStartupSubmit)
	if state.modal != modalNone {
		t.Fatalf("saving a valid custom shell kept the dialog open: %q", state.dialogError)
	}

	if got := len(state.localCustomShells); got != 1 {
		t.Fatalf("custom shells = %+v", state.localCustomShells)
	}
	if got := state.localCustomShells[0]; got.Name != "MSYS2 Zsh" || got.Path != customPath || got.Icon != "globe" {
		t.Fatalf("saved custom shell = %+v", got)
	}
	var names []string
	for _, choice := range state.localShellMenu.choices {
		names = append(names, choice.Name)
	}
	if !slices.Equal(names, []string{"sh", "MSYS2 Zsh", "Ubuntu"}) {
		t.Fatalf("shell choices = %q, want detected, custom, then WSL", names)
	}
	if state.localShellArgsLine(customPath) != "-defterm -here" {
		t.Fatalf("saved arguments = %q", state.localShellArgsLine(customPath))
	}
	if got := state.localShellEnvironment(customPath); !slices.Equal(got, []string{"MSYSTEM=UCRT64", "LANG=en_US.UTF-8"}) {
		t.Fatalf("saved environment = %q", got)
	}
	if got := state.localStartupCommand(customPath); got != "echo custom-ready" {
		t.Fatalf("saved startup command = %q", got)
	}
	if got := state.localCustomShellIcon(customPath); got != hostIconGlobe {
		t.Fatalf("saved custom icon = %v", got)
	}
	if _, ok := state.localCustomShellFor(detected); ok {
		t.Fatal("a detected shell was treated as custom")
	}
	if _, ok := state.localCustomShellFor(customPath); !ok {
		t.Fatal("the custom shell was not found")
	}

	choice, ok := state.launchShellChoice("MSYS2 Zsh")
	if !ok || choice.Path != customPath || choice.Name != "MSYS2 Zsh" {
		t.Fatalf("launch by custom name = %+v, %v", choice, ok)
	}
	choice, ok = state.launchShellChoice(customPath)
	if !ok || choice.Name != "MSYS2 Zsh" {
		t.Fatalf("launch by custom path = %+v, %v", choice, ok)
	}
	host := state.workspaceLocalShellHostByRef(customPath)
	if host.Label != "MSYS2 Zsh" || host.localShell != customPath {
		t.Fatalf("workspace host = %+v", host)
	}
	if got := state.elevatedShellChoice(customPath); got.Path != "" {
		t.Fatalf("a custom shell was accepted for an elevated window: %+v", got)
	}

	conn := newLocalConn(customPath, networkProxyDirect)
	conn.args, conn.env = state.localShellArguments(customPath), state.localShellEnvironment(customPath)
	config := conn.shellConfig(sshconn.ShellConfig{Cols: 80, Rows: 24}, "linux")
	if !slices.Equal(config.UserArgs, []string{"-defterm", "-here"}) {
		t.Fatalf("shell config arguments = %q", config.UserArgs)
	}
	if !slices.Equal(config.Env, []string{"MSYSTEM=UCRT64", "LANG=en_US.UTF-8"}) {
		t.Fatalf("shell config environment = %q", config.Env)
	}

	// Editing the custom shell renames it, moves it to another program with its
	// settings, and carries the default and hidden flags along.
	state.localShell, state.startupShell = customPath, customPath
	state.hiddenShells = []string{customPath}
	state.localShellMenu.startup = localshell.Choice{Name: "MSYS2 Zsh", Path: customPath}
	state.openLocalStartupCommandDialog(localshell.Choice{Name: "MSYS2 Zsh", Path: customPath})
	if state.modal != modalLocalStartupCommand || state.localStartupDialog.creating || !state.localStartupDialog.custom {
		t.Fatal("the custom shell dialog did not open in edit mode")
	}
	dialog := &state.localStartupDialog
	if dialog.nameEditor.String() != "MSYS2 Zsh" || dialog.programEditor.String() != customPath ||
		dialog.argsEditor.String() != "-defterm -here" || !strings.Contains(dialog.envEditor.String(), "MSYSTEM=UCRT64") ||
		dialog.commandEditor.String() != "echo custom-ready" || dialog.icon != hostIconGlobe {
		t.Fatalf("edit dialog drafts = name %q program %q args %q env %q command %q icon %v",
			dialog.nameEditor.String(), dialog.programEditor.String(), dialog.argsEditor.String(),
			dialog.envEditor.String(), dialog.commandEditor.String(), dialog.icon)
	}
	replaceEditor(&dialog.nameEditor, "Other shell")
	replaceEditor(&dialog.programEditor, otherPath)
	replaceEditor(&dialog.argsEditor, "")
	replaceEditor(&dialog.envEditor, "ONLY_THIS=1")
	replaceEditor(&dialog.commandEditor, "")
	state.Click(hitLocalStartupSubmit)
	if state.modal != modalNone {
		t.Fatalf("saving the edited shell failed: %q", state.dialogError)
	}
	if got := state.localCustomShells; len(got) != 1 || got[0].Name != "Other shell" || got[0].Path != otherPath {
		t.Fatalf("edited custom shells = %+v", got)
	}
	if state.localShell != otherPath || state.startupShell != otherPath || !slices.Equal(state.hiddenShells, []string{otherPath}) {
		t.Fatalf("default=%q startup=%q hidden=%q did not follow the edited path", state.localShell, state.startupShell, state.hiddenShells)
	}
	if state.localShellMenu.startup.Path != otherPath {
		t.Fatalf("menu startup shell = %+v", state.localShellMenu.startup)
	}
	for _, stale := range []string{state.localShellArgsLine(customPath), state.localStartupCommand(customPath)} {
		if stale != "" {
			t.Fatalf("settings stayed under the old path: %q", stale)
		}
	}
	if got := state.localShellEnvironment(customPath); len(got) != 0 {
		t.Fatalf("old environment stayed behind: %q", got)
	}
	if state.localShellArgsLine(otherPath) != "" || state.localStartupCommand(otherPath) != "" {
		t.Fatalf("cleared fields were restored from the old path: args %q command %q", state.localShellArgsLine(otherPath), state.localStartupCommand(otherPath))
	}
	if got := state.localShellEnvironment(otherPath); !slices.Equal(got, []string{"ONLY_THIS=1"}) {
		t.Fatalf("moved environment = %q", got)
	}
	for _, choice := range state.localShellMenu.choices {
		if choice.Path == customPath && state.isCustomShellChoice(choice) {
			t.Fatalf("the old custom shell is still listed: %+v", choice)
		}
	}
	choice, ok = state.launchShellChoice("Other shell")
	if !ok || choice.Path != otherPath {
		t.Fatalf("launch by new custom name = %+v, %v", choice, ok)
	}

	// Deleting asks first; Escape, the close button, Cancel and Enter on
	// Cancel all return to the editor without deleting, and Tab keeps focus
	// between the confirmation's two buttons.
	state.openLocalStartupCommandDialog(choice)
	state.Click(hitLocalStartupDelete)
	if !state.localStartupDialog.confirmingDelete {
		t.Fatal("delete did not ask for confirmation")
	}
	state.Paint(&gfx.Canvas{}, gfx.Size{Width: 960, Height: 620})
	if result, handled := state.localStartupCommandKey(gfx.KeyEvent{Key: gfx.KeyEscape}); !handled || state.localStartupDialog.confirmingDelete || state.modal != modalLocalStartupCommand {
		t.Fatalf("Escape on delete confirmation = %+v handled=%v confirming=%v modal=%v", result, handled, state.localStartupDialog.confirmingDelete, state.modal)
	}
	state.Click(hitLocalStartupDelete)
	state.Click(hitLocalStartupClose)
	if state.localStartupDialog.confirmingDelete || state.modal != modalLocalStartupCommand {
		t.Fatal("closing the confirmation closed the editor or kept the confirmation")
	}
	state.Click(hitLocalStartupDelete)
	if result, handled := state.localStartupCommandKey(gfx.KeyEvent{Key: gfx.KeyTab, Target: hitLocalStartupDeleteCancel}); !handled || result.Focus != hitLocalStartupDeleteOK {
		t.Fatalf("Tab on delete confirmation = %+v, %v; want focus on delete", result, handled)
	}
	if result, handled := state.localStartupCommandKey(gfx.KeyEvent{Key: gfx.KeyTab, Target: hitLocalStartupDeleteOK, Modifiers: gfx.ModifierShift}); !handled || result.Focus != hitLocalStartupDeleteCancel {
		t.Fatalf("Shift+Tab on delete confirmation = %+v, %v; want focus on cancel", result, handled)
	}
	if _, handled := state.localStartupCommandKey(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitLocalStartupDeleteCancel}); !handled || state.localStartupDialog.confirmingDelete || state.modal != modalLocalStartupCommand {
		t.Fatal("Enter on Cancel did not return to the editor")
	}
	if state.localStartupDialog.confirmingDelete || state.modal != modalLocalStartupCommand {
		t.Fatal("cancelling delete left the confirmation or closed the dialog")
	}
	if len(state.localCustomShells) != 1 {
		t.Fatal("cancelling delete removed the shell")
	}
	state.Click(hitLocalStartupDelete)
	state.Paint(&gfx.Canvas{}, gfx.Size{Width: 960, Height: 620})
	state.Click(hitLocalStartupDeleteCancel)
	if state.localStartupDialog.confirmingDelete || state.modal != modalLocalStartupCommand || len(state.localCustomShells) != 1 {
		t.Fatal("clicking Cancel on the confirmation removed the shell or changed dialogs")
	}
	state.Click(hitLocalStartupDelete)
	state.Click(hitLocalStartupDeleteOK)
	if state.modal != modalNone || len(state.localCustomShells) != 0 {
		t.Fatalf("delete left modal=%v shells=%+v", state.modal, state.localCustomShells)
	}
	if state.localShell != "" || state.startupShell != "" || len(state.hiddenShells) != 0 || len(state.localShellEnv) != 0 || len(state.localShellArgs) != 0 || len(state.localStartupCommands) != 0 {
		t.Fatalf("delete left settings behind: default=%q startup=%q hidden=%q args=%v env=%v commands=%v",
			state.localShell, state.startupShell, state.hiddenShells, state.localShellArgs, state.localShellEnv, state.localStartupCommands)
	}
	if len(state.localShellMenu.choices) != 2 {
		t.Fatalf("choices after delete = %+v", state.localShellMenu.choices)
	}
}

func replaceEditor(editor *text.Editor, value string) {
	editor.SetSelection(text.Range{Start: 0, End: editor.RuneCount()})
	editor.Insert(value)
}

func TestCustomShellValidationKeepsTheDialogAndSavesNothing(t *testing.T) {
	root := t.TempDir()
	detected := filepath.Join(root, "detected-shell")
	firstPath := filepath.Join(root, "first-shell")
	secondPath := filepath.Join(root, "second-shell")
	state := newTestState(t, testOptions(t))
	setupLocalShellMenu(state, []localshell.Choice{{Name: "sh", Path: detected, Default: true}}, nil)

	state.openNewCustomShellDialog()
	fillCustomShellDialog(state, "First", firstPath, "", "A=1", "", hostIconAuto)
	state.Click(hitLocalStartupSubmit)
	if state.modal != modalNone || len(state.localCustomShells) != 1 {
		t.Fatalf("setup custom shell failed: %q", state.dialogError)
	}

	cases := []struct {
		name, program, args, env, command string
		wantWrong                         localStartupWrongField
		wantError                         string
	}{
		{"", secondPath, "", "", "", localStartupWrongName, state.messages.SettingsLocalShellNameInvalid},
		{"first", secondPath, "", "", "", localStartupWrongName, state.messages.SettingsLocalShellNameInvalid},
		{"sh", secondPath, "", "", "", localStartupWrongName, state.messages.SettingsLocalShellNameInvalid},
		{"Second", "relative-shell", "", "", "", localStartupWrongProgram, state.messages.SettingsLocalShellProgramInvalid},
		{"Second", "wsl:Ubuntu", "", "", "", localStartupWrongProgram, state.messages.SettingsLocalShellProgramInvalid},
		{"Second", detected, "", "", "", localStartupWrongProgram, state.messages.SettingsLocalShellProgramInvalid},
		{"Second", firstPath, "", "", "", localStartupWrongProgram, state.messages.SettingsLocalShellProgramInvalid},
		{"Second", filepath.Join(root, "other", "..", "first-shell"), "", "", "", localStartupWrongProgram, state.messages.SettingsLocalShellProgramInvalid},
		{"Second", secondPath, `"unterminated`, "", "", localStartupWrongArgs, state.messages.SettingsLocalStartupArgsInvalid},
		{"Second", secondPath, "", "NOT VALID", "", localStartupWrongEnv, state.messages.SettingsLocalShellEnvInvalid},
		{"Second", secondPath, "", "", "echo one\necho two", localStartupWrongCommand, state.messages.SettingsLocalStartupInvalid},
	}
	for _, tc := range cases {
		state.openNewCustomShellDialog()
		fillCustomShellDialog(state, tc.name, tc.program, tc.args, tc.env, tc.command, hostIconAuto)
		state.Click(hitLocalStartupSubmit)
		if state.modal != modalLocalStartupCommand {
			t.Fatalf("%q/%q: invalid draft closed the dialog", tc.name, tc.program)
		}
		dialog := &state.localStartupDialog
		if dialog.wrong != tc.wantWrong || state.dialogError != tc.wantError {
			t.Fatalf("%q/%q: wrong=%v error=%q, want %v %q", tc.name, tc.program, dialog.wrong, state.dialogError, tc.wantWrong, tc.wantError)
		}
		if len(state.localCustomShells) != 1 {
			t.Fatalf("%q/%q: invalid draft saved a shell", tc.name, tc.program)
		}
		state.Click(hitLocalStartupCancel)
	}

	// Enter submits from the single-line fields, but inserts a newline in the
	// environment block.
	state.openNewCustomShellDialog()
	state.Paint(&gfx.Canvas{}, gfx.Size{Width: 960, Height: 620})
	event := gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitLocalStartupEnvField}
	if _, handled := state.localStartupCommandKey(event); handled {
		t.Fatal("Enter in the environment field was treated as Save")
	}
	event.Target = hitLocalStartupSubmit
	if _, handled := state.localStartupCommandKey(event); !handled || state.modal != modalLocalStartupCommand {
		t.Fatal("Enter on Save did not submit")
	}
	if state.localStartupDialog.wrong != localStartupWrongName {
		t.Fatalf("Enter on Save with an empty draft = wrong %v, want name error", state.localStartupDialog.wrong)
	}
	state.Click(hitLocalStartupCancel)
}

func TestCustomShellWSLDistributionTakesNoArgumentsOrEnvironment(t *testing.T) {
	state := newTestState(t, testOptions(t))
	wslChoice := localshell.Choice{Name: "Ubuntu", Path: "wsl:Ubuntu"}
	setupLocalShellMenu(state, nil, []localshell.Choice{wslChoice})
	state.setLocalShellEnv(wslChoice.Path, "SHOULD=stay-out")
	state.setLocalShellArgs(wslChoice.Path, "-x")
	if state.localShellEnvironment(wslChoice.Path) != nil || state.localShellArguments(wslChoice.Path) != nil {
		t.Fatal("a WSL distribution stored arguments or environment")
	}
	state.openLocalStartupCommandDialog(wslChoice)
	if state.modal != modalLocalStartupCommand || state.localStartupDialog.takesArguments() {
		t.Fatal("the WSL dialog should not offer arguments or environment")
	}
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 960, Height: 620})
	if _, ok := hitByID(&canvas, hitLocalStartupEnvField); ok {
		t.Fatal("the WSL dialog painted an environment field")
	}
	state.localStartupDialog.argsEditor.Insert("-ignored")
	state.localStartupDialog.envEditor.Insert("IGNORED=1")
	state.localStartupDialog.commandEditor.Insert("echo wsl-command")
	state.Click(hitLocalStartupSubmit)
	if state.modal != modalNone {
		t.Fatalf("saving the WSL dialog failed: %q", state.dialogError)
	}
	if got := state.localStartupCommand(wslChoice.Path); got != "echo wsl-command" {
		t.Fatalf("WSL startup command = %q", got)
	}
	if state.localShellArguments(wslChoice.Path) != nil || state.localShellEnvironment(wslChoice.Path) != nil {
		t.Fatal("the WSL dialog saved arguments or environment")
	}
	if _, ok := state.localShellArgs[wslChoice.Path]; ok {
		t.Fatal("a WSL argument line reached the map")
	}
	if _, ok := state.localShellEnv[wslChoice.Path]; ok {
		t.Fatal("a WSL environment block reached the map")
	}
}

func TestCustomShellsAndEnvironmentPersistAcrossRestart(t *testing.T) {
	options := testOptions(t)
	root := t.TempDir()
	detected := filepath.Join(root, "detected-shell")
	customPath := filepath.Join(root, "custom-shell")
	first := newTestState(t, options)
	setupLocalShellMenu(first, []localshell.Choice{{Name: "sh", Path: detected, Default: true}}, nil)
	first.openNewCustomShellDialog()
	fillCustomShellDialog(first, "My Zsh", customPath, "--no-rc", "MSYSTEM=UCRT64\nPROXY=http://a=b c", "echo hi", hostIconTerminal)
	first.Click(hitLocalStartupSubmit)
	if first.modal != modalNone {
		t.Fatalf("saving custom shell failed: %q", first.dialogError)
	}
	first.save()

	saved, report, err := loadState(options.StatePath)
	if err != nil || report.outcome != loadOK {
		t.Fatalf("load saved state: outcome=%d err=%v", report.outcome, err)
	}
	if len(saved.LocalCustomShells) != 1 || saved.LocalCustomShells[0].Name != "My Zsh" ||
		saved.LocalCustomShells[0].Path != customPath || saved.LocalCustomShells[0].Icon != "terminal" {
		t.Fatalf("saved custom shells = %+v", saved.LocalCustomShells)
	}
	if saved.LocalShellEnv[localStartupKey(customPath)] != "MSYSTEM=UCRT64\nPROXY=http://a=b c" {
		t.Fatalf("saved environment = %q", saved.LocalShellEnv[localStartupKey(customPath)])
	}

	second := newTestState(t, options)
	setupLocalShellMenu(second, []localshell.Choice{{Name: "sh", Path: detected, Default: true}}, nil)
	if got := second.localShellMenu.choices; len(got) != 2 || got[1].Name != "My Zsh" || got[1].Path != customPath {
		t.Fatalf("restored shell choices = %+v", got)
	}
	if got := second.localShellEnvironment(customPath); !slices.Equal(got, []string{"MSYSTEM=UCRT64", "PROXY=http://a=b c"}) {
		t.Fatalf("restored environment = %q", got)
	}
	if second.localShellArgsLine(customPath) != "--no-rc" || second.localStartupCommand(customPath) != "echo hi" || second.localCustomShellIcon(customPath) != hostIconTerminal {
		t.Fatalf("restored custom shell settings: args %q command %q icon %v",
			second.localShellArgsLine(customPath), second.localStartupCommand(customPath), second.localCustomShellIcon(customPath))
	}
}

func TestCleanLocalCustomShellsDropsEntriesTheDialogCannotProduce(t *testing.T) {
	root := t.TempDir()
	one := filepath.Join(root, "one")
	two := filepath.Join(root, "two")
	three := filepath.Join(root, "three")
	got := cleanLocalCustomShells([]localCustomShell{
		{Name: " Good ", Path: one, Icon: "globe"},
		{Name: "", Path: two},
		{Name: "WSL", Path: "wsl:Ubuntu"},
		{Name: "Relative", Path: "relative-shell"},
		{Name: "Duplicate", Path: one},
		{Name: "Bad icon", Path: two, Icon: "not-an-icon"},
		{Name: "Auto", Path: three, Icon: "auto"},
	})
	want := []localCustomShell{
		{Name: "Good", Path: one, Icon: "globe"},
		{Name: "Bad icon", Path: two},
		{Name: "Auto", Path: three},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("cleanLocalCustomShells = %+v, want %+v", got, want)
	}
	env := cleanLocalShellEnv(map[string]string{
		one:            "A=1\r\nB=two words\r\n",
		two:            "INVALID LINE",
		"wsl:Ubuntu":   "W=1",
		"relative-var": "R=1",
	})
	if len(env) != 1 || env[localStartupKey(one)] != "A=1\nB=two words" {
		t.Fatalf("cleanLocalShellEnv = %+v", env)
	}
}

func TestCustomShellDialogPaintsAtTheSmallestWindow(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.Chinese) // the longest of the three title sets
	root := t.TempDir()
	detected := filepath.Join(root, "detected-shell")
	setupLocalShellMenu(state, []localshell.Choice{{Name: "sh", Path: detected, Default: true}}, nil)
	state.openNewCustomShellDialog()
	fillCustomShellDialog(state, "名字", "relative", `"bad`, "NOT VALID", "echo one\necho two", hostIconAuto)
	// Ask each field for its error in turn so the tallest dialog is painted.
	for _, field := range []localStartupWrongField{
		localStartupWrongName, localStartupWrongProgram, localStartupWrongArgs,
		localStartupWrongEnv, localStartupWrongCommand,
	} {
		state.localStartupDialog.wrong = field
		state.dialogError = state.messages.SettingsLocalShellEnvInvalid
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 960, Height: 620})
		if _, ok := hitByID(&canvas, hitLocalStartupSubmit); !ok {
			t.Fatalf("field %v: Save is missing at the minimum window size", field)
		}
		if _, ok := hitByID(&canvas, hitLocalStartupCancel); !ok {
			t.Fatalf("field %v: Cancel is missing at the minimum window size", field)
		}
	}
	state.Click(hitLocalStartupCancel)
}

// Another window that reloads the profile sees a custom shell the first window
// added or removed without reopening the settings menu first.
func TestCustomShellsRefreshInAnotherWindowOnReload(t *testing.T) {
	options := testOptions(t)
	root := t.TempDir()
	detected := filepath.Join(root, "detected-shell")
	customPath := filepath.Join(root, "custom-shell")
	first := newTestState(t, options)
	setupLocalShellMenu(first, []localshell.Choice{{Name: "sh", Path: detected, Default: true}}, nil)
	second := newTestState(t, options)
	setupLocalShellMenu(second, []localshell.Choice{{Name: "sh", Path: detected, Default: true}}, nil)

	first.openNewCustomShellDialog()
	fillCustomShellDialog(first, "Shared shell", customPath, "", "", "", hostIconAuto)
	first.Click(hitLocalStartupSubmit)
	if first.modal != modalNone {
		t.Fatalf("saving custom shell failed: %q", first.dialogError)
	}
	if err := second.reloadSettings(); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, choice := range second.localShellMenu.choices {
		if choice.Path == customPath && choice.Name == "Shared shell" {
			found = true
		}
	}
	if !found {
		t.Fatalf("reloaded choices = %+v, want the custom shell", second.localShellMenu.choices)
	}

	second.openLocalStartupCommandDialog(localshell.Choice{Name: "Shared shell", Path: customPath})
	second.Click(hitLocalStartupDelete)
	second.Click(hitLocalStartupDeleteOK)
	if second.modal != modalNone || len(second.localCustomShells) != 0 {
		t.Fatalf("delete in the second window left modal=%v shells=%+v", second.modal, second.localCustomShells)
	}
	if err := first.reloadSettings(); err != nil {
		t.Fatal(err)
	}
	for _, choice := range first.localShellMenu.choices {
		if choice.Path == customPath {
			t.Fatalf("the first window still lists the deleted shell: %+v", first.localShellMenu.choices)
		}
	}
}
