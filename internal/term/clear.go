package term

// AllowScrollbackOnClear lets a submitted line or Ctrl+L stand in for a
// missing OSC 133 C. A running command, hidden cursor or mouse reporting
// suggests the input belongs to the program that is still redrawing.
// Leave a pending CSI 3J intact: local input cannot undo a history erase.
func (t *Terminal) AllowScrollbackOnClear() {
	if t.onAlt || t.commandRunning || t.keypadRedraw || !t.modes.CursorVisible || t.modes.Mouse != MouseOff {
		return
	}
	t.mainScreenCleared = false
}

// MainScreenKeypadRedraw reports whether a program is redrawing the main
// screen with application keypad mode and the cursor hidden. The terminal
// records this at a full display erase and clears it when the program leaves
// keypad mode.
func (t *Terminal) MainScreenKeypadRedraw() bool { return !t.onAlt && t.keypadRedraw }

// SetScreenCleared receives a full display erase: the ClearScreen method, CSI
// 2J on the main screen, or a reset. The cursor line is not a block boundary any
// more, so an owner that groups lines should drop its groups.
func (t *Terminal) SetScreenCleared(fn func()) { t.screenClearedFn = fn }

// SetScrollbackCleared receives a history erase, not a display erase. Groups that
// still name lines on the screen stay; ones that lived in the dropped history
// must be pruned.
func (t *Terminal) SetScrollbackCleared(fn func()) { t.scrollbackClearedFn = fn }
