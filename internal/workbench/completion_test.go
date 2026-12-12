package workbench

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/cmdhistory"
	"motty/internal/completion"
	"motty/internal/i18n"
	"motty/internal/term"
)

// completionWorld is a live SSH terminal with shell integration: the prompt
// carries the OSC 133 markers the recorder needs, the shell echoes typing, and
// the clock moves so the recorder's quiet window passes.
type completionWorld struct {
	state   *State
	shell   *fakeShell
	conn    *fakeConn
	session *Session
	clock   time.Duration
}

func newCompletionWorld(t *testing.T) *completionWorld {
	t.Helper()
	return newCompletionWorldWith(t, true)
}

// newPlainCompletionWorld is a live SSH terminal whose shell never reported
// shell integration: a shell the client cannot install its startup hooks into,
// such as the BusyBox ash of OpenWrt (#1157).
func newPlainCompletionWorld(t *testing.T) *completionWorld {
	t.Helper()
	return newCompletionWorldWith(t, false)
}

func newCompletionWorldWith(t *testing.T, integrated bool) *completionWorld {
	t.Helper()
	state, _, conn, shell := liveSession(t)
	w := &completionWorld{state: state, shell: shell, conn: conn, clock: time.Second}
	state.options.Now = func() time.Duration { return w.clock }
	// The world starts in inline mode, where the ghost is the offer. Tests of
	// the automatic list set the list mode themselves.
	state.history.suggestOff, state.history.inlineOff = false, false
	state.history.tabCycle = true
	shell.onWrite = func(p []byte) {
		shell.say(completionShellEcho(string(p)))
	}
	session := &state.sessions[0]
	if !state.ActivatePane(session.ID) {
		t.Fatal("the session has no pane")
	}
	if integrated {
		inputGuardPrompt(state, session, shell, "utf8", "")
	} else {
		shell.say("\r\ntester@openwrt:~$ ")
		state.Wake()
	}
	waitFor(t, state, func() bool { return !state.completion.catalogLoading })
	catalog, err := completion.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	state.completion.catalog = catalog
	w.session = &state.sessions[0]
	return w
}

// completionShellEcho is what a shell shows for the keys it accepts: an erase
// key removes the character before the cursor, as readline and zle do, and
// Enter starts a new row.
func completionShellEcho(text string) string {
	var out strings.Builder
	for _, r := range text {
		switch r {
		case '\x7f', '\b':
			out.WriteString("\b \b")
		case '\r':
			out.WriteString("\r\n")
		default:
			out.WriteRune(r)
		}
	}
	return out.String()
}

// tick passes the recorder's quiet window, as typing after a prompt does.
func (w *completionWorld) tick() { w.clock += 100 * time.Millisecond }

func (w *completionWorld) type_(keys string) {
	w.tick()
	w.state.typed(w.session, []byte(keys))
	w.state.Wake()
}

func (w *completionWorld) line(t *testing.T) string {
	t.Helper()
	line, ok := w.session.term.recorder.Line(cmdhistory.TermScreen{Term: w.session.term.screen})
	if !ok {
		t.Fatal("the recorder cannot confirm the line")
	}
	return line
}

// enterNestedShell plays the integrated login shell handing the terminal to a
// child that does not run the startup hooks (sudo, su, a nested ssh): the OSC
// 133 markers stop and only the child's screen prompt remains (#783).
func (w *completionWorld) enterNestedShell(prompt string) {
	w.type_("sudo -i\r")
	w.shell.say("\r\n" + prompt)
	w.state.Wake()
}

func TestTheShortcutStillOpensTheListInANestedShell(t *testing.T) {
	w := newCompletionWorld(t)
	w.enterNestedShell("root@host:~# ")
	w.type_("git s")
	if !w.state.completionEligible(w.session) {
		t.Fatal("the nested shell's line is not eligible")
	}
	w.state.openCompletions()
	list := &w.state.completion.list
	if !list.active || len(list.candidates) == 0 || list.candidates[0].Text != "stage" {
		t.Fatalf("list active=%v candidates=%v", list.active, list.candidates)
	}
}

func TestTheListStillOpensWhileTypingInANestedShell(t *testing.T) {
	w := newCompletionWorld(t)
	w.state.history.inlineOff = true // automatic-list mode
	w.enterNestedShell("root@host:~# ")
	w.type_("git s")
	waitCompletionList(t, w)
}

// su, sudo -i and ssh ask for a password before the child shell starts, so the
// child's prompt sits directly below the question. That row is not part of the
// new prompt and must not hide it (#799).
func TestTheListOpensInANestedShellEnteredThroughAPasswordPrompt(t *testing.T) {
	w := newCompletionWorld(t)
	w.state.history.inlineOff = true // automatic-list mode
	w.type_("su - root\r")
	w.shell.say("密码： ")
	w.shell.say("\r\n[root@host ~]# ")
	w.state.Wake()
	w.type_("git s")
	waitCompletionList(t, w)
}

// Accepting in a nested shell still revalidates the line and types only the
// suffix: the input guard is unavailable there, but the recorder's proof is not.
func TestNestedShellAcceptanceTypesOnlyTheSuffix(t *testing.T) {
	w := newCompletionWorld(t)
	w.enterNestedShell("root@host:~# ")
	w.type_("git s")
	w.state.openCompletions()
	list := &w.state.completion.list
	if !list.active || list.candidates[0].Insert != "tage" {
		t.Fatalf("list active=%v candidates=%v", list.active, list.candidates)
	}
	before := w.shell.typed()
	w.state.Click(hitCompletionList.At(0))
	if got := w.shell.typed(); got != before+"tage" {
		t.Fatalf("typed %q, want %q", got, before+"tage")
	}
}

// The ghost rests on the same prompt proof as the list: a child shell keeps it,
// a REPL does not.
func TestTheGhostFollowsTheNestedShellsPrompt(t *testing.T) {
	w := newCompletionWorld(t)
	w.state.history.on = true
	w.state.history.ghost = map[string][]cmdhistory.Entry{
		historyKey(w.session): {{Command: "git status"}},
	}
	w.enterNestedShell("root@host:~# ")
	w.type_("git s")
	if rest, ok := w.state.commandGhost(w.session); !ok || rest != "tatus" {
		t.Fatalf("the nested shell's ghost = %q, %v", rest, ok)
	}

	w = newCompletionWorld(t)
	w.state.history.on = true
	w.state.history.ghost = map[string][]cmdhistory.Entry{
		historyKey(w.session): {{Command: "git status"}},
	}
	w.enterNestedShell(">>> ")
	w.type_("git s")
	if rest, ok := w.state.commandGhost(w.session); ok {
		t.Fatalf("the REPL's ghost offered %q", rest)
	}
}

// A dismissal belongs to the line it happened on. In a nested shell no prompt
// marker ends that line, so the key that submits it must.
func TestANestedShellDismissalEndsWithTheLine(t *testing.T) {
	w := newCompletionWorld(t)
	w.state.history.inlineOff = true
	w.enterNestedShell("root@host:~# ")
	w.type_("git s")
	waitCompletionList(t, w)
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyEscape, Target: terminalHit(w.state, 0)})
	if w.state.completion.list.active {
		t.Fatal("Escape left the list open")
	}
	w.type_("\r")
	w.shell.say("\r\nroot@host:~# ")
	w.state.Wake()
	w.type_("git s")
	waitCompletionList(t, w)
}

// A child shell does not report its directory, so the parent's last report
// must not supply paths the child cannot see. Commands are still offered.
func TestANestedShellOffersNoPaths(t *testing.T) {
	w, _ := newPathWorld(t)
	w.enterNestedShell("root@host:~# ")
	w.type_("cd ")
	for index := 0; index < 20; index++ {
		w.state.Wake()
		time.Sleep(time.Millisecond)
	}
	for _, candidate := range w.state.completion.list.candidates {
		if candidate.Kind == completion.KindPath {
			t.Fatalf("the nested shell offered the parent's path %q", candidate.Text)
		}
	}
}

func TestAProgramPromptOpensNeitherTheListNorTheGhost(t *testing.T) {
	w := newCompletionWorld(t)
	w.enterNestedShell(">>> ")
	w.type_("git statu")
	if w.state.completionEligible(w.session) {
		t.Fatal("a REPL prompt was taken for a shell prompt")
	}
	w.state.openCompletions()
	if w.state.completion.list.active {
		t.Fatal("the list opened at a REPL prompt")
	}
	if rest, ok := w.state.commandGhost(w.session); ok {
		t.Fatalf("the ghost offered %q at a REPL prompt", rest)
	}
}

// A shell the client could never integrate — OpenWrt's BusyBox ash, a dash, a
// shell behind an unrecognized server — still draws a prompt the recorder can
// prove. The list follows the same proof as the inline suggestion (#1157).
func TestTheListOpensWithoutShellIntegration(t *testing.T) {
	w := newPlainCompletionWorld(t)
	w.state.history.inlineOff = true // automatic-list mode
	w.type_("git s")
	waitCompletionList(t, w)
	if !w.state.completion.list.auto {
		t.Fatal("the unintegrated shell did not open the automatic list")
	}
	if got := strings.Join(listTexts(w), ","); !strings.Contains(got, "stage") {
		t.Fatalf("the unintegrated shell's list = %q, want git stage", got)
	}
}

func TestTheShortcutOpensTheListWithoutShellIntegration(t *testing.T) {
	w := newPlainCompletionWorld(t)
	w.type_("git s")
	if !w.state.completionEligible(w.session) {
		t.Fatal("the unintegrated shell's screen line is not eligible")
	}
	w.state.openCompletions()
	list := &w.state.completion.list
	if !list.active || len(list.candidates) == 0 || list.candidates[0].Text != "stage" {
		t.Fatalf("list active=%v candidates=%v", list.active, list.candidates)
	}
}

// The ghost and the list must agree on a shell without markers, which is the
// inconsistency issue #1157 reports.
func TestTheGhostAndTheListAgreeWithoutShellIntegration(t *testing.T) {
	w := newPlainCompletionWorld(t)
	w.state.history.on = true
	w.state.history.ghost = map[string][]cmdhistory.Entry{
		historyKey(w.session): {{Command: "git status"}},
	}
	w.type_("git s")
	if rest, ok := w.state.commandGhost(w.session); !ok || rest != "tatus" {
		t.Fatalf("the unintegrated shell's ghost = %q, %v", rest, ok)
	}
	w.state.history.inlineOff = true
	w.state.openCompletions()
	if !w.state.completion.list.active {
		t.Fatal("the list refused a line the ghost accepted")
	}
}

func TestAProgramPromptStillRefusesWithoutShellIntegration(t *testing.T) {
	w := newPlainCompletionWorld(t)
	w.shell.say("\r\n>>> ")
	w.state.Wake()
	w.type_("git statu")
	if w.state.completionEligible(w.session) {
		t.Fatal("a REPL prompt was taken for a shell prompt")
	}
	w.state.openCompletions()
	if w.state.completion.list.active {
		t.Fatal("the list opened at a REPL prompt")
	}
	if rest, ok := w.state.commandGhost(w.session); ok {
		t.Fatalf("the ghost offered %q at a REPL prompt", rest)
	}
}

