package term

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

const (
	testBlockA = "\x1b]133;A;motty=t\x07"
	testBlockB = "\x1b]133;B;motty=t\x07"
	testBlockC = "\x1b]133;C;motty=t\x07"
	testBlockD = "\x1b]133;D;0;motty=t\x07"
)

func commandTerminal() *Terminal {
	terminal := New(40, 8, 100)
	terminal.SetPromptToken("t")
	terminal.SetCommandBlocks(true)
	return terminal
}

// A wrapper can exit on SIGINT while its child is still printing a backtrace.
// The shell can also print its own notices before it reports the next prompt.
func TestCommandBlockInterruptedBacktrace(t *testing.T) {
	const (
		done  = "\x1b]133;D;130;motty=t\a"
		first = "app(+0xf853) [0x5500f853]\r\n"
		head  = first + "\r\n/lib/libc.so.6(+0x45d10) [0x75045d10]\r\n/lib/libc.so.6(+0xa0506) [0x750a0506]\r\n"
		wait  = "/lib/libc.so.6(epoll_wait+0x5e) [0x75002a81]\r\n"
		entry = "/lib/libc.so.6(__libc_start_main+0x80) [0x75002a80]\r\n"
		last  = "app(+0xeef5) [0x5500eef5]\r\n"
		tail  = wait + "/lib/libsystemd.so.0(sd_event_wait+0x16) [0x70321abc]\r\n" +
			"/lib/libsystemd.so.0(sd_event_run+0x15b) [0x70325abc]\r\n" +
			"/lib/libsystemd.so.0(sd_event_loop+0x5f) [0x70326abc]\r\n" +
			"/lib/libX.so.2(exec+0x15) [0x71002d30]\r\n/lib/libCore.so.7(exec+0x54) [0x72004250]\r\n" +
			"app(+0xdee7) [0x5500dee7]\r\n/lib/libc.so.6(+0x2a601) [0x7502a601]\r\n" + entry + last
		notice = "hook notice\r\n"
	)
	for _, tc := range []struct {
		name, before, after, extra string
	}{
		{"ten frames", head, tail, tail},
		{"notice after trace", head, tail + notice, tail},
		{"notice interrupts trace", head, wait + notice + entry + last, ""},
		{"notice only", head, notice, ""},
		{"no preceding trace", "ordinary output\r\n", tail, ""},
		{"incomplete trace", head, wait + entry, ""},
		{"different image", head, wait + entry + "app(+0xeef5) [0x6600eef5]\r\n", ""},
		{"new trace", head, first + tail, ""},
		{"already at prompt", head, testBlockA + tail, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := commandTerminal()
			tr.Write([]byte(testBlockA + "$ " + testBlockB + "wrapper\r\n" + testBlockC + "^C\r\n" + tc.before + done))
			before := tr.CommandBlocks()
			if len(before) != 1 || !before[0].Finished || !before[0].Foldable {
				t.Fatalf("at D: %+v", before)
			}
			tr.Write([]byte(tc.after + testBlockA + "$ " + testBlockB + "unloading addon\r\n"))
			for _, cols := range []int{40, 120} {
				tr.Resize(cols, 8)
				blocks := tr.CommandBlocks()
				if len(blocks) != 1 || blocks[0].ID != before[0].ID || !blocks[0].Foldable {
					t.Fatalf("at A: %+v", blocks)
				}
				b := blocks[0]
				got := tr.SelectedRange(Point{Line: tr.RetainedLine(b.HiddenStart)}, Point{Line: tr.RetainedLine(b.End - 1), Column: cols - 1})
				want := strings.ReplaceAll(strings.TrimSuffix("^C\r\n"+tc.before+tc.extra, "\r\n"), "\r\n", "\n")
				if got != want {
					t.Fatalf("width %d: hidden output = %q, want %q", cols, got, want)
				}
			}
		})
	}
}

