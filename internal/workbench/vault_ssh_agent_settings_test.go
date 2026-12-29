package workbench

import (
	"context"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"motty/internal/localshell"
)

func TestVaultSSHAgentCommandsFollowTheirShellSyntax(t *testing.T) {
	address := `/tmp/motty-agent-1/agent.sock`
	tests := []struct {
		name, goos string
		shell      localshell.Choice
		want       string
	}{
		{"POSIX", "linux", localshell.Choice{Name: "bash", Path: "/bin/bash"}, "SSH_AUTH_SOCK='/tmp/motty-agent-1/agent.sock' ssh-add -l"},
		{"fish", "linux", localshell.Choice{Name: "fish", Path: "/usr/bin/fish"}, "set -lx SSH_AUTH_SOCK '/tmp/motty-agent-1/agent.sock'; ssh-add -l"},
		{"Nushell", "linux", localshell.Choice{Name: "nu", Path: "/usr/bin/nu"}, `$env.SSH_AUTH_SOCK = "/tmp/motty-agent-1/agent.sock"; ssh-add -l`},
		{"PowerShell", "windows", localshell.Choice{Name: "PowerShell 7", Path: `C:\Program Files\PowerShell\7\pwsh.exe`}, "$env:SSH_AUTH_SOCK = '/tmp/motty-agent-1/agent.sock'; ssh-add -l"},
		{"CMD template", "windows", localshell.Choice{Name: "CMD", Path: `C:\Windows\System32\cmd.exe`}, `set "SSH_AUTH_SOCK=/tmp/motty-agent-1/agent.sock" && ssh-add -l`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := vaultSSHAgentCommandFor(test.goos, test.shell, address); got != test.want {
				t.Fatalf("command = %q, want %q", got, test.want)
			}
		})
	}
}

func TestVaultSSHAgentCMDTestCommandDoesNotQuoteSetName(t *testing.T) {
	choice := localshell.Choice{Name: "CMD", Path: `C:\Windows\System32\cmd.exe`}
	command := vaultSSHAgentExecFor("windows", context.Background(), choice, `\\.\pipe\motty-agent-a1b2`)
	if len(command.Args) != 5 || command.Args[1] != "/d" || command.Args[2] != "/s" || command.Args[3] != "/c" {
		t.Fatalf("CMD test argv = %#v", command.Args)
	}
	if got, want := command.Args[4], `set SSH_AUTH_SOCK=\\.\pipe\motty-agent-a1b2&& ssh-add -l`; got != want {
		t.Fatalf("CMD test script = %q, want %q", got, want)
	}
	if strings.Contains(command.Args[4], `motty-agent-a1b2 &&`) {
		t.Fatal("CMD script leaves a space in SSH_AUTH_SOCK before the command separator")
	}
}

func TestVaultSSHAgentShellTestUsesSelectedShellAndExplicitSocket(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the integration fixture uses Unix shell paths")
	}
	state := newTestState(t, testOptions(t))
	if !state.startVaultSSHAgent() {
		t.Fatal("vault SSH agent failed to start")
	}
	state.vaultSSHAgentEnabled = true
	state.localShellMenu.loaded = true
	state.localShellMenu.shells = []localshell.Choice{
		{Name: "sh", Path: "/bin/sh", Default: true},
		{Name: "bash", Path: "/bin/bash"},
	}
	state.vaultSSHAgentShells = []vaultSSHAgentShell{
		{choice: state.localShellMenu.shells[0], command: vaultSSHAgentCommand(state.localShellMenu.shells[0], state.vaultSSHAgent.Address())},
		{choice: state.localShellMenu.shells[1], command: vaultSSHAgentCommand(state.localShellMenu.shells[1], state.vaultSSHAgent.Address())},
	}
	state.testVaultSSHAgentShell(1)
	if !state.vaultSSHAgentShellRunning || state.vaultSSHAgentShellTestIndex != 1 {
		t.Fatalf("running=%v index=%d", state.vaultSSHAgentShellRunning, state.vaultSSHAgentShellTestIndex)
	}
	if state.vaultSSHAgentShells[1].choice.Path != "/bin/bash" {
		t.Fatalf("test used unexpected shell: %+v", state.vaultSSHAgentShells[1].choice)
	}
	// No identities are expected in this fixture, but the process must reach the
	// Motty socket through the selected shell and finish rather than hang.
	deadline := time.Now().Add(3 * time.Second)
	for state.vaultSSHAgentShellRunning && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
		state.Wake()
	}
	if state.vaultSSHAgentShellRunning {
		t.Fatal("agent test did not finish")
	}
	if state.vaultSSHAgentShells[1].output == "" {
		t.Fatal("agent test did not preserve ssh-add terminal output")
	}
	if state.vaultSSHAgentShells[1].status != "" {
		t.Fatalf("agent test status = %q, want no summary beside terminal output", state.vaultSSHAgentShells[1].status)
	}
}

