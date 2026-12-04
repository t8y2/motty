//go:build windows

package workbench

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/localshell"
	"motty/internal/shellkind"
)

func windowsShellChoices(t *testing.T) []localshell.Choice {
	t.Helper()
	var choices []localshell.Choice
	for _, shell := range []struct{ name, program string }{{"CMD", "cmd.exe"}, {"Windows PowerShell", "powershell.exe"}} {
		path, err := exec.LookPath(shell.program)
		if err != nil {
			t.Fatal(err)
		}
		choices = append(choices, localshell.Choice{Name: shell.name, Path: path, Default: len(choices) == 0})
	}
	return choices
}

func shellSelectState(t *testing.T, choices []localshell.Choice) *State {
	t.Helper()
	state := newTestState(t, testOptions(t))
	state.localShellMenu.discover = func() []localshell.Choice { return choices }
	// The machine's own distributions are not what these tests are about.
	state.localShellMenu.discoverWSL = func(context.Context) []localshell.Choice { return nil }
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	return state
}

func paintShellSettings(state *State) *gfx.Canvas {
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 1800})
	// The terminal page grows as settings are added, so the row this file is
	// about is not always in the first screenful. Reach it the way a user does
	// rather than assuming the canvas is tall enough.
	if _, visible := hitByID(&canvas, hitSettingsLocalShell); !visible {
		state.scrollSettings(gfx.ScrollEvent{DeltaY: state.settingsContent, Precise: true})
		canvas.Reset()
		state.Paint(&canvas, gfx.Size{Width: 1400, Height: 1800})
	}
	return &canvas
}

func TestLocalShellDropdownSelectsAndPersists(t *testing.T) {
	choices := windowsShellChoices(t)
	state := shellSelectState(t, choices)
	canvas := paintShellSettings(state)
	hit, ok := hitByID(canvas, hitSettingsLocalShell)
	if !ok || hit.Role != gfx.RoleCombobox || hit.Value != choices[0].Name || hit.Expanded {
		t.Fatalf("default select: %+v", hit)
	}
	state.Click(hitSettingsLocalShell)
	canvas = paintShellSettings(state)
	for index, choice := range choices {
		found := false
		for _, hit := range canvas.Hits() {
			found = found || hit.Role == gfx.RoleMenuItem && hit.Label == choice.Name && hit.Selected == (index == 0)
		}
		if !found {
			t.Fatalf("shell option %d (%s) is not offered or not marked right", index, choice.Name)
		}
	}
	clickPageMenuRow(t, state, choices[1].Name)
	if state.localShellMenu.open || state.localShell != choices[1].Path {
		t.Fatal("selection did not save and close")
	}
	options := state.options
	state.Close()
	restored := newTestState(t, options)
	if restored.localShell != choices[1].Path {
		t.Fatalf("restart lost the shell: %q", restored.localShell)
	}
}

func TestLocalShellDropdownKeyboardDismissAndRefresh(t *testing.T) {
	choices := windowsShellChoices(t)
	state := shellSelectState(t, choices)
	paintShellSettings(state)
	result := state.Key(gfx.KeyEvent{Target: hitSettingsLocalShell, Key: gfx.KeyDown})
	if !result.Handled || !state.localShellMenu.open {
		t.Fatal("Down did not open the dropdown")
	}
	state.localShellMenu.open = false
	if state.localShell != "" {
		t.Fatal("closing changed the selection")
	}
	state.Click(hitSettingsLocalShell)
	paintShellSettings(state)
	// Make PowerShell the default first, then close the eye on CMD: a hidden
	// shell cannot become the default, so its row goes inert.
	clickPageMenuRow(t, state, choices[1].Name)
	if state.localShell != choices[1].Path || state.localShellMenu.open {
		t.Fatal("choosing PowerShell did not save and close")
	}
	state.Click(hitSettingsLocalShell)
	paintShellSettings(state)
	state.Click(hitSettingsShellEyes.At(0))
	paintShellSettings(state)
	if !state.shellHidden(choices[0]) {
		t.Fatal("the eye did not hide CMD")
	}
	clickPageMenuRowIfEnabled(t, state, choices[0].Name)
	if state.localShell == choices[0].Path || !state.localShellMenu.open {
		t.Fatal("a hidden shell became the default or closed the dropdown")
	}
	state.Click(hitSettingsShellEyes.At(0))
	if state.shellHidden(choices[0]) {
		t.Fatal("the eye did not show CMD again")
	}
	state.localShellMenu.open = false
	state.localShellMenu.discover = func() []localshell.Choice { return choices[:1] }
	state.Click(hitSettingsLocalShell)
	if len(state.localShellMenu.choices) != 1 {
		t.Fatal("opening the dropdown did not refresh installed shells")
	}
	state.selectSettingsCategory(settingsGeneral)
	paintShellSettings(state)
	if state.localShellMenu.open {
		t.Fatal("changing category left the dropdown open")
	}
}