func TestCommandBlocksCaptureTheOutputButNotTheNextPrompt(t *testing.T) {
	terminal := commandTerminal()
	terminal.Write([]byte(testBlockA + "$ " + testBlockB + "printf hi\r\n" + testBlockC +
		"first\r\nsecond\r\n" + testBlockD + testBlockA + "$ " + testBlockB))

	blocks := terminal.CommandBlocks()
	if len(blocks) != 1 {
		t.Fatalf("blocks = %+v, want one", blocks)
	}
	block := blocks[0]
	if !block.Foldable || !block.Finished || block.HiddenStart <= block.Start || block.End <= block.HiddenStart {
		t.Fatalf("block = %+v, want a foldable command with hidden output", block)
	}
	hidden := block.End - block.HiddenStart
	if hidden != 2 {
		t.Fatalf("hidden rows = %d, want the two output rows", hidden)
	}
	if got := terminal.RowText(block.Start); got != "$ printf hi" {
		t.Fatalf("block starts with %q, want its prompt and command", got)
	}
	if got := terminal.RowText(block.End); got != "$" {
		t.Fatalf("row at exclusive block end = %q, want the next prompt", got)
	}
}

func TestCommandBlockIncludesTheWholeFrameAfterAMainScreenClear(t *testing.T) {
	for _, earlierOutput := range []string{"", "before the clear\r\n"} {
		terminal := commandTerminal()
		terminal.Write([]byte("older output\r\n" + testBlockA + "$ " + testBlockB + "top\r\n" + testBlockC +
			earlierOutput + "\x1b=\x1b[?25l\x1b[H\x1b[2Jtop - first row\r\nTasks: 2\r\n\x1b>\x1b[?25h" +
			testBlockD + testBlockA + "$ " + testBlockB))
		blocks := terminal.CommandBlocks()
		if len(blocks) != 1 || !blocks[0].Foldable {
			t.Fatalf("expected a foldable block, got %+v", blocks)
		}
		block := blocks[0]
		want := []string{"top - first row", "Tasks: 2"}
		if earlierOutput != "" {
			want = append([]string{"before the clear"}, want...)
		}
		var hidden []string
		for row := block.HiddenStart; row < block.End; row++ {
			hidden = append(hidden, terminal.bufferLine(row).text(terminal.cols))
		}
		if !slices.Equal(hidden, want) {
			t.Fatalf("fold hides %q, want %q", hidden, want)
		}
	}
}

// The terminal starts the next prompt on a row of its own when the output did
// not end in a newline, so the unfinished last row belongs to the command.
func TestCommandBlockIncludesAnUnterminatedLastRow(t *testing.T) {
	for _, test := range []struct {
		name, output string
		want         []string
	}{
		{"only row", `{"status":"ok"}`, []string{`{"status":"ok"}`}},
		{"after other rows", "first\r\nsecond\r\nlast", []string{"first", "second", "last"}},
		{"exactly full row", "first\r\n" + strings.Repeat("x", 40), []string{"first", strings.Repeat("x", 40)}},
		{"soft-wrapped row", "first\r\n" + strings.Repeat("y", 50), []string{"first", strings.Repeat("y", 40), strings.Repeat("y", 10)}},
		{"scrolls at the bottom", strings.Repeat("row\r\n", 9) + "last", append(slices.Repeat([]string{"row"}, 9), "last")},
		{"trailing newline", "first\r\n", []string{"first"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			terminal := commandTerminal()
			terminal.Write([]byte(testBlockA + "$ " + testBlockB + "cmd\r\n" + testBlockC + test.output +
				testBlockD + testBlockA + "$ " + testBlockB))
			check := func(when string) {
				t.Helper()
				blocks := terminal.CommandBlocks()
				if len(blocks) != 1 || !blocks[0].Foldable {
					t.Fatalf("%s: blocks = %+v, want one foldable block", when, blocks)
				}
				var hidden []string
				for row := blocks[0].HiddenStart; row < blocks[0].End; row++ {
					hidden = append(hidden, terminal.bufferLine(row).text(terminal.cols))
				}
				if !slices.Equal(hidden, test.want) {
					t.Fatalf("%s: fold hides %q, want %q", when, hidden, test.want)
				}
				if got := terminal.bufferLine(blocks[0].End).text(terminal.cols); !strings.HasPrefix(got, "$") {
					t.Fatalf("%s: row after the block = %q, want the next prompt", when, got)
				}
			}
			check("at the next prompt")
			terminal.Write([]byte("typing"))
			check("after typing")
		})
	}
}

