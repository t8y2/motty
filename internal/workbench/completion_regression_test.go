package workbench

import (
	"bytes"
	"path/filepath"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/cmdhistory"
	"motty/internal/sshconn"
	"motty/internal/term"
)

// Keys typed while the shell integration is settling are queued for the shell
// and released at the integrated prompt. Their recording and completion state
// must start at that prompt: the redraw's OSC 133 A resets the recorder, so
// bookkeeping made at the old prompt is lost and the first line after
// connecting has no ghost or list until Enter starts a new one.
func TestCompletionWorksForInputTypedDuringInjection(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session := &state.sessions[0]
	t0 := session.term
	if !state.ActivatePane(session.ID) {
		t.Fatal("the session has no pane")
	}
	const token = "early-typing-token"
	t0.folderToken = token
	t0.screen.SetPromptToken(token)
	t0.commandReporting = false
	t0.folderIntegrationSeen = false
	t0.promptStarted, t0.promptReady, t0.promptDirty = false, false, false
	t0.inputLine = false
	t0.injection = terminalInjection{
		phase:   injectionSuppressing,
		token:   token,
		marker:  sshconn.IntegrationReadyMarker(token),
		echoTag: sshconn.IntegrationEchoTag(token),
		started: state.now(),
	}
	state.history.on = true
	state.history.suggestOff, state.history.inlineOff = false, false
	state.history.ghost = map[string][]cmdhistory.Entry{
		historyKey(session): {{Command: "git status", Count: 2, Used: time.Now()}},
	}
	shell.onWrite = func(p []byte) { shell.say(completionShellEcho(string(p))) }
	shell.say("\r\nuser@host:~$ ")
	state.Wake()

	// The user starts typing before the ready marker: the keys are held behind
	// the activation line and must not touch the old prompt's state yet.
	state.typed(session, []byte("git s"))
	if got := shell.typed(); got != "" {
		t.Fatalf("input reached the shell during the injection: %q", got)
	}
	if t0.promptDirty {
		t.Fatal("queued input dirtied the prompt it has not reached")
	}
	if line, ok := t0.recorder.Line(cmdhistory.TermScreen{Term: t0.screen}); ok || line != "" {
		t.Fatalf("queued input was recorded at the old prompt: %q, %v", line, ok)
	}

	// The activation finishes and the shell redraws its integrated prompt.
	hidden := "echo of the activation\r\n" + "\x1b]133;C;motty=" + token + "\x07"
	prompt := "\r\x1b[2K\x1b]777;motty-input;" + token + ";utf8;\x07" +
		"\x1b]133;A;motty=" + token + "\x07user@host:~$ \x1b]133;B;motty=" + token + "\x07"
	shell.say(hidden + string(sshconn.IntegrationReadyMarker(token)) + prompt)
	state.Wake()
	if got := shell.typed(); got != "git s" {
		t.Fatalf("queued input = %q, want it released at the integrated prompt", got)
	}
	state.Wake() // the shell echoes the released line
	if line, ok := t0.recorder.Line(cmdhistory.TermScreen{Term: t0.screen}); !ok || line != "git s" {
		t.Fatalf("recorder line = %q, %v; want %q, true", line, ok, "git s")
	}
	if !state.completionEligible(session) {
		t.Fatal("the first line typed during injection is not completion-eligible")
	}
	if rest, ok := state.commandGhost(session); !ok || rest != "tatus" {
		t.Fatalf("ghost = %q, %v; want %q, true", rest, ok, "tatus")
	}
	state.openCompletions()
	if list := &state.completion.list; !list.active || len(list.candidates) == 0 {
		t.Fatalf("completion list active=%v candidates=%d", list.active, len(list.candidates))
	}
	state.closeCompletionList()

	// Typing more of the same line keeps the suggestion; no new line is needed.
	state.typed(session, []byte("t"))
	state.Wake()
	if line, ok := t0.recorder.Line(cmdhistory.TermScreen{Term: t0.screen}); !ok || line != "git st" {
		t.Fatalf("recorder line after more typing = %q, %v; want %q, true", line, ok, "git st")
	}
	if rest, ok := state.commandGhost(session); !ok || rest != "atus" {
		t.Fatalf("ghost after more typing = %q, %v; want %q, true", rest, ok, "atus")
	}
}