func TestVaultSSHAgentCommandForWindowsShellPath(t *testing.T) {
	for _, shell := range []localshell.Choice{
		{Name: "Git Bash", Path: `C:\Program Files\Git\bin\bash.exe`},
		{Name: "Cygwin", Path: `C:\cygwin64\bin\bash.exe`},
	} {
		if vaultSSHAgentShellSupported("windows", shell) {
			t.Errorf("%s should not be offered for a Windows named-pipe agent", shell.Name)
		}
	}
	for _, shell := range []localshell.Choice{
		{Name: "PowerShell", Path: `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`},
		{Name: "CMD", Path: `C:\Windows\System32\cmd.exe`},
		{Name: "Nushell", Path: `C:\Program Files\nu\nu.exe`},
	} {
		if !vaultSSHAgentShellSupported("windows", shell) {
			t.Errorf("%s should support the Windows named-pipe agent", shell.Name)
		}
	}
}

func TestSelectedVaultSSHAgentShellTracksComboboxValue(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.vaultSSHAgentShells = []vaultSSHAgentShell{
		{choice: localshell.Choice{Name: "bash", Path: "/bin/bash"}},
		{choice: localshell.Choice{Name: "zsh", Path: "/bin/zsh"}},
	}
	state.vaultSSHAgentShellPath = "/bin/bash"
	if got := state.selectedVaultSSHAgentShell(); got != 0 {
		t.Fatalf("selected shell = %d, want bash at 0", got)
	}
	state.vaultSSHAgentShellPath = "/bin/zsh"
	if got := state.selectedVaultSSHAgentShell(); got != 1 {
		t.Fatalf("selected shell = %d, want zsh at 1", got)
	}
	state.vaultSSHAgentShellPath = "/missing/shell"
	if got := state.selectedVaultSSHAgentShell(); got != -1 {
		t.Fatalf("unknown shell = %d, want -1", got)
	}
}

func TestVaultSSHAgentChoicesIncludeConfiguredCustomShell(t *testing.T) {
	state := newTestState(t, testOptions(t))
	if !state.startVaultSSHAgent() {
		t.Fatal("vault SSH agent failed to start")
	}
	state.localShellMenu.loaded = true
	if runtime.GOOS == "windows" {
		state.localShellMenu.shells = []localshell.Choice{{Name: "PowerShell", Path: `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`, Default: true}}
		state.localCustomShells = []localCustomShell{{Name: "My CMD", Path: `C:\custom\cmd.exe`}}
	} else {
		state.localShellMenu.shells = []localshell.Choice{{Name: "bash", Path: "/bin/bash", Default: true}}
		state.localCustomShells = []localCustomShell{{Name: "My Zsh", Path: "/opt/custom/zsh"}}
	}
	state.rebuildLocalShellMenu()
	state.rebuildVaultSSHAgentShells()
	if len(state.vaultSSHAgentShells) != 2 || state.vaultSSHAgentShells[1].choice.Name != state.localCustomShells[0].Name || state.vaultSSHAgentShellPath != state.localShellMenu.shells[0].Path {
		t.Fatalf("agent shell choices = %+v, selected %q", state.vaultSSHAgentShells, state.vaultSSHAgentShellPath)
	}
}

func TestVaultSSHAgentOutputBoundsTerminalBlock(t *testing.T) {
	var output vaultSSHAgentOutput
	chunk := []byte(strings.Repeat("x", 4097))
	for range 10 {
		if n, err := output.Write(chunk); err != nil || n != len(chunk) {
			t.Fatalf("short write: %d, %v", n, err)
		}
	}
	got := output.String()
	if len(got) > (8<<10)+len("\n…") {
		t.Fatalf("trimmed terminal output is too long: %d bytes", len(got))
	}
	if !strings.HasSuffix(got, "\n…") {
		t.Fatal("trimmed output did not include its truncation marker")
	}
}

