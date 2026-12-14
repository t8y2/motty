package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/completion"
	"motty/internal/pathcomp"
	"motty/internal/sshconn"
)

// pathWorld is a live session with a trusted prompt, a known directory and a
// server whose files are a fixed listing.
func newPathWorld(t *testing.T) (*completionWorld, *workbenchSFTPRemote) {
	t.Helper()
	w := newCompletionWorld(t)
	remote := &workbenchSFTPRemote{
		cwd: "/home/test",
		entries: map[string][]os.FileInfo{
			"/home/test": {
				workbenchFileInfo{name: "notes.txt", size: 11, mode: 0o644, when: time.Unix(1_700_000_000, 0)},
				workbenchFileInfo{name: "docs", mode: os.ModeDir | 0o755, when: time.Unix(1_700_000_100, 0)},
				workbenchFileInfo{name: ".hidden", size: 1, mode: 0o644, when: time.Unix(1_700_000_150, 0)},
			},
			"/home/test/docs": {
				workbenchFileInfo{name: "guide.md", size: 7, mode: 0o644, when: time.Unix(1_700_000_200, 0)},
			},
		},
		files: map[string][]byte{},
	}
	w.conn.sftp = remote
	w.session.startDirectory = "/home/test"
	// Automatic-list mode: these tests are about the list opening on its own.
	w.state.history.inlineOff = true
	return w, remote
}

