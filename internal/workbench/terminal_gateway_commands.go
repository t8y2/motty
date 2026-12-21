package workbench

import (
	"bytes"
	"strings"

	"motty/internal/sshconn"
	"motty/internal/term"
)

// A gateway's first program may be a menu. Never write integration commands
// to it. Only decorate output after a user's submission between recognizable
// shell prompts. Keep positions, not keystrokes or a second command history.
type gatewayCommand struct {
	prompt    term.Point
	logical   uint64
	submitted bool
}

func (state *State) gatewayCommandBlocks(session *Session) bool {
	return state.effectiveShellIntegration(session.host) != shellIntegrationOff &&
		session.host.isSSH() && !session.isLocal() && !session.host.bootTerminal() &&
		session.containerCommand == "" && !session.host.DeviceConsole && !deviceConsoleSession(session) &&
		sshconn.GatewayBanner(session.serverVersion)
}

func (t *terminal) gatewayPrompt() bool {
	// Bare selection prompts such as "#" are also common in gateway menus.
	before, full, ok := t.screen.LiveCursorRow()
	return strings.Contains(before, "@") && emptyShellPrompt(before, full, ok)
}

func (t *terminal) gatewayCommandInput(p []byte, typing bool) {
	cmd := &t.commandView.gateway
	if cmd.submitted && t.screen.MainScreenKeypadRedraw() {
		// Keys in a main-screen application belong to the submitted command.
		// Keep its anchor until the application restores the shell's screen.
		return
	}
	if !t.commandView.enabled || t.commandReporting || t.screen.Modes().AltScreen ||
		!typing || len(p) == 0 || bytes.ContainsAny(p, "\x03\x04") {
		*cmd = gatewayCommand{}
		return
	}
	if cmd.submitted {
		// More input before a prompt (a password, REPL or continuation)
		// makes it unsafe to infer the end of the original command.
		*cmd = gatewayCommand{}
		return
	}
	if cmd.logical == 0 {
		point, ok := t.screen.CursorPoint()
		if !ok || !t.gatewayPrompt() {
			return
		}
		cmd.prompt = point
		cmd.logical, _ = t.screen.CurrentLogical()
	}
	if at := bytes.IndexAny(p, "\r\n"); at >= 0 {
		if at != len(p)-1 || bytes.HasPrefix(p, []byte("\x1b[200~")) {
			*cmd = gatewayCommand{}
			return
		}
		cmd.submitted = true
	}
}

func (t *terminal) gatewayCommandOutput() {
	cmd := &t.commandView.gateway
	if cmd.logical == 0 {
		return
	}
	if t.commandReporting || t.screen.Modes().AltScreen || t.screen.AtPrompt() {
		*cmd = gatewayCommand{}
		return
	}
	if t.screen.MainScreenKeypadRedraw() {
		return
	}
	logical, ok := t.screen.CurrentLogical()
	if !ok || logical == cmd.logical {
		return
	}
	if !cmd.submitted {
		*cmd = gatewayCommand{}
		return
	}
	if !t.gatewayPrompt() {
		return
	}
	if t.screen.RecordPromptBlock(cmd.prompt, cmd.logical) {
		t.commandView.invalidate()
	}
	*cmd = gatewayCommand{}
}
