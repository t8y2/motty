package workbench

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"motty/internal/highlight"
	"motty/internal/sshconn"
	"motty/internal/term"
	"motty/internal/termsize"
	layoutcore "motty/internal/workspace"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
)

// liveSession opens the selected host and takes its connection to the point
// where the shell runs, as a server that accepted the credentials would.
func liveSession(t testing.TB) (*State, *world, *fakeConn, *fakeShell) {
	t.Helper()
	world, options := newWorld(t)
	options.Invalidate = func() {}
	state := newTestState(t, options)
	fake := connect(t, state, world)
	fake.set(func(s *sshconn.Status) {
		s.Phase = sshconn.PhaseConnected
		s.ServerVersion = "SSH-2.0-Test"
		s.Method = "password"
	})
	state.Wake()
	shell := fake.shell(t)
	shell.say("\x1b[0m") // the shell speaks, and the terminal takes the window from the connection page
	state.Wake()
	return state, world, fake, shell
}

// terminalTestHit is a session's terminal control as its page names it. A test
// that builds a State without painting installs the control's handlers here,
// which is what declaring the page would do.
func terminalTestHit(state *State, session *Session) gfx.ID {
	if t := session.term; t != nil && t.handlers.Key == nil {
		state.installTerminalHandlers(session)
	}
	return terminalControlHit(session.ID)
}

// terminalTestHitByID is terminalTestHit for a session number.
func terminalTestHitByID(state *State, sessionID uint32) gfx.ID {
	if session, ok := state.sessionByIDPointer(sessionID); ok {
		return terminalTestHit(state, session)
	}
	return terminalControlHit(sessionID)
}

func terminalHit(state *State, index int) gfx.ID {
	return terminalTestHit(state, &state.sessions[index])
}

// terminalTestScrollbar is the scrollbar part of a session's terminal control.
func terminalTestScrollbar(session *Session) gfx.ID {
	return terminalControlParts(session.ID).At(terminalPartScrollbar)
}

func key(state *State, index int, event gfx.KeyEvent) gfx.EventResult {
	event.Target = terminalHit(state, index)
	return state.Key(event)
}

func screenText(state *State, index int) string { return state.sessions[index].term.screen.Text() }

func TestAConnectedSessionOpensAShellTheSizeOfTheTerminal(t *testing.T) {
	state, _, fake, _ := liveSession(t)
	geometry := state.layout()
	if len(fake.configs) != 1 {
		t.Fatalf("shell opened %d times", len(fake.configs))
	}
	if got := fake.configs[0]; got.Cols != geometry.cols || got.Rows != geometry.rows {
		t.Fatalf("shell opened at %dx%d, want final geometry %dx%d", got.Cols, got.Rows, geometry.cols, geometry.rows)
	}
	if cols, rows := state.sessions[0].term.screen.Size(); cols != geometry.cols || rows != geometry.rows {
		t.Fatalf("terminal = %dx%d, want %dx%d", cols, rows, geometry.cols, geometry.rows)
	}
	if geometry.cols < 100 || geometry.rows < 30 {
		t.Fatalf("a 1400x900 window fits only %dx%d cells", geometry.cols, geometry.rows)
	}
	if fake.configs[0].Notify == nil {
		t.Fatal("the shell cannot wake the window")
	}
	screen := screenText(state, 0)
	for _, hidden := range []string{"Waiting for the server", "Connected to", "Server:", "Authenticated with"} {
		if strings.Contains(screen, hidden) {
			t.Errorf("the terminal still contains local connection status %q:\n%s", hidden, screen)
		}
	}
	// Waking again changes nothing and opens no second shell.
	state.Wake()
	if len(fake.shells) != 1 {
		t.Fatalf("shells = %d", len(fake.shells))
	}
}

func TestShellOutputReachesTheScreenWithItsColors(t *testing.T) {
	state, _, _, shell := liveSession(t)
	shell.say("\x1b[01;32mdeploy@prod\x1b[00m:\x1b[01;34m~\x1b[00m$ ls\r\n\x1b[31mred.txt\x1b[0m  plain.txt\r\n")
	state.Wake()
	if !strings.Contains(screenText(state, 0), "deploy@prod:~$ ls\nred.txt  plain.txt") {
		t.Fatalf("screen:\n%s", screenText(state, 0))
	}
	canvas, _ := paintedTexts(state)
	var prompt, files gfx.Text
	for _, text := range canvas.Texts() {
		switch {
		case strings.HasPrefix(text.Value, "deploy@prod"):
			prompt = text
		case strings.HasPrefix(text.Value, "red.txt"):
			files = text
		}
	}
	if !prompt.Style.Mono || prompt.RunCount < 3 {
		t.Fatalf("the prompt is not a multi-run fixed-pitch line: %+v", prompt)
	}
	runs := canvas.TextRuns(prompt)
	brightGreen := state.pal.ansi[10] // bold 32 is drawn in the bright variant
	if runs[0].Color != gfx.RGB(brightGreen[0], brightGreen[1], brightGreen[2]) || runs[0].Weight != gfx.WeightBold || runs[0].Column != 0 {
		t.Errorf("first prompt run = %+v, want bold bright green at column 0", runs[0])
	}
	fileRuns := canvas.TextRuns(files)
	if len(fileRuns) != 2 || fileRuns[0].Color != gfx.RGB(240, 120, 120) || fileRuns[0].Bytes != 9 ||
		fileRuns[1].Column != 9 || fileRuns[1].Color != state.pal.text {
		t.Errorf("file runs = %+v, want red \"red.txt\" (and the blanks after it) then plain at column 9", fileRuns)
	}
}

// A color boundary inside [INFO] prevents the font from seeing its context.
// Check the text delivered to the renderer without requiring a specific font.
func TestTerminalLogLevelLigatures(t *testing.T) {
	state, _, _, shell := liveSession(t)
	shell.say("[INFO]\r\n\x1b[31m[DEBUG]\x1b[0m\r\n")
	state.Wake()
	for _, enabled := range []bool{true, false} {
		if !enabled {
			state.Click(hitSettingsLigatures)
		}
		canvas, _ := paintedTexts(state)
		want := map[string]gfx.Color{
			"[INFO]":  state.termPal.highlightColor(highlight.Green, false),
			"[DEBUG]": state.termPal.termColor(term.Indexed(1), state.termPal.termFG),
		}
		for _, text := range canvas.Texts() {
			color, ok := want[text.Value]
			if !ok {
				continue
			}
			runs := canvas.TextRuns(text)
			if len(runs) != 1 || runs[0].Color != color || runs[0].Ligatures != enabled || int(runs[0].Cells) != len(text.Value) {
				t.Errorf("%q with ligatures=%v: got %+v, want one run in %v spanning the tag", text.Value, enabled, runs, color)
			}
			delete(want, text.Value)
		}
		if len(want) != 0 {
			t.Fatalf("missing log level tags: %v", want)
		}
	}
}

func TestTheWindowSizeDecidesTheTerminalSizeOfEverySession(t *testing.T) {
	state, world, _, shell := liveSession(t)
	if !state.splitActivePane(layoutcore.Horizontal) {
		t.Fatal("split right")
	}
	state.chooseHostSection()
	state.Click(hitHostList.At(2))
	connect(t, state, world) // a second session, still connecting
	state.Resize(gfx.Size{Width: 1000, Height: 700})
	geometry := state.layout()
	if geometry.cols >= 150 {
		t.Fatalf("1000 points fit %d columns", geometry.cols)
	}
	for index := range state.sessions {
		sessionGeometry := state.layoutForSession(state.sessions[index].ID)
		if cols, rows := state.sessions[index].term.screen.Size(); cols != sessionGeometry.cols || rows != sessionGeometry.rows {
			t.Errorf("session %d is %dx%d, want %dx%d", index, cols, rows, sessionGeometry.cols, sessionGeometry.rows)
		}
	}
	firstGeometry := state.layoutForSession(state.sessions[0].ID)
	if len(shell.resizes) == 0 || shell.lastResize() != [2]int{firstGeometry.cols, firstGeometry.rows} {
		t.Fatalf("the pty was told %v, want its final %dx%d", shell.resizes, firstGeometry.cols, firstGeometry.rows)
	}
	resizeCount := len(shell.resizes)
	state.Resize(gfx.Size{Width: 1000, Height: 700})
	if len(shell.resizes) != resizeCount {
		t.Fatalf("an unchanged size resized the pty %d more times", len(shell.resizes)-resizeCount)
	}
}

// A font or display-scale change moves the cell in pixels even when the grid
// stays the same, and the shell hears about it: a program that lays images out
// by the cell would otherwise keep drawing them at the old one until the next
// window resize.
func TestACellChangeReachesTheShellAtTheSameGrid(t *testing.T) {
	state, _, _, shell := liveSession(t)
	var canvas gfx.Canvas
	canvas.SetCellMeasurer(func(size float32, _ gfx.MonoFace) (float32, float32) { return 8, 16 })
	// Paint copies the display scale into the state before measuring.
	state.pixelScale = 1
	state.measureTerminalCell(&canvas)
	cols, rows := state.sessions[0].term.screen.Size()
	if got, want := shell.lastSize(), (termsize.Size{Cols: cols, Rows: rows, PixelWidth: cols * 8, PixelHeight: rows * 16}); got != want {
		t.Fatalf("pty size = %+v, want %+v", got, want)
	}

	// The same logical cell at twice the device resolution: the grid and the
	// layout do not move, the pixels do.
	before := shell.resizeCount()
	canvas.SetPixelScale(2)
	state.pixelScale = 2
	state.measureTerminalCell(&canvas)
	if got, want := shell.lastSize(), (termsize.Size{Cols: cols, Rows: rows, PixelWidth: cols * 16, PixelHeight: rows * 32}); got != want {
		t.Fatalf("pty size at 2x = %+v, want %+v", got, want)
	}
	if shell.resizeCount() != before+1 {
		t.Fatalf("the display change sent %d window changes, want exactly one", shell.resizeCount()-before)
	}
}