// waitCompletionList pumps the window until the list opens. The directory read
// runs on the session's own worker, so the test has to let it land.
func waitCompletionList(t *testing.T, w *completionWorld) {
	t.Helper()
	deadline := time.Now().Add(waitBudget())
	for time.Now().Before(deadline) {
		w.state.Wake()
		if list := &w.state.completion.list; list.active && !list.loading {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("the completion list did not open: loading=%v candidates=%d",
		w.state.completion.list.loading, len(w.state.completion.list.candidates))
}

func listTexts(w *completionWorld) []string {
	texts := make([]string, len(w.state.completion.list.candidates))
	for index, candidate := range w.state.completion.list.candidates {
		texts[index] = candidate.Text
	}
	return texts
}

func TestPathCompletionOpensAutomaticallyAndOffersTheDirectory(t *testing.T) {
	w, _ := newPathWorld(t)
	w.type_("cd ")
	waitCompletionList(t, w)
	if !w.state.completion.list.auto {
		t.Fatal("the list was not the automatic one")
	}
	got := strings.Join(listTexts(w), ",")
	if got != "docs/" {
		t.Fatalf("candidates = %q, want only the folders a cd can enter", got)
	}
	if w.state.completion.list.candidates[0].Kind != completion.KindPath {
		t.Fatalf("candidate kind = %v", w.state.completion.list.candidates[0].Kind)
	}
	if w.state.completion.list.selected != -1 {
		t.Fatalf("the automatic list preselected row %d", w.state.completion.list.selected)
	}
}

func TestPathCompletionWithFilePanelAndFollowingOff(t *testing.T) {
	for _, opening := range []string{"before-input", "during-input"} {
		t.Run(opening, func(t *testing.T) {
			w, _ := newPathWorld(t)
			w.state.sftpFollowOff = true
			w.state.Resize(gfx.Size{Width: 1400, Height: 900})
			if opening == "during-input" {
				w.type_("cd ")
				waitCompletionList(t, w)
			}
			w.state.Click(hitSFTPOpen)
			waitSFTP(t, w.state, w.session, func(view *sftpView) bool { return !view.busy })
			if !w.state.filesPanelShown() {
				t.Fatal("file panel did not open")
			}
			// The fake shell does not react to SIGWINCH. Redraw the prompt
			// and existing input as Readline would after the panel resizes it.
			line := ""
			if opening == "during-input" {
				line = "cd "
			}
			w.shell.say("\r\x1b[K$ " + folderSyncMarker(w.session, "B") + line)
			w.state.Wake()
			if opening == "before-input" {
				w.type_("cd ")
			} else {
				w.type_("d")
			}
			waitCompletionList(t, w)
			if got := strings.Join(listTexts(w), ","); got != "docs/" {
				t.Fatalf("directory candidates with file following off = %q", got)
			}
			var canvas gfx.Canvas
			w.state.Paint(&canvas, w.state.viewport)
			if _, ok := hitByID(&canvas, hitCompletionList.At(0)); !ok {
				t.Fatal("directory candidates exist but are not painted beside the file panel")
			}
		})
	}
}

func TestPathCompletionWithFilePanelThroughWindowInput(t *testing.T) {
	w, _ := newPathWorld(t)
	driver := sftpPathFocusDriver(t, w.state)
	clickSFTPPathFocusHit(t, driver, hitSFTPOpen)
	waitSFTP(t, w.state, w.session, func(view *sftpView) bool { return !view.busy })
	if err := driver.Advance(0); err != nil {
		t.Fatal(err)
	}
	clickSFTPPathFocusHit(t, driver, contextID(hitSFTPFollowToggle))
	if !w.state.sftpFollowOff {
		t.Fatal("file panel following did not turn off")
	}
	w.state.navigateSFTPDirectory(w.session.files, "/home/test/docs")
	waitSFTP(t, w.state, w.session, func(view *sftpView) bool { return !view.busy })
	if err := driver.Advance(0); err != nil {
		t.Fatal(err)
	}
	clickSFTPPathFocusHit(t, driver, terminalTestHit(w.state, w.session))
	// Type part of the command before the redraw: a redraw on an empty prompt
	// says nothing about the prompt proof of an input already on the line.
	for _, input := range []string{"c", "d"} {
		w.tick()
		if err := driver.Type(input); err != nil {
			t.Fatal(err)
		}
		if err := driver.Advance(0); err != nil {
			t.Fatal(err)
		}
	}
	// The fake shell must redraw after the window and file panel resize it,
	// with the typed line on screen, as readline repaints PS1 and the buffer.
	w.shell.say("\r\x1b[K$ " + folderSyncMarker(w.session, "B") + "cd")
	w.state.Wake()
	w.tick()
	if err := driver.Type(" "); err != nil {
		t.Fatal(err)
	}
	if err := driver.Advance(0); err != nil {
		t.Fatal(err)
	}
	// The directory read runs on the session's worker. Wait for it to land,
	// as the other path tests do: the frame below must show a list that is
	// already resolved, not one the scheduler happened to finish in time.
	waitCompletionList(t, w)
	// The rows are painted, not just resolved: a frame has to reach the
	// driver for the list to be in its snapshot. Advance(0) does not run one.
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	if err := driver.Advance(time.Millisecond); err != nil {
		t.Fatal(err)
	}
	hitOf(t, driver, hitCompletionList.At(0))
	if got := strings.Join(listTexts(w), ","); got != "docs/" {
		t.Fatalf("completion followed file panel instead of shell: %q", got)
	}
}

func TestPathCompletionSurvivesShellRedrawWhenFilePanelOpens(t *testing.T) {
	w, remote := newPathWorld(t)
	w.state.sftpFollowOff = true
	w.state.Resize(gfx.Size{Width: 1400, Height: 900})
	remote.entries["/"] = remote.entries["/home/test"]
	w.type_("cd /")
	waitCompletionList(t, w)
	w.state.Click(hitSFTPOpen)
	waitSFTP(t, w.state, w.session, func(view *sftpView) bool { return !view.busy })
	// Readline redraws PS1 on SIGWINCH. The end-of-prompt marker is part of
	// PS1, but PROMPT_COMMAND does not run: there is no new A or C marker.
	w.shell.say("\r\x1b[K$ " + folderSyncMarker(w.session, "B") + "cd /")
	w.state.Wake()
	if line := w.line(t); line != "cd /" {
		t.Fatalf("redrawn command = %q", line)
	}
	if !w.state.inputGuardAvailable(w.session) {
		t.Fatal("redrawing the current prompt revoked shell input ownership")
	}
	if !w.state.completion.list.active {
		t.Fatal("redrawing the current prompt closed directory completion")
	}
	if w.session.term.promptReady || !w.session.term.promptDirty {
		t.Fatal("redrawing a typed line authorized automatic directory changes")
	}
	w.state.Click(hitSFTPFollowToggle)
	w.state.Wake()
	if !w.state.completion.list.active {
		t.Fatal("changing file following closed directory completion after redraw")
	}
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyDown, Target: terminalHit(w.state, 0)})
	before := w.shell.typed()
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: terminalHit(w.state, 0)})
	if got := w.shell.typed(); got != before+"docs/" {
		t.Fatalf("directory acceptance after redraw = %q", got[len(before):])
	}
}

