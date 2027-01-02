package workbench

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"motty/internal/cmdhistory"
	"motty/internal/completion"
	"motty/internal/pathcomp"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
)

func TestCompletionHistoryRemoveDeletesOnlyTheDisplayedHistoryEntry(t *testing.T) {
	const (
		prefix = "motty-history-3461"
		local  = prefix + "-local"
		merged = prefix + "-merged"
		other  = "another command"
		peer   = "another-host"
	)
	for _, tc := range []struct {
		name, command      string
		wantHost, wantPeer []string
		capHost            bool
	}{
		{"host", local, []string{other}, []string{local, merged, other}, false},
		{"merged", merged, []string{local, other}, []string{local, other}, false},
		{"host outside row cap", local, []string{other}, []string{local, merged, other}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, shell, advance := shellSuggestionSession(t)
			session, _ := state.sessionByIDPointer(state.activeSessionID)
			host := historyKey(session)
			state.history.on = true
			store := state.historyStore()
			commandsByHost := map[string][]string{host: {local, other}, peer: {local, merged, other}}
			if tc.capHost {
				for index := range completionHistoryRows {
					command := prefix + "-new-" + strconv.Itoa(index)
					commandsByHost[host] = append(commandsByHost[host], command)
					tc.wantHost = append(tc.wantHost, command)
				}
			}
			for key, commands := range commandsByHost {
				for index, command := range commands {
					err := store.RecordExecution(cmdhistory.Execution{Host: key, Command: command, ID: key + strconv.Itoa(index), At: time.Now()})
					if err != nil {
						t.Fatal(err)
					}
				}
			}
			state.history.ghost = make(map[string][]cmdhistory.Entry)
			for _, key := range []string{host, ""} {
				entries, err := store.List(key)
				if err != nil {
					t.Fatal(err)
				}
				state.history.ghost[key] = entries
			}
			if tc.capHost {
				for _, entry := range cmdhistory.SuggestAllFull(state.history.ghost[host], prefix, completionHistoryRows) {
					if entry.Command == local {
						t.Fatal("test command must fall outside the displayed host rows")
					}
				}
			}
			echoCompletionLine(shell)
			advance(100 * time.Millisecond)
			typeTerminalText(state, prefix)
			state.Wake()
			size := gfx.Size{Width: 900, Height: 700}
			var canvas gfx.Canvas
			state.Paint(&canvas, size)
			list := &state.completion.list
			var remove gfx.ID
			for _, row := range list.historyRemoves {
				if row.command == tc.command {
					remove = row.id
					wantScope := host
					if tc.command == merged {
						wantScope = ""
					}
					if row.host != wantScope {
						t.Fatalf("delete scope for %q = %q, want %q", tc.command, row.host, wantScope)
					}
				}
			}
			hit, ok := hitByID(&canvas, remove)
			if remove.IsZero() || !ok || hit.Role != gfx.RoleButton || hit.Focusable {
				t.Fatalf("want a non-focus-stealing delete button for %q, got %+v", tc.command, hit)
			}
			// Keyboard/terminal input remains untouched, even if the pointer
			// action arrives after the list has been rebuilt.
			before := shell.typed()
			list.candidates = slices.Clone(list.candidates)
			for index := range list.candidates {
				if list.candidates[index].Text == tc.command {
					list.candidates[index].Text = other
				}
			}
			state.Click(remove)
			if !list.active {
				t.Fatal("a stale button removed a history entry")
			}
			state.completionRebuild(session)
			config := state.WindowConfig(app.Config{
				Title: "Completion history", Width: 900, Height: 700, Tree: Tree(),
				Paint: state.Paint, OnPointer: state.Pointer, OnResize: state.Resize,
			})
			view, err := headless.Open(config, nil, headless.Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer view.Close()
			remove = gfx.ID{}
			for _, row := range list.historyRemoves {
				if row.command == tc.command {
					remove = row.id
				}
			}
			button, ok := hitByIDSnapshot(view.Snapshot().Hits, remove)
			if remove.IsZero() || !ok {
				t.Fatalf("delete button for %q is missing", tc.command)
			}
			bounds := button.Bounds
			if err := view.Click(bounds.X+bounds.Width/2, bounds.Y+bounds.Height/2); err != nil {
				t.Fatal(err)
			}
			if got := shell.typed(); got != before {
				t.Fatalf("delete sent %q to the shell", got[len(before):])
			}
			if list.active || state.history.ghost != nil {
				t.Fatal("delete left stale history suggestions")
			}
			for key, want := range map[string][]string{host: tc.wantHost, peer: tc.wantPeer} {
				entries, err := store.List(key)
				if err != nil {
					t.Fatal(err)
				}
				var got []string
				for _, entry := range entries {
					got = append(got, entry.Command)
				}
				slices.Sort(got)
				slices.Sort(want)
				if !slices.Equal(got, want) {
					t.Errorf("history for %q: got %v, want %v", key, got, want)
				}
				executions, err := store.Executions(key)
				if err != nil {
					t.Fatal(err)
				}
				got = nil
				for _, execution := range executions {
					got = append(got, execution.Command)
				}
				slices.Sort(got)
				if !slices.Equal(got, want) {
					t.Errorf("executions for %q: got %v, want %v", key, got, want)
				}
			}
		})
	}
}