func TestRawKeysBecomeTheBytesAProgramExpects(t *testing.T) {
	state, _, _, shell := liveSession(t)
	for _, event := range []gfx.KeyEvent{
		{Key: gfx.KeyEnter}, {Key: gfx.KeyUp}, {Key: gfx.KeyTab}, {Key: gfx.KeyEscape}, {Key: gfx.KeyBackspace},
		{Modifiers: gfx.ModifierControl, Text: "c"}, {Key: gfx.KeyLeft, Modifiers: gfx.ModifierAlt}, {Key: gfx.KeyF5},
		{Key: gfx.KeyPageUp}, {Key: gfx.KeyDelete},
	} {
		if result := key(state, 0, event); !result.Handled {
			t.Fatalf("%+v was not taken", event)
		}
	}
	// Option+Left is the protocol's CSI 1;3D, except on macOS where a shell that
	// negotiated nothing gets macOS Terminal's word movement instead. The product
	// decides which (see terminal.go), so the expectation follows the platform
	// rather than pinning one convention: CI's Linux and Windows shards take the
	// first form, a Mac the second.
	optionLeft := "\x1b[1;3D"
	if runtime.GOOS == "darwin" {
		optionLeft = "\x1bb"
	}
	if got, want := shell.typed(), "\r\x1b[A\t\x1b\x7f\x03"+optionLeft+"\x1b[15~\x1b[5~\x1b[3~"; got != want {
		t.Fatalf("sent %q, want %q", got, want)
	}

	// An application that asked for application cursor keys gets SS3 arrows.
	shell.say("\x1b[?1h")
	state.Wake()
	before := len(shell.typed())
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyUp})
	if got := shell.typed()[before:]; got != "\x1bOA" {
		t.Fatalf("application-mode Up = %q", got)
	}
	// Command chords are the application's, not the program's.
	before = len(shell.typed())
	key(state, 0, gfx.KeyEvent{Modifiers: gfx.ModifierMeta, Text: "c"})
	if len(shell.typed()) != before {
		t.Fatal("a Command chord reached the program")
	}
}

// A terminal delivers Ctrl+Shift+- as the unshifted "-" with Shift; nano binds
// Ctrl+_ (0x1f) to "Go To Line" (#4121).
func TestNanoGoToLineChordReachesTheShell(t *testing.T) {
	state, _, _, shell := liveSession(t)
	target := terminalTestHit(state, &state.sessions[0])
	shell.input = nil
	event := gfx.KeyEvent{Target: target, Modifiers: gfx.ModifierControl | gfx.ModifierShift, Text: "-"}
	if result := state.Shortcut(event); result.Handled {
		t.Fatalf("Ctrl+Shift+- was taken by the application: %+v", result)
	}
	state.Key(event)
	if got := string(shell.input); got != "\x1f" {
		t.Fatalf("Ctrl+Shift+- sent %q, want Ctrl+_ (\\x1f)", got)
	}
}

func TestTextPasteAndInputMethodsReachTheProgram(t *testing.T) {
	state, _, _, shell := liveSession(t)
	// This test checks the paste bytes; the multi-line review is tested
	// separately in paste_review_test.go.
	state.pasteConfirmOff = true
	state.Paint(&gfx.Canvas{}, gfx.Size{Width: 1400, Height: 900})
	context := app.TextInputContext{ID: terminalHit(state, 0), Terminal: true}
	input := state.TerminalInput(context)
	if input == nil || input.OnEvent == nil {
		t.Fatal("no text input for the focused terminal")
	}
	if input.FontSize != state.terminalFontSize || input.Bounds.Height != state.cellHeight {
		t.Fatalf("input = %+v", input)
	}
	if state.TerminalInput(app.TextInputContext{ID: hitTerminalList.At(77777), Terminal: true}) != nil {
		t.Fatal("a text input for a terminal that does not exist")
	}

	// The preedit surface sits on the cursor cell.
	shell.say("abc")
	state.Wake()
	cursor := state.sessions[0].term.screen.Cursor()
	moved := state.TerminalInput(context)
	geometry := state.layout()
	wantX := geometry.left + float32(cursor.X)*state.cellWidth
	if moved.Bounds.X != wantX || moved.Bounds.Y != geometry.top+float32(cursor.Y)*state.cellHeight {
		t.Fatalf("input at %+v, want x=%v for cursor (%d,%d)", moved.Bounds, wantX, cursor.X, cursor.Y)
	}

	next, err := input.OnEvent(app.TextEvent{Kind: app.TextSetMarked, Text: "ni", MarkedSelection: app.TextRange{Start: 2, End: 2}})
	if err != nil || !next.Composing || next.Value != "ni" || next.Composition != (app.TextRange{End: 2}) {
		t.Fatalf("composition = %+v, %v", next, err)
	}
	if shell.typed() != "" {
		t.Fatalf("a composition leaked to the program: %q", shell.typed())
	}
	next, _ = input.OnEvent(app.TextEvent{Kind: app.TextInsert, Text: "你"})
	if next.Composing || next.Value != "" || shell.typed() != "你" {
		t.Fatalf("commit left %+v with %q sent", next, shell.typed())
	}
	input.OnEvent(app.TextEvent{Kind: app.TextSetMarked, Text: "x", MarkedSelection: app.TextRange{Start: 1, End: 1}})
	if next, _ = input.OnEvent(app.TextEvent{Kind: app.TextUnmark}); next.Composing {
		t.Fatal("unmarking left the composition")
	}

	// A paste is wrapped only when the program asked for bracketed paste.
	input.OnEvent(app.TextEvent{Kind: app.TextPaste, Text: "a\nb"})
	if got := shell.typed(); got != "你a\rb" {
		t.Fatalf("plain paste sent %q", got)
	}
	shell.say("\x1b[?2004h")
	state.Wake()
	input.OnEvent(app.TextEvent{Kind: app.TextPaste, Text: "ls\n"})
	if got := shell.typed(); !strings.HasSuffix(got, "\x1b[200~ls\r\x1b[201~") {
		t.Fatalf("bracketed paste sent %q", got)
	}
}

func TestTheProgramsAnswersGoBackToIt(t *testing.T) {
	state, _, _, shell := liveSession(t)
	shell.say("\x1b[c\x1b[6n")
	state.Wake()
	got := shell.typed()
	if !strings.HasPrefix(got, "\x1b[?62;4;22c\x1b[") || !strings.HasSuffix(got, "R") {
		t.Fatalf("answers = %q", got)
	}
}

func TestAnEndedSessionSaysSoAndEnterConnectsAgain(t *testing.T) {
	state, world, fake, shell := liveSession(t)
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnter}) // the user typed; the shell did not end by itself
	shell.say("bye\r\n")
	shell.end(&exitStatus{3})
	state.Wake()
	screen := screenText(state, 0)
	if !strings.Contains(screen, "bye") || !strings.Contains(screen, "[Session ended with exit status 3]") ||
		!strings.Contains(screen, state.reconnectHint()) {
		t.Fatalf("screen:\n%s", screen)
	}
	if !shell.closed || fake.canceled == 0 || state.sessions[0].term.shell != nil {
		t.Fatalf("the ended shell was not released: closed=%v canceled=%d", shell.closed, fake.canceled)
	}
	if status, _ := state.sessionStatus(&state.sessions[0]); status != state.messages.HostStateIdle {
		t.Fatalf("status = %q", status)
	}

	// Typing at a dead session does nothing; Enter dials the same host in the same tab.
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyUp})
	if len(world.conns) != 1 {
		t.Fatal("a key redialed")
	}
	if result := key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnter}); !result.Handled || !result.Repaint {
		t.Fatalf("Enter result = %+v", result)
	}
	if len(world.conns) != 2 || len(state.sessions) != 1 {
		t.Fatalf("conns=%d sessions=%d, want a second connection in the same tab", len(world.conns), len(state.sessions))
	}
	screen = screenText(state, 0)
	if !strings.Contains(screen, "bye") || strings.Contains(screen, "Waiting for the server") {
		t.Fatalf("the tab did not keep its history clean while starting a new attempt:\n%s", screen)
	}
}

// A server that only allows SFTP accepts the shell and ends it at once. Nobody
// wrote to that shell, so the server ended it, and the connection stays for the
// file panel as it does when a server refuses the shell request.
func TestAShellTheServerEndsKeepsTheConnectionForTheFiles(t *testing.T) {
	state, session, fake, _ := openTestSFTP(t)
	shell := fake.shell(t)
	shell.say("This service allows sftp connections only.\r\n")
	shell.end(&exitStatus{1})
	state.Wake()
	if !session.term.ended || fake.canceled != 0 || session.files == nil {
		t.Fatalf("ended=%v canceled=%d files=%v, want the connection kept for the file panel", session.term.ended, fake.canceled, session.files != nil)
	}
	state.openSFTPDirectory(session.files, "/home/test/docs")
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && len(view.rows) == 1 })

	// Closing the panel does not take the connection with it: Files can be opened again.
	state.releaseIdleSFTP(session)
	if fake.canceled != 0 {
		t.Fatalf("canceled=%d, want the connection kept until the tab closes", fake.canceled)
	}
}

// The server ends the shell at once for an account that only allows SFTP, and
// the user has not opened the file panel: the files open on their own instead
// of leaving the refusal as the page on screen (#4019).
func TestAShellTheServerEndsOpensTheFilesAutomatically(t *testing.T) {
	state, _, fake, shell := liveSession(t)
	remote := testSFTPRemote()
	fake.mu.Lock()
	fake.sftp = remote
	fake.mu.Unlock()
	if state.filesPanelShown() {
		t.Fatal("the file panel was already open before the server ended the shell")
	}
	shell.say("This service allows sftp connections only.\r\n")
	shell.end(&exitStatus{1})
	state.Wake()
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || !session.term.ended || session.files == nil || !state.filesPanelShown() {
		t.Fatalf("ended=%v files=%v panel=%v, want the files opened automatically",
			ok && session.term.ended, ok && session.files != nil, state.filesPanelShown())
	}
	if got := state.liveSessionCount(); got != 1 {
		t.Fatalf("live sessions = %d, want 1 while the auto-opened panel uses the connection", got)
	}
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && len(view.rows) == 2 })
	t.Cleanup(func() { state.closeSFTP(session) })
}