// An integrated shell whose theme uses a bare ">" prompt (such as Powerlevel10k
// in ASCII mode) still has authoritative OSC 133;A/B ownership, so automatic
// completion, the shortcut and inline ghost all work across prompts without
// weakening ProgramPrompt("> ") for unintegrated REPLs or PS2 continuations
// (issue #1445).
func TestIntegratedAnglePromptOffersCompletionsAcrossPrompts(t *testing.T) {
	w := newCompletionWorld(t)
	w.state.history.on = true
	w.state.history.ghost = map[string][]cmdhistory.Entry{
		historyKey(w.session): {{Command: "git status"}},
	}
	sendAnglePrompt := func() {
		w.shell.say(folderSyncMarker(w.session, "D;0") + folderSyncMarker(w.session, "A") + "\r\n> " + folderSyncMarker(w.session, "B"))
		w.state.Wake()
	}

	// First and second commands at an integrated "> " prompt.
	sendAnglePrompt()
	w.type_("git s")
	if !w.state.completionEligible(w.session) {
		t.Fatal("first integrated '>' prompt is not eligible for completion")
	}
	if rest, ok := w.state.commandGhost(w.session); !ok || rest != "tatus" {
		t.Fatalf("first prompt ghost = %q, %v; want %q, true", rest, ok, "tatus")
	}
	w.type_("\r")
	w.shell.say(folderSyncMarker(w.session, "C"))
	w.state.Wake()

	// Second prompt: list mode + shortcut + ghost all keep working.
	sendAnglePrompt()
	w.state.history.inlineOff = true
	w.type_("git s")
	waitCompletionList(t, w)
	if !w.state.completion.list.auto {
		t.Fatal("second integrated '>' prompt did not open automatic list")
	}
	w.state.closeCompletionList()
	w.state.openCompletions()
	if !w.state.completion.list.active {
		t.Fatal("second integrated '>' prompt did not open shortcut list")
	}
	w.state.closeCompletionList()
	w.state.history.inlineOff = false
	if rest, ok := w.state.commandGhost(w.session); !ok || rest != "tatus" {
		t.Fatalf("second prompt ghost = %q, %v; want %q, true", rest, ok, "tatus")
	}

	// A bare "> " without 133;B (e.g. Node REPL or PS2) is still refused.
	w.type_("\r")
	w.shell.say(folderSyncMarker(w.session, "C") + "\r\n> ")
	w.state.Wake()
	w.type_("git s")
	if w.state.completionEligible(w.session) {
		t.Fatal("bare '>' without 133;B was taken for a shell prompt")
	}
	w.state.openCompletions()
	if w.state.completion.list.active {
		t.Fatal("the list opened at an unintegrated '>' prompt")
	}
	if rest, ok := w.state.commandGhost(w.session); ok {
		t.Fatalf("the ghost offered %q at an unintegrated '>' prompt", rest)
	}
}

func TestCompletionListInsertsOnlyTheSuffix(t *testing.T) {
	w := newCompletionWorld(t)
	w.type_("git s")
	if got := w.line(t); got != "git s" {
		t.Fatalf("line %q", got)
	}
	w.state.openCompletions()
	list := &w.state.completion.list
	if !list.active || len(list.candidates) < 3 {
		t.Fatalf("list active=%v candidates=%v", list.active, list.candidates)
	}
	if list.candidates[0].Text != "stage" || list.candidates[0].Insert != "tage" {
		t.Fatalf("first candidate %+v", list.candidates[0])
	}
	before := w.shell.typed()
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: terminalHit(w.state, 0)})
	if got := w.shell.typed(); got != before+"tage" {
		t.Fatalf("typed %q, want %q", got, before+"tage")
	}
	if strings.ContainsAny(w.shell.typed(), "\r\n") {
		t.Fatal("accepting executed the command")
	}
	if w.state.completion.list.active {
		t.Fatal("the list stayed open")
	}
}

// The window's Config routes a terminal key through the application's own key
// order before the terminal encodes it, so the completion list still takes
// Enter. Declaring the terminal control with the terminal's encoder instead
// would send the key to the shell and execute the line.
func TestWindowConfigKeepsCompletionBeforeTheTerminal(t *testing.T) {
	w := newCompletionWorld(t)
	w.type_("git s")
	w.state.openCompletions()
	// Paint once so the page has declared the terminal control Config routes.
	var canvas gfx.Canvas
	w.state.Paint(&canvas, gfx.Size{Width: 1200, Height: 700})
	before := w.shell.typed()
	windowKeyRoutes(w.state, gfx.KeyEvent{Key: gfx.KeyEnter, Target: terminalHit(w.state, 0)})
	if got := w.shell.typed(); got != before+"tage" {
		t.Fatalf("typed %q, want %q", got, before+"tage")
	}
	if strings.ContainsAny(w.shell.typed(), "\r\n") {
		t.Fatal("the key reached the shell instead of the completion list")
	}
}

func TestCompletionKeysMoveStepAndClose(t *testing.T) {
	w := newCompletionWorld(t)
	w.type_("git s")
	w.state.openCompletions()
	if !w.state.completion.list.active {
		t.Fatal("the list did not open")
	}
	before := w.shell.typed()

	// Up and Down move the selection and never reach the shell.
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyDown, Target: terminalHit(w.state, 0)})
	if w.state.completion.list.selected != 1 {
		t.Fatalf("selected %d", w.state.completion.list.selected)
	}
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyUp, Target: terminalHit(w.state, 0)})
	w.state.Wake()
	if w.state.completion.list.selected != 0 || w.shell.typed() != before {
		t.Fatal("movement typed or did not move")
	}

	// Tab fills the selected row in and keeps the list for the next step.
	first := w.state.completion.list.candidates[0].Insert
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: terminalHit(w.state, 0)})
	w.state.Wake()
	if !w.state.completion.list.active {
		t.Fatal("Tab closed the list")
	}
	if got := w.shell.typed(); got != before+first {
		t.Fatalf("Tab typed %q, want %q", got, before+first)
	}

	// Escape closes it without typing again.
	before = w.shell.typed()
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyEscape, Target: terminalHit(w.state, 0)})
	w.state.Wake()
	if w.state.completion.list.active || w.shell.typed() != before {
		t.Fatal("Escape typed or left the list open")
	}

	// With the list closed, Tab is the shell's again.
	before = w.shell.typed()
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: terminalHit(w.state, 0)})
	w.state.Wake()
	if got := w.shell.typed(); got != before+"\t" {
		t.Fatalf("Tab on a closed list typed %q", got)
	}
}

// Tab steps through the open list one row at a time: each press replaces the
// previous row's text, Shift+Tab goes back, and Enter runs what the line holds
// once a row is on it.
func TestCompletionTabStepsThroughCandidates(t *testing.T) {
	w := newCompletionWorld(t)
	w.state.history.inlineOff = true // automatic-list mode
	w.type_("docker s")
	waitCompletionList(t, w)
	list := &w.state.completion.list
	if len(list.candidates) < 3 {
		t.Fatalf("docker s offered %d candidates", len(list.candidates))
	}
	rows := append([]completion.Candidate(nil), list.candidates...)
	base := w.line(t)

	w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: terminalHit(w.state, 0)})
	w.state.Wake()
	if !list.active || list.selected != 0 {
		t.Fatalf("first Tab: active=%v selected=%d", list.active, list.selected)
	}
	if got, want := w.line(t), base+rows[0].Insert; got != want {
		t.Fatalf("first Tab line %q, want %q", got, want)
	}

	// The arrows follow the highlight while the row is on the line.
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyDown, Target: terminalHit(w.state, 0)})
	w.state.Wake()
	if got, want := w.line(t), base+rows[1].Insert; got != want {
		t.Fatalf("Down line %q, want %q", got, want)
	}
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyUp, Target: terminalHit(w.state, 0)})
	w.state.Wake()
	if got, want := w.line(t), base+rows[0].Insert; got != want {
		t.Fatalf("Up line %q, want %q", got, want)
	}

	w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: terminalHit(w.state, 0)})
	w.state.Wake()
	if got, want := w.line(t), base+rows[1].Insert; got != want {
		t.Fatalf("second Tab line %q, want %q", got, want)
	}

	// Shift+Tab replaces the row rather than appending to it.
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Modifiers: gfx.ModifierShift, Target: terminalHit(w.state, 0)})
	w.state.Wake()
	if got, want := w.line(t), base+rows[0].Insert; got != want {
		t.Fatalf("Shift+Tab line %q, want %q", got, want)
	}

	// Enter runs the line now that a row is on it.
	before := w.shell.typed()
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: terminalHit(w.state, 0)})
	if list.active {
		t.Fatal("Enter left the list open")
	}
	if got := w.shell.typed(); got != before+"\r" {
		t.Fatalf("Enter typed %q after %q", got, before)
	}
}

// The "accept completion" key (Right by default) takes the list's row too, so
// the key works in the automatic-list mode that is the fresh default. Nothing is
// highlighted there, so the first (best) candidate is taken.
func TestTheAcceptKeyTakesTheFirstListRow(t *testing.T) {
	w := newCompletionWorld(t)
	w.state.history.inlineOff = true // automatic-list mode
	w.type_("git s")
	waitCompletionList(t, w)
	list := &w.state.completion.list
	if !list.active || len(list.candidates) == 0 {
		t.Fatalf("list active=%v candidates=%d", list.active, len(list.candidates))
	}
	if list.selected != -1 {
		t.Fatalf("the automatic list preselected row %d", list.selected)
	}
	insert := list.candidates[0].Insert
	before := w.shell.typed()
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyRight, Target: terminalHit(w.state, 0)})
	if got := w.shell.typed(); got != before+insert {
		t.Fatalf("Right typed %q, want %q", got, before+insert)
	}
	if w.state.completion.list.active {
		t.Fatal("the list stayed open after the accept key took its row")
	}
}

// Once the arrows have highlighted a row, the accept key takes that row rather
// than the first one.
func TestTheAcceptKeyTakesTheHighlightedListRow(t *testing.T) {
	w := newCompletionWorld(t)
	w.state.history.inlineOff = true // automatic-list mode
	w.type_("docker s")
	waitCompletionList(t, w)
	list := &w.state.completion.list
	if len(list.candidates) < 2 {
		t.Fatalf("docker s offered %d candidates", len(list.candidates))
	}
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyDown, Target: terminalHit(w.state, 0)})
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyDown, Target: terminalHit(w.state, 0)})
	list = &w.state.completion.list
	if list.selected != 1 {
		t.Fatalf("highlighted row %d, want 1", list.selected)
	}
	insert := list.candidates[1].Insert
	before := w.shell.typed()
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyRight, Target: terminalHit(w.state, 0)})
	if got := w.shell.typed(); got != before+insert {
		t.Fatalf("Right typed %q, want the highlighted row %q", got, before+insert)
	}
}

// The accept key must not take over the list's Enter job: with the automatic
// list open and nothing highlighted, Enter still runs the line the user typed
// (#688).
func TestEnterStillRunsTheLineWithTheAutomaticListOpen(t *testing.T) {
	w := newCompletionWorld(t)
	w.state.history.inlineOff = true // automatic-list mode
	w.type_("git s")
	waitCompletionList(t, w)
	if w.state.completion.list.selected != -1 {
		t.Fatalf("the automatic list preselected row %d", w.state.completion.list.selected)
	}
	before := w.shell.typed()
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: terminalHit(w.state, 0)})
	if w.state.completion.list.active {
		t.Fatal("Enter left the list open")
	}
	if got := w.shell.typed(); got != before+"\r" {
		t.Fatalf("Enter typed %q, want the typed line to run", got[len(before):])
	}
}

// Shift+Tab starts the cycle at the last row when no row is on the line yet.
func TestCompletionShiftTabStartsAtTheLastCandidate(t *testing.T) {
	w := newCompletionWorld(t)
	w.type_("git s")
	w.state.openCompletions()
	list := &w.state.completion.list
	if !list.active || len(list.candidates) < 2 {
		t.Fatalf("the shortcut did not open the list: %+v", list.candidates)
	}
	last := list.candidates[len(list.candidates)-1]
	base := w.line(t)
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Modifiers: gfx.ModifierShift, Target: terminalHit(w.state, 0)})
	w.state.Wake()
	if got, want := w.line(t), base+last.Insert; got != want {
		t.Fatalf("line %q, want %q", got, want)
	}
}