func TestCompletionHistoryRemoveWaitsForHostCache(t *testing.T) {
	for _, scope := range []string{"host", "merged"} {
		t.Run(scope, func(t *testing.T) {
			state, shell, advance := shellSuggestionSession(t)
			session, _ := state.sessionByIDPointer(state.activeSessionID)
			host := historyKey(session)
			const command = "motty-cache-arrival command"
			entries := []cmdhistory.Entry{{Command: command}}
			state.history.on = true
			state.history.ghost = map[string][]cmdhistory.Entry{"": entries}
			state.completion.historyPending = map[string]bool{host: true}
			state.completion.historyReady = make(chan completionHistoryLoad, 1)
			echoCompletionLine(shell)
			advance(100 * time.Millisecond)
			typeTerminalText(state, "motty-cache-arrival")
			state.Wake()
			var canvas gfx.Canvas
			state.Paint(&canvas, gfx.Size{Width: 900, Height: 700})
			list := &state.completion.list
			if !list.active || len(list.candidates) != 1 || !list.candidates[0].FromHistory {
				t.Fatalf("missing merged candidate while the host cache loads: %+v", list.candidates)
			}
			for _, remove := range list.historyRemoves {
				if !remove.id.IsZero() {
					t.Fatal("offered deletion before the host scope was known")
				}
			}
			// Even a delayed hit for this row must not delete with unknown scope.
			stale := hitCompletionRemove.At(999)
			list.historyRemoves[0] = completionHistoryRemove{id: stale, index: 0, command: command}
			state.Click(stale)
			if !list.active || state.history.ghost == nil {
				t.Fatal("a delayed click deleted history with unknown scope")
			}
			var hostEntries []cmdhistory.Entry
			wantHost := ""
			if scope == "host" {
				hostEntries, wantHost = entries, host
			}
			state.completion.historyReady <- completionHistoryLoad{key: host, entries: hostEntries, generation: state.completion.generation}
			state.Wake()
			state.Paint(&canvas, gfx.Size{Width: 900, Height: 700})
			for _, remove := range list.historyRemoves {
				if remove.command == command && !remove.id.IsZero() {
					if remove.host != wantHost {
						t.Fatalf("scope after cache arrival = %q, want %q", remove.host, wantHost)
					}
					return
				}
			}
			t.Fatal("missing delete button after the host cache arrived")
		})
	}
}