func TestVaultSSHAgentSettingsPaintOneShellSelectorAndVaultActionsFirst(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.localShellMenu.loaded = true
	state.localShellMenu.shells = []localshell.Choice{vaultAgentTestShell()}
	state.rebuildLocalShellMenu()
	state.toggleVaultSSHAgent()

	var canvas gfx.Canvas
	canvas.SetTree(&tree)
	page := settingsPage{state: state, width: 800, rowHeight: settingsRowHeight}
	state.windowPage().Draw(&canvas, gfx.Rect{Width: 800, Height: 700}, func() {
		state.paintVaultSSHAgentSettingsGroup(&page, state.messages.SettingsVaultEmpty, true,
			components.ButtonAction{ID: hitSettingsVaultForget, Label: state.messages.SettingsVaultForgetAll})
	})

	var combo, forget, toggle gfx.Hit
	var testButtons int
	for _, hit := range canvas.Hits() {
		switch {
		case hit.Role == gfx.RoleCombobox && hit.Label == state.messages.VaultSSHAgentShellSelect:
			if combo.ID.IsZero() {
				combo = hit
			}
		case hit.ID == hitSettingsVaultForget:
			forget = hit
		case hit.ID == hitVaultSSHAgentToggle:
			toggle = hit
		case hit.Label == state.messages.VaultSSHAgentShellTestButton:
			testButtons++
		}
	}
	if combo.ID.IsZero() {
		t.Fatal("shell combobox was not painted")
	}
	if testButtons != 1 {
		t.Fatalf("painted %d shell test buttons, want one", testButtons)
	}
	if forget.ID.IsZero() || toggle.ID.IsZero() || forget.Bounds.Y >= toggle.Bounds.Y {
		t.Fatalf("vault action should be above agent toggle: forget=%v toggle=%v", forget.Bounds, toggle.Bounds)
	}
}

func vaultAgentTestShell() localshell.Choice {
	if runtime.GOOS == "windows" {
		return localshell.Choice{Name: "CMD", Path: `C:\Windows\System32\cmd.exe`, Default: true}
	}
	return localshell.Choice{Name: "bash", Path: "/bin/bash", Default: true}
}

func TestVaultSSHAgentSearchAndCustomShellChanges(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.localShellMenu.loaded = true
	state.localShellMenu.shells = []localshell.Choice{vaultAgentTestShell()}
	state.rebuildLocalShellMenu()
	state.settings.search.Insert(state.messages.VaultSSHAgentShellSelect)
	checkSearch := func(want bool) {
		t.Helper()
		state.settingsSearching()
		found := false
		for _, result := range state.settings.results[:state.settings.count] {
			if result.category == settingsSecurity && result.anchor == state.messages.VaultSSHAgentShellSelect {
				found = true
			}
		}
		if found != want {
			t.Fatalf("search found agent shell: %v, want %v", found, want)
		}
	}
	checkSearch(false)
	state.toggleVaultSSHAgent()
	checkSearch(true)
	custom := localCustomShell{Name: "New", Path: "/custom/nu"}
	state.localCustomShells = []localCustomShell{custom}
	state.rebuildLocalShellMenu()
	state.vaultSSHAgentShellPath = custom.Path
	if index := state.selectedVaultSSHAgentShell(); index != 1 {
		t.Fatalf("added custom shell at %d, want 1", index)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	state.vaultSSHAgentShellRunning = true
	state.vaultSSHAgentShellTestIndex = 1
	state.vaultSSHAgentShellCancel = cancel
	state.localShellMenu.shells = nil
	state.localCustomShells[0].Name = "Renamed"
	state.rebuildLocalShellMenu()
	if !state.vaultSSHAgentShellRunning || state.vaultSSHAgentShellTestIndex != 0 || state.vaultSSHAgentShells[0].choice.Name != "Renamed" {
		t.Fatalf("running test lost on reorder: %+v", state.vaultSSHAgentShells)
	}
	state.localCustomShells = nil
	state.rebuildLocalShellMenu()
	if ctx.Err() == nil || state.vaultSSHAgentShellRunning || state.vaultSSHAgentShellPath != "" {
		t.Fatal("deleted shell retained an active test or selection")
	}
	checkSearch(false)
	state.localShellMenu.shells = []localshell.Choice{vaultAgentTestShell()}
	state.rebuildLocalShellMenu()
	checkSearch(true)
	state.toggleVaultSSHAgent()
	checkSearch(false)
}

func TestVaultSSHAgentShellCancelWithInheritedPipes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell and sleep")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", "sleep 6 & wait")
	var output vaultSSHAgentOutput
	cmd.Stdout, cmd.Stderr = &output, &output
	start := time.Now()
	if err := runLocalShellCommand(cmd); err == nil || ctx.Err() == nil {
		t.Fatalf("shell did not run until cancellation: %v", err)
	}
	if cmd.WaitDelay <= 0 || time.Since(start) > 4*time.Second {
		t.Fatal("inherited pipes must not keep the agent test running")
	}
}