// Clicking a row after a Tab replaces the row Tab typed instead of appending a
// second suffix to it.
func TestCompletionClickAfterTabReplacesTheRow(t *testing.T) {
	w := newCompletionWorld(t)
	w.state.history.inlineOff = true
	w.type_("docker s")
	waitCompletionList(t, w)
	list := &w.state.completion.list
	if len(list.candidates) < 3 {
		t.Fatalf("docker s offered %d candidates", len(list.candidates))
	}
	base := w.line(t)
	rows := append([]completion.Candidate(nil), list.candidates...)
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: terminalHit(w.state, 0)})
	w.state.Wake()
	w.state.Click(hitCompletionList.At(2))
	w.state.Wake()
	if got, want := w.line(t), base+rows[2].Insert; got != want {
		t.Fatalf("click line %q, want %q", got, want)
	}
	if list.active {
		t.Fatal("the click left the list open")
	}
}

// A quick command that opens the send flow has no one-line text to type, so a
// Tab cycle highlights it while keeping the typed label on the line, and steps
// on to the next row on the next Tab (#2397).
func TestCompletionTabCyclesQuickCommandSendRow(t *testing.T) {
	w := newCompletionWorld(t)
	w.state.history.inlineOff = true // automatic-list mode
	w.state.snippets.list = []snippet{
		{Name: "Deploy broken", Command: "git log\nstatus"},
		{Name: "Deploy prod", Command: "deploy --now"},
	}
	w.type_("Deplo")
	waitCompletionList(t, w)
	list := &w.state.completion.list
	send := -1
	for index, candidate := range list.candidates {
		if candidate.SnippetSend {
			send = index
		}
	}
	if send < 0 {
		t.Fatalf("the untypable quick command has no send row: %+v", list.candidates)
	}
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: terminalHit(w.state, 0)})
	w.state.Wake()
	if list.selected != send || !list.active {
		t.Fatalf("first Tab selected %d (active=%v), want send row %d", list.selected, list.active, send)
	}
	if got := w.line(t); got != "Deplo" {
		t.Fatalf("line %q, want the typed label kept for the send row", got)
	}
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: terminalHit(w.state, 0)})
	w.state.Wake()
	if got := w.line(t); got != "deploy --now" {
		t.Fatalf("line %q, want the typable row's command", got)
	}
	if list.selected == send || !list.active {
		t.Fatalf("second Tab stayed on the send row (%d) or closed the list", list.selected)
	}
}

// A click on a send row after a Tab still opens the quick command flow: the row
// replaces the text Tab typed instead of adding to it.
func TestCompletionClickAfterTabOnASendRowOpensTheSendFlow(t *testing.T) {
	w := newCompletionWorld(t)
	w.state.history.inlineOff = true // automatic-list mode
	w.state.snippetSend.target = sendChosen
	w.state.snippets.list = []snippet{
		{Name: "Deploy broken", Command: "git log\nstatus"},
		{Name: "Deploy prod", Command: "deploy --now"},
	}
	w.type_("Deplo")
	waitCompletionList(t, w)
	list := &w.state.completion.list
	send := -1
	for index, candidate := range list.candidates {
		if candidate.SnippetSend {
			send = index
		}
	}
	if send < 0 {
		t.Fatalf("the untypable quick command has no send row: %+v", list.candidates)
	}
	// Step onto the typable row first so a click on the send row replaces the
	// text Tab typed rather than only the original label.
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: terminalHit(w.state, 0)})
	w.state.Wake()
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: terminalHit(w.state, 0)})
	w.state.Wake()
	if got := w.line(t); got != "deploy --now" {
		t.Fatalf("line %q, want %q before click", got, "deploy --now")
	}
	before := w.shell.typed()
	w.state.Click(hitCompletionList.At(send))
	w.state.Wake()
	if got := w.shell.typed(); got != before+"\x15" {
		t.Fatalf("click typed %q, want the line clear after %q", got, before)
	}
	if list.active {
		t.Fatal("the completion list stayed open")
	}
	if w.state.modal != modalCommandPalette || !w.state.commandPalette.snippets {
		t.Fatal("the quick command send flow did not open")
	}
}

// Selecting a multi-line quick command with Tab and pressing Enter pastes and
// runs it immediately, matching how Tab + Enter executes a single-line quick
// command (issue #2781).
func TestAQuickCommandTooLongForOneLineRunsAfterTabAndEnter(t *testing.T) {
	w := newCompletionWorld(t)
	w.state.history.inlineOff = true // automatic-list mode
	w.shell.say("\x1b[?2004h")       // the shell enabled bracketed paste
	w.state.Wake()
	if !w.session.term.screen.Modes().BracketedPaste {
		t.Fatal("the test shell did not enable bracketed paste")
	}
	const command = "read -p \"输入文件名称: \" file_name\ndu -sh $file_name"
	w.state.snippets.list = []snippet{
		{Name: "清空文件内容", Command: command},
		{Name: "清空日志", Command: "truncate -s 0 app.log"},
	}
	w.type_("清空")
	waitCompletionList(t, w)
	list := &w.state.completion.list
	if len(list.candidates) != 2 || !list.candidates[0].SnippetSend || list.candidates[1].SnippetSend {
		t.Fatalf("candidates = %+v, want multi-line send row then single-line row", list.candidates)
	}
	// Tab steps onto the multi-line row and leaves the typed label; Enter then
	// pastes and executes the command in one step, just like the single-line row.
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: terminalHit(w.state, 0)})
	w.state.Wake()
	if got := w.line(t); got != "清空" {
		t.Fatalf("line %q after stepping onto the send row, want the label", got)
	}
	before := w.shell.typed()
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: terminalHit(w.state, 0)})
	w.state.Wake()
	want := before + "\x15" + string(term.EncodePaste(command, true)) + "\r"
	if got := w.shell.typed(); got != want {
		t.Fatalf("typed %q, want %q", got, want)
	}
	if list.active {
		t.Fatal("the completion list stayed open")
	}
}

func TestTabEnterRunsMultilineQuickCommandLineByLine(t *testing.T) {
	for _, bracketed := range []bool{false, true} {
		for _, autoEnter := range []bool{false, true} {
			t.Run(fmt.Sprintf("bracketed=%t/autoEnter=%t", bracketed, autoEnter), func(t *testing.T) {
				w := newCompletionWorld(t)
				w.state.history.inlineOff = true
				if bracketed {
					w.shell.say("\x1b[?2004h")
					w.state.Wake()
				}
				w.state.snippets.list = []snippet{{
					Name: "Deploy multi", Command: "echo first\necho second", Lines: true, Run: autoEnter,
				}}
				w.type_("Deploy")
				waitCompletionList(t, w)
				w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: terminalHit(w.state, 0)})
				w.state.Wake()
				before := w.shell.typed()
				w.state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: terminalHit(w.state, 0)})
				if got, want := w.shell.typed(), before+"\x15echo first\r"; got != want {
					t.Fatalf("first line typed %q, want %q", got, want)
				}
				w.clock += pasteLineGap
				w.state.Wake()
				if got, want := w.shell.typed(), before+"\x15echo first\recho second\r"; got != want {
					t.Fatalf("completed command typed %q, want %q", got, want)
				}
			})
		}
	}
}

// Highlighting a multi-line quick command with the arrows (without a Tab cycle)
// or accepting it with the accept key still only pastes it onto the prompt
// without running it, matching a single-line quick command.
func TestAQuickCommandTooLongForOneLineIsPastedWithoutRunningOnArrowEnter(t *testing.T) {
	w := newCompletionWorld(t)
	w.state.history.inlineOff = true // automatic-list mode
	w.shell.say("\x1b[?2004h")       // the shell enabled bracketed paste
	w.state.Wake()
	if !w.session.term.screen.Modes().BracketedPaste {
		t.Fatal("the test shell did not enable bracketed paste")
	}
	const command = "read -p \"输入文件名称: \" file_name\ndu -sh $file_name"
	w.state.snippets.list = []snippet{{Name: "清空文件内容", Command: command, Lines: true}}
	w.type_("清空")
	waitCompletionList(t, w)
	list := &w.state.completion.list
	if len(list.candidates) != 1 || !list.candidates[0].SnippetSend {
		t.Fatalf("candidates = %+v, want one send row", list.candidates)
	}
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyDown, Target: terminalHit(w.state, 0)})
	w.state.Wake()
	before := w.shell.typed()
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: terminalHit(w.state, 0)})
	w.state.Wake()
	want := before + "\x15" + string(term.EncodePaste(command, true))
	if got := w.shell.typed(); got != want {
		t.Fatalf("typed %q, want %q", got, want)
	}
	if strings.HasSuffix(w.shell.typed(), "\r") {
		t.Fatal("arrow + Enter ran the command instead of pasting it")
	}
	if list.active {
		t.Fatal("the completion list stayed open")
	}
}

// Stepping back onto a multi-line quick command from a single-line row during a
// Tab cycle and pressing Enter also pastes and runs it immediately.
func TestAQuickCommandTooLongForOneLineRunsWhenTabCyclesBackOntoIt(t *testing.T) {
	w := newCompletionWorld(t)
	w.state.history.inlineOff = true // automatic-list mode
	w.shell.say("\x1b[?2004h")       // the shell enabled bracketed paste
	w.state.Wake()
	const command = "echo first\necho second"
	w.state.snippets.list = []snippet{
		{Name: "Deploy prod", Command: "deploy --now"},
		{Name: "Deploy multi", Command: command},
	}
	w.type_("Deploy")
	waitCompletionList(t, w)
	// First Tab fills the single-line command; second Tab steps onto the
	// multi-line row (restoring the label); Enter runs the multi-line command.
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: terminalHit(w.state, 0)})
	w.state.Wake()
	if got := w.line(t); got != "deploy --now" {
		t.Fatalf("line %q after first Tab, want single-line command", got)
	}
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: terminalHit(w.state, 0)})
	w.state.Wake()
	if got := w.line(t); got != "Deploy" {
		t.Fatalf("line %q after second Tab, want restored label", got)
	}
	before := w.shell.typed()
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: terminalHit(w.state, 0)})
	w.state.Wake()
	want := before + "\x15" + string(term.EncodePaste(command, true)) + "\r"
	if got := w.shell.typed(); got != want {
		t.Fatalf("typed %q, want %q", got, want)
	}
}

// Without bracketed paste a line break would run each line where it was typed,
// so a multi-line quick command keeps the confirmation flow instead.
func TestAQuickCommandWithNoBracketedPasteOpensThePicker(t *testing.T) {
	w := newCompletionWorld(t)
	w.state.history.inlineOff = true // automatic-list mode
	w.state.snippets.list = []snippet{{Name: "Deploy broken", Command: "git log\nstatus"}}
	w.type_("Deploy")
	waitCompletionList(t, w)
	list := &w.state.completion.list
	if len(list.candidates) != 1 || !list.candidates[0].SnippetSend {
		t.Fatalf("candidates = %+v, want one send row", list.candidates)
	}
	before := w.shell.typed()
	list.selected = 0
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: terminalHit(w.state, 0)})
	w.state.Wake()
	if got := w.shell.typed(); got != before+"\x15" {
		t.Fatalf("typed %q, want only the label cleared", got)
	}
	if w.state.modal != modalCommandPalette || !w.state.commandPalette.snippets {
		t.Fatal("the quick command picker did not open")
	}
}

// A unique answer still takes Tab: the row is filled in and the list stays up
// for Enter (issue #2155).
func TestCompletionTabFillsASingleCandidate(t *testing.T) {
	w := newCompletionWorld(t)
	w.state.history.inlineOff = true
	w.type_("docker sy")
	waitCompletionList(t, w)
	list := &w.state.completion.list
	if len(list.candidates) != 1 || list.candidates[0].Text != "system" {
		t.Fatalf("docker sy = %+v", list.candidates)
	}
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: terminalHit(w.state, 0)})
	w.state.Wake()
	if got := w.line(t); got != "docker system" {
		t.Fatalf("line %q", got)
	}
	if !list.active {
		t.Fatal("the list closed after filling its only row")
	}
}

