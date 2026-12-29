package term

import (
	"maps"
	"slices"
)

// Clone returns an independent copy of the terminal's state: the grid of both
// screens, its lines and their cells and marks, the cursor, the modes, the
// title, tabs, charsets and any escape sequence the parser is in the middle of.
//
// It exists for state replication, where one owner keeps several screens that
// each continue from a different point of the same byte stream (Mosh's received
// states). The owner's callbacks are not copied — the clone has none — and
// neither are inline images, pending notifications or the history ring's spare
// line, which a replicated stream does not carry.
func (t *Terminal) Clone() *Terminal {
	clone := *t
	clone.main.lines = cloneLines(t.main.lines)
	clone.alt.lines = cloneLines(t.alt.lines)
	clone.main.kittyStack = append([]uint32(nil), t.main.kittyStack...)
	clone.alt.kittyStack = append([]uint32(nil), t.alt.kittyStack...)
	if t.scr == &t.main {
		clone.scr = &clone.main
	} else {
		clone.scr = &clone.alt
	}
	if t.hist != nil {
		clone.hist = cloneLines(t.hist)
		clone.histBytes = clone.historyBytes()
	}
	if t.altHistory.hist != nil {
		clone.altHistory.hist = cloneLines(t.altHistory.hist)
		clone.altHistory.histBytes = clone.altHistory.historyBytes()
		clone.altHistory.histSpare = nil
	}
	clone.decoded = nil
	clone.histSpare = nil
	clone.promptSaved = cloneLines(t.promptSaved)
	clone.tabs = append([]bool(nil), t.tabs...)
	clone.hyperlinks = append([]hyperlinkRecord(nil), t.hyperlinks...)
	clone.hyperlinkByTarget = maps.Clone(t.hyperlinkByTarget)
	clone.kittyNotes = append([]kittyPending(nil), t.kittyNotes...)
	clone.runBuf = nil
	clone.reflow = reflow{}
	clone.commands = commandBlockRecorder{}
	// The owner's hooks belong to the terminal they were installed on; a copy
	// that fired them would report one input twice.
	clone.replyFn = nil
	clone.programStatus = t.programStatus.clone()
	clone.programStatusFn = nil
	clone.clipboardFn = nil
	clone.notifyFn = nil
	clone.bellFn = nil
	clone.cwdFn = nil
	clone.cwdReportFn = nil
	clone.shellDirectoryFn = nil
	clone.promptReadyFn = nil
	clone.promptStartFn = nil
	clone.inputEnvironmentFn = nil
	clone.homeDirectoryFn = nil
	clone.pathLink = nil
	clone.commandStartFn = nil
	clone.commandFinishedFn = nil
	clone.syncFn = nil
	clone.screenClearedFn = nil
	clone.lineDroppedFn = nil
	clone.scrollbackClearedFn = nil
	clone.clock = nil
	clone.images = nil
	clone.itermFile = nil
	clone.kitty = nil
	clone.imageOps = nil
	clone.imageCancel = nil
	clone.imageBytes = 0
	clone.imageWake = nil
	clone.parser.osc = append([]byte(nil), t.parser.osc...)
	clone.parser.dcs = append([]byte(nil), t.parser.dcs...)
	clone.parser.apc = append([]byte(nil), t.parser.apc...)
	clone.parser.scratch = nil
	clone.promptRedraw, clone.promptRedrawTail, clone.promptRedrawTracking = false, false, false
	clone.promptRedrawWrite, clone.promptRedrawPrinted, clone.promptRedrawReady, clone.promptRedrawCommand, clone.promptRedrawn = false, false, false, false, false
	return &clone
}

// cloneLines copies a grid's line pointers and the lines they name: a clone
// must not share a row, or a write to either would change both.
func cloneLines(lines []*line) []*line {
	if lines == nil {
		return nil
	}
	cloned := make([]*line, len(lines))
	for i, l := range lines {
		if l == nil { // an unused slot of the history ring
			continue
		}
		c := *l
		if l.kitty != nil {
			c.kitty = copyKittyCells(l.kitty, len(*l.kitty))
		}
		if p := l.packed; p != nil {
			c.packed = &packedLine{chars: slices.Clone(p.chars), runs: slices.Clone(p.runs)}
		}
		c.cells = append([]Cell(nil), l.cells...)
		c.marks = append([]Mark(nil), l.marks...)
		if l.hyperlinks != nil {
			links := append([]uint32(nil), (*l.hyperlinks)...)
			c.hyperlinks = &links
		}
		cloned[i] = &c
	}
	return cloned
}
