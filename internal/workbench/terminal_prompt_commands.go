package workbench

import (
	"bytes"
	"strings"

	"motty/internal/term"
)

// promptCommand is a command line the terminal saw the user submit and the
// shell echo between two recognizable prompts, used to decorate output as a
// command block when the shell reports no OSC 133 markers of its own. Keep
// positions, not keystrokes or a second command history.
type promptCommand struct {
	prompt    term.Point
	logical   uint64
	submitted bool
}

// promptCommandBlocks reports whether this session may decorate commands from
// the screen. Any SSH shell can end up without integration: a shell the
// integration does not cover (dash, BusyBox ash, ksh), an account whose
// activation line failed, or a bastion that refuses a second session. The
// fallback never writes to the remote and stands aside for trusted markers.
func (state *State) promptCommandBlocks(session *Session) bool {
	return !state.shellIntegrationOff && !session.host.NoShellIntegration &&
		session.host.isSSH() && !session.isLocal() && !session.host.bootTerminal() &&
		session.containerCommand == "" && !session.host.DeviceConsole && !deviceConsoleSession(session)
}

// promptCommandPrompt reports whether the live cursor row holds a familiar
// empty shell prompt. A gateway or an unrecognized server may draw a bare "#"
// or "$" menu prompt, so those keep requiring the user@host form; a standard
// server uses the same screen-line proof the assistant and keepalive trust.
func (t *terminal) promptCommandPrompt() bool {
	before, full, ok := t.screen.LiveCursorRow()
	if !emptyShellPrompt(before, full, ok) {
		return false
	}
	return !t.promptMenu || strings.Contains(before, "@")
}

func (t *terminal) promptCommandInput(p []byte, typing bool) {
	cmd := &t.commandView.prompt
	if cmd.submitted && t.screen.MainScreenKeypadRedraw() {
		// Keys in a main-screen application belong to the submitted command.
		// Keep its anchor until the application restores the shell's screen.
		return
	}
	if !t.commandView.enabled || t.commandReporting || t.screen.Modes().AltScreen ||
		!typing || len(p) == 0 || bytes.ContainsAny(p, "\x03\x04") {
		*cmd = promptCommand{}
		return
	}
	if cmd.submitted {
		// More input before a prompt (a password, REPL or continuation)
		// makes it unsafe to infer the end of the original command.
		*cmd = promptCommand{}
		return
	}
	if cmd.logical == 0 {
		point, ok := t.screen.CursorPoint()
		if !ok || !t.promptCommandPrompt() {
			return
		}
		cmd.prompt = point
		cmd.logical, _ = t.screen.CurrentLogical()
	}
	if at := bytes.IndexAny(p, "\r\n"); at >= 0 {
		if at != len(p)-1 || bytes.HasPrefix(p, []byte("\x1b[200~")) {
			*cmd = promptCommand{}
			return
		}
		cmd.submitted = true
	}
}

func (t *terminal) promptCommandOutput() {
	cmd := &t.commandView.prompt
	if cmd.logical == 0 {
		return
	}
	if t.commandReporting || t.screen.Modes().AltScreen || t.screen.AtPrompt() {
		*cmd = promptCommand{}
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
		*cmd = promptCommand{}
		return
	}
	if !t.promptCommandPrompt() {
		return
	}
	if t.screen.RecordPromptBlock(cmd.prompt, cmd.logical) {
		t.commandView.invalidate()
	}
	*cmd = promptCommand{}
}