// Off stops the automatic list, not the shortcut's: Tab steps through the list
// the user asked for and its rows can be accepted.
func TestCompletionTabStepsThroughTheShortcutListUnderOff(t *testing.T) {
	w := newCompletionWorld(t)
	w.state.history.suggestOff, w.state.history.inlineOff = true, true
	w.type_("git s")
	w.state.openCompletions()
	list := &w.state.completion.list
	if !list.active || len(list.candidates) == 0 {
		t.Fatal("the shortcut did not open the list")
	}
	base := w.line(t)
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: terminalHit(w.state, 0)})
	w.state.Wake()
	if got, want := w.line(t), base+list.candidates[0].Insert; got != want {
		t.Fatalf("line %q, want %q", got, want)
	}
}

// The shortcut's list can be accepted under Off as well: closing it used to
// drop the grant that made the list readable, so a row was never typed.
func TestCompletionShortcutListAcceptsUnderOff(t *testing.T) {
	w := newCompletionWorld(t)
	w.state.history.suggestOff, w.state.history.inlineOff = true, true
	w.type_("git s")
	w.state.openCompletions()
	list := &w.state.completion.list
	if !list.active || len(list.candidates) < 2 {
		t.Fatalf("the shortcut did not open the list: %+v", list.candidates)
	}
	index := 1
	insert := list.candidates[index].Insert
	before := w.shell.typed()
	w.state.Click(hitCompletionList.At(index))
	w.state.Wake()
	if got, want := w.shell.typed(), before+insert; got != want {
		t.Fatalf("click typed %q, want %q", got, want)
	}
}

// Typing over a Tab row ends the cycle; the list answers the new line.
func TestCompletionTypingAfterTabEndsTheCycle(t *testing.T) {
	w := newCompletionWorld(t)
	w.state.history.inlineOff = true
	w.type_("docker s")
	waitCompletionList(t, w)
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: terminalHit(w.state, 0)})
	w.state.Wake()
	w.type_("x")
	for index := 0; index < 10; index++ {
		w.state.Wake()
		time.Sleep(time.Millisecond)
	}
	if got := w.line(t); got != "docker scanx" {
		t.Fatalf("line %q", got)
	}
	if w.state.completion.list.cycle.active {
		t.Fatal("the cycle outlived the typed character")
	}
}

func TestCompletionTypingHandsTheListToTheAutomaticOne(t *testing.T) {
	w := newCompletionWorld(t)
	w.state.history.inlineOff = true // automatic-list mode
	w.type_("git s")
	w.state.openCompletions()
	if !w.state.completion.list.active || w.state.completion.list.auto {
		t.Fatal("the shortcut did not open its own list")
	}
	w.type_("t")
	list := &w.state.completion.list
	if !list.active || !list.auto {
		t.Fatal("typing did not hand the list to the automatic one")
	}
	if got := w.shell.typed(); !strings.HasSuffix(got, "git st") {
		t.Fatalf("typed %q", got)
	}
}

// Off stops the automatic menu and the ghost, not the shortcut: the user can
// still ask for the list. Typing after that closes it, as an explicit list does.
func TestCompletionShortcutOpensUnderOff(t *testing.T) {
	w := newCompletionWorld(t)
	w.state.history.suggestOff = true
	w.state.history.inlineOff = true
	w.type_("git s")
	for index := 0; index < 10; index++ {
		w.state.Wake()
		time.Sleep(time.Millisecond)
	}
	if w.state.completion.list.active {
		t.Fatal("Off opened a list on its own")
	}
	w.state.openCompletions()
	list := &w.state.completion.list
	if !list.active || list.auto || len(list.candidates) == 0 {
		t.Fatalf("the shortcut under Off = active %v auto %v candidates %d", list.active, list.auto, len(list.candidates))
	}
	w.type_("t")
	if w.state.completion.list.active {
		t.Fatal("typing left the shortcut's list open under Off")
	}
}

// A single answer is the inline suggestion's job in List + inline; the menu
// opens for it when there is no inline suggestion to show it.
func TestCompletionAutoListLeavesAUniqueMatchToTheGhost(t *testing.T) {
	w := newCompletionWorld(t)
	seedGhost(w, "git status")
	w.type_("git statu")
	for index := 0; index < 10; index++ {
		w.state.Wake()
		time.Sleep(time.Millisecond)
	}
	if w.state.completion.list.active {
		t.Fatal("a unique answer opened the menu in List + inline mode")
	}
	if rest, ok := w.state.commandGhost(w.session); !ok || rest != "s" {
		t.Fatalf("the unique answer was not offered inline: %q ok=%v", rest, ok)
	}

	// Without the inline suggestion, the list is the only place it can appear.
	listOnly := newCompletionWorld(t)
	listOnly.state.history.inlineOff = true
	listOnly.type_("git statu")
	waitCompletionList(t, listOnly)
	if !listOnly.state.completion.list.auto || len(listOnly.state.completion.list.candidates) != 1 {
		t.Fatalf("the list-only mode did not open the unique answer: %+v", listOnly.state.completion.list.candidates)
	}
}

// The inline mode shows the gray suggestion and never pops a menu.
func TestInlineModeNeverPopsTheList(t *testing.T) {
	w := newCompletionWorld(t)
	w.state.history.suggestOff, w.state.history.inlineOff = false, false
	w.type_("git s")
	for index := 0; index < 20; index++ {
		w.state.Wake()
		time.Sleep(time.Millisecond)
	}
	if w.state.completion.list.active {
		t.Fatal("the inline mode opened the list")
	}
}

func TestCompletionAutoDismissRemembersTheCommand(t *testing.T) {
	w := newCompletionWorld(t)
	w.state.history.inlineOff = true // automatic-list mode
	w.type_("git s")
	waitCompletionList(t, w)
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyEscape, Target: terminalHit(w.state, 0)})
	if w.state.completion.list.active {
		t.Fatal("Escape left the list open")
	}
	w.type_("t")
	for index := 0; index < 10; index++ {
		w.state.Wake()
		time.Sleep(time.Millisecond)
	}
	if w.state.completion.list.active {
		t.Fatal("the dismissed command reopened while typing")
	}
	w.session.term.inputGuard.epoch++
	waitCompletionList(t, w)
}

func TestCompletionAcceptanceRechecksTheSnapshot(t *testing.T) {
	w := newCompletionWorld(t)
	w.type_("git s")
	w.state.openCompletions()
	before := w.shell.typed()
	w.state.completion.list.version++ // a prompt change the list did not see
	w.state.Click(hitCompletionList.At(0))
	if got := w.shell.typed(); got != before {
		t.Fatalf("a stale acceptance typed %q", got)
	}
	if w.state.completion.list.active {
		t.Fatal("a stale acceptance left the list open")
	}
}

func TestCompletionNeedsAConfirmedPrompt(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session := &state.sessions[0]
	state.ActivatePane(session.ID)
	if state.completionEligible(session) {
		t.Fatal("completion was eligible without shell integration")
	}
	state.typed(session, []byte("git s"))
	state.Wake()
	state.openCompletions()
	if state.completion.list.active || shell.typed() != "git s" {
		t.Fatal("completion opened without a confirmed prompt")
	}
}

// The public catalog is the list's to offer: a hint taken with one key must not
// guess (#320). What the user typed or configured is the ghost's only source.
func TestCompletionGhostNeverUsesTheCatalog(t *testing.T) {
	w := newCompletionWorld(t)
	w.type_("git statu")
	if rest, ok := w.state.commandGhost(w.session); ok {
		t.Fatalf("the catalog drew a ghost %q", rest)
	}
	w.state.openCompletions()
	if !w.state.completion.list.active || w.state.completion.list.candidates[0].Insert != "s" {
		t.Fatalf("the list lost the catalog: %+v", w.state.completion.list.candidates)
	}
}

func TestCompletionGhostFollowsHistoryThenQuickCommands(t *testing.T) {
	w := newCompletionWorld(t)
	w.state.snippets.list = []snippet{{Name: "status", Command: "git status --short"}}
	w.type_("git statu")
	if rest, ok := w.state.commandGhost(w.session); !ok || rest != "s --short" {
		t.Fatalf("quick command ghost %q ok=%v", rest, ok)
	}
	seedGhost(w, "git status -sb")
	if rest, ok := w.state.commandGhost(w.session); !ok || rest != "s -sb" {
		t.Fatalf("history did not outrank the quick command: %q ok=%v", rest, ok)
	}
	w.session.host.NoHistory = true
	if _, ok := w.state.commandGhost(w.session); ok {
		t.Fatal("NoHistory still offered a ghost")
	}
}

// docker compose is a CLI plugin, so the catalog imports it as its own
// docker-compose root; it must still be reachable below docker in the list (#857).
func TestCompletionReachesPluginSubcommands(t *testing.T) {
	w := newCompletionWorld(t)
	w.type_("docker comp")
	w.state.openCompletions()
	list := &w.state.completion.list
	found := false
	for _, candidate := range list.candidates {
		found = found || candidate.Insert == "ose"
	}
	if !found {
		t.Fatalf("docker comp = %+v", list.candidates)
	}
	w.state.closeCompletionList()

	w.type_("ose up --de")
	w.state.openCompletions()
	if !list.active {
		t.Fatal("no list for docker compose up")
	}
	for _, candidate := range list.candidates {
		if candidate.Text == "--detach" {
			return
		}
	}
	t.Fatalf("docker compose up --de = %+v", list.candidates)
}

func TestCompletionHistoryMergesFirstOnlyWhileLearning(t *testing.T) {
	w := newCompletionWorld(t)
	key := historyKey(w.session)
	w.state.history.ghost = map[string][]cmdhistory.Entry{
		key: {{Command: "git status --short", Used: time.Now(), Count: 2}},
	}
	w.state.history.on = true
	w.type_("git sta")
	w.state.openCompletions()
	list := &w.state.completion.list
	if !list.active || len(list.candidates) == 0 {
		t.Fatal("no candidates")
	}
	if list.candidates[0].Text != "git status --short" || list.candidates[0].Insert != "tus --short" {
		t.Fatalf("history did not come first: %+v", list.candidates[0])
	}
	w.state.closeCompletionList()
	w.state.history.on = false
	w.state.openCompletions()
	if w.state.completion.list.active {
		for _, candidate := range w.state.completion.list.candidates {
			if candidate.Text == "git status --short" {
				t.Fatal("the history was read while learning is off")
			}
		}
	}
}

// A history match's age is bucketed by whole units, and every bucket agrees on
// where it ends: the month bucket runs to a year, so 360 days is twelve months
// and never "0y ago". The wording comes from the catalog, not from here.
func TestHumanRelativeTimeBucketsAndWording(t *testing.T) {
	now := time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)
	m := i18n.CompletionMessages{
		TimeJustNow:    "just now",
		TimeMinutesFmt: "%dm ago",
		TimeHoursFmt:   "%dh ago",
		TimeDaysFmt:    "%dd ago",
		TimeMonthsFmt:  "%dmo ago",
		TimeYearsFmt:   "%dy ago",
	}
	cases := []struct {
		name string
		ago  time.Duration
		want string
	}{
		{"just used", 30 * time.Second, "just now"},
		{"a minute", time.Minute, "1m ago"},
		{"an hour", time.Hour, "1h ago"},
		{"a day", 24 * time.Hour, "1d ago"},
		{"thirty days", 30 * 24 * time.Hour, "1mo ago"},
		{"360 days is twelve months, not a zero year", 360 * 24 * time.Hour, "12mo ago"},
		{"364 days", 364 * 24 * time.Hour, "12mo ago"},
		{"a year", 365 * 24 * time.Hour, "1y ago"},
		{"two years", 730 * 24 * time.Hour, "2y ago"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := humanRelativeTime(now, now.Add(-c.ago), m); got != c.want {
				t.Fatalf("%v ago = %q, want %q", c.ago, got, c.want)
			}
		})
	}
	// A zero time reads as just used rather than as an age nobody recorded, and
	// a clock that went backwards says the same instead of a negative age.
	if got := humanRelativeTime(now, time.Time{}, m); got != "just now" {
		t.Fatalf("zero time = %q", got)
	}
	if got := humanRelativeTime(now, now.Add(time.Hour), m); got != "just now" {
		t.Fatalf("future time = %q", got)
	}
}

