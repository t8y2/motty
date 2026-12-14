package workbench

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/term"
)

// echoed plays what a server does with typed text: it arrives after delay, is
// drawn on the emulator and then judged against the prediction.
func echoed(screen *term.Terminal, prediction *terminalPrediction, output string, now time.Duration) bool {
	screen.Write([]byte(output))
	return prediction.reconcile(screen, now)
}

// slowLink replaces the workbench clock with one the test moves, so that echoes
// can take as long as a long link makes them. The workbench draws no guess where
// the echo beats the next frame, which a test running in microseconds would be.
func slowLink(state *State) (advance func(time.Duration)) {
	now := state.now()
	state.options.Now = func() time.Duration { return now }
	return func(delay time.Duration) { now += delay }
}

func visibleAt(prediction *terminalPrediction, now time.Duration) (string, bool) {
	text, _, visible := prediction.overlay(now)
	return text, visible
}

// A guess is drawn only after the server echoed something on this row. One
// confirmed echo is the proof mosh's engine uses, and it covers the rest of the
// row: a shell that echoes one character keeps echoing, and a prompt that does
// not echo never earns the proof.
func TestTerminalPredictionNeedsVerifiedEchoAndReconcilesRemoteOutput(t *testing.T) {
	screen := term.New(80, 24, 0)
	var prediction terminalPrediction
	now := time.Second

	prediction.input(screen, []byte("a"), now, false, 0)
	if _, visible := visibleAt(&prediction, now); visible {
		t.Fatal("unverified input became visible")
	}
	echoed(screen, &prediction, "a", now)
	now += time.Millisecond

	prediction.input(screen, []byte("世界x"), now, false, 0)
	text, visible := visibleAt(&prediction, now)
	if _, cells, _ := prediction.overlay(now); !visible || text != "世界x" || cells != 5 {
		t.Fatalf("verified prediction = %q, %d cells, visible=%v", text, cells, visible)
	}

	encoded := []byte("世")
	echoed(screen, &prediction, string(encoded[:1]), now)
	if text, _ := visibleAt(&prediction, now); text != "世界x" {
		t.Fatalf("partial UTF-8 confirmation left %q", text)
	}
	echoed(screen, &prediction, string(encoded[1:]), now)
	if text, _ := visibleAt(&prediction, now); text != "界x" {
		t.Fatalf("confirmed first rune left %q", text)
	}
	if _, cells, _ := prediction.overlay(now); cells != 3 {
		t.Fatalf("confirmed first rune left %d cells", cells)
	}

	if !echoed(screen, &prediction, "!", now) {
		t.Fatal("a mismatch did not report the visible overlay removal")
	}
	if _, visible := visibleAt(&prediction, now); visible {
		t.Fatal("a remote mismatch left predicted text visible")
	}
}

// The proof belongs to the row, as in mosh's engine: an idle pause on the same
// line keeps it, and the end of the line ends it. A password prompt is a new
// row, so it starts without a proof and its input is never drawn.
func TestTerminalPredictionProofLastsForTheRow(t *testing.T) {
	screen := term.New(80, 24, 0)
	screen.Write([]byte("$ "))
	var prediction terminalPrediction
	now := time.Second
	prediction.input(screen, []byte("a"), now, false, 0)
	echoed(screen, &prediction, "a", now+150*time.Millisecond)
	now += 30 * time.Second

	prediction.input(screen, []byte("visible"), now, false, 0)
	if text, visible := visibleAt(&prediction, now); !visible {
		t.Fatalf("an idle pause dropped the row's proof: %q", text)
	}

	// The server answers the command and draws the next prompt on a new row.
	echoed(screen, &prediction, "\r\n$ ", now)
	if _, visible := visibleAt(&prediction, now); visible {
		t.Fatal("the proof survived the end of the row")
	}
	prediction.input(screen, []byte("b"), now, false, 0)
	if _, visible := visibleAt(&prediction, now); visible {
		t.Fatal("the next row was trusted without its own echo")
	}
}

// Shells that color the line as it is typed, or draw a suggestion after the
// cursor, do not echo the typed bytes as they are. What counts is what is left
// in the cells before the cursor, and one such echo proves the row.
func TestTerminalPredictionConfirmsEchoThatColorsOrRedrawsTheLine(t *testing.T) {
	screen := term.New(80, 24, 0)
	screen.Write([]byte("$ "))
	var prediction terminalPrediction
	now := time.Second
	const suggestion = " rest of a history line"
	prediction.input(screen, []byte("a"), now, false, 0)
	// The whole line is drawn again, colored, with a suggestion behind it.
	line := fmt.Sprintf("\r\x1b[2K$ \x1b[32ma\x1b[90m%s\x1b[39m\x1b[%dD", suggestion, len(suggestion))
	echoed(screen, &prediction, line, now+60*time.Millisecond)
	now += 150 * time.Millisecond
	prediction.input(screen, []byte("d"), now, false, 0)
	if text, visible := visibleAt(&prediction, now); !visible || text != "d" {
		t.Fatalf("after a colored echo the guess = %q (visible %v)", text, visible)
	}
}

// Typing faster than the round trip keeps text pending whenever an echo comes
// back, which is exactly when a guess matters most.
func TestTerminalPredictionActivatesWhileTypingFasterThanTheEchoReturns(t *testing.T) {
	screen := term.New(80, 24, 0)
	var prediction terminalPrediction
	const echo, gap = 200 * time.Millisecond, 80 * time.Millisecond
	type event struct {
		at     time.Duration
		typed  string
		output string
	}
	var events []event
	for i, r := range "abcdefgh" {
		at := time.Duration(i) * gap
		events = append(events, event{at: at, typed: string(r)}, event{at: at + echo, output: string(r)})
	}
	for i := 1; i < len(events); i++ { // stable by time: typed before output at a tie
		for j := i; j > 0 && events[j].at < events[j-1].at; j-- {
			events[j], events[j-1] = events[j-1], events[j]
		}
	}
	shown := 0
	for _, e := range events {
		if e.typed != "" {
			prediction.input(screen, []byte(e.typed), e.at, false, 0)
			if _, visible := visibleAt(&prediction, e.at); visible {
				shown++
			}
		} else {
			echoed(screen, &prediction, e.output, e.at)
		}
	}
	if shown == 0 {
		t.Fatal("continuous typing over a slow link never produced a guess")
	}
}