// A command that printed nothing still has nothing to fold.
func TestCommandBlockWithoutOutputIsNotFoldable(t *testing.T) {
	terminal := commandTerminal()
	terminal.Write([]byte(testBlockA + "$ " + testBlockB + "true\r\n" + testBlockC + testBlockD + testBlockA + "$ " + testBlockB))
	if blocks := terminal.CommandBlocks(); len(blocks) != 0 {
		t.Fatalf("blocks = %+v, want none", blocks)
	}
}

func TestCommandBlocksAllocateNothingWhileDisabled(t *testing.T) {
	terminal := New(40, 8, 100)
	terminal.SetPromptToken("t")
	terminal.Write([]byte(testBlockA + "$ " + testBlockB + "echo hi\r\n" + testBlockC + "hi\r\n" + testBlockD))
	if blocks := terminal.CommandBlocks(); len(blocks) != 0 {
		t.Fatalf("disabled recorder retained blocks: %+v", blocks)
	}
	terminal.SetCommandBlocks(true)
	if blocks := terminal.CommandBlocks(); len(blocks) != 0 {
		t.Fatalf("enabling selected already finished history: %+v", blocks)
	}
}

func TestCommandBlockSurvivesTheNextPromptBeingRedrawn(t *testing.T) {
	terminal := commandTerminal()
	terminal.Write([]byte(testBlockA + "$ " + testBlockB + "cat notes\r\n" + testBlockC +
		"first\r\nsecond\r\n" + testBlockD + testBlockA + "$ " + testBlockB))
	if blocks := terminal.CommandBlocks(); len(blocks) != 1 {
		t.Fatalf("blocks before resize = %+v", blocks)
	}
	terminal.Resize(28, 8)
	// This is the shell's own redraw of the prompt after SIGWINCH. The row it
	// replaces used to be the previous block's exclusive end anchor.
	terminal.Write([]byte("\r$ "))
	blocks := terminal.CommandBlocks()
	if len(blocks) != 1 || !blocks[0].Foldable {
		t.Fatalf("block after current prompt redraw = %+v, want it retained", blocks)
	}
}

func TestFirstCommandRecoversAfterAResizeWithoutAnotherPromptMarker(t *testing.T) {
	terminal := New(40, 8, 100)
	terminal.SetPromptToken("t")
	terminal.SetCommandBlocks(true)
	terminal.Write([]byte(testBlockA + "$ " + testBlockB))
	terminal.Resize(36, 8)
	terminal.Write([]byte("\r$ cat again\r\n" + testBlockC + "first\r\nsecond\r\n" + testBlockD))
	blocks := terminal.CommandBlocks()
	if len(blocks) != 1 || !blocks[0].Foldable {
		t.Fatalf("first command after resize = %+v, want a foldable block", blocks)
	}
}

func TestEnablingCommandBlocksAdoptsTheCurrentPrompt(t *testing.T) {
	terminal := New(40, 8, 100)
	terminal.SetPromptToken("t")
	terminal.Write([]byte(testBlockA + "$ " + testBlockB))
	terminal.SetCommandBlocks(true)
	terminal.AdoptCommandPrompt()
	terminal.Write([]byte("cat notes\r\n" + testBlockC + "first\r\nsecond\r\n" + testBlockD))
	blocks := terminal.CommandBlocks()
	if len(blocks) != 1 || !blocks[0].Foldable || blocks[0].End-blocks[0].HiddenStart != 2 {
		t.Fatalf("first command after enabling = %+v, want its complete output", blocks)
	}
}