func TestConsoleInputKeepsWireBytesSeparateFromLogicalInput(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session := &state.sessions[0]
	var observed []byte
	session.term.completionInput = func(input []byte) { observed = append(observed, input...) }
	text := []byte("\x1b[65;30;97;1;0;1000000_tail")
	if !session.term.send(text) || !bytes.Equal(observed, text) || !bytes.HasSuffix(shell.input, text) {
		t.Fatalf("literal input: observed=%q shell=%q", observed, shell.input)
	}
	observed = nil
	epoch := session.term.inputGuard.epoch
	event := gfx.KeyEvent{Key: gfx.KeyEnter, Win32: gfx.Win32Key{VirtualKey: 13, Unicode: 13}}
	wire := term.EncodeWin32Key(event)
	if !state.typedWin32Key(session, wire, term.Win32LogicalKey(event), true) {
		t.Fatal("console input was not sent")
	}
	if !bytes.Equal(observed, []byte("\r")) || !bytes.HasSuffix(shell.input, wire) || session.term.inputGuard.epoch != epoch+1 {
		t.Fatalf("console input: observed=%q shell=%q epoch=%d", observed, shell.input, session.term.inputGuard.epoch)
	}
}

func TestCompletionOnlyConsumesReleasesOfAcceptedKeys(t *testing.T) {
	w := newCompletionWorld(t)
	w.type_("git s")
	w.state.openCompletions()
	if !w.state.completion.list.active {
		t.Fatal("completion list did not open")
	}
	terminal := w.session.term
	terminal.acceptedKeys = map[acceptedKey]struct{}{
		{key: gfx.KeyUp}:   {},
		{key: gfx.KeyDown}: {},
	}
	if _, handled := w.state.completionKey(gfx.KeyEvent{Key: gfx.KeyControlLeft, Release: true}); handled {
		t.Fatal("release of a key sent to the shell was consumed")
	}
	for _, key := range []gfx.Key{gfx.KeyUp, gfx.KeyDown} {
		if _, handled := w.state.completionKey(gfx.KeyEvent{Key: key, Release: true}); !handled {
			t.Fatalf("accepted %v release reached the shell", key)
		}
	}
	if len(terminal.acceptedKeys) != 0 {
		t.Fatal("accepted keys were not cleared")
	}
}

func TestUnrepresentableConsoleInputInvalidatesTheKnownLine(t *testing.T) {
	w := newCompletionWorld(t)
	w.type_("git s")
	w.state.openCompletions()
	w.session.term.inputGuard.active = true
	w.session.term.inputGuard.known = true
	event := gfx.KeyEvent{Win32: gfx.Win32Key{VirtualKey: 'A', Unicode: 0xd83d}}
	wire := term.EncodeWin32Key(event)
	if !w.state.typedWin32Key(w.session, wire, term.Win32LogicalKey(event), true) {
		t.Fatal("console input was not sent")
	}
	if w.session.term.inputGuard.known || !w.session.term.autofill.HasInput() || w.state.completion.list.active || !w.session.term.promptDirty {
		t.Fatalf("unknown input left stale state: guard=%v autofill=%v completion=%v promptDirty=%v", w.session.term.inputGuard.known, w.session.term.autofill.HasInput(), w.state.completion.list.active, w.session.term.promptDirty)
	}
	if !bytes.HasSuffix(w.shell.input, wire) {
		t.Fatalf("shell did not receive the console record: %q", w.shell.input)
	}
}

