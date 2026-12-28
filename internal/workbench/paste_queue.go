package workbench

import (
	"slices"
	"strings"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/commandsafety"
)

const (
	defaultPasteLineDelayMS = 250
	maxPasteLineDelayMS     = 60_000
	pasteLineGap            = defaultPasteLineDelayMS * time.Millisecond
)

type pasteOptions struct {
	// submitLast says whether the last line is submitted too; a paste always
	// submits it, a snippet leaves that to its Run setting.
	isolated      bool   // bound snippets and drafts never broadcast
	draft         string // original draft, cleared only after the last accepted line
	submitLast    bool
	waitForPrompt bool
	gap           time.Duration // only used for timed pastes
}

type terminalPasteQueue struct {
	active  bool
	writing bool // the queue itself is writing; user input cancellation must not stop it
	token   string
	lines   []string

	pasteOptions
	next            int
	due             time.Duration
	inputSeq        uint64 // other input, including assistant input, invalidates a prompt wait
	broadcast       []broadcastPasteTarget
	broadcastWrites int
}

type broadcastPasteTarget struct {
	reviewedTerminalTarget
	seq uint64
}

// Only the owning shell can report that it is ready. Its prompt says nothing
// about broadcast peers or another operation that has taken over the terminal.
func (state *State) canWaitForPastePrompt(session *Session) bool {
	t := session.term
	return t.commandReporting && t.folderToken != "" && !t.injection.sharedToken &&
		!state.broadcasting(session.ID) && !t.preedit.Composing &&
		!session.transferBusy() && !t.transferHoldsInput && !t.injection.holding() &&
		t.exec == nil && !t.initializing()
}

func (t *terminal) pasteInputEmpty() bool {
	return len(t.rx) == 0 && t.screen.KeyboardFlags() == 0 && t.screen.InputEmptyIgnoringRightPrompt()
}

// startPasteQueue writes the first line and queues the rest, and reports
// whether the first write was accepted. Every line but the last is submitted
// with Enter; the last is too when submitLast is set.
func (state *State) startPasteQueue(session *Session, lines []string, options pasteOptions) bool {
	if session == nil || session.term == nil || len(lines) == 0 {
		return false
	}
	t := session.term
	if state.broadcasting(session.ID) {
		review := state.safetyOn(session)
		state.forEachBroadcastPeer(session.ID, func(peer *Session) {
			review = review || state.safetyOn(peer)
		})
		if review {
			return state.reviewBroadcastPaste(session, lines, options)
		}
		// Normal broadcast keeps its ordinary input path, including an
		// initializing recipient.
		accepted := true
		for i, line := range lines {
			input := []byte(line)
			if i != len(lines)-1 || options.submitLast {
				input = append(input, '\r')
			}
			if s, ok := state.sessionByIDPointer(session.ID); ok && s.term == t {
				// The first legacy send can make an older waitForPrompt queue
				// submit early. A remainder stays independent of the ordinary
				// broadcast only while its own writing flag still covers it.
				t.broadcastPasteBypass = t.pasteQueue.active && t.pasteQueue.writing
			}
			accepted = state.broadcastPasteLine(session, input) && accepted
		}
		return accepted
	}
	t.pasteQueue = terminalPasteQueue{pasteOptions: options, active: true, token: t.folderToken, lines: lines}
	return state.sendPasteLine(session, 0)
}