func TestTerminalPredictionProofShowsTheFirstCharacterAndOnlyOnThatLine(t *testing.T) {
	screen := term.New(80, 24, 0)
	screen.Write([]byte("$ "))
	var prediction terminalPrediction
	now := time.Second

	prediction.input(screen, []byte("l"), now, false, 0)
	if _, visible := visibleAt(&prediction, now); visible {
		t.Fatal("a first character without proof was shown")
	}
	prediction.reset()

	prediction.input(screen, []byte("l"), now, true, 0)
	if text, visible := visibleAt(&prediction, now); !visible || text != "l" {
		t.Fatalf("with a prompt proof the first character = %q (visible %v)", text, visible)
	}

	// The server answers with something else: the guess goes, and this line is
	// not trusted again until the shell draws a prompt.
	echoed(screen, &prediction, "\r\nsurprise", now+50*time.Millisecond)
	if _, visible := visibleAt(&prediction, now); visible {
		t.Fatal("a mismatch left the guess visible")
	}
	prediction.input(screen, []byte("m"), now+100*time.Millisecond, true, 0)
	if _, visible := visibleAt(&prediction, now); visible {
		t.Fatal("a failed line was trusted again before the next prompt")
	}
	prediction.reset()
	prediction.newPrompt()
	screen.Write([]byte("\r\n$ "))
	prediction.input(screen, []byte("n"), now+200*time.Millisecond, true, 0)
	if _, visible := visibleAt(&prediction, now+200*time.Millisecond); !visible {
		t.Fatal("the next prompt did not restore the proof")
	}
}

// A server that never echoes (a vi-mode prompt in command mode, a program that
// reads keys silently) must not leave text on screen.
func TestTerminalPredictionTakesBackAGuessNobodyEchoes(t *testing.T) {
	screen := term.New(80, 24, 0)
	screen.Write([]byte("$ "))
	var prediction terminalPrediction
	now := time.Second
	prediction.input(screen, []byte("h"), now, true, 0)
	remaining, ok := prediction.expiry(now)
	if !ok || remaining <= 0 {
		t.Fatalf("a shown guess has no deadline: %v %v", remaining, ok)
	}
	if _, visible := visibleAt(&prediction, now+remaining+time.Millisecond); visible {
		t.Fatal("a guess nobody echoed outlived its deadline")
	}
	prediction.input(screen, []byte("j"), now+remaining+time.Millisecond, true, 0)
	if _, visible := visibleAt(&prediction, now+remaining+time.Millisecond); visible {
		t.Fatal("a line whose guess went unanswered was trusted again")
	}
}

// Where the echo returns before the next frame there is nothing to gain, so no
// text is drawn; where it takes longer, it is.
func TestTerminalPredictionStaysHiddenOnLinksFasterThanAFrame(t *testing.T) {
	for _, testCase := range []struct {
		name string
		echo time.Duration
		want bool
	}{
		{"fast link", 5 * time.Millisecond, false},
		{"slow link", 80 * time.Millisecond, true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			screen := term.New(80, 24, 0)
			screen.Write([]byte("$ "))
			var prediction terminalPrediction
			now := time.Second
			for _, r := range "ab" {
				prediction.input(screen, []byte(string(r)), now, true, 0)
				echoed(screen, &prediction, string(r), now+testCase.echo)
				now += time.Second / 5
			}
			prediction.input(screen, []byte("c"), now, true, 0)
			if _, visible := visibleAt(&prediction, now); visible != testCase.want {
				t.Fatalf("visible = %v after echoes of %v, want %v", visible, testCase.echo, testCase.want)
			}
		})
	}
}

// A link whose echo delay hovers at an edge must not make the guess flicker.
func TestTerminalPredictionShowsByTheLinkWithHysteresis(t *testing.T) {
	var prediction terminalPrediction
	for _, testCase := range []struct {
		echo  time.Duration
		shown bool
	}{
		{10 * time.Millisecond, false},
		{25 * time.Millisecond, false}, // between the edges: no change yet
		{40 * time.Millisecond, true},
		{25 * time.Millisecond, true}, // between the edges: stays shown
		{15 * time.Millisecond, false},
	} {
		prediction.echo = testCase.echo
		prediction.judgeLink()
		if prediction.shown != testCase.shown {
			t.Fatalf("echo %v: shown=%v, want %v", testCase.echo, prediction.shown, testCase.shown)
		}
	}
}

// Output that arrives when nothing was typed, such as the next prompt, ends
// the trust the echoes earned.
func TestTerminalPredictionDropsTrustOnUnsolicitedOutput(t *testing.T) {
	screen := term.New(80, 24, 0)
	var prediction terminalPrediction
	now := time.Second
	for _, r := range "abc" {
		prediction.input(screen, []byte(string(r)), now, false, 0)
		echoed(screen, &prediction, string(r), now)
	}
	echoed(screen, &prediction, "\r\nPassword: ", now)
	prediction.input(screen, []byte("secret"), now, false, 0)
	if _, visible := visibleAt(&prediction, now); visible {
		t.Fatal("text typed at a prompt that followed unsolicited output was shown")
	}
}

func TestWorkbenchPaintsOnlyVerifiedPredictionsAndDropsThemAtSensitiveContext(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session := &state.sessions[0]
	advance := slowLink(state)

	state.terminalText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: "a"})
	if _, texts := paintedTexts(state); containsExact(texts, "a") {
		t.Fatalf("probe was painted before remote confirmation: %q", texts)
	}
	advance(80 * time.Millisecond)
	shell.say("a")
	state.Wake()

	// One confirmed echo proves the row, so the next key is drawn at once.
	for _, step := range []struct{ input, painted string }{{"b", "ab"}, {"c", "abc"}} {
		state.terminalText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: step.input})
		if _, texts := paintedTexts(state); !containsExact(texts, step.painted) {
			t.Fatalf("verified row did not paint %q: %q", step.input, texts)
		}
		advance(80 * time.Millisecond)
		shell.say(step.input)
		state.Wake()
	}

	state.terminalText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: "deploy"})
	if strings.Contains(screenText(state, 0), "deploy") {
		t.Fatal("prediction was committed into the terminal emulator")
	}
	canvas, texts := paintedTexts(state)
	if !containsExact(texts, "abcdeploy") {
		t.Fatalf("verified prediction was not painted on the row: %q; phase=%v opCount=%d confirmed=%d now=%v", texts,
			session.term.prediction.phase, session.term.prediction.opCount, session.term.prediction.confirmed,
			state.now())
	}
	foundPrediction := false
	for _, text := range canvas.Texts() {
		if text.Value != "abcdeploy" {
			continue
		}
		runs := canvas.TextRuns(text)
		// The guess keeps the terminal's own color and carries no mark, and is
		// painted as part of the row so the echo that replaces it changes
		// nothing a reader could see crawl across the line.
		foundPrediction = len(runs) > 0 && !runs[0].Underline && runs[0].Color == state.termPal.termFG
	}
	if !foundPrediction {
		t.Fatal("prediction is not drawn in the terminal's own color, unmarked")
	}

	advance(80 * time.Millisecond)
	shell.say("de")
	state.Wake()
	if guess, _, predicting := session.term.prediction.overlay(state.now()); !predicting || guess != "ploy" {
		t.Fatalf("partial confirmation did not shrink the overlay: %q (predicting=%v)", guess, predicting)
	}
	if _, texts = paintedTexts(state); !containsExact(texts, "abcdeploy") {
		t.Fatalf("partial confirmation broke the painted row: %q", texts)
	}
	if !strings.Contains(screenText(state, 0), "abcde") {
		t.Fatalf("confirmed output did not reach the real screen: %q", screenText(state, 0))
	}

	// A prompt or any unrelated output invalidates the echo context. Text typed
	// after that point remains invisible until the remote proves echo again,
	// which is what keeps password input from being exposed locally.
	shell.say("\r\nPassword: ")
	state.Wake()
	state.terminalText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: "secret"})
	if _, texts = paintedTexts(state); containsSubstring(texts, "secret") {
		t.Fatalf("unconfirmed sensitive input was painted: %q", texts)
	}
}

