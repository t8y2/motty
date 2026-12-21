package term

import (
	"strings"
	"testing"
)

const (
	promptMarkStart  = "\x1b]133;A;motty=t\x07"
	promptMarkInput  = "\x1b]133;B;motty=t\x07"
	promptMarkCmdRun = "\x1b]133;C;motty=t\x07"
	promptMarkDone   = "\x1b]133;D;0;motty=t\x07"
	testPrompt       = "[root@null ~]# "
	testPromptText   = "[root@null ~]#"
)

// A command is allowed to stop in the middle of a row: curl writes an error
// page exactly as the server sent it, and an HTML body without a final newline
// leaves the cursor after </html>. The shell then prints its next prompt at
// that cursor, so without help the prompt and the next command share a row
// with the previous command's output. The owning shell announced where the
// command started and ended, so the terminal can begin the prompt on a row of
// its own.
func TestFinishedCommandStartsNextPromptOnANewLine(t *testing.T) {
	const responseBody = "<!doctype html><html><body><h1>HTTP Status 404 – Not Found</h1></body></html>"
	terminal := New(40, 12, 100)
	terminal.SetPromptToken("t")
	feed(terminal, promptMarkStart+testPrompt+promptMarkInput)
	feed(terminal, "curl http://host/\r\n")
	feed(terminal, promptMarkCmdRun+responseBody)
	feed(terminal, promptMarkDone+promptMarkStart+testPrompt+promptMarkInput)

	if got := terminal.Text(); !strings.HasSuffix(got, "</body></html>\n"+testPromptText) {
		t.Fatalf("the prompt did not start on a new row after the unterminated output:\n%q", got)
	}
	cursor := terminal.Cursor()
	if row := terminal.RowText(cursor.Y); row != testPromptText {
		t.Fatalf("the prompt's row holds %q, want only the prompt %q", row, testPromptText)
	}
	if cursor.X != len(testPrompt) {
		t.Fatalf("the cursor is at column %d, want it after the prompt at %d", cursor.X, len(testPrompt))
	}
}

// Output that already ended its row needs no help: the prompt follows it
// directly, with no blank row between them.
func TestFinishedCommandDoesNotAddABlankRowAfterOutput(t *testing.T) {
	terminal := New(40, 10, 100)
	terminal.SetPromptToken("t")
	feed(terminal, promptMarkStart+testPrompt+promptMarkInput)
	feed(terminal, "echo done\r\n")
	feed(terminal, promptMarkCmdRun+"done\r\n")
	feed(terminal, promptMarkDone+promptMarkStart+testPrompt+promptMarkInput)

	want := testPromptText + " echo done\ndone\n" + testPromptText
	if got := terminal.Text(); got != want {
		t.Fatalf("rows after output ending in a newline:\n got %q\nwant %q", got, want)
	}
	if cursor := terminal.Cursor(); cursor.Y != 2 || cursor.X != len(testPrompt) {
		t.Fatalf("cursor = (%d,%d), want it after the prompt on row 2 at column %d", cursor.X, cursor.Y, len(testPrompt))
	}
}

// An unterminated row that fills every column is waiting to auto-wrap. That
// wrap would join the prompt to the command's logical line as a soft
// continuation; finishing the command makes the break a hard one, and the
// prompt still starts immediately on the next row.
func TestFinishedCommandEndsAFullRowBeforeThePrompt(t *testing.T) {
	terminal := New(10, 8, 100)
	terminal.SetPromptToken("t")
	feed(terminal, promptMarkStart+"$ "+promptMarkInput)
	feed(terminal, "run\r\n")
	feed(terminal, promptMarkCmdRun+"0123456789")
	if !terminal.pend {
		t.Fatal("the full output row is not waiting to wrap")
	}
	feed(terminal, promptMarkDone+promptMarkStart+"$ "+promptMarkInput)

	want := "$ run\n0123456789\n$"
	if got := terminal.Text(); got != want {
		t.Fatalf("rows after output that exactly filled a row:\n got %q\nwant %q", got, want)
	}
	if cursor := terminal.Cursor(); cursor.Y != 2 || cursor.X != 2 {
		t.Fatalf("cursor = (%d,%d), want it after the prompt on row 2 at column 2", cursor.X, cursor.Y)
	}
}

// A program can print OSC 133 markers of its own, including a complete prompt
// that is not the shell's. Markers without this session's token must not move
// the cursor or make the terminal add a line break.
func TestForeignPromptMarkersDoNotBreakTheRow(t *testing.T) {
	terminal := New(40, 8, 100)
	terminal.SetPromptToken("t")
	feed(terminal, promptMarkStart+testPrompt+promptMarkInput)
	feed(terminal, "partial")
	feed(terminal, "\x1b]133;D;0;motty=other\x07\x1b]133;A;motty=other\x07$ \x1b]133;B;motty=other\x07")

	want := testPromptText + " partial$"
	if got := terminal.Text(); got != want {
		t.Fatalf("foreign markers changed the rows:\n got %q\nwant %q", got, want)
	}
}

// A login command that switches to a subshell reports its own command start
// (OSC 133 C), but the subshell never reports its end. Its first prompt arrives
// while that start is still open; when the subshell's integration is ready, the
// replaced shell's start must no longer break the prompt onto a new row.
func TestReplacedShellDoesNotBreakTheSubshellPrompt(t *testing.T) {
	terminal := New(40, 12, 100)
	terminal.SetPromptToken("t")
	feed(terminal, promptMarkStart+"$ "+promptMarkInput)
	feed(terminal, "sudo -s\r\n")
	feed(terminal, promptMarkCmdRun+"root@host:~# ")
	terminal.ForgetRunningCommand()
	feed(terminal, promptMarkDone+"\x1b]133;A;motty=t\x07\r\x1b[2Kroot@host:~# \x1b]133;B;motty=t\x07")

	const want = "$ sudo -s\nroot@host:~#"
	if got := terminal.Text(); got != want {
		t.Fatalf("rows after subshell integration:\n got %q\nwant %q", got, want)
	}
}

// A new prompt token means a new shell owns the screen; a command start the
// old shell left open must not move the new shell's prompt.
func TestChangingPromptTokenForgetsARunningCommandStart(t *testing.T) {
	terminal := New(40, 12, 100)
	terminal.SetPromptToken("old")
	feed(terminal, "\x1b]133;A;motty=old\x07$ \x1b]133;B;motty=old\x07")
	feed(terminal, "sudo -s\r\n\x1b]133;C;motty=old\x07root@host:~# ")
	terminal.SetPromptToken("new")
	feed(terminal, "\x1b]133;D;0;motty=new\x07\x1b]133;A;motty=new\x07\r\x1b[2Kroot@host:~# \x1b]133;B;motty=new\x07")

	const want = "$ sudo -s\nroot@host:~#"
	if got := terminal.Text(); got != want {
		t.Fatalf("rows after replacing the shell:\n got %q\nwant %q", got, want)
	}
}
