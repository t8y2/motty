package workbench

import (
	"slices"

	"github.com/vivaui/viva/text"
	"motty/internal/ai/store"
)

// A row keeps its identity while the list is open, including when a first
// turn finishes and acquires a database ID between paint and click.
type aiHistoryEntry struct {
	store.Conversation
	live *aiConversation
}

func (e aiHistoryEntry) id() int64 {
	if e.live != nil {
		return e.live.conv
	}
	return e.ID
}

func (c *aiConversation) busy() bool {
	return c != nil && (c.run != nil || c.pendingRun != nil)
}

func (ai *aiState) eachConversation(fn func(*aiConversation)) {
	if ai.selected != nil {
		fn(ai.selected)
	}
	for _, c := range ai.background {
		fn(c)
	}
}

func (ai *aiState) anyBusy() bool {
	return ai.selected.busy() || slices.ContainsFunc(ai.background, (*aiConversation).busy)
}

func (ai *aiState) byID(id int64) *aiConversation {
	if id == 0 {
		return nil
	}
	if ai.selected.conv == id {
		return ai.selected
	}
	for _, c := range ai.background {
		if c.conv == id {
			return c
		}
	}
	return nil
}

func (ai *aiState) forRun(run *aiRun) *aiConversation {
	if run == nil {
		return nil
	}
	if ai.selected.run == run {
		return ai.selected
	}
	for _, c := range ai.background {
		if c.run == run {
			return c
		}
	}
	return nil
}

func (ai *aiState) bindConversation(c *aiConversation) {
	ai.aiConversation = c
	ai.routes.aiConversationRoutes = &c.routing
}

func (ai *aiState) selectConversation(c *aiConversation) {
	ai.selected = c
	ai.bindConversation(c)
}

// Only synchronous work on the window thread can borrow a conversation's
// context (e.g. to send its queued question or commit its history). The
// panel selection never follows a callback. Streaming writes directly to
// the owning conversation, without changing even this binding.
func (ai *aiState) withConversation(c *aiConversation, fn func()) {
	if prev := ai.aiConversation; c != prev {
		ai.bindConversation(c)
		defer ai.bindConversation(prev)
	}
	fn()
}

func (s *State) aiPostRun(run *aiRun, fn func(*State)) bool {
	return s.aiPost(func(s *State) {
		if c := s.ai.forRun(run); c != nil {
			s.ai.withConversation(c, func() { fn(s) })
		}
	})
}

// File reads may finish after a new conversation has been selected.
func (s *State) aiPostAttachment(owner *aiConversation, fn func(*State)) {
	s.aiPost(func(s *State) {
		if owner == s.ai.selected || slices.Contains(s.ai.background, owner) {
			s.ai.withConversation(owner, func() { fn(s) })
		}
	})
}

// Background conversations are in the order the user left them. Only a
// primary target is a binding: extra references must not make a shortcut
// select a conversation whose commands default to a different terminal.
func (ai *aiState) terminalConversation(handle string) *aiConversation {
	if ai.selected.target.ID == handle {
		return ai.selected
	}
	for i := len(ai.background) - 1; i >= 0; i-- {
		if c := ai.background[i]; c.target.ID == handle {
			return c
		}
	}
	return nil
}

func (s *State) aiSelectTerminalConversation(session *Session) {
	ai := &s.ai
	handle := sessionHandle(session.ID)
	next := ai.terminalConversation(handle)
	if next == ai.selected {
		return
	}
	if next == nil {
		// The initial composer follows the visible terminal until something
		// pins it. Keep its draft when it already belongs to this terminal.
		if !ai.targetSet && s.aiTarget().ID == handle {
			s.aiSetSelected([]uint32{session.ID})
			return
		}
		next = &aiConversation{mode: ai.mode, targetSet: true, target: s.aiSessionInfo(session)}
	}
	s.aiSwitchConversation(next)
}

func (c *aiConversation) hasDraft() bool {
	return c.input.RuneCount() != 0 || len(c.attachments) != 0 || c.attaching != 0
}

func (s *State) aiSwitchConversation(next *aiConversation) {
	old := s.ai.selected
	s.aiChangeConversation(next, old.hasDraft() || old.target.ID != "" && old.convTitle != "")
}

