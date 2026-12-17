package workbench

import (
	"slices"
	"strings"
	"testing"
	"time"

	"motty/internal/ai/capture"
	"motty/internal/ai/gate"
)

// TestAIGutterClear replays a shell without command-start markers, where a
// second display erase reuses the screen rows instead of saving another frame.
func TestAIGutterClear(t *testing.T) {
	const erase = "\x1b[H\x1b[2J"
	const done = "\r\nGOPAI_test0\r\n"
	for _, test := range []struct {
		name, before, output, after string
		want                        []int // zero-based retained rows, including history
	}{
		{"repeated clear", erase + "\x1b[3J", "cmd\r\nout\r\n" + done, erase + "\x1b[3J$ manual\r\nout", nil},
		{"below cursor", erase + strings.Repeat("old\r\n", 7), "cmd\r\nout\r\n" + done, erase + strings.Repeat("manual\r\n", 10), nil},
		{"saved history", "", "cmd\r\nout\r\n" + done, "$ clear\r\n" + erase + "$ manual", []int{0, 1}},
		{"during output", erase + "old\r\nold\r\n", "cmd\r\n" + erase + "new\r\nresult\r\n" + done, "$ manual", []int{0, 1}},
		{"marker alone", "", "cmd\r\nout\r\n\x1b[0m", done, []int{0, 1}},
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