// The shell's own prompt marker is a proof that typing is at an input line, so
// the first character is shown at once; Enter, Tab and the like end the proof,
// and a password asked for after a command is never shown.
func TestWorkbenchShowsTheFirstCharacterAtAProvenPromptOnly(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session := &state.sessions[0]
	typed := func(text string) []string {
		state.terminalText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: text})
		_, texts := paintedTexts(state)
		return texts
	}

	if texts := typed("x"); containsSubstring(texts, "x") {
		t.Fatal("a character was shown at a prompt that proved nothing")
	}
	shell.say("\r\n" + folderSyncMarker(session, "A") + "$ " + folderSyncMarker(session, "B"))
	state.Wake()
	if texts := typed("l"); !containsExact(texts, "$ l") {
		t.Fatalf("the first character at a proven prompt was not shown: %q", texts)
	}

	// Tab leaves the line the shell drew: nothing more is guessed on it.
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyTab})
	shell.say("\r\n" + folderSyncMarker(session, "A") + "$ ls" + folderSyncMarker(session, "B"))
	state.Wake()
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyTab})
	if texts := typed("s"); containsExact(texts, "$ lss") {
		t.Fatal("a character was shown after Tab ended the proof")
	}

	// A command starts, then asks for a password: the proof is gone with the
	// command, and the echo-less answer is never drawn.
	shell.say("\r\n" + folderSyncMarker(session, "A") + "$ " + folderSyncMarker(session, "B"))
	state.Wake()
	state.terminalText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: "sudo ls"})
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnter})
	shell.say(folderSyncMarker(session, "C") + "\r\n[sudo] password for me: ")
	state.Wake()
	if texts := typed("hunter2"); containsSubstring(texts, "hunter2") {
		t.Fatalf("a password was shown: %q", texts)
	}
}

// A block cursor is an inverted cell of the grid, not a shape drawn over it, so
// while a guess is on screen the caret must sit after the typed text rather than
// the whole cursor disappearing until the server catches up.
func TestWorkbenchKeepsTheBlockCursorPastTheTypedTextAheadOfTheEcho(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session := &state.sessions[0]
	advance := slowLink(state)
	for _, input := range []string{"a", "b", "c"} {
		state.terminalText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: input})
		advance(80 * time.Millisecond)
		shell.say(input)
		state.Wake()
	}
	state.terminalText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: "deploy"})
	guess, cells, predicting := session.term.prediction.overlay(state.now())
	if !predicting {
		t.Fatalf("the guess is not on screen: %q", guess)
	}
	cursor := session.term.presentedCursor()
	caretX := cursor.X + cells

	var canvas gfx.Canvas
	hit := terminalHit(state, 0)
	canvas.SetInteraction(hit, gfx.ID{}, hit, true)
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	geometry := state.layout()

	// The cell under a point, as the terminal's own column arithmetic finds it.
	cellAt := func(x, y float32) (int, int) {
		return int((x - geometry.left) / state.cellWidth), int((y - geometry.top) / state.cellHeight)
	}
	// The cursor cell is the one filled with the cursor color: a block cursor has
	// no rectangle of its own, its cell is inverted instead.
	cursorCell := func(column, row int) bool {
		centerX := geometry.left + (float32(column)+0.5)*state.cellWidth
		centerY := geometry.top + (float32(row)+0.5)*state.cellHeight
		for _, rectangle := range canvas.Rectangles() {
			bounds := rectangle.Bounds
			if rectangle.Color != state.termPal.cursor || bounds.Height < state.cellHeight {
				continue
			}
			if centerX >= bounds.X && centerX < bounds.X+bounds.Width &&
				centerY >= bounds.Y && centerY < bounds.Y+bounds.Height {
				return true
			}
		}
		return false
	}

	if !cursorCell(caretX, cursor.Y) {
		column, row := cellAt(geometry.left+(float32(caretX)+0.5)*state.cellWidth, geometry.top+(float32(cursor.Y)+0.5)*state.cellHeight)
		t.Fatalf("the block cursor is not at the caret (%d,%d), the cell after %q, in %d cells", column, row, guess, cells)
	}
	if cursorCell(cursor.X, cursor.Y) {
		t.Fatalf("the cursor stayed on the emulator's column %d under the typed text", cursor.X)
	}
}

