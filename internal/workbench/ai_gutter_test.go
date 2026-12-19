package workbench

import (
	"slices"
	"strings"
	"testing"
	"time"

	"motty/internal/ai/capture"
	"motty/internal/ai/gate"
)

// TestAIGutterClear replays a shell without command-start markers: submitting
// the command lets the next display erase move the screen it wipes into
// history once, and marks stay on the AI rows wherever they land.
func TestAIGutterClear(t *testing.T) {
	const erase = "\x1b[H\x1b[2J"
	const done = "\r\nGOPAI_test0\r\n"
	for _, test := range []struct {
		name, before, output, after string
		want                        []int // zero-based retained rows, including history
	}{
		{"repeated clear", erase + "\x1b[3J", "cmd\r\nout\r\n" + done, erase + "\x1b[3J$ manual\r\nout", nil},
		{"below cursor", erase + strings.Repeat("old\r\n", 7), "cmd\r\nout\r\n" + done, erase + strings.Repeat("manual\r\n", 10), []int{7, 8}},
		{"saved history", "", "cmd\r\nout\r\n" + done, "$ clear\r\n" + erase + "$ manual", []int{0, 1}},
		{"during output", erase + "old\r\nold\r\n", "cmd\r\n" + erase + "new\r\nresult\r\n" + done, "$ manual", []int{2, 3, 4}},
		{"marker alone", "", "cmd\r\nout\r\n\x1b[0m", done, []int{0, 1}},
		{"manual in same slice", "", "cmd\r\nout\r\n" + done + "$ manual\r\nresult", "", []int{0, 1}},
		{"clear after marker", erase, "cmd\r\nout\r\n" + done + erase + "$ manual\r\nresult", "", []int{0, 1}},
		{"history in same slice", "", "cmd\r\nold\r\n" + erase + "new\r\n" + done, "$ manual", []int{0, 1, 2}},
		{"erase then home", erase + "old\r\nold\r\n", "cmd\r\n\x1b[2J\x1b[Hnew\r\nresult\r\n" + done, "$ manual", []int{2, 3, 4}},
		{"home in next slice", erase + "old\r\nold\r\n", "cmd\r\n\x1b[2J", "\x1b[Hnew\r\nresult\r\n" + done, []int{2, 3, 4}},
		{"erase without home", erase + "old\r\n", "cmd\r\n\x1b[2Jnew\r\n" + done, "$ manual", []int{1, 4}},
		{"erase history", "", "cmd\r\nout\r\n" + done, erase + "\x1b[3J", nil},
		{"alternate screen", "", "cmd\r\nout\r\n" + done, "\x1b[?1049h" + erase + "\x1b[?1049l", []int{0, 1}},
	} {
		t.Run(test.name, func(t *testing.T) {
			state := &State{}
			term := newTerminal(40, 12)
			term.shell = &fakeShell{}
			session := &Session{term: term}
			term.writeScreen([]byte(test.before))
			term.exec = &aiExec{t: term, tap: capture.NewTap("test", 1024), done: make(chan gate.ExecResult, 1)}
			if !state.sendExec(term, []byte("cmd\n")) {
				t.Fatal("command refused")
			}
			state.applyOutput(session, []byte(test.output))
			state.applyOutput(session, []byte(test.after))
			if term.exec != nil {
				t.Fatal("command did not finish")
			}
			if len(term.aiRows) != len(test.want) {
				t.Errorf("got %d marks including stale IDs, want %d", len(term.aiRows), len(test.want))
			}
			for i := range term.screen.RetainedLines() {
				row, _ := term.screen.RetainedRow(i)
				_, marked := term.aiRows[row.ID]
				if marked != slices.Contains(test.want, i) {
					t.Errorf("retained row %d: marked = %t, want marks on %v", i, marked, test.want)
				}
			}
		})
	}
}