func TestCompletionRegressionSensitiveLineHasNoStaticSuggestions(t *testing.T) {
	w := newCompletionWorld(t)
	w.type_("git -c access_key=abc --ver")
	w.state.openCompletions()
	if w.state.completion.list.active {
		t.Fatalf("recognized sensitive command still opens list: %+v", w.state.completion.list.candidates)
	}
	if rest, ok := w.state.commandGhost(w.session); ok {
		t.Fatalf("recognized sensitive command still has ghost: %q", rest)
	}
}

func TestCompletionRegressionDeletedHistoryDisappearsFromCompletion(t *testing.T) {
	w := newCompletionWorld(t)
	s := w.state
	s.history.on = true
	key := historyKey(w.session)
	command := "customcmd private-argument"
	store := s.historyStore()
	if err := store.Record(key, command, time.Now()); err != nil {
		t.Fatal(err)
	}
	entries, err := store.List(key)
	if err != nil {
		t.Fatal(err)
	}
	s.history.ghost = map[string][]cmdhistory.Entry{key: entries}
	s.openHistory(w.session)
	s.deleteHistorySelection()
	s.closeHistoryPicker()
	entries, err = store.List(key)
	if err != nil || len(entries) != 0 {
		t.Fatalf("disk history not deleted: %v %v", entries, err)
	}
	if got, _ := s.completionCandidates(w.session, "customcmd "); len(got) > 0 {
		t.Fatalf("deleted history remains suggested: %+v", got)
	}
}

func TestCompletionRegressionNewHistoryIsAvailableToCompletion(t *testing.T) {
	w := newCompletionWorld(t)
	s := w.state
	s.history.on = true
	key := historyKey(w.session)
	s.history.ghost = map[string][]cmdhistory.Entry{key: nil}
	s.rememberCommand(w.session.ID, "customcmd fresh")
	if got, _ := s.completionCandidates(w.session, "customcmd "); len(got) == 0 {
		t.Fatal("newly remembered command missing from cached completion")
	}
}

func TestCompletionRegressionClearInvalidatesOtherWindowCompletion(t *testing.T) {
	a := newCompletionWorld(t)
	b := newCompletionWorld(t)
	group := NewGroup()
	a.state.options.Group = group
	b.state.options.Group = group
	group.join(a.state)
	group.join(b.state)
	path := filepath.Join(t.TempDir(), "shared-history.db")
	a.state.options.HistoryPath = path
	b.state.options.HistoryPath = path
	a.state.history.on = true
	b.state.history.on = true
	key := historyKey(b.session)
	command := "customcmd old"
	store := a.state.historyStore()
	if err := store.Record(key, command, time.Now()); err != nil {
		t.Fatal(err)
	}
	entries, err := store.List(key)
	if err != nil {
		t.Fatal(err)
	}
	b.state.history.ghost = map[string][]cmdhistory.Entry{key: entries}
	a.state.askClearHistory()
	if msg := a.state.form.run(a.state, &a.state.form); msg != "" {
		t.Fatal(msg)
	}
	select {
	case <-a.state.history.clear.done:
		if err := a.state.history.clear.err; err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("clear timeout")
	}
	a.state.adoptHistoryClear()
	if got, _ := b.state.completionCandidates(b.session, "customcmd "); len(got) > 0 {
		t.Fatalf("other window still suggests cleared history: %+v", got)
	}
}

func TestCompletionRegressionClearCompletionWakesAnIdleWindow(t *testing.T) {
	w := newCompletionWorld(t)
	s := w.state
	s.historyStore()
	completedWake := make(chan struct{}, 1)
	s.options.Invalidate = func() {
		job := s.history.clear
		if job == nil {
			return
		}
		select {
		case <-job.done:
			select {
			case completedWake <- struct{}{}:
			default:
			}
		default:
		}
	}
	s.askClearHistory()
	if msg := s.form.run(s, &s.form); msg != "" {
		t.Fatal(msg)
	}
	select {
	case <-completedWake:
	case <-time.After(3 * time.Second):
		t.Fatal("background clear did not wake the idle window")
	}
	s.adoptHistoryClear()
	if s.status != s.messages.History.StatusCleared {
		t.Fatal("completion was not adopted")
	}

	s.history.clear = nil
}