// The same server-ended shell must not pop the file panel (which can be a
// detached window) while the window is inactive, the app is locked, a modal is
// open, the window is terminal-only, the tab is about to close on its own, or
// the connection dropped instead of the server ending the shell. A command
// tab (container, multiplexer attach) is not a host login shell and never
// opens the files on its own.
func TestAShellTheServerEndsInTheBackgroundDoesNotOpenFiles(t *testing.T) {
	for _, tc := range []struct {
		name    string
		prepare func(*State)
	}{
		{"inactive window", func(state *State) { state.windowInactive = true }},
		{"locked app", func(state *State) {
			state.appProtection = &applicationProtection{}
			state.appProtection.locked.Store(true)
		}},
		{"modal open", func(state *State) { state.modal = modalPassword }},
		{"terminal only", func(state *State) { state.terminalOnly = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, _, fake, shell := liveSession(t)
			remote := testSFTPRemote()
			fake.mu.Lock()
			fake.sftp = remote
			fake.mu.Unlock()
			tc.prepare(state)
			shell.say("This service allows sftp connections only.\r\n")
			shell.end(&exitStatus{1})
			state.Wake()
			session, _ := state.sessionByIDPointer(state.activeSessionID)
			if session == nil || !session.term.ended || session.files != nil || state.filesPanelShown() {
				t.Fatalf("session=%v files=%v panel=%v, want no files opened",
					session != nil, session != nil && session.files != nil, state.filesPanelShown())
			}
		})
	}
	t.Run("connection lost", func(t *testing.T) {
		state, _, fake, shell := liveSession(t)
		remote := testSFTPRemote()
		fake.mu.Lock()
		fake.sftp = remote
		fake.mu.Unlock()
		shell.say("This service allows sftp connections only.\r\n")
		shell.end(errors.New("connection lost"))
		state.Wake()
		session, _ := state.sessionByIDPointer(state.activeSessionID)
		if session != nil && session.files != nil || state.filesPanelShown() {
			t.Fatalf("files=%v panel=%v, want no files opened for a dropped connection",
				session != nil && session.files != nil, state.filesPanelShown())
		}
	})
	t.Run("close on end", func(t *testing.T) {
		state, _, fake, shell := liveSession(t)
		remote := testSFTPRemote()
		fake.mu.Lock()
		fake.sftp = remote
		fake.mu.Unlock()
		state.closeOnEnd = closeOnEndAlways
		shell.say("This service allows sftp connections only.\r\n")
		shell.end(&exitStatus{1})
		state.Wake()
		if _, ok := state.sessionByIDPointer(state.activeSessionID); ok {
			t.Fatal("the ended tab was not closed by the close-on-end setting")
		}
		if state.filesPanelShown() {
			t.Fatal("the close-on-end tab opened the file panel before closing")
		}
	})
}

// The automatic open reconciles the dock the same way the manual one does
// (#3182): the files panel stays visible and docked, and no monitor or
// assistant is left overflowing into a drawer over it. On a wide window the
// monitor stays docked beside the files; in a crowded one the panel that
// cannot dock closes instead.
func TestAutoOpenedFilesReconcileTheDock(t *testing.T) {
	for _, tc := range []struct {
		name      string
		width     float32
		assistant bool
	}{
		{"wide window keeps the monitor", 1600, false},
		{"crowded window keeps the files panel visible", 1150, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, _, fake, shell := liveSession(t)
			size := gfx.Size{Width: tc.width, Height: 900}
			state.Resize(size)
			session, ok := state.sessionByIDPointer(state.activeSessionID)
			if !ok {
				t.Fatal("no active session")
			}
			session.stats = &remoteStatsView{state: remoteStatsUnsupported}
			workspace := state.deck.ActiveWorkspace()
			if tc.assistant {
				state.setAIPanelOpen(true)
			}
			state.showMonitor()
			before := state.workspaceDockPlan(workspace, size)
			if !state.monitorShown(workspace) || !before.docked(sidePanelMonitor) || state.monitorDrawer(size) {
				t.Fatal("test setup: the monitor should dock before the shell ends")
			}
			if tc.assistant && (!state.aiPanelVisible() || !before.docked(sidePanelAssistant)) {
				t.Fatal("test setup: the assistant should dock before the shell ends")
			}
			remote := testSFTPRemote()
			fake.mu.Lock()
			fake.sftp = remote
			fake.mu.Unlock()
			shell.say("This service allows sftp connections only.\r\n")
			shell.end(&exitStatus{1})
			state.Wake()
			if !state.filesPanelShown() || session.files == nil {
				t.Fatalf("files=%v panel=%v, want the files opened automatically", session.files != nil, state.filesPanelShown())
			}
			monitor, assistant := state.monitorShown(workspace), state.aiPanelVisible()
			plan := state.workspaceDockPlan(workspace, size)
			if !plan.docked(sidePanelFiles) {
				t.Fatal("the auto-opened files panel did not dock")
			}
			if monitor && !plan.docked(sidePanelMonitor) {
				t.Fatal("the monitor stayed open without a dock beside the auto-opened files panel")
			}
			if assistant && !plan.docked(sidePanelAssistant) {
				t.Fatal("the assistant stayed open without a dock beside the auto-opened files panel")
			}
			if panel, ok := state.activeWorkspaceDrawerPanel(size); ok {
				t.Fatalf("panel %d opened a drawer over the auto-opened files panel", panel)
			}
			var canvas gfx.Canvas
			state.Paint(&canvas, size)
			if _, ok := hitByID(&canvas, hitContextDivider); !ok {
				t.Fatal("the auto-opened files panel was not painted")
			}
			if _, ok := hitByID(&canvas, hitMonitorClose); ok != monitor {
				t.Fatalf("monitor controls painted=%v, want %v", ok, monitor)
			}
			if _, ok := hitByID(&canvas, hitAIClose); ok != assistant {
				t.Fatalf("assistant controls painted=%v, want %v", ok, assistant)
			}
			for _, hit := range canvas.Hits() {
				if hit.Backdrop {
					t.Fatalf("a drawer backdrop covered the workspace: %+v", hit)
				}
			}
			t.Cleanup(func() { state.closeSFTP(session) })
		})
	}
}

// When the user ends the shell, the file panel still keeps the connection up
// until it is closed, like OpenSSH waiting for its other channels.
func TestTheConnectionOutlivesAUsersShellWhileTheFilesUseIt(t *testing.T) {
	state, session, fake, _ := openTestSFTP(t)
	shell := fake.shell(t)
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnter})
	shell.end(&exitStatus{0})
	state.Wake()
	if !session.term.ended || fake.canceled != 0 || session.files == nil {
		t.Fatalf("ended=%v canceled=%d files=%v, want the connection kept for the file panel", session.term.ended, fake.canceled, session.files != nil)
	}
	state.releaseIdleSFTP(session)
	if session.files != nil || fake.canceled == 0 {
		t.Fatalf("files=%v canceled=%d, want the connection closed with the last of its users", session.files != nil, fake.canceled)
	}
}

// A page switch only hides the file panel: the workspace keeps it open, so the
// release suspends its worker and keeps the view. Coming back to the tab
// reattaches the worker over the same connection, the listing stays on screen,
// and the folder on it is read again in the background.
func TestAPageSwitchSuspendsThePanelAndKeepsItsListing(t *testing.T) {
	state, session, fake, _ := openTestSFTP(t)
	view := session.files
	rows := len(view.rows)

	state.Click(hitWorkspaces)
	if session.files != view || view.worker != nil {
		t.Fatalf("files=%v worker=%v, want the same view with its worker suspended", session.files == view, view.worker != nil)
	}
	if fake.canceled != 0 {
		t.Fatal("the terminal connection was canceled by the page switch")
	}

	workspaceID := state.deck.ActiveWorkspace()
	paneID := state.deck.ActivePane(workspaceID)
	if !state.activatePane(workspaceID, paneID) {
		t.Fatal("the tab did not come back")
	}
	if view.worker == nil || view.busy || len(view.rows) != rows {
		t.Fatalf("worker=%v busy=%v rows=%d, want the listing kept and the worker back", view.worker != nil, view.busy, len(view.rows))
	}
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && len(view.prefetching) == 0 })
	state.openSFTPDirectory(view, "/home/test/docs")
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && sftpRowIndexOrNegative(view, "guide.md") >= 0 })
	if fake.canceled != 0 {
		t.Fatal("the terminal connection did not survive the suspend and the return")
	}
}

func TestAPageSwitchReportsFailedBackgroundRefresh(t *testing.T) {
	state, session, fake, remote := openTestSFTP(t)
	view := session.files
	state.openSFTPDirectory(view, "/home/test/docs")
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && view.path == "/home/test/docs" && len(view.rows) > 0 })
	state.Click(hitHosts)
	fake.mu.Lock()
	fake.sftp = folderSyncErrorRemote{remote}
	fake.mu.Unlock()

	workspaceID := state.deck.ActiveWorkspace()
	paneID := state.deck.ActivePane(workspaceID)
	if !state.activatePane(workspaceID, paneID) {
		t.Fatal("the tab did not come back")
	}
	waitSFTP(t, state, session, func(view *sftpView) bool { return len(view.prefetching) == 0 && view.errorText != "" })
	if len(view.rows) != 0 {
		t.Fatalf("failed refresh left %d stale rows", len(view.rows))
	}
	if _, cached := view.listing(view.path); cached {
		t.Fatal("failed refresh left the unreadable directory in the cache")
	}
}