func TestCompletionHistoryRemoveWaitsForSuccessfulHostRead(t *testing.T) {
	for _, failure := range []string{"queue read", "open store"} {
		t.Run(failure, func(t *testing.T) {
			state, shell, advance := shellSuggestionSession(t)
			session, _ := state.sessionByIDPointer(state.activeSessionID)
			host := historyKey(session)
			const (
				prefix = "motty-query-recovery"
				shared = prefix + " shared"
				remote = prefix + " remote"
				peer   = "another-host"
			)
			state.history.on = true
			store := state.historyStore()
			for index, execution := range []cmdhistory.Execution{
				{Host: host, Command: shared},
				{Host: peer, Command: shared},
				{Host: peer, Command: remote},
			} {
				execution.ID, execution.At = strconv.Itoa(index), time.Now()
				if err := store.RecordExecution(execution); err != nil {
					t.Fatal(err)
				}
			}
			entries, err := store.List("")
			if err != nil {
				t.Fatal(err)
			}
			state.history.ghost = map[string][]cmdhistory.Entry{"": entries}
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			path := state.historyPath()
			if failure == "open store" {
				state.history.store = nil
				state.options.HistoryPath = "invalid?history.db"
			}
			echoCompletionLine(shell)
			advance(100 * time.Millisecond)
			typeTerminalText(state, prefix)
			state.requestCompletionHistory(session)
			state.completion.workers.Wait()
			state.Wake()
			var canvas gfx.Canvas
			size := gfx.Size{Width: 900, Height: 700}
			state.Paint(&canvas, size)
			list := &state.completion.list
			if _, loaded := state.history.ghost[host]; loaded {
				t.Fatal("failed host read was cached as a successful empty result")
			}
			if !list.active {
				t.Fatal("failed host read hid the merged history suggestions")
			}
			sharedIndex := -1
			for index, candidate := range list.candidates {
				if candidate.Text == shared {
					sharedIndex = index
				}
				if candidate.FromHistory && candidate.HistoryScopeKnown {
					t.Fatalf("failed host read established deletion scope: %+v", candidate)
				}
			}
			if sharedIndex < 0 {
				t.Fatal("missing shared command from the loaded merged history")
			}
			for _, remove := range list.historyRemoves {
				if !remove.id.IsZero() {
					t.Fatal("offered deletion after a failed host read")
				}
			}
			for range 3 {
				state.Wake()
				if state.completion.historyPending[host] {
					t.Fatal("failed read retried on every wake without a delay")
				}
			}

			// Restore the database before delivering a stale global-delete hit:
			// the unknown scope must block it even when writes work again.
			state.options.HistoryPath = path
			recovered, err := cmdhistory.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			store = cmdhistory.NewQueue(recovered)
			state.history.store = store
			before := shell.typed()
			stale := hitCompletionRemove.At(999)
			list.historyRemoves[sharedIndex] = completionHistoryRemove{id: stale, index: sharedIndex, command: shared}
			state.Click(stale)
			for _, key := range []string{host, peer} {
				executions, err := store.Executions(key)
				if err != nil {
					t.Fatal(err)
				}
				if !slices.ContainsFunc(executions, func(e cmdhistory.Execution) bool { return e.Command == shared }) {
					t.Fatalf("stale hit deleted the shared execution on %q", key)
				}
			}

			advance(time.Second)
			state.Wake()
			state.completion.workers.Wait()
			state.Wake()
			state.Paint(&canvas, size)
			if _, failed := state.completion.historyRetryAt[host]; failed {
				t.Fatal("successful retry retained the failure delay")
			}
			var removeShared, removeRemote gfx.ID
			for _, remove := range list.historyRemoves {
				switch remove.command {
				case shared:
					if remove.host != host {
						t.Fatalf("shared command scope after recovery = %q, want %q", remove.host, host)
					}
					removeShared = remove.id
				case remote:
					if remove.host != "" {
						t.Fatalf("remote command scope after recovery = %q, want global", remove.host)
					}
					removeRemote = remove.id
				}
			}
			if removeShared.IsZero() || removeRemote.IsZero() {
				t.Fatal("missing scoped delete buttons after a successful retry")
			}
			state.Click(removeShared)
			for _, key := range []string{host, peer} {
				entries, err := store.List(key)
				if err != nil {
					t.Fatal(err)
				}
				executions, err := store.Executions(key)
				if err != nil {
					t.Fatal(err)
				}
				wantShared := key == peer
				if got := slices.ContainsFunc(entries, func(e cmdhistory.Entry) bool { return e.Command == shared }); got != wantShared {
					t.Errorf("shared command retained on %q = %v, want %v", key, got, wantShared)
				}
				if got := slices.ContainsFunc(executions, func(e cmdhistory.Execution) bool { return e.Command == shared }); got != wantShared {
					t.Errorf("shared execution retained on %q = %v, want %v", key, got, wantShared)
				}
			}
			if got := shell.typed(); got != before {
				t.Fatalf("history deletion sent %q to the shell", got[len(before):])
			}
		})
	}
}