func (state *State) reviewBroadcastPaste(s *Session, lines []string, options pasteOptions) bool {
	if state.modal == modalCommandSafety {
		return false
	}
	targets := state.broadcastReviewTargets(s)
	q := terminalPasteQueue{pasteOptions: options, active: true, token: s.term.folderToken, lines: slices.Clone(lines)}
	command := strings.Join(lines, "\n")
	finding := commandsafety.Finding{}
	var names []string
	for _, target := range targets {
		peer, ok := state.sessionByIDPointer(target.id)
		if !ok || peer.term != target.owner {
			return false
		}
		// Safety-protected recipients must be reviewed as a batch. Disabled
		// recipients do not turn the safety guard on for this broadcast.
		if state.safetyOn(peer) {
			if !state.commandSafetyOneShotEligible(target.owner) || target.owner.pasteQueue.active {
				return false
			}
		}
		names = append(names, sessionSafetyName(state, target.id))
		q.broadcast = append(q.broadcast, broadcastPasteTarget{target, target.owner.execInputSeq})
		if state.safetyOn(peer) {
			for _, f := range state.commandSafetyMatcher.Classify(state.shellDraft(peer.term, injectionInput{}) + command).Findings {
				if finding.Rule == "" || f.Required != "" {
					finding = f
				}
			}
		}
	}
	if finding.Rule == "" {
		s.term.pasteQueue = q
		return state.sendPasteLine(s, state.now())
	}
	pending := commandSafetyPending{owner: s.term, input: injectionInput{bytes: q.input(0)}, command: command, required: finding.Required, broadcastPaste: &q, targetNames: strings.Join(names, ", ")}
	return state.openCommandSafety(s, s.term, pending, finding)
}

func (state *State) broadcastReviewTargets(s *Session) []reviewedTerminalTarget {
	targets := []reviewedTerminalTarget{snapshotReviewedTarget(s)}
	state.forEachBroadcastPeer(s.ID, func(peer *Session) { targets = append(targets, snapshotReviewedTarget(peer)) })
	return targets
}

func (state *State) broadcastPasteReady(q *terminalPasteQueue) bool {
	for _, target := range q.broadcast {
		s, ok := state.sessionByIDPointer(target.id)
		if !ok || s.term != target.owner || !state.commandSafetyOneShotEligible(s.term) || s.term.folderToken != target.token || s.term.execInputSeq != target.seq {
			return false
		}
	}
	return true
}

func (state *State) sendApprovedBroadcastLine(t *terminal, now time.Duration) bool {
	q := &t.pasteQueue
	if !state.broadcastPasteReady(q) {
		state.failPasteQueue(t)
		return false
	}
	for i := range q.broadcast {
		peer := q.broadcast[i].owner
		input := q.input(q.next)
		state.commandSafetyToken++
		peer.approvalToken = state.commandSafetyToken
		peer.approvalBytes = input
		accepted := peer.deliverLogicalInput(injectionInput{bytes: input, logical: input, typing: true, approved: true, approvalToken: peer.approvalToken}, false)
		peer.approvalToken, peer.approvalBytes = 0, nil
		if !accepted {
			state.failPasteQueue(t)
			return false
		}
		q.broadcastWrites++
		q.broadcast[i].seq = peer.execInputSeq
	}
	state.finishPasteLine(t, now)
	return true
}

// input is what line index sends: the line, and its Enter unless it is the last
// line of a queue that does not submit it.
func (q *terminalPasteQueue) input(index int) []byte {
	line := q.lines[index]
	if index < len(q.lines)-1 || q.submitLast {
		return []byte(line + "\r")
	}
	return []byte(line)
}

// Wake has already pumped the terminal. Check the final state here, outside
// the prompt callbacks: even a local notice can temporarily redraw a prompt.
func (state *State) advancePasteQueue(session *Session, now time.Duration) {
	t := session.term
	if t == nil || !t.pasteQueue.active {
		return
	}
	if t.shell == nil || t.ended || t.folderToken != t.pasteQueue.token || t.pasteQueue.next >= len(t.pasteQueue.lines) {
		state.cancelPasteQueue(t)
		return
	}
	q := &t.pasteQueue
	if state.modal == modalCommandSafety {
		return
	}
	if q.waitForPrompt {
		if !state.canWaitForPastePrompt(session) || t.execInputSeq != q.inputSeq {
			state.failPasteQueue(t)
			return
		}
		if !t.promptReady || t.promptDirty || !t.pasteInputEmpty() {
			return
		}
	} else if now < q.due {
		return
	}
	state.sendPasteLine(session, now)
}