// A panel with work under way keeps its worker over a page switch: the
// suspension only takes an idle panel's.
func TestABusyPanelKeepsItsWorkerOverAPageSwitch(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	worker := view.worker
	view.busy = true
	state.suspendIdleSFTP(session)
	if view.worker != worker {
		t.Fatal("the worker was suspended while the panel was busy")
	}
	view.busy = false
	state.suspendIdleSFTP(session)
	if view.worker != nil {
		t.Fatal("the idle panel kept its worker")
	}
}

// A suspended panel still closes with its tab: the full release takes the
// suspended view away, and nothing is left for a later cleanup to trip over.
func TestASuspendedPanelStillClosesWithItsTab(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	state.suspendIdleSFTP(session)
	state.releaseIdleSFTP(session)
	if session.files != nil {
		t.Fatal("the suspended view was left behind")
	}
}

// exitStatus is a stand-in for *ssh.ExitError.
type exitStatus struct{ code int }

func (e *exitStatus) Error() string   { return "exit status" }
func (e *exitStatus) ExitStatus() int { return e.code }

func TestAFailedConnectionStaysOnScreenAndOffersAnotherTry(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	fake := connect(t, state, world)
	fake.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseFailed; s.Err = errors.New("connection refused") })
	state.Wake()
	screen := screenText(state, 0)
	if !strings.Contains(screen, "Connection failed: connection refused") || !strings.Contains(screen, state.reconnectHint()) {
		t.Fatalf("screen:\n%s", screen)
	}
	if len(fake.shells) != 0 {
		t.Fatal("a failed connection opened a shell")
	}
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnter})
	if len(world.conns) != 2 {
		t.Fatal("Enter did not dial again")
	}
}

func TestAShellThatCannotStartIsReportedOnTheScreen(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	fake := connect(t, state, world)
	fake.shellErr = errors.New("pty refused")
	fake.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseConnected })
	state.Wake()
	if !strings.Contains(screenText(state, 0), "Could not start a shell: pty refused") || state.sessions[0].tone != toneFail {
		t.Fatalf("screen:\n%s", screenText(state, 0))
	}
}

func TestClosingATabReleasesItsConnectionAndPicksANeighbour(t *testing.T) {
	state, world, fake, shell := liveSession(t)
	state.Click(hitHosts)
	state.Click(hitHostList.At(2))
	connect(t, state, world)
	state.Click(hitHosts)
	state.Click(hitHostList.At(3))
	connect(t, state, world)
	if len(state.sessions) != 3 {
		t.Fatalf("sessions = %d", len(state.sessions))
	}
	ids := []uint32{state.sessions[0].ID, state.sessions[1].ID, state.sessions[2].ID}

	// Closing the first tab, which is not active, keeps the active one.
	state.Click(hitTabCloseList.At(int(ids[0])))
	confirmRunningClose(state)
	if !shell.closed || fake.canceled == 0 {
		t.Fatal("the closed tab's shell and connection were not released")
	}
	if len(state.sessions) != 2 || state.activeSessionID != ids[2] || len(state.tabOptions) != 2 {
		t.Fatalf("sessions=%d active=%d tabs=%d", len(state.sessions), state.activeSessionID, len(state.tabOptions))
	}
	// Closing the active one moves to the tab that took its place.
	state.Click(hitTabCloseList.At(int(ids[2])))
	if state.activeSessionID != ids[1] || state.activeSection != sectionTerminal {
		t.Fatalf("active=%d section=%d", state.activeSessionID, state.activeSection)
	}
	state.Click(hitTabCloseList.At(int(ids[1])))
	if len(state.sessions) != 0 || state.activeSection != sectionHosts || state.activeSessionID != 0 {
		t.Fatalf("closing the last tab left sessions=%d section=%d", len(state.sessions), state.activeSection)
	}
	state.Click(hitTabCloseList.At(999)) // unknown: ignored
}

func TestDigitChordsDriveTheTabs(t *testing.T) {
	state, world, _, _ := liveSession(t)
	state.Click(hitHosts)
	state.Click(hitHostList.At(2))
	connect(t, state, world)
	first, second := state.sessions[0].ID, state.sessions[1].ID
	state.setTabNumbers(true)

	// A tab is a workspace on the tab bar: selecting one has to move the bar,
	// not only the session the keyboard goes to.
	workspaces := state.deck.Workspaces(nil)
	digit := func(text string) gfx.EventResult {
		return state.Shortcut(gfx.KeyEvent{Target: state.activeTerminalFocusHit(), Modifiers: keymap.Primary, Text: text})
	}
	digit("1")
	if state.activeSessionID != first || state.deck.ActiveWorkspace() != workspaces[0].ID {
		t.Fatal("the first digit did not select the first tab")
	}
	digit("2")
	if state.activeSessionID != second || state.deck.ActiveWorkspace() != workspaces[1].ID {
		t.Fatal("the second digit did not select the second tab")
	}
	if result := digit("9"); result.Handled != (keymap.Primary == gfx.ModifierMeta) {
		t.Fatalf("a digit with no tab behind it: handled=%v", result.Handled)
	}
	if state.activeSessionID != second {
		t.Fatal("a missing tab changed the selection")
	}
	state.Shortcut(gfx.KeyEvent{Target: state.activeTerminalFocusHit(), Modifiers: keymap.Primary, Text: "t"})
	if state.modal != modalCommandPalette || !state.commandPalette.connect {
		t.Fatal("new-tab shortcut did not open the connection picker")
	}
	clickCommandPaletteClose(t, state)
	state.Shortcut(gfx.KeyEvent{Target: state.activeTerminalFocusHit(), Modifiers: keymap.Primary, Text: "w"})
	if len(state.sessions) != 1 || state.activeSessionID != first {
		t.Fatalf("close-tab shortcut left sessions=%d active=%d", len(state.sessions), state.activeSessionID)
	}
}

func TestMainScreenClearAfterSubmitWithoutShellIntegration(t *testing.T) {
	state, session, _ := selectionState()
	terminal := session.term
	terminal.shell = &fakeShell{}
	terminal.write([]byte("$ clear\r\n\x1b[H\x1b[2J$ ls\r\nreport.txt\r\n$ "))
	terminal.send([]byte("top"))
	terminal.write([]byte("top"))
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnter})
	terminal.write([]byte("\r\n\x1b[?1h\x1b=\x1b[?25l\x1b[H\x1b[2Jtop - 12:00"))

	terminal.screen.Scroll(3)
	if got := terminal.screen.Text(); got != "$ ls\nreport.txt\n$ top\ntop - 12:00" {
		t.Fatalf("scrolled back to %q", got)
	}
}

func TestMainScreenClearOnCtrlLWithoutShellIntegration(t *testing.T) {
	state, session, _ := selectionState()
	terminal := session.term
	terminal.shell = &fakeShell{}
	terminal.write([]byte("\x1b[H\x1b[2J$ pwd\r\n/home/ops\r\n$ "))
	key(state, 0, gfx.KeyEvent{Text: "l", Modifiers: gfx.ModifierControl})
	terminal.write([]byte("\x1b[H\x1b[2J$ "))

	terminal.screen.Scroll(3)
	if got := terminal.screen.Text(); got != "$ pwd\n/home/ops\n$\n$" {
		t.Fatalf("scrolled back to %q", got)
	}
}

func TestMainScreenClearIgnoresUnsubmittedInput(t *testing.T) {
	terminal := newTerminal(20, 5)
	shell := &fakeShell{}
	terminal.shell = shell
	const clear = "\x1b[H\x1b[2J"
	terminal.write([]byte(clear + "menu"))
	terminal.send([]byte("\r"))
	terminal.write([]byte(clear + "frame one\r\nmore"))
	if !terminal.send([]byte("\x1b[200~one\ntwo\x1b[201~")) {
		t.Fatal("shell refused bracketed paste")
	}
	terminal.write([]byte(clear + "frame two\r\nmore"))
	shell.refuse = true
	if terminal.send([]byte("\r")) {
		t.Fatal("shell accepted Enter")
	}
	terminal.write([]byte(clear))
	if got := terminal.screen.Scrollback(); got != 0 {
		t.Fatalf("unsubmitted input saved %d rows of refresh output", got)
	}
}

func TestMainScreenClearAfterHistoryRecall(t *testing.T) {
	terminal := newTerminal(20, 5)
	terminal.shell = &fakeShell{}
	terminal.write([]byte("\x1b[H\x1b[2Jprevious\r\n$ "))
	terminal.send([]byte("\x1b[A"))
	terminal.write([]byte("top"))
	terminal.send([]byte("\r"))
	terminal.write([]byte("\r\n\x1b[H\x1b[2Jtop display"))
	terminal.screen.Scroll(2)
	if got := terminal.screen.Text(); got != "previous\n$ top\ntop display" {
		t.Fatalf("scrolled back to %q", got)
	}
}

func TestMainScreenClearOnMoshResizeDoesNotDuplicateRows(t *testing.T) {
	terminal := newTerminal(20, 5)
	terminal.shell = &moshShell{}
	server := term.New(20, 5, 0)
	server.Write([]byte("$ echo 1"))
	terminal.write(term.ScreenDiff(nil, server))
	terminal.noteShellInput([]byte("echo 1\r"))
	next := server.Clone()
	next.Write([]byte("\r\n1\r\n$ "))
	terminal.write(term.ScreenDiff(server, next))

	resized := next.Clone()
	resized.Resize(21, 5)
	terminal.screen.Resize(21, 5)
	terminal.write(term.ScreenDiff(next, resized))
	if got := terminal.screen.Scrollback(); got != 0 {
		t.Fatalf("Mosh resize duplicated %d rows in history", got)
	}
}

