package workbench

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/localshell"
)

const vaultSSHAgentShellTimeout = 8 * time.Second

var (
	hitVaultSSHAgentShellTest = tree.Sub(settingsHits, tree.Name("settings-vault-ssh-agent-shell-test"))
	hitVaultSSHAgentShellCopy = tree.Sub(settingsHits, tree.Name("settings-vault-ssh-agent-shell-copy"))
)

type vaultSSHAgentShell struct {
	choice  localshell.Choice
	command string
	status  string
	output  string
}

func (state *State) vaultSSHAgentShellVisible() bool {
	return state.vaultSSHAgentEnabled && state.vaultSSHAgent != nil && len(state.vaultSSHAgentShells) != 0
}

func (state *State) paintVaultSSHAgentSettingsGroup(page *settingsPage, vaultDescription string, vaultEmpty bool, vaultActions ...components.ButtonAction) {
	m := state.messages
	page.groupAt(m.SettingsVault, m.SettingsVault, func() {
		page.actionRow(m.SettingsVaultContents, vaultDescription, vaultEmpty, vaultActions...)
		description := m.VaultSSHAgentDescription
		if state.vaultSSHAgent != nil {
			description = fmt.Sprintf(m.VaultSSHAgentActiveFmt, state.vaultSSHAgent.Address())
		}
		page.toggleRow(m.VaultSSHAgentToggle, description, state.vaultSSHAgentEnabled, hitVaultSSHAgentToggle)
		if !state.vaultSSHAgentShellVisible() {
			return
		}
		selected := state.selectedVaultSSHAgentShell()
		if selected < 0 {
			return
		}
		paths := make([]string, 0, len(state.vaultSSHAgentShells))
		for _, shell := range state.vaultSSHAgentShells {
			paths = append(paths, shell.choice.Path)
		}
		controlWidth := min(float32(270), max(page.width-60, 0))
		var pickedShell int = -1
		page.lineWith(m.VaultSSHAgentShellSelect, "", controlWidth, func() {
			combo := ui.Combobox(&state.vaultSSHAgentShellPath, paths, func(path string) string {
				for _, shell := range state.vaultSSHAgentShells {
					if shell.choice.Path == path {
						return shell.choice.Name
					}
				}
				return filepath.Base(path)
			}, m.VaultSSHAgentShellSelect).Width(controlWidth).Empty(m.SettingsLocalShellEmpty)
			if combo.Changed() {
				pickedShell = state.selectedVaultSSHAgentShell()
			}
		})
		if pickedShell >= 0 {
			selected = pickedShell
			state.vaultSSHAgentShells[selected].status = state.messages.VaultSSHAgentShellTestReady
		}
		index := selected
		shell := &state.vaultSSHAgentShells[index]
		page.separator()
		ui.Column().FillWidth().PadSides(10, 18, 12, 18).Gap(8).Children(func() {
			ui.Wrap(shell.command).Mono().FontSize(metrics.FontSizeS).Color(state.pal.text).
				Background(state.pal.terminal).Radius(radius.control).Pad(8).FillWidth()
			ui.Row().Gap(8).Items(ui.Center).Children(func() {
				ui.Button(m.VaultSSHAgentShellTestButton).Small().Hit(hitVaultSSHAgentShellTest.At(index), m.VaultSSHAgentShellTestButton).
					Disabled(state.vaultSSHAgentShellRunning)
				ui.Button(m.VaultSSHAgentShellCopyButton).Small().Hit(hitVaultSSHAgentShellCopy.At(index), m.VaultSSHAgentShellCopyButton)
			})
			if shell.output != "" {
				ui.Wrap(shell.output).Mono().FontSize(metrics.FontSizeS).Color(state.pal.text).
					Background(state.pal.terminal).Radius(radius.control).Pad(8).FillWidth()
			}
			if shell.status != "" {
				ui.Wrap(shell.status).FontSize(metrics.FontSizeS).Color(state.pal.muted).LineHeight(18)
			}
		})
	})
}

