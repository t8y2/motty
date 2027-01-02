package workbench

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/cmdhistory"
	"motty/internal/fuzzy"
	layoutcore "motty/internal/workspace"
)

// Command history: the lines typed in terminals, kept to search and reuse.
//
// Ownership: what a terminal shows and what keys are sent are the application's
// (the emulator and the recorder read them); the list, its search field and the
// panel are Viva components used as the command palette uses them. Nothing here
// is reusable desktop machinery, so nothing moved into Viva.
//
// The history lives in its own file, history.db next to the state file. It is
// not part of a backup or of cloud sync, and it is off until the user turns it
// on: the filters in package cmdhistory are heuristics, and a heuristic that
// guards secrets should be opted into.

// historyHits is the place of the controls this file paints.
var historyHits = tree.Feature("command-history")

var (
	hitHistoryOpen           = tree.ID(historyHits, "history-open")
	hitSettingsHistoryToggle = tree.ID(historyHits, "settings-history")
	hitSettingsHistoryClear  = tree.ID(historyHits, "settings-history-clear")
)

// historyPanelHits is the place of the history side panel's controls.
var historyPanelHits = tree.Feature("history-panel")

var (
	hitHistoryPanelClose   = tree.ID(historyPanelHits, "close")
	hitHistoryPanelSearch  = tree.ID(historyPanelHits, "search")
	hitHistoryPanelDivider = tree.ID(historyPanelHits, "divider")
)

const (
	historyPanelDefaultWidth = float32(300)
	historyPanelMinWidth     = float32(240)
	historyPanelMaxWidth     = float32(480)
	historyPanelMaxShare     = float32(0.45)
	// historyPanelMinFrame is the content width below which the panel is not shown.
	historyPanelMinFrame = float32(760)
	historyPanelHeader   = float32(40)
	historyPanelSearch   = float32(36)
	historyPanelScope    = float32(32)
	historyPanelRow      = float32(46)
	// historyPanelMaxEntries bounds what the panel keeps in memory, matching the
	// history store's query cap.
	historyPanelMaxEntries = 20000
	// historyMaxResults bounds the ranked list; the panel scrolls through it.
	historyMaxResults = 500
)

// historyAnchor ties one recorded run to the live session and terminal line it
// was executed at. It lives only in memory: scrollback does not survive a
// restart, so an old run has no position to scroll to.
type historyAnchor struct {
	owner     *State
	sessionID uint32
	logical   uint64
}

// historyPanelState is the command history side panel: the rows, the search and
// scope controls.
type historyPanelState struct {
	open     bool
	width    float32
	resizing bool
	all      bool

	search     text.Editor
	field      ui.Field
	bound      bool
	entries    []cmdhistory.Execution // every host, newest first
	ranked     []int                  // indexes into entries, best first
	query      string
	rankKey    string
	list       ui.ListState
	rowScope   gfx.Scope
	clickedRow int

	bounds gfx.Rect
	body   gfx.Rect
	stale  bool
}

// historyUI is the command history's state: the switch, the file, and the
// panel.
type historyUI struct {
	on bool

	// clear carries the result of a background Clear; nil when none is running.
	clear     *historyClearJob
	lastClear *historyClearJob

	// suggestOff and inlineOff together are the completion mode (see
	// completionMode): suggestOff turns off the list and the inline suggestion,
	// inlineOff keeps the list and hides the inline suggestion.
	suggestOff bool
	inlineOff  bool
	// acceptHintOff hides the badge that names the key accepting the inline
	// suggestion; the key itself keeps working.
	acceptHintOff bool
	// tabCycle makes Tab step through an open completion list; off, Tab goes to
	// the shell's own completion as it did before the list opened.
	tabCycle bool
	// ghost is the candidates of each host for those suggestions, newest first.
	ghost map[string][]cmdhistory.Entry

	store *cmdhistory.Queue
	tried bool
	err   error

	panel   historyPanelState
	anchors map[string]historyAnchor
}

// historyKey is the key under which a session's commands are kept.
func historyKey(session *Session) string {
	if session.HostID == localHostID {
		return "local"
	}
	if session.host.CatalogID != "" {
		return session.host.CatalogID
	}
	return session.host.Address
}

// historyAvailable reports whether the session is one whose lines can be read
// back: a shell that echoes what is typed, which SSH and a local shell do. A
// serial line or a Telnet session may or may not, and the client cannot tell,
// so those are never recorded.
func (state *State) historyAvailable(session *Session) bool {
	return session != nil && session.term != nil && (session.isLocal() || session.host.isSSH())
}