func TestCompletionHistoryHighlightsStayOnOriginalPrefixDuringPreview(t *testing.T) {
	for _, tc := range []struct {
		name string
		key  gfx.Key
	}{
		{"Down", gfx.KeyDown},
		{"Up", gfx.KeyUp},
		{"Tab", gfx.KeyTab},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, shell, advance := shellSuggestionSession(t)
			session, _ := state.sessionByIDPointer(state.activeSessionID)
			const prefix = "motty-preview "
			state.history.on = true
			state.history.tabCycle = true
			state.history.ghost = map[string][]cmdhistory.Entry{
				historyKey(session): {{Command: prefix + "alpha"}, {Command: prefix + "beta"}},
				"":                  nil,
			}
			echoCompletionLine(shell)
			advance(100 * time.Millisecond)
			typeTerminalText(state, prefix)
			state.Wake()
			list := &state.completion.list
			for range 2 {
				key(state, 0, gfx.KeyEvent{Key: tc.key})
				state.Wake()
				if !list.active || !list.cycle.active || list.line == prefix || len(list.candidates) != 2 {
					t.Fatalf("preview did not keep the original rows: %+v", list)
				}
				for _, candidate := range list.candidates {
					if got := candidate.MatchBytes; got != len(prefix) {
						t.Errorf("highlight for %q after previewing %q = %d bytes, want %d", candidate.Text, list.line, got, len(prefix))
					}
				}
			}
		})
	}
}

func TestCompletionHistoryHighlightsTheVisiblePrefix(t *testing.T) {
	const command = "搜索 very-long-history-command ending.txt"
	const label = "搜索…ending.txt"
	style := gfx.TextStyle{Size: 12, Color: gfx.RGB(20, 30, 40)}
	bounds := gfx.Rect{X: 20, Y: 10, Width: 150, Height: 18}
	for _, tc := range []struct {
		name, display, match string
		want                 []string
	}{
		{"full", command, "搜索", []string{"搜索"}},
		{"cut inside match", label, "搜索 very-long", []string{"搜索"}},
		{"match resumes after cut", label, "搜索 very-long-history-command ending", []string{"搜索", "ending"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var canvas gfx.Canvas
			paintCompletionMatch(&canvas, command, tc.display, len(tc.match), bounds, style)
			rects := canvas.Rectangles()
			if len(rects) != len(tc.want) {
				t.Fatalf("got %d highlight spans, want %d", len(rects), len(tc.want))
			}
			for index, part := range tc.want {
				start := strings.Index(tc.display, part)
				left := canvas.TextCaretStyle(tc.display, style, start)
				right := canvas.TextCaretStyle(tc.display, style, start+len(part))
				got := rects[index].Bounds
				if got.X != bounds.X+left || got.Width < right-left-1 || got.Width > right-left+1 {
					t.Errorf("highlight for %q = %+v, want x=%v width=%v", part, got, bounds.X+left, right-left)
				}
			}
		})
	}
}

