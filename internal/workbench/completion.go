package workbench

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"github.com/vivaui/viva/ui"
	"motty/internal/cmdhistory"
	"motty/internal/completion"
	"motty/internal/i18n"
	"motty/internal/pathcomp"
)

// Command completion: the offline command/option catalog next to the command
// history, offered in a list the user asks for and as inline ghost text.
//
// Ownership: the catalog and its matcher are UI-free (package completion); what
// a terminal shows and what bytes reach the shell stay the application's. The
// list itself is a Viva popover painted over the grid, hanging from the start of
// the input just past the prompt.
//
// The catalog is data: nothing in it is executed and no completion runs a
// command, looks at files, or asks the shell what it supports. History is read
// only while the learning switch is on; the catalog works without it.

// completionHits is the place of the controls this file paints.
var completionHits = tree.Feature("command-completion")

var (
	hitCompletionOpen    = tree.ID(completionHits, "completion-open")
	hitCompletionDismiss = tree.ID(completionHits, "completion-dismiss")
	hitCompletionList    = tree.Sub(completionHits, tree.Name("completion-list"))
	hitCompletionRemove  = tree.Sub(completionHits, tree.Name("completion-remove"))

	hitSettingsCompletionOff  = tree.ID(settingsHits, "settings-completion-off")
	hitSettingsCompletionList = tree.ID(settingsHits, "settings-completion-list")
	hitSettingsCompletionBoth = tree.ID(settingsHits, "settings-completion-both")
	hitSettingsCompletionHint = tree.ID(settingsHits, "settings-completion-hint")
	hitSettingsCompletionTab  = tree.ID(settingsHits, "settings-completion-tab")
)

// completionMode is how much of command completion is on. The settings file
// keeps it by name; the two older preferences are still written for a build
// that predates the name.
type completionMode uint8

const (
	completionOff    completionMode = iota // no automatic list and no inline suggestion
	completionList                         // the list opens as the user types
	completionInline                       // only the gray inline suggestion
)

func (state *State) completionMode() completionMode {
	switch {
	case state.history.suggestOff:
		return completionOff
	case state.history.inlineOff:
		return completionList
	default:
		return completionInline
	}
}

// setCompletionMode reports whether the mode changed. An automatic mode starts
// the data it needs here, in answer to the user; Off loads it only when the
// shortcut asks for the list.
func (state *State) setCompletionMode(mode completionMode) bool {
	if state.completionMode() == mode {
		return false
	}
	state.history.suggestOff = mode == completionOff
	state.history.inlineOff = mode != completionInline
	if mode == completionOff {
		state.closeCompletionList()
		state.forgetCompletionHistory()
		return true
	}
	state.loadCompletionCatalog()
	if session, ok := state.sessionByIDPointer(state.activeSessionID); ok {
		state.requestCompletionHistory(session)
	}
	return true
}

var settingsCompletionChoices = [...]completionMode{completionOff, completionList, completionInline}

// persistName is how a mode is written to the settings file.
func (mode completionMode) persistName() string {
	switch mode {
	case completionOff:
		return "off"
	case completionList:
		return "list"
	}
	return "inline"
}

func (state *State) settingsCompletionLabel(mode completionMode) string {
	m := state.messages.Completion
	switch mode {
	case completionOff:
		return m.ModeOff
	case completionList:
		return m.ModeList
	}
	return m.ModeInline
}

// completionScope names the popover's focus scope; it is separate from the
// terminal's so the grid keeps the keyboard and the IME.
var completionScope = tree.Sub(completionHits, tree.Name("completion-scope"))

const (
	// completionRows is how many candidates the popover lists at once; the rest
	// scroll with the arrow keys.
	completionRows = 10
	// completionHistoryRows caps how many history matches each source joins in
	// the popover: the host's own history and the merged history of every host.
	completionHistoryRows = 5
	// completionRowHeight is one candidate row.
	completionRowHeight = float32(24)
	// The list has a fixed width for the terminal: a fraction of its width
	// within the menus' own minimum and a maximum that leaves room for the
	// leading icon and two columns of text. Following the widest candidate
	// instead would resize the panel as the rows filter or change.
	completionWidthFraction = float32(0.5)
	completionMinWidth      = float32(144)
	completionMaxWidth      = float32(560)
	completionIconSize      = float32(14)
	completionIconInset     = float32(6)
	completionIconGap       = float32(7)
	completionTextEnd       = float32(8)
	completionTextInset     = float32(8)
	completionRemoveSize    = float32(22)
	// completionTextStart is where a row's text begins when the list has path
	// rows and therefore a glyph column.
	completionTextStart = completionIconInset + completionIconSize + completionIconGap
)

// completionUI is the catalog, its load, and the open list.
type completionUI struct {
	ctx            context.Context
	cancel         context.CancelFunc
	workers        sync.WaitGroup
	catalog        *completion.Catalog
	catalogErr     error
	catalogLoading bool
	catalogReady   chan completionCatalogLoad

	// History reads fill history.ghost, the single cache used by both modes.
	// The catalog never waits for these background requests.
	historyPending map[string]bool
	historyReady   chan completionHistoryLoad
	// Failed reads leave the cache unknown. Retry on a later wake without
	// turning a persistent database error into a continuous read/wake loop.
	historyRetryAt map[string]time.Duration
	// generation invalidates loads started before the history changed under
	// them: a cleared or newly disabled history must not be refilled by an
	// answer to an old question.
	generation uint64

	// autoHold suppresses the automatic menu after a candidate was accepted or
	// after non-typing input (history arrows, Tab, control keys, Enter), until
	// the user types again. Without it the echo of an accepted suffix or a
	// recalled history command would open the menu and swallow the next key.
	autoHold completionAutoHolds
	// accepting covers the synchronous revalidation and drain of an acceptance,
	// which reads output before the hold is set.
	accepting bool
	// typingCycle marks a Tab step's own keys while they are written, so the
	// terminal's input hook does not take them for the user typing over the row.
	typingCycle bool
	// manual is set while a list the shortcut opened under Off is on screen: the
	// data it needs is loaded then, although the automatic modes load it at start.
	manual bool
	// dismissed remembers the path context the user closed with Escape.
	dismissed completionDismiss

	list                completionPopup
	nextHistoryRemoveID int
}

// completionAutoHold is the session whose accepted path keeps the automatic
// menu closed until its next input.
// completionAutoHolds is the set of sessions whose next echo must not reopen the
// automatic menu: a broadcast keystroke reaches every pane, so one slot would let
// the last pane overwrite the hold the active one needs.
type completionAutoHolds map[uint32]struct{}

func (holds completionAutoHolds) add(session uint32) {
	holds[session] = struct{}{}
}

func (holds completionAutoHolds) holds(session uint32) bool {
	_, ok := holds[session]
	return ok
}

func (holds completionAutoHolds) drop(session uint32) { delete(holds, session) }

// completionDismiss is one Escape: the prompt generation and the path context
// it closed. Typing more of the same argument does not reopen the menu; a new
// prompt or a different command and directory does.
type completionDismiss struct {
	epoch uint64
	key   string
}

type completionCatalogLoad struct {
	catalog *completion.Catalog
	err     error
}

type completionHistoryLoad struct {
	key        string
	entries    []cmdhistory.Entry
	err        error
	generation uint64
}

// completionPopup is the assembled list. Everything is a snapshot: accepting
// revalidates all of it against the session before anything is sent.
type completionPopup struct {
	active bool
	// auto marks the list opened by typing, not by the shortcut. Only an
	// automatic list follows the line as it is typed and closes on Escape until
	// its context changes.
	auto bool
	// loading marks a list whose directory is still being read.
	loading bool

	suggestionSnapshot

	candidates []completion.Candidate
	// selected is -1 until the arrows choose a row. An automatic list starts
	// with nothing highlighted: a menu that pops up while typing must not look
	// as if a choice was already made.
	selected int
	top      int
	// cycle is the Tab cycle the list is in, if any: the candidates stay those
	// of the line the list opened on, while the prompt follows the row.
	cycle completionCycle
	// chain marks a list following the directory the previous Tab completed
	// uniquely. While that directory's rows are being read, chainTabs counts
	// Tab presses waiting for them; each press advances one level once ready.
	chain     bool
	chainTabs int
	// The page Popover that carries the list: open is its visibility, kept
	// between paints so its scope and presence stay stable. body/draw are
	// stored so an open list allocates no closures.
	open        bool
	body        func()
	draw        func(*ui.DrawContext)
	slotHeight  float32
	visibleRows int

	historyRemoves [completionRows]completionHistoryRemove
}

// completionCycle keeps the candidates matched against base while selection
// edits the prompt. historySelection records a cycle started with an arrow,
// where only recalled history commands run directly on Enter.
type completionCycle struct {
	active           bool
	historySelection bool
	base             string
	index            int
	line             string
}

// completionCycleLine is what typing one row leaves on the prompt. A send row
// holds a command that cannot be typed as one line, so a Tab preview keeps the
// line the user typed rather than putting a line break there; Enter accepts the
// row and pastes the command. A row that names a label replaces it whole.
func completionCycleLine(base string, candidate completion.Candidate) string {
	if candidate.SnippetSend {
		return base
	}
	if candidate.ReplaceLine {
		return candidate.Insert
	}
	return base + candidate.Insert
}

// completionCycleRow reports whether a row can be stepped onto with Tab: either
// it puts text on the line, or it is a quick-command send row that keeps the
// typed line and pastes the command on Enter.
func completionCycleRow(candidate completion.Candidate) bool {
	return candidate.Insert != "" || candidate.SnippetSend
}

// completionCycleUniqueDir reports whether the cycle's current row is the only
// path candidate and completed a directory. Such a row finishes the word it
// matched: the next Tab belongs to the completed directory's contents instead
// of cycling the finished single row.
func completionCycleUniqueDir(list *completionPopup) bool {
	if !list.cycle.active {
		return false
	}
	index := list.cycle.index
	if index < 0 || index >= len(list.candidates) {
		return false
	}
	candidate := list.candidates[index]
	if candidate.Kind != completion.KindPath || !strings.HasSuffix(candidate.Insert, "/") {
		return false
	}
	for i := range list.candidates {
		if i != index && list.candidates[i].Kind == completion.KindPath {
			return false
		}
	}
	return true
}