// A press chooses a row; it must not move keyboard focus off the terminal, or
// the next keystroke would go nowhere.
func TestCompletionRowsKeepTheTerminalFocus(t *testing.T) {
	w, _ := newPathWorld(t)
	w.type_("cd ")
	waitCompletionList(t, w)
	var canvas gfx.Canvas
	w.state.Paint(&canvas, gfx.Size{Width: 900, Height: 600})
	hit, ok := hitByID(&canvas, hitCompletionList.At(0))
	if !ok {
		t.Fatal("the first row is not painted")
	}
	if hit.Focusable {
		t.Fatal("a press on a completion row would take the terminal's focus")
	}
}

func TestPathCompletionOpensBeforeTheSpace(t *testing.T) {
	w, _ := newPathWorld(t)
	w.type_("cd")
	waitCompletionList(t, w)
	got := strings.Join(listTexts(w), ",")
	if got != "docs/" {
		t.Fatalf("candidates = %q", got)
	}
	before := w.shell.typed()
	w.state.Click(hitCompletionList.At(0))
	if got := w.shell.typed(); got != before+" docs/" {
		t.Fatalf("accepted %q, want the separator and the folder", got[len(before):])
	}
}

func TestCompletionAutoOpensForACommandArgument(t *testing.T) {
	w, _ := newPathWorld(t)
	w.type_("git s")
	waitCompletionList(t, w)
	list := &w.state.completion.list
	if !list.auto {
		t.Fatal("the automatic list did not open for a command argument")
	}
	for _, candidate := range list.candidates {
		if candidate.Kind == completion.KindPath {
			t.Fatalf("a command argument offered a path: %+v", candidate)
		}
	}
}

func TestPathCompletionInsertsOnlyTheUnfinishedSuffix(t *testing.T) {
	w, _ := newPathWorld(t)
	w.type_("cat no")
	waitCompletionList(t, w)
	if texts := listTexts(w); len(texts) != 1 || texts[0] != "notes.txt" {
		t.Fatalf("candidates = %v", texts)
	}
	before := w.shell.typed()
	w.state.Click(hitCompletionList.At(0))
	if got := w.shell.typed(); got != before+"tes.txt" {
		t.Fatalf("typed %q, want the missing suffix only", got[len(before):])
	}
}

func TestPathCompletionInsideALiteralTildeDirectory(t *testing.T) {
	w, remote := newPathWorld(t)
	remote.entries["/home/test/~drafts"] = []os.FileInfo{
		workbenchFileInfo{name: "guide.md", mode: 0o644},
	}
	w.type_(`cat \~drafts/gu`)
	waitCompletionList(t, w)
	if texts := listTexts(w); len(texts) != 1 || texts[0] != "~drafts/guide.md" {
		t.Fatalf("candidates = %v, want the file from the literal directory", texts)
	}
}

func TestPathCompletionDismissalDistinguishesHomeFromLiteralTilde(t *testing.T) {
	w, remote := newPathWorld(t)
	w.session.term.reportedHome = "/home/test/docs"
	remote.entries["/home/test/~"] = []os.FileInfo{
		workbenchFileInfo{name: "guest.md", mode: 0o644},
	}
	w.type_("cat ~/gu")
	waitCompletionList(t, w)
	if texts := listTexts(w); len(texts) != 1 || texts[0] != "~/guide.md" {
		t.Fatalf("candidates = %v, want the file from the home directory", texts)
	}
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyEscape, Target: terminalHit(w.state, 0)})
	w.type_("\x7f\x7f\x7f\x7f" + `\~/gu`)
	waitCompletionList(t, w)
	if texts := listTexts(w); len(texts) != 1 || texts[0] != "~/guest.md" {
		t.Fatalf("candidates = %v, want the file from the literal directory", texts)
	}
}

func TestPathCompletionEnterRunsWhatWasTyped(t *testing.T) {
	w, _ := newPathWorld(t)
	w.type_("cd ")
	waitCompletionList(t, w)
	before := w.shell.typed()
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: terminalHit(w.state, 0)})
	if got := w.shell.typed(); got != before+"\r" {
		t.Fatalf("Enter typed %q; it must run the line, not accept the first row", got[len(before):])
	}
	if w.state.completion.list.active {
		t.Fatal("the list stayed open")
	}
}

