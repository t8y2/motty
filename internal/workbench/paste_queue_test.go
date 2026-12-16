package workbench

import (
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/internal/i18n"
	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"
)

func pasteSession() (*State, *Session, *fakeShell, string) {
	state, session, _ := selectionState()
	shell := &fakeShell{done: make(chan struct{})}
	session.term.shell = shell
	state.options.WallNow = time.Now
	state.history.suggestOff = true
	state.pasteLineDelayMS = defaultPasteLineDelayMS
	state.messages = i18n.For(i18n.English)
	state.theme = state.pal.theme()
	state.terminalFontSize = 14
	state.configureTerminal(session)
	marker := func(kind string) string { return folderSyncMarker(session, kind) }
	prompt := marker("A") + "$ " + marker("B")
	shell.say(marker("C") + marker("D;0") + prompt)
	state.Wake()
	return state, session, shell, prompt
}

func TestPasteWaitsForTheShellToReturnBeforeSendingTheNextLine(t *testing.T) {
	state, session, shell, prompt := pasteSession()
	now := time.Second
	state.options.Now = func() time.Duration { return now }
	marker := func(kind string) string { return folderSyncMarker(session, kind) }
	state.terminalText(session.ID, app.TextEvent{Kind: app.TextPaste, Text: "slow\nnext"})
	state.Key(gfx.KeyEvent{Target: hitPasteReviewWait, Key: gfx.KeySpace})
	state.Click(hitPasteReviewLines)
	if got := shell.typed(); got != "slow\r" {
		t.Fatalf("initial input = %q", got)
	}

	var canvas gfx.Canvas
	state.requestPasteFrames(&canvas)
	if delay, ok := canvas.NextFrame(); ok {
		t.Fatalf("waiting for output requested a frame in %s", delay)
	}
	now += time.Minute
	shell.say("slow\r\n" + marker("C") + "$ ")
	state.Wake()
	if got := shell.typed(); got != "slow\r" {
		t.Fatalf("sent input while the command was running: %q", got)
	}
	shell.say("\r\n" + marker("D;1") + marker("B")) // a redraw alone must not resume the paste
	state.Wake()
	if got := shell.typed(); got != "slow\r" {
		t.Fatalf("sent input before the prompt returned: %q", got)
	}
	shell.say(prompt)
	state.Wake()
	if got := shell.typed(); got != "slow\rnext\r" {
		t.Fatalf("input at the next prompt = %q", got)
	}
}

func TestPasteStopDropsOnlyTheUnsentLines(t *testing.T) {
	state, session, shell, prompt := pasteSession()
	tab, pane, err := state.deck.Create("test")
	if err != nil {
		t.Fatal(err)
	}
	if err := state.deck.Bind(tab, pane, layoutcore.SessionID(session.ID)); err != nil {
		t.Fatal(err)
	}
	state.termPal = darkPalette
	session.phase = sshconn.PhaseConnected
	session.term.inputGuard.environment.Charset = "other"
	driver := paneDriver(t, state, gfx.Size{Width: 1200, Height: 720})
	// The window resizes the grid. Redraw the prompt at its new position.
	shell.say("\r\n" + prompt)
	state.Wake()
	state.terminalText(session.ID, app.TextEvent{Kind: app.TextPaste, Text: "slow\nnext"})
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	clickPaintedHit(t, driver, hitPasteReviewWait)
	clickPaintedHit(t, driver, hitPasteReviewLines)
	dismiss := hitOf(t, driver, hitInputLocaleDismiss).Bounds
	if hit, ok := driver.HitTest(dismiss.X+dismiss.Width/2, dismiss.Y+dismiss.Height/2); !ok || hit != hitInputLocaleDismiss {
		t.Fatal("stop button covered the terminal notice")
	}
	clickPaintedHit(t, driver, hitPasteStop.At(int(session.ID)))
	shell.say(folderSyncMarker(session, "C") + folderSyncMarker(session, "D;0") + prompt)
	state.Wake()
	if got := shell.typed(); got != "slow\r" {
		t.Fatalf("stopping the paste sent extra input: %q", got)
	}
	if err := driver.Type("answer"); err != nil {
		t.Fatal(err)
	}
	if got := shell.typed(); got != "slow\ranswer" {
		t.Fatalf("terminal did not receive typing after stop: %q", got)
	}
}

func TestPasteRechecksTheFirstPromptWhenConfirmed(t *testing.T) {
	state, session, shell, prompt := pasteSession()
	state.terminalText(session.ID, app.TextEvent{Kind: app.TextPaste, Text: "one\ntwo"})
	state.Click(hitPasteReviewWait)
	// The shell starts a program while the user is reading the preview.
	shell.say(folderSyncMarker(session, "C") + "Password: ")
	state.Click(hitPasteReviewLines)
	if got := shell.typed(); got != "" || state.modal != modalPasteReview {
		t.Fatalf("lost the preview or sent input to a running program: %q", got)
	}
	// Returning to a different prompt must not revive the old confirmation.
	shell.say(folderSyncMarker(session, "D;0") + prompt)
	state.Click(hitPasteReviewLines)
	if got := shell.typed(); got != "" || state.modal != modalPasteReview {
		t.Fatalf("stale confirmation sent input: %q", got)
	}
}