func TestHistoryCompletionShowsCommandBeforeEnter(t *testing.T) {
	state, shell, advance := shellSuggestionSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	state.history.on = true
	const command = "motty-test status"
	state.history.ghost = map[string][]cmdhistory.Entry{
		historyKey(session): {{Command: command}},
		"":                  nil,
	}
	echoShellWithSuggestion(shell, "", "")
	advance(100 * time.Millisecond)
	before := len(shell.typed())
	typeTerminalText(state, "motty-test")
	state.Wake()
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyUp})
	state.Wake()
	if got := shell.typed()[before:]; got != command {
		t.Fatalf("Up sent %q, want %q without Enter", got, command)
	}
	if !strings.Contains(screenText(state, 0), command) {
		t.Fatal("selected history command missing from the terminal")
	}
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnter})
	if got := shell.typed()[before:]; got != command+"\r" {
		t.Fatalf("after Enter sent %q, want the command submitted once", got)
	}
}

func TestHistoryCompletionArrowSelectionFlushesBeforeShellKey(t *testing.T) {
	for _, tc := range []struct {
		name    string
		key     gfx.Key
		encoded string
	}{
		{"Enter", gfx.KeyEnter, "\r"},
		{"Tab", gfx.KeyTab, "\t"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkHistoryCompletionBeforeShellKey(t, tc.key, tc.encoded)
		})
	}
}

func checkHistoryCompletionBeforeShellKey(t *testing.T, shellKey gfx.Key, encoded string) {
	t.Helper()
	state, shell, advance := shellSuggestionSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	state.history.on = true
	state.history.tabCycle = false
	const prefix = "motty-test "
	state.history.ghost = map[string][]cmdhistory.Entry{
		historyKey(session): {{Command: prefix + "alpha"}, {Command: prefix + "beta"}},
		"":                  nil,
	}
	echoShellWithSuggestion(shell, "", "")
	advance(100 * time.Millisecond)
	typeTerminalText(state, prefix)
	state.Wake()

	rows := state.completion.list.candidates
	if len(rows) < 2 || !rows[0].FromHistory || !rows[1].FromHistory {
		t.Fatalf("expected two history rows, got %+v", rows)
	}
	first, second := rows[0].Insert, rows[1].Insert
	// Keep the first edit in flight while the user moves to the second row.
	shell.onWrite = nil
	before := len(shell.typed())
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyDown})
	if got := shell.typed()[before:]; got != first {
		t.Fatalf("first Down sent %q, want %q", got, first)
	}
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyDown})
	if got := shell.typed()[before:]; got != first {
		t.Fatalf("second Down sent %q before echo, want %q", got, first)
	}
	backspace := session.term.deleteKeys.EraseByte()
	key(state, 0, gfx.KeyEvent{Key: shellKey})
	want := first + strings.Repeat(string(backspace), len(first)) + second + encoded
	if got := shell.typed()[before:]; got != want {
		t.Fatalf("after shell key sent %q, want %q", got, want)
	}
}

// TestHistoryCompletionArrowKeepsListUnderPendingEcho reproduces a blocked
// flow: typing one more character after the list opened leaves that char's echo
// pending, so the snapshot captured before draining output no longer matches the
// prompt version. An arrow onto a history row must keep the key with the list
// instead of returning false (which closes the list and forwards the arrow to
// the shell, letting readline walk its own history over the typed prefix).
func TestHistoryCompletionArrowKeepsListUnderPendingEcho(t *testing.T) {
	state, shell, advance := shellSuggestionSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	state.history.on = true
	const command = "motty-test status"
	state.history.ghost = map[string][]cmdhistory.Entry{
		historyKey(session): {{Command: command}},
		"":                  nil,
	}
	echoShellWithSuggestion(shell, "", "")
	advance(100 * time.Millisecond)
	typeTerminalText(state, "motty-test")
	state.Wake()
	// One more typed char whose echo never lands while the next key is pressed.
	shell.onWrite = nil
	typeTerminalText(state, " ")
	state.Wake()
	rows := state.completion.list.candidates
	var row int
	for i, c := range rows {
		if c.FromHistory {
			row = i
			break
		}
	}
	if row >= len(rows) || !rows[row].FromHistory {
		t.Fatalf("expected a history row, got %+v", rows)
	}
	// Land the arrow on the history row.
	list := &state.completion.list
	list.selected = row
	before := len(shell.typed())
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyUp})
	// The arrow must not be forwarded to the shell as a bare escape sequence.
	if got := shell.typed()[before:]; strings.Contains(got, "\x1b[A") {
		t.Fatalf("Up was forwarded to the shell as %q; the list should keep it", got)
	}
	if !list.active {
		t.Fatal("list was closed by the arrow; it should keep the key")
	}
}