func TestPathCompletionAcceptanceHoldsTheMenuUntilTheNextKey(t *testing.T) {
	w, _ := newPathWorld(t)
	w.type_("cd ")
	waitCompletionList(t, w)
	w.state.Click(hitCompletionList.At(0))
	if got := w.shell.typed(); !strings.HasSuffix(got, "docs/") {
		t.Fatalf("typed %q", got)
	}
	// The echo of the accepted suffix must not reopen the menu: the next Enter
	// runs `cd docs/`, it is not swallowed by a fresh list.
	for index := 0; index < 10; index++ {
		w.state.Wake()
		time.Sleep(time.Millisecond)
	}
	if w.state.completion.list.active {
		t.Fatal("the menu reopened on its own echo")
	}
	before := w.shell.typed()
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: terminalHit(w.state, 0)})
	if got := w.shell.typed(); got != before+"\r" {
		t.Fatalf("the second Enter typed %q", got[len(before):])
	}
}

func TestPathCompletionEscapeDismissesTheSameDirectory(t *testing.T) {
	w, _ := newPathWorld(t)
	w.type_("cd ")
	waitCompletionList(t, w)
	w.state.Key(gfx.KeyEvent{Key: gfx.KeyEscape, Target: terminalHit(w.state, 0)})
	if w.state.completion.list.active {
		t.Fatal("Escape left the list open")
	}
	// Typing more of the same argument, in the same directory, stays quiet.
	w.type_("do")
	for index := 0; index < 10; index++ {
		w.state.Wake()
		time.Sleep(time.Millisecond)
	}
	if w.state.completion.list.active {
		t.Fatal("the dismissed directory reopened")
	}
	// A new prompt is a new context. Its report ends with a new input guard
	// epoch, which the dismissal is scoped to.
	w.session.term.inputGuard.epoch++
	waitCompletionList(t, w)
}

func TestPathCompletionExplicitOpenShowsLoadingAndPaths(t *testing.T) {
	w, remote := newPathWorld(t)
	// Hold the read inside the server so the loading row is observable
	// without depending on timing.
	release := make(chan struct{})
	remote.onRead = func(string) { <-release }
	w.type_("cat ")
	w.state.closeCompletionList()
	w.state.openCompletions()
	if !w.state.completion.list.active || !w.state.completion.list.loading {
		t.Fatalf("explicit open = active %v loading %v", w.state.completion.list.active, w.state.completion.list.loading)
	}
	close(release)
	waitCompletionList(t, w)
	if w.state.completion.list.loading {
		t.Fatal("the list stayed in its loading state")
	}
	got := strings.Join(listTexts(w), ",")
	if !strings.Contains(got, "notes.txt") || !strings.Contains(got, "docs/") {
		t.Fatalf("candidates = %q", got)
	}
}

func TestPathCompletionUnreadableDirectoryFailsQuietly(t *testing.T) {
	w, remote := newPathWorld(t)
	remote.unreadable = map[string]bool{"/home/test": true}
	w.type_("cd ")
	for index := 0; index < 20; index++ {
		w.state.Wake()
		time.Sleep(time.Millisecond)
	}
	if w.state.completion.list.active {
		t.Fatal("an unreadable directory opened a menu")
	}
	if len(remote.reads) > 1 {
		t.Fatalf("the directory was read %d times for one prompt", len(remote.reads))
	}
}

func TestPathCompletionClosesItsReaderWithTheSession(t *testing.T) {
	w, remote := newPathWorld(t)
	w.type_("cd ")
	waitCompletionList(t, w)
	w.state.closeCompletionPath(w.session)
	if w.state.completion.list.active {
		t.Fatal("the list survived its session's reader")
	}
	deadline := time.Now().Add(waitBudget())
	for !remote.isClosed() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if !remote.isClosed() {
		t.Fatal("the SFTP channel stayed open")
	}
}