// completionCycleRowNear finds the first cyclable row at or after index in the
// direction step, wrapping once. ok is false when the list has none.
func completionCycleRowNear(candidates []completion.Candidate, index, step int) (int, bool) {
	n := len(candidates)
	if n == 0 || step == 0 {
		return 0, false
	}
	for moved := 0; moved < n; moved++ {
		at := ((index+moved*step)%n + n) % n
		if completionCycleRow(candidates[at]) {
			return at, true
		}
	}
	return 0, false
}

// completionCatalog only reads a prepared snapshot. Wake owns background work;
// painting and ghost lookup must never start I/O or goroutines.
func (state *State) completionCatalog() *completion.Catalog {
	return state.completion.catalog
}

func (state *State) loadCompletionCatalog() {
	c := &state.completion
	if c.catalog != nil || c.catalogErr != nil || c.catalogLoading {
		return
	}
	c.catalogLoading = true
	ready, invalidate := make(chan completionCatalogLoad, 1), state.options.Invalidate
	c.workers.Add(1)
	c.catalogReady = ready
	go func() {
		defer c.workers.Done()
		catalog, err := completion.Builtin()
		ready <- completionCatalogLoad{catalog: catalog, err: err}
		if invalidate != nil {
			invalidate()
		}
	}()
}

// adoptCompletion runs only on the UI thread. The catalog is the snapshot
// built into this Motty version; it is decoded once and never replaced.
func (state *State) adoptCompletion() {
	// With completion off and no manual list nothing needs the catalog, so it
	// is not decoded. A decoded catalog keeps only its root commands until one
	// is used.
	if state.history.suggestOff && !state.completion.manual {
		state.adoptCompletionHistory()
		if state.commands.composer.open {
			state.composerHistory(state.composerSession())
		}
		return
	}
	state.loadCompletionCatalog()
	state.adoptCompletionCatalog()
	state.adoptCompletionHistory()
	// The merged history of every host feeds the inline suggestion's fallback
	// and the list's tail, so it is requested here beside the host's own: a
	// frame only reads what has landed (#219, #862).
	if session, ok := state.sessionByIDPointer(state.activeSessionID); ok {
		state.requestCompletionHistory(session)
	}
}

func (state *State) adoptCompletionCatalog() {
	c := &state.completion
	if c.catalogReady != nil {
		select {
		case load := <-c.catalogReady:
			c.catalogReady = nil
			c.catalogLoading = false
			c.catalog, c.catalogErr = load.catalog, load.err
			if load.err == nil {
				state.refreshOpenCompletion()
			}
		default:
		}
	}
}

func (state *State) adoptCompletionHistory() {
	c := &state.completion
	for c.historyReady != nil {
		select {
		case load := <-c.historyReady:
			delete(c.historyPending, load.key)
			if load.generation != c.generation {
				continue
			}
			if load.err != nil {
				if c.historyRetryAt == nil {
					c.historyRetryAt = make(map[string]time.Duration)
				}
				c.historyRetryAt[load.key] = state.now() + time.Second
				continue
			}
			delete(c.historyRetryAt, load.key)
			// Only a successful read, including an empty one, establishes
			// whether a merged row can safely offer global deletion.
			if state.history.ghost == nil {
				state.history.ghost = make(map[string][]cmdhistory.Entry)
			}
			state.history.ghost[load.key] = load.entries
			state.closeCompletionList()
		default:
			return
		}
	}
}

// historySuggestionsAvailable reports whether the suggestion caches may be
// read for this session: learning is on and this host keeps a history. The
// completion mode is checked separately, because the shortcut still asks for
// the list when the automatic modes are off.
func (state *State) historySuggestionsAvailable(session *Session) bool {
	return session != nil && state.history.on && !state.historyClearing() &&
		state.historyAvailable(session) && !session.host.NoHistory
}

// completionHistory is shared by the list and ghost text. Reads are requested
// by Wake/input handlers, while painting reads this cache without doing I/O.
func (state *State) completionHistory(session *Session) []cmdhistory.Entry {
	if state.history.suggestOff && !state.completion.manual {
		return nil
	}
	if !state.historySuggestionsAvailable(session) {
		return nil
	}
	return state.suggestionHistory(historyKey(session))
}

// suggestionHistory is the cached candidates of one history key — a host's
// own, or the merged history of every host under the empty key. A missing one
// is read in the background and lands by a later Wake.
func (state *State) suggestionHistory(key string) []cmdhistory.Entry {
	if entries, ok := state.history.ghost[key]; ok {
		return entries
	}
	c := &state.completion
	if retryAt, failed := c.historyRetryAt[key]; failed && state.now() < retryAt {
		return nil
	}
	if c.historyPending == nil {
		c.historyPending = make(map[string]bool)
	}
	if c.historyPending[key] {
		return nil
	}
	store, path := state.history.store, state.historyPath()
	if c.historyReady == nil {
		c.historyReady = make(chan completionHistoryLoad, 128)
	}
	c.historyPending[key] = true
	generation, ready, invalidate := c.generation, c.historyReady, state.options.Invalidate
	ctx := state.completionContext()
	c.workers.Add(1)
	go func() {
		defer c.workers.Done()
		entries, err := readSuggestionHistory(store, path, key)
		// Keep one outstanding read per host even after invalidation. The
		// bounded inbox uses backpressure; cancellation releases closing windows.
		select {
		case ready <- completionHistoryLoad{key: key, entries: entries, err: err, generation: generation}:
		case <-ctx.Done():
			return
		}
		if invalidate != nil {
			invalidate()
		}
	}()
	return nil
}

// requestCompletionHistory asks for the caches the popover and the ghost read:
// the host's own history and the merged history of every host. The list draws
// from the same cross-host commands as the inline suggestion (#862), so both
// are requested together. Only a wake-up or an input handler calls this; a
// frame reads the caches without doing I/O.
func (state *State) requestCompletionHistory(session *Session) {
	if state.history.suggestOff && !state.completion.manual {
		return
	}
	if !state.historySuggestionsAvailable(session) {
		return
	}
	state.completionHistory(session)
	state.suggestionHistory("")
}

func (state *State) forgetCompletionHistory() {
	state.completion.generation++
	state.completion.historyRetryAt = nil
	state.history.ghost = nil
	for i := range state.sessions {
		if t := state.sessions[i].term; t != nil {
			t.restoreDraft()
		}
	}
}

// catalogProvenance is the command catalog as the diagnostics report names it:
// release, repository at a full commit when the catalog records one, its counts
// and the content audit's findings. The catalog ships with this build, so the
// origin is always the built-in snapshot.
func (state *State) catalogProvenance() string {
	catalog := state.completion.catalog
	if catalog == nil {
		if err := state.completion.catalogErr; err != nil {
			return fmt.Sprintf("unavailable: %v", err)
		}
		return "not loaded"
	}
	provenance := catalog.Release
	if validCommit(catalog.Commit) {
		provenance += " " + completion.RepositoryOwner + "/" + completion.RepositoryName + "@" + catalog.Commit
	}
	provenance += fmt.Sprintf(" commands=%d options=%d", catalog.RootCount(), catalog.FlagCount())
	return fmt.Sprintf("%s origin=built-in audit=%d", provenance, catalog.AuditWarnings())
}

// refreshOpenCompletion rebuilds a list that was assembled before the catalog
// finished decoding, so its rows show the data that is now loaded.
func (state *State) refreshOpenCompletion() {
	if !state.completion.list.active {
		return
	}
	if session, ok := state.sessionByIDPointer(state.completion.list.sessionID); ok {
		state.completionRebuild(session)
	}
}