// TestHistoryCompletionArrowKeepsListWhenDrainRebuilds covers the case where
// the arrow's drain lands the pending echo and rebuilds the candidate list. The
// move ran against the pre-drain list, so its highlighted row no longer names a
// candidate; the arrow must still keep the list open and off the shell instead
// of failing the stale row check and forwarding the escape sequence.
func TestHistoryCompletionArrowKeepsListWhenDrainRebuilds(t *testing.T) {
	state, shell, advance := shellSuggestionSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	state.history.on = true
	const command = "motty-test status"
	state.history.ghost = map[string][]cmdhistory.Entry{
		historyKey(session): {{Command: command}},
		"":                  nil,
	}
	echoShellWithSuggestion(shell, "", "")
	advance(100 * time.Millisecond)
	typeTerminalText(state, "motty-test")
	state.Wake()
	// Type one more char and hold its echo back so the list is stale when the
	// arrow arrives, then let the echo land during the arrow's drain.
	typeTerminalText(state, " ")
	state.Wake()
	rows := state.completion.list.candidates
	var row int
	for i, c := range rows {
		if c.FromHistory {
			row = i
			break
		}
	}
	if row >= len(rows) || !rows[row].FromHistory {
		t.Fatalf("expected a history row, got %+v", rows)
	}
	list := &state.completion.list
	list.selected = row
	// Restore echoing so the arrow's takeOutput drains the queued echo and the
	// rebuild resets the selection.
	echoShellWithSuggestion(shell, "motty-test ", "")
	before := len(shell.typed())
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyUp})
	if got := shell.typed()[before:]; strings.Contains(got, "\x1b[A") {
		t.Fatalf("Up was forwarded to the shell as %q; the list should keep it after the rebuild", got)
	}
	if !list.active {
		t.Fatal("list was closed by the arrow after a rebuild; it should keep the key")
	}
	_ = session
}

// TestHistoryCompletionEnterFallsThroughAfterTypingOverRow reproduces the
// second blocked flow: after an arrow recalls a history command, typing an edit
// ends the cycle but leaves list.selected pointing at the history row. Enter
// before that edit's echo arrives then takes the selected-row accept path,
// fails the stale snapshot, and consumes the key — so the shell gets the typed
// text with no "\r". Enter must fall through to the shell when acceptance
// cannot be proven.
func TestHistoryCompletionEnterFallsThroughAfterTypingOverRow(t *testing.T) {
	state, shell, advance := shellSuggestionSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	state.history.on = true
	const command = "motty-test status"
	state.history.ghost = map[string][]cmdhistory.Entry{
		historyKey(session): {{Command: command}},
		"":                  nil,
	}
	echoShellWithSuggestion(shell, "", "")
	advance(100 * time.Millisecond)
	// Type enough of the command that its history row is the only candidate, so
	// Up lands on it and recalls the full command onto the prompt.
	typeTerminalText(state, "motty-test")
	state.Wake()
	rows := state.completion.list.candidates
	if len(rows) != 1 || !rows[0].FromHistory {
		t.Fatalf("expected a single history row, got %+v", rows)
	}
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyUp})
	state.Wake()
	if !strings.Contains(screenText(state, 0), command) {
		t.Fatal("Up did not recall the history command onto the prompt")
	}
	// The history row is now on the prompt. Type an edit whose echo is pending.
	shell.onWrite = nil
	typeTerminalText(state, "x")
	state.Wake()
	before := len(shell.typed())
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnter})
	got := shell.typed()[before:]
	if !strings.HasSuffix(got, "\r") {
		t.Fatalf("Enter swallowed the submit; shell got %q, want it to end with \\r", got)
	}
	_ = session
}