// The shared prefix is offered as something the user can accept without
// leaving an unrunnable fragment, so it stops at a whole word. A lead with no
// separator at all is already one word, so it is kept as it is.
func TestPrefixWordEndCutsBackToAWholeWord(t *testing.T) {
	cases := []struct{ in, want string }{
		{"git sta", "git "},
		{"ip route get ", "ip route get "},
		{"git", "git"},
		{"list", "list"},
		{"", ""},
		{"a\tb", "a\t"},
	}
	for _, c := range cases {
		if got := prefixWordEnd(c.in); got != c.want {
			t.Fatalf("prefixWordEnd(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestCompletionListPaintsItsRowsAndClicksInsert(t *testing.T) {
	w := newCompletionWorld(t)
	w.type_("git s")
	w.state.openCompletions()
	list := &w.state.completion.list
	if !list.active || len(list.candidates) < 2 {
		t.Fatalf("list active=%v candidates=%d", list.active, len(list.candidates))
	}
	var canvas gfx.Canvas
	w.state.Paint(&canvas, gfx.Size{Width: 900, Height: 600})
	if _, ok := hitByID(&canvas, hitCompletionList.At(0)); !ok {
		t.Fatal("the first row is not painted")
	}
	if _, ok := hitByID(&canvas, hitCompletionList.At(len(list.candidates))); ok {
		t.Fatal("a row past the candidates is painted")
	}
	insert := list.candidates[1].Insert
	before := w.shell.typed()
	w.state.Click(hitCompletionList.At(1))
	if got := w.shell.typed(); got != before+insert {
		t.Fatalf("click typed %q, want %q", got, before+insert)
	}
	if w.state.completion.list.active {
		t.Fatal("the list stayed open after a click")
	}
}

func TestCompletionListPaintsInANarrowWindow(t *testing.T) {
	w := newCompletionWorld(t)
	w.type_("git ")
	w.state.openCompletions()
	if !w.state.completion.list.active {
		t.Fatal("the list did not open")
	}
	var canvas gfx.Canvas
	w.state.Paint(&canvas, gfx.Size{Width: 320, Height: 240})
	if _, ok := hitByID(&canvas, hitCompletionList.At(0)); !ok {
		t.Fatal("the first row is not painted in a narrow window")
	}
}

// A quick command the user configured is a command hint in the completion list
// too, not only in the inline ghost (#1084, #1200). The automatic list is the
// default mode, so this is where most users meet the hint; accepting one types
// the rest like any other candidate instead of running it.
func TestAConfiguredQuickCommandIsOfferedByTheList(t *testing.T) {
	w := newCompletionWorld(t)
	w.state.history.inlineOff = true // automatic-list mode, the default
	w.state.snippets.list = []snippet{{Name: "fetch all", Command: "git fetch --all --prune"}}
	w.type_("git f")
	w.state.openCompletions()
	list := &w.state.completion.list
	if !list.active {
		t.Fatal("the list did not open")
	}
	index := -1
	for i, candidate := range list.candidates {
		if candidate.Text != "git fetch --all --prune" {
			continue
		}
		index = i
		if candidate.Insert != "etch --all --prune" {
			t.Fatalf("insert = %q, want the rest of the quick command", candidate.Insert)
		}
		if candidate.Desc != w.state.messages.Tools.SnippetsTitle {
			t.Fatalf("desc = %q, want the quick commands' own name", candidate.Desc)
		}
		if !candidate.Snippet {
			t.Fatal("the quick command is not marked for its own glyph")
		}
	}
	if index < 0 {
		t.Fatalf("the quick command is not in the list: %v", listTexts(w))
	}
	if !w.state.completionShowsIcons() {
		t.Fatal("a quick command did not reserve the glyph column")
	}
	// Before the catalog: the user's own list outranks public syntax.
	for i := 0; i < index; i++ {
		if list.candidates[i].FromCatalog {
			t.Fatalf("the quick command is listed after catalog candidate %q", list.candidates[i].Text)
		}
	}
	before := w.shell.typed()
	list.selected = index
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: terminalHit(w.state, 0)})
	if got := w.shell.typed(); got != before+"etch --all --prune" {
		t.Fatalf("typed %q, want %q", got, before+"etch --all --prune")
	}
	if strings.ContainsAny(w.shell.typed(), "\r\n") {
		t.Fatal("accepting a quick command ran it")
	}
}

// A quick command's row wears the icon its editor gave it, the same one the
// Snippets page shows for it. A command that kept the automatic icon keeps the
// command mark, and the glyph column still tells quick commands apart from the
// history and catalog rows around them (#2945).
func TestAQuickCommandKeepsItsChosenIconInTheList(t *testing.T) {
	w := newCompletionWorld(t)
	w.state.history.inlineOff = true // automatic-list mode, the default
	w.state.snippets.list = []snippet{
		{Name: "disk usage", Command: "df -h", Icon: snippetIconFile},
		{Name: "disk types", Command: "df -hT /data"},
	}
	w.type_("df -")
	w.state.openCompletions()
	list := &w.state.completion.list
	if !list.active {
		t.Fatal("the list did not open")
	}
	rows := 0
	for index := range list.candidates {
		candidate := &list.candidates[index]
		if !candidate.Snippet {
			continue
		}
		rows++
		want := w.state.snippetIconArt(snippetIconFile)
		if candidate.Text == "df -hT /data" {
			want = w.state.snippetIconArt(snippetIconAuto)
		}
		if candidate.Text != "df -h" && candidate.Text != "df -hT /data" {
			t.Fatalf("unexpected quick command row %q", candidate.Text)
		}
		if got := w.state.completionRowIcon(candidate); !reflect.DeepEqual(got, want) {
			t.Fatalf("row %q does not wear the glyph its editor gave it", candidate.Text)
		}
	}
	if rows != 2 {
		t.Fatalf("listed %d quick commands, want 2: %v", rows, listTexts(w))
	}

	// A command that cannot be typed as one line has a send row of its own; it
	// wears the command's icon too.
	sending := newCompletionWorld(t)
	sending.state.history.inlineOff = true
	sending.state.snippets.list = []snippet{{Name: "deploy all", Command: "echo one\necho two", Icon: snippetIconServer}}
	sending.type_("deplo")
	sending.state.openCompletions()
	sendRows := 0
	for index := range sending.state.completion.list.candidates {
		candidate := &sending.state.completion.list.candidates[index]
		if !candidate.SnippetSend {
			continue
		}
		sendRows++
		if got, want := sending.state.completionRowIcon(candidate), sending.state.snippetIconArt(snippetIconServer); !reflect.DeepEqual(got, want) {
			t.Fatalf("send row %q does not wear the glyph its editor gave it", candidate.Text)
		}
	}
	if sendRows != 1 {
		t.Fatalf("listed %d send rows, want 1: %v", sendRows, listTexts(sending))
	}
}

// A quick command is also recognised by the name the user gave it, as other
// terminal clients offer their snippets: typing the name lists the command, and
// accepting the row replaces the label with the command instead of continuing
// it (#2020).
func TestAQuickCommandIsOfferedByItsName(t *testing.T) {
	w := newCompletionWorld(t)
	w.state.history.inlineOff = true // automatic-list mode, the default
	w.state.snippets.list = []snippet{{Name: "Deploy prod", Command: "e2e-snippet-2020 --run"}}
	w.type_("Deplo")
	waitCompletionList(t, w)
	list := &w.state.completion.list
	index := -1
	for i, candidate := range list.candidates {
		if candidate.Text != "e2e-snippet-2020 --run" {
			continue
		}
		index = i
		if !candidate.ReplaceLine || candidate.Insert != candidate.Text {
			t.Fatalf("name candidate = %+v, want the whole line typed in place", candidate)
		}
		if candidate.Desc != "Deploy prod" {
			t.Fatalf("desc = %q, want the quick command's name", candidate.Desc)
		}
		if !candidate.Snippet {
			t.Fatal("a name match is not marked for the quick command's glyph")
		}
	}
	if index < 0 {
		t.Fatalf("the quick command is not named in the list: %v", listTexts(w))
	}
	before := w.shell.typed()
	list.selected = index
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: terminalHit(w.state, 0)})
	// Ctrl+U clears the typed label; the command follows it as the user's keys.
	if got, want := w.shell.typed(), before+"\x15e2e-snippet-2020 --run"; got != want {
		t.Fatalf("typed %q, want %q", got, want)
	}
}

// A name is a label, not the start of the command, so the inline ghost — which
// only continues text — has nothing to draw for it. The list is where a named
// quick command is offered (#2020).
func TestAQuickCommandNameIsNotAnInlineSuggestion(t *testing.T) {
	h := ghostWorld(t, "ls -la")
	h.state.snippets.list = []snippet{{Name: "Deploy prod", Command: "e2e-snippet-2020 --run"}}
	h.prompt("$ ")
	h.type_("Deplo")
	if rest, ok := h.ghost(); ok {
		t.Fatalf("a quick command's name suggests %q", rest)
	}
}

// When the line starts a quick command's command and its name alike, the row
// continues the line: nothing the user typed is rewritten (#2020).
func TestAQuickCommandPrefixOutranksItsName(t *testing.T) {
	w := newCompletionWorld(t)
	w.state.history.inlineOff = true // automatic-list mode
	w.state.snippets.list = []snippet{{Name: "git fetch all", Command: "git fetch --all"}}
	w.type_("git f")
	waitCompletionList(t, w)
	var found *completion.Candidate
	for i := range w.state.completion.list.candidates {
		if candidate := &w.state.completion.list.candidates[i]; candidate.Text == "git fetch --all" {
			found = candidate
		}
	}
	if found == nil {
		t.Fatalf("the quick command is not listed: %v", listTexts(w))
	}
	if found.ReplaceLine || found.Insert != "etch --all" || !found.Snippet {
		t.Fatalf("candidate = %+v, want a plain suffix of a quick command", *found)
	}
}

// A name is also matched inside the label, not only from its start, so a
// keyword the user remembers finds the quick command (#2156). A command that
// can be typed is still typed in place of the keyword.
func TestAQuickCommandIsFoundByANameKeyword(t *testing.T) {
	w := newCompletionWorld(t)
	w.state.history.inlineOff = true // automatic-list mode, the default
	w.state.snippets.list = []snippet{{Name: "更新系统并删除更新后的缓存", Command: "e2e-snippet-2156 --clean"}}
	w.type_("缓存")
	waitCompletionList(t, w)
	list := &w.state.completion.list
	index := -1
	for i, candidate := range list.candidates {
		if candidate.Desc != "更新系统并删除更新后的缓存" {
			continue
		}
		index = i
		if !candidate.ReplaceLine || candidate.Insert != "e2e-snippet-2156 --clean" || !candidate.Snippet {
			t.Fatalf("keyword candidate = %+v, want the command typed in place", candidate)
		}
	}
	if index < 0 {
		t.Fatalf("the quick command is not found by its keyword: %v", listTexts(w))
	}
	before := w.shell.typed()
	list.selected = index
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: terminalHit(w.state, 0)})
	if got, want := w.shell.typed(), before+"\x15e2e-snippet-2156 --clean"; got != want {
		t.Fatalf("typed %q, want %q", got, want)
	}
}

// A name prefix says more than a keyword found later in the label, so it is
// listed first when both match.
func TestAQuickCommandNamePrefixOutranksAKeyword(t *testing.T) {
	w := newCompletionWorld(t)
	w.state.history.inlineOff = true // automatic-list mode
	w.state.snippets.list = []snippet{
		{Name: "更新系统并删除缓存", Command: "e2e-snippet-2156 --keep"},
		{Name: "缓存目录", Command: "e2e-snippet-2156 --prefix"},
	}
	w.type_("缓存")
	waitCompletionList(t, w)
	prefix, keyword := -1, -1
	for i, candidate := range w.state.completion.list.candidates {
		switch candidate.Insert {
		case "e2e-snippet-2156 --prefix":
			prefix = i
		case "e2e-snippet-2156 --keep":
			keyword = i
		}
	}
	if prefix < 0 || keyword < 0 {
		t.Fatalf("both quick commands are not listed: %v", listTexts(w))
	}
	if prefix > keyword {
		t.Fatalf("the keyword row (%d) is listed before the name prefix (%d)", keyword, prefix)
	}
}