// seedGhost makes command a remembered line of the session's host, the source
// of the inline suggestion.
func seedGhost(w *completionWorld, command string) {
	w.state.history.on = true
	w.state.history.ghost = map[string][]cmdhistory.Entry{
		historyKey(w.session): {{Command: command, Count: 1, Used: time.Now()}},
	}
}

func TestCompletionRegressionStaleGhostDrainsBeforeAccepting(t *testing.T) {
	w := newCompletionWorld(t)
	seedGhost(w, "git status")
	w.type_("git statu")
	if rest, ok := w.state.commandGhost(w.session); !ok || rest != "s" {
		t.Fatalf("no expected ghost: %q %v", rest, ok)
	}
	before := w.shell.typed()
	w.shell.say("\x1b]133;C;motty=" + w.session.term.folderToken + "\x07")
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyRight, Target: terminalHit(w.state, 0)})
	if got := w.shell.typed(); got != before {
		t.Fatalf("stale suffix reached running program: %q", got[len(before):])
	}
}

func TestCompletionRepeatedEnterDoesNotExecuteWhileListIsOpen(t *testing.T) {
	w := newCompletionWorld(t)
	w.type_("git s")
	w.state.openCompletions()
	before := w.shell.typed()
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Repeat: true, Target: terminalHit(w.state, 0)})
	if got := w.shell.typed(); got != before {
		t.Fatalf("repeated Enter sent %q", got[len(before):])
	}
}

func TestCompletionListRetiresWhenIMECompositionBegins(t *testing.T) {
	w := newCompletionWorld(t)
	w.type_("git s")
	w.state.openCompletions()
	w.session.term.preedit.Composing = true
	w.state.completionKey(gfx.KeyEvent{Key: gfx.KeyDown})
	if w.state.completion.list.active {
		t.Fatal("list retained navigation while IME was composing")
	}
}

func TestCompletionWaitsForAcceptedTextToEcho(t *testing.T) {
	w := newCompletionWorld(t)
	seedGhost(w, "git status")
	w.type_("git statu")
	w.shell.onWrite = nil
	before := w.shell.typed()
	if !w.state.acceptGhost(w.session, false) {
		t.Fatal("first suggestion was absent")
	}
	w.state.acceptGhost(w.session, false)
	if got := w.shell.typed(); got != before+"s" {
		t.Fatalf("unacknowledged suffix was sent twice: %q", got[len(before):])
	}
	w.state.openCompletions()
	if w.state.completion.list.active {
		t.Fatal("list reopened on the unacknowledged screen")
	}
	w.shell.say("s")
	w.state.Wake()
	w.state.openCompletions()
	if w.state.completion.list.active {
		t.Fatal("complete command retained a stale suggestion")
	}
}