// Keep results and any running test with the executable when a custom
// shell is edited or the asynchronously discovered WSL entries arrive.
func (state *State) rebuildVaultSSHAgentShells() {
	previous := state.vaultSSHAgentShells
	state.vaultSSHAgentShells = nil
	running := -1
	for _, choice := range state.localShellMenu.choices {
		if _, isWSL := localshell.WSLDistro(choice.Path); isWSL {
			continue // Motty's Windows named pipe is not a Unix socket inside WSL.
		}
		if !vaultSSHAgentShellSupported(runtime.GOOS, choice) {
			continue
		}
		shell := vaultSSHAgentShell{
			choice: choice, command: vaultSSHAgentCommand(choice, state.vaultSSHAgent.Address()),
			status: state.messages.VaultSSHAgentShellTestReady,
		}
		for index, old := range previous {
			if old.choice.Path == choice.Path {
				shell.status, shell.output = old.status, old.output
				if state.vaultSSHAgentShellRunning && index == state.vaultSSHAgentShellTestIndex {
					running = len(state.vaultSSHAgentShells)
				}
				break
			}
		}
		state.vaultSSHAgentShells = append(state.vaultSSHAgentShells, shell)
	}
	if state.vaultSSHAgentShellRunning && running < 0 {
		state.cancelVaultSSHAgentShellTest()
	}
	state.vaultSSHAgentShellTestIndex = running
	if len(state.vaultSSHAgentShells) == 0 {
		state.vaultSSHAgentShellPath = ""
		return
	}
	if state.vaultSSHAgentShellPath == "" || state.selectedVaultSSHAgentShell() < 0 {
		selected := 0
		for index, shell := range state.vaultSSHAgentShells {
			if shell.choice.Default {
				selected = index
				break
			}
		}
		state.vaultSSHAgentShellPath = state.vaultSSHAgentShells[selected].choice.Path
	}
}

func (state *State) selectedVaultSSHAgentShell() int {
	for index, shell := range state.vaultSSHAgentShells {
		if shell.choice.Path == state.vaultSSHAgentShellPath {
			return index
		}
	}
	return -1
}

func (state *State) cancelVaultSSHAgentShellTest() {
	state.vaultSSHAgentShellCheck++
	if state.vaultSSHAgentShellCancel != nil {
		state.vaultSSHAgentShellCancel()
		state.vaultSSHAgentShellCancel = nil
	}
	state.vaultSSHAgentShellRunning = false
	state.vaultSSHAgentShellTestIndex = -1
}

func (state *State) testVaultSSHAgentShell(index int) {
	if state.vaultSSHAgent == nil || state.vaultSSHAgentShellRunning || index < 0 || index >= len(state.vaultSSHAgentShells) {
		return
	}
	address := state.vaultSSHAgent.Address()
	shell := state.vaultSSHAgentShells[index].choice
	ctx, cancel := context.WithTimeout(context.Background(), vaultSSHAgentShellTimeout)
	state.vaultSSHAgentShellCheck++
	check := state.vaultSSHAgentShellCheck
	state.vaultSSHAgentShellCancel = cancel
	state.vaultSSHAgentShellRunning = true
	state.vaultSSHAgentShellTestIndex = index
	state.vaultSSHAgentShells[index].status = state.messages.VaultSSHAgentShellTestRunning
	state.vaultSSHAgentShells[index].output = ""
	go func() {
		defer cancel()
		command := vaultSSHAgentExec(ctx, shell, address)
		command.Env = vaultSSHAgentShellTestEnvironment()
		var output vaultSSHAgentOutput
		command.Stdout, command.Stderr = &output, &output
		err := runLocalShellCommand(command)
		text := output.String()
		state.aiPost(func(current *State) {
			if current.vaultSSHAgentShellCheck != check {
				return
			}
			shell := &current.vaultSSHAgentShells[current.vaultSSHAgentShellTestIndex]
			current.vaultSSHAgentShellRunning = false
			current.vaultSSHAgentShellCancel = nil
			current.vaultSSHAgentShellTestIndex = -1
			shell.output = text
			switch {
			case shell.output != "":
				shell.status = ""
			case err != nil:
				shell.output = err.Error()
				shell.status = ""
			default:
				shell.status = current.messages.VaultSSHAgentShellTestEmpty
			}
		})
	}()
}

func vaultSSHAgentCommand(shell localshell.Choice, address string) string {
	return vaultSSHAgentCommandFor(runtime.GOOS, shell, address)
}

