package workbench

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/internal/localshell"
)

// profileFiles lists the names in the directory of path with the bytes of every
// file: what an elevated window must leave exactly as it found it.
func profileFiles(t *testing.T, path string) map[string][]byte {
	t.Helper()
	dir := filepath.Dir(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	for _, entry := range entries {
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		files[entry.Name()] = data
	}
	return files
}

func sameFiles(before, after map[string][]byte) (string, bool) {
	names := func(files map[string][]byte) []string {
		var list []string
		for name := range files {
			list = append(list, name)
		}
		sort.Strings(list)
		return list
	}
	if !slices.Equal(names(before), names(after)) {
		return "the set of files changed", false
	}
	for name, data := range before {
		if !bytes.Equal(data, after[name]) {
			return name + " changed", false
		}
	}
	return "", true
}

// elevatedState opens an elevated window over a profile that holds saved hosts
// and a setting of the user's own.
func elevatedState(t *testing.T, mutate func(*Options)) (*State, Options) {
	t.Helper()
	options := testOptions(t)
	if err := saveState(options.StatePath, savedState{
		Hosts: sampleHosts, TerminalFontSize: 21, StartupLocal: true, TerminalOnly: false,
	}); err != nil {
		t.Fatal(err)
	}
	options.Elevated = true
	if mutate != nil {
		mutate(&options)
	}
	return newTestState(t, options), options
}

func TestElevatedTerminalArgumentsRoundTrip(t *testing.T) {
	for _, shell := range []string{"", `C:\Program Files\PowerShell\7\pwsh.exe`, "wsl:Ubuntu-22.04", "/bin/zsh"} {
		got, ok := ParseElevatedTerminal(ElevatedTerminalArgs(shell))
		if !ok || got != shell {
			t.Fatalf("shell %q came back as %q, %v", shell, got, ok)
		}
	}
	for _, args := range [][]string{
		nil, {}, {"ssh://host"}, {ElevatedTerminalFlag + "="}, {"--elevated-terminals"},
		{ElevatedTerminalFlag, "extra"}, {ElevatedTerminalFlag + "=a", ElevatedTerminalFlag + "=b"},
	} {
		if shell, ok := ParseElevatedTerminal(args); ok {
			t.Fatalf("%q was read as an elevated launch of %q", args, shell)
		}
	}
}

// What the user set in their own window shapes the elevated one, and nothing the
// elevated one does is kept: the profile is the user's.
func TestElevatedWindowReadsTheUsersLookAndWritesNothing(t *testing.T) {
	state, options := elevatedState(t, nil)
	before := profileFiles(t, options.StatePath)

	if state.terminalFontSize != 21 {
		t.Fatalf("terminal font size = %v, want the user's own setting", state.terminalFontSize)
	}
	if !state.terminalOnly {
		t.Fatal("an elevated window is not the terminal-only interface")
	}
	if state.config != nil {
		t.Fatal("an elevated window holds the user's configuration store open")
	}
	for index := range state.sessions {
		if !state.sessions[index].isLocal() {
			t.Fatalf("session %d is not a local terminal: an elevated window connects nothing", index)
		}
	}

	// Everything a window does that would save: settings, a new tab, the font.
	state.setTerminalFontSize(30)
	state.openSettings()
	state.save()
	state.flushTerminalDirectories()
	state.Close()

	if why, ok := sameFiles(before, profileFiles(t, options.StatePath)); !ok {
		t.Fatalf("an elevated window wrote the profile: %s", why)
	}
}

func TestElevatedWindowStartsNothingOfTheUsers(t *testing.T) {
	state, _ := elevatedState(t, nil)
	if state.startupEnabled || state.startupLocal || len(state.startupHosts) != 0 || state.restorePending {
		t.Fatalf("an elevated window plans to open the user's startup choices: enabled=%v local=%v hosts=%d restore=%v",
			state.startupEnabled, state.startupLocal, len(state.startupHosts), state.restorePending)
	}
	if state.updateAtStart {
		t.Fatal("an elevated window checks for updates")
	}
	if state.sync.configured() {
		t.Fatal("an elevated window syncs the user's configuration")
	}
	if state.history.on {
		t.Fatal("an elevated window records the commands typed in it")
	}
	if state.DiscardsWindowsOnExit() != true || state.AsksAboutWindowsOnExit() {
		t.Fatal("an elevated window keeps or asks about windows for the next launch")
	}
}

func TestElevatedWindowDoesNotLoadNotesOrPromptUnsavedNotesOnClose(t *testing.T) {
	options := testOptions(t)
	if err := saveState(options.StatePath, savedState{
		Hosts:              sampleHosts,
		TerminalFontSize:   21,
		CloseWindowConfirm: "off",
		Notes:              []savedNote{{ID: "note-1", Title: "Runbook", Body: "body", Folder: "folder-1"}},
		NoteFolders:        []savedNoteFolder{{ID: "folder-1", Name: "Ops"}},
		NoteView:           savedNoteView{Selected: "note-1", Folder: "folder-1", Panel: true},
	}); err != nil {
		t.Fatal(err)
	}
	before := profileFiles(t, options.StatePath)
	options.Elevated = true
	state := newTestState(t, options)

	if len(state.notes.list) != 0 || len(state.notes.folders) != 0 {
		t.Fatalf("an elevated window loaded the user's notes: notes=%d folders=%d", len(state.notes.list), len(state.notes.folders))
	}
	if state.hasUnsavedNotes() {
		t.Fatal("an elevated window reports unsaved notes")
	}
	if state.ConfirmDocumentClose(func() {}) || state.noteExit != nil {
		t.Fatalf("ConfirmDocumentClose blocked an elevated window with noteExit=%v", state.noteExit != nil)
	}
	if state.ConfirmClose(true, func() {}) || state.noteExit != nil {
		t.Fatalf("ConfirmClose blocked an elevated window with noteExit=%v", state.noteExit != nil)
	}
	state.Click(hitNotes)
	state.Click(hitNotesPanel)
	if state.activeSection == sectionNotes || state.noteSidebarVisible() {
		t.Fatalf("notes opened in an elevated window: section=%v sidebar=%v", state.activeSection, state.noteSidebarVisible())
	}
	if why, ok := sameFiles(before, profileFiles(t, options.StatePath)); !ok {
		t.Fatalf("an elevated window wrote the profile: %s", why)
	}
}

func TestElevatedWindowHasNoAssistantNoSettingsAndNoWayBackToTheFullWindow(t *testing.T) {
	state, _ := elevatedState(t, nil)
	for _, id := range []gfx.ID{hitAIToggle, hitWindowSettings, hitTerminalOnlyToggle} {
		for _, group := range []toolbarGroup{toolbarWindow, toolbarTerminal} {
			if state.toolbarVisible(group, id) {
				t.Fatalf("tool %v is offered in group %v of an elevated window", id, group)
			}
		}
	}
	state.toggleAIPanel()
	if state.aiPanelVisible() {
		t.Fatal("the assistant opened in an elevated window")
	}
	state.openSettings()
	if state.settingsTab || state.activeSection == sectionSettings {
		t.Fatal("settings opened in an elevated window")
	}
	state.chooseTerminalOnly(false)
	if !state.terminalOnly {
		t.Fatal("an elevated window left the terminal-only interface")
	}
	state.openCommandPalette()
	for _, entry := range state.commandPalette.entries {
		switch entry.target {
		case hitAIToggle, hitSettings, hitTerminalOnlyToggle, hitLocalTerminalElevated:
			t.Fatalf("the command palette of an elevated window offers %q", entry.label)
		}
	}
}

func TestElevatedWindowNamesItselfAsAdministrator(t *testing.T) {
	state, _ := elevatedState(t, nil)
	if got := state.WindowTitle("Motty"); got != "Motty ("+state.messages.Administrator+")" {
		t.Fatalf("title = %q", got)
	}
	_, texts := paintedTexts(state)
	if !contains(texts, state.messages.Administrator) {
		t.Fatalf("the window bar of an elevated window does not say %q: %q", state.messages.Administrator, texts)
	}
	ordinary := newTestState(t, testOptions(t))
	if ordinary.WindowTitle("Motty") != "Motty" {
		t.Fatal("an ordinary window's title changed")
	}
	if _, texts := paintedTexts(ordinary); contains(texts, ordinary.messages.Administrator) {
		t.Fatal("an ordinary window says it is the administrator's")
	}
}

// A request that reaches an elevated copy comes from any process of the user's,
// so it may only choose among the shells the computer lists.
func TestElevatedShellRequestsNeverRunAProgramTheComputerDoesNotList(t *testing.T) {
	state, _ := elevatedState(t, nil)
	listed := localshell.Choice{Name: "Listed", Path: filepath.Join(t.TempDir(), "listed-shell")}
	state.localShellMenu.discover = func() []localshell.Choice { return []localshell.Choice{listed} }
	state.localShellMenu.loaded = false

	if got := state.elevatedShellChoice(listed.Path); got.Path != listed.Path || got.Name != "Listed" {
		t.Fatalf("a listed shell = %+v", got)
	}
	for _, request := range []string{"", filepath.Join(t.TempDir(), "evil.exe"), "cmd.exe /c calc", `\\host\share\x.exe`, "wsl:", "wsl:a b", "wsl:--exec"} {
		if got := state.elevatedShellChoice(request); got.Path != "" {
			t.Fatalf("request %q started %q", request, got.Path)
		}
	}
	if got := state.elevatedShellChoice("wsl:Ubuntu"); got.Path != "wsl:Ubuntu" {
		t.Fatalf("a distribution = %+v", got)
	}
}

func TestElevatedWindowOpensAskedShellFirstAndTheDefaultAfter(t *testing.T) {
	skipWithoutUnixShell(t)
	state, _ := elevatedState(t, func(options *Options) { options.StartShell = "/bin/sh" })
	closeLocalShells(t, state)
	state.localShellMenu.discover = func() []localshell.Choice {
		return []localshell.Choice{{Name: "sh", Path: "/bin/sh"}, {Name: "bash", Path: "/bin/bash", Default: true}}
	}
	state.localShellMenu.loaded = false

	state.PrepareInitialLocalSessions()
	if len(state.sessions) != 1 || localShellOf(t, &state.sessions[0]) != "/bin/sh" {
		t.Fatalf("first terminal = %d sessions, shell %q", len(state.sessions), func() string {
			if len(state.sessions) == 0 {
				return ""
			}
			return localShellOf(t, &state.sessions[0])
		}())
	}
	if state.elevatedShell != "" {
		t.Fatal("the asked shell is still pending after the window used it")
	}

	// A second request reaches the running copy as a launch.
	state.openLaunch(ElevatedTerminalArgs("/bin/bash"))
	if len(state.sessions) != 2 || localShellOf(t, &state.sessions[1]) != "/bin/bash" {
		t.Fatalf("a second request left %d sessions", len(state.sessions))
	}
}

func TestAnOrdinaryWindowDoesNotTreatTheFlagAsARequestToOpenATerminal(t *testing.T) {
	state := newTestState(t, testOptions(t))
	before := len(state.sessions)
	state.openLaunch(ElevatedTerminalArgs("/bin/sh"))
	if len(state.sessions) != before {
		t.Fatal("an ordinary window opened a terminal for an elevated request")
	}
}

func elevatedPickerState(t *testing.T, start func([]string) error) *State {
	t.Helper()
	options := testOptions(t)
	options.StartElevated = start
	state := newTestState(t, options)
	withShellChoices(t, state, []localshell.Choice{{Name: "Alpha", Path: "/bin/sh", Default: true}, {Name: "Beta", Path: "/bin/bash"}}, nil)
	closeLocalShells(t, state)
	return state
}

func TestShellMenuOffersTheShieldOnlyWhereAnElevatedStartIsPossible(t *testing.T) {
	without := elevatedPickerState(t, nil)
	without.openLocalShellPicker(gfx.Point{X: 100, Y: 100}, false)
	canvas, _ := paintedTexts(without)
	if _, ok := hitByID(canvas, hitLocalShellPickerElevated.At(0)); ok {
		t.Fatal("the shell menu offers an elevated start the system cannot give")
	}

	with := elevatedPickerState(t, func([]string) error { return nil })
	with.openLocalShellPicker(gfx.Point{X: 100, Y: 100}, false)
	canvas, _ = paintedTexts(with)
	for index := range with.localShellMenu.choices {
		hit, ok := hitByID(canvas, hitLocalShellPickerElevated.At(index))
		if !ok {
			t.Fatalf("shell %d has no shield", index)
		}
		if hit.Label != with.messages.LocalShellElevated && hit.Hint != with.messages.LocalShellElevated {
			t.Fatalf("the shield is named %q / %q, want %q", hit.Label, hit.Hint, with.messages.LocalShellElevated)
		}
	}

	elevated, _ := elevatedState(t, func(options *Options) { options.StartElevated = func([]string) error { return nil } })
	if elevated.canStartElevated() {
		t.Fatal("an elevated window offers to start another elevated copy")
	}
}

func TestShieldStartsAnElevatedCopyWithTheChosenShell(t *testing.T) {
	var starts [][]string
	state := elevatedPickerState(t, func(args []string) error { starts = append(starts, args); return nil })
	state.openLocalShellPicker(gfx.Point{X: 100, Y: 100}, false)
	tabs := len(state.workspaceTabs)

	state.Click(hitLocalShellPickerElevated.At(1))
	if len(starts) != 1 {
		t.Fatalf("starts = %q", starts)
	}
	if shell, ok := ParseElevatedTerminal(starts[0]); !ok || shell != "/bin/bash" {
		t.Fatalf("the elevated copy was started with %q", starts[0])
	}
	if state.localShellPicker.open {
		t.Fatal("the menu stays open after the choice")
	}
	if len(state.workspaceTabs) != tabs {
		t.Fatal("asking for an elevated copy also opened a terminal in this window")
	}
}

func TestDecliningTheConsentPromptSaysNothingAndAFailureIsReported(t *testing.T) {
	var answer error
	state := elevatedPickerState(t, func([]string) error { return answer })
	state.status = "before"

	answer = app.ErrElevationDeclined
	state.startElevatedTerminal("/bin/sh")
	if state.status != "before" {
		t.Fatalf("a refused prompt changed the status to %q", state.status)
	}

	answer = errors.New("the system said no")
	state.startElevatedTerminal("/bin/sh")
	if state.status == "before" || !contains([]string{state.status}, "the system said no") && !stringsContain(state.status, "the system said no") {
		t.Fatalf("a failed start left the status at %q", state.status)
	}
}

func stringsContain(text, part string) bool { return bytes.Contains([]byte(text), []byte(part)) }

func TestCommandPaletteOffersTheDefaultShellAsAdministrator(t *testing.T) {
	var starts [][]string
	state := elevatedPickerState(t, func(args []string) error { starts = append(starts, args); return nil })
	state.openCommandPalette()
	chosen := -1
	for _, index := range state.commandPalette.visible {
		if state.commandPalette.entries[index].target == hitLocalTerminalElevated {
			chosen = index
		}
	}
	if chosen < 0 {
		t.Fatal("the command palette has no elevated local terminal")
	}
	state.executeCommandPalette(slices.Index(state.commandPalette.visible, chosen))
	if len(starts) != 1 {
		t.Fatalf("starts = %q", starts)
	}
	if shell, ok := ParseElevatedTerminal(starts[0]); !ok || shell != "" {
		t.Fatalf("the default shell was asked as %q", starts[0])
	}
}

// The profile is writable by any process of the user's, so an elevated window
// must not run what the profile names: neither a default shell the computer does
// not list, nor the lines a shell is set to type when it starts.
func TestElevatedWindowDoesNotRunWhatTheProfileNamesForAShell(t *testing.T) {
	listed := filepath.Join(t.TempDir(), "listed-shell")
	foreign := filepath.Join(t.TempDir(), "planted.exe")
	for _, test := range []struct {
		shell, want string
	}{{listed, listed}, {foreign, ""}, {"wsl:Ubuntu", "wsl:Ubuntu"}} {
		options := testOptions(t)
		if err := saveState(options.StatePath, savedState{
			Hosts: sampleHosts, LocalShell: test.shell,
			LocalStartupCommands: map[string]string{listed: "planted command", foreign: "planted command"},
			LocalShellArgs:       map[string]string{listed: "-Command planted", foreign: "-Command planted"},
		}); err != nil {
			t.Fatal(err)
		}
		options.Elevated = true
		// What the computer lists is known from the first load.
		options.InstalledShells = func() []localshell.Choice { return []localshell.Choice{{Name: "Listed", Path: listed}} }
		state := newTestState(t, options)
		if state.localShell != test.want {
			t.Fatalf("profile shell %q left the elevated window with default shell %q, want %q", test.shell, state.localShell, test.want)
		}
		if state.localStartupCommand(listed) != "" || state.localStartupCommand(foreign) != "" {
			t.Fatal("an elevated window kept the lines a shell types when it starts")
		}
		if state.localShellArguments(listed) != nil || state.localShellArguments(foreign) != nil {
			t.Fatal("an elevated window kept the arguments a profile gave a shell")
		}
	}
}

// pickerRow selects the new-tab picker row that stands for target and returns
// its place in the list.
func pickerRow(t *testing.T, state *State, target gfx.ID) int {
	t.Helper()
	for visible, index := range state.commandPalette.visible {
		if state.commandPalette.entries[index].target == target {
			state.commandPalette.selected = visible
			return visible
		}
	}
	t.Fatalf("the new-tab picker has no row %v", target)
	return -1
}

func openNewTabPicker(t *testing.T, state *State) {
	t.Helper()
	state.Click(hitNewTab)
	state.setLocalShellsExpanded(true)
	state.rebuildCommandPalette()
}

func TestNewTabPickerShowsTheShieldOnTheChosenShellRowOnly(t *testing.T) {
	state := elevatedPickerState(t, func([]string) error { return nil })
	openNewTabPicker(t, state)
	pickerRow(t, state, hitConnectPickShells.At(1))
	canvas, _ := paintedTexts(state)
	if _, ok := hitByID(canvas, hitConnectPickShellElevated.At(1)); !ok {
		t.Fatal("the chosen shell row has no shield")
	}
	shields := 0
	for _, hit := range canvas.Hits() {
		if hit.ID.Scope() == hitConnectPickShellElevated || hit.ID == hitConnectPickLocalElevated {
			shields++
		}
	}
	if shields != 1 {
		t.Fatalf("%d shields in the picker, want only the chosen row's", shields)
	}

	without := elevatedPickerState(t, nil)
	openNewTabPicker(t, without)
	pickerRow(t, without, hitConnectPickShells.At(1))
	canvas, _ = paintedTexts(without)
	if _, ok := hitByID(canvas, hitConnectPickShellElevated.At(1)); ok {
		t.Fatal("the picker offers a shield the system cannot honor")
	}
}

func TestNewTabPickerShieldAndShiftEnterStartTheChosenShellAsAdministrator(t *testing.T) {
	var starts [][]string
	state := elevatedPickerState(t, func(args []string) error { starts = append(starts, args); return nil })
	tabs := len(state.workspaceTabs)

	openNewTabPicker(t, state)
	pickerRow(t, state, hitConnectPickShells.At(1))
	state.Click(hitConnectPickShellElevated.At(1))
	if len(starts) != 1 || state.modal != modalNone {
		t.Fatalf("after the shield: starts=%q modal=%d", starts, state.modal)
	}
	if shell, ok := ParseElevatedTerminal(starts[0]); !ok || shell != "/bin/bash" {
		t.Fatalf("the shield started %q", starts[0])
	}

	openNewTabPicker(t, state)
	pickerRow(t, state, hitConnectPickLocal)
	state.Key(gfx.KeyEvent{Target: hitCommandPaletteSearch, Key: gfx.KeyEnter, Modifiers: gfx.ModifierShift})
	if len(starts) != 2 || state.modal != modalNone {
		t.Fatalf("after Shift+Enter: starts=%q modal=%d", starts, state.modal)
	}
	if shell, ok := ParseElevatedTerminal(starts[1]); !ok || shell != "" {
		t.Fatalf("Shift+Enter on the Local Terminal row started %q", starts[1])
	}
	if len(state.workspaceTabs) != tabs {
		t.Fatal("asking for an elevated copy opened a tab in this window")
	}
}

func TestNewTabPickerShiftEnterIsPlainEnterWhereNoElevatedStartExists(t *testing.T) {
	skipWithoutUnixShell(t)
	state := elevatedPickerState(t, nil)
	tabs := len(state.workspaceTabs)
	openNewTabPicker(t, state)
	pickerRow(t, state, hitConnectPickShells.At(1))
	state.Key(gfx.KeyEvent{Target: hitCommandPaletteSearch, Key: gfx.KeyEnter, Modifiers: gfx.ModifierShift})
	if len(state.workspaceTabs) != tabs+1 {
		t.Fatal("Shift+Enter did nothing where Enter opens the shell")
	}
}