// validCommit reports whether commit is a full lowercase hexadecimal hash, the
// form a real catalog records. Anything else is a placeholder and is not shown.
func validCommit(commit string) bool {
	if len(commit) != 40 {
		return false
	}
	for _, r := range commit {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// completionEligible reports whether this session may show completions now.
// The catalog is public data, but a list still needs a live prompt the client
// can prove: the shell's own marker (an integrated prompt), or the screen line
// the recorder read (see completionScreenPrompt).
func (state *State) completionEligible(session *Session) bool {
	if !state.completionReady(session) {
		return false
	}
	if state.inputGuardAvailable(session) {
		return true
	}
	return state.completionScreenPrompt(session)
}

// completionReady holds the eligibility conditions that do not depend on how
// the prompt is proven.
func (state *State) completionReady(session *Session) bool {
	if session == nil || session.term == nil || session.host.NoHistory {
		return false
	}
	// A Tab cycle keeps its list while the row it just typed is still echoing:
	// the row is expected to be pending there, and hiding or closing the list
	// would make the menu blink on every press.
	pending := session.term.suggestionPending != nil
	cycling := state.completion.list.active && state.completion.list.cycle.active && state.completion.list.sessionID == session.ID
	if pending && !cycling {
		return false
	}
	return !session.term.preedit.Composing
}

// completionScreenPrompt is the prompt proof for a shell that reports no
// marker right now: an integrated shell that handed the terminal to an
// interactive child that does not run the startup hooks (sudo, su, a nested
// ssh, #783), or a shell the client could never integrate (BusyBox ash on
// OpenWrt, a dash, a shell behind an unrecognized server, #1157). No marker
// will come until the shell is back, so the proof is the line the recorder read
// at the first key of this command: quiet terminal, cursor after a non-empty
// prompt, echo matching what was typed. A prompt shaped like a line editor's
// own keeps the list out of programs, which echo and draw a prompt just as a
// shell does.
func (state *State) completionScreenPrompt(session *Session) bool {
	t := session.term
	if t.inputGuard.active || !state.terminalOwnedByShell(session) {
		return false
	}
	if state.completionCycleEchoing(session) {
		return !cmdhistory.PasswordPrompt(t.screen.RowText(t.screen.Cursor().Y))
	}
	line, prompt, ok := t.recorder.LinePromptAllowingSuggestion(cmdhistory.TermScreen{Term: t.screen})
	if !ok || strings.TrimSpace(line) == "" {
		return false
	}
	return !cmdhistory.ProgramPrompt(prompt)
}

// completionFeed reports whether the recorder should follow typing so the list
// and the ghost text can see the current line. It is broader than the
// eligibility check: the recorder must keep up while a dialog or a prediction
// temporarily hides the list, and it is fed even when learning is off.
func (state *State) completionFeed(session *Session) bool {
	if session == nil || session.term == nil || session.host.NoHistory {
		return false
	}
	return state.historyAvailable(session)
}

// attachCompletion connects a terminal to the completion data and hooks.
func (state *State) attachCompletion(session *Session) {
	t := session.term
	if t == nil {
		return
	}
	sessionID := session.ID
	t.completionFeed = func() bool {
		owner, ok := state.sessionByIDPointer(sessionID)
		return ok && state.completionFeed(owner)
	}
	t.completionInput = func(input []byte) {
		if state.completion.typingCycle {
			// A Tab step wrote these bytes; the list keeps the row it typed
			// and its next press steps from there.
			return
		}
		if completionEndsInput(input) {
			if state.completion.autoHold == nil {
				state.completion.autoHold = completionAutoHolds{}
			}
			state.completion.autoHold.add(sessionID)
			if state.completion.list.active && state.completion.list.sessionID == sessionID {
				state.closeCompletionList()
			}
			return
		}
		state.completion.autoHold.drop(sessionID)
		list := &state.completion.list
		if !list.active || list.sessionID != sessionID {
			return
		}
		list.chain, list.chainTabs = false, 0
		// Typing over a row ends the Tab cycle: the echo rebuilds the list for
		// what the user is typing now.
		if list.cycle.active {
			list.cycle = completionCycle{}
			// The selected row no longer represents the line being typed. Leave
			// it unhighlighted so Enter before the rebuild's echo lands runs what
			// was typed (the automatic-menu pass-through) instead of taking the
			// stale accept path, which fails the snapshot and swallows the key.
			list.selected = -1
			if owner, ok := state.sessionByIDPointer(sessionID); ok && owner.term != nil {
				owner.term.suggestionPending = nil
			}
		}
		// An automatic list follows the line: a typed character filters it and
		// the echo rebuilds it. Everything an explicit list does, it still does.
		if list.auto {
			return
		}
		state.closeCompletionList()
	}
	t.completionUnknown = func() {
		if state.completion.autoHold == nil {
			state.completion.autoHold = completionAutoHolds{}
		}
		state.completion.autoHold.add(sessionID)
		if state.completion.list.active && state.completion.list.sessionID == sessionID {
			state.closeCompletionList()
		}
	}
	state.requestCompletionHistory(session)
}

// completionSession is the session the list belongs to, if it still exists.
func (state *State) completionSession() *Session {
	session, ok := state.sessionByIDPointer(state.completion.list.sessionID)
	if !ok || session.term != state.completion.list.owner {
		return nil
	}
	return session
}

// openCompletions opens the list for the active terminal. Called by the
// shortcut, the command palette entry, and the mouse handler. An explicit open
// always wins over an Escape dismissal.
func (state *State) openCompletions() {
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || !state.completionEligible(session) {
		return
	}
	state.completion.dismissed = completionDismiss{}
	state.completion.autoHold = nil
	state.closeAutofillPick()
	// Off stops the automatic list and the ghost, not the shortcut: the data it
	// needs is loaded here, the first time it is asked for.
	state.completion.manual = state.history.suggestOff
	if state.completion.manual {
		state.loadCompletionCatalog()
		state.requestCompletionHistory(session)
	}
	state.openCompletionList(session)
	if !state.completion.list.active {
		state.completion.manual = false
	}
}

// openCompletionList builds the initial candidates for a list the user asked
// for. An empty prompt or an unsupported line leaves the list closed rather
// than showing a stray frame; a path position whose directory is still being
// read opens with its loading row.
func (state *State) openCompletionList(session *Session) {
	t := session.term
	line, ok := t.recorder.LineAllowingSuggestion(cmdhistory.TermScreen{Term: t.screen})
	if !ok || strings.TrimSpace(line) == "" {
		return
	}
	candidates, loading := state.completionCandidates(session, line, false)
	if len(candidates) == 0 && !loading {
		return
	}
	state.completion.list = completionPopup{
		active:             true,
		loading:            loading,
		suggestionSnapshot: state.captureSuggestion(session, line),
		candidates:         candidates,
	}
}

// closeCompletionList forgets the list; no data is touched.
func (state *State) closeCompletionList() {
	state.completion.list = completionPopup{}
	state.completion.manual = false
}

// dismissCompletion closes the list and, for an automatic one, remembers the
// path context so typing more of the same argument does not reopen it.
func (state *State) dismissCompletion(session *Session) {
	if state.completion.list.auto && session != nil && session.term != nil {
		if line, ok := session.term.recorder.LineAllowingSuggestion(cmdhistory.TermScreen{Term: session.term.screen}); ok {
			if ctx, ok := pathcomp.Parse(line); ok {
				state.completion.dismissed = completionDismiss{epoch: session.term.inputGuard.epoch, key: state.completionAutoKey(session, ctx)}
			}
		}
	}
	state.closeCompletionList()
}

// completionRebuild recomputes the candidates of the open list from the line
// the prompt shows now. It never sends input.
func (state *State) completionRebuild(session *Session) {
	list := &state.completion.list
	t := session.term
	if t == nil || !list.active || list.sessionID != session.ID || list.owner != t {
		state.closeCompletionList()
		return
	}
	line, ok := t.recorder.LineAllowingSuggestion(cmdhistory.TermScreen{Term: t.screen})
	if !ok || strings.TrimSpace(line) == "" {
		state.closeCompletionList()
		return
	}
	// A rebuild is always for a line the cycles above do not hold any more: the
	// rows a rebuild computes belong to this line, not to the cycle's base.
	list.cycle = completionCycle{}
	var candidates []completion.Candidate
	var loading bool
	if list.auto {
		// Before the space in "cd ", the user is still typing a command, so
		// history leads; in the argument the paths do.
		ctx, _ := pathcomp.Parse(line)
		candidates, loading = state.completionCandidates(session, line, ctx.Separate)
	} else {
		candidates, loading = state.completionCandidates(session, line, false)
	}
	if len(candidates) == 0 && !loading {
		state.closeCompletionList()
		return
	}
	if line != list.line {
		list.top = 0
		if list.auto {
			list.selected = -1
		} else {
			list.selected = 0
		}
	}
	list.suggestionSnapshot = state.captureSuggestion(session, line)
	list.candidates = candidates
	list.loading = loading
	if len(candidates) == 0 {
		list.selected, list.top = -1, 0
	} else {
		if list.selected >= len(candidates) {
			list.selected = len(candidates) - 1
		}
		list.clamp()
	}
}

// completionAfterOutput follows output that may have changed the prompt line:
// an open list is rebuilt, and an automatic path list may open. It does nothing
// while a list is closed and the line is not a path position.
func (state *State) completionAfterOutput(session *Session) {
	if session == nil || session.term == nil {
		return
	}
	if state.completion.list.active && state.completion.list.sessionID == session.ID {
		state.completionRefresh(session)
		return
	}
	if state.completionMode() != completionList {
		return // Off and inline-only leave the list to the shortcut
	}
	state.completionMaybeAuto(session)
}

// completionRefresh follows output that may have changed the prompt. It is
// cheap: the recorder only reports a line when the cursor is at its end.
func (state *State) completionRefresh(session *Session) {
	t := session.term
	list := &state.completion.list
	if t == nil || !list.active || list.sessionID != session.ID {
		return
	}
	if state.modal != modalNone || !state.completionEligible(session) {
		state.closeCompletionList()
		return
	}
	if state.completionCycleEchoing(session) {
		// Readline and zle echo an in-place edit across multiple chunks:
		// backspaces (\b\x1b[K or \b before erasing) arrive ahead of the
		// replacement suffix, leaving prefixes of the previous row or trailing
		// characters after the cursor until the target line lands.
		return
	}
	line, ok := t.recorder.LineAllowingSuggestion(cmdhistory.TermScreen{Term: t.screen})
	if !ok {
		state.closeCompletionList()
		return
	}
	if list.cycle.active {
		// The row the cycle typed is on the line: if rapid presses moved the
		// highlight ahead while it echoed, send the one coalesced edit now.
		if line == list.cycle.line {
			if !state.completion.accepting && completionCycleUniqueDir(list) {
				// A unique directory row moved the word into that directory;
				// rebuild for the new line so the next Tab completes inside it.
				state.completionRebuild(session)
				if state.completion.list.active && state.completion.list.sessionID == session.ID {
					state.completion.list.chain = true
				}
				return
			}
			if !state.completion.accepting && !state.completionSyncCycle(session, line) {
				state.closeCompletionList()
			}
			return
		}
		list.cycle = completionCycle{}
	}
	if line == list.line && !list.loading {
		return
	}
	state.completionRebuild(session)
}

// completionMaybeAuto opens the automatic list for the line at the prompt. It
// never opens over another menu or a program of its own.
func (state *State) completionMaybeAuto(session *Session) {
	if state.completionMode() != completionList {
		return
	}
	if state.modal != modalNone || state.activeSection != sectionTerminal || state.activeSessionID != session.ID {
		return
	}
	if !state.completionEligible(session) {
		return
	}
	if state.completion.accepting || state.completion.autoHold.holds(session.ID) {
		return
	}
	if state.ghostMenu.open || state.terminalMenu.open || len(state.autofillRules.pick.candidates) > 0 {
		return
	}
	if _, _, predicting := session.term.prediction.overlay(state.now()); predicting {
		return
	}
	t := session.term
	line, ok := t.recorder.LineAllowingSuggestion(cmdhistory.TermScreen{Term: t.screen})
	if !ok || strings.TrimSpace(line) == "" || cmdhistory.Secret(line) {
		return
	}
	ctx, ok := pathcomp.Parse(line)
	if !ok {
		return
	}
	// The list opens for a command word and for its arguments. A path
	// argument lists its directory with the matching history below it; the
	// list waits for the directory rather than showing a loading row that may
	// be gone before it is read, or rows that move when it arrives. Without a
	// directory to read (no shell integration, a nested shell), the history
	// still opens it.
	if state.completionDismissed(t, state.completionAutoKey(session, ctx)) {
		return
	}
	candidates, loading := state.completionCandidates(session, line, ctx.Separate)
	if loading && !ctx.Separate || len(candidates) == 0 {
		return
	}
	state.completion.list = completionPopup{
		active:             true,
		auto:               true,
		selected:           -1,
		suggestionSnapshot: state.captureSuggestion(session, line),
		candidates:         candidates,
	}
}

// completionDismissed reports whether Escape closed this context in this
// prompt. The prompt's input guard epoch scopes it to the line being typed.
func (state *State) completionDismissed(t *terminal, key string) bool {
	dismiss := state.completion.dismissed
	return dismiss.epoch == t.inputGuard.epoch && dismiss.key == key
}

// completionAutoKey names what Escape dismisses for the automatic list: a
// path argument's directory when it can be read, else the word position.
func (state *State) completionAutoKey(session *Session, ctx pathcomp.Context) string {
	if ctx.Path && !ctx.Separate {
		if target, ok := state.completionPathTarget(session, ctx); ok {
			return target.key
		}
	}
	return commandCompletionKey(ctx)
}

// commandCompletionKey names a command line's word position for a dismissal:
// the command itself, or one of its arguments.
func commandCompletionKey(ctx pathcomp.Context) string {
	if ctx.Argument {
		return "arg\x00" + ctx.Command + "\x00" + strconv.Itoa(ctx.ArgumentIndex)
	}
	return "cmd"
}

// completionCandidates merges the paths of a path position with the host's
// history, newest first, and the catalog's stable order. Duplicates are dropped
// by what they would insert.
func (state *State) completionCandidates(session *Session, line string, historyFirst bool) ([]completion.Candidate, bool) {
	if cmdhistory.Secret(line) {
		return nil, false
	}
	pathRows, pathLoading := state.completionPathCandidates(session, line)
	candidates := make([]completion.Candidate, 0, 16+len(pathRows))
	seen := make(map[string]struct{}, 16+len(pathRows))
	add := func(candidate completion.Candidate) {
		if len(candidates) >= completion.MaxCandidates {
			return
		}
		// A send row carries no text to insert: it names the quick command
		// whose own text is pasted onto the prompt.
		if candidate.Insert == "" && !candidate.SnippetSend {
			return
		}
		// Rows are deduplicated by what accepting them would leave on the
		// line, not by the bytes inserted: a suffix and a whole-line
		// replacement that type the same text are different outcomes, and a
		// send row is the quick command it names.
		key := "insert\x00" + candidate.Insert
		switch {
		case candidate.SnippetSend:
			key = "snippet-send\x00" + strconv.Itoa(candidate.SnippetIndex)
		case candidate.ReplaceLine:
			key = "replace\x00" + candidate.Insert
		}
		if _, ok := seen[key]; ok {
			return
		}
		// Keep the match with the candidate: arrow and Tab previews update the
		// prompt snapshot while these rows still belong to the original filter.
		// Catalog and path rows already carry a match in their displayed token.
		if !candidate.FromCatalog && candidate.Kind != completion.KindPath && strings.HasPrefix(candidate.Text, line) {
			candidate.MatchBytes = len(line)
		}
		seen[key] = struct{}{}
		candidates = append(candidates, candidate)
	}
	historyRows := state.completionHistoryCandidates(session, line)
	// A directory can fill the entire list. History leads while the command
	// word is typed; in an argument the paths lead, but the matching history
	// keeps its rows below them instead of being pushed past the cap.
	if historyFirst {
		for _, candidate := range historyRows {
			add(candidate)
		}
	}
	pathLimit := completion.MaxCandidates
	if !historyFirst {
		pathLimit -= len(historyRows)
	}
	for _, candidate := range pathRows {
		if len(candidates) >= pathLimit {
			break
		}
		add(candidate)
	}
	if !historyFirst {
		for _, candidate := range historyRows {
			add(candidate)
		}
	}
	state.addSnippetCandidates(line, add)
	if catalog := state.completionCatalog(); catalog != nil {
		if result := completion.Complete(catalog, line); !result.Suppressed {
			for _, candidate := range result.Candidates {
				add(candidate)
			}
		}
	}
	return candidates, pathLoading || state.completion.catalogLoading
}

// completionHistoryCandidates lists the history rows the line continues into:
// a shared prefix row when several commands agree past the line, then the
// commands themselves, this host's first.
func (state *State) completionHistoryCandidates(session *Session, line string) []completion.Candidate {
	var rows []completion.Candidate
	if state.historySuggestionsAvailable(session) {
		// The host's own commands come first; the merged history of every host
		// fills in after them, so the list offers the commands the inline
		// suggestion already draws from (#862). The merged read holds this
		// host's commands too, so it is asked for twice the rows and whatever
		// the host already matched is skipped, leaving a full cap for the other
		// hosts' commands.
		fullEntries := cmdhistory.SuggestAllFull(state.completionHistory(session), line, completionHistoryRows)
		// A host command outside the five displayed host rows can still enter
		// via the merged list. Resolve scope from the full cache, not its rank.
		host := historyKey(session)
		hostEntries, hostLoaded := state.history.ghost[host]
		hostCommands := make(map[string]struct{}, len(hostEntries))
		for _, entry := range hostEntries {
			hostCommands[entry.Command] = struct{}{}
		}
		seenCommand := make(map[string]struct{}, len(fullEntries)+completionHistoryRows)
		for _, entry := range fullEntries {
			seenCommand[entry.Command] = struct{}{}
		}
		merged := 0
		for _, entry := range cmdhistory.SuggestAllFull(state.everyGhostEntries(), line, completionHistoryRows*2) {
			if merged >= completionHistoryRows {
				break
			}
			if _, ok := seenCommand[entry.Command]; ok {
				continue
			}
			seenCommand[entry.Command] = struct{}{}
			fullEntries = append(fullEntries, entry)
			merged++
		}

		// If we have 2+ matches, calculate common prefix and add it first.
		// Exclude commands that are a prefix of another command, so the
		// common prefix is not dragged down by shorter partial commands
		// (e.g. "ip" and "ip route" should not shorten the prefix of
		// "ip route get 8.8.8.8" and "ip route get 9.9.9.9").
		if len(fullEntries) >= 2 {
			filtered := filterPrefixEntries(fullEntries)
			if len(filtered) >= 2 {
				commonPrefix := prefixWordEnd(cmdhistory.CommonPrefix(entryCommands(filtered)))
				if len(commonPrefix) > len(line) {
					insertText := commonPrefix[len(line):]
					rows = append(rows, completion.Candidate{Text: commonPrefix, Insert: insertText, Desc: state.messages.Completion.PrefixRow, Kind: completion.KindCommand})
				}
			}
		}

		// Add individual matches
		now := time.Now()
		for _, entry := range fullEntries {
			insertText := entry.Command[len(line):]
			candidate := completion.Candidate{Text: entry.Command, Insert: insertText, Desc: humanRelativeTime(now, entry.Used, state.messages.Completion), Kind: completion.KindCommand, FromHistory: true, HistoryScopeKnown: hostLoaded}
			if _, onHost := hostCommands[entry.Command]; onHost {
				candidate.HistoryHost = host
			}
			rows = append(rows, candidate)
		}
	}
	return rows
}

// addSnippetCandidates offers the configured quick commands the line continues
// into, after the history and before the public catalog: they are the user's
// own configuration, so they outrank the catalog, and they need no learning to
// be on (#1084, #1200). The inline ghost offers the same text, but it stays
// quiet when several quick commands share a prefix; the list is where they are
// all named.
//
// A quick command is also offered when the line types its name rather than its
// command (#2020), a keyword from inside that name (#2156), or the name in
// pinyin initials or syllables (#2913): the name is a label, so accepting that
// row replaces the typed text with the command instead of continuing it. A line
// that is a prefix of the command keeps the plain continuation, which is the
// smaller change to the line and never rewrites what the user typed.
//
// A command that cannot be typed as one line still has a name row: accepting it
// pastes the command onto the prompt as text, so the code appears and waits for
// the user's own Enter. A template variable has no value yet, so that row opens
// the variables dialog; a line break the shell cannot paste safely opens the
// snippet picker, which is the flow that asks before sending.
func (state *State) addSnippetCandidates(line string, add func(completion.Candidate)) {
	if !snippetHintLine(line) {
		return
	}
	for _, entry := range state.snippets.list {
		if entry.BoundHost == "" && snippetHintCandidate(line, entry.Command) {
			add(completion.Candidate{
				Text:         entry.Command,
				Insert:       entry.Command[len(line):],
				Desc:         state.messages.Tools.SnippetsTitle,
				Kind:         completion.KindCommand,
				Snippet:      true,
				SnippetGroup: entry.Group,
				SnippetIcon:  entry.Icon.saved(),
			})
		}
	}
	// Name matches come after every command suffix: continuing what the user
	// typed is the smaller change. A prefix of the name is the stronger name
	// match, then a keyword found inside a name, then the name read in pinyin.
	for tier := 0; tier < 3; tier++ {
		for index := range state.snippets.list {
			entry := &state.snippets.list[index]
			if entry.BoundHost != "" || snippetHintCandidate(line, entry.Command) {
				continue
			}
			var matched bool
			switch tier {
			case 0:
				matched = snippetNamePrefixCandidate(line, *entry)
			case 1:
				matched = snippetNameKeywordCandidate(line, *entry)
			case 2:
				matched = snippetNamePinyinCandidate(line, *entry)
			}
			if !matched {
				continue
			}
			state.addSnippetNameCandidates(index, entry, add)
		}
	}
}

// addSnippetNameCandidates offers the row for a quick command the line named.
// A command that can be typed on one line replaces the typed text with it; one
// that cannot still has a row, which pastes the code or asks for its values.
func (state *State) addSnippetNameCandidates(index int, entry *snippet, add func(completion.Candidate)) {
	if snippetTypable(entry.Command) {
		add(completion.Candidate{
			Text:         entry.Command,
			Insert:       entry.Command,
			Desc:         entry.Name,
			Kind:         completion.KindCommand,
			ReplaceLine:  true,
			Snippet:      true,
			SnippetGroup: entry.Group,
			SnippetIcon:  entry.Icon.saved(),
		})
		return
	}
	add(completion.Candidate{
		Text:         snippetPreview(entry.Command),
		Desc:         entry.Name,
		Kind:         completion.KindCommand,
		Snippet:      true,
		SnippetSend:  true,
		SnippetIndex: index,
		SnippetGroup: entry.Group,
		SnippetIcon:  entry.Icon.saved(),
	})
}

// snippetPreview is the one-line command a send row shows: the first line of a
// multi-line command, marked as cut, so the list never paints a line break.
func snippetPreview(command string) string {
	if index := strings.IndexByte(command, '\n'); index >= 0 {
		return command[:index] + " …"
	}
	return command
}

// completionKey handles keys while the list is open. Printable keys stay with
// the terminal; an explicit list closes on the next typed byte, while an
// automatic one follows the line and closes on the keys that end it.
func (state *State) completionKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	list := &state.completion.list
	if !list.active {
		return gfx.EventResult{}, false
	}
	if state.modal != modalNone {
		state.closeCompletionList()
		return gfx.EventResult{}, false
	}
	session := state.completionSession()
	if session == nil || session.term.preedit.Composing {
		state.closeCompletionList()
		return gfx.EventResult{}, false
	}
	handled := gfx.EventResult{Handled: true, Repaint: true}
	if event.Release {
		if session.term.consumeAcceptedKey(event) {
			return handled, true
		}
		return gfx.EventResult{}, false
	}
	// The accept-suggestion key takes the highlighted row, or the first row when
	// none is highlighted, so the one "accept completion" key works in the list
	// mode just as it does for the inline suggestion. The list's own keys keep
	// their meaning even when one of them is bound as the accept key.
	if state.acceptListSuggestion(event, session) {
		return handled, true
	}
	if len(list.candidates) == 0 {
		// A loading row has nothing to choose. Enter still runs the line; the
		// other keys leave the terminal alone.
		switch event.Key {
		case gfx.KeyEscape:
			session.term.noteAcceptedKey(event)
			state.dismissCompletion(session)
			return handled, true
		case gfx.KeyEnter:
			state.closeCompletionList()
			return gfx.EventResult{}, false
		case gfx.KeyTab:
			if state.history.tabCycle && list.chain && event.Modifiers == 0 && !event.Repeat {
				// The rows of the directory the previous Tab completed are
				// still loading; keep this press for them instead of handing
				// it to the shell.
				list.chainTabs++
				return handled, true
			}
			state.closeCompletionList()
			return gfx.EventResult{}, false
		}
		return gfx.EventResult{}, false
	}
	// A key handed back to the shell must see the last selected edit, even
	// if the echo from an earlier selection has not arrived yet.
	passToShell := func() (gfx.EventResult, bool) {
		flushed := !list.cycle.active || state.completionFlushCycle(session)
		state.closeCompletionList()
		if !flushed {
			session.term.noteAcceptedKey(event)
			return handled, true
		}
		return gfx.EventResult{}, false
	}

	switch event.Key {
	case gfx.KeyEscape:
		session.term.noteAcceptedKey(event)
		state.completionFlushPendingCycle(session)
		state.dismissCompletion(session)
		return handled, true
	case gfx.KeyEnter:
		if event.Repeat {
			return handled, true
		}
		if event.Modifiers != 0 {
			return passToShell()
		}
		if list.cycle.active {
			if list.selected < 0 || list.selected >= len(list.candidates) {
				session.term.noteAcceptedKey(event)
				state.closeCompletionList()
				return handled, true
			}
			selected := list.candidates[list.selected]
			if selected.SnippetSend || (list.cycle.historySelection && !selected.FromHistory) {
				session.term.noteAcceptedKey(event)
				state.acceptCompletionWith(session, !list.cycle.historySelection)
				return handled, true
			}
			return passToShell()
		}
		if list.auto && list.selected < 0 {
			// The automatic menu is a filter, not the line: Enter runs what was
			// typed. An arrow key chooses a row and makes Enter accept it.
			state.closeCompletionList()
			return gfx.EventResult{}, false
		}
		session.term.noteAcceptedKey(event)
		state.acceptCompletion(session)
		return handled, true
	case gfx.KeyTab:
		if !state.history.tabCycle {
			// Tab belongs to the shell's own completion unless the user asked
			// the list to take it.
			return passToShell()
		}
		if event.Modifiers&^gfx.ModifierShift != 0 {
			return gfx.EventResult{}, false
		}
		if event.Repeat {
			return handled, true
		}
		session.term.noteAcceptedKey(event)
		step := 1
		if event.Modifiers&gfx.ModifierShift != 0 {
			step = -1
		}
		if step > 0 && list.chain && !list.cycle.active && (list.loading || len(list.candidates) == 0) {
			// The directory's rows are not in yet; hold the key for them.
			list.chainTabs++
			return handled, true
		}
		if !state.completionStep(session, step) {
			state.closeCompletionList()
			return gfx.EventResult{}, false
		}
		return handled, true
	case gfx.KeyUp:
		if event.Modifiers != 0 {
			return gfx.EventResult{}, false
		}
		session.term.noteAcceptedKey(event)
		state.completionMove(-1)
		if !state.completionFollowSelection(session, -1) {
			state.closeCompletionList()
			return gfx.EventResult{}, false
		}
		return handled, true
	case gfx.KeyDown:
		if event.Modifiers != 0 {
			return gfx.EventResult{}, false
		}
		session.term.noteAcceptedKey(event)
		state.completionMove(1)
		if !state.completionFollowSelection(session, 1) {
			state.closeCompletionList()
			return gfx.EventResult{}, false
		}
		return handled, true
	case gfx.KeyPageUp:
		session.term.noteAcceptedKey(event)
		state.completionMove(-completionRows)
		if !state.completionFollowSelection(session, -1) {
			state.closeCompletionList()
			return gfx.EventResult{}, false
		}
		return handled, true
	case gfx.KeyPageDown:
		session.term.noteAcceptedKey(event)
		state.completionMove(completionRows)
		if !state.completionFollowSelection(session, 1) {
			state.closeCompletionList()
			return gfx.EventResult{}, false
		}
		return handled, true
	case gfx.KeyHome:
		session.term.noteAcceptedKey(event)
		list.selected, list.top = 0, 0
		if !state.completionFollowSelection(session, 1) {
			state.closeCompletionList()
			return gfx.EventResult{}, false
		}
		return handled, true
	case gfx.KeyEnd:
		if list.selected < 0 && state.acceptKeyIsRight() && state.shellSuggestionVisible(session) {
			// End is the shipped accept key's alias on inline suggestions; when
			// the shell draws one, it takes the key just as it does at a bare
			// prompt instead of jumping to the last list row.
			return gfx.EventResult{}, false
		}
		session.term.noteAcceptedKey(event)
		list.selected = len(list.candidates) - 1
		list.clamp()
		if !state.completionFollowSelection(session, -1) {
			state.closeCompletionList()
			return gfx.EventResult{}, false
		}
		return handled, true
	}
	return gfx.EventResult{}, false
}

// acceptKeyIsRight reports whether accept-suggestion is still the shipped
// Right binding, the one for which End is an inline-suggestion alias.
func (state *State) acceptKeyIsRight() bool {
	return state.shortcuts.chords.Chord(shortcutAcceptSuggestion) == (keymap.Chord{Key: gfx.KeyRight})
}

// shellSuggestionVisible reports whether the shell itself paints an inline
// suggestion after the cursor. Such a suggestion is visible text the user can
// accept with the shell's own keys until they choose a row of Motty's list.
func (state *State) shellSuggestionVisible(session *Session) bool {
	if session == nil || session.term == nil {
		return false
	}
	return session.term.recorder.ShellSuggestion(cmdhistory.TermScreen{Term: session.term.screen})
}

// acceptListSuggestion takes the highlighted candidate when the user presses the
// accept-suggestion key (Right by default), or the list's first candidate when
// none is highlighted, so the one "accept completion" key works in the list
// mode as it does for the inline suggestion. A candidate that is not on the
// first row is taken after the arrows or Tab have moved the selection to it.
// The keys the list itself defines — Enter, Tab, the arrows, PageUp/PageDown,
// Home/End and Escape — keep their meaning even when the user binds one of them
// as the accept key, because those are the list's own controls.
func (state *State) acceptListSuggestion(event gfx.KeyEvent, session *Session) bool {
	if event.Release || event.Repeat {
		return false
	}
	accept := state.shortcuts.chords.Chord(shortcutAcceptSuggestion)
	if !accept.Valid() {
		return false
	}
	chord, ok := keymap.FromEvent(event)
	if !ok || chord != accept {
		return false
	}
	switch event.Key {
	case gfx.KeyEnter, gfx.KeyTab, gfx.KeyUp, gfx.KeyDown,
		gfx.KeyPageUp, gfx.KeyPageDown, gfx.KeyHome, gfx.KeyEnd, gfx.KeyEscape:
		return false
	}
	list := &state.completion.list
	if len(list.candidates) == 0 {
		return false
	}
	if list.selected < 0 && state.shellSuggestionVisible(session) {
		// The automatic list opens beside a shell's own inline suggestion with
		// no row highlighted. Until the user chooses a row, the accept key
		// belongs to the suggestion already on screen: fish and
		// zsh-autosuggestions take their suggestion with Right, and Motty's
		// list must not silently type its first row instead.
		return false
	}
	if list.selected < 0 || list.selected >= len(list.candidates) {
		list.selected = 0
	}
	session.term.noteAcceptedKey(event)
	state.acceptCompletion(session)
	return true
}

func (list *completionPopup) clamp() {
	if list.selected < 0 {
		list.top = 0
		return
	}
	if list.selected >= len(list.candidates) {
		list.selected = len(list.candidates) - 1
	}
	if list.selected < list.top {
		list.top = list.selected
	}
	if list.selected >= list.top+completionRows {
		list.top = list.selected - completionRows + 1
	}
	if top := len(list.candidates) - completionRows; list.top > top {
		list.top = max(top, 0)
	}
	if list.top < 0 {
		list.top = 0
	}
}

func (state *State) completionMove(delta int) {
	list := &state.completion.list
	if len(list.candidates) == 0 {
		return
	}
	last := len(list.candidates) - 1
	switch {
	case list.selected < 0 && delta > 0:
		list.selected = 0
	case list.selected < 0:
		list.selected = last
	case delta == 1 && list.selected == last:
		// Down past the last row arrives at the first, as the app's menus do;
		// a page step stays on the edge.
		list.selected = 0
	case delta == -1 && list.selected == 0:
		list.selected = last
	default:
		// Clamp upward steps at the first row; clamp() treats negative indices
		// as the unselected sentinel for fresh automatic popups.
		list.selected = max(list.selected+delta, 0)
	}
	list.clamp()
}

// completionCycleEchoing reports whether session owns an active Tab cycle whose
// last edit is still echoing from the shell.
func (state *State) completionCycleEchoing(session *Session) bool {
	if session == nil || session.term == nil {
		return false
	}
	list := &state.completion.list
	t := session.term
	return list.active && list.cycle.active && list.sessionID == session.ID && list.owner == t &&
		t.suggestionPending != nil && t.folderToken == list.token && t.inputGuard.epoch == list.epoch
}

// completionStep types the next row of the open list on the prompt line, one
// row per Tab. delta is +1 for Tab and -1 for Shift+Tab; the cycle wraps. The
// list keeps the rows it was built with, because the prompt line no longer
// matches the word those rows answer.
//
// When an earlier cycle step is still echoing over a remote link, rapid Tab
// presses advance the highlighted candidate immediately and coalesce the wire
// edit until the echo lands (or Enter/typing flushes it).
//
// It reports whether the key stayed with the list. false means the session can
// no longer prove this line; the caller closes the list and lets Tab reach the
// shell, which is what Tab meant before the list opened.
func (state *State) completionStep(session *Session, delta int) bool {
	if session == nil || session.term == nil {
		return false
	}
	if session.term.takeOutput != nil {
		session.term.takeOutput()
	}
	list := &state.completion.list
	if !list.active || list.sessionID != session.ID || list.owner != session.term || len(list.candidates) == 0 {
		return false
	}
	list.cycle.historySelection = false
	if state.completionCycleEchoing(session) {
		if delta > 0 && completionCycleUniqueDir(list) {
			// The row already completed a directory on its own; this press
			// belongs to that directory's rows, once the edit echoes.
			list.chain = true
			list.chainTabs++
			return true
		}
		index, ok := completionCycleRowNear(list.candidates, list.cycle.index+delta, delta)
		if !ok {
			return false
		}
		list.cycle.index = index
		list.selected = index
		list.clamp()
		return true
	}
	t := session.term
	if list.auto && !list.cycle.active && t.promptVersion != list.version {
		// Typed characters after the list opened are still echoing; keep the
		// key until the rebuilt candidates arrive instead of editing stale text.
		return true
	}
	line, ok := t.recorder.LineAllowingSuggestion(cmdhistory.TermScreen{Term: t.screen})
	if !ok || cmdhistory.Secret(line) {
		return false
	}
	if list.chain && !list.cycle.active {
		if delta > 0 && (list.loading || len(list.candidates) == 0) {
			return true
		}
		list.chain = false
		if delta > 0 && list.chainTabs > 0 {
			list.chainTabs--
		} else if delta < 0 {
			list.chainTabs = 0
		}
	}
	base, start := line, 0
	switch {
	case list.cycle.active && line == list.cycle.line:
		base, start = list.cycle.base, list.cycle.index+delta
	case list.selected >= 0 && delta < 0:
		// The shortcut's list starts on its first row; Shift+Tab steps back
		// from it, as it would from any highlighted row.
		base, start = line, list.selected-1
	case list.selected >= 0 && list.selected < len(list.candidates) && list.candidates[list.selected].SnippetSend:
		// A highlighted send row already leaves the typed label untouched, so
		// Tab steps to the next row instead of repeating a visual no-op.
		base, start = line, list.selected+delta
	case list.selected >= 0:
		base, start = line, list.selected
	case delta < 0:
		base, start = line, len(list.candidates)-1
	}
	index, ok := completionCycleRowNear(list.candidates, start, delta)
	if !ok {
		return false
	}
	return state.completionTypeRow(session, list, index, base, line)
}

// completionFollowSelection keeps the prompt line aligned with the row the
// arrows moved to. A history row can start this cycle without Tab.
func (state *State) completionFollowSelection(session *Session, step int) bool {
	list := &state.completion.list
	// completionMove already ran against the pre-drain candidate list, so its
	// highlight may point at a row the pending echo is about to replace. Remember
	// it so a pending-rebuild path can undo the move and leave the list waiting
	// unhighlighted instead of acting on a stale row.
	moved := list.selected
	index := moved
	start := !list.cycle.active
	if start && (index < 0 || index >= len(list.candidates) || !list.candidates[index].FromHistory) {
		return true
	}
	// Drain queued output first: a typed char whose echo is still pending (or
	// queued and unpumped) leaves the prompt version out of step with the
	// snapshot recorded when the list opened. Validating that pre-drain
	// snapshot rejects the row, closes the list, and forwards the arrow to the
	// shell — letting readline walk its own history over the typed prefix.
	if session != nil && session.term != nil && session.term.takeOutput != nil {
		session.term.takeOutput()
	}
	if session == nil || !list.active || list.sessionID != session.ID || list.owner != session.term {
		return false
	}
	if start {
		t := session.term
		// The automatic list is rebuilt from the live line; if a typed char's
		// echo has not landed yet, keep the key until the rebuild arrives, the
		// same way Tab does in completionStep, instead of passing the arrow
		// through to the shell. The move ran against the stale candidate list, so
		// undo its highlight: an unselected list waiting for the rebuild cannot
		// steer Enter into a stale accept path.
		if list.auto && t.promptVersion != list.version {
			list.selected = -1
			list.top = 0
			return true
		}
		// A drain that landed the echo rebuilt the list and reset selected; the
		// move's row no longer names a candidate. Keep the key and wait unhighlighted
		// rather than forwarding the arrow or accepting a rebuilt row the user never
		// pointed at.
		if list.selected != moved || moved < 0 || moved >= len(list.candidates) ||
			!list.candidates[moved].FromHistory {
			list.selected = -1
			list.top = 0
			return true
		}
		snapshot := list.suggestionSnapshot
		if list.selected != index || index >= len(list.candidates) || !list.candidates[index].FromHistory ||
			state.suggestionOwner(snapshot) == nil {
			return false
		}
		if !state.completionTypeRow(session, list, index, snapshot.line, snapshot.line) {
			return false
		}
		list.cycle.historySelection = true
		return true
	}
	if !list.cycle.active {
		return false
	}
	index, ok := completionCycleRowNear(list.candidates, list.selected, step)
	if !ok {
		return false
	}
	list.selected = index
	list.clamp()
	if state.completionCycleEchoing(session) {
		list.cycle.index = index
		return true
	}
	return state.completionTypeRow(session, list, index, list.cycle.base, list.cycle.line)
}

// completionSyncCycle sends a coalesced cycle row once the previous in-flight
// row has finished echoing onto the screen.
func (state *State) completionSyncCycle(session *Session, current string) bool {
	list := &state.completion.list
	index := list.cycle.index
	if index < 0 || index >= len(list.candidates) {
		return false
	}
	if completionCycleLine(list.cycle.base, list.candidates[index]) == current {
		return true
	}
	return state.completionTypeRow(session, list, index, list.cycle.base, current)
}

// completionFlushPendingCycle flushes any coalesced Tab-cycle row before new
// user input reaches the shell.
func (state *State) completionFlushPendingCycle(session *Session) {
	list := &state.completion.list
	if session == nil || !list.active || !list.cycle.active || list.sessionID != session.ID {
		return
	}
	state.completionFlushCycle(session)
}

// completionFlushCycle sends any coalesced Tab-cycle row that moved ahead of
// the shell while an earlier row echoed. It reports whether the cycle's chosen
// row is on (or queued for) the prompt line.
func (state *State) completionFlushCycle(session *Session) bool {
	if session == nil || session.term == nil {
		return false
	}
	if session.term.takeOutput != nil {
		session.term.takeOutput()
	}
	list := &state.completion.list
	if !list.active || !list.cycle.active || list.sessionID != session.ID || list.owner != session.term {
		return false
	}
	index := list.cycle.index
	if index < 0 || index >= len(list.candidates) {
		return false
	}
	candidate := list.candidates[index]
	if !completionRowSafe(candidate) {
		return false
	}
	target := completionCycleLine(list.cycle.base, candidate)
	if len(target) > cmdhistory.MaxCommand || strings.IndexFunc(target, unicode.IsControl) >= 0 || cmdhistory.Secret(target) {
		return false
	}
	if target == list.cycle.line {
		return true
	}
	if !state.completionCycleEchoing(session) {
		return state.completionTypeRow(session, list, index, list.cycle.base, list.cycle.line)
	}
	owner := state.cycleInFlightOwner(list.suggestionSnapshot, list.cycle.line)
	if owner == nil {
		return false
	}
	if edit := completionLineEdit(list.cycle.line, target, owner.term.deleteKeys.EraseByte()); edit != nil {
		state.completion.typingCycle = true
		accepted := owner.term.sendInput(edit, false, true)
		state.completion.typingCycle = false
		if !accepted {
			return false
		}
		owner.term.suggestionPending = &suggestionEcho{line: target, token: owner.term.folderToken, epoch: owner.term.inputGuard.epoch}
	}
	list.cycle.line = target
	list.selected = index
	list.suggestionSnapshot = state.captureSuggestion(owner, target)
	list.clamp()
	return true
}

// completionTypeRow writes the row at index onto the prompt line, replacing
// what the previous row of the same cycle put there, without accepting the
// line. base is the line the rows were matched against; current is the line the
// prompt shows now.
//
// It revalidates the session and the line exactly as accepting does: a row is
// only typed when the prompt still belongs to the list's snapshot. It reports
// true when the row is on the line (or already was) and the list may step on.
func (state *State) completionTypeRow(session *Session, list *completionPopup, index int, base, current string) bool {
	if index < 0 || index >= len(list.candidates) {
		return false
	}
	candidate := list.candidates[index]
	if !completionRowSafe(candidate) {
		return false
	}
	target := completionCycleLine(base, candidate)
	if len(target) > cmdhistory.MaxCommand || strings.IndexFunc(target, unicode.IsControl) >= 0 || (candidate.FromHistory && cmdhistory.Secret(target)) {
		return false
	}
	wasAccepting := state.completion.accepting
	state.completion.accepting = true
	owner := state.suggestionOwner(state.captureSuggestion(session, current))
	state.completion.accepting = wasAccepting
	if owner == nil || !state.completionEligible(owner) {
		return false
	}
	if edit := completionLineEdit(current, target, owner.term.deleteKeys.EraseByte()); edit != nil {
		state.completion.typingCycle = true
		accepted := owner.term.sendInput(edit, false, true)
		state.completion.typingCycle = false
		if !accepted {
			return false
		}
		owner.term.suggestionPending = &suggestionEcho{line: target, token: owner.term.folderToken, epoch: owner.term.inputGuard.epoch}
	}
	list.cycle = completionCycle{active: true, historySelection: list.cycle.historySelection, base: base, index: index, line: target}
	list.selected = index
	list.suggestionSnapshot = state.captureSuggestion(owner, target)
	list.clamp()
	return true
}

// acceptCompletion appends the selected suffix, or types the whole line of a row
// that named the typed text. Before typing it drains queued output and rechecks
// the session, terminal, prompt version and line the list was built from; a
// mismatch drops the acceptance silently.
func (state *State) acceptCompletion(session *Session) {
	state.acceptCompletionWith(session, false)
}

func (state *State) acceptCompletionWith(session *Session, runQuickCommand bool) {
	list := state.completion.list
	if !list.active {
		return
	}
	// Draining output during acceptance or revalidation must neither reopen the
	// automatic menu nor fire a coalesced cycle edit before the chosen row acts.
	wasAccepting := state.completion.accepting
	state.completion.accepting = true
	defer func() { state.completion.accepting = wasAccepting }()
	drained := false
	if list.cycle.active {
		if session != nil && session.term != nil && session.term.takeOutput != nil {
			session.term.takeOutput()
		}
		drained = true
		list = state.completion.list
		if !list.active {
			return
		}
		send := list.selected >= 0 && list.selected < len(list.candidates) && list.candidates[list.selected].SnippetSend
		if !send {
			// Tab has already put a row on the line: a click replaces that row
			// with the chosen one instead of appending a second suffix to it.
			state.completion.list.cycle.index = list.selected
			ok := state.completionFlushCycle(session)
			state.closeCompletionList()
			if ok {
				state.completionHold(session, list.auto)
			}
			return
		}
		if state.completionCycleEchoing(session) {
			owner := state.cycleInFlightOwner(list.suggestionSnapshot, list.cycle.line)
			state.closeCompletionList()
			if owner == nil {
				return
			}
			owner.term.suggestionPending = nil
			state.typeQuickCommand(owner, list.candidates[list.selected].SnippetIndex, runQuickCommand)
			state.completionHold(owner, list.auto)
			return
		}
		// A send row has no text of its own: the ordinary acceptance below puts
		// the quick command on the prompt (and runs it when Enter finished a
		// Tab cycle, matching a single-line quick command).
	}
	selected := list.selected
	hasCandidate := selected >= 0 && selected < len(list.candidates)
	var candidate completion.Candidate
	if hasCandidate {
		candidate = list.candidates[selected]
	}
	snapshot := list.suggestionSnapshot
	auto := list.auto
	if !drained && session != nil && session.term != nil && session.term.takeOutput != nil {
		session.term.takeOutput()
	}
	state.closeCompletionList()
	if !hasCandidate {
		return
	}
	session = state.suggestionOwner(snapshot)
	if session == nil || !state.completionEligible(session) {
		return
	}
	switch {
	case candidate.Kind == completion.KindPath:
		state.sendPathSuggestion(session, candidate.Insert)
	case candidate.SnippetSend:
		// The quick command cannot be typed into the prompt as the user's own
		// keys, so it is pasted as text instead. When Enter finishes a Tab
		// cycle, run it immediately so it matches a single-line quick command
		// in the same cycle; arrow-selection, Right, and click only paste it.
		// A template has no value yet and a line break may not be pasteable, so
		// those stay with the flows that ask before sending.
		state.typeQuickCommand(session, candidate.SnippetIndex, runQuickCommand)
	case candidate.ReplaceLine:
		state.sendReplacement(session, candidate.Insert)
	default:
		state.sendSuggestion(session, candidate.Insert, candidate.FromCatalog)
	}
	state.completionHold(session, auto)
}

// completionHold keeps an automatic list from reopening on the echo of an
// accepted row: a menu under the next key would take it.
func (state *State) completionHold(session *Session, auto bool) {
	if !auto {
		return
	}
	if state.completion.autoHold == nil {
		state.completion.autoHold = completionAutoHolds{}
	}
	state.completion.autoHold.add(session.ID)
}

// clickCompletion handles the list's controls.
func (state *State) clickCompletion(id gfx.ID) bool {
	if id == hitCompletionOpen {
		state.openCompletions()
		return true
	}
	if id == hitCompletionDismiss {
		if session := state.completionSession(); state.completion.list.auto && session != nil {
			state.dismissCompletion(session)
		} else {
			state.closeCompletionList()
		}
		return true
	}
	if id.Scope() == hitCompletionRemove {
		state.clickCompletionHistoryRemove(id)
		return true
	}
	list := &state.completion.list
	if !list.active {
		return false
	}
	index, ok := id.In(hitCompletionList)
	if !ok {
		return false
	}
	if index < 0 || index >= len(list.candidates) {
		return false
	}
	list.selected = index
	if session := state.completionSession(); session != nil {
		state.acceptCompletion(session)
	}
	return true
}

// declareCompletionList declares the open list as a page Popover over the grid,
// anchored to the input's first cell and flipped above it when the terminal has
// no room below. The rows themselves stay hand-painted in the popover's body
// slot.
func (state *State) declareCompletionList(session *Session, bounds gfx.Rect, geometry terminalGeometry) {
	list := &state.completion.list
	if !list.active || list.sessionID != session.ID || state.modal != modalNone {
		list.open = false
		return
	}
	if !state.completionEligible(session) || len(list.candidates) == 0 && !list.loading {
		list.open = false
		return
	}
	cellWidth, cellHeight := state.cellWidth, state.cellHeight
	cursor, geometry := session.term.caretLayout(geometry, cellWidth, cellHeight)
	// The rows answer the whole command line, not the word at the cursor, so
	// the list hangs from the input's first cell — just past the prompt — and
	// its left edge stays put while typing or stepping through candidates moves
	// the cursor. Its row is still the line being edited, so it opens under the
	// line and flips above it only when the terminal has no room below.
	column := cursor.X
	if input, ok := session.term.recorder.InputColumn(cmdhistory.TermScreen{Term: session.term.screen}); ok {
		column = input
	}
	x := geometry.left + float32(column)*cellWidth
	y := geometry.top + float32(cursor.Y)*cellHeight
	area := geometry.area
	x = min(max(x, area.X+2), area.X+max(area.Width-2, 2))
	y = min(max(y, area.Y+2), area.Y+max(area.Height-2, 2))
	anchorRect := gfx.Rect{X: x, Y: y, Width: max(cellWidth, 2), Height: max(cellHeight, 2)}

	visible := min(len(list.candidates), completionRows)
	width := completionWidth(area.Width)
	// The page Popover reserves its border in the layout; the old card painted
	// it inside. Shortening the slot by the two border pixels makes the surface
	// and the body land where the old popover put them.
	list.visibleRows = visible
	list.slotHeight = float32(max(visible, 1))*completionRowHeight + 4 - 2

	if list.body == nil {
		list.body = state.declareCompletionListBody
	}
	if list.draw == nil {
		list.draw = state.drawCompletionListBody
	}
	anchor := ui.Slot().Absolute().Left(anchorRect.X-bounds.X).Top(anchorRect.Y-bounds.Y).
		Size(anchorRect.Width, anchorRect.Height)
	list.open = true
	spec := ui.PopoverSpec{
		Scope:            completionScope.ID(tree.Name("popover")),
		DismissID:        hitCompletionDismiss,
		Side:             components.PopoverBottom,
		Align:            ui.Start,
		Offset:           2,
		Width:            width,
		Padding:          components.DropdownMenuPadding, // the rows line up with the app's menus
		KeepOpenOnAnchor: true,
		// The hand-painted list appeared at once; the page popover would otherwise
		// play its entrance.
		Instant: true,
	}
	if ui.Popover(anchor, &list.open, spec, list.body) {
		list.open = false
	}
}

// declareCompletionListBody declares the one slot that paints the list's rows.
func (state *State) declareCompletionListBody() {
	list := &state.completion.list
	ui.Slot().FillWidth().Height(list.slotHeight).Draw(list.draw)
}

// drawCompletionListBody paints the rows into the old popover's body box. The
// page insets the slot by its border, so expanding it by that pixel restores the
// old content rectangle.
func (state *State) drawCompletionListBody(d *ui.DrawContext) {
	list := &state.completion.list
	body := gfx.Rect{X: d.Rect.X - 1, Y: d.Rect.Y - 1, Width: d.Rect.Width + 2, Height: d.Rect.Height + 2}
	if len(list.candidates) == 0 {
		state.paintCompletionNote(d.Canvas, body)
		return
	}
	state.paintCompletionRows(d.Canvas, body, list.visibleRows)
}

// paintCompletionNote draws the one row of a list whose directory is still
// being read. It is not a candidate: nothing here can be chosen or typed.
func (state *State) paintCompletionNote(canvas *gfx.Canvas, body gfx.Rect) {
	text := gfx.Rect{X: body.X + completionTextInset, Y: body.Y + 3, Width: body.Width - completionTextInset - completionTextEnd, Height: body.Height - 6}
	canvas.Clip(text)
	canvas.Label(state.messages.Completion.Loading, text, gfx.TextStyle{Size: metrics.FontSizeS, Color: state.pal.faint})
	canvas.Unclip()
}

func (state *State) paintCompletionRows(canvas *gfx.Canvas, body gfx.Rect, visible int) {
	list := &state.completion.list
	clear(list.historyRemoves[visible:])
	mainStyle := gfx.TextStyle{Size: metrics.FontSizeS, Color: state.pal.text}
	descStyle := gfx.TextStyle{Size: metrics.FontSizeS, Color: state.pal.faint}
	selectedText := gfx.TextStyle{Size: metrics.FontSizeS, Color: state.pal.onAccent}
	selectedDesc := gfx.TextStyle{Size: metrics.FontSizeS, Color: state.pal.onAccent}
	icons := state.completionShowsIcons()
	textStart := completionTextInset
	if icons {
		textStart = completionTextStart
	}
	for row := 0; row < visible; row++ {
		index := list.top + row
		if index >= len(list.candidates) {
			clear(list.historyRemoves[row:])
			return
		}
		candidate := &list.candidates[index]
		bounds := gfx.Rect{X: body.X, Y: body.Y + float32(row)*completionRowHeight, Width: body.Width, Height: completionRowHeight}
		id := hitCompletionList.At(index)
		remove := state.completionHistoryRemoveAt(row, index, candidate)
		selected := index == list.selected
		hovered := canvas.Hovered() == id || !remove.IsZero() && canvas.Hovered() == remove
		switch {
		case selected:
			canvas.Rounded(bounds, radius.item, state.pal.accent)
		case hovered:
			// The menus' own hover fill, so a row is as clickable as they are.
			canvas.Rounded(bounds, radius.item, state.pal.surfaceHot)
		}
		canvas.HitWithOptions(id, bounds, candidate.Text, gfx.HitOptions{
			// The grid keeps the keyboard and the IME; the list is operated by
			// the completion keys and by the pointer, so a press must not move
			// focus to this row and take the terminal's keys with it.
			Role: gfx.RoleOption, SkipTab: true, SkipFocus: true, Selected: selected, Cursor: gfx.PointerCursorHand,
		})
		if candidate.Kind == completion.KindPath || candidate.Snippet {
			// A path and a quick command each carry the glyph their row stands
			// for: the file or folder, or the icon the user gave the quick
			// command (the lightning when it kept the automatic one). A command
			// or option borrowed from history or the catalog gets no invented
			// glyph, and the column they leave empty keeps every row's text on
			// one line.
			icon := state.completionRowIcon(candidate)
			iconColor := state.pal.faint
			tinted := false
			if candidate.Snippet {
				if accent := hostAccent(state.snippets.groupColor(candidate.SnippetGroup)); accent.Alpha > 0 {
					// A quick command's glyph carries its group's colour, the same
					// marking the Snippets page puts on the group's folder, so the
					// row says which group it belongs to here as it does there.
					iconColor, tinted = accent, true
				}
			}
			switch {
			case selected:
				iconColor = state.pal.onAccent
			case hovered && !tinted:
				iconColor = state.pal.text
			}
			iconRect := gfx.Rect{
				X: bounds.X + completionIconInset, Y: bounds.Y + (bounds.Height-completionIconSize)/2,
				Width: completionIconSize, Height: completionIconSize,
			}
			canvas.DrawIcon(icon, iconRect, iconColor)
		}
		textEnd := completionTextEnd
		if !remove.IsZero() {
			state.paintCompletionHistoryRemove(canvas, remove, bounds, candidate.HistoryHost, selected)
			textEnd += completionRemoveSize
		}
		text := gfx.Rect{X: bounds.X + textStart, Y: bounds.Y + 3, Width: bounds.Width - textStart - textEnd, Height: bounds.Height - 6}
		textStyle, detailStyle := mainStyle, descStyle
		if selected {
			textStyle, detailStyle = selectedText, selectedDesc
		}
		if candidate.Desc != "" {
			detailWidth := canvas.TextWidth(candidate.Desc, metrics.FontSizeS)
			if detailWidth < min(bounds.Width*0.55, text.Width-20) {
				text.Width -= detailWidth + 10
				detail := gfx.Rect{X: bounds.X + bounds.Width - detailWidth - textEnd, Y: bounds.Y + 3, Width: detailWidth, Height: bounds.Height - 6}
				canvas.Label(candidate.Desc, detail, detailStyle)
			}
		}
		// A row is a candidate's whole text, and a path can name a directory far
		// wider than the list is allowed to be. Cut its middle rather than its
		// end: what tells one candidate from its neighbours is the last name,
		// not the parent they share.
		label := canvas.FitLineMiddle(candidate.Text, textStyle.Size, textStyle.Weight, text.Width)
		paintCompletionMatch(canvas, candidate.Text, label, candidate.MatchBytes, text, textStyle)
		canvas.Label(label, text, textStyle)
	}
}

// completionRowIcon is the glyph a row shows: a path's file or the folder it
// opens, the icon the user gave a quick command, or the automatic command mark
// for a quick command that kept it.
func (state *State) completionRowIcon(candidate *completion.Candidate) gfx.Icon {
	if candidate.Kind == completion.KindPath {
		if candidate.Dir {
			return lucideIcons[iconFolderOpen]
		}
		return lucideIcons[iconFile]
	}
	return state.snippetIconArt(snippetIconFrom(candidate.SnippetIcon))
}

// completionWidth is the list's fixed width for a terminal area: a fraction of
// the terminal's width within the list's bounds. It does not measure the rows,
// so filtering candidates or stepping through them never resizes the panel.
func completionWidth(areaWidth float32) float32 {
	return min(max(areaWidth*completionWidthFraction, completionMinWidth), completionMaxWidth)
}

// completionShowsIcons reserves the glyph column when any row has one: a path,
// or one of the user's quick commands. A command or option gets no invented
// glyph, and a list without any keeps its text at the nearer edge.
func (state *State) completionShowsIcons() bool {
	for _, candidate := range state.completion.list.candidates {
		if candidate.Kind == completion.KindPath || candidate.Snippet {
			return true
		}
	}
	return false
}

// completionEndsInput reports whether input stops the automatic list from
// following the line: Enter, Tab, an interrupt, a control key such as
// Ctrl+P/Ctrl+N/Ctrl+R, or an escape sequence such as an arrow. Ordinary
// typing and Backspace keep it open; the echo rebuilds it.
func completionEndsInput(input []byte) bool {
	for _, b := range input {
		if b < 0x20 && b != 0x08 {
			return true
		}
	}
	return false
}

// filterPrefixEntries removes entries whose command is a prefix of another
// entry's command.
func filterPrefixEntries(entries []cmdhistory.Entry) []cmdhistory.Entry {
	filtered := make([]cmdhistory.Entry, 0, len(entries))
	for i, e := range entries {
		isPrefix := false
		for j, other := range entries {
			if i != j && strings.HasPrefix(other.Command, e.Command) && len(other.Command) > len(e.Command) {
				isPrefix = true
				break
			}
		}
		if !isPrefix {
			filtered = append(filtered, e)
		}
	}
	return filtered
}

// prefixWordEnd cuts a shared prefix back to its last whole word, the way zsh
// and fish complete: the fragment before a half-typed word is what the user can
// accept without leaving something unrunnable on the line.
func prefixWordEnd(prefix string) string {
	end := strings.LastIndexAny(prefix, " \t")
	if end < 0 {
		return prefix
	}
	return prefix[:end+1]
}

// entryCommands extracts the command strings from entries.
func entryCommands(entries []cmdhistory.Entry) []string {
	commands := make([]string, len(entries))
	for i, e := range entries {
		commands[i] = e.Command
	}
	return commands
}

// humanRelativeTime says how long ago a history match was used, in the words
// the interface already uses for time. The month bucket runs to a year so no
// age renders as a zero year: 360 days is twelve months, not "0y ago".
func humanRelativeTime(now, t time.Time, m i18n.CompletionMessages) string {
	if t.IsZero() {
		return m.TimeJustNow
	}
	d := now.Sub(t)
	if d < 0 {
		return m.TimeJustNow
	}
	switch {
	case d < time.Minute:
		return m.TimeJustNow
	case d < time.Hour:
		return fmt.Sprintf(m.TimeMinutesFmt, int(d/time.Minute))
	case d < 24*time.Hour:
		return fmt.Sprintf(m.TimeHoursFmt, int(d/time.Hour))
	case d < 30*24*time.Hour:
		return fmt.Sprintf(m.TimeDaysFmt, int(d/(24*time.Hour)))
	case d < 365*24*time.Hour:
		return fmt.Sprintf(m.TimeMonthsFmt, int(d/(30*24*time.Hour)))
	default:
		return fmt.Sprintf(m.TimeYearsFmt, int(d/(365*24*time.Hour)))
	}
}
