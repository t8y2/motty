package workbench

import (
	"time"

	"github.com/vivaui/viva/gfx"
)

const (
	defaultPasteLineDelayMS = 250
	maxPasteLineDelayMS     = 60_000
	pasteLineGap            = defaultPasteLineDelayMS * time.Millisecond
)

type pasteQueueOutcome uint8

const (
	pasteQueueCompleted pasteQueueOutcome = iota + 1
	pasteQueueFailed
	pasteQueueCancelled
	pasteQueueUserTakeover
	pasteQueueDisconnected
)

type pasteQueueResult struct {
	outcome     pasteQueueOutcome
	inputSeq    uint64
	pendingText bool
	autofill    bool
}

type pasteOptions struct {
	// submitLast says whether the last line is submitted too; a paste always
	// submits it, a snippet leaves that to its Run setting.
	isolated      bool   // bound snippets and drafts never broadcast
	draft         string // original draft, cleared only after the last accepted line
	submitLast    bool
	waitForPrompt bool
	gap           time.Duration         // only used for timed pastes
	done          chan pasteQueueResult // optional buffered(1) completion signal
}

type terminalPasteQueue struct {
	active  bool
	writing bool // the queue itself is writing; user input cancellation must not stop it
	token   string
	lines   []string

	pasteOptions
	next     int
	due      time.Duration
	inputSeq uint64 // other input, including assistant input, invalidates a prompt wait
	timer    *time.Timer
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
	if t.pasteQueue.active {
		t.endPasteQueue(pasteQueueCancelled)
	}
	t.pasteQueue = terminalPasteQueue{pasteOptions: options, active: true, token: t.folderToken, lines: lines}
	return state.sendPasteLine(session, 0)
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
	if t.shell == nil || t.ended {
		t.endPasteQueue(pasteQueueDisconnected)
		return
	}
	if t.folderToken != t.pasteQueue.token {
		t.endPasteQueue(pasteQueueCancelled)
		return
	}
	if t.pasteQueue.next >= len(t.pasteQueue.lines) {
		t.endPasteQueue(pasteQueueCompleted)
		return
	}
	q := &t.pasteQueue
	if q.waitForPrompt {
		if !state.canWaitForPastePrompt(session) || t.execInputSeq != q.inputSeq {
			state.failPasteQueue(t)
			return
		}
		if !t.promptReady || t.promptDirty || !t.pasteInputEmpty() {
			return
		}
	} else {
		if q.done != nil && (t.execInputSeq != q.inputSeq || t.preedit.Composing || state.inputConfirmation.owner == t) {
			t.endPasteQueue(pasteQueueUserTakeover)
			return
		}
		if now < q.due {
			return
		}
	}
	state.sendPasteLine(session, now)
}

func (state *State) sendPasteLine(session *Session, now time.Duration) bool {
	t := session.term
	q := &t.pasteQueue
	input := q.input(q.next)
	q.writing = true
	var accepted bool
	if q.waitForPrompt {
		accepted = t.sendAtPastePrompt(input, q.draft != "")
	} else if q.draft != "" {
		accepted = t.sendDraftInput(input)
	} else {
		accepted = state.sendPasteInput(session, input, q.isolated)
	}
	q.writing = false
	if !accepted {
		if q.active {
			state.failPasteQueue(t)
		}
		return false
	}
	if !q.active {
		return true
	}
	q.next++
	if q.next >= len(q.lines) {
		if q.draft != "" && t.commandDraft != nil && !t.commandDraft.GetEditor().CompositionActive() && t.commandDraft.Text() == q.draft {
			t.wipeDraft()
		}
		t.endPasteQueue(pasteQueueCompleted)
	} else if q.waitForPrompt {
		q.inputSeq = t.execInputSeq
	} else {
		// The first interval starts after the initial write. Subsequent
		// intervals use Wake's timestamp, as before.
		if q.next == 1 {
			now = state.now()
		}
		q.due = now + q.gap
		q.inputSeq = t.execInputSeq
		state.schedulePasteQueueWake(session.ID, t, now)
	}
	return true
}

// schedulePasteQueueWake arms one timer for the next line of an observed timed
// queue so headless callers and minimized windows do not stall waiting for a
// paint frame.
func (state *State) schedulePasteQueueWake(sessionID uint32, t *terminal, now time.Duration) {
	q := &t.pasteQueue
	if q.timer != nil {
		q.timer.Stop()
		q.timer = nil
	}
	if !q.active || q.waitForPrompt || q.done == nil {
		return
	}
	done := q.done
	delay := q.due - now
	if delay < time.Millisecond {
		delay = time.Millisecond
	}
	invalidate := state.options.Invalidate
	q.timer = time.AfterFunc(delay, func() {
		state.aiPostWithInvalidator(func(st *State) {
			session, ok := st.sessionByIDPointer(sessionID)
			if !ok || session.term != t || !t.pasteQueue.active || t.pasteQueue.done != done {
				return
			}
			if st.appAccessBlocked() {
				t.endPasteQueue(pasteQueueCancelled)
				return
			}
			now := st.now()
			if now < t.pasteQueue.due {
				if st.options.Now == nil {
					st.schedulePasteQueueWake(sessionID, t, now)
				}
				return
			}
			st.advancePasteQueue(session, now)
		}, invalidate)
	})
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
func (t *terminal) sendAtPastePrompt(input []byte, draft bool) bool {
	dirty, lines := t.promptDirty, t.submittedLines
	t.promptDirty, t.submittedLines = false, 0
	if t.deliverLogicalInput(injectionInput{bytes: input, logical: input, typing: true, draft: draft}, false) {
		return true
	}
	t.promptDirty, t.submittedLines = dirty, lines
	return false
}

func (t *terminal) endPasteQueue(outcome pasteQueueOutcome) {
	if t == nil {
		return
	}
	q := t.pasteQueue
	t.pasteQueue = terminalPasteQueue{}
	if q.timer != nil {
		q.timer.Stop()
	}
	if q.active && q.done != nil {
		select {
		case q.done <- pasteQueueResult{
			outcome:     outcome,
			inputSeq:    t.execInputSeq,
			pendingText: t.execPendingText,
			autofill:    t.autofill.HasInput(),
		}:
		default:
		}
	}
}

func (state *State) failPasteQueue(t *terminal) {
	if t == nil {
		return
	}
	m := state.messages.PasteReview
	if t.pasteQueue.waitForPrompt {
		state.showActionWarning(m.Title, m.Stopped)
	} else {
		state.status = m.Stopped
	}
	t.endPasteQueue(pasteQueueFailed)
}

func (state *State) cancelPasteQueue(t *terminal) {
	if t != nil {
		t.endPasteQueue(pasteQueueCancelled)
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