// A reset after truncating history must not park the discarded transcript.
// In-flight work always keeps its original owner.
func (s *State) aiChangeConversation(next *aiConversation, keep bool) {
	ai := &s.ai
	s.settleAIHistory()
	s.aiCancelEdit()
	old := ai.selected
	if old == next {
		ai.conversations = nil
		ai.panel.leaveHistory()
		return
	}
	ai.background = slices.DeleteFunc(ai.background, func(c *aiConversation) bool { return c == next })
	// MCP requests belong to the window. They must neither disappear on
	// navigation nor be answered by an unrelated model run finishing.
	old.approvals = slices.DeleteFunc(old.approvals, func(a *aiApproval) bool {
		if a.external {
			if a.request.NeedsText {
				old.confirm = text.Editor{}
			}
			next.approvals = append(next.approvals, a)
		}
		return a.external
	})
	if old.busy() || keep {
		if old.updated.IsZero() {
			old.updated = s.wallNow()
		}
		s.routePause()
		ai.background = append(ai.background, old)
	} else {
		s.routeCancel()
	}
	ai.selectConversation(next)
	if old.target.ID != "" {
		ai.background = slices.DeleteFunc(ai.background, func(c *aiConversation) bool {
			return c.target.ID == old.target.ID && ai.canRelease(c)
		})
	}
	ai.conversations = nil
	panel := &ai.panel
	panel.confirmBound = false
	panel.targetOpen, panel.addMenu, panel.modelMenu = false, false, false
	panel.modelPickerView, panel.autoMenu = false, false
	panel.reasoningSlider.Reset()
	s.aiSyncModel()
	s.aiPanelReset()
}

// Saved, finished turns can be read back from the database. Keep an
// unsaved result (including history-off), a failed retry or a returned
// draft available until the user visits or deletes it.
func (ai *aiState) canRelease(c *aiConversation) bool {
	if c == ai.selected || c.busy() || c.conv == 0 || c.historyWrite != nil ||
		c.notice != "" || c.needLogin != "" || c.routing.retry != nil || c.hasDraft() || !ai.settings.keepHistory {
		return false
	}
	// A saved transcript cannot restore a live connection binding. Retain
	// the most recently visited conversation per open terminal.
	if c.target.ID != "" && ai.terminalConversation(c.target.ID) == c {
		return false
	}
	return c.lastRun != nil && c.lastRun.phase == aiRunCompleted
}

func (ai *aiState) releaseSaved(c *aiConversation) {
	if !ai.canRelease(c) {
		return
	}
	ai.background = slices.DeleteFunc(ai.background, func(other *aiConversation) bool { return other == c })
}

func (ai *aiState) historyEntries(saved []store.Conversation, query string) []aiHistoryEntry {
	entries := make([]aiHistoryEntry, 0, len(saved)+len(ai.background)+1)
	ai.eachConversation(func(c *aiConversation) {
		if c == ai.selected && !c.busy() && c.conv != 0 {
			return
		}
		title := c.convTitle
		if title == "" && !c.busy() {
			// An unsent draft parked by a terminal selection must remain
			// reachable even after its terminal closes. Never persist it.
			if c == ai.selected || !c.hasDraft() {
				return
			}
			title = aiConversationTitle(c.input.String(), c.target.Title)
			if title == "" && len(c.attachments) != 0 {
				title = c.attachments[0].file.Name
			}
		}
		if query != "" && !c.matchesHistory(title, query) && !slices.ContainsFunc(saved, func(row store.Conversation) bool { return row.ID == c.conv }) {
			return
		}
		entries = append(entries, aiHistoryEntry{
			Conversation: store.Conversation{ID: c.conv, Title: title, Updated: c.updated}, live: c,
		})
	})
	slices.SortStableFunc(entries, func(a, b aiHistoryEntry) int { return b.Updated.Compare(a.Updated) })
	for _, row := range saved {
		if c := ai.byID(row.ID); c != nil && (c != ai.selected || c.busy()) {
			continue
		}
		entries = append(entries, aiHistoryEntry{Conversation: row})
	}
	return entries
}