func containsExact(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func containsSubstring(values []string, sub string) bool {
	for _, value := range values {
		if strings.Contains(value, sub) {
			return true
		}
	}
	return false
}

func BenchmarkTerminalPredictionRoundTrip(b *testing.B) {
	screen := term.New(120, 40, 0)
	b.ReportAllocs()
	for b.Loop() {
		screen.Write([]byte("\r\n$ "))
		var prediction terminalPrediction
		prediction.input(screen, []byte("abc"), 0, false, 0)
		echoed(screen, &prediction, "abc", 0)
		prediction.input(screen, []byte("deploy"), 0, false, 0)
		echoed(screen, &prediction, "deploy", 0)
	}
}

// A mosh guess must survive a round trip longer than the SSH echo bounds while
// the server has not applied its input, and must be withdrawn once the input is
// acknowledged but nothing echoes it — the password-prompt case.
func TestTerminalPredictionKeepsUnacknowledgedMoshInput(t *testing.T) {
	prediction := terminalPrediction{
		phase:   terminalPredictionActive,
		opCount: 1,
		echo:    40 * time.Millisecond, shown: true,
		inputID: 1,
	}
	prediction.ops[0] = predictionOp{kind: predictionOpInsert, r: 'a', width: 1, inputID: 1}
	prediction.observe(0, true)

	if !prediction.visibleAt(time.Second) {
		t.Fatal("an unacknowledged guess was withdrawn inside the hard bound")
	}
	if prediction.visibleAt(terminalPredictionUnconfirmedStale + time.Second) {
		t.Fatal("an unacknowledged guess outlived the hard bound")
	}

	prediction.observe(1, true)
	if prediction.visibleAt(time.Second) {
		t.Fatal("an acknowledged guess that never echoed stayed on screen")
	}
}

// Tab sent while the echoes of the typed text are still in flight must not pull
// the shown text back to where the screen is; the completion then ends the guess.
func TestTerminalPredictionKeepsTheGuessAcrossTabUntilTheCompletionArrives(t *testing.T) {
	screen := term.New(80, 24, 0)
	var prediction terminalPrediction
	now := time.Second
	for _, r := range "abc" { // three echoes verified: the guess may be shown
		prediction.input(screen, []byte(string(r)), now, false, 0)
		echoed(screen, &prediction, string(r), now+300*time.Millisecond)
		now += 400 * time.Millisecond
	}
	for _, r := range "de" {
		prediction.input(screen, []byte(string(r)), now, false, 0)
		now += 50 * time.Millisecond
	}
	if text, visible := visibleAt(&prediction, now); !visible || text != "de" {
		t.Fatalf("guess before Tab = %q, visible=%v", text, visible)
	}
	prediction.seal()
	if text, visible := visibleAt(&prediction, now); !visible || text != "de" {
		t.Fatalf("Tab withdrew the guess ahead of its echoes: %q, visible=%v", text, visible)
	}
	prediction.input(screen, []byte("x"), now, false, 0)
	if text, _ := visibleAt(&prediction, now); text != "de" {
		t.Fatalf("input after Tab changed the guess to %q", text)
	}
	echoed(screen, &prediction, "d", now)
	if text, visible := visibleAt(&prediction, now); !visible || text != "e" {
		t.Fatalf("partial echo left %q, visible=%v", text, visible)
	}
	echoed(screen, &prediction, "efgh", now) // the echo and a completion longer than the guess
	if _, visible := visibleAt(&prediction, now); visible {
		t.Fatal("a completion left the guess on screen")
	}
}

// Enter sent while the echoes of the typed command are still in flight must not
// pull the shown command back to what the screen already holds; the echoes and
// newline then replace and end the guess.
func TestWorkbenchKeepsPredictedCommandAcrossEnterUntilEchoesArrive(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session := &state.sessions[0]
	advance := slowLink(state)

	shell.say(folderSyncMarker(session, "A") + "root@vultr:~# " + folderSyncMarker(session, "B"))
	state.Wake()

	state.terminalText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: "docker "})
	advance(150 * time.Millisecond)
	shell.say("docker ")
	state.Wake()

	state.terminalText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: "ps"})
	if _, texts := paintedTexts(state); !containsExact(texts, "root@vultr:~# docker ps") {
		t.Fatalf("predicted suffix before Enter was not painted: %q", texts)
	}

	key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnter})
	if _, texts := paintedTexts(state); !containsExact(texts, "root@vultr:~# docker ps") {
		t.Fatalf("Enter withdrew the predicted text ahead of its echoes: %q", texts)
	}

	// Typing ahead on a proven prompt after Enter must neither withdraw the
	// sealed command nor predict the next input on the submitted line.
	state.terminalText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: "l"})
	if _, texts := paintedTexts(state); !containsExact(texts, "root@vultr:~# docker ps") || containsSubstring(texts, "psl") {
		t.Fatalf("typeahead after Enter corrupted the sealed guess: %q", texts)
	}

	advance(150 * time.Millisecond)
	shell.say("p")
	state.Wake()
	if guess, _, predicting := session.term.prediction.overlay(state.now()); !predicting || guess != "s" {
		t.Fatalf("partial echo after Enter did not shrink the sealed guess: %q (predicting=%v)", guess, predicting)
	}
	if _, texts := paintedTexts(state); !containsExact(texts, "root@vultr:~# docker ps") {
		t.Fatalf("partial echo after Enter broke the painted row: %q", texts)
	}

	advance(50 * time.Millisecond)
	shell.say("s")
	state.Wake()
	if _, _, predicting := session.term.prediction.overlay(state.now()); predicting {
		t.Fatal("fully echoed sealed guess remained visible")
	}

	// Typeahead in the gap between the final echoed character and the remote
	// newline must not be predicted onto the submitted command line.
	state.terminalText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: "x"})
	if _, _, predicting := session.term.prediction.overlay(state.now()); predicting {
		t.Fatal("input between final echo and newline was predicted on the submitted line")
	}

	shell.say("\r\n" + folderSyncMarker(session, "C") + "output\r\n")
	state.Wake()
	if !strings.Contains(screenText(state, 0), "root@vultr:~# docker ps") {
		t.Fatalf("submitted command line = %q", screenText(state, 0))
	}
}

// When the echo of a sealed command, its newline, and the shell's next prompt
// arrive in a single output chunk, reconciling the moved cursor must not mark
// the new prompt's proof as blocked.
func TestWorkbenchSealedEnterAndNextPromptInOneBatchKeepsNextPromptProof(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session := &state.sessions[0]
	advance := slowLink(state)

	shell.say(folderSyncMarker(session, "A") + "$ " + folderSyncMarker(session, "B"))
	state.Wake()

	state.terminalText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: "ll"})
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnter})
	if _, texts := paintedTexts(state); !containsExact(texts, "$ ll") {
		t.Fatalf("Enter withdrew the predicted command: %q", texts)
	}

	advance(200 * time.Millisecond)
	shell.say("ll\r\n" +
		folderSyncMarker(session, "C") +
		"total 0\r\n" +
		folderSyncMarker(session, "D;0") +
		folderSyncMarker(session, "A") + "$ " + folderSyncMarker(session, "B"))
	state.Wake()

	state.terminalText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: "d"})
	if _, texts := paintedTexts(state); !containsExact(texts, "$ d") {
		t.Fatalf("next prompt lost its proof after a batched sealed Enter: %q", texts)
	}
}

// A sealed guess must still expire if the server never echoes it, and other
// control keys (such as Ctrl+C or Backspace) must still withdraw it at once.
func TestTerminalPredictionSealedGuessExpiresAndYieldsToControlKeys(t *testing.T) {
	screen := term.New(80, 24, 0)
	screen.Write([]byte("$ "))
	var prediction terminalPrediction
	now := time.Second

	prediction.input(screen, []byte("rm"), now, true, 0)
	prediction.seal()
	if text, visible := visibleAt(&prediction, now); !visible || text != "rm" {
		t.Fatalf("sealed guess = %q, visible=%v", text, visible)
	}
	// Typeahead while proof is false must not drop a fresh sealed guess.
	if prediction.input(screen, []byte("x"), now+50*time.Millisecond, false, 0) {
		t.Fatal("typeahead against a fresh sealed guess reported a redraw")
	}
	if text, visible := visibleAt(&prediction, now+50*time.Millisecond); !visible || text != "rm" {
		t.Fatalf("sealed guess after typeahead = %q, visible=%v", text, visible)
	}

	remaining, ok := prediction.expiry(now)
	if !ok || remaining <= 0 {
		t.Fatalf("sealed guess has no expiry: %v %v", remaining, ok)
	}
	expiredAt := now + remaining + time.Millisecond
	if _, visible := visibleAt(&prediction, expiredAt); visible {
		t.Fatal("sealed guess outlived its stale deadline")
	}
	prediction.input(screen, []byte("x"), expiredAt, false, 0)
	if prediction.sealed || prediction.opCount != 0 {
		t.Fatalf("stale sealed guess was not cleared on input: sealed=%v opCount=%d", prediction.sealed, prediction.opCount)
	}

	// Verify workbench control keys other than Tab/Enter still withdraw immediately.
	state, _, _, shell := liveSession(t)
	session := &state.sessions[0]
	shell.say(folderSyncMarker(session, "A") + "$ " + folderSyncMarker(session, "B"))
	state.Wake()

	state.terminalText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: "sleep"})
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnter})
	if _, texts := paintedTexts(state); !containsExact(texts, "$ sleep") {
		t.Fatalf("Enter did not keep predicted command: %q", texts)
	}
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyBackspace})
	if _, texts := paintedTexts(state); containsSubstring(texts, "sleep") {
		t.Fatalf("Backspace left a sealed guess on screen: %q", texts)
	}
}