// attachHistory connects a new terminal to the history.
func (state *State) attachHistory(session *Session) {
	t := session.term
	if t == nil {
		return
	}
	sessionID := session.ID
	t.historyOn = func() bool {
		if !state.history.on || state.historyClearing() {
			return false
		}
		session, ok := state.sessionByIDPointer(sessionID)
		return ok && state.historyAvailable(session) && !session.host.NoHistory
	}
	t.onCommand = func(command string) { state.rememberCommand(sessionID, command) }
	t.takeOutput = func() {
		if session, ok := state.sessionByIDPointer(sessionID); ok {
			state.pumpFor(session, 0)
		}
	}
}

func (state *State) historyPath() string {
	if state.options.HistoryPath != "" {
		return state.options.HistoryPath
	}
	return filepath.Join(filepath.Dir(state.options.StatePath), "history.db")
}

// historyStore opens the file the first time it is needed. A failure is
// remembered and shown once, not retried at every command.
func (state *State) historyStore() *cmdhistory.Queue {
	h := &state.history
	if h.store != nil || h.tried {
		return h.store
	}
	h.tried = true
	store, err := cmdhistory.Open(state.historyPath())
	if err != nil {
		h.err = err
		state.status = fmt.Sprintf(state.messages.History.StatusUnavailableFmt, err)
		return nil
	}
	h.store = cmdhistory.NewQueue(store)
	return h.store
}

// adoptHistoryClear reports a background Clear once it finishes. It runs from
// Wake, never from Paint.
func (state *State) adoptHistoryClear() {
	h := &state.history
	// Only a clear this window took part in is reported here; the group keeps
	// finished jobs, which a window opened later must not announce again.
	job := h.clear
	if job == nil || job == h.lastClear {
		return
	}
	select {
	case <-job.done:
		h.clear = nil
		h.lastClear = job
		state.resetHistorySuggestions()
		if job.err != nil {
			state.status = fmt.Sprintf(state.messages.History.StatusClearFailedFmt, job.err)
		} else {
			state.status = state.messages.History.StatusCleared
		}
		for _, peer := range state.historyPeers() {
			if peer.history.panel.open {
				peer.loadHistoryPanel()
				if invalidate := peer.options.Invalidate; invalidate != nil {
					invalidate()
				}
			}
		}
	default:
	}
}

func (state *State) closeHistory() {
	if job := state.historyClearJob(); job != nil {
		<-job.done
	}
	if state.history.store != nil {
		_ = state.history.store.Close()
		state.history.store = nil
	}
}

// historyCommandAnchor is the logical line under the shell's input line at the
// moment a command is sent. It is the line the command's echo lands on and the
// one a later single click scrolls back to.
func historyCommandAnchor(session *Session) (uint64, bool) {
	if session == nil || session.term == nil {
		return 0, false
	}
	screen := session.term.screen
	if point, ok := screen.InputStart(); ok {
		if logical, ok := screen.LogicalAt(point.Line); ok {
			return logical, true
		}
	}
	return screen.CurrentLogical()
}

// newHistoryExecutionID names one run. The random value keeps IDs unique across
// windows sharing one history file.
func newHistoryExecutionID() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err == nil {
		return hex.EncodeToString(raw[:])
	}
	return strconv.FormatInt(time.Now().UnixNano(), 36)
}

// rememberCommand stores a line the recorder judged safe.
func (state *State) rememberCommand(sessionID uint32, command string) {
	session, ok := state.sessionByIDPointer(sessionID)
	if !ok || !state.history.on || state.historyClearing() || !state.historyAvailable(session) || session.host.NoHistory {
		return
	}
	logical, hasAnchor := historyCommandAnchor(session)
	state.recordHistoryExecution(session, command, logical, hasAnchor)
}