func TestCommandHistoryBeforePathArgument(t *testing.T) {
	for _, command := range []string{"cd", "cat", "less"} {
		t.Run(command, func(t *testing.T) {
			state, shell, advance := shellSuggestionSession(t)
			session, _ := state.sessionByIDPointer(state.activeSessionID)
			state.history.on = true
			want := command + " /tmp/example"
			state.history.ghost = map[string][]cmdhistory.Entry{historyKey(session): {{Command: want}}, "": nil}
			echoShellWithSuggestion(shell, "", "")
			advance(100 * time.Millisecond)
			check := func(prefix string) {
				t.Helper()
				for _, row := range state.completion.list.candidates {
					if row.Text == want && prefix+row.Insert == want {
						return
					}
				}
				t.Fatalf("missing history completion for %q after typing %q", want, prefix)
			}
			if command == "cd" {
				typeTerminalText(state, "c")
				state.Wake()
				check("c")
				typeTerminalText(state, "d")
			} else {
				typeTerminalText(state, command)
			}
			state.Wake()
			check(command)
			// A directory can fill every slot. Its arrival must not evict
			// the matching command, even when the list is rebuilt.
			session.term.folderIntegrationSeen = true
			session.term.promptReturned = true
			session.startDirectory = "/tmp"
			pc := state.pathCompletionFor(session)
			entries := make([]pathcomp.Entry, pathcomp.MaxCandidates)
			for i := range entries {
				entries[i] = pathcomp.Entry{Name: "dir" + strconv.Itoa(i), Dir: true}
			}
			pc.cache["/tmp"] = &pathListing{entries: entries, fetched: true, epoch: session.term.inputGuard.epoch}
			state.completionRebuild(session)
			check(command)
			typeTerminalText(state, " ")
			state.Wake()
			// In the argument the directory leads, and the matching command
			// keeps a row below it even though the directory fills the cap.
			rows := state.completion.list.candidates
			if len(rows) == 0 || rows[0].Insert != "dir0/" {
				t.Fatal("expected the directory listing first after the space")
			}
			history := -1
			for i, row := range rows {
				if row.Text == want && command+" "+row.Insert == want {
					history = i
				}
			}
			if history < 0 {
				t.Fatalf("missing history completion for %q after the space", want)
			}
			for _, row := range rows[history+1:] {
				if row.Kind == completion.KindPath {
					t.Fatal("history row placed above a directory row")
				}
			}
			if got := rows[0].MatchBytes; got != 0 {
				t.Fatalf("highlighted %d bytes in a path with no typed prefix", got)
			}
			typeTerminalText(state, "dir")
			state.Wake()
			rows = state.completion.list.candidates
			if len(rows) == 0 || rows[0].Text != "dir0/" || rows[0].Kind != completion.KindPath {
				t.Fatalf("expected a path matching dir, got %+v", rows)
			}
			if got := rows[0].MatchBytes; got != len("dir") {
				t.Fatalf("highlighted %d bytes in the path, want only the typed prefix", got)
			}
		})
	}
}

// Without shell integration there is no directory to list, and the history of
// the command still continues after the space, as it does for any other
// command (#3609).
func TestCommandHistoryInPathArgumentWithoutDirectory(t *testing.T) {
	state, shell, advance := shellSuggestionSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	state.history.on = true
	const want = "less /var/log/syslog"
	state.history.ghost = map[string][]cmdhistory.Entry{historyKey(session): {{Command: want}}, "": nil}
	echoShellWithSuggestion(shell, "", "")
	advance(100 * time.Millisecond)
	typeTerminalText(state, "less /v")
	state.Wake()
	if ctx, ok := pathcomp.Parse("less /v"); !ok || !ctx.Path || ctx.Separate {
		t.Fatal("expected a path argument")
	}
	for _, row := range state.completion.list.candidates {
		if row.Text == want && "less /v"+row.Insert == want {
			return
		}
	}
	t.Fatalf("missing history completion in the path argument, rows %+v", state.completion.list.candidates)
}