// A Latin keyword must start a word: a fragment from inside another word is
// real command input, not a label the user named.
func TestALatinNameKeywordStartsAWord(t *testing.T) {
	for _, tc := range []struct {
		typed string
		want  bool
	}{
		{"prod", true},
		{"prod-x", true},
		{"rod", false},
		{"eplo", false},
		{"p", false},
	} {
		t.Run(tc.typed, func(t *testing.T) {
			w := newCompletionWorld(t)
			w.state.history.inlineOff = true // automatic-list mode
			w.state.snippets.list = []snippet{{Name: "Deploy prod-x", Command: "e2e-snippet-2156 --run"}}
			w.type_(tc.typed)
			found := false
			for _, candidate := range w.state.completion.list.candidates {
				if candidate.Snippet {
					found = true
				}
			}
			if found != tc.want {
				t.Fatalf("%q matched a name keyword = %v, want %v: %v", tc.typed, found, tc.want, listTexts(w))
			}
		})
	}
}

// A keyword that looks like a secret, or a command hidden from history by a
// leading blank, is never offered by name: the label would put the text back
// into the automatic list (#2020, #2156).
func TestAnUnsafeQuickCommandIsNotOfferedByName(t *testing.T) {
	for _, command := range []string{
		"git clone https://user:token@example.com/repo",
		" git status",
	} {
		for _, typed := range []string{"Deplo", "prod"} {
			t.Run(typed, func(t *testing.T) {
				w := newCompletionWorld(t)
				w.state.history.inlineOff = true // automatic-list mode
				w.state.snippets.list = []snippet{{Name: "Deploy prod", Command: command}}
				w.type_(typed)
				for _, candidate := range w.state.completion.list.candidates {
					if candidate.Snippet {
						t.Fatalf("%q offered an unsafe quick command by name: %+v", typed, candidate)
					}
				}
			})
		}
	}
}

// A quick command that cannot be entered as one line is still named by its
// label, but its row opens the snippet send flow instead of typing: several
// lines would run as they are typed, and a template has no value yet (#2156).
func TestAnUntypableQuickCommandIsOfferedForSending(t *testing.T) {
	for _, tc := range []struct {
		name      string
		command   string
		preview   string
		variables bool
	}{
		{"templated", "git {{branch}}", "git {{branch}}", true},
		{"multi-line", "git log\nstatus", "git log …", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newCompletionWorld(t)
			w.state.history.inlineOff = true // automatic-list mode
			if !tc.variables {
				// A chosen-target send form must not replace the snippet list
				// the row opens: the command goes to the terminal it was typed
				// in.
				w.state.snippetSend.target = sendChosen
			}
			w.state.snippets.list = []snippet{{Name: "Deploy prod", Command: tc.command}}
			w.type_("Deplo")
			waitCompletionList(t, w)
			list := &w.state.completion.list
			index := -1
			for i, candidate := range list.candidates {
				if candidate.Desc != "Deploy prod" {
					continue
				}
				index = i
				if !candidate.SnippetSend || candidate.SnippetIndex != 0 {
					t.Fatalf("candidate = %+v, want a send row for snippet 0", candidate)
				}
				if candidate.ReplaceLine || candidate.Insert != "" {
					t.Fatalf("a send row types text: %+v", candidate)
				}
				if !candidate.Snippet || candidate.Text != tc.preview {
					t.Fatalf("send row = %+v, want %q", candidate, tc.preview)
				}
			}
			if index < 0 {
				t.Fatalf("the untypable quick command is not named: %v", listTexts(w))
			}
			before := w.shell.typed()
			list.selected = index
			w.state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: terminalHit(w.state, 0)})
			if got := w.shell.typed(); got != before+"\x15" {
				t.Fatalf("typed %q, want only the line clear", got)
			}
			if w.state.completion.list.active {
				t.Fatal("the completion list stayed open")
			}
			state := w.state
			if tc.variables {
				// The variable dialog is the confirmation: it asks for the
				// values and shows the resolved command before anything goes
				// out. The picker would only repeat that step.
				if state.modal != modalSnippetVariables {
					t.Fatalf("modal = %v, want the variable dialog", state.modal)
				}
				if state.snippetPrompt.snippetIndex != 0 || state.snippetPrompt.targetSessionID != w.session.ID {
					t.Fatalf("variable dialog for snippet %d/%d, want 0/%d",
						state.snippetPrompt.snippetIndex, state.snippetPrompt.targetSessionID, w.session.ID)
				}
				return
			}
			if state.modal != modalCommandPalette || !state.commandPalette.snippets {
				t.Fatal("the snippet send flow did not open")
			}
			palette := &state.commandPalette
			if palette.selected < 0 || palette.selected >= len(palette.visible) {
				t.Fatalf("the picker has no selected row: %d/%d", palette.selected, len(palette.visible))
			}
			if target := palette.entries[palette.visible[palette.selected]].target; target != hitSnippetSendList.At(0) {
				t.Fatalf("the picker selected %v, want the snippet row", target)
			}
			rows := 0
			for _, entry := range palette.entries {
				if entry.target == hitSnippetSendList.At(0) {
					rows++
				}
			}
			if rows != 1 {
				t.Fatalf("the picker lists the snippet %d times, want once", rows)
			}
		})
	}
}

// The picker opens the folder the snippet sits in, so the row it selects is the
// one the user asked for even when groups start closed.
func TestAnUntypableQuickCommandInAGroupIsSelectedInThePicker(t *testing.T) {
	w := newCompletionWorld(t)
	w.state.history.inlineOff = true // automatic-list mode
	w.state.snippets.list = []snippet{{Name: "Deploy prod", Command: "git log\nstatus", Group: "维护/系统"}}
	w.state.snippets.refreshSnippetGroups()
	w.type_("Deplo")
	waitCompletionList(t, w)
	list := &w.state.completion.list
	index := -1
	for i, candidate := range list.candidates {
		if candidate.SnippetSend {
			index = i
		}
	}
	if index < 0 {
		t.Fatalf("the grouped quick command is not named: %v", listTexts(w))
	}
	list.selected = index
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: terminalHit(w.state, 0)})
	palette := &w.state.commandPalette
	if palette.selected < 0 || palette.selected >= len(palette.visible) {
		t.Fatalf("the picker has no selected row: %d/%d", palette.selected, len(palette.visible))
	}
	if target := palette.entries[palette.visible[palette.selected]].target; target != hitSnippetSendList.At(0) {
		t.Fatalf("the picker selected %v, want the grouped snippet row", target)
	}
}

// The ghost stays quiet when two quick commands share a prefix, because it
// would have to guess. The list names both, so the same ambiguity is resolved
// where there is room for it (#1200).
func TestQuickCommandsSharingAPrefixAreAllListed(t *testing.T) {
	w := newCompletionWorld(t)
	w.state.history.inlineOff = true // automatic-list mode
	w.state.snippets.list = []snippet{
		{Name: "fetch all", Command: "git fetch --all"},
		{Name: "fetch prune", Command: "git fetch --prune"},
	}
	w.type_("git f")
	if rest, ok := w.state.commandGhost(w.session); ok {
		t.Fatalf("the ghost guessed %q", rest)
	}
	w.state.openCompletions()
	texts := listTexts(w)
	for _, want := range []string{"git fetch --all", "git fetch --prune"} {
		found := false
		for _, text := range texts {
			if text == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("the list = %v, missing %q", texts, want)
		}
	}
}

// A quick command that cannot be typed as it stands is the snippet picker's
// job, not the completion list's: accepting it would type an unresolved
// template or half a multi-line command.
func TestAnUntypableQuickCommandIsNotListed(t *testing.T) {
	for _, tc := range []struct {
		name    string
		command string
	}{
		{"templated", "git {{branch}}"},
		{"multi-line", "git log\nstatus"},
		{"secret", "git clone https://user:token@example.com/repo"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newCompletionWorld(t)
			w.state.history.inlineOff = true // automatic-list mode
			w.state.snippets.list = []snippet{{Name: tc.name, Command: tc.command}}
			w.type_("git ")
			w.state.openCompletions()
			for _, candidate := range w.state.completion.list.candidates {
				if candidate.Text == tc.command {
					t.Fatalf("the list offered the untypable quick command %q", tc.command)
				}
			}
		})
	}
}

// When the shell itself draws a grey line prediction after the cursor (fish,
// zsh-autosuggestions, PSReadLine), the inline ghost stays out of its way,
// while the completion list still opens and accepts candidates (#1562).
func TestTheListOpensAndAcceptsBesideAShellPrediction(t *testing.T) {
	w := newCompletionWorld(t)
	w.state.history.inlineOff = true // automatic-list mode
	w.shell.onWrite = func(p []byte) {
		s := string(p)
		w.shell.say(strings.ReplaceAll(s, "\r", "\r\n"))
		if strings.HasSuffix(s, "s") {
			w.shell.say("\x1b[90mtatus\x1b[0m\x1b[5D")
		} else if strings.HasSuffix(s, "tage") {
			w.shell.say("\x1b[90m --all\x1b[0m\x1b[6D")
		}
	}
	w.type_("git s")
	waitCompletionList(t, w)
	if !w.state.completion.list.auto || w.state.completion.list.candidates[0].Text != "stage" {
		t.Fatalf("list auto=%v candidates=%v", w.state.completion.list.auto, w.state.completion.list.candidates)
	}
	if rest, ok := w.state.commandGhost(w.session); ok {
		t.Fatalf("the inline ghost offered %q beside the shell's own prediction", rest)
	}
	before := w.shell.typed()
	w.state.Click(hitCompletionList.At(0))
	if got := w.shell.typed(); got != before+"tage" {
		t.Fatalf("typed %q, want %q", got, before+"tage")
	}
	w.state.Wake()
	if w.session.term.suggestionPending != nil {
		t.Fatal("suggestionPending was not reconciled beside the shell's prediction")
	}

	// Also verify explicit open and automatic list in a nested shell without OSC 133.
	w2 := newCompletionWorld(t)
	w2.state.history.inlineOff = true
	w2.enterNestedShell("root@host:~# ")
	w2.shell.onWrite = func(p []byte) {
		s := string(p)
		w2.shell.say(strings.ReplaceAll(s, "\r", "\r\n"))
		if strings.HasSuffix(s, "s") {
			w2.shell.say("\x1b[90mtatus\x1b[0m\x1b[5D")
		}
	}
	w2.type_("git s")
	waitCompletionList(t, w2)
	w2.state.openCompletions()
	if !w2.state.completion.list.active {
		t.Fatal("explicit open failed in a nested shell with shell prediction")
	}
}

// Tab belongs to the shell unless the user turned the cycle on: an open list
// closes and the key reaches the terminal.
func TestCompletionTabGoesToShellByDefault(t *testing.T) {
	w := newCompletionWorld(t)
	w.state.history.tabCycle = false
	w.type_("git ")
	w.state.openCompletions()
	if !w.state.completion.list.active {
		t.Skip("no list to test against")
	}
	result, handled := w.state.completionKey(gfx.KeyEvent{Key: gfx.KeyTab, Target: terminalHit(w.state, 0)})
	if handled || result.Handled || w.state.completion.list.active {
		t.Fatal("Tab was taken by the list instead of the shell")
	}
}

