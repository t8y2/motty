package workbench

import (
	"slices"
	"strings"
	"sync"

	"github.com/vivaui/viva/text"
	"motty/internal/ai/gate"
)

type aiPendingMessage struct {
	text, route string
}

// aiPendingKind says whether a message sent while a request runs has reached
// the model. A steer waits for the agent's next safe point; a queued message
// waits for the run to finish and is then sent as the next question.
type aiPendingKind uint8

const (
	aiSent aiPendingKind = iota
	aiSteerPending
	aiQueuePending
)

// aiSteers carries interjections from the window thread to the run's
// goroutine. The window adds, the agent takes at its safe points; nothing else
// is shared between them.
type aiSteers struct {
	mu    sync.Mutex
	texts []string
	// notify, when set, is told about each interjection as it is added. The
	// browser build uses it to forward the interjection to the relay-hosted
	// agent, which keeps its own queue.
	notify func(string)
}

func (steers *aiSteers) add(text string) {
	steers.mu.Lock()
	steers.texts = append(steers.texts, text)
	notify := steers.notify
	steers.mu.Unlock()
	if notify != nil {
		notify(text)
	}
}

func (steers *aiSteers) setNotify(notify func(string)) {
	steers.mu.Lock()
	steers.notify = notify
	steers.mu.Unlock()
}

func (steers *aiSteers) take() []string {
	steers.mu.Lock()
	defer steers.mu.Unlock()
	out := steers.texts
	steers.texts = nil
	return out
}

// aiInterject handles the message box while a request runs. Enter does not
// cut the request off. A plain question in Agent mode is steered into the run:
// the agent reads it at its next step. Anything that would change the run's
// context (files, @references, Ask mode's terminal text) or a backend that
// cannot take input mid-run waits, and is sent once the run has finished.
func (state *State) aiInterject() bool {
	ai := &state.ai
	run := ai.run
	question := strings.TrimSpace(ai.input.String())
	if question == "" {
		return false
	}
	kind := aiQueuePending
	if state.aiCanSteer(run, question) {
		kind = aiSteerPending
	}
	run.queuedAttachments = len(ai.attachments)
	ai.input = text.Editor{}
	ai.notice = ""
	ai.appendItem(aiItem{
		kind: aiUser, text: question, pending: kind, pendingRoute: state.aiPendingRoute(question),
		targetKey: run.targetKey, targetLabel: state.aiConversationTargetLabel(run.target, run.extras...),
		sentRun: run,
	})
	// The streamed answer continues in a new bubble below this message.
	run.open = -1
	if kind == aiSteerPending {
		run.steers.add(question)
	}
	state.aiMessagesToEnd()
	return true
}

// aiCanSteer reports whether question can join run as it stands. The run's
// context is fixed when the request starts, and a steer carries only the words,
// so a question that would add context waits for the next request.
func (state *State) aiCanSteer(run *aiRun, question string) bool {
	ai := &state.ai
	if !run.steerable || ai.attaching > 0 || len(ai.attachments) > 0 {
		return false
	}
	// A fresh request can explain any numbering changes since this run began.
	visualTabs := state.visualWorkspaceTabs()
	if state.aiSessionTabNumber(run.target, visualTabs) != run.target.TabNumber ||
		slices.ContainsFunc(run.references, func(ref gate.SessionInfo) bool {
			return state.aiSessionTabNumber(ref, visualTabs) != ref.TabNumber
		}) {
		return false
	}
	for _, ref := range state.aiRequestReferences(question) {
		if !runHasSession(run, ref.ID) {
			return false
		}
	}
	// Even a mention beyond the next question's limit adds context a steer
	// cannot carry. Do not let clipping hide a connection outside this run.
	for _, id := range findMentions(question, state.mentionNames(nil)) {
		if !runHasSession(run, sessionHandle(id)) {
			return false
		}
	}
	return len(state.aiNoteReferences(question)) == 0
}

func runHasSession(run *aiRun, id string) bool {
	if id == "" {
		return false
	}
	if run.target.ID == id {
		return true
	}
	for _, ref := range run.references {
		if ref.ID == id {
			return true
		}
	}
	return false
}