// recordHistoryExecution stores one run of command on the session's host and
// ties it to the session's terminal line when one was captured.
func (state *State) recordHistoryExecution(session *Session, command string, logical uint64, hasAnchor bool) {
	if session == nil || !state.history.on || state.historyClearing() || !state.historyAvailable(session) || session.host.NoHistory {
		return
	}
	store := state.historyStore()
	if store == nil {
		return
	}
	key := historyKey(session)
	now := time.Now()
	execution := cmdhistory.Execution{ID: newHistoryExecutionID(), Host: key, Command: command, At: now}
	if err := store.RecordExecution(execution); err != nil {
		state.status = fmt.Sprintf(state.messages.History.StatusUnavailableFmt, err)
		return
	}
	if hasAnchor {
		state.rememberHistoryAnchor(execution.ID, historyAnchor{owner: state, sessionID: session.ID, logical: logical})
	}
	state.historyChanged(key, command, now)
	state.historyExecutionRecorded(execution)
	if err := store.Error(); err != nil {
		state.status = fmt.Sprintf(state.messages.History.StatusUnavailableFmt, err)
	}
}

// rememberHistoryAnchor keeps the run's live position in every window sharing
// the history file, so a click in any of them can reveal it.
func (state *State) rememberHistoryAnchor(id string, anchor historyAnchor) {
	for _, peer := range state.historyPeers() {
		if peer.history.anchors == nil {
			peer.history.anchors = map[string]historyAnchor{}
		}
		peer.history.anchors[id] = anchor
	}
}

// historyExecutionRecorded prepends a newly recorded run to every open panel so
// it shows without reading the file again.
func (state *State) historyExecutionRecorded(execution cmdhistory.Execution) {
	for _, peer := range state.historyPeers() {
		panel := &peer.history.panel
		if !panel.open {
			continue
		}
		duplicate := false
		for index := range panel.entries {
			if panel.entries[index].ID == execution.ID {
				duplicate = true
				break
			}
		}
		if !duplicate {
			panel.entries = append([]cmdhistory.Execution{execution}, panel.entries...)
			if len(panel.entries) > historyPanelMaxEntries {
				panel.entries = panel.entries[:historyPanelMaxEntries]
			}
			panel.rankKey = ""
		}
		peer.rankHistoryPanel()
		if invalidate := peer.options.Invalidate; invalidate != nil {
			invalidate()
		}
	}
}

// toggleHistory flips the Remember commands switch.
func (state *State) toggleHistory() bool {
	state.history.on = !state.history.on
	if !state.saveResult() {
		state.history.on = !state.history.on
		return false
	}
	for index := range state.sessions {
		if t := state.sessions[index].term; t != nil {
			t.suggestionPending = nil
			t.recorder.Reset() // a line half seen is not finished under the new setting
		}
	}
	if state.history.on {
		if session, ok := state.sessionByIDPointer(state.activeSessionID); ok {
			state.requestCompletionHistory(session)
		}
	} else {
		// Turning learning off stops reads as well as writes: drop what the list
		// would have shown and anything still loading.
		state.forgetCompletionHistory()
		state.closeCompletionList()
	}
	return true
}

// askClearHistory confirms, then forgets every remembered command.
func (state *State) askClearHistory() {
	m := state.messages.History
	state.openForm(formDialog{
		title: m.ClearTitle, description: m.ClearDescription, submit: m.ClearConfirm, danger: true,
		run: func(state *State, _ *formDialog) string {
			store := state.historyStore()
			if store == nil {
				return fmt.Sprintf(m.StatusUnavailableFmt, state.history.err)
			}
			state.startHistoryClear(store)
			return ""
		},
	})
}

// ---------------------------------------------------------------------------
// The side panel

// historyPanelWidth is the panel's width inside a content area of the given
// width.
func (state *State) historyPanelWidth(frameWidth float32) float32 {
	width := state.history.panel.width
	if width <= 0 {
		width = historyPanelDefaultWidth
	}
	return min(max(width, historyPanelMinWidth), min(historyPanelMaxWidth, frameWidth*historyPanelMaxShare))
}

// The open preference belongs to the window. Suppress it only while all
// sessions in this workspace are remote desktops, including during dial.
// Moving focus inside a mixed split must not resize the desktop.
func (state *State) historyPanelAllowed(workspace layoutcore.WorkspaceID) bool {
	if state.terminalOnly {
		return false
	}
	var panes [layoutcore.MaxPanes]layoutcore.Pane
	hasDesktop := false
	for _, pane := range state.deck.Panes(workspace, panes[:0]) {
		if pane.SessionID == 0 {
			continue
		}
		session, ok := state.sessionByIDPointer(uint32(pane.SessionID))
		if !ok {
			continue
		}
		if session.desk == nil && !session.host.isDesktop() && !session.dialedProtocol.isDesktop() {
			return true
		}
		hasDesktop = true
	}
	return !hasDesktop
}

