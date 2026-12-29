package workbench

import (
	"path/filepath"
	"runtime"
	"strings"

	"motty/internal/localshell"
)

// openInitialLocalTerminal consumes the request in its destination window, after
// its profile is available. A missing directory uses the usual tab policy.
func (state *State) openInitialLocalTerminal(request LocalTerminalLaunch) {
	choice, ok := state.launchShellChoice(request.Shell)
	if !ok {
		state.showActionError(state.messages.LocalTerminalTitle, request.Shell+" — "+state.messages.KeyUnavailable)
		return
	}
	state.pendingWorkspace, state.pendingPane = 0, 0
	state.pendingDirectory = localStartupDirectory(request.Directory, "")
	// A distribution's own folders use Windows UNC paths that a Windows
	// shell cannot start in. Let the WSL session handle its own folder.
	if localshell.IsWSLUNC(request.Directory) {
		shell := state.resolveLocalShell(Host{localShell: choice.Path})
		if distro, ok := localshell.WSLDistro(shell); ok {
			if _, sameDistro := localshell.WSLPath(request.Directory, distro); sameDistro {
				state.pendingDirectory = localStartupDirectory(request.Directory, shell)
			}
		}
	}
	state.pendingLocalCommand = request.Command
	session := state.openLocalTerminalWith(choice)
	if session == nil {
		state.pendingLocalCommand = ""
		return
	}
	state.ActivatePane(session.ID)
	state.pendingFocus = state.activeTerminalFocusHit()
	for _, dir := range request.ExtraDirectories {
		if dir == "" {
			continue
		}
		state.openInitialLocalTerminal(LocalTerminalLaunch{
			Shell:     request.Shell,
			Directory: dir,
		})
	}
}

// A name selects a shell from the same list as the picker. A full program
// path is passed as an executable, without parsing it as shell text.
func (state *State) launchShellChoice(shell string) (localshell.Choice, bool) {
	if shell == "" {
		return localshell.Choice{}, true
	}
	if validLocalShell(shell) && filepath.IsAbs(shell) {
		if !state.localShellMenu.loaded {
			state.refreshLocalShells()
		}
		key := localStartupKey(shell)
		for _, choice := range state.localShellMenu.choices {
			if localStartupKey(choice.Path) == key {
				return choice, true
			}
		}
		return localshell.Choice{Name: filepath.Base(shell), Path: shell}, true
	}
	if !state.localShellMenu.loaded {
		state.refreshLocalShells()
	}
	for _, choice := range state.localShellMenu.choices {
		base := filepath.Base(choice.Path)
		if strings.EqualFold(choice.Name, shell) || strings.EqualFold(base, shell) ||
			(runtime.GOOS == "windows" && strings.EqualFold(strings.TrimSuffix(strings.ToLower(base), ".exe"), shell)) {
			return choice, true
		}
	}
	// WSL distributions are discovered asynchronously. Their picker labels
	// already contain the distribution name needed by wsl.exe.
	if runtime.GOOS == "windows" && strings.HasPrefix(strings.ToLower(shell), "wsl:") {
		program := localshell.WSLShell(strings.TrimSpace(shell[len("wsl:"):]))
		if distro, ok := localshell.WSLDistro(program); ok {
			return localshell.Choice{Name: localshell.WSLName(distro), Path: program}, true
		}
	}
	return localshell.Choice{}, false
}
