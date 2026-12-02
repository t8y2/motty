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
	press := term.EncodeKey(key, 0, "", terminal.screen.Modes().AppCursorKeys, term.DeleteByte)
	terminal.send(bytes.Repeat(press, moves))
	return true
}

// deleteInputSelection removes the selected text from the shell's editable line
// by sending its line editor the cursor moves and the backspaces that take the
// text away. It reports whether the keys were sent; a selection the shell
// cannot own, such as one that includes the prompt, is left to the usual key.
func (state *State) deleteInputSelection(session *Session) bool {
	terminal := session.term
	if terminal.shell == nil || terminal.ended || !terminal.commandReporting ||
		!terminal.selection.selected || terminal.selection.block || terminal.transferHoldsInput ||
		terminal.screen.Modes().AltScreen {
		return false
	}
	// Output still in flight can move the text the selection names.
	if terminal.takeOutput != nil {
		terminal.takeOutput()
	}
	start, end := terminal.selection.anchor, terminal.selection.focus
	if pointBefore(end, start) {
		start, end = end, start
	}
	moves, characters, ok := terminal.screen.InputDelete(start, end)
	if !ok || characters == 0 {
		return false
	}
	modes := terminal.screen.Modes()
	keys := make([]byte, 0, 16)
	if moves != 0 {
		key := gfx.KeyRight
		if moves < 0 {
			key, moves = gfx.KeyLeft, -moves
		}
		keys = append(keys, bytes.Repeat(term.EncodeKey(key, 0, "", modes.AppCursorKeys, term.DeleteByte), moves)...)
	}
	backspace := term.EncodeKey(gfx.KeyBackspace, 0, "", modes.AppCursorKeys, terminal.backspace.byte())
	keys = append(keys, bytes.Repeat(backspace, characters)...)
	terminal.send(keys)
	terminal.selection.clear()
	terminal.prediction.reset()
	return true
}