// TestAIGutterScrollback checks eviction without an explicit erase.
func TestAIGutterScrollback(t *testing.T) {
	term := newTerminalWithScrollback(40, 2, 1)
	term.aiRows = map[uint64]struct{}{term.screen.Row(0).ID: {}, term.screen.Row(1).ID: {}}
	term.writeScreen([]byte("cmd\r\nout\r\n$ manual\r\n"))
	row, _ := term.screen.RetainedRow(0)
	if _, ok := term.aiRows[row.ID]; !ok || len(term.aiRows) != 1 {
		t.Fatalf("marks = %v, want only retained output %d", term.aiRows, row.ID)
	}
	term.screen.SetScrollbackLimit(0)
	if len(term.aiRows) != 0 {
		t.Fatalf("stale marks after shrinking history: %v", term.aiRows)
	}
}

// TestAIGutterLocalClear checks that Ctrl+K keeps just the marked cursor row.
func TestAIGutterLocalClear(t *testing.T) {
	term := newTerminal(40, 3)
	term.writeScreen([]byte("old\r\noutput\r\ncurrent"))
	kept, _ := term.screen.LiveCursorStamp()
	term.aiRows = map[uint64]struct{}{term.screen.Row(1).ID: {}, kept: {}}
	term.clearScreen((&State{}).messages)
	if _, ok := term.aiRows[kept]; !ok || len(term.aiRows) != 1 || term.screen.Row(0).ID != kept {
		t.Fatalf("after local clear: marks = %v, want only cursor row %d", term.aiRows, kept)
	}
}

// TestAIGutterPumpSlices ends the command in the first slice of a single drain.
func TestAIGutterPumpSlices(t *testing.T) {
	state := &State{}
	state.options.Invalidate = func() {}
	shell := &fakeShell{}
	term := newTerminal(40, 12)
	term.shell = shell
	term.exec = &aiExec{t: term, tap: capture.NewTap("test", 1024), done: make(chan gate.ExecResult, 1)}
	if !state.sendExec(term, []byte("cmd\n")) {
		t.Fatal("command refused")
	}
	// Pad with ignored NULs so the manual command starts in the next slice.
	const first = "cmd\r\nout\r\n\r\nGOPAI_test0\r\n"
	shell.say(strings.Repeat("\x00", pumpSlice-len(first)) + first + "$ manual\r\nresult")
	state.pumpFor(&Session{term: term}, time.Minute)
	if term.exec != nil || len(term.rx) != 0 || term.screen.RowText(2) != "$ manual" || term.screen.RowText(3) != "result" {
		t.Fatal("expected the command to finish and manual output to render in one pump")
	}
	for i := range 4 {
		if _, marked := term.aiRows[term.screen.Row(i).ID]; marked != (i < 2) {
			t.Errorf("row %d: marked = %t, want marks only on cmd and out", i, marked)
		}
	}
}

// TestAIGutterHover checks that the tooltip follows the painted strip, not the terminal row.
func TestAIGutterHover(t *testing.T) {
	state, _, _, shell := liveSession(t)
	shell.say("cmd\r\noutput\r\n$ ")
	state.Wake()
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	term := session.term
	term.aiRows = map[uint64]struct{}{term.screen.Row(1).ID: {}}
	view := openWorkbenchHeadless(t, state)
	grid := state.layoutForSession(session.ID)
	x, y := grid.area.X+5, grid.top+1.5*state.cellHeight
	for _, point := range []struct {
		x, y float32
		want bool
	}{{x, y, true}, {grid.left + 1, y, false}, {x, y + state.cellHeight, false}} {
		if err := view.Driver().Move(point.x, point.y); err != nil {
			t.Fatal(err)
		}
		if err := view.Wait(time.Second); err != nil {
			t.Fatal(err)
		}
		shown := false
		for _, label := range view.Snapshot().Labels {
			if label.Value == state.messages.Tools.AIGutterHint {
				shown = true
			}
		}
		if shown != point.want {
			t.Errorf("at (%v, %v): AI tooltip shown = %t, want %t", point.x, point.y, shown, point.want)
		}
	}
}
