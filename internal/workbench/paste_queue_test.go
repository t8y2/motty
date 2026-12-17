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

func TestPasteWaitsForAnEmptyPromptFromTheSameShell(t *testing.T) {
	state, session, shell, prompt := pasteSession()
	now := time.Second
	state.options.Now = func() time.Duration { return now }
	marker := func(kind string) string { return folderSyncMarker(session, kind) }
	check := func(output, want string) {
		t.Helper()
		shell.say(output)
		state.Wake()
		if got := shell.typed(); got != want {
			t.Fatalf("input after %q = %q, want %q", output, got, want)
		}
	}
	// Zsh jumps to the right margin of the 20-column grid and back.
	const right = "\x1b[12CRIGHT\x1b[17D"
	check(right, "")
	if session.term.screen.InputEmpty() {
		t.Fatal("ordinary input checks must still see the right prompt")
	}
	state.terminalText(session.ID, app.TextEvent{Kind: app.TextPaste, Text: "slow\n# note\n\nlast\n"})
	state.Key(gfx.KeyEvent{Target: hitPasteReviewWait, Key: gfx.KeySpace})
	state.Click(hitPasteReviewLines)
	var canvas gfx.Canvas
	state.requestPasteFrames(&canvas)
	if _, ok := canvas.NextFrame(); ok {
		t.Fatal("waiting for output requested a frame")
	}
	now += time.Minute
	check("slow\r\n"+marker("C")+"$ ", "slow\r")
	check("\r\n"+marker("D;1")+marker("B"), "slow\r")                  // redraw alone
	check(prompt+right+"abcdefghijkl\x1b[12D\x1b[X", "slow\r")         // edited text touching the right prompt
	check("\r\n"+prompt+" \x1b[90mabcdefghijklmnop\x1b[17D", "slow\r") // grey text can be real input
	check("\r\n"+prompt+right, "slow\r# note\r")
	// A comment or an empty line can return without a command start.
	check("\r\n"+marker("D;0")+prompt, "slow\r# note\r\r")
	check("\r\n"+marker("D;0")+prompt, "slow\r# note\r\rlast\r")
}

func TestPasteRechecksThePromptBeforeSubmitting(t *testing.T) {
	state, session, shell, prompt := pasteSession()
	now := time.Second
	state.options.Now = func() time.Duration { return now }
	marker := func(kind string) string { return folderSyncMarker(session, kind) }
	state.typed(session, []byte("ask\r"))
	shell.say(marker("C") + "Note: ")
	state.Wake()
	state.typed(session, []byte("answer\r"))
	shell.say("\r\n" + marker("D;0") + prompt)
	state.Wake()
	state.terminalText(session.ID, app.TextEvent{Kind: app.TextPaste, Text: "one\ntwo"})
	now += time.Second // allow the prompt to settle after the program read the answer
	state.Click(hitPasteReviewWait)
	if !state.pasteReview.waitForPrompt {
		t.Fatal("cannot wait after answering a program")
	}
	for _, output := range []string{marker("C") + "Password: ", marker("D;0") + prompt} {
		shell.say(output)
		state.Click(hitPasteReviewLines)
		if shell.typed() != "ask\ranswer\r" || state.modal != modalPasteReview {
			t.Fatalf("accepted stale confirmation after %q", output)
		}
	}
}

func TestPasteStopsBeforeTheNextLine(t *testing.T) {
	for _, action := range []string{"stop", "broadcast", "interrupt", "compose", "enter"} {
		t.Run(action, func(t *testing.T) {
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
			shell.say(folderSyncMarker(session, "C") + "Password: ")
			state.Wake()
			want := "slow\r"
			switch action {
			case "stop":
				state.Click(hitPasteStop.At(int(session.ID)))
			case "broadcast":
				state.setTabBroadcast(tab, true)
			case "interrupt":
				session.term.sendRawInput([]byte{3})
				want += "\x03"
			case "compose":
				if !state.terminalText(session.ID, app.TextEvent{Kind: app.TextSetMarked, Text: "输入"}).Redraw {
					t.Fatal("stop button left visible")
				}
			case "enter":
				result, _ := state.terminalPageKey(session, gfx.KeyEvent{Key: gfx.KeyEnter})
				if !result.Repaint {
					t.Fatal("stop button left visible")
				}
				want += "\r"
			}
			shell.say(folderSyncMarker(session, "D;0") + prompt)
			state.Wake()
			if session.term.pasteQueue.active || shell.typed() != want {
				t.Fatalf("input after cancellation = %q, want %q", shell.typed(), want)
			}
		})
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
	// Time spent draining output must not shift the third deadline.
	session.term.takeOutput = func() { now += 12 * time.Millisecond }
	for _, step := range []struct {
		ms   int
		want string
	}{{499, "first\r"}, {500, "first\rsecond\r"}, {1000, "first\rsecond\rthird\r"}} {
		now = time.Second + time.Duration(step.ms)*time.Millisecond
		state.Wake()
		if got := shell.typed(); got != step.want {
			t.Fatalf("input at %dms = %q, want %q", step.ms, got, step.want)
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