func TestCommandBlocksRejectUntrustedAndPartialMarkers(t *testing.T) {
	terminal := commandTerminal()
	terminal.Write([]byte("\x1b]133;A;motty=other\x07$ \x1b]133;C;motty=other\x07out\r\n\x1b]133;D;0;motty=other\x07"))
	if blocks := terminal.CommandBlocks(); len(blocks) != 0 {
		t.Fatalf("foreign markers made blocks: %+v", blocks)
	}

	terminal.Write([]byte(testBlockA + "$ " + testBlockB + "cmd\r\n" + testBlockC))
	// Without the prompt break (the shell was replaced), the row stays shared.
	terminal.ForgetRunningCommand()
	terminal.Write([]byte("no newline" + testBlockD))
	if blocks := terminal.CommandBlocks(); len(blocks) != 0 {
		t.Fatalf("a block ending inside a row is foldable: %+v", blocks)
	}
}

func TestCommandBlocksRejectForeignMarkersWithCompleteOutputGeometry(t *testing.T) {
	terminal := commandTerminal()
	terminal.Write([]byte("\x1b]133;A;motty=other\x07$ " +
		"\x1b]133;C;motty=other\x07foreign output\r\n" +
		"\x1b]133;D;0;motty=other\x07next prompt\r\n"))
	if blocks := terminal.CommandBlocks(); len(blocks) != 0 {
		t.Fatalf("foreign markers made a block with complete output rows: %+v", blocks)
	}

	terminal = commandTerminal()
	terminal.Write([]byte(testBlockA + "$ " + testBlockB + "cmd\r\n"))
	terminal.Write([]byte("\x1b]133;C;motty=other\x07foreign output\r\n"))
	if blocks := terminal.CommandBlocks(); len(blocks) != 0 {
		t.Fatalf("a foreign C marker started a command: %+v", blocks)
	}

	terminal.Write([]byte(testBlockC + "own output\r\n\x1b]133;D;0;motty=other\x07next prompt\r\n"))
	if blocks := terminal.CommandBlocks(); len(blocks) != 1 || blocks[0].Finished || blocks[0].Foldable {
		t.Fatalf("a foreign D marker finished or folded the owning command: %+v", blocks)
	}
}

func TestRunningCommandIsVisibleButCannotFold(t *testing.T) {
	terminal := commandTerminal()
	terminal.Write([]byte(testBlockA + "$ " + testBlockB + "long-running\r\n" + testBlockC + "working\r\n"))
	blocks := terminal.CommandBlocks()
	if len(blocks) != 1 || blocks[0].Finished || blocks[0].Foldable {
		t.Fatalf("running blocks = %+v, want one visible but non-foldable block", blocks)
	}
}

func TestCommandBlockInvalidatesAfterItsOutputIsRewritten(t *testing.T) {
	terminal := commandTerminal()
	terminal.Write([]byte(testBlockA + "$ " + testBlockB + "cmd\r\n" + testBlockC + "stable\r\n" + testBlockD))
	if blocks := terminal.CommandBlocks(); len(blocks) != 1 {
		t.Fatalf("blocks before rewrite = %+v", blocks)
	}
	first, _ := terminal.RetainedRow(terminal.commandLineIndex(terminal.commands.blocks[0].output))
	terminal.Write([]byte("\x1b[1Fchanged"))
	if got, _ := terminal.RetainedRow(terminal.commandLineIndex(terminal.commands.blocks[0].output)); got.ID == first.ID && got.Version == first.Version {
		t.Fatal("test rewrite did not touch the output row")
	}
	if blocks := terminal.CommandBlocks(); len(blocks) != 0 {
		t.Fatalf("rewritten output still offers folding: %+v", blocks)
	}
}