// Over SSH, readline echoes an in-place edit across multiple packets: backspaces
// (\b\x1b[K or \b before erasing) arrive ahead of the replacement suffix, so
// intermediate frames show prefixes of the previous candidate or characters to
// the right of the cursor. The Tab cycle must keep its candidate list open
// across every intermediate echo (#2228).
func TestCompletionTabCycleSurvivesChunkedShellEcho(t *testing.T) {
	for _, integrated := range []bool{true, false} {
		name := "integrated"
		if !integrated {
			name = "plain"
		}
		t.Run(name, func(t *testing.T) {
			w := newCompletionWorldWith(t, integrated)
			w.state.history.inlineOff = true // automatic-list mode
			w.type_("ca")
			waitCompletionList(t, w)
			list := &w.state.completion.list
			if len(list.candidates) < 3 {
				t.Fatalf("ca offered %d candidates", len(list.candidates))
			}
			rows := append([]completion.Candidate(nil), list.candidates...)
			base := w.line(t)

			var pendingChunks []string
			w.shell.onWrite = func(p []byte) {
				for _, r := range string(p) {
					switch r {
					case '\x7f', '\b':
						// Split cursor-left and erase-to-EOL across separate wakes,
						// as PTY/SSH reads from readline can.
						pendingChunks = append(pendingChunks, "\b", "\x1b[K")
					case '\r':
						pendingChunks = append(pendingChunks, "\r\n")
					default:
						pendingChunks = append(pendingChunks, string(r))
					}
				}
			}
			flushEcho := func() {
				for len(pendingChunks) > 0 {
					chunk := pendingChunks[0]
					pendingChunks = pendingChunks[1:]
					w.shell.say(chunk)
					w.state.Wake()
				}
			}

			for step := 0; step < 3; step++ {
				w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: terminalHit(w.state, 0)})
				flushEcho()
				if !list.active || !list.cycle.active {
					t.Fatalf("step %d (%q): list closed (active=%v cycle=%v)", step, rows[step].Text, list.active, list.cycle.active)
				}
				if list.selected != step {
					t.Fatalf("step %d: selected=%d, want %d", step, list.selected, step)
				}
				if got, want := w.line(t), base+rows[step].Insert; got != want {
					t.Fatalf("step %d: line=%q, want %q", step, got, want)
				}
			}
			if strings.Contains(w.shell.typed(), "\t") {
				t.Fatalf("Tab leaked to the shell: %q", w.shell.typed())
			}
		})
	}
}

// Pressing Tab faster than a remote SSH link echoes must advance through the
// candidates on every press instead of dropping presses or closing the list, and
// Enter or typing before the echo settles must act on the highlighted candidate.
func TestCompletionRapidTabPressesBeforeEcho(t *testing.T) {
	t.Run("coalesces in-flight steps", func(t *testing.T) {
		w := newCompletionWorld(t)
		w.state.history.inlineOff = true
		w.type_("ca")
		waitCompletionList(t, w)
		list := &w.state.completion.list
		if len(list.candidates) < 3 {
			t.Fatalf("ca offered %d candidates", len(list.candidates))
		}
		rows := append([]completion.Candidate(nil), list.candidates...)
		base := w.line(t)

		var wire []string
		w.shell.onWrite = func(p []byte) {
			wire = append(wire, completionShellEcho(string(p)))
		}
		deliverNext := func() {
			for len(wire) > 0 {
				batch := append([]string(nil), wire...)
				wire = nil
				for _, chunk := range batch {
					for i := 0; i < len(chunk); i++ {
						w.shell.say(chunk[i : i+1])
						w.state.Wake()
					}
				}
			}
		}

		// Three rapid Tab presses before any remote echo arrives.
		target := terminalHit(w.state, 0)
		w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: target})
		w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: target})
		w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: target})
		if !list.active || list.selected != 2 {
			t.Fatalf("after 3 rapid Tabs before echo: active=%v selected=%d, want selected=2", list.active, list.selected)
		}

		deliverNext()
		if !list.active || !list.cycle.active || list.selected != 2 {
			t.Fatalf("after echo settled: active=%v cycle=%v selected=%d", list.active, list.cycle.active, list.selected)
		}
		if got, want := w.line(t), base+rows[2].Insert; got != want {
			t.Fatalf("line=%q, want %q", got, want)
		}
	})

	t.Run("enter runs the highlighted row before echo arrives", func(t *testing.T) {
		w := newCompletionWorld(t)
		w.state.history.inlineOff = true
		w.type_("ca")
		waitCompletionList(t, w)
		list := &w.state.completion.list
		if len(list.candidates) < 2 {
			t.Fatalf("ca offered %d candidates", len(list.candidates))
		}
		rows := append([]completion.Candidate(nil), list.candidates...)
		base := w.line(t)

		var wire []string
		w.shell.onWrite = func(p []byte) {
			wire = append(wire, completionShellEcho(string(p)))
		}

		target := terminalHit(w.state, 0)
		w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: target})
		w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: target})
		w.state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: target})
		if list.active {
			t.Fatal("Enter left the list open")
		}
		for _, chunk := range wire {
			w.shell.say(chunk)
		}
		w.state.Wake()
		if !strings.HasSuffix(w.shell.typed(), "\r") {
			t.Fatalf("Enter did not submit the line: %q", w.shell.typed())
		}
		// Screen row 0 after prompt holds the submitted command before newline.
		rowText := w.session.term.screen.RowText(0)
		want := base + rows[1].Insert
		if !strings.HasSuffix(strings.TrimSpace(rowText), want) {
			t.Fatalf("submitted row=%q, want suffix %q", rowText, want)
		}
	})

	t.Run("typing continues the highlighted row before echo arrives", func(t *testing.T) {
		w := newCompletionWorld(t)
		w.state.history.inlineOff = true
		w.type_("ca")
		waitCompletionList(t, w)
		list := &w.state.completion.list
		if len(list.candidates) < 2 {
			t.Fatalf("ca offered %d candidates", len(list.candidates))
		}
		rows := append([]completion.Candidate(nil), list.candidates...)
		base := w.line(t)

		var wire []string
		w.shell.onWrite = func(p []byte) {
			wire = append(wire, completionShellEcho(string(p)))
		}

		target := terminalHit(w.state, 0)
		w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: target})
		w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: target})
		w.tick()
		w.state.typed(w.session, []byte(" --version"))
		for _, chunk := range wire {
			w.shell.say(chunk)
			w.state.Wake()
		}
		if got, want := w.line(t), base+rows[1].Insert+" --version"; got != want {
			t.Fatalf("line=%q, want %q", got, want)
		}
	})

	t.Run("click and arrows replace an in-flight row", func(t *testing.T) {
		w := newCompletionWorld(t)
		w.state.history.inlineOff = true
		w.type_("ca")
		waitCompletionList(t, w)
		list := &w.state.completion.list
		if len(list.candidates) < 3 {
			t.Fatalf("ca offered %d candidates", len(list.candidates))
		}
		rows := append([]completion.Candidate(nil), list.candidates...)
		base := w.line(t)

		var wire []string
		w.shell.onWrite = func(p []byte) {
			wire = append(wire, completionShellEcho(string(p)))
		}

		target := terminalHit(w.state, 0)
		w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: target})
		w.state.Key(gfx.KeyEvent{Key: gfx.KeyDown, Target: target})
		if list.selected != 1 {
			t.Fatalf("Down while echoing: selected=%d, want 1", list.selected)
		}
		w.state.Click(hitCompletionList.At(2))
		if list.active {
			t.Fatal("click left the list open")
		}
		for _, chunk := range wire {
			w.shell.say(chunk)
			w.state.Wake()
		}
		if got, want := w.line(t), base+rows[2].Insert; got != want {
			t.Fatalf("line=%q, want %q", got, want)
		}
	})

	t.Run("click after queued echo lands chooses the clicked row", func(t *testing.T) {
		w := newCompletionWorld(t)
		w.state.history.inlineOff = true
		w.type_("ca")
		waitCompletionList(t, w)
		list := &w.state.completion.list
		if len(list.candidates) < 3 {
			t.Fatalf("ca offered %d candidates", len(list.candidates))
		}
		rows := append([]completion.Candidate(nil), list.candidates...)
		base := w.line(t)

		var wire []string
		w.shell.onWrite = func(p []byte) {
			wire = append(wire, completionShellEcho(string(p)))
		}
		target := terminalHit(w.state, 0)
		w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: target})
		w.state.Key(gfx.KeyEvent{Key: gfx.KeyDown, Target: target})
		// First step's echo arrives in rx before Wake runs, then user clicks row 2.
		for _, chunk := range wire {
			w.shell.say(chunk)
		}
		wire = nil
		w.shell.onWrite = func(p []byte) {
			w.shell.say(completionShellEcho(string(p)))
		}

		w.state.Click(hitCompletionList.At(2))
		w.state.Wake()
		if got, want := w.line(t), base+rows[2].Insert; got != want {
			t.Fatalf("line=%q, want %q", got, want)
		}
	})

	t.Run("tab during un-echoed typing waits for the rebuilt list", func(t *testing.T) {
		w := newCompletionWorld(t)
		w.state.history.inlineOff = true
		w.type_("c")
		waitCompletionList(t, w)

		var wire []string
		w.shell.onWrite = func(p []byte) {
			wire = append(wire, completionShellEcho(string(p)))
		}
		// User types 'a' and immediately presses Tab before 'a' echoes back.
		w.tick()
		w.state.typed(w.session, []byte("a"))
		w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: terminalHit(w.state, 0)})
		if strings.Contains(w.shell.typed(), "\t") {
			t.Fatalf("Tab leaked to the shell while 'a' was echoing: %q", w.shell.typed())
		}
		for _, chunk := range wire {
			w.shell.say(chunk)
			w.state.Wake()
		}
		wire = nil
		if got := w.line(t); got != "ca" {
			t.Fatalf("stale candidate was typed over un-echoed input: line=%q, want %q", got, "ca")
		}
	})
}

// attachUTF8LineEcho simulates readline echoing UTF-8 wide characters (2 cells)
// and Ctrl+U line clears so tests with Chinese quick-command keywords match a
// real UTF-8 shell.
func attachUTF8LineEcho(w *completionWorld) {
	var buf []rune
	eraseRune := func(r rune) string {
		if r >= 0x80 {
			return "\b\b  \b\b"
		}
		return "\b \b"
	}
	w.shell.onWrite = func(p []byte) {
		var out strings.Builder
		for _, r := range string(p) {
			switch r {
			case '\x7f', '\b':
				if len(buf) > 0 {
					last := buf[len(buf)-1]
					buf = buf[:len(buf)-1]
					out.WriteString(eraseRune(last))
				}
			case '\x15':
				for i := len(buf) - 1; i >= 0; i-- {
					out.WriteString(eraseRune(buf[i]))
				}
				buf = nil
			case '\r':
				buf = nil
				out.WriteString("\r\n")
			default:
				buf = append(buf, r)
				out.WriteRune(r)
			}
		}
		w.shell.say(out.String())
	}
}