// Navigating shell history with Up/Down arrows (or Ctrl+P/Ctrl+N) echoes
// recalled commands like `clear` or `ls` onto the prompt. The automatic
// completion list must not pop up on that recalled echo and hijack subsequent
// Up arrows to select directory/command candidates (#1317).
func TestCompletionAutoListDoesNotHijackHistoryNavigation(t *testing.T) {
	w, _ := newPathWorld(t)
	w.state.history.on = true
	w.state.history.ghost = map[string][]cmdhistory.Entry{
		historyKey(w.session): {
			{Command: "clear"},
			{Command: "clear && ls"},
			{Command: "ls"},
			{Command: "cd docs/"},
		},
	}

	// Pre-populate the path cache so `ls` has immediate directory candidates
	// (`docs/`, `notes.txt`), just like after running commands in a directory.
	w.type_("ls")
	waitCompletionList(t, w)
	w.type_("\r")
	w.shell.say("\x1b[2J\x1b[H")
	inputGuardPrompt(w.state, w.session, w.shell, "utf8", "")

	// Simulate a shell whose Up/Down arrows cycle through command history.
	history := []string{"cd docs/", "ls", "clear"}
	pos := len(history)
	w.shell.onWrite = func(p []byte) {
		switch string(p) {
		case "\x1b[A", "\x10": // Up arrow or Ctrl+P
			if pos > 0 {
				pos--
				w.shell.say("\r\x1b[K$ " + folderSyncMarker(w.session, "B") + history[pos])
			}
		case "\x1b[B", "\x0e": // Down arrow or Ctrl+N
			if pos < len(history)-1 {
				pos++
				w.shell.say("\r\x1b[K$ " + folderSyncMarker(w.session, "B") + history[pos])
			}
		default:
			w.shell.say(string(p))
		}
	}

	target := terminalHit(w.state, 0)

	// 1st Up: recalls `clear`
	w.tick()
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyUp, Target: target})
	w.state.Wake()
	if pos != 2 {
		t.Fatalf("1st Up did not reach shell history: pos=%d", pos)
	}
	if w.state.completion.list.active {
		t.Fatalf("automatic list opened on recalled `clear`: %+v", listTexts(w))
	}

	// 2nd Up: recalls `ls` (a bare path command with cached directory entries)
	w.tick()
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyUp, Target: target})
	w.state.Wake()
	if pos != 1 {
		t.Fatalf("2nd Up was hijacked instead of reaching shell history: pos=%d", pos)
	}
	if w.state.completion.list.active {
		t.Fatalf("automatic list opened on recalled `ls`: %+v", listTexts(w))
	}

	// 3rd Up: recalls `cd docs/` rather than focusing a directory option in a popup
	w.tick()
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyUp, Target: target})
	w.state.Wake()
	if pos != 0 {
		t.Fatalf("3rd Up was hijacked instead of reaching shell history: pos=%d", pos)
	}
	if w.state.completion.list.active {
		t.Fatalf("automatic list opened on recalled `cd docs/`: %+v", listTexts(w))
	}

	// Down arrow navigates forward to `ls` without opening the automatic list.
	w.tick()
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyDown, Target: target})
	w.state.Wake()
	if pos != 1 {
		t.Fatalf("Down did not reach shell history: pos=%d", pos)
	}
	if w.state.completion.list.active {
		t.Fatalf("automatic list opened on Down to `ls`: %+v", listTexts(w))
	}

	// Ctrl+P also navigates history without opening the automatic list.
	w.tick()
	w.state.typed(w.session, []byte{0x10})
	w.state.Wake()
	if pos != 0 || w.state.completion.list.active {
		t.Fatalf("Ctrl+P history navigation failed: pos=%d active=%v", pos, w.state.completion.list.active)
	}

	// Returning to `ls` still allows opening completions explicitly with the
	// shortcut, and typing a space resumes automatic path completion.
	w.tick()
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyDown, Target: target})
	w.state.Wake()
	if pos != 1 || w.state.completion.list.active {
		t.Fatalf("Down back to `ls` failed: pos=%d active=%v", pos, w.state.completion.list.active)
	}
	w.state.openCompletions()
	if !w.state.completion.list.active || w.state.completion.list.auto {
		t.Fatalf("explicit completion after history recall failed: active=%v auto=%v", w.state.completion.list.active, w.state.completion.list.auto)
	}
	w.state.closeCompletionList()

	w.type_(" ")
	waitCompletionList(t, w)
	if !w.state.completion.list.auto {
		t.Fatal("typing after history recall did not resume automatic completion")
	}

	// Tab takes the automatic path list's first row and keeps the list, so the
	// shell never receives the key for its own expansion (#2155).
	list := &w.state.completion.list
	if !list.active || len(list.candidates) == 0 {
		t.Fatalf("no automatic path list: %+v", listTexts(w))
	}
	insert := list.candidates[0].Insert
	before := w.shell.typed()
	w.tick()
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: target})
	w.state.Wake()
	if got, want := w.shell.typed(), before+insert; got != want {
		t.Fatalf("Tab typed %q, want %q", got, want)
	}
	if !list.active {
		t.Fatal("Tab closed the automatic path list")
	}
}