func TestTheWheelScrollsBackAndTypingReturnsToTheBottom(t *testing.T) {
	state, _, _, shell := liveSession(t)
	var output strings.Builder
	for line := 1; line <= 200; line++ {
		output.WriteString("line ")
		output.WriteString(strings.Repeat("x", line%7))
		output.WriteString("\r\n")
	}
	shell.say(output.String())
	state.Wake()
	t0 := state.sessions[0].term
	if t0.screen.Scrollback() < 100 {
		t.Fatalf("scrollback = %d", t0.screen.Scrollback())
	}

	// A notch of three lines upward reveals older output: negative deltas.
	result := state.Scroll(gfx.ScrollEvent{DeltaY: -3 * state.cellHeight, Precise: true})
	if !result.Handled || !result.Repaint || t0.screen.ViewOffset() != 3 {
		t.Fatalf("scroll up: %+v, offset %d", result, t0.screen.ViewOffset())
	}
	// Sub-line travel accumulates instead of being lost.
	for range 4 {
		state.Scroll(gfx.ScrollEvent{DeltaY: state.cellHeight / 4, Precise: true})
	}
	if t0.screen.ViewOffset() != 2 {
		t.Fatalf("after a line of fractional travel the offset is %d, want 2", t0.screen.ViewOffset())
	}
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnter})
	if t0.screen.ViewOffset() != 0 {
		t.Fatal("typing did not return to the bottom")
	}

	// Shift+PageUp pages through history without touching the program.
	typed := len(shell.typed())
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyPageUp, Modifiers: gfx.ModifierShift})
	_, rows := t0.screen.Size()
	if t0.screen.ViewOffset() != rows-1 || len(shell.typed()) != typed {
		t.Fatalf("Shift+PageUp: offset %d, sent %q", t0.screen.ViewOffset(), shell.typed()[typed:])
	}

	// On the alternate screen the wheel is arrow keys unless the program turned
	// alternate scroll mode off or asked for the mouse itself.
	t0.screen.ScrollToBottom()
	shell.say("\x1b[?1049h")
	state.Wake()
	typed = len(shell.typed())
	state.Scroll(gfx.ScrollEvent{DeltaY: 2 * state.cellHeight, Precise: true})
	if got := shell.typed()[typed:]; got != "\x1b[B\x1b[B" {
		t.Fatalf("wheel on the alternate screen sent %q", got)
	}
	shell.say("\x1b[?1007l")
	state.Wake()
	typed = len(shell.typed())
	state.Scroll(gfx.ScrollEvent{DeltaY: 2 * state.cellHeight, Precise: true})
	if got := shell.typed()[typed:]; got != "" {
		t.Fatalf("wheel with alternate-scroll mode reset sent %q", got)
	}
	// The wheel does not reach the terminal off the terminal page: the host list
	// may take it, but the terminal's view stays where it was.
	state.Click(hitHosts)
	offset, typed := t0.screen.ViewOffset(), len(shell.typed())
	state.Scroll(gfx.ScrollEvent{DeltaY: 100})
	if t0.screen.ViewOffset() != offset || len(shell.typed()) != typed {
		t.Fatal("a wheel over the host list moved or typed into the terminal")
	}
}

func TestTheTerminalHasTheKeyboardWhenItAppears(t *testing.T) {
	state, _, _, _ := liveSession(t)
	canvas, _ := paintedTexts(state)
	hit, ok := hitByID(canvas, terminalHit(state, 0))
	if !ok || hit.Role != gfx.RoleTerminal || !hit.Focusable || canvas.FocusRequest() != terminalHit(state, 0) {
		t.Fatalf("terminal hit = %+v, %v; focus request = %v", hit, ok, canvas.FocusRequest())
	}
	if hit.Label != "Terminal deploy@prod.example.com:22" {
		t.Fatalf("label = %q", hit.Label)
	}
	geometry := state.layout()
	workspace := state.workspacePixelBounds(state.viewport)
	if hit.Bounds != geometry.area || hit.Bounds.X != workspace.X || hit.Bounds.X+hit.Bounds.Width != workspace.X+workspace.Width || hit.Bounds.Y+hit.Bounds.Height != 900 {
		t.Fatalf("the terminal %+v does not fill the window below the bars", hit.Bounds)
	}
	// Window-bar buttons leave the keyboard where it is.
	for _, id := range []gfx.ID{hitHome, hitNewTab, hitGitHub, hitTheme, hitWindowSettings, hitTabCloseList.At(int(state.sessions[0].ID))} {
		bar, ok := hitByID(canvas, id)
		if !ok || bar.Focusable {
			t.Errorf("hit %d = %+v, %v; want a mouse-only button", id, bar, ok)
		}
	}
}

// Naming the pane's containers moved the terminal control under the pane and
// body parts, and opening the find bar adds a sibling above it. The control's
// identity must not move, and a press the window routes by that identity must
// still reach the control's handlers through the page.
func TestTerminalControlKeepsItsIdentityUnderThePanesContainers(t *testing.T) {
	state, _, _, _ := liveSession(t)
	size := gfx.Size{Width: 1000, Height: 700}
	state.Resize(size)
	session := &state.sessions[0]
	paint := func() *gfx.Canvas {
		var canvas gfx.Canvas
		state.Paint(&canvas, size)
		return &canvas
	}
	closed := paint()
	hit, ok := hitByID(closed, terminalTestHit(state, session))
	if !ok {
		t.Fatal("the terminal control has no painted hit with the find bar closed")
	}
	geometry := state.layoutForSession(session.ID)
	state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: hit.ID,
		X: geometry.left + state.cellWidth*1.5, Y: geometry.top + state.cellHeight*0.5, Viewport: size,
	})
	if want := session.term.screen.PointAt(term.Position{Row: 0, Column: 1}); session.term.selection.anchor != want {
		t.Fatalf("the press mapped to %+v, want %+v", session.term.selection.anchor, want)
	}
	openFindForTest(t, state)
	opened := paint()
	if again, ok := hitByID(opened, hit.ID); !ok || again.ID != hit.ID {
		t.Fatal("opening the find bar moved the terminal control")
	}
}

func TestActiveToolRailOmitsConnectionIdentityAndStatus(t *testing.T) {
	state, _, fake, _ := liveSession(t)
	_, texts := paintedTexts(state)
	if contains(texts, "deploy@prod.example.com:22") || contains(texts, "Connected") {
		t.Fatalf("a plain connection repeats itself in the bar: %q", texts)
	}
	fake.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseClosed })
	state.Wake()
	_, texts = paintedTexts(state)
	if contains(texts, "Not connected") {
		t.Fatalf("the active tool rail still contains connection status: %q", texts)
	}
}

var _ = term.New

func TestAnIdleConnectedTerminalAsksForNoFrames(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	fake := connect(t, state, world)

	// While the connection is being made the page asks for the next frame at
	// display cadence. A fixed delay here is waited out after the present, so
	// the rail skips refreshes until the pointer asks for frames of its own.
	canvas, _ := paintedTexts(state)
	if delay, ok := canvas.NextFrame(); !ok || delay != 0 {
		t.Fatalf("a connecting session asks for its next frame after %v, %v; want the next display frame", delay, ok)
	}
	fake.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseConnected })
	state.Wake()
	fake.shell(t).say("$ ")
	state.Wake()

	// Once connected, nothing in the window moves: no spinner, no cursor blink.
	canvas, _ = paintedTexts(state)
	if delay, ok := canvas.NextFrame(); ok {
		t.Fatalf("an idle connected terminal keeps asking for frames (next in %v)", delay)
	}
}

// A connected pane without a shell probe or session journal: neither can
// request an unrelated frame while the test checks for a continuation.
func floodSession(t *testing.T, invalidate func()) (*State, *Session, *fakeShell) {
	t.Helper()
	state := newTestState(t, Options{Invalidate: invalidate})
	_, session := addConnectedTestSession(t, state, 1, "flood", "test")
	shell := &fakeShell{}
	session.term = newTerminal(80, 24)
	session.term.shell, session.term.live = shell, true
	return state, session, shell
}

func TestALargeFloodIsParsedOverSeveralWakes(t *testing.T) {
	var invalidated atomic.Bool
	state, session, shell := floodSession(t, func() { invalidated.Store(true) })
	// No time to spare: a Wake parses one slice and no more, whatever the speed
	// of the machine running the test.
	session.term.pumpBudget = 0
	// The escape sequence starts exactly on a slice boundary, so the parser
	// has to carry its state into the next pump.
	payload := strings.Repeat("a", pumpSlice-1) + "\x1b[31mred\x1b[0m\r\n"
	shell.say(payload)
	invalidated.Store(false)
	state.Wake()
	if session.term.rx == nil || len(session.term.rx) == 0 {
		t.Fatal("the whole flood was parsed in one Wake")
	}
	if !invalidated.Load() {
		t.Fatal("no continuation frame was requested")
	}
	for attempts := 0; len(session.term.rx) > 0 && attempts < 100; attempts++ {
		state.Wake()
	}
	if len(session.term.rx) != 0 {
		t.Fatalf("%d bytes still queued after 100 Wakes", len(session.term.rx))
	}
	if text := session.term.screen.Text(); !strings.Contains(text, "red") {
		t.Fatalf("the split escape sequence did not reach the screen: %q", text)
	}
}

func TestALargeFloodIsParsedInOneWakeWithoutAnInvalidator(t *testing.T) {
	state, session, shell := floodSession(t, nil)
	shell.say(strings.Repeat("x", 2*pumpSlice) + "\r\nend of flood")
	state.Wake()
	if len(session.term.rx) != 0 || !strings.Contains(session.term.screen.Text(), "end of flood") {
		t.Fatalf("incomplete flood without an Invalidator: %d bytes remaining", len(session.term.rx))
	}
}

// oscRGB spells a color the way an OSC 10/11 reply does: sixteen bits a channel,
// each 8-bit value repeated.
func oscRGB(c gfx.Color) string {
	channel := func(v float32) string { return fmt.Sprintf("%02x%02x", uint8(v*255+0.5), uint8(v*255+0.5)) }
	return channel(c.Red) + "/" + channel(c.Green) + "/" + channel(c.Blue)
}