func vaultSSHAgentCommandFor(goos string, shell localshell.Choice, address string) string {
	base := shellProgramName(shell.Path)
	switch {
	case strings.Contains(base, "fish"):
		return "set -lx SSH_AUTH_SOCK '" + fishShellQuote(address) + "'; ssh-add -l"
	case base == "nu" || base == "nu.exe":
		return "$env.SSH_AUTH_SOCK = " + strconv.Quote(address) + "; ssh-add -l"
	case strings.Contains(base, "xonsh"):
		return "$SSH_AUTH_SOCK = " + strconv.Quote(address) + "; ssh-add -l"
	case strings.Contains(base, "elvish"):
		return "set-env SSH_AUTH_SOCK " + strconv.Quote(address) + "; ssh-add -l"
	case strings.Contains(base, "csh") || strings.Contains(base, "tcsh"):
		return "setenv SSH_AUTH_SOCK '" + cShellQuote(address) + "'; ssh-add -l"
	case strings.Contains(base, "powershell") || base == "pwsh.exe" || base == "pwsh":
		return "$env:SSH_AUTH_SOCK = '" + strings.ReplaceAll(address, "'", "''") + "'; ssh-add -l"
	case goos == "windows" && base == "cmd.exe":
		return "set \"SSH_AUTH_SOCK=" + strings.ReplaceAll(address, "\"", "\"\"") + "\" && ssh-add -l"
	case goos == "windows" && (strings.Contains(base, "bash") || strings.Contains(base, "zsh")):
		return "export SSH_AUTH_SOCK='" + posixShellQuote(address) + "'; ssh-add -l"
	default:
		return "SSH_AUTH_SOCK='" + posixShellQuote(address) + "' ssh-add -l"
	}
}

func posixShellQuote(value string) string { return strings.ReplaceAll(value, "'", "'\\''") }

func fishShellQuote(value string) string {
	return strings.NewReplacer("\\", "\\\\", "'", "\\'").Replace(value)
}

func cShellQuote(value string) string {
	return strings.NewReplacer("\\", "\\\\", "'", "\\'").Replace(value)
}