// A broadcast keystroke reaches every pane, so one Enter ends the line in every
// session: each must keep its own hold, or the last pane to run overwrites the
// hold the active pane needs and its echo reopens the list.
func TestBroadcastInputKeepsEachSessionsAutoHold(t *testing.T) {
	state := &State{}
	first := &Session{ID: 1, term: &terminal{}}
	second := &Session{ID: 2, term: &terminal{}}
	state.attachCompletion(first)
	state.attachCompletion(second)

	first.term.completionInput([]byte("\r"))
	second.term.completionInput([]byte("\r"))
	if !state.completion.autoHold.holds(first.ID) || !state.completion.autoHold.holds(second.ID) {
		t.Fatalf("auto holds = %v, want both sessions held", state.completion.autoHold)
	}

	// Typing in one session ends only that session's hold.
	first.term.completionInput([]byte("l"))
	if state.completion.autoHold.holds(first.ID) || !state.completion.autoHold.holds(second.ID) {
		t.Fatalf("auto holds = %v, want only the second session held", state.completion.autoHold)
	}
}

func TestCompletionPageUpClampsToFirstRow(t *testing.T) {
	t.Run("automatic list", func(t *testing.T) {
		w, _ := newPathWorld(t)
		w.type_("ls ")
		waitCompletionList(t, w)
		list := &w.state.completion.list
		if !list.auto || list.selected != -1 || len(list.candidates) < 2 {
			t.Fatalf("unexpected auto list state: auto=%v selected=%d candidates=%d", list.auto, list.selected, len(list.candidates))
		}
		target := terminalHit(w.state, 0)
		w.state.Key(gfx.KeyEvent{Key: gfx.KeyDown, Target: target})
		w.state.Key(gfx.KeyEvent{Key: gfx.KeyDown, Target: target})
		if list.selected != 1 {
			t.Fatalf("selected after two Downs = %d, want 1", list.selected)
		}
		for range 2 {
			w.state.Key(gfx.KeyEvent{Key: gfx.KeyPageUp, Target: target})
			if list.selected != 0 || list.top != 0 {
				t.Fatalf("after PageUp: selected=%d top=%d, want 0, 0", list.selected, list.top)
			}
		}
		wantInsert := list.candidates[0].Insert
		before := w.shell.typed()
		w.state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: target})
		if list.active {
			t.Fatal("completion list stayed open after Enter")
		}
		if got := w.shell.typed()[len(before):]; got != wantInsert {
			t.Fatalf("Enter after PageUp sent %q, want candidate %q (must not submit line to shell)", got, wantInsert)
		}
	})

	t.Run("manual multi-page list", func(t *testing.T) {
		w := newCompletionWorld(t)
		w.type_("git ")
		w.state.openCompletions()
		list := &w.state.completion.list
		if !list.active || list.auto || len(list.candidates) <= completionRows {
			t.Fatalf("unexpected manual list state: active=%v auto=%v candidates=%d", list.active, list.auto, len(list.candidates))
		}
		target := terminalHit(w.state, 0)
		w.state.Key(gfx.KeyEvent{Key: gfx.KeyPageUp, Target: target})
		if list.selected != 0 || list.top != 0 {
			t.Fatalf("PageUp at row 0: selected=%d top=%d, want 0, 0", list.selected, list.top)
		}
		for range 3 {
			w.state.Key(gfx.KeyEvent{Key: gfx.KeyDown, Target: target})
		}
		if list.selected != 3 {
			t.Fatalf("selected after three Downs = %d, want 3", list.selected)
		}
		w.state.Key(gfx.KeyEvent{Key: gfx.KeyPageUp, Target: target})
		if list.selected != 0 || list.top != 0 {
			t.Fatalf("PageUp from row 3: selected=%d top=%d, want 0, 0", list.selected, list.top)
		}
		w.state.Key(gfx.KeyEvent{Key: gfx.KeyPageDown, Target: target})
		if list.selected != completionRows {
			t.Fatalf("selected after PageDown = %d, want %d", list.selected, completionRows)
		}
		w.state.Key(gfx.KeyEvent{Key: gfx.KeyPageUp, Target: target})
		if list.selected != 0 || list.top != 0 {
			t.Fatalf("PageUp from second page: selected=%d top=%d, want 0, 0", list.selected, list.top)
		}
		wantInsert := list.candidates[0].Insert
		before := w.shell.typed()
		w.state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: target})
		if got := w.shell.typed()[len(before):]; got != wantInsert {
			t.Fatalf("Enter after PageUp sent %q, want %q", got, wantInsert)
		}
	})
}