func TestPathSuggestionRevalidatesTheEscapedAlphabet(t *testing.T) {
	w, _ := newPathWorld(t)
	w.type_("cat ")
	before := w.shell.typed()
	w.state.sendPathSuggestion(w.session, "a b")
	if w.shell.typed() != before {
		t.Fatal("a raw space reached the shell")
	}
	w.state.sendPathSuggestion(w.session, `a\ b`)
	if got := w.shell.typed(); got != before+`a\ b` {
		t.Fatalf("escaped suffix typed %q", got[len(before):])
	}
	// The one separator a bare command needs is supplied by the completion; a
	// second raw space is still refused.
	before = w.shell.typed()
	w.state.sendPathSuggestion(w.session, ` docs/`)
	if got := w.shell.typed(); got != before+` docs/` {
		t.Fatalf("separator suffix typed %q", got[len(before):])
	}
	before = w.shell.typed()
	w.state.sendPathSuggestion(w.session, ` a b`)
	if w.shell.typed() != before {
		t.Fatal("a raw space after the separator reached the shell")
	}
}

func TestLocalPathDirectorySortsFoldersFirstAndListsNames(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	entries, err := readLocalPathDirectory(filepath.ToSlash(dir), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].Name != "docs" || !entries[0].Dir || entries[1].Name != "notes.txt" || entries[1].Dir {
		t.Fatalf("entries = %+v", entries)
	}
}

func TestPathCandidatesKeepWhatTheTypedBaseMatches(t *testing.T) {
	ctx, ok := pathcomp.Parse("cat ~/no")
	if !ok || !ctx.Path || !ctx.Home {
		t.Fatalf("home line parsed as %+v ok=%v", ctx, ok)
	}
	candidates := pathcomp.Candidates(ctx, []pathcomp.Entry{{Name: "notes.txt"}, {Name: "other"}})
	if len(candidates) != 1 || candidates[0].Insert != "tes.txt" || candidates[0].Text != "~/notes.txt" {
		t.Fatalf("candidates = %+v", candidates)
	}
}

func TestPathCompletionOnTheFirstInjectedPrompt(t *testing.T) {
	w, _ := newPathWorld(t)
	terminal := w.session.term
	terminal.resetFolderSync()
	w.session.startDirectory = ""
	token := terminal.folderToken
	ready := sshconn.IntegrationReadyMarker(token)
	terminal.injection = terminalInjection{phase: injectionSuppressing, token: token, marker: ready}
	w.shell.say(folderSyncMarker(w.session, "C") + string(ready) +
		folderSyncMarker(w.session, "A") +
		"\x1b]777;motty-input;" + token + ";utf8;\x07\x1b]7;file://box/home/test\x07$ " +
		folderSyncMarker(w.session, "B"))
	w.state.Wake()
	w.type_("cd ")
	waitCompletionList(t, w)
	if got := strings.Join(listTexts(w), ","); got != "docs/" {
		t.Fatalf("first prompt candidates = %q, want docs/", got)
	}
}

// A shell that reports its prompt (OSC 133 A/B) but no command start yet — the
// first prompt of zsh or a local shell; bash keeps command reporting through
// its activation, and PowerShell names paths in a form this reader does not
// take — must still offer path completion from its own reported directory. The
// nested-shell guard (#783) must not treat that first prompt as a child shell
// whose directory belongs to the parent (#2722).
func TestPathCompletionOnTheFirstPromptWithoutCommandStart(t *testing.T) {
	w, _ := newPathWorld(t)
	terminal := w.session.term
	terminal.resetFolderSync()
	w.session.startDirectory = ""
	token := terminal.folderToken
	ready := sshconn.IntegrationReadyMarker(token)
	terminal.injection = terminalInjection{phase: injectionSuppressing, token: token, marker: ready}
	// No folderSyncMarker("C"): the prompt is announced but no command has run.
	w.shell.say(string(ready) +
		folderSyncMarker(w.session, "A") +
		"\x1b]777;motty-input;" + token + ";utf8;\x07\x1b]7;file://box/home/test\x07$ " +
		folderSyncMarker(w.session, "B"))
	w.state.Wake()
	if terminal.commandReporting {
		t.Fatal("fixture reported a command start; the first prompt must not")
	}
	w.type_("cd ")
	waitCompletionList(t, w)
	if got := strings.Join(listTexts(w), ","); got != "docs/" {
		t.Fatalf("first prompt candidates = %q, want docs/", got)
	}
}