// Chinese-named quick commands that open the send flow (multi-line or templated)
// must still be reachable with Tab/Shift+Tab and confirmed with Enter (#2397).
func TestCompletionTabCyclesChineseQuickCommandSendRows(t *testing.T) {
	t.Run("only send row stays open on Tab and opens picker on Enter", func(t *testing.T) {
		w := newCompletionWorld(t)
		attachUTF8LineEcho(w)
		w.state.history.inlineOff = true
		w.state.snippets.list = []snippet{
			{Name: "更新系统并删除更新后的缓存", Command: "apt update && \\\napt clean"},
		}
		w.type_("缓存")
		waitCompletionList(t, w)
		list := &w.state.completion.list
		if len(list.candidates) != 1 || !list.candidates[0].SnippetSend {
			t.Fatalf("candidates = %+v, want 1 SnippetSend row", list.candidates)
		}

		target := terminalHit(w.state, 0)
		w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: target})
		w.state.Wake()
		if !list.active || list.selected != 0 {
			t.Fatalf("after Tab: active=%v selected=%d, want active=true selected=0", list.active, list.selected)
		}
		if got := w.line(t); got != "缓存" {
			t.Fatalf("after Tab line = %q, want %q", got, "缓存")
		}
		if strings.Contains(w.shell.typed(), "\t") {
			t.Fatalf("Tab leaked to the shell: %q", w.shell.typed())
		}

		before := w.shell.typed()
		w.state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: target})
		w.state.Wake()
		if list.active {
			t.Fatal("Enter left the completion list open")
		}
		if got := w.shell.typed(); got != before+"\x15" {
			t.Fatalf("Enter typed %q, want only line clear after %q", got, before)
		}
		if w.state.modal != modalCommandPalette || !w.state.commandPalette.snippets {
			t.Fatalf("modal = %v snippets=%v, want snippet picker", w.state.modal, w.state.commandPalette.snippets)
		}
	})

	t.Run("cycles between single-line and multi-line Chinese quick commands", func(t *testing.T) {
		w := newCompletionWorld(t)
		attachUTF8LineEcho(w)
		w.state.history.inlineOff = true
		w.state.snippets.list = []snippet{
			{Name: "查询历史命令", Command: "history"},
			{Name: "清除历史命令", Command: "history -c\nhistory -w"},
		}
		w.type_("历史")
		waitCompletionList(t, w)
		list := &w.state.completion.list
		if len(list.candidates) != 2 || list.candidates[0].SnippetSend || !list.candidates[1].SnippetSend {
			t.Fatalf("candidates = %+v, want [typable, SnippetSend]", list.candidates)
		}

		target := terminalHit(w.state, 0)
		// First Tab selects the single-line command and replaces the label on the line.
		w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: target})
		w.state.Wake()
		if !list.active || list.selected != 0 || w.line(t) != "history" {
			t.Fatalf("1st Tab: active=%v selected=%d line=%q", list.active, list.selected, w.line(t))
		}

		// Second Tab moves to the multi-line send row and restores the typed label.
		w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: target})
		w.state.Wake()
		if !list.active || list.selected != 1 || w.line(t) != "历史" {
			t.Fatalf("2nd Tab: active=%v selected=%d line=%q, want selected=1 line=%q", list.active, list.selected, w.line(t), "历史")
		}

		// Third Tab wraps back to the first row.
		w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: target})
		w.state.Wake()
		if !list.active || list.selected != 0 || w.line(t) != "history" {
			t.Fatalf("3rd Tab: active=%v selected=%d line=%q", list.active, list.selected, w.line(t))
		}

		// Shift+Tab steps back to the send row, and Enter opens the snippet picker on it.
		w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Modifiers: gfx.ModifierShift, Target: target})
		w.state.Wake()
		if !list.active || list.selected != 1 || w.line(t) != "历史" {
			t.Fatalf("Shift+Tab: active=%v selected=%d line=%q", list.active, list.selected, w.line(t))
		}
		before := w.shell.typed()
		w.state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: target})
		w.state.Wake()
		if list.active {
			t.Fatal("Enter left the completion list open")
		}
		if got := w.shell.typed(); got != before+"\x15" {
			t.Fatalf("Enter typed %q, want only line clear", got)
		}
		if w.state.modal != modalCommandPalette || !w.state.commandPalette.snippets {
			t.Fatalf("modal = %v snippets=%v, want snippet picker", w.state.modal, w.state.commandPalette.snippets)
		}
		palette := &w.state.commandPalette
		if targetID := palette.entries[palette.visible[palette.selected]].target; targetID != hitSnippetSendList.At(1) {
			t.Fatalf("picker selected %v, want snippet 1", targetID)
		}
	})

	t.Run("templated quick command selected by Tab opens variable dialog on Enter", func(t *testing.T) {
		w := newCompletionWorld(t)
		attachUTF8LineEcho(w)
		w.state.history.inlineOff = true
		w.state.snippets.list = []snippet{
			{Name: "部署服务", Command: "deploy --env {{env}}"},
		}
		w.type_("部署")
		waitCompletionList(t, w)
		target := terminalHit(w.state, 0)
		w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: target})
		w.state.Wake()
		if !w.state.completion.list.active || w.state.completion.list.selected != 0 {
			t.Fatalf("after Tab: active=%v selected=%d", w.state.completion.list.active, w.state.completion.list.selected)
		}
		w.state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: target})
		w.state.Wake()
		if w.state.modal != modalSnippetVariables {
			t.Fatalf("modal = %v, want modalSnippetVariables", w.state.modal)
		}
		if w.state.snippetPrompt.snippetIndex != 0 {
			t.Fatalf("snippetIndex = %d, want 0", w.state.snippetPrompt.snippetIndex)
		}
	})

	t.Run("arrow keys follow send rows during active Tab cycle", func(t *testing.T) {
		w := newCompletionWorld(t)
		attachUTF8LineEcho(w)
		w.state.history.inlineOff = true
		w.state.snippets.list = []snippet{
			{Name: "查询历史命令", Command: "history"},
			{Name: "清除历史命令", Command: "history -c\nhistory -w"},
		}
		w.type_("历史")
		waitCompletionList(t, w)
		list := &w.state.completion.list
		target := terminalHit(w.state, 0)

		w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: target})
		w.state.Wake()
		if list.selected != 0 || w.line(t) != "history" {
			t.Fatalf("after Tab: selected=%d line=%q", list.selected, w.line(t))
		}
		w.state.Key(gfx.KeyEvent{Key: gfx.KeyDown, Target: target})
		w.state.Wake()
		if !list.active || list.selected != 1 || w.line(t) != "历史" {
			t.Fatalf("after Down: active=%v selected=%d line=%q", list.active, list.selected, w.line(t))
		}
		w.state.Key(gfx.KeyEvent{Key: gfx.KeyUp, Target: target})
		w.state.Wake()
		if !list.active || list.selected != 0 || w.line(t) != "history" {
			t.Fatalf("after Up: active=%v selected=%d line=%q", list.active, list.selected, w.line(t))
		}
	})

	t.Run("rapid Tab onto send row before echo opens picker on Enter", func(t *testing.T) {
		w := newCompletionWorld(t)
		attachUTF8LineEcho(w)
		w.state.history.inlineOff = true
		w.state.snippets.list = []snippet{
			{Name: "查询历史命令", Command: "history"},
			{Name: "清除历史命令", Command: "history -c\nhistory -w"},
		}
		w.type_("历史")
		waitCompletionList(t, w)

		// Defer shell echo to simulate an in-flight edit over SSH.
		var wire []string
		prevWrite := w.shell.onWrite
		w.shell.onWrite = func(p []byte) {
			wire = append(wire, string(p))
		}
		target := terminalHit(w.state, 0)
		w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: target})
		w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: target})
		if list := &w.state.completion.list; !list.active || list.selected != 1 {
			t.Fatalf("after 2 rapid Tabs: active=%v selected=%d, want selected=1", list.active, list.selected)
		}
		w.state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: target})
		for _, chunk := range wire {
			prevWrite([]byte(chunk))
		}
		w.state.Wake()
		if w.state.completion.list.active {
			t.Fatal("Enter left the completion list open")
		}
		if w.state.modal != modalCommandPalette || !w.state.commandPalette.snippets {
			t.Fatalf("modal = %v snippets=%v, want snippet picker", w.state.modal, w.state.commandPalette.snippets)
		}
		palette := &w.state.commandPalette
		if targetID := palette.entries[palette.visible[palette.selected]].target; targetID != hitSnippetSendList.At(1) {
			t.Fatalf("picker selected %v, want snippet 1", targetID)
		}
	})

	t.Run("queued echo drained on Enter does not rewrite base before clearing", func(t *testing.T) {
		w := newCompletionWorld(t)
		attachUTF8LineEcho(w)
		w.state.history.inlineOff = true
		w.state.snippets.list = []snippet{
			{Name: "查询历史命令", Command: "history"},
			{Name: "清除历史命令", Command: "history -c\nhistory -w"},
		}
		w.type_("历史")
		waitCompletionList(t, w)

		// Defer echo during the two rapid Tab presses, then queue the first
		// step's echo into rx without pumping Wake before Enter runs.
		var wire []string
		prevWrite := w.shell.onWrite
		w.shell.onWrite = func(p []byte) {
			wire = append(wire, string(p))
		}
		target := terminalHit(w.state, 0)
		w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: target})
		w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: target})
		for _, chunk := range wire {
			prevWrite([]byte(chunk))
		}
		wire = nil
		w.shell.onWrite = prevWrite

		before := w.shell.typed()
		w.state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: target})
		w.state.Wake()
		if got := w.shell.typed(); got != before+"\x15" {
			t.Fatalf("Enter typed %q, want only Ctrl+U after %q", got, before)
		}
		if w.state.modal != modalCommandPalette || !w.state.commandPalette.snippets {
			t.Fatalf("modal = %v snippets=%v, want snippet picker", w.state.modal, w.state.commandPalette.snippets)
		}
	})

	t.Run("manual open starting on highlighted send row advances on first Tab", func(t *testing.T) {
		w := newCompletionWorld(t)
		attachUTF8LineEcho(w)
		w.state.snippets.list = []snippet{
			{Name: "清除历史命令", Command: "history -c\nhistory -w"},
			{Name: "查询历史命令", Command: "history"},
		}
		w.type_("历史")
		w.state.openCompletions()
		list := &w.state.completion.list
		if !list.active || list.selected != 0 || !list.candidates[0].SnippetSend {
			t.Fatalf("manual list: active=%v selected=%d candidates=%+v", list.active, list.selected, list.candidates)
		}
		target := terminalHit(w.state, 0)
		w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: target})
		w.state.Wake()
		if !list.active || list.selected != 1 || w.line(t) != "history" {
			t.Fatalf("1st Tab on manual send row: active=%v selected=%d line=%q, want selected=1 line=history", list.active, list.selected, w.line(t))
		}
	})

	t.Run("chunked SSH echo across UTF-8 label and send row in integrated and plain shells", func(t *testing.T) {
		for _, integrated := range []bool{true, false} {
			name := "integrated"
			if !integrated {
				name = "plain"
			}
			t.Run(name, func(t *testing.T) {
				w := newCompletionWorldWith(t, integrated)
				w.state.history.inlineOff = true
				w.state.snippets.list = []snippet{
					{Name: "查询历史命令", Command: "history"},
					{Name: "清除历史命令", Command: "history -c\nhistory -w"},
				}

				var buf []rune
				var pendingChunks []string
				w.shell.onWrite = func(p []byte) {
					for _, r := range string(p) {
						switch r {
						case '\x7f', '\b':
							if len(buf) > 0 {
								last := buf[len(buf)-1]
								buf = buf[:len(buf)-1]
								if last >= 0x80 {
									pendingChunks = append(pendingChunks, "\b\b", "\x1b[K")
								} else {
									pendingChunks = append(pendingChunks, "\b", "\x1b[K")
								}
							}
						case '\r':
							buf = nil
							pendingChunks = append(pendingChunks, "\r\n")
						default:
							buf = append(buf, r)
							pendingChunks = append(pendingChunks, string(r))
						}
					}
				}
				flushEcho := func() {
					for len(pendingChunks) > 0 {
						chunk := pendingChunks[0]
						pendingChunks = pendingChunks[1:]
						w.shell.say(chunk)
						w.state.Wake()
					}
				}

				w.tick()
				w.state.typed(w.session, []byte("历史"))
				flushEcho()
				waitCompletionList(t, w)
				list := &w.state.completion.list
				target := terminalHit(w.state, 0)

				w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: target})
				flushEcho()
				if !list.active || list.selected != 0 || w.line(t) != "history" {
					t.Fatalf("step 1: active=%v selected=%d line=%q", list.active, list.selected, w.line(t))
				}

				w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: target})
				flushEcho()
				if !list.active || list.selected != 1 || w.line(t) != "历史" {
					t.Fatalf("step 2: active=%v selected=%d line=%q", list.active, list.selected, w.line(t))
				}

				w.state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Target: target})
				flushEcho()
				if !list.active || list.selected != 0 || w.line(t) != "history" {
					t.Fatalf("step 3: active=%v selected=%d line=%q", list.active, list.selected, w.line(t))
				}
			})
		}
	})
}