func TestFinishedCommandBlockSurvivesAWriteAtTheLivePrompt(t *testing.T) {
	terminal := commandTerminal()
	terminal.Write([]byte(testBlockA + "$ " + testBlockB + "cmd\r\n" + testBlockC +
		"stable output\r\n" + testBlockD + testBlockA + "$ " + testBlockB))
	before := terminal.CommandBlocks()
	if len(before) != 1 || !before[0].Foldable {
		t.Fatalf("blocks before typing = %+v", before)
	}
	terminal.Write([]byte("typing at the next prompt"))
	after := terminal.CommandBlocks()
	if !slices.Equal(after, before) {
		t.Fatalf("typing at the live prompt changed finished blocks from %+v to %+v", before, after)
	}
}

func TestCommandBlockFollowsOutputThroughReflow(t *testing.T) {
	terminal := New(40, 6, 100)
	terminal.SetPromptToken("t")
	terminal.SetCommandBlocks(true)
	terminal.Write([]byte(testBlockA + "$ " + testBlockB + "print\r\n" + testBlockC +
		"abcdefghijklmnopqrstuvwxyzabcdefghijklmnop\r\n" + testBlockD))
	before := terminal.CommandBlocks()
	if len(before) != 1 {
		t.Fatalf("blocks before resize = %+v", before)
	}
	terminal.Resize(12, 6)
	after := terminal.CommandBlocks()
	if len(after) != 1 || !after[0].Foldable {
		t.Fatalf("blocks after reflow = %+v, want the same foldable command", after)
	}
	if hiddenBefore, hiddenAfter := before[0].End-before[0].HiddenStart, after[0].End-after[0].HiddenStart; hiddenAfter <= hiddenBefore {
		t.Fatalf("narrow reflow hid %d rows, was %d", hiddenAfter, hiddenBefore)
	}
}

func BenchmarkCommandBlocksResolution(b *testing.B) {
	terminal := New(40, 8, 100000)
	terminal.SetPromptToken("t")
	terminal.SetCommandBlocks(true)
	const count = 4000
	for index := 0; index < count; index++ {
		terminal.Write([]byte(testBlockA + "$ " + testBlockB + fmt.Sprintf("cmd-%d\r\n", index) + testBlockC +
			"output one\r\noutput two\r\noutput three\r\n" + testBlockD))
	}
	terminal.Write([]byte(testBlockA + "$ " + testBlockB))
	if blocks := terminal.CommandBlocks(); len(blocks) != count {
		b.Fatalf("fixture has %d blocks, want %d", len(blocks), count)
	}
	b.Run("cached", func(b *testing.B) {
		for range b.N {
			terminal.CommandBlocks()
		}
	})
	b.Run("after-current-prompt-write", func(b *testing.B) {
		for range b.N {
			terminal.Write([]byte("x"))
			terminal.CommandBlocks()
		}
	})
}

func TestRecordPromptBlockRequiresRetainedUntouchedRows(t *testing.T) {
	for _, tc := range []struct {
		name, output string
		want         bool
	}{
		{"ordinary", "cmd\r\nresult\r\n", true},
		{"evicted", "cmd\r\n" + strings.Repeat("result\r\n", 16), false},
		{"untrusted echo absent", "\r\nresult\r\n", false},
		{"marker owns prompt", "cmd\r\nresult\r\n" + testBlockA, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			screen := New(32, 6, 2)
			screen.SetPromptToken("t")
			screen.SetCommandBlocks(true)
			screen.Write([]byte("$ "))
			prompt, _ := screen.CursorPoint()
			logical, _ := screen.CurrentLogical()
			screen.Write([]byte(tc.output + "$ "))
			if got := screen.RecordPromptBlock(prompt, logical); got != tc.want {
				t.Fatalf("recorded=%v", got)
			}
			if !tc.want {
				return
			}
			screen.Write([]byte("\x1b[2;1Hchanged"))
			if blocks := screen.CommandBlocks(); len(blocks) > 0 && blocks[0].Foldable {
				t.Fatal("a rewritten row remained foldable")
			}
		})
	}
}