func TestLocalShellDropdownHandlesNoInstalledShells(t *testing.T) {
	state := shellSelectState(t, nil)
	canvas := paintShellSettings(state)
	hit, ok := hitByID(canvas, hitSettingsLocalShell)
	if !ok || hit.Role != gfx.RoleCombobox || !hit.Disabled || hit.Value != state.messages.SettingsLocalShellEmpty {
		t.Fatalf("empty discovery: %+v", hit)
	}
}

func TestConfiguredShellsRunThroughTheWorkbench(t *testing.T) {
	choices := windowsShellChoices(t)
	t.Setenv("PSModulePath", filepath.Join(filepath.Dir(choices[1].Path), "Modules"))
	dir := filepath.Join(t.TempDir(), "shell with spaces")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(choices[0].Path)
	if err != nil {
		t.Fatal(err)
	}
	choices[0].Path = filepath.Join(dir, "cmd.exe")
	if err := os.WriteFile(choices[0].Path, data, 0o700); err != nil {
		t.Fatal(err)
	}
	state := shellSelectState(t, choices)
	paintShellSettings(state)
	state.Click(hitSettingsLocalShell)
	clickPageMenuRow(t, state, choices[0].Name)
	state.Click(hitHostsLocalTerminal)
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || session.term.shell == nil {
		t.Fatalf("configured CMD did not start: %+v", session)
	}
	session.term.send([]byte("set /a 6*7\r"))
	localShellOutput(t, state, session, "42")
	first := session.term.shell
	state.Click(hitSettings)
	state.Click(hitSettingsLocalShell)
	clickPageMenuRow(t, state, choices[1].Name)
	if session.term.shell != first || session.conn.(*localConn).shell != choices[0].Path {
		t.Fatal("selection replaced a running shell")
	}
	state.reconnect(session)
	if session.term.shell == nil || session.conn.(*localConn).shell != choices[1].Path {
		t.Fatal("reconnect did not use the new selection")
	}
	session.term.send([]byte("Write-Output ('powershell-' + (6*7))\r"))
	localShellOutput(t, state, session, "powershell-42")
}

func TestDefaultLocalTerminalFallsBackWhenPowerShellIsRestricted(t *testing.T) {
	dir := t.TempDir()
	restricted := filepath.Join(dir, "powershell.exe")
	if err := os.WriteFile(restricted, []byte("MZ"), 0o600); err != nil {
		t.Fatal(err)
	}
	user := os.Getenv("USERNAME")
	if user == "" {
		t.Skip("USERNAME not set")
	}
	if out, err := exec.Command("icacls", restricted, "/deny", user+":(RX)").CombinedOutput(); err != nil {
		t.Fatalf("icacls /deny failed: %v\n%s", err, out)
	}
	t.Cleanup(func() {
		_ = exec.Command("icacls", restricted, "/remove:d", user).Run()
		_ = os.Remove(restricted)
	})
	cmdPath, err := exec.LookPath("cmd.exe")
	if err != nil {
		t.Fatal(err)
	}
	choices := []localshell.Choice{
		{Name: "Windows PowerShell", Path: restricted, Default: true},
		{Name: "CMD", Path: cmdPath},
	}
	state := newTestState(t, testOptions(t))
	closeShells(t, state)
	state.localShellMenu.discover = func() []localshell.Choice { return choices }
	state.localShellMenu.discoverWSL = func(context.Context) []localshell.Choice { return nil }

	// Opening the default Local Terminal ("本机") with no explicit choice must
	// fall back to CMD when Windows PowerShell is restricted.
	state.Click(hitHostsLocalTerminal)
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || session.term == nil || session.term.shell == nil {
		t.Fatalf("default local terminal did not fall back to CMD: err=%v", session.err)
	}
	if k, ok := session.term.shell.(shellKinder); !ok || k.Kind() != shellkind.Cmd {
		t.Fatalf("fallback shell kind = %v, want %v", session.term.shell, shellkind.Cmd)
	}
	session.term.send([]byte("set /a 6*7\r"))
	localShellOutput(t, state, session, "42")

	// Explicitly selecting the restricted shell must not silently fall back.
	state.localShell = restricted
	explicit := state.openLocalTerminal()
	if explicit.err == nil {
		t.Fatal("explicitly selected restricted shell unexpectedly succeeded")
	}
}

// clickPageMenuRowIfEnabled presses a row of the open page menu that may be inert: a hidden
// shell's row stays disabled, so the press reaches nothing.
func clickPageMenuRowIfEnabled(t *testing.T, state *State, label string) {
	t.Helper()
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 1800})
	for _, hit := range canvas.Hits() {
		if hit.Role == gfx.RoleMenuItem && hit.Label == label && hit.Disabled {
			return
		}
	}
	clickPageMenuRow(t, state, label)
}