// Predicted characters must paint pixel-identically to the echoed cells that
// replace them so high-latency typing never jitters as echoes catch up (#2073).
func TestWorkbenchPredictionMatchesEchoedPixels(t *testing.T) {
	for _, ligaturesOff := range []bool{false, true} {
		for _, scale := range []float32{1, 1.25, 1.5, 2} {
			for _, typed := range []string{"q", "qw"} {
				state, _, _, shell := liveSession(t)
				state.terminalLigaturesOff = ligaturesOff
				session := &state.sessions[0]
				advance := slowLink(state)

				var invalidator app.Invalidator
				view, err := headless.Open(state.WindowConfig(app.Config{
					Width: 800, Height: 400, Invalidator: &invalidator, Paint: state.Paint,
				}), nil, headless.Options{Scale: float64(scale)})
				if err != nil {
					t.Skipf("headless view unavailable: %v", err)
				}
				if _, err := view.Image(); err != nil {
					view.Close()
					t.Skipf("headless image unavailable: %v", err)
				}

				shell.say("~$ ")
				state.Wake()
				for _, ch := range []string{"q", "w", "e"} {
					state.terminalText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: ch})
					advance(100 * time.Millisecond)
					shell.say(ch)
					state.Wake()
				}
				for _, r := range typed {
					state.terminalText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: string(r)})
				}
				_, cells, ok := session.term.prediction.overlay(state.now())
				if !ok {
					view.Close()
					t.Fatalf("ligOff=%v scale=%v typed=%q: prediction not active", ligaturesOff, scale, typed)
				}
				invalidator.Invalidate()
				imgPred, err := view.Image()
				if err != nil {
					view.Close()
					t.Fatalf("imgPred: %v", err)
				}
				geometry := state.layoutForSession(session.ID)
				col := session.term.presentedCursor().X
				row := session.term.presentedCursor().Y

				advance(100 * time.Millisecond)
				shell.say(typed)
				state.Wake()
				if _, _, ok := session.term.prediction.overlay(state.now()); ok {
					view.Close()
					t.Fatalf("ligOff=%v scale=%v typed=%q: prediction still active after echo", ligaturesOff, scale, typed)
				}
				invalidator.Invalidate()
				imgEcho, err := view.Image()
				view.Close()
				if err != nil {
					t.Fatalf("imgEcho: %v", err)
				}

				x0 := int(math.Floor(float64(geometry.left+float32(col)*state.cellWidth) * float64(scale)))
				x1 := int(math.Ceil(float64(geometry.left+float32(col+cells)*state.cellWidth) * float64(scale)))
				y0 := int(math.Floor(float64(geometry.top+float32(row)*state.cellHeight) * float64(scale)))
				y1 := int(math.Ceil(float64(geometry.top+float32(row+1)*state.cellHeight) * float64(scale)))

				diffPixels := 0
				for y := y0; y < y1; y++ {
					for x := x0; x < x1; x++ {
						p1 := imgPred.RGBAAt(x, y)
						p2 := imgEcho.RGBAAt(x, y)
						d := int(p1.R) - int(p2.R)
						if d < 0 {
							d = -d
						}
						dg := int(p1.G) - int(p2.G)
						if dg < 0 {
							dg = -dg
						}
						db := int(p1.B) - int(p2.B)
						if db < 0 {
							db = -db
						}
						if d+dg+db > 10 {
							diffPixels++
						}
					}
				}
				if diffPixels > 0 {
					t.Fatalf("ligOff=%v scale=%.2f typed=%q: predicted and echoed cells differed by %d pixels",
						ligaturesOff, scale, typed, diffPixels)
				}
			}
		}
	}
}

// Backspace deletes both unconfirmed typed text and already-confirmed text on
// a proven row immediately, reconciling both step-by-step echoes and coalesced
// Mosh state diffs without flickering the deleted characters back on screen.
func TestTerminalPredictionBackspaceUnconfirmedAndConfirmed(t *testing.T) {
	screen := term.New(80, 24, 0)
	screen.Write([]byte("$ "))
	var prediction terminalPrediction
	now := time.Second

	// Prove the row with one echoed character.
	prediction.input(screen, []byte("a"), now, false, 1)
	echoed(screen, &prediction, "a", now+80*time.Millisecond)
	now += 100 * time.Millisecond

	// Type "bc" then immediately press Backspace before any echo returns.
	prediction.input(screen, []byte("bc"), now, false, 2)
	handled, redraw := prediction.key(screen, []byte{0x7f}, now+10*time.Millisecond, false, 3)
	if !handled || !redraw {
		t.Fatalf("backspace on pending text: handled=%v redraw=%v", handled, redraw)
	}
	if caretX, ok := prediction.caretX(now + 10*time.Millisecond); !ok || caretX != 4 {
		t.Fatalf("caret after unconfirmed backspace = %d (ok=%v), want 4", caretX, ok)
	}
	if text, visible := visibleAt(&prediction, now+10*time.Millisecond); !visible || text != "b" {
		t.Fatalf("overlay after unconfirmed backspace = %q (visible=%v), want %q", text, visible, "b")
	}

	// Step-by-step SSH echoes: "b", then "c", then "\b \b". Caret must stay at 4.
	echoed(screen, &prediction, "b", now+80*time.Millisecond)
	if caretX, ok := prediction.caretX(now + 80*time.Millisecond); !ok || caretX != 4 {
		t.Fatalf("caret after echo 'b' = %d (ok=%v), want 4", caretX, ok)
	}
	echoed(screen, &prediction, "c", now+90*time.Millisecond)
	if caretX, ok := prediction.caretX(now + 90*time.Millisecond); !ok || caretX != 4 {
		t.Fatalf("caret after echo 'c' flickered to %d (ok=%v), want 4", caretX, ok)
	}
	echoed(screen, &prediction, "\b \b", now+100*time.Millisecond)
	if prediction.visibleAt(now + 100*time.Millisecond) {
		t.Fatal("prediction remained visible after all echoes arrived")
	}
	if prediction.phase != terminalPredictionActive {
		t.Fatalf("row proof was lost after backspace: phase=%v", prediction.phase)
	}

	// Now delete already-confirmed text ("b" then "a") immediately.
	now += 150 * time.Millisecond
	handled, redraw = prediction.key(screen, []byte{0x7f}, now, false, 4)
	if !handled || !redraw {
		t.Fatalf("backspace on confirmed text: handled=%v redraw=%v", handled, redraw)
	}
	if caretX, ok := prediction.caretX(now); !ok || caretX != 3 {
		t.Fatalf("caret after confirmed backspace = %d (ok=%v), want 3", caretX, ok)
	}
	prediction.key(screen, []byte{0x08}, now+10*time.Millisecond, false, 5)
	if caretX, ok := prediction.caretX(now + 10*time.Millisecond); !ok || caretX != 2 {
		t.Fatalf("caret after second confirmed backspace = %d (ok=%v), want 2", caretX, ok)
	}
	// Mosh-style coalesced erase of both characters in one frame.
	prediction.observe(5, true)
	echoed(screen, &prediction, "\x1b[2D\x1b[K", now+90*time.Millisecond)
	if prediction.visibleAt(now + 90*time.Millisecond) {
		t.Fatal("prediction remained visible after coalesced backspace echo")
	}
	if prediction.phase != terminalPredictionActive {
		t.Fatalf("row proof was lost after coalesced backspace: phase=%v", prediction.phase)
	}
}