// Zsh moves across unwritten cells to paint the right margin, then returns
// to the input start. The test terminal is 20 columns wide.
const pasteRightPrompt = "\x1b[12CRIGHT\x1b[17D"

func TestPasteCanStartAfterInteractiveInput(t *testing.T) {
	for _, answer := range []string{"answer\r", "q"} {
		state, session, shell, prompt := pasteSession()
		now := time.Second
		state.options.Now = func() time.Duration { return now }
		marker := func(kind string) string { return folderSyncMarker(session, kind) }
		state.typed(session, []byte("ask\r"))
		shell.say(marker("C") + "Note: ")
		state.Wake()
		state.typed(session, []byte(answer))
		// The program consumed a line or a single key without a shell report.
		shell.say("\r\n" + marker("D;0") + prompt + pasteRightPrompt)
		state.Wake()
		state.terminalText(session.ID, app.TextEvent{Kind: app.TextPaste, Text: "one\ntwo"})
		var dialog gfx.Canvas
		dialog.SetTree(&tree)
		state.windowPage().Draw(&dialog, gfx.Rect{Width: 800, Height: 560}, state.declarePasteReviewDialog)
		if delay, ok := dialog.NextFrame(); !ok || delay <= 0 || delay > aiPromptQuiet {
			t.Fatal("preview did not schedule the idle prompt check")
		}
		now += time.Second
		state.Click(hitPasteReviewWait)
		if !state.pasteReview.waitForPrompt {
			t.Fatal("cannot wait for prompts after answering a program")
		}
		state.Click(hitPasteReviewLines)
		now += time.Second
		state.Wake()
		if got := shell.typed(); got != "ask\r"+answer+"one\r" {
			t.Fatalf("input before a new prompt = %q", got)
		}
		shell.say("one\r\n" + marker("C") + marker("D;0") + prompt)
		state.Wake()
		if got := shell.typed(); got != "ask\r"+answer+"one\rtwo\r" {
			t.Fatalf("input at the next prompt = %q", got)
		}
	}
}

func TestPasteTimedByDefaultKeepsItsOriginalInterval(t *testing.T) {
	state, session, shell, _ := pasteSession()
	now := time.Second
	state.options.Now = func() time.Duration { return now }
	state.pasteLineDelayMS = 500
	state.terminalText(session.ID, app.TextEvent{Kind: app.TextPaste, Text: "first\r\nsecond\nthird\n"})
	state.Click(hitPasteReviewLines)
	state.pasteLineDelayMS = 1
	now += 499 * time.Millisecond
	state.Wake()
	if got := shell.typed(); got != "first\r" {
		t.Fatalf("input before the deadline = %q", got)
	}
	// Processing the second write should not shift the next deadline.
	session.term.takeOutput = func() { now += 12 * time.Millisecond }
	now += time.Millisecond
	state.Wake()
	if got := shell.typed(); got != "first\rsecond\r" {
		t.Fatalf("input at the deadline = %q", got)
	}
	now = 2 * time.Second
	state.Wake()
	if got := shell.typed(); got != "first\rsecond\rthird\r" {
		t.Fatalf("input at the third deadline = %q", got)
	}
}

func TestPasteStopsOnOtherTerminalInput(t *testing.T) {
	state, session, shell, prompt := pasteSession()
	state.terminalText(session.ID, app.TextEvent{Kind: app.TextPaste, Text: "slow\nnext"})
	state.Click(hitPasteReviewWait)
	state.Click(hitPasteReviewLines)
	shell.say(folderSyncMarker(session, "C"))
	state.Wake()
	// Input from the assistant bypasses the ordinary keystroke cancellation.
	if !session.term.sendRawInput([]byte{3}) {
		t.Fatal("could not interrupt the fake command")
	}
	shell.say(folderSyncMarker(session, "D;130") + prompt)
	state.Wake()
	if got := shell.typed(); got != "slow\r\x03" {
		t.Fatalf("paste resumed after other input: %q", got)
	}
}

