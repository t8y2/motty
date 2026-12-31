package workbench

import (
	"bytes"

	"github.com/vivaui/viva/gfx"
	"motty/internal/term"
)

// A click on the line being typed moves the shell's cursor there, as Warp and
// iTerm2 (with Option) do. The terminal cannot place another program's
// cursor, so this sends cursor keys and lets the shell's line editor act on
// them; see term.Terminal.InputMove for when that is sound. Programs that took
// the mouse already had the click, and a press that drags is a selection, not a click.

// terminalInputClick reports whether event asks for the cursor move.
func terminalInputClick(event gfx.PointerEvent) bool {
	return event.Kind == gfx.PointerUp && event.Button == gfx.PointerButtonPrimary &&
		(event.Modifiers == 0 || event.Modifiers == gfx.ModifierAlt)
}

// moveInputCursor sends the cursor keys that take the shell's cursor to
// position. It reports whether the click was used, which includes a click on
// the cursor itself.
func (state *State) moveInputCursor(session *Session, position term.Position) bool {
	terminal := session.term
	// The shell must have reported its prompt and be waiting at it: Windows
	// shells mark the prompt but not command starts, so without the C marker a
	// running program would receive the keys.
	if terminal.shell == nil || terminal.ended || !terminal.commandReporting || terminal.screen.Modes().AltScreen {
		return false
	}
	// Output still in flight can move the cursor the distance is measured from.
	if terminal.takeOutput != nil {
		terminal.takeOutput()
	}
	moves, ok := terminal.screen.InputMove(position)
	if !ok {
		return false
	}
	if moves == 0 {
		return true
	}
	key := gfx.KeyRight
	if moves < 0 {
		key, moves = gfx.KeyLeft, -moves
	}
	press := term.EncodeKey(key, 0, "", terminal.screen.Modes().AppCursorKeys, term.DeleteKeys{})
	terminal.send(bytes.Repeat(press, moves))
	return true
}

// deleteInputSelection edits only a selection owned by the current shell prompt.
// Like click-to-move, the edit belongs to this pane's selected buffer.
func (state *State) deleteInputSelection(session *Session) bool {
	t := session.term
	if !state.terminalBackspaceSelection || state.broadcasting(session.ID) || t.preedit.Composing || t.shell == nil || t.ended || t.transferHoldsInput || !t.commandReporting ||
		!t.inputGuard.active || !t.selection.selected || t.selection.block ||
		t.screen.Modes().AltScreen || t.screen.Modes().Win32Input || t.screen.KeyboardFlags() != 0 {
		return false
	}
	if t.takeOutput != nil {
		t.takeOutput()
	}
	if t.shell == nil || !t.inputGuard.active || !t.selection.selected ||
		t.screen.Modes().AltScreen || t.screen.Modes().Win32Input || t.screen.KeyboardFlags() != 0 {
		return false
	}
	move, count, ok := t.screen.InputSelectionDelete(t.selection.anchor, t.selection.focus)
	if !ok {
		return false
	}
	key := gfx.KeyRight
	if move < 0 {
		key, move = gfx.KeyLeft, -move
	}
	motion, _ := t.encodeTerminalKey(gfx.KeyEvent{Key: key})
	erase, _ := t.encodeTerminalKey(gfx.KeyEvent{Key: gfx.KeyBackspace})
	if len(erase) == 0 || move > 0 && len(motion) == 0 {
		return false
	}
	state.completionFlushPendingCycle(session)
	t.prediction.reset()
	// Output was drained before measuring. Do not move the cursor again
	// between validating the range and delivering the edit.
	if move > 0 {
		wire := bytes.Repeat(motion, move)
		if !t.sendLogicalInput(wire, wire, false, true, false, true) {
			return true
		}
	}
	// Preserve per-key completion and empty-input bookkeeping. In particular,
	// the final Backspace must release the hold set by cursor movement.
	for range count {
		if !t.sendLogicalInput(erase, erase, false, true, false, true) {
			break
		}
	}
	return true
}