// historyPanelVisible reports whether the window shows the panel now.
func (state *State) historyPanelVisible() bool {
	return state.terminalPage() && state.workspaceDockPlan(state.deck.ActiveWorkspace(), state.viewport).docked(sidePanelHistory)
}

func (state *State) toggleHistoryPanel() {
	if !state.historyPanelAllowed(state.deck.ActiveWorkspace()) {
		return
	}
	panel := &state.history.panel
	panel.open = !panel.open
	panel.resizing = false
	state.refitForPanelEdge()
	if panel.open {
		state.loadHistoryPanel()
	}
	state.save()
}

// showHistoryPanel opens the panel if it is closed and refreshes its rows.
func (state *State) showHistoryPanel() {
	if !state.history.panel.open {
		state.toggleHistoryPanel()
		return
	}
	state.loadHistoryPanel()
}

// loadHistoryPanel reads every host's runs from the store and ranks them.
func (state *State) loadHistoryPanel() {
	panel := &state.history.panel
	panel.stale = false
	panel.entries, panel.ranked = nil, nil
	panel.rankKey = ""
	store := state.historyStore()
	if store == nil {
		return
	}
	executions, err := store.Executions("")
	if err != nil {
		state.status = fmt.Sprintf(state.messages.History.StatusUnavailableFmt, err)
		return
	}
	panel.entries = executions
	panel.list.Select(-1)
	state.rankHistoryPanel()
}

// historyPanelHost is the history key of the terminal in front and why it has
// none: the message the panel shows for this-host scope when the key is empty.
func (state *State) historyPanelHost() (string, string) {
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || session.term == nil {
		return "", state.messages.History.StatusNoTerminal
	}
	if !state.historyAvailable(session) {
		return "", state.messages.History.EmptyUnsupported
	}
	if session.host.NoHistory {
		return "", state.messages.History.EmptyHostOff
	}
	return historyKey(session), ""
}

// historyPanelHostKey is the history key of the terminal in front, or empty
// when the front session has no command history of its own.
func (state *State) historyPanelHostKey() string {
	key, _ := state.historyPanelHost()
	return key
}

// historyHostLabel is how a run's host key reads on screen.
func (state *State) historyHostLabel(key string) string {
	if key == "local" {
		return state.messages.LocalTerminalTitle
	}
	if host, ok := state.hostByCatalogID(key); ok && host.Label != "" {
		return host.Label
	}
	for index := range state.hosts {
		if state.hosts[index].Address == key && state.hosts[index].Label != "" {
			return state.hosts[index].Label
		}
	}
	return key
}

// rankHistoryPanel orders the runs for the query and the scope in the panel:
// the better the match the higher; ties go to the more recent.
func (state *State) rankHistoryPanel() {
	panel := &state.history.panel
	query := strings.TrimSpace(panel.search.String())
	hostKey := state.historyPanelHostKey()
	key := query + "\x00" + hostKey + "\x00" + strconv.FormatBool(panel.all)
	if key == panel.rankKey {
		return
	}
	panel.query, panel.rankKey = query, key
	compiled := fuzzy.Compile(query)
	type result struct{ index, score int }
	found := make([]result, 0, min(len(panel.entries), historyMaxResults*2))
	for index, execution := range panel.entries {
		if !panel.all && execution.Host != hostKey {
			continue
		}
		if score, ok := compiled.Score(execution.Command); ok {
			found = append(found, result{index, score})
		}
	}
	sort.SliceStable(found, func(i, j int) bool {
		if found[i].score != found[j].score {
			return found[i].score > found[j].score
		}
		return panel.entries[found[i].index].At.After(panel.entries[found[j].index].At)
	})
	panel.ranked = panel.ranked[:0]
	for _, result := range found {
		if len(panel.ranked) == historyMaxResults {
			break
		}
		panel.ranked = append(panel.ranked, result.index)
	}
	if selected := panel.list.Selected(); selected >= len(panel.ranked) {
		panel.list.Select(-1)
	}
}

// historyPanelRow is the run under target, when target is a history row.
func (state *State) historyPanelRow(target gfx.ID) (cmdhistory.Execution, bool) {
	panel := &state.history.panel
	slot, ok := target.In(panel.rowScope)
	if !ok || panel.rowScope == 0 || slot < 0 || slot >= len(panel.ranked) {
		return cmdhistory.Execution{}, false
	}
	return panel.entries[panel.ranked[slot]], true
}

