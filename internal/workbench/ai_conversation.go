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

func (s *State) aiSwitchConversation(next *aiConversation) {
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
	if old.busy() {
		s.routePause()
		ai.background = append(ai.background, old)
	} else {
		s.routeCancel()
	}
	ai.selectConversation(next)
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
		c.notice != "" || c.needLogin != "" || c.routing.retry != nil || c.input.RuneCount() != 0 ||
		len(c.attachments) != 0 || c.attaching != 0 || !ai.settings.keepHistory {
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
		if c.convTitle == "" && !c.busy() {
			return
		}
		if query != "" && !c.matchesHistory(query) && !slices.ContainsFunc(saved, func(row store.Conversation) bool { return row.ID == c.conv }) {
			return
		}
		entries = append(entries, aiHistoryEntry{
			Conversation: store.Conversation{ID: c.conv, Title: c.convTitle, Updated: c.updated}, live: c,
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
