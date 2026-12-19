package workbench

import (
	"regexp"
	"strings"

	"motty/internal/autofill"
	"motty/internal/term"
)

// Password prompt assist settings and prompt tracking. The shared password
// picker in autofill_picker.go owns confirmation for sudo, su and SSH/SCP.

var passwordHintHits = tree.Feature("password-hint")

var hitSettingsPasswordHintToggle = tree.ID(passwordHintHits, "settings-password-hint")

var accountPasswordPrompts = [...]*regexp.Regexp{
	regexp.MustCompile(autofill.SuPromptPattern),
	regexp.MustCompile(autofill.LocalizedPasswordPromptPattern),
	regexp.MustCompile(autofill.SudoPromptPattern),
	regexp.MustCompile(autofill.SSHPromptPattern),
}

func isAccountPasswordPrompt(line string) bool {
	for _, pattern := range accountPasswordPrompts {
		if pattern.MatchString(line) {
			return true
		}
	}
	return false
}

// A prompt's row identity distinguishes a fresh authentication attempt from
// styling or repainting the same question. It is independent of the automatic
// rules' protection against repeatedly sending an answer.
type terminalPasswordPrompt struct {
	line       string
	rowID      uint64
	generation uint64
}

// endsWithPromptColon is the cheap test every recognised prompt passes: the
// last written cell of the cursor row is a colon. Ordinary output stops here,
// without building the logical line or running a pattern over it.
func endsWithPromptColon(cells []term.Cell) bool {
	for i := len(cells) - 1; i >= 0; i-- {
		switch r := cells[i].R; {
		case r == 0 || r == ' ' || cells[i].Attr&term.WideTail != 0:
		default:
			return r == ':' || r == '：'
		}
	}
	return false
}

func (t *terminal) passwordPromptAtCursor() terminalPasswordPrompt {
	if t.screen == nil || t.screen.Modes().AltScreen || t.scrolledBack() ||
		!endsWithPromptColon(t.screen.Row(t.screen.Cursor().Y).Cells) {
		return terminalPasswordPrompt{}
	}
	line, id, ok := t.screen.LogicalLineText(t.screen.Cursor().Y, 1024)
	if !ok {
		return terminalPasswordPrompt{}
	}
	return terminalPasswordPrompt{line: line, rowID: id, generation: t.screen.BufferGeneration()}
}

func (state *State) setPasswordHint(on bool) bool {
	if state.passwordHintOff == !on {
		return false
	}
	state.passwordHintOff = !on
	if !on {
		state.closeAutofillPick()
	}
	return true
}

// notePasswordPrompt looks at the line under the cursor after output arrived and
// tracks password prompts while they wait for input, including for keepalive.
// When the prompt belongs to a command the assistant is running, it also marks
// that command as waiting for the user and hands the keyboard back to the
// terminal, so the person can type the password (or pick a saved identity)
// instead of the command dying at the deadline with the question erased.
func (state *State) notePasswordPrompt(session *Session) {
	t := session.term
	if t.shell == nil || t.ended || t.screen == nil {
		t.passwordHint = ""
		return
	}
	prompt := t.passwordPromptAtCursor()
	waiting := isAccountPasswordPrompt(prompt.line)
	if waiting {
		t.passwordHint = prompt.line
	} else {
		t.passwordHint = ""
	}
	if t.exec != nil && t.exec.awaitingInput.Swap(waiting) != waiting && waiting {
		state.handBackToTerminalForPassword(session)
	}
}

// handBackToTerminalForPassword gives the keyboard to the terminal showing an
// assistant command's password prompt. It moves focus only when the
// assistant panel could be holding it, the message box is empty (so a draft is
// never interrupted), and for an assistant-owned terminal it brings that
// terminal's tab forward even if the user was viewing another one.
func (state *State) handBackToTerminalForPassword(session *Session) {
	if session == nil || state.modal != modalNone || !state.aiPanelVisible() || strings.TrimSpace(state.ai.input.String()) != "" {
		return
	}
	if session.ID != state.activeSessionID {
		if session.aiParentID == 0 || !state.ActivatePane(session.ID) {
			return
		}
		state.syncActiveSession()
	} else if state.activeSection != sectionTerminal {
		if session.aiParentID == 0 {
			return
		}
		state.setActiveSection(sectionTerminal)
	}
	if focus := state.activeTerminalFocusHit(); !focus.IsZero() {
		state.pendingFocus = focus
		if state.options.Invalidate != nil {
			state.options.Invalidate()
		}
	}
}