func (state *State) sendPasteLine(session *Session, now time.Duration) bool {
	t := session.term
	q := &t.pasteQueue
	input := q.input(q.next)
	q.writing = true
	if len(q.broadcast) != 0 {
		ok := state.sendApprovedBroadcastLine(t, now)
		q.writing = false
		return ok
	}
	var accepted bool
	if q.waitForPrompt {
		accepted = t.sendAtPastePrompt(input)
	} else if q.isolated {
		// A bound-host row skips keyboard broadcast entirely: the isolated
		// terminal types the line directly, with no review of other panes.
		accepted = state.sendPasteInput(session, input, true)
	} else if state.broadcasting(session.ID) {
		accepted = state.sendQueuedPasteTargets(state.broadcastReviewTargets(session), func(*Session) []byte { return input })
	} else {
		accepted = state.sendQueuedPasteTargets([]reviewedTerminalTarget{snapshotReviewedTarget(session)}, func(*Session) []byte { return input })
	}
	q.writing = false
	if !accepted {
		if state.modal == modalCommandSafety && state.commandSafety.pending.owner == t {
			state.commandSafety.pending.pasteLine = true
			return false
		}
		if state.modal == modalCommandSafety {
			// The source already wrote this line; a broadcast peer is held.
			state.finishPasteLine(t, now)
			return false
		}
		state.failPasteQueue(t)
		return false
	}
	state.finishPasteLine(t, now)
	return true
}

func (state *State) finishPasteLine(t *terminal, now time.Duration) {
	q := &t.pasteQueue
	q.next++
	if q.next >= len(q.lines) {
		if q.draft != "" && t.commandDraft != nil && !t.commandDraft.GetEditor().CompositionActive() && t.commandDraft.Text() == q.draft {
			t.commandDraft.Wipe()
		}
		state.cancelPasteQueue(t)
	} else if q.waitForPrompt {
		q.inputSeq = t.execInputSeq
	} else {
		q.due = state.now() + q.gap
	}
}

func (state *State) sendPasteInput(s *Session, input []byte, isolated bool) bool {
	if isolated {
		return s.term.sendInput(input, false, true)
	}
	return state.typed(s, input)
}

// The verified prompt has acknowledged all prior input, including answers
// consumed by a program. Count this submission from a clean line. Reading
// more output between the check and the write could change the input owner.
func (t *terminal) sendAtPastePrompt(input []byte) bool {
	return t.deliverAtPastePrompt(injectionInput{bytes: input, logical: input, typing: true})
}

func (t *terminal) deliverAtPastePrompt(input injectionInput) bool {
	dirty, lines := t.promptDirty, t.submittedLines
	t.promptDirty, t.submittedLines = false, 0
	accepted := t.deliverLogicalInput(input, false)
	if accepted {
		return true
	}
	// Admission can temporarily invalidate the line's boundary. A refused
	// approved line has consumed no bytes and must not take its queued peers
	// or the waiting-prompt counts with it.
	t.promptDirty, t.submittedLines = dirty, lines
	return false
}

func (state *State) failPasteQueue(t *terminal) {
	m := state.messages.PasteReview
	if t.pasteQueue.broadcastWrites > 0 {
		state.status = state.safetySetting("Some input was sent. The remaining broadcast paste was stopped.", "部分内容已发送，剩余广播粘贴已停止。", "部分內容已送出，其餘廣播貼上已停止。")
	} else if t.pasteQueue.waitForPrompt {
		state.showActionWarning(m.Title, m.Stopped)
	} else {
		state.status = m.Stopped
	}
	state.cancelPasteQueue(t)
}

func (state *State) cancelPasteQueue(t *terminal) {
	if t != nil {
		t.pasteQueue = terminalPasteQueue{}
	}
}

func (state *State) cancelAllPasteQueues() {
	for index := range state.sessions {
		state.cancelPasteQueue(state.sessions[index].term)
	}
}

// requestPasteFrames asks for one frame per waiting queue. An empty queue asks
// for nothing, so an idle window still schedules no frames.
func (state *State) requestPasteFrames(canvas *gfx.Canvas) {
	now := state.now()
	for index := range state.sessions {
		t := state.sessions[index].term
		if t == nil || !t.pasteQueue.active || t.pasteQueue.waitForPrompt {
			continue
		}
		wait := t.pasteQueue.due - now
		if wait < time.Millisecond {
			wait = time.Millisecond
		}
		canvas.RequestFrameIn(wait)
	}
}