func TestPasteStopsWhenBroadcastStarts(t *testing.T) {
	state, session, shell, prompt := pasteSession()
	tab, pane, err := state.deck.Create("test")
	if err != nil {
		t.Fatal(err)
	}
	if err := state.deck.Bind(tab, pane, layoutcore.SessionID(session.ID)); err != nil {
		t.Fatal(err)
	}
	state.terminalText(session.ID, app.TextEvent{Kind: app.TextPaste, Text: "slow\nnext"})
	state.Click(hitPasteReviewWait)
	state.Click(hitPasteReviewLines)
	state.setTabBroadcast(tab, true)
	shell.say(folderSyncMarker(session, "C") + folderSyncMarker(session, "D;0") + prompt)
	state.Wake()
	state.setTabBroadcast(tab, false)
	state.Wake()
	if got := shell.typed(); got != "slow\r" {
		t.Fatalf("paste survived the broadcast change: %q", got)
	}
}

func TestPasteWaitPreservesEmptyLinesAndComments(t *testing.T) {
	state, session, shell, prompt := pasteSession()
	state.terminalText(session.ID, app.TextEvent{Kind: app.TextPaste, Text: "# note\n\nlast\n"})
	state.Click(hitPasteReviewWait)
	state.Click(hitPasteReviewLines)
	// Bash can return from a comment or an empty line without a command start.
	for _, want := range []string{"# note\r\r", "# note\r\rlast\r"} {
		shell.say("\r\n" + folderSyncMarker(session, "D;0") + prompt)
		state.Wake()
		state.Wake()
		if got := shell.typed(); got != want {
			t.Fatalf("input = %q, want %q", got, want)
		}
	}
}

func TestPasteDistinguishesRightPromptFromEditedText(t *testing.T) {
	state, session, shell, prompt := pasteSession()
	shell.say(pasteRightPrompt)
	state.Wake()
	if session.term.screen.InputEmpty() {
		t.Fatal("ordinary input checks must still see the right prompt")
	}
	state.terminalText(session.ID, app.TextEvent{Kind: app.TextPaste, Text: "one\ntwo\nthree"})
	state.Click(hitPasteReviewWait)
	state.Click(hitPasteReviewLines)
	next := folderSyncMarker(session, "C") + folderSyncMarker(session, "D;0") + "\r\n" + prompt
	shell.say(next + pasteRightPrompt)
	state.Wake()
	if got := shell.typed(); got != "one\rtwo\r" {
		t.Fatalf("paste with a right prompt = %q", got)
	}
	for _, edit := range []string{
		// Erase just the first character. The remaining text touches the right prompt.
		pasteRightPrompt + "abcdefghijkl\x1b[12D\x1b[X",
		// A written space followed by colored text is not a right prompt.
		" \x1b[31mabcdefghijklmnop\x1b[17D",
	} {
		shell.say(next + edit)
		state.Wake()
		if got := shell.typed(); got != "one\rtwo\r" {
			t.Fatalf("paste continued on a non-empty line %q: %q", edit, got)
		}
	}
}

func TestPasteStopDisappearsWithoutShellEcho(t *testing.T) {
	for _, input := range []string{"composition", "enter"} {
		state, session, shell, prompt := pasteSession()
		state.terminalText(session.ID, app.TextEvent{Kind: app.TextPaste, Text: "slow\nnext"})
		state.Click(hitPasteReviewWait)
		state.Click(hitPasteReviewLines)
		shell.say(folderSyncMarker(session, "C") + "Password: ")
		state.Wake()
		want := "slow\r"
		var repaint bool
		if input == "enter" {
			result, _ := state.terminalPageKey(session, gfx.KeyEvent{Key: gfx.KeyEnter})
			repaint = result.Repaint
			want += "\r"
		} else {
			repaint = state.terminalText(session.ID, app.TextEvent{Kind: app.TextSetMarked, Text: "输入"}).Redraw
		}
		if !repaint || session.term.pasteQueue.active {
			t.Fatalf("%s did not dismiss the stop button", input)
		}
		shell.say(folderSyncMarker(session, "D;0") + prompt)
		state.Wake()
		if got := shell.typed(); got != want {
			t.Fatalf("input after %s = %q, want %q", input, got, want)
		}
	}
}

func TestPasteCannotWaitOnAPromptSharedWithAParentShell(t *testing.T) {
	state, session, shell, prompt := pasteSession()
	tr := session.term
	tr.injection = terminalInjection{token: tr.folderToken, subshellActive: true, probe: shellProbe{line: "install\r"}}
	state.beginInjection(session)
	shell.say(string(sshconn.IntegrationReadyMarker(tr.folderToken)) + "\r\n" + prompt)
	state.Wake()
	if !tr.promptReady || tr.injection.holding() {
		t.Fatal("subshell prompt did not arrive")
	}
	// After exit, the parent could otherwise release the remaining lines.
	state.terminalText(session.ID, app.TextEvent{Kind: app.TextPaste, Text: "exit\nwhoami"})
	state.Click(hitPasteReviewWait)
	if state.pasteReview.waitForPrompt {
		t.Fatal("cannot tell the parent and child shell prompts apart")
	}
}
