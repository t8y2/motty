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
		t.Fatalf("verified prediction was not painted on the row: %q; phase=%v length=%d confirmed=%d now=%v", texts,
			session.term.prediction.phase, session.term.prediction.length, session.term.prediction.confirmed,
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
		phase: terminalPredictionActive, length: 1, cells: 1, chunks: 1,
		chunkEnd: [maxTerminalPredictionChunks]uint16{1},
		echo:     40 * time.Millisecond, shown: true,
		inputID: 1,
	}
	prediction.data[0] = 'a'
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
	if prediction.sealed || prediction.length != 0 {
		t.Fatalf("stale sealed guess was not cleared on input: sealed=%v length=%d", prediction.sealed, prediction.length)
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