// A program that asks the terminal for its colors with OSC 10 and 11 (Codex,
// Helix, bat and others) picks a light or a dark theme from the answer, so the
// answer has to be the colors the terminal is drawn with now: from the first
// frame, after the appearance changes, and under a chosen color scheme.
func TestTerminalAnswersColorQueriesWithItsLook(t *testing.T) {
	state, _, _, shell := liveSession(t)
	ask := func() string {
		before := len(shell.typed())
		shell.say("\x1b]10;?\x1b\\\x1b]11;?\x1b\\")
		state.Wake()
		return shell.typed()[before:]
	}
	reply := func(foreground, background string) string {
		return "\x1b]10;rgb:" + foreground + "\x1b\\\x1b]11;rgb:" + background + "\x1b\\"
	}
	answers := map[appearance]string{
		appearanceLight: reply(oscRGB(lightPalette.termFG), oscRGB(lightPalette.terminal)),
		appearanceDark:  reply(oscRGB(darkPalette.termFG), oscRGB(darkPalette.terminal)),
	}
	if got, want := ask(), answers[state.appearance]; got != want {
		t.Fatalf("a new session answered %q, want %q", got, want)
	}
	for _, look := range []appearance{appearanceLight, appearanceDark, appearanceLight} {
		state.setAppearance(look)
		if got, want := ask(), answers[look]; got != want {
			t.Fatalf("after switching to appearance %v the terminal answered %q, want %q", look, got, want)
		}
	}
	state.setTerminalScheme("dracula")
	if got, want := ask(), reply("f8f8/f8f8/f2f2", "2828/2a2a/3636"); got != want {
		t.Fatalf("under the Dracula scheme the terminal answered %q, want %q", got, want)
	}
}

// Container logs replay bytes the container's program wrote, including
// terminal queries. The log command is not waiting for an answer, so answering
// would leave the reply in the remote tty's input queue for the shell to run
// once the command exits. Even before the first prompt, the log button
// follows until interrupted. The next submit can then restore answers.
func TestALogCommandDoesNotAnswerQueriesInItsOutput(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session := &state.sessions[0]
	if !state.typeRemoteCommand(session, "docker logs -f --tail 200 c1", true) {
		t.Fatal("the log command was refused")
	}
	before := len(shell.typed())
	shell.say("INFO request\x1b]10;?\x1b\\\x1b]11;?\x1b\\done\r\n")
	state.Wake()
	if got := shell.typed()[before:]; got != "" {
		t.Fatalf("a log stream answered %q", got)
	}
	if text := screenText(state, 0); !strings.Contains(text, "INFO request") || strings.Contains(text, "rgb:") {
		t.Fatalf("screen = %q", text)
	}
	if !state.typed(session, []byte("\r")) {
		t.Fatal("input was refused")
	}
	before = len(shell.typed())
	shell.say("\x1b]11;?\x1b\\")
	state.Wake()
	if got := shell.typed()[before:]; got != "" {
		t.Fatalf("Enter during follow enabled replies: %q", got)
	}
	state.typed(session, []byte("\x03"))
	before = len(shell.typed())
	shell.say("late\x1b]11;?\x1b\\")
	state.Wake()
	if got := shell.typed()[before:]; got != "" {
		t.Fatalf("late output got %q", got)
	}
	state.typed(session, []byte("vim\r"))
	before = len(shell.typed())
	shell.say("\x1b]11;?\x1b\\")
	state.Wake()
	theme := darkPalette
	if state.appearance == appearanceLight {
		theme = lightPalette
	}
	want := "\x1b]11;rgb:" + oscRGB(theme.terminal) + "\x1b\\"
	if got := shell.typed()[before:]; got != want {
		t.Fatalf("after the log view answered %q, want %q", got, want)
	}
}

func TestDockerLogsKeepQueriesOutOfShellInput(t *testing.T) {
	const query = "\x1b]11;?\x07\x1b]10;?\x1b\\"
	for _, tc := range []struct {
		name, command string
		button, plain bool
	}{
		{"typed", "docker logs web", false, false},
		{"podman", "podman logs web", false, false},
		{"nerdctl", "nerdctl logs web", false, false},
		{"containerd namespace", "nerdctl --namespace k8s.io logs -f web", false, false},
		{"sudo", "sudo docker logs web", false, false},
		{"sudo namespace", "sudo nerdctl --namespace=demo logs web", false, false},
		{"cri", "crictl logs web", false, false},
		{"typed follow", "docker logs -f web", false, false},
		{"logs button", "docker logs -f --tail 200 web", true, false},
		{"plain shell", "docker logs web", false, true},
		{"plain follow", "docker logs -f web", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, _, _, shell := liveSession(t)
			session := &state.sessions[0]
			say := func(output string) {
				shell.say(output)
				state.Wake()
			}
			typeKeys := func(keys string) {
				t.Helper()
				if !state.typed(session, []byte(keys)) {
					t.Fatalf("refused %q", keys)
				}
			}
			prompt := "[root@box ~]# "
			start := ""
			if !tc.plain {
				start = folderSyncMarker(session, "C")
				prompt = folderSyncMarker(session, "A") + prompt + folderSyncMarker(session, "B")
				say(start)
			}
			say(prompt)
			if tc.button {
				if !state.typeRemoteCommand(session, tc.command, true) {
					t.Fatal("log command refused")
				}
			} else {
				first, rest, _ := strings.Cut(tc.command, " ")
				typeKeys(first + " ")
				typeKeys(rest)
				say(tc.command)
				typeKeys("\r")
			}
			before := len(shell.typed())
			say("\r\n" + start + "first" + query + "\r\n")
			want := ""
			if strings.Contains(tc.command, "-f") {
				shell.say("queued" + query)
				typeKeys("x")
				typeKeys("\r")
				say("last" + query + "\r\n")
				typeKeys("\x03")
				say("late" + query + "\r\n")
				want = "x\r\x03"
			}
			say(prompt)
			typeKeys("echo next\r")
			if got := shell.typed()[before:]; got != want+"echo next\r" {
				t.Fatalf("shell input after logs = %q", got)
			}
			before = len(shell.typed())
			say(start + query)
			if got := shell.typed()[before:]; !strings.Contains(got, "11;rgb:") || !strings.Contains(got, "10;rgb:") {
				t.Fatalf("next program got %q", got)
			}
		})
	}
}

func TestDockerLogsPlainPromptReturn(t *testing.T) {
	const query = "\x1b]11;?\x07"
	for _, tc := range []struct {
		name, returned string
		button, submit bool
	}{
		{"changed directory", "\r\nuser@box:/new$ ", false, false},
		{"no final newline", "tailuser@box:~$ ", false, false},
		{"custom prompt", "\r\n[15:04:05] project (main) ❯ ", false, true},
		{"button before first prompt", "\r\nuser@box:~$ ", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, _, _, shell := liveSession(t)
			session := &state.sessions[0]
			if tc.button {
				if !state.typeRemoteCommand(session, "docker logs -f web", true) {
					t.Fatal("log command refused")
				}
				state.typed(session, []byte("\x03"))
			} else {
				shell.say("user@box:~$ ")
				state.Wake()
				state.typed(session, []byte("docker logs web\r"))
			}
			before := len(shell.typed())
			shell.say("\r\nlog" + query + tc.returned)
			state.Wake()
			if got := shell.typed()[before:]; got != "" {
				t.Fatalf("log got %q", got)
			}
			if tc.submit {
				state.typed(session, []byte("vim"))
				shell.say("vim")
				state.typed(session, []byte("\r"))
			}
			before = len(shell.typed())
			shell.say(query)
			state.Wake()
			if got := shell.typed()[before:]; !strings.Contains(got, "11;rgb:") {
				t.Fatalf("after prompt return got %q", got)
			}
		})
	}
}

func TestDockerLogsPlainFollowNeedsMoreThanPromptText(t *testing.T) {
	const query = "\x1b]11;?\x07"
	for _, flags := range []string{"-f", "-tf", "-ft", "--follow=true", "-fn20"} {
		t.Run(flags, func(t *testing.T) {
			state, _, _, shell := liveSession(t)
			session := &state.sessions[0]
			say := func(out string) {
				shell.say(out)
				state.Wake()
			}
			say("$ ")
			state.typed(session, []byte("docker logs "+flags+" web\r"))
			say("\r\nfirst\r\n")
			state.typed(session, []byte("\r"))
			before := len(shell.typed())
			say(query + "\r\nuser@box:~$ ")
			say(query + "\r\n$ ")
			say(query)
			if got := shell.typed()[before:]; got != "" {
				t.Fatalf("follow stream got %q", got)
			}

			// The container can also exit without Ctrl+C.
			say("\r\nuser@box:/tmp$ ")
			state.typed(session, []byte("vim"))
			say("vim")
			state.typed(session, []byte("\r"))
			before = len(shell.typed())
			say(query)
			if got := shell.typed()[before:]; !strings.Contains(got, "11;rgb:") {
				t.Fatalf("next program got %q", got)
			}
		})
	}
}

func TestDockerLogsPlainNextSubmit(t *testing.T) {
	const query = "\x1b]10;?\x07"
	for _, tc := range []struct {
		first, next string
		logs        bool
	}{
		{"docker logs web", "docker logs web", true},
		{"docker logs web", "docker logs web | less", false},
		{"docker logs --follow=false web", "vim", false},
		{"docker logs -tf=false web", "echo docker logs web", false},
		{"docker logs -f --follow=false web", "vim", false},
		{"docker logs -nf web", "vim", false},
	} {
		t.Run(tc.first+"/"+tc.next, func(t *testing.T) {
			state, _, _, shell := liveSession(t)
			session := &state.sessions[0]
			shell.say("$ ")
			state.typed(session, []byte(tc.first+"\r"))
			shell.say("\r\nfirst\r\n[15:04:05] project (main) ❯ ")
			state.typed(session, []byte(tc.next))
			shell.say(tc.next)
			state.typed(session, []byte("\r"))
			before := len(shell.typed())
			shell.say("\r\n" + query)
			state.Wake()
			if got := shell.typed()[before:]; strings.Contains(got, "10;rgb:") == tc.logs {
				t.Fatalf("after %q, got %q", tc.next, got)
			}
		})
	}
}