func TestCompletionListWorksAfterAltScreenPagerQuit(t *testing.T) {
	t.Run("integrated shell", func(t *testing.T) {
		w := newCompletionWorld(t)
		w.state.history.inlineOff = true // automatic-list mode
		token := w.session.term.folderToken

		// Run git log and enter an alternate-screen pager (less).
		w.type_("git log\r")
		w.shell.say("\x1b]133;C;motty=" + token + "\x07")
		w.shell.say("\x1b[?1049hcommit abcdef\r\n:")
		w.state.Wake()

		// Quit the pager with 'q' (no Enter), exit alternate screen, and return to prompt.
		w.shell.onWrite = nil // less does not echo 'q'
		w.type_("q")
		w.shell.say("\x1b[?1049l")
		w.shell.say("\x1b]133;D;0;motty=" + token + "\x07")
		w.shell.say("\x1b]133;A;motty=" + token + "\x07user@host:~/repo$ \x1b]133;B;motty=" + token + "\x07")
		w.state.Wake()

		// Immediately start typing the next command (even within the 40ms quiet window).
		w.shell.onWrite = func(p []byte) { w.shell.say(completionShellEcho(string(p))) }
		w.clock += 5 * time.Millisecond
		w.state.typed(w.session, []byte("git s"))
		w.state.Wake()
		waitCompletionList(t, w)
	})

	t.Run("integrated shell non-alt-screen pager", func(t *testing.T) {
		w := newCompletionWorld(t)
		w.state.history.inlineOff = true // automatic-list mode
		token := w.session.term.folderToken

		// Pager (such as less -FRX) stays on the primary screen and waits at ':'.
		w.type_("git log\r")
		w.shell.say("\x1b]133;C;motty=" + token + "\x07")
		w.shell.say("commit abcdef\r\n:")
		w.state.Wake()

		// Quit with 'q' (no Enter) after the quiet window so recorder arms on ':'.
		w.shell.onWrite = nil
		w.type_("q")
		w.shell.say("\r\n\x1b]133;D;0;motty=" + token + "\x07")
		w.shell.say("\x1b]133;A;motty=" + token + "\x07user@host:~/repo$ \x1b]133;B;motty=" + token + "\x07")
		w.state.Wake()

		w.shell.onWrite = func(p []byte) { w.shell.say(completionShellEcho(string(p))) }
		w.type_("git s")
		waitCompletionList(t, w)
	})

	t.Run("plain unintegrated shell", func(t *testing.T) {
		w := newPlainCompletionWorld(t)
		w.state.history.inlineOff = true // automatic-list mode

		w.type_("git log\r")
		w.shell.say("\x1b[?1049hcommit abcdef\r\n:")
		w.state.Wake()

		w.shell.onWrite = nil
		w.type_("q")
		w.shell.say("\x1b[?1049l\r\ntester@openwrt:~$ ")
		w.state.Wake()

		w.shell.onWrite = func(p []byte) { w.shell.say(completionShellEcho(string(p))) }
		w.type_("git s")
		waitCompletionList(t, w)
	})
}