// Holding Backspace past an empty command must leave the prompt intact, even
// while the server has yet to echo the last real deletion (#2955).
func TestWorkbenchPredictedBackspaceStopsAtPrompt(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session := &state.sessions[0]
	advance := slowLink(state)
	const prompt = "root@localhost:~# "
	shell.say(prompt)
	state.Wake()
	for _, char := range []string{"a", "b"} {
		state.terminalText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: char})
		advance(80 * time.Millisecond)
		shell.say(char)
		state.Wake()
	}

	shell.input = nil
	for i := 0; i < 4; i++ {
		key(state, 0, gfx.KeyEvent{Key: gfx.KeyBackspace, Repeat: i > 0})
		if i > 0 {
			if x, ok := session.term.prediction.caretX(state.now()); !ok || x != len(prompt) {
				t.Fatalf("after %d backspaces: predicted caret = %d, visible = %v, want %d", i+1, x, ok, len(prompt))
			}
		}
	}
	if _, texts := paintedTexts(state); !containsExact(texts, strings.TrimSpace(prompt)) {
		t.Fatalf("prediction erased the prompt or restored deleted text: %q", texts)
	}
	advance(80 * time.Millisecond)
	shell.say("\b \b\b \b")
	state.Wake()
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyBackspace, Repeat: true})
	if session.term.prediction.visibleAt(state.now()) {
		t.Fatal("predicted a deletion inside the prompt after the echo")
	}
	if len(shell.input) != 5 {
		t.Fatalf("expected all five backspaces to reach the shell, got %q", shell.input)
	}
}

// A Tab completion redraws the input row without ending it: the boundary
// Backspace stops at is still where typing on that row began (#3036).
func TestTerminalPredictionBackspaceStopsAtInputStartAfterTabCompletion(t *testing.T) {
	screen := term.New(80, 24, 0)
	screen.Write([]byte("$ "))
	var prediction terminalPrediction
	now := time.Second

	prediction.input(screen, []byte("cd wr"), now, false, 1)
	echoed(screen, &prediction, "cd wr", now+80*time.Millisecond)
	now += 100 * time.Millisecond

	prediction.seal()
	echoed(screen, &prediction, "k/", now)
	now += 100 * time.Millisecond

	// The first Backspace probes; its echo then proves the row again.
	prediction.key(screen, []byte{0x7f}, now, false, 2)
	echoed(screen, &prediction, "\b \b", now+80*time.Millisecond)
	now += 100 * time.Millisecond
	for i := 0; i < 12; i++ {
		prediction.key(screen, []byte{0x7f}, now, false, uint64(3+i))
	}
	if x, ok := prediction.caretX(now); !ok || x != 2 {
		t.Fatalf("predicted caret after holding Backspace = %d (ok=%v), want the input start 2", x, ok)
	}
}

// Tab completion redraws the line on the same input row and resets the guess.
// Holding Backspace afterwards must still stop at the prompt, not erase it
// (#3036).
func TestWorkbenchPredictedBackspaceStopsAtPromptAfterTabCompletion(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session := &state.sessions[0]
	advance := slowLink(state)
	const prompt = "root@host:~$ "
	shell.say(prompt)
	state.Wake()
	for _, ch := range []string{"c", "d", " ", "w", "r"} {
		state.terminalText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: ch})
		advance(80 * time.Millisecond)
		shell.say(ch)
		state.Wake()
	}
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyTab})
	advance(80 * time.Millisecond)
	shell.say("k/")
	state.Wake()
	if got := screenText(state, 0); got != prompt+"cd wrk/" {
		t.Fatalf("after Tab completion the screen = %q", got)
	}

	shell.input = nil
	for i := 0; i < 12; i++ {
		key(state, 0, gfx.KeyEvent{Key: gfx.KeyBackspace, Repeat: i > 0})
		if i == 0 {
			advance(80 * time.Millisecond)
			shell.say("\b \b")
			state.Wake()
		}
		if i >= 1 {
			if _, texts := paintedTexts(state); !containsSubstring(texts, strings.TrimSpace(prompt)) {
				t.Fatalf("after %d backspaces the prompt was erased: %q", i+1, texts)
			}
		}
	}
	if x, ok := session.term.prediction.caretX(state.now()); !ok || x != len(prompt) {
		t.Fatalf("predicted caret after holding Backspace = %d (ok=%v), want the prompt end %d", x, ok, len(prompt))
	}
	if len(shell.input) != 12 {
		t.Fatalf("expected all 12 backspaces to reach the shell, got %d", len(shell.input))
	}
}

func TestTerminalPredictionBackspaceAfterBell(t *testing.T) {
	screen := term.New(80, 24, 0)
	screen.Write([]byte("$ "))
	var prediction terminalPrediction
	now := time.Second
	prediction.input(screen, []byte("ab"), now, false, 1)
	echoed(screen, &prediction, "ab", now+80*time.Millisecond)
	echoed(screen, &prediction, "\a", now+90*time.Millisecond)

	// The first deletion gives fresh echo proof after the bell. The next
	// two must still stop at the original typing position.
	now += 100 * time.Millisecond
	prediction.key(screen, []byte{0x7f}, now, false, 2)
	echoed(screen, &prediction, "\b \b", now+80*time.Millisecond)
	now += 100 * time.Millisecond
	prediction.key(screen, []byte{0x7f}, now, false, 3)
	prediction.key(screen, []byte{0x7f}, now, false, 4)
	if x, ok := prediction.caretX(now); !ok || x != 2 {
		t.Fatalf("predicted caret after bell = %d, visible = %v, want column 2", x, ok)
	}
}