func shellProgramName(program string) string {
	return strings.ToLower(filepath.Base(strings.ReplaceAll(program, `\`, `/`)))
}

func vaultSSHAgentShellSupported(goos string, shell localshell.Choice) bool {
	if goos != "windows" {
		return true
	}
	base := shellProgramName(shell.Path)
	// POSIX compatibility layers expect a Unix-domain socket. Motty's Windows
	// agent is a named pipe, which those ssh-add binaries cannot use directly.
	return !strings.Contains(base, "bash") && !strings.Contains(base, "zsh") &&
		!strings.Contains(base, "fish") && !strings.Contains(base, "csh") &&
		!strings.Contains(base, "tcsh") && !strings.Contains(base, "dash") &&
		!strings.Contains(base, "ksh")
}

func (state *State) clickVaultSSHAgentShell(id gfx.ID) bool {
	if index, ok := id.In(hitVaultSSHAgentShellCopy); ok && index >= 0 && index < len(state.vaultSSHAgentShells) {
		if err := state.options.SetClipboardText(state.vaultSSHAgentShells[index].command); err != nil {
			state.vaultSSHAgentShells[index].status = fmt.Sprintf(state.messages.StatusClipboardFailedFmt, err)
		} else {
			state.vaultSSHAgentShells[index].status = state.messages.VaultSSHAgentShellCopied
		}
		return true
	}
	if index, ok := id.In(hitVaultSSHAgentShellTest); ok && index >= 0 && index < len(state.vaultSSHAgentShells) {
		state.testVaultSSHAgentShell(index)
		return true
	}
	return false
}

func vaultSSHAgentExec(ctx context.Context, shell localshell.Choice, address string) *exec.Cmd {
	return vaultSSHAgentExecFor(runtime.GOOS, ctx, shell, address)
}

func vaultSSHAgentExecFor(goos string, ctx context.Context, shell localshell.Choice, address string) *exec.Cmd {
	base := shellProgramName(shell.Path)
	switch {
	case goos == "windows" && (strings.Contains(base, "powershell") || base == "pwsh.exe" || base == "pwsh"):
		script := "$env:SSH_AUTH_SOCK = '" + strings.ReplaceAll(address, "'", "''") + "'; ssh-add -l"
		return exec.CommandContext(ctx, shell.Path, "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", script)
	case goos == "windows" && base == "cmd.exe":
		// The pipe name Motty generates has no spaces or quotes. Keep this
		// unquoted so Go's Windows argv quoting does not pass backslash-quotes
		// through cmd.exe /c, where they do not quote the set variable name.
		script := "set SSH_AUTH_SOCK=" + strings.ReplaceAll(address, "\"", "") + "&& ssh-add -l"
		return exec.CommandContext(ctx, shell.Path, "/d", "/s", "/c", script)
	case strings.Contains(base, "fish"):
		script := "set -lx SSH_AUTH_SOCK '" + fishShellQuote(address) + "'; ssh-add -l"
		return exec.CommandContext(ctx, shell.Path, "--no-config", "-c", script)
	case base == "nu" || base == "nu.exe":
		script := "$env.SSH_AUTH_SOCK = " + strconv.Quote(address) + "; ssh-add -l"
		return exec.CommandContext(ctx, shell.Path, "--no-config-file", "-c", script)
	case strings.Contains(base, "xonsh"):
		script := "$SSH_AUTH_SOCK = " + strconv.Quote(address) + "; ssh-add -l"
		return exec.CommandContext(ctx, shell.Path, "--no-rc", "-c", script)
	case strings.Contains(base, "elvish"):
		script := "set-env SSH_AUTH_SOCK " + strconv.Quote(address) + "; ssh-add -l"
		return exec.CommandContext(ctx, shell.Path, "-no-rc", "-c", script)
	case strings.Contains(base, "csh") || strings.Contains(base, "tcsh"):
		script := "setenv SSH_AUTH_SOCK '" + cShellQuote(address) + "'; ssh-add -l"
		return exec.CommandContext(ctx, shell.Path, "-f", "-c", script)
	case base == "bash" || base == "bash.exe":
		script := "SSH_AUTH_SOCK='" + posixShellQuote(address) + "' ssh-add -l"
		return exec.CommandContext(ctx, shell.Path, "--noprofile", "--norc", "-c", script)
	case base == "zsh" || base == "zsh.exe":
		script := "SSH_AUTH_SOCK='" + posixShellQuote(address) + "' ssh-add -l"
		return exec.CommandContext(ctx, shell.Path, "-f", "-c", script)
	default:
		script := "SSH_AUTH_SOCK='" + posixShellQuote(address) + "' ssh-add -l"
		return exec.CommandContext(ctx, shell.Path, "-c", script)
	}
}

func vaultSSHAgentShellTestEnvironment() []string {
	environment := replaceEnvironment(os.Environ(), "LC_ALL", "C")
	environment = replaceEnvironment(environment, "LANG", "C")
	return removeEnvironment(environment, "BASH_ENV", "ENV", "ZDOTDIR", "XONSHRC")
}

// Drain stdout and stderr together, retaining only the first 8 KiB.
type vaultSSHAgentOutput struct {
	data      [8 << 10]byte
	used      int
	truncated bool
}

func (output *vaultSSHAgentOutput) Write(p []byte) (int, error) {
	n := copy(output.data[output.used:], p)
	output.used += n
	output.truncated = output.truncated || n < len(p)
	return len(p), nil
}

func (output *vaultSSHAgentOutput) String() string {
	text := strings.TrimSpace(strings.ToValidUTF8(string(output.data[:output.used]), "�"))
	if output.truncated {
		text += "\n…"
	}
	return text
}

func replaceEnvironment(environment []string, name, value string) []string {
	prefix := name + "="
	out := make([]string, 0, len(environment)+1)
	for _, entry := range environment {
		key, _, hasValue := strings.Cut(entry, "=")
		if !hasValue || !strings.EqualFold(key, name) {
			out = append(out, entry)
		}
	}
	return append(out, prefix+value)
}

func removeEnvironment(environment []string, names ...string) []string {
	out := environment[:0]
	for _, entry := range environment {
		key, _, ok := strings.Cut(entry, "=")
		remove := false
		if ok {
			for _, name := range names {
				if strings.EqualFold(key, name) {
					remove = true
					break
				}
			}
		}
		if !remove {
			out = append(out, entry)
		}
	}
	return out
}