func TestDockerLogsMiddleClickWaitsForEnter(t *testing.T) {
	const command = "docker logs web"
	for _, bracketed := range []bool{false, true} {
		state, session, geometry := selectionState()
		shell := &fakeShell{done: make(chan struct{})}
		session.term.shell = shell
		if bracketed {
			session.term.screen.Write([]byte("\x1b[?2004h"))
		}
		session.term.screen.Write([]byte("$ "))
		state.options.PrimarySelection = func() (string, error) { return command, nil }
		state.options.ClipboardText = state.options.PrimarySelection
		x, y := cellPoint(geometry, 0, 3, state.cellWidth, state.cellHeight)
		state.Pointer(gfx.PointerEvent{
			Kind: gfx.PointerDown, Button: gfx.PointerButtonMiddle,
			Target: terminalTestHit(state, session), X: x, Y: y, Viewport: state.viewport,
		})
		if got := shell.typed(); got != string(term.EncodePaste(command, bracketed)) || session.term.queryRepliesMuted {
			t.Fatalf("paste before Enter (bracketed=%v): input %q, muted %v", bracketed, got, session.term.queryRepliesMuted)
		}
		session.term.screen.Write([]byte(command))
		if !state.typed(session, []byte("\r")) || !session.term.queryRepliesMuted {
			t.Fatalf("submitted logs did not mute replies (bracketed=%v)", bracketed)
		}
	}
}

func TestDockerLogsAfterShellEditing(t *testing.T) {
	const query = "\x1b]11;?\x07\x1b]10;?\x1b\\"
	for _, tc := range []struct {
		name, keys, echo string
		logs             bool
	}{
		{"completion", "docker logs we\t", "docker logs web ", true},
		{"cursor edit", "docker lgs web\x1b[6Do", "docker logs web\x1b[6D", true},
		{"history", "\x1b[A", "docker logs web", true},
		{"other history", "\x1b[A", "echo docker logs web", false},
		{"pipe after cursor", "\x1b[A\x1b[7D", "docker logs web | less\x1b[7D", false},
		{"different line", "\x1b[A", "\r\n$ docker logs web", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, _, _, shell := liveSession(t)
			session := &state.sessions[0]
			start := folderSyncMarker(session, "C")
			prompt := folderSyncMarker(session, "A") + "$ " + folderSyncMarker(session, "B")
			shell.say(start + prompt)
			state.Wake()
			state.typed(session, []byte(tc.keys))
			shell.say(tc.echo)
			state.typed(session, []byte("\r"))
			before := len(shell.typed())
			shell.say(start + query)
			state.Wake()
			if tc.logs {
				shell.say("\r\n" + prompt)
				state.Wake()
				state.typed(session, []byte("echo next\r"))
				if got := shell.typed()[before:]; got != "echo next\r" {
					t.Fatalf("shell input after edited logs = %q", got)
				}
				before = len(shell.typed())
				shell.say(start + query)
				state.Wake()
			}
			if got := shell.typed()[before:]; !strings.Contains(got, "11;rgb:") || !strings.Contains(got, "10;rgb:") {
				t.Fatalf("interactive program got %q", got)
			}
		})
	}
}

func TestDockerLogsTextDoesNotMuteOtherPrograms(t *testing.T) {
	for _, line := range []string{
		"echo docker logs web", "docker logs web | less", "docker logs web; vim", "docker login",
		"sudo echo docker logs web", "sudo podman logs web && vim", "nerdctl --namespace k8s.io exec logs web",
		"nerdctl --namespace logs web", "nerdctl --namespace= logs web", "sudo docker logs", "crictl ps",
	} {
		state, _, _, shell := liveSession(t)
		session := &state.sessions[0]
		shell.say(folderSyncMarker(session, "C") + folderSyncMarker(session, "A") + "$ " + folderSyncMarker(session, "B"))
		state.Wake()
		state.typed(session, []byte(line+"\r"))
		before := len(shell.typed())
		shell.say(folderSyncMarker(session, "C") + "\x1b]11;?\x07")
		state.Wake()
		if got := shell.typed()[before:]; !strings.Contains(got, "11;rgb:") {
			t.Errorf("after %q, got %q", line, got)
		}
	}
}

// The private terminal of the AI provider login answers the same queries, so a
// login program picks its theme from the colors the dialog is painted with.
func TestLoginTerminalAnswersColorQueries(t *testing.T) {
	state, _, _, _ := liveSession(t)
	login := &aiCLILogin{term: newTerminalWithScrollback(90, 16, 200), cancel: func() {}}
	var replies []string
	login.term.screen.SetReply(func(reply []byte) { replies = append(replies, string(reply)) })
	state.ai.login = login
	state.reportTerminalColors(login.term)
	ask := func() string {
		replies = nil
		login.term.screen.Write([]byte("\x1b]11;?\x1b\\"))
		return strings.Join(replies, "")
	}
	state.setAppearance(appearanceLight)
	if got, want := ask(), "\x1b]11;rgb:"+oscRGB(lightPalette.terminal)+"\x1b\\"; got != want {
		t.Fatalf("light: the login terminal answered %q, want %q", got, want)
	}
	state.setAppearance(appearanceDark)
	if got, want := ask(), "\x1b]11;rgb:"+oscRGB(darkPalette.terminal)+"\x1b\\"; got != want {
		t.Fatalf("dark: the login terminal answered %q, want %q", got, want)
	}
}

func TestTerminalEscapeWithOpenSFTPDoesNotCloseSFTP(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session := &state.sessions[0]
	state.showFilesPanel(session)
	if session.files == nil || !state.filesPanelShown() {
		t.Fatal("SFTP panel failed to open")
	}

	shell.input = nil
	result := key(state, 0, gfx.KeyEvent{Key: gfx.KeyEscape})
	if !result.Handled {
		t.Fatal("Escape in terminal was not handled")
	}
	if session.files == nil {
		t.Fatal("Escape in terminal closed the SFTP panel")
	}
	if got := string(shell.input); got != "\x1b" {
		t.Fatalf("shell input = %q, want Escape (\\x1b)", got)
	}

	// Pressing Escape while focused inside the SFTP panel should still close it.
	result = state.Key(gfx.KeyEvent{Key: gfx.KeyEscape, Target: hitSFTPEntryList.At(0)})
	if !result.Handled {
		t.Fatal("Escape inside SFTP panel was not handled")
	}
	if session.files != nil {
		t.Fatal("Escape inside SFTP panel did not close the panel")
	}
}

// The terminal is the only focus that keeps its Escape; away from it the panel
// still closes.
func TestEscapeOutsideThePanelStillClosesIt(t *testing.T) {
	state, _, _, _ := liveSession(t)
	session := &state.sessions[0]
	state.showFilesPanel(session)
	if session.files == nil || !state.filesPanelShown() {
		t.Fatal("SFTP panel failed to open")
	}
	workspace := state.deck.ActiveWorkspace()
	if result := state.Key(gfx.KeyEvent{Key: gfx.KeyEscape, Target: hitTabList.At(int(workspace))}); !result.Handled {
		t.Fatal("Escape outside the panel was not handled")
	}
	if session.files != nil {
		t.Fatal("Escape outside the panel did not close it")
	}
}

// The system's "one screen at a time" wheel setting asks for a screen of what
// the wheel is over. A terminal shows its own rows, not the window's: one notch
// moves most of the visible screen and keeps its edge rows in view, so a reader
// does not lose their place.
func TestTheWheelPageScrollsOneScreenOfTheTerminal(t *testing.T) {
	state, _, _, shell := liveSession(t)
	var output strings.Builder
	for line := 1; line <= 300; line++ {
		output.WriteString("line ")
		output.WriteString(strings.Repeat("x", line%7))
		output.WriteString("\r\n")
	}
	shell.say(output.String())
	state.Wake()
	t0 := state.sessions[0].term
	size := gfx.Size{Width: 1000, Height: 700}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	_, rows := t0.screen.Size()
	if t0.screen.Scrollback() < rows*2 {
		t.Fatalf("scrollback = %d, need two screens of %d", t0.screen.Scrollback(), rows)
	}
	// The platform reports a page as a screen of the window; the terminal moves a
	// screen of its own rows, which is what a user sees in the pane.
	result := state.terminalScroll(&state.sessions[0], gfx.ScrollEvent{DeltaY: -float32(size.Height), Pages: -1, Viewport: size})
	if !result.Handled || !result.Repaint {
		t.Fatalf("page scroll: %+v", result)
	}
	if got := t0.screen.ViewOffset(); got >= rows || got < rows/2 {
		t.Fatalf("one page notch showed offset %d, want most of a screen of %d rows with an overlap", got, rows)
	}
	state.terminalScroll(&state.sessions[0], gfx.ScrollEvent{DeltaY: float32(size.Height), Pages: 1, Viewport: size})
	if got := t0.screen.ViewOffset(); got != 0 {
		t.Fatalf("a page notch down left offset %d, want the bottom", got)
	}
}