func TestTerminalPredictionUsesMarkedInputStartForRecalledText(t *testing.T) {
	screen := term.New(80, 24, 0)
	screen.SetPromptToken("test")
	screen.Write([]byte("$ \x1b]133;B;motty=test\x07界"))
	var prediction terminalPrediction
	now := time.Second
	prediction.input(screen, []byte("a"), now, true, 1)
	echoed(screen, &prediction, "a", now+80*time.Millisecond)
	now += 100 * time.Millisecond
	// The shell's marker precedes both the recalled wide character and our edit.
	prediction.key(screen, []byte{0x7f}, now, true, 2)
	prediction.key(screen, []byte{0x08}, now, true, 3)
	prediction.key(screen, []byte("\x1b[D"), now, true, 4)
	if x, ok := prediction.caretX(now); !ok || x != 2 {
		t.Fatalf("predicted caret = %d, visible = %v, want column 2", x, ok)
	}
}

// Left/Right cursor movement, mid-line insert, mid-line backspace and forward
// delete must all update the predicted caret and row immediately, including
// wide CJK characters and Application Cursor Keys mode.
func TestTerminalPredictionCursorMovementAndMidLineEdit(t *testing.T) {
	screen := term.New(80, 24, 0)
	screen.Write([]byte("$ "))
	var prediction terminalPrediction
	now := time.Second

	prediction.input(screen, []byte("hello"), now, false, 1)
	echoed(screen, &prediction, "hello", now+80*time.Millisecond)
	now += 100 * time.Millisecond

	// Move left twice (normal and application cursor encodings): "$ hel|lo" (col 5).
	if handled, redraw := prediction.key(screen, []byte("\x1b[D"), now, false, 2); !handled || !redraw {
		t.Fatalf("left arrow: handled=%v redraw=%v", handled, redraw)
	}
	if handled, redraw := prediction.key(screen, []byte("\x1bOD"), now+10*time.Millisecond, false, 3); !handled || !redraw {
		t.Fatalf("app-cursor left arrow: handled=%v redraw=%v", handled, redraw)
	}
	if caretX, ok := prediction.caretX(now + 10*time.Millisecond); !ok || caretX != 5 {
		t.Fatalf("caret after 2 lefts = %d (ok=%v), want 5", caretX, ok)
	}
	if from, to, _ := prediction.dirtyRange(); from != 0 || to != 0 {
		t.Fatalf("cursor-only movement dirtied cells [%d,%d)", from, to)
	}

	// Insert 'p' in the middle -> "$ help|lo" (caret 6).
	prediction.input(screen, []byte("p"), now+20*time.Millisecond, false, 4)
	if caretX, ok := prediction.caretX(now + 20*time.Millisecond); !ok || caretX != 6 {
		t.Fatalf("caret after mid-line insert = %d (ok=%v), want 6", caretX, ok)
	}
	// Move right -> "$ helpl|o" (caret 7), then forward-delete 'o' -> "$ helpl|" (caret 7).
	prediction.key(screen, []byte("\x1b[C"), now+30*time.Millisecond, false, 5)
	if caretX, ok := prediction.caretX(now + 30*time.Millisecond); !ok || caretX != 7 {
		t.Fatalf("caret after right arrow = %d (ok=%v), want 7", caretX, ok)
	}
	prediction.key(screen, []byte("\x1b[3~"), now+40*time.Millisecond, false, 6)
	if caretX, ok := prediction.caretX(now + 40*time.Millisecond); !ok || caretX != 7 {
		t.Fatalf("caret after forward delete = %d (ok=%v), want 7", caretX, ok)
	}

	// Server catches up in one Mosh frame showing "$ helpl" with cursor at 7.
	prediction.observe(6, true)
	echoed(screen, &prediction, "\r\x1b[2K$ helpl", now+120*time.Millisecond)
	if prediction.visibleAt(now + 120*time.Millisecond) {
		t.Fatal("mid-line edit prediction stayed visible after server caught up")
	}

	// Wide CJK characters: "$ helpl你好|" (cursor 11) -> Left -> col 9, Backspace -> deletes '你' (col 7), Right -> col 9.
	now += 150 * time.Millisecond
	prediction.input(screen, []byte("你好"), now, false, 7)
	echoed(screen, &prediction, "你好", now+80*time.Millisecond)
	now += 100 * time.Millisecond

	prediction.key(screen, []byte("\x1b[D"), now, false, 8)
	if caretX, ok := prediction.caretX(now); !ok || caretX != 9 {
		t.Fatalf("caret after left over wide char = %d (ok=%v), want 9", caretX, ok)
	}
	prediction.key(screen, []byte{0x7f}, now+10*time.Millisecond, false, 9)
	if caretX, ok := prediction.caretX(now + 10*time.Millisecond); !ok || caretX != 7 {
		t.Fatalf("caret after backspace of wide char = %d (ok=%v), want 7", caretX, ok)
	}
	prediction.key(screen, []byte("\x1bOC"), now+20*time.Millisecond, false, 10)
	if caretX, ok := prediction.caretX(now + 20*time.Millisecond); !ok || caretX != 9 {
		t.Fatalf("caret after right over wide char = %d (ok=%v), want 9", caretX, ok)
	}
}

// After a history recall (Up arrow resets prediction), the first confirmed
// Backspace or Left arrow proves the row so subsequent presses echo at once,
// while an echoing-disabled password prompt never proves itself.
func TestTerminalPredictionProbesOnBackspaceAndLeftAndStaysSafeOnPasswords(t *testing.T) {
	screen := term.New(80, 24, 0)
	screen.Write([]byte("$ git commit"))
	var prediction terminalPrediction
	now := time.Second

	// First Left on an unproven row is a probe (hidden).
	prediction.key(screen, []byte("\x1b[D"), now, false, 1)
	if prediction.visibleAt(now) {
		t.Fatal("first Left arrow on unproven row was shown before confirmation")
	}
	echoed(screen, &prediction, "\x1b[D", now+80*time.Millisecond)
	if prediction.phase != terminalPredictionActive {
		t.Fatalf("confirmed Left arrow did not prove the row: phase=%v", prediction.phase)
	}
	// Second Left is shown immediately.
	now += 100 * time.Millisecond
	prediction.key(screen, []byte("\x1b[D"), now, false, 2)
	if caretX, ok := prediction.caretX(now); !ok || caretX != 10 {
		t.Fatalf("second Left arrow not shown immediately: caret=%d ok=%v", caretX, ok)
	}

	// Move to a password prompt: neither Backspace nor Left ever becomes visible.
	echoed(screen, &prediction, "\r\nPassword: ", now+80*time.Millisecond)
	now += 100 * time.Millisecond
	prediction.key(screen, []byte{0x7f}, now, false, 3)
	if prediction.visibleAt(now) {
		t.Fatal("backspace became visible at password prompt")
	}
	prediction.key(screen, []byte("\x1b[D"), now+10*time.Millisecond, false, 4)
	if prediction.visibleAt(now + 10*time.Millisecond) {
		t.Fatal("left arrow became visible at password prompt")
	}
}