// aiDeliverSteer marks the oldest steer the agent has just read as delivered:
// it is now part of the conversation the model answers from.
func (ai *aiConversation) aiDeliverSteer(run *aiRun) {
	run.open = -1
	for index := range ai.items {
		if ai.items[index].pending == aiSteerPending {
			ai.items[index].pending = aiSent
			ai.items[index].steerEnd = len(ai.items)
			return
		}
	}
}

// aiTakePending removes the messages that never reached the model and returns
// their text in the order they were sent. They leave the conversation until
// they are sent again.
func (state *State) aiTakePending() []aiPendingMessage {
	var messages []aiPendingMessage
	var removed []int
	kept := state.ai.items[:0]
	for index, item := range state.ai.items {
		if item.pending == aiSent {
			kept = append(kept, item)
			continue
		}
		removed = append(removed, index)
		messages = append(messages, aiPendingMessage{text: item.text, route: item.pendingRoute})
	}
	for index := range kept {
		if end := kept[index].steerEnd; end > 0 {
			shift := 0
			for _, position := range removed {
				if position >= end {
					break
				}
				shift++
			}
			kept[index].steerEnd = end - shift
		}
	}
	clear(state.ai.items[len(kept):])
	if len(kept) != len(state.ai.items) {
		state.ai.replaceItems(kept)
	} else {
		state.ai.items = kept
	}
	return messages
}

// aiPendingRoute records the IDs and visible numbers that give a queued
// question its meaning. A later layout change must not reinterpret that text.
func (state *State) aiPendingRoute(question string) string {
	visualTabs := state.visualWorkspaceTabs()
	var route strings.Builder
	appendSession := func(info gate.SessionInfo) {
		route.WriteString(info.ID)
		route.WriteByte(':')
		route.WriteString(state.aiSessionTabNumber(info, visualTabs))
		route.WriteByte('\n')
	}
	appendSession(state.aiTarget())
	for _, ref := range state.aiRequestReferences(question) {
		appendSession(ref)
	}
	return route.String()
}

// aiSendQueued sends text that waited for a run as the next question. The
// message box may hold a draft typed since, so it is set aside for the send and
// restored afterwards: a draft never goes out because a run ended.
func (state *State) aiSendQueued(question string, queuedAttachments int) {
	ai := &state.ai
	draft, files := ai.input, ai.attachments
	ai.attachments = files[:queuedAttachments:queuedAttachments]
	ai.input = text.Editor{}
	ai.input.Insert(question)
	state.aiSend()
	ai.input = draft
	if ai.run != nil {
		ai.attachments = slices.Clone(files[queuedAttachments:])
	} else {
		ai.attachments = files
		// Not sent (the model is missing, or a file is still being read): the
		// question goes back in front of the draft, not over it.
		state.aiSetDraft(question)
	}
}

// aiSetDraft puts question back into the message box, in front of what it
// already holds.
func (state *State) aiSetDraft(question string) {
	ai := &state.ai
	full := question
	if rest := ai.input.String(); rest != "" {
		full += "\n" + rest
	}
	ai.input = text.Editor{}
	ai.input.Insert(full)
}

// aiFinishPending settles the messages that were still waiting when a request
// ended. A run that completed sends them as the next question; a stopped,
// failed or escalated run gives them back to the message box so nothing is
// lost.
func (state *State) aiFinishPending(messages []aiPendingMessage, queuedAttachments int, completed bool) {
	if len(messages) == 0 {
		return
	}
	texts := make([]string, 0, len(messages))
	changed := false
	for _, msg := range messages {
		texts = append(texts, msg.text)
		if completed && msg.route != state.aiPendingRoute(msg.text) {
			changed = true
		}
	}
	question := strings.Join(texts, "\n")
	if completed && !changed {
		state.aiSendQueued(question, queuedAttachments)
		return
	}
	state.aiSetDraft(question)
	if changed {
		state.ai.notice = state.noteText("The connection selection or tab numbers changed. Check the targets and resend the queued message.", "连接选择或标签编号已变更。请核对目标后重新发送排队消息。", "Выбранные подключения или номера вкладок изменились. Проверьте получателей и повторно отправьте сообщение из очереди.")
	}
}