// The wheel resizes the terminal's font only while the primary modifier has
// been held since before the wheel started turning. Pressing it while a fast
// wheel is still turning must not turn the rest of that scroll into a zoom,
// which ran the size to the end of its range and saved it (issue #3419): those
// notches keep scrolling, and the next gesture decides again from its own
// first notch. The pause that ends a gesture is the one after which a zooming
// gesture saves.
func TestAModifierHeldAfterTheWheelStartedDoesNotZoom(t *testing.T) {
	options := freshOptions(t)
	options.Keystore = &memKeys{}
	clock := 10 * time.Second
	options.Now = func() time.Duration { return clock }
	state := newTestState(t, options)
	state.sessions = append(state.sessions, Session{ID: 1, term: newTerminal(80, 24)})
	state.activeSessionID = 1
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	session := &state.sessions[0]
	session.term.screen.Write([]byte(strings.Repeat("line\r\n", 300)))
	session.term.screen.ScrollToBottom()
	start := state.terminalFontSize

	// The wheel turns without the modifier, then the modifier goes down mid-gesture.
	state.terminalScroll(session, gfx.ScrollEvent{DeltaY: -120})
	scrolled := session.term.screen.ViewOffset()
	for range 2 {
		clock += 50 * time.Millisecond
		state.terminalScroll(session, gfx.ScrollEvent{Modifiers: keymap.Primary, DeltaY: -120})
	}
	if state.terminalFontSize != start {
		t.Fatalf("a modifier held after the wheel started zoomed to %v, want %v", state.terminalFontSize, start)
	}
	if got := session.term.screen.ViewOffset(); got <= scrolled {
		t.Fatalf("the notches after the modifier went down did not keep scrolling: offset %d then %d", scrolled, got)
	}
	if state.terminalZoomSaveTimer != nil {
		t.Fatal("a scroll that stayed a scroll scheduled a font-size save")
	}

	// Once the wheel has been still, a gesture that starts with the modifier held zooms as before.
	clock += terminalZoomSaveDelay + time.Millisecond
	state.terminalScroll(session, gfx.ScrollEvent{Modifiers: keymap.Primary, DeltaY: -120})
	if state.terminalFontSize != start+1 {
		t.Fatalf("a gesture that began with the modifier zoomed to %v, want %v", state.terminalFontSize, start+1)
	}
	// Within one gesture, letting the modifier go makes it a scroll for good:
	// holding it again before the wheel stops does not resume the zoom.
	clock += 50 * time.Millisecond
	state.terminalScroll(session, gfx.ScrollEvent{DeltaY: -120})
	clock += 50 * time.Millisecond
	state.terminalScroll(session, gfx.ScrollEvent{Modifiers: keymap.Primary, DeltaY: -120})
	if state.terminalFontSize != start+1 {
		t.Fatalf("a modifier held again mid-gesture zoomed to %v, want %v", state.terminalFontSize, start+1)
	}
	state.stopTerminalZoomSave()
}

// A wheel gesture keeps its meaning when its momentum continues into another
// tab or pane: switching tabs while the wheel is still turning and the primary
// modifier is held for the shortcut, or pressed by accident, must scroll there
// rather than resize the font (issue #3839).
func TestAWheelGestureKeepsItsMeaningAcrossTabs(t *testing.T) {
	options := freshOptions(t)
	options.Keystore = &memKeys{}
	clock := 10 * time.Second
	options.Now = func() time.Duration { return clock }
	state := newTestState(t, options)
	state.sessions = append(state.sessions,
		Session{ID: 1, term: newTerminal(80, 24)},
		Session{ID: 2, term: newTerminal(80, 24)},
	)
	state.activeSessionID = 1
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	for index := range state.sessions {
		screen := state.sessions[index].term.screen
		screen.Write([]byte(strings.Repeat("line\r\n", 300)))
		screen.ScrollToBottom()
	}
	first, second := &state.sessions[0], &state.sessions[1]
	start := state.terminalFontSize

	// The wheel starts scrolling the first tab without the modifier.
	state.terminalScroll(first, gfx.ScrollEvent{DeltaY: -120})
	scrolled := second.term.screen.ViewOffset()
	// Before it stops, the user switches to the second tab with the modifier
	// held for the shortcut (or by accident); its momentum notches keep
	// scrolling there instead of starting a zoom gesture.
	clock += 50 * time.Millisecond
	state.activeSessionID = 2
	state.terminalScroll(second, gfx.ScrollEvent{Modifiers: keymap.Primary, DeltaY: -120})
	if state.terminalFontSize != start {
		t.Fatalf("a wheel gesture that moved to another tab zoomed to %v, want %v", state.terminalFontSize, start)
	}
	if got := second.term.screen.ViewOffset(); got <= scrolled {
		t.Fatalf("the notches in the second tab did not keep scrolling: offset %d then %d", scrolled, got)
	}
	if state.terminalZoomSaveTimer != nil {
		t.Fatal("scrolling across tabs scheduled a font-size save")
	}

	// After a pause a new gesture with the modifier held zooms from the second
	// tab too.
	clock += terminalZoomSaveDelay + time.Millisecond
	state.terminalScroll(second, gfx.ScrollEvent{Modifiers: keymap.Primary, DeltaY: -120})
	if state.terminalFontSize != start+1 {
		t.Fatalf("a new gesture in the second tab with the modifier zoomed to %v, want %v", state.terminalFontSize, start+1)
	}
	// While it is still zooming, a modifier-free notch in the first tab makes
	// the gesture a scroll for good, wherever the next notch lands.
	clock += 50 * time.Millisecond
	state.terminalScroll(first, gfx.ScrollEvent{DeltaY: -120})
	clock += 50 * time.Millisecond
	state.terminalScroll(second, gfx.ScrollEvent{Modifiers: keymap.Primary, DeltaY: -120})
	if state.terminalFontSize != start+1 {
		t.Fatalf("a gesture that lost the modifier in another tab zoomed to %v, want %v", state.terminalFontSize, start+1)
	}
	state.stopTerminalZoomSave()
}

// A Wake over several panes parses under one budget: the time a frame can
// spare is the frame's, not each pane's. Without it three panes printing at
// once take three budgets, and every key waits behind all of them.
func TestAWakeOverSeveralPanesParsesUnderOneBudget(t *testing.T) {
	state, first, second := twoLivePanes(t)
	// The cursor position query in the second slice gets a synchronous
	// reply. Spend the frame's budget there, before the next pane starts.
	flood := strings.Repeat("x", pumpSlice) + "\x1b[6n" + strings.Repeat("x", 2*pumpSlice)
	first.say(flood)
	second.say(flood)
	left, right := state.sessions[0].term, state.sessions[1].term
	synctest.Test(t, func(t *testing.T) {
		first.onWrite = func([]byte) { <-time.After(left.pumpBudget) }
		state.Wake()
		first.onWrite = nil
		if len(left.rx) != len(flood)-2*pumpSlice || len(right.rx) != len(flood)-pumpSlice {
			t.Fatalf("parsed %d and %d bytes, want %d and %d", len(flood)-len(left.rx), len(flood)-len(right.rx), 2*pumpSlice, pumpSlice)
		}
		// With a fresh budget and no delay both backlogs should drain.
		state.Wake()
		if len(left.rx) != 0 || len(right.rx) != 0 {
			t.Fatalf("next wake left %d and %d bytes queued", len(left.rx), len(right.rx))
		}
	})
}

// Wheel zoom has its own switch, independent of whether the zoom shortcuts are
// bound: with the switch on (the default) a cleared shortcut no longer stops
// the wheel from zooming; with it off the wheel scrolls and the shortcuts stay
// the only way to zoom.
func TestTerminalWheelZoomHasItsOwnSettingsSwitch(t *testing.T) {
	options := freshOptions(t)
	options.Keystore = &memKeys{}
	clock := 10 * time.Second
	options.Now = func() time.Duration { return clock }
	state := newTestState(t, options)
	state.sessions = append(state.sessions, Session{ID: 1, term: newTerminal(80, 24)})
	state.activeSessionID = 1
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	session := &state.sessions[0]
	session.term.screen.Write([]byte(strings.Repeat("line\r\n", 300)))
	session.term.screen.ScrollToBottom()
	state.shortcuts.unbind(shortcutZoomIn)
	state.shortcuts.unbind(shortcutZoomOut)
	start := state.terminalFontSize
	state.terminalScroll(session, gfx.ScrollEvent{Modifiers: keymap.Primary, DeltaY: -120})
	if state.terminalFontSize != start+1 {
		t.Fatalf("primary+wheel with the switch on zoomed to %v, want %v", state.terminalFontSize, start+1)
	}
	state.stopTerminalZoomSave()

	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	state.Click(hitSettingsTerminalWheelZoom)
	if !state.terminalWheelZoomOff {
		t.Fatal("wheel-zoom click did not turn the wheel gesture off")
	}
	clock += terminalZoomSaveDelay + time.Millisecond
	before := state.terminalFontSize
	state.terminalScroll(session, gfx.ScrollEvent{Modifiers: keymap.Primary, DeltaY: -120})
	if state.terminalFontSize != before {
		t.Fatalf("primary+wheel zoomed to %v with the switch off, want %v", state.terminalFontSize, before)
	}
	if state.terminalZoomSaveTimer != nil {
		t.Fatal("a disabled wheel gesture scheduled a font-size save")
	}
	state.save()
	restored := newTestState(t, options)
	if !restored.terminalWheelZoomOff {
		t.Fatal("wheel-zoom setting did not persist")
	}
}

func TestTerminalReleasesBurstStorageAfterPrompt(t *testing.T) {
	state, session, shell := floodSession(t, nil)
	shell.say(strings.Repeat("x", maxPumpBacklog))
	state.Wake()
	shell.say("\r\nfinal prompt")
	state.Wake()
	term := session.term
	if cap(term.rx) >= maxPumpBacklog || !strings.Contains(term.screen.Text(), "final prompt") {
		t.Fatal("pending burst storage or missing final prompt")
	}
}

func TestInactivePaneTextStaysReadable(t *testing.T) {
	state, _, _, _ := liveSession(t)
	pal := &state.termPal
	check := func(name string, active, inactive gfx.Color) {
		t.Helper()
		if inactive.Alpha < active.Alpha*0.8 || inactive.Alpha >= active.Alpha {
			t.Errorf("%s: inactive alpha %v, want at least 80%% of active %v but still distinct", name, inactive.Alpha, active.Alpha)
		}
		inactive.Alpha = active.Alpha
		if inactive != active {
			t.Errorf("%s: changing pane focus changed the text color", name)
		}
	}
	for name, cell := range map[string]term.Cell{
		"plain": {}, "ANSI": {FG: term.Indexed(1)}, "faint": {Attr: term.Dim},
	} {
		check(name, resolveCell(cell, pal, false).fg, resolveCell(cell, pal, true).fg)
	}
	for _, ink := range []highlight.Color{highlight.Green, highlight.RGB(210, 180, 90)} {
		check("highlight", pal.highlightColor(ink, false), pal.highlightColor(ink, true))
	}
}