// An unchanged screen (such as a BEL or OSC title update) must never prove an
// unproven prompt, even when pending ops like Insert + Backspace or Left + Right
// cancel out back to the base row state.
func TestTerminalPredictionUnchangedScreenCannotProvePasswordPrompt(t *testing.T) {
	screen := term.New(80, 24, 0)
	screen.Write([]byte("Password: "))
	var prediction terminalPrediction
	now := time.Second

	// Type a character then Backspace: net predicted row equals the base row.
	prediction.input(screen, []byte("a"), now, false, 1)
	prediction.key(screen, []byte{0x7f}, now+10*time.Millisecond, false, 2)
	// A BEL and an OSC title update leave the screen unchanged.
	echoed(screen, &prediction, "\x07", now+80*time.Millisecond)
	echoed(screen, &prediction, "\x1b]0;sudo\x07", now+120*time.Millisecond)
	if prediction.phase == terminalPredictionActive {
		t.Fatal("unchanged screen after Insert+Backspace falsely proved the password prompt")
	}
	prediction.input(screen, []byte("secret"), now+150*time.Millisecond, false, 3)
	if prediction.visibleAt(now + 150*time.Millisecond) {
		t.Fatal("password characters became visible after BEL/title on Insert+Backspace")
	}

	// Same for Left + Right restoring the original cursor column.
	prediction.reset()
	prediction.key(screen, []byte("\x1b[D"), now+200*time.Millisecond, false, 4)
	prediction.key(screen, []byte("\x1b[C"), now+210*time.Millisecond, false, 5)
	echoed(screen, &prediction, "\x07", now+280*time.Millisecond)
	if prediction.phase == terminalPredictionActive {
		t.Fatal("unchanged screen after Left+Right falsely proved the password prompt")
	}
	prediction.input(screen, []byte("secret"), now+300*time.Millisecond, false, 6)
	if prediction.visibleAt(now + 300*time.Millisecond) {
		t.Fatal("password characters became visible after BEL on Left+Right")
	}
}

// Right arrow at EOL must not walk into empty space, grey shell autosuggestions,
// or a right-hand prompt, and Backspace must not shift a right-hand prompt.
func TestTerminalPredictionRespectsEOLAutosuggestionAndRightPrompt(t *testing.T) {
	screen := term.New(80, 24, 0)
	// Prompt + "ab" + grey autosuggestion + right prompt at col 70.
	screen.Write([]byte("$ ab\x1b[90m rest\x1b[39m\x1b[1;71H19:41\x1b[1;5H"))
	var prediction terminalPrediction
	now := time.Second

	// Prove the row by typing 'c' and confirming.
	prediction.input(screen, []byte("c"), now, false, 1)
	echoed(screen, &prediction, "c\x1b[90mest\x1b[39m\x1b[3D", now+80*time.Millisecond)
	now += 100 * time.Millisecond

	// Right arrow at EOL (before grey suggestion) must not move into it.
	prediction.key(screen, []byte("\x1b[C"), now, false, 2)
	if prediction.visibleAt(now) {
		t.Fatal("right arrow moved into grey autosuggestion")
	}

	// Backspace deletes 'c' without disturbing the right prompt at col 70.
	prediction.key(screen, []byte{0x7f}, now+10*time.Millisecond, false, 3)
	if caretX, ok := prediction.caretX(now + 10*time.Millisecond); !ok || caretX != 4 {
		t.Fatalf("caret after backspace = %d (ok=%v), want 4", caretX, ok)
	}
	_, dirtyTo, _ := prediction.dirtyRange()
	if dirtyTo >= 70 {
		t.Fatalf("backspace dirtied right prompt columns: dirtyTo=%d", dirtyTo)
	}
}

// Workbench paints immediate Backspace deletion and Left/Right block cursor
// movement ahead of server echoes on a slow link.
func TestWorkbenchPaintsPredictedBackspaceAndCursorMovement(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session := &state.sessions[0]
	advance := slowLink(state)

	shell.say("$ ")
	state.Wake()
	state.terminalText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: "a"})
	advance(80 * time.Millisecond)
	shell.say("a")
	state.Wake()
	state.terminalText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: "bcd"})
	advance(80 * time.Millisecond)
	shell.say("bcd")
	state.Wake()

	// Backspace removes 'd' from the painted row immediately, before the server echoes.
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyBackspace})
	if _, texts := paintedTexts(state); !containsExact(texts, "$ abc") {
		t.Fatalf("predicted backspace did not remove 'd' immediately: %q", texts)
	}
	if !strings.Contains(screenText(state, 0), "$ abcd") {
		t.Fatalf("prediction mutated the underlying emulator: %q", screenText(state, 0))
	}

	// Left arrow moves the block cursor left immediately without changing the row text.
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyLeft})
	cursor := session.term.presentedCursor()
	caretX, ok := session.term.prediction.caretX(state.now())
	if !ok || caretX != 4 {
		t.Fatalf("predicted caret after backspace+left = %d (ok=%v), want 4", caretX, ok)
	}

	var canvas gfx.Canvas
	hit := terminalHit(state, 0)
	canvas.SetInteraction(hit, gfx.ID{}, hit, true)
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	geometry := state.layout()
	hasBlockCursorAt := func(column int) bool {
		centerX := geometry.left + (float32(column)+0.5)*state.cellWidth
		centerY := geometry.top + (float32(cursor.Y)+0.5)*state.cellHeight
		for _, rect := range canvas.Rectangles() {
			if rect.Color != state.termPal.cursor || rect.Bounds.Height < state.cellHeight {
				continue
			}
			if centerX >= rect.Bounds.X && centerX < rect.Bounds.X+rect.Bounds.Width &&
				centerY >= rect.Bounds.Y && centerY < rect.Bounds.Y+rect.Bounds.Height {
				return true
			}
		}
		return false
	}
	if !hasBlockCursorAt(4) {
		t.Fatalf("block cursor was not painted at predicted column 4")
	}
	if hasBlockCursorAt(cursor.X) {
		t.Fatalf("block cursor stayed at emulator column %d", cursor.X)
	}

	// Server echoes Backspace + Left: prediction clears cleanly.
	advance(80 * time.Millisecond)
	shell.say("\b \b\x1b[D")
	state.Wake()
	if _, ok := session.term.prediction.caretX(state.now()); ok {
		t.Fatal("prediction stayed active after server echoed backspace and left")
	}
	if _, texts := paintedTexts(state); !containsExact(texts, "$ abc") {
		t.Fatalf("painted row after server echo = %q, want %q", texts, "$ abc")
	}
}