// historyPanelKey handles the row actions Viva's List leaves to the page: Shift
// and Enter copies onto the terminal line, and Delete removes the command from
// history. Enter and double click are list submissions; Shift+F10 opens the row
// menu through Viva's ContextMenu.
func (state *State) historyPanelKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	panel := &state.history.panel
	if event.Release || state.modal != modalNone || !panel.open || !state.terminalPage() || !state.historyPanelVisible() {
		return gfx.EventResult{}, false
	}
	if event.Key == gfx.KeyEnter && event.Modifiers == gfx.ModifierShift && !event.Repeat {
		execution, ok := state.historyPanelRow(event.Target)
		if !ok {
			return gfx.EventResult{}, false
		}
		result := state.copyHistoryExecutionToTerminal(execution)
		return gfx.EventResult{Handled: true, Repaint: true, Focus: result.Focus}, true
	}
	if event.Key == gfx.KeyDelete {
		execution, ok := state.historyPanelRow(event.Target)
		if !ok {
			return gfx.EventResult{}, false
		}
		state.deleteHistoryExecution(execution)
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	return gfx.EventResult{}, false
}

// revealHistoryExecution brings the run's session and terminal line into view.
func (state *State) revealHistoryExecution(execution cmdhistory.Execution) gfx.EventResult {
	result := gfx.EventResult{Handled: true, Repaint: true}
	anchor, ok := state.history.anchors[execution.ID]
	if !ok || anchor.owner == nil || anchor.owner.closed {
		state.status = state.messages.History.StatusNoPosition
		return result
	}
	if anchor.owner != state {
		if raise := anchor.owner.options.Raise; raise != nil {
			raise()
		}
		anchor.owner.revealHistoryAnchor(anchor)
		if invalidate := anchor.owner.options.Invalidate; invalidate != nil {
			invalidate()
		}
		return result
	}
	return state.revealHistoryAnchor(anchor)
}

// clearHistoryHighlights drops any command-history jump highlight in every
// window sharing the history file, so a new jump lights only its own line.
func (state *State) clearHistoryHighlights() {
	for _, peer := range state.historyPeers() {
		for index := range peer.sessions {
			if t := peer.sessions[index].term; t != nil {
				t.historyHighlightLogical, t.historyHighlightGen = 0, 0
			}
		}
	}
}

// revealHistoryAnchor switches to the session and scrolls its terminal to the
// command's line.
func (state *State) revealHistoryAnchor(anchor historyAnchor) gfx.EventResult {
	result := gfx.EventResult{Handled: true, Repaint: true}
	session, ok := state.sessionByIDPointer(anchor.sessionID)
	if !ok || session.term == nil {
		state.status = state.messages.History.StatusSessionClosed
		return result
	}
	if !state.RevealSession(session.ID) {
		state.status = state.messages.History.StatusSessionClosed
		return result
	}
	t := session.term
	screen := t.screen
	line, ok := screen.FirstLineOfLogical(anchor.logical)
	if !ok || screen.RetainedLines() == 0 {
		state.status = state.messages.History.StatusScrollbackGone
		return result
	}
	state.clearHistoryHighlights()
	retained := int(line - screen.RetainedLine(0))
	t.revealRetained(retained)
	t.historyHighlightLogical, t.historyHighlightGen = anchor.logical, screen.BufferGeneration()
	return result
}

// historyExecutionSession is the terminal an action on a run targets: the
// session where the run executed when that session is still live here, else
// the terminal in front. Switching to it first makes a double click and the row
// menu run on the same terminal, and shows the output of what they run.
func (state *State) historyExecutionSession(execution cmdhistory.Execution) (*Session, bool) {
	if anchor, ok := state.history.anchors[execution.ID]; ok && anchor.owner == state && !state.closed {
		if session, ok := state.sessionByIDPointer(anchor.sessionID); ok && session.term != nil {
			if state.RevealSession(session.ID) {
				state.clearHistoryHighlights()
				return session, true
			}
		}
	}
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if ok && session.term != nil {
		state.clearHistoryHighlights()
		return session, true
	}
	return nil, false
}

// executeHistoryExecution runs the command on the terminal the run belongs to.
func (state *State) executeHistoryExecution(execution cmdhistory.Execution) gfx.EventResult {
	result := gfx.EventResult{Handled: true, Repaint: true}
	if anchor, ok := state.history.anchors[execution.ID]; ok && anchor.owner != nil && !anchor.owner.closed && anchor.owner != state {
		if raise := anchor.owner.options.Raise; raise != nil {
			raise()
		}
		ownerResult := anchor.owner.executeHistoryExecution(execution)
		ownerResult.Focus = gfx.ID{}
		if invalidate := anchor.owner.options.Invalidate; invalidate != nil {
			invalidate()
		}
		return ownerResult
	}
	session, ok := state.historyExecutionSession(execution)
	if !ok {
		state.showActionWarning(state.messages.History.Title, state.messages.History.StatusNoTerminal)
		return result
	}
	logical, hasAnchor := historyCommandAnchor(session)
	input := make([]byte, 0, len(execution.Command)+1)
	input = append(input, execution.Command...)
	input = append(input, '\r')
	if !state.typed(session, input) {
		state.showActionWarning(state.messages.History.Title, state.messages.History.StatusNotConnected)
		return result
	}
	state.recordHistoryExecution(session, execution.Command, logical, hasAnchor)
	result.Focus = state.activeTerminalFocusHit()
	return result
}

// copyHistoryExecution puts the command on the clipboard.
func (state *State) copyHistoryExecution(execution cmdhistory.Execution) {
	if state.options.SetClipboardText == nil {
		return
	}
	if err := state.options.SetClipboardText(execution.Command); err != nil {
		state.status = err.Error()
	}
}

// copyHistoryExecutionToTerminal types the command onto the terminal line the
// run belongs to without pressing Enter, so the user can edit it first.
func (state *State) copyHistoryExecutionToTerminal(execution cmdhistory.Execution) gfx.EventResult {
	result := gfx.EventResult{Handled: true, Repaint: true}
	if anchor, ok := state.history.anchors[execution.ID]; ok && anchor.owner != nil && !anchor.owner.closed && anchor.owner != state {
		if raise := anchor.owner.options.Raise; raise != nil {
			raise()
		}
		ownerResult := anchor.owner.copyHistoryExecutionToTerminal(execution)
		ownerResult.Focus = gfx.ID{}
		if invalidate := anchor.owner.options.Invalidate; invalidate != nil {
			invalidate()
		}
		return ownerResult
	}
	session, ok := state.historyExecutionSession(execution)
	if !ok {
		state.showActionWarning(state.messages.History.Title, state.messages.History.StatusNoTerminal)
		return result
	}
	if !state.typed(session, []byte(execution.Command)) {
		state.showActionWarning(state.messages.History.Title, state.messages.History.StatusNotConnected)
		return result
	}
	result.Focus = state.activeTerminalFocusHit()
	return result
}

// deleteHistoryExecution forgets the command on the host of the run and
// refreshes the panels showing it.
func (state *State) deleteHistoryExecution(execution cmdhistory.Execution) {
	state.deleteHistoryCommand(execution.Host, execution.Command)
}

func (state *State) deleteHistoryCommand(host, command string) {
	m := state.messages.History
	store := state.historyStore()
	if store == nil {
		return
	}
	peers := state.historyPeers()
	// A pending write in another window must land before the delete, or it
	// can restore the command after the suggestion caches have been reset.
	for _, peer := range peers {
		if queue := peer.history.store; queue != nil && queue != store {
			if err := queue.Flush(); err != nil {
				state.status = fmt.Sprintf(m.StatusRemoveFailedFmt, err)
				return
			}
		}
	}
	if err := store.Delete(host, command); err != nil {
		state.status = fmt.Sprintf(m.StatusRemoveFailedFmt, err)
		return
	}
	state.historyChanged(host, "", time.Time{})
	for _, peer := range peers {
		if peer.history.panel.open {
			peer.loadHistoryPanel()
			if invalidate := peer.options.Invalidate; invalidate != nil {
				invalidate()
			}
		}
	}
	state.status = fmt.Sprintf(m.StatusRemovedFmt, command)
}

// focusHistoryResult puts the keyboard on the terminal after an action on a
// history row handed it there.
func (state *State) focusHistoryResult(result gfx.EventResult) {
	if !result.Focus.IsZero() {
		state.pendingFocus = result.Focus
	}
}

// historyScopeChoices are the panel's switch values: this host, or every host.
var historyScopeChoices = [...]bool{false, true}

func (state *State) historyScopeLabel(all bool) string {
	if all {
		return state.messages.History.ScopeAll
	}
	return state.messages.History.ScopeHost
}
