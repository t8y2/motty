package workbench

import (
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/ai/gate"
	"motty/internal/ai/llm"
	"motty/internal/ai/risk"
	layoutcore "motty/internal/workspace"
)

// aiConversationSlot holds the per-tab assistant conversation state when a
// workspace tab is not currently displayed in the assistant panel.
type aiConversationSlot struct {
	uid uint64

	target                gate.SessionInfo
	extras                []gate.SessionInfo
	targetSet             bool
	targetNamespace       string
	noteMentions          []aiNoteReference
	requestNoteReferences []aiNoteReference

	items         []aiItem
	itemsRevision uint64
	history       []llm.Message
	historyWrite  *aiHistoryWrite
	historyStored []int64
	conv          int64
	convTitle     string
	session       string

	input           text.Editor
	attachments     []aiAttachment
	attaching       int
	pasted          int
	pastedText      int
	confirm         text.Editor
	editRow         int
	editDraft       string
	editAttachments []aiAttachment

	run         *aiRun
	approvals   []*aiApproval
	pendingRun  *aiPendingRun
	newAfterRun bool
	notice      string
	needLogin   string

	lastUsage  llm.Usage
	totalUsage llm.Usage
	lastRun    *aiRunStats

	autoUpTo        *risk.Level
	modelProvider   string
	modelName       string
	modelPinned     bool
	reasoningEffort string

	routeSession    routeSession
	routeRetry      *aiPendingRun
	routeRetryAfter time.Time
	routePending    *routePrompt
	routeUnbound    map[int64]bool

	scrollToEnd      bool
	restoreMessage   bool
	restoreOffset    float32
	followSuppressed bool
	historyView      bool
}

func (state *State) newAISlot() *aiConversationSlot {
	provider, model := state.aiDefaultModel()
	return &aiConversationSlot{
		modelProvider: provider,
		modelName:     model,
		scrollToEnd:   true,
	}
}

func (state *State) aiDesiredSlot() layoutcore.WorkspaceID {
	if !state.ai.settings.followTab {
		return 0
	}
	return state.aiPanelWorkspace()
}

func (state *State) aiWorkspaceExists(id layoutcore.WorkspaceID) bool {
	if id == 0 {
		return true
	}
	_, ok := state.deck.Layout(id)
	return ok
}

func aiSlotEmpty(slot *aiConversationSlot) bool {
	if slot == nil {
		return true
	}
	return !slot.targetSet &&
		slot.target.ID == "" &&
		len(slot.extras) == 0 &&
		len(slot.noteMentions) == 0 &&
		len(slot.requestNoteReferences) == 0 &&
		len(slot.items) == 0 &&
		len(slot.history) == 0 &&
		slot.historyWrite == nil &&
		slot.conv == 0 &&
		slot.convTitle == "" &&
		slot.session == "" &&
		slot.input.String() == "" &&
		len(slot.attachments) == 0 &&
		slot.attaching == 0 &&
		slot.confirm.String() == "" &&
		slot.editRow == 0 &&
		slot.editDraft == "" &&
		len(slot.editAttachments) == 0 &&
		slot.run == nil &&
		len(slot.approvals) == 0 &&
		slot.pendingRun == nil &&
		!slot.newAfterRun &&
		slot.notice == "" &&
		slot.needLogin == "" &&
		slot.lastUsage == (llm.Usage{}) &&
		slot.totalUsage == (llm.Usage{}) &&
		slot.lastRun == nil &&
		slot.autoUpTo == nil &&
		!slot.modelPinned &&
		slot.reasoningEffort == "" &&
		slot.routeSession.Kind == "" &&
		!slot.routeSession.Locked &&
		!slot.routeSession.Returned &&
		slot.routeSession.Period == "" &&
		len(slot.routeSession.Switches) == 0 &&
		slot.routeRetry == nil &&
		slot.routePending == nil &&
		len(slot.routeUnbound) == 0 &&
		!slot.historyView
}

func (state *State) captureAISlot(captureLiveScroll bool) *aiConversationSlot {
	ai := &state.ai
	panel := &ai.panel
	routes := &ai.routes
	restoreMessage := panel.restoreMessage
	restoreOffset := panel.restoreOffset
	if captureLiveScroll && !ai.inBackgroundSlot && panel.messageScroll != nil && !panel.history {
		restoreOffset = panel.messageScroll.Offset
		restoreMessage = !panel.messageScroll.AtEnd()
	}
	return &aiConversationSlot{
		uid: ai.activeSlotUID,

		target:                ai.target,
		extras:                ai.extras,
		targetSet:             ai.targetSet,
		targetNamespace:       ai.targetNamespace,
		noteMentions:          ai.noteMentions,
		requestNoteReferences: ai.requestNoteReferences,

		items:         ai.items,
		itemsRevision: ai.itemsRevision,
		history:       ai.history,
		historyWrite:  ai.historyWrite,
		historyStored: ai.historyStored,
		conv:          ai.conv,
		convTitle:     ai.convTitle,
		session:       ai.session,

		input:           ai.input,
		attachments:     ai.attachments,
		attaching:       ai.attaching,
		pasted:          ai.pasted,
		pastedText:      ai.pastedText,
		confirm:         ai.confirm,
		editRow:         panel.editRow,
		editDraft:       panel.editDraft,
		editAttachments: panel.editAttachments,

		run:         ai.run,
		approvals:   ai.approvals,
		pendingRun:  ai.pendingRun,
		newAfterRun: ai.newAfterRun,
		notice:      ai.notice,
		needLogin:   ai.needLogin,

		lastUsage:  ai.lastUsage,
		totalUsage: ai.totalUsage,
		lastRun:    ai.lastRun,

		autoUpTo:        ai.autoUpTo,
		modelProvider:   ai.modelProvider,
		modelName:       ai.modelName,
		modelPinned:     ai.modelPinned,
		reasoningEffort: panel.reasoningEffort,

		routeSession:    routes.session,
		routeRetry:      routes.retry,
		routeRetryAfter: routes.retryAfter,
		routePending:    routes.pending,
		routeUnbound:    routes.unbound,

		scrollToEnd:      panel.scrollToEnd,
		restoreMessage:   restoreMessage,
		restoreOffset:    restoreOffset,
		followSuppressed: panel.followSuppressed,
		historyView:      panel.history,
	}
}

func (state *State) restoreAISlotFields(slot *aiConversationSlot) {
	if slot == nil {
		slot = state.newAISlot()
	}
	ai := &state.ai
	panel := &ai.panel
	routes := &ai.routes

	ai.activeSlotUID = slot.uid

	ai.target = slot.target
	ai.extras = slot.extras
	ai.targetSet = slot.targetSet
	ai.targetNamespace = slot.targetNamespace
	ai.noteMentions = slot.noteMentions
	ai.requestNoteReferences = slot.requestNoteReferences

	ai.items = slot.items
	ai.itemsRevision = slot.itemsRevision
	ai.history = slot.history
	ai.historyWrite = slot.historyWrite
	ai.historyStored = slot.historyStored
	ai.conv = slot.conv
	ai.convTitle = slot.convTitle
	ai.session = slot.session

	ai.input = slot.input
	ai.attachments = slot.attachments
	ai.attaching = slot.attaching
	ai.pasted = slot.pasted
	ai.pastedText = slot.pastedText
	ai.confirm = slot.confirm
	panel.editRow = slot.editRow
	panel.editDraft = slot.editDraft
	panel.editAttachments = slot.editAttachments

	ai.run = slot.run
	ai.approvals = slot.approvals
	ai.pendingRun = slot.pendingRun
	ai.newAfterRun = slot.newAfterRun
	ai.notice = slot.notice
	ai.needLogin = slot.needLogin

	ai.lastUsage = slot.lastUsage
	ai.totalUsage = slot.totalUsage
	ai.lastRun = slot.lastRun

	ai.autoUpTo = slot.autoUpTo
	ai.modelProvider = slot.modelProvider
	ai.modelName = slot.modelName
	ai.modelPinned = slot.modelPinned
	panel.reasoningEffort = slot.reasoningEffort

	routes.session = slot.routeSession
	routes.retry = slot.routeRetry
	routes.retryAfter = slot.routeRetryAfter
	routes.pending = slot.routePending
	routes.unbound = slot.routeUnbound

	panel.scrollToEnd = slot.scrollToEnd
	panel.restoreMessage = slot.restoreMessage
	panel.restoreOffset = slot.restoreOffset
	panel.followSuppressed = slot.followSuppressed
	panel.history = slot.historyView
}

// aiResetPanelForSlotSwitch clears derived layout caches and transient menus
// when the displayed conversation changes, preserving the incoming slot's
// scroll position and history-view toggle.
func (state *State) aiResetPanelForSlotSwitch() {
	ai := &state.ai
	panel := &ai.panel
	clear(panel.rows)
	panel.rows = panel.rows[:0]
	panel.messageList = ui.ListState{}
	panel.resizeAnchor, panel.resizeAnchorFrac = 0, 0
	panel.navCacheValid = false
	panel.navLane, panel.navFullRows = 0, nil
	panel.navScrollOffset = 0
	panel.navHovering, panel.navKeyboardSet = false, false
	panel.navHoverIndex, panel.navKeyboardIndex = -1, -1
	panel.navTouchIndex, panel.navTouchSet = -1, false
	panel.navBounds, panel.navTooltipBounds = gfx.Rect{}, gfx.Rect{}
	panel.targetOpen = false
	panel.addMenu = false
	panel.modelMenu = false
	panel.modelPickerView = false
	panel.routeOriginalView = false
	panel.autoMenu = false
	panel.reasoningSlider.Reset()
	panel.contextMenu.open = false
	panel.mentions = nil
	panel.mentionDismissed = false
	panel.confirmFor = nil
	panel.approvalLay = aiApprovalLayout{}
	panel.copied = ""
	panel.userHover = -1
	panel.clearAITextSelection()
	ai.reasoningCachedModel = ""
}

func discardAISlot(slot *aiConversationSlot) {
	if slot == nil {
		return
	}
	if slot.routePending != nil && slot.routePending.reply != nil {
		slot.routePending.reply <- routeReply{}
		slot.routePending = nil
	}
	for _, approval := range slot.approvals {
		if approval.reply != nil {
			approval.reply <- aiAnswer{}
		}
	}
	slot.approvals = nil
}

// syncAISessionSlot switches the assistant's displayed conversation to match
// the active terminal tab when follow-tab mode is enabled, or the shared slot
// otherwise.
func (state *State) syncAISessionSlot() {
	if state.ai.inBackgroundSlot {
		return
	}
	desired := state.aiDesiredSlot()
	if state.ai.activeSlot == desired {
		return
	}
	state.switchAISessionSlot(desired)
}

func (state *State) switchAISessionSlot(next layoutcore.WorkspaceID) {
	ai := &state.ai
	prev := ai.activeSlot
	if prev == next {
		return
	}
	captured := state.captureAISlot(true)
	if prev != 0 && !state.aiWorkspaceExists(prev) && captured.run == nil && captured.attaching == 0 && captured.historyWrite == nil {
		discardAISlot(captured)
		delete(ai.slots, prev)
	} else if !aiSlotEmpty(captured) {
		if ai.slots == nil {
			ai.slots = make(map[layoutcore.WorkspaceID]*aiConversationSlot)
		}
		ai.slots[prev] = captured
	} else {
		delete(ai.slots, prev)
	}

	incoming := ai.slots[next]
	delete(ai.slots, next)
	ai.activeSlot = next
	state.restoreAISlotFields(incoming)
	state.aiResetPanelForSlotSwitch()
	state.aiSyncModel()
	if state.sidePanelDetached(sidePanelAssistant) {
		if w := state.moduleWindows.panels[sidePanelAssistant]; w != nil && !w.closed && w.window != nil && !w.window.Closed() {
			w.window.Invalidate()
		}
	}
}

// aiApplyFollowTabChange reconciles the active conversation slot when the user
// toggles the "Follow terminal tabs" preference, whether from a terminal tab
// (e.g. via settings_set) or from the Settings page.
func (state *State) aiApplyFollowTabChange(wasFollowing, nowFollowing bool) {
	if wasFollowing == nowFollowing || state.ai.inBackgroundSlot {
		return
	}
	ai := &state.ai
	desired := state.aiDesiredSlot()
	if ai.activeSlot != desired {
		// If the destination slot is empty, adopt the currently displayed
		// conversation in place so toggling the setting mid-chat does not hide
		// the active conversation. activeSlotUID stays unchanged so delayed
		// callbacks still route to it.
		if aiSlotEmpty(ai.slots[desired]) {
			delete(ai.slots, desired)
			ai.activeSlot = desired
			return
		}
		state.switchAISessionSlot(desired)
		return
	}

	// Toggled from a non-terminal section such as Settings (activeSlot == 0):
	// reconcile the active terminal workspace's parked conversation so returning
	// to that terminal keeps the user's conversation reachable.
	activeWS := state.deck.ActiveWorkspace()
	if activeWS == 0 || ai.activeSlot != 0 {
		return
	}
	if !nowFollowing {
		// Per-tab -> shared: if shared slot 0 is empty and the active terminal
		// tab has a parked conversation, promote it into slot 0 (preserving its
		// uid so any in-flight attachment or run still routes to it).
		if activeSlot := state.captureAISlot(false); aiSlotEmpty(activeSlot) {
			if parked, ok := ai.slots[activeWS]; ok && !aiSlotEmpty(parked) {
				delete(ai.slots, activeWS)
				state.restoreAISlotFields(parked)
				state.aiResetPanelForSlotSwitch()
				state.aiSyncModel()
			}
		}
		return
	}
	// Shared -> per-tab: if shared slot 0 holds a conversation and the active
	// terminal tab has no parked conversation yet, move slot 0 into that tab
	// (preserving its uid) so returning to the terminal continues that chat.
	if aiSlotEmpty(ai.slots[activeWS]) {
		captured := state.captureAISlot(true)
		if !aiSlotEmpty(captured) {
			if ai.slots == nil {
				ai.slots = make(map[layoutcore.WorkspaceID]*aiConversationSlot)
			}
			ai.slots[activeWS] = captured
			state.restoreAISlotFields(nil)
			state.aiResetPanelForSlotSwitch()
			state.aiSyncModel()
		}
	}
}

// aiForgetClosedWorkspace drops a closed tab's parked conversation when it has
// no in-flight work. A running task keeps its slot until aiFinished settles it.
func (state *State) aiForgetClosedWorkspace(id layoutcore.WorkspaceID) {
	if id == 0 {
		return
	}
	slot, ok := state.ai.slots[id]
	if !ok {
		return
	}
	if slot.run != nil || slot.attaching > 0 || slot.historyWrite != nil {
		return
	}
	discardAISlot(slot)
	delete(state.ai.slots, id)
}

// aiRunSlot locates which conversation slot owns run: the active slot or a
// parked tab slot.
func (state *State) aiRunSlot(run *aiRun) (layoutcore.WorkspaceID, bool) {
	if run == nil {
		return 0, false
	}
	if state.ai.run == run {
		return state.ai.activeSlot, true
	}
	for id, slot := range state.ai.slots {
		if slot.run == run {
			return id, true
		}
	}
	return 0, false
}

// withBackgroundAISlot temporarily swaps slot id into state.ai so existing
// conversation logic can process an asynchronous event for an inactive tab
// without disturbing the foreground tab's layout caches or scroll state.
func (state *State) withBackgroundAISlot(id layoutcore.WorkspaceID, fn func()) bool {
	ai := &state.ai
	if ai.activeSlot == id {
		fn()
		return true
	}
	bgSlot, ok := ai.slots[id]
	if !ok {
		return false
	}
	fgID := ai.activeSlot
	fgSlot := state.captureAISlot(false)
	savedScroll := ai.panel.messageScroll
	prevBg := ai.inBackgroundSlot

	delete(ai.slots, id)
	ai.panel.messageScroll = nil
	ai.inBackgroundSlot = true
	ai.activeSlot = id
	state.restoreAISlotFields(bgSlot)

	defer func() {
		updated := state.captureAISlot(false)
		if id != 0 && !state.aiWorkspaceExists(id) && updated.run == nil && updated.attaching == 0 && updated.historyWrite == nil {
			discardAISlot(updated)
		} else if !aiSlotEmpty(updated) {
			if ai.slots == nil {
				ai.slots = make(map[layoutcore.WorkspaceID]*aiConversationSlot)
			}
			ai.slots[id] = updated
		}
		ai.activeSlot = fgID
		state.restoreAISlotFields(fgSlot)
		ai.panel.messageScroll = savedScroll
		ai.inBackgroundSlot = prevBg
	}()

	fn()
	return true
}

// withAIRunSlot executes fn with the slot that owns run active in state.ai.
func (state *State) withAIRunSlot(run *aiRun, fn func()) bool {
	id, ok := state.aiRunSlot(run)
	if !ok {
		return false
	}
	return state.withBackgroundAISlot(id, fn)
}

// ensureActiveAISlotUID returns a stable identity for the currently active
// conversation slot, allocating one on demand. Unlike WorkspaceID, this ID
// stays attached to the conversation when it moves between per-tab and shared
// slots, so delayed callbacks (attachments, uploads, vault retries) never
// strand in a previous slot.
func (state *State) ensureActiveAISlotUID() uint64 {
	if state.ai.activeSlotUID == 0 {
		state.ai.nextSlotUID++
		state.ai.activeSlotUID = state.ai.nextSlotUID
	}
	return state.ai.activeSlotUID
}

func (state *State) aiSlotByUID(uid uint64) (layoutcore.WorkspaceID, bool) {
	if uid == 0 {
		return 0, false
	}
	if state.ai.activeSlotUID == uid {
		return state.ai.activeSlot, true
	}
	for id, slot := range state.ai.slots {
		if slot.uid == uid {
			return id, true
		}
	}
	return 0, false
}

// withAISlotUID executes fn against the conversation slot identified by its
// stable uid, whether active or parked.
func (state *State) withAISlotUID(uid uint64, fn func()) bool {
	id, ok := state.aiSlotByUID(uid)
	if !ok {
		return false
	}
	return state.withBackgroundAISlot(id, fn)
}

func (state *State) aiAttachedInSlot(slotUID uint64, loaded []aiLoaded) {
	state.withAISlotUID(slotUID, func() {
		state.aiAttached(loaded)
	})
}

type aiConversationOwnerRef struct {
	window *State
	slotID layoutcore.WorkspaceID
}

func (state *State) aiStorePath() string {
	if state.options.AIStorePath != "" {
		return filepath.Clean(state.options.AIStorePath)
	}
	return filepath.Clean(filepath.Join(filepath.Dir(state.options.StatePath), "ai.db"))
}

// aiSharedStoreWindows returns all open windows in the process group that share
// this window's AI store, always including state itself.
func (state *State) aiSharedStoreWindows() []*State {
	if state.options.Group == nil {
		return []*State{state}
	}
	want := state.aiStorePath()
	members := state.options.Group.updateWindows()
	out := make([]*State, 0, len(members)+1)
	seenSelf := false
	for _, member := range members {
		if member == state {
			seenSelf = true
		}
		if member.aiStorePath() == want {
			out = append(out, member)
		}
	}
	if !seenSelf {
		out = append(out, state)
	}
	return out
}

func aiSlotRunBusy(slot *aiConversationSlot) bool {
	if slot == nil {
		return false
	}
	return slot.run != nil || slot.pendingRun != nil || len(slot.approvals) > 0 || slot.attaching > 0
}

func aiSlotEditing(slot *aiConversationSlot) bool {
	return slot != nil && slot.editRow != 0
}

func (state *State) aiOwnerSlotSnapshot(slotID layoutcore.WorkspaceID) *aiConversationSlot {
	if state.ai.activeSlot == slotID {
		return state.captureAISlot(false)
	}
	return state.ai.slots[slotID]
}

// aiConversationOwnersInGroup locates every live slot across windows sharing
// this window's AI store that currently holds saved conversation convID.
func (state *State) aiConversationOwnersInGroup(convID int64) []aiConversationOwnerRef {
	if convID == 0 {
		return nil
	}
	var owners []aiConversationOwnerRef
	for _, win := range state.aiSharedStoreWindows() {
		if win.ai.conv == convID {
			owners = append(owners, aiConversationOwnerRef{window: win, slotID: win.ai.activeSlot})
		}
		for id, slot := range win.ai.slots {
			if slot.conv == convID {
				owners = append(owners, aiConversationOwnerRef{window: win, slotID: id})
			}
		}
	}
	return owners
}

func aiMaxStoredID(stored []int64) int64 {
	var maxID int64
	for _, id := range stored {
		if id > maxID {
			maxID = id
		}
	}
	return maxID
}

// aiSlotHistoryNewer reports whether candidate holds strictly newer history for
// the same saved conversation than existing.
func aiSlotHistoryNewer(candidate, existing *aiConversationSlot) bool {
	if candidate == nil {
		return false
	}
	if existing == nil {
		return true
	}
	candMax := aiMaxStoredID(candidate.historyStored)
	existMax := aiMaxStoredID(existing.historyStored)
	if candMax != existMax {
		return candMax > existMax
	}
	if len(candidate.history) != len(existing.history) {
		return len(candidate.history) > len(existing.history)
	}
	return len(candidate.items) > len(existing.items)
}

func aiDetachDuplicateConversation(slot *aiConversationSlot) {
	if slot == nil {
		return
	}
	// Preserve any unsent draft or modified edit text and attachments in the
	// composer while detaching from the duplicate/stale saved conversation so
	// it cannot replace or truncate the live owner's history.
	slot.items, slot.history, slot.historyStored = nil, nil, nil
	slot.conv, slot.convTitle, slot.session = 0, "", ""
	slot.editRow, slot.editDraft, slot.editAttachments = 0, "", nil
}

// aiReleaseSlotConversation drops live ownership of convID from an idle,
// non-editing slot (active or parked) in state.
func (state *State) aiReleaseSlotConversation(slotID layoutcore.WorkspaceID, convID int64) bool {
	release := func() bool {
		if state.ai.conv != convID ||
			state.ai.run != nil ||
			state.ai.pendingRun != nil ||
			len(state.ai.approvals) > 0 ||
			state.ai.attaching > 0 ||
			state.ai.panel.editRow != 0 {
			return false
		}
		state.ai.target, state.ai.extras, state.ai.targetSet = gate.SessionInfo{}, nil, false
		state.aiResetConversation()
		return true
	}
	if state.ai.activeSlot == slotID {
		released := release()
		if released && state.options.Invalidate != nil {
			state.options.Invalidate()
		}
		return released
	}
	released := false
	state.withBackgroundAISlot(slotID, func() {
		released = release()
	})
	return released
}

func (state *State) aiConversationDeleteBlockedNotice(convID int64) string {
	for _, owner := range state.aiConversationOwnersInGroup(convID) {
		slot := owner.window.aiOwnerSlotSnapshot(owner.slotID)
		if aiSlotRunBusy(slot) {
			if owner.window != state {
				return state.noteText("This conversation is currently running in another window.", "该对话正在其他窗口运行中。", "Этот диалог сейчас выполняется в другом окне.")
			}
			if owner.slotID != state.ai.activeSlot {
				return state.noteText("This conversation is currently running in another tab.", "该对话正在其他标签页运行中。", "Этот диалог сейчас выполняется в другой вкладке.")
			}
			return state.messages.AISettings.ClearHistoryBusy
		}
		if aiSlotEditing(slot) {
			if owner.window != state {
				return state.noteText("This conversation is currently being edited in another window.", "该对话正在其他窗口编辑中。", "Этот диалог сейчас редактируется в другом окне.")
			}
			if owner.slotID != state.ai.activeSlot {
				return state.noteText("This conversation is currently being edited in another tab.", "该对话正在其他标签页编辑中。", "Этот диалог сейчас редактируется в другой вкладке.")
			}
			return state.noteText("Finish or cancel editing this conversation before deleting it.", "请先完成或取消当前编辑后再删除该对话。", "Сначала завершите или отмените редактирование этого диалога перед удалением.")
		}
	}
	return ""
}

func (state *State) aiClearDeletedConversation(convID int64, keepHistoryOpen bool) {
	changed := false
	if state.ai.conv == convID && !aiSlotRunBusy(state.captureAISlot(false)) && state.ai.panel.editRow == 0 {
		state.aiResetConversation()
		if keepHistoryOpen {
			state.ai.panel.history = true
		}
		changed = true
	}
	for _, id := range state.aiParkedSlotIDs() {
		state.withBackgroundAISlot(id, func() {
			if state.ai.conv == convID && !aiSlotRunBusy(state.captureAISlot(false)) && state.ai.panel.editRow == 0 {
				state.aiResetConversation()
				changed = true
			}
		})
	}
	if changed && !keepHistoryOpen && state.options.Invalidate != nil {
		state.options.Invalidate()
	}
}

// aiClearHistoryBlockedNotice reports why saved history cannot be cleared right
// now across windows sharing this AI store (an active run, pending attachment
// read, or active message edit in any tab).
func (state *State) aiClearHistoryBlockedNotice() string {
	for _, win := range state.aiSharedStoreWindows() {
		check := func(slot *aiConversationSlot) string {
			if aiSlotRunBusy(slot) {
				return state.messages.AISettings.ClearHistoryBusy
			}
			if aiSlotEditing(slot) {
				if win != state {
					return state.noteText("Finish or cancel editing in another window before clearing history.", "请先完成或取消其他窗口的编辑后再清空历史记录。", "Сначала завершите или отмените редактирование в другом окне перед очисткой истории.")
				}
				return state.noteText("Finish or cancel editing before clearing history.", "请先完成或取消当前编辑后再清空历史记录。", "Сначала завершите или отмените редактирование перед очисткой истории.")
			}
			return ""
		}
		if notice := check(win.captureAISlot(false)); notice != "" {
			return notice
		}
		for _, slot := range win.ai.slots {
			if notice := check(slot); notice != "" {
				return notice
			}
		}
	}
	return ""
}

// aiDetachSavedHistory detaches only saved conversations (conv != 0) across
// this window's active and parked slots, leaving slots with no saved
// conversation untouched and preserving unsent drafts and attachments.
func (state *State) aiDetachSavedHistory() bool {
	changed := false
	if state.ai.conv != 0 && !aiSlotRunBusy(state.captureAISlot(false)) && state.ai.panel.editRow == 0 {
		state.aiResetConversation()
		changed = true
	}
	for _, id := range state.aiParkedSlotIDs() {
		state.withBackgroundAISlot(id, func() {
			if state.ai.conv != 0 && !aiSlotRunBusy(state.captureAISlot(false)) && state.ai.panel.editRow == 0 {
				state.aiResetConversation()
				changed = true
			}
		})
	}
	return changed
}

// aiPauseBackgroundRouteCountdown pauses a route failover countdown whose
// owning conversation has been parked in an inactive tab.
func (state *State) aiPauseBackgroundRouteCountdown(q *routePrompt) bool {
	if q == nil {
		return false
	}
	for _, slot := range state.ai.slots {
		if slot.routePending == q {
			if q.remaining > 0 {
				q.manualReason = state.noteText("Panel not active", "对话面板未显示，请手动确认", "Панель чата неактивна")
				q.remaining = 0
			}
			return true
		}
	}
	return false
}

// settleAllAIHistory waits for and applies any pending background history write
// in the active conversation and every parked tab slot.
func (state *State) settleAllAIHistory() {
	state.settleAIHistory()
	for _, id := range state.aiParkedSlotIDs() {
		state.withBackgroundAISlot(id, func() {
			state.settleAIHistory()
		})
	}
}

// aiCancelAllRuns cancels the active AI run and every parked tab's AI run so
// locking the application stops background agent work across all tabs.
func (state *State) aiCancelAllRuns() {
	if state.ai.run != nil {
		state.aiCancelRun(state.ai.run)
	}
	for _, id := range state.aiParkedSlotIDs() {
		state.withBackgroundAISlot(id, func() {
			if state.ai.run != nil {
				state.aiCancelRun(state.ai.run)
			}
		})
	}
}

// aiAnyRunActive reports whether any tab's conversation in this window
// currently has an in-flight AI request.
func (state *State) aiAnyRunActive() bool {
	if state.ai.run != nil || state.ai.pendingRun != nil || len(state.ai.approvals) > 0 {
		return true
	}
	for _, slot := range state.ai.slots {
		if slot.run != nil || slot.pendingRun != nil || len(slot.approvals) > 0 {
			return true
		}
	}
	return false
}

// aiAnyRunActiveInGroup reports whether any window sharing this AI store has an
// in-flight AI request in any tab.
func (state *State) aiAnyRunActiveInGroup() bool {
	for _, win := range state.aiSharedStoreWindows() {
		if win.aiAnyRunActive() {
			return true
		}
	}
	return false
}

func (state *State) aiCloseAllSlots() {
	for id, slot := range state.ai.slots {
		if slot.run != nil {
			if slot.run.stopTimer != nil {
				slot.run.stopTimer.Stop()
			}
			slot.run.cancel()
		}
		discardAISlot(slot)
		delete(state.ai.slots, id)
	}
}

func (state *State) aiDropApprovalInSlots(approval *aiApproval) {
	for _, slot := range state.ai.slots {
		for index, candidate := range slot.approvals {
			if candidate == approval {
				slot.approvals = slices.Delete(slot.approvals, index, index+1)
				return
			}
		}
	}
}

func (state *State) aiParkedSlotIDs() []layoutcore.WorkspaceID {
	if len(state.ai.slots) == 0 {
		return nil
	}
	ids := make([]layoutcore.WorkspaceID, 0, len(state.ai.slots))
	for id := range state.ai.slots {
		ids = append(ids, id)
	}
	return ids
}

func (state *State) aiForgetClosedSessionInSlots(handle string) {
	for _, id := range state.aiParkedSlotIDs() {
		state.withBackgroundAISlot(id, func() {
			ai := &state.ai
			ai.extras = slices.DeleteFunc(ai.extras, func(info gate.SessionInfo) bool { return info.ID == handle })
			if ai.target.ID != handle {
				return
			}
			ai.target = gate.SessionInfo{}
			if extras := state.aiExtraTargets(); len(extras) > 0 {
				ai.target, ai.extras = extras[0], extras[1:]
			}
		})
	}
}

func (state *State) aiSyncSettingsAcrossSlots() {
	for _, id := range state.aiParkedSlotIDs() {
		state.withBackgroundAISlot(id, func() {
			state.ai.extras = state.aiExtraTargets()
			state.aiApplyScope()
			state.aiSyncModel()
		})
	}
}

func (state *State) aiRenameConversationInSlots(convID int64, title string) {
	for _, slot := range state.ai.slots {
		if slot.conv == convID {
			slot.convTitle = title
		}
	}
}

// aiWorkspaceBusyForMove reports whether workspace id owns an in-flight AI run
// or pending attachment read that is bound to this window and cannot be moved
// to another window or merged mid-flight.
func (state *State) aiWorkspaceBusyForMove(id layoutcore.WorkspaceID) bool {
	if id == 0 {
		return false
	}
	if state.ai.activeSlot == id {
		return state.ai.run != nil || state.ai.attaching > 0 || state.ai.pendingRun != nil || len(state.ai.approvals) > 0
	}
	if slot := state.ai.slots[id]; slot != nil {
		return slot.run != nil || slot.attaching > 0 || slot.pendingRun != nil || len(slot.approvals) > 0
	}
	return false
}

// aiSlotHasDraftOrWork reports whether slot holds unsent draft text,
// attachments, edits, note mentions, active agent/routing work, or conversation
// messages that docking into another non-empty tab would discard.
func aiSlotHasDraftOrWork(slot *aiConversationSlot) bool {
	if slot == nil {
		return false
	}
	return slot.input.String() != "" ||
		len(slot.attachments) > 0 ||
		slot.attaching > 0 ||
		len(slot.noteMentions) > 0 ||
		slot.confirm.String() != "" ||
		slot.editRow != 0 ||
		slot.editDraft != "" ||
		len(slot.editAttachments) > 0 ||
		slot.run != nil ||
		len(slot.approvals) > 0 ||
		slot.pendingRun != nil ||
		slot.routePending != nil ||
		slot.routeRetry != nil ||
		len(slot.items) > 0 ||
		len(slot.history) > 0 ||
		slot.historyWrite != nil ||
		slot.conv != 0
}

func aiShouldAdoptDockedSlot(dst, src *aiConversationSlot) bool {
	if aiSlotEmpty(src) {
		return false
	}
	if aiSlotEmpty(dst) {
		return true
	}
	return !aiSlotHasDraftOrWork(dst) && aiSlotHasDraftOrWork(src)
}

func (state *State) aiWorkspaceSlotSnapshot(id layoutcore.WorkspaceID) *aiConversationSlot {
	if id == 0 {
		return nil
	}
	if state.ai.activeSlot == id {
		return state.captureAISlot(false)
	}
	return state.ai.slots[id]
}

func (state *State) aiDockTargetHasWork(dst layoutcore.WorkspaceID) bool {
	if dst == 0 {
		return false
	}
	if !state.ai.settings.followTab {
		if state.ai.activeSlot == 0 && aiSlotHasDraftOrWork(state.captureAISlot(false)) {
			return true
		}
		if aiSlotHasDraftOrWork(state.ai.slots[0]) {
			return true
		}
	}
	return aiSlotHasDraftOrWork(state.aiWorkspaceSlotSnapshot(dst))
}

// aiDockWouldDiscard reports whether docking src into workspace dst would
// discard either side's AI draft, attachments, edits, active work, or
// conversation.
func (state *State) aiDockWouldDiscard(dst layoutcore.WorkspaceID, src *aiConversationSlot) bool {
	if dst == 0 || !aiSlotHasDraftOrWork(src) {
		return false
	}
	return state.aiDockTargetHasWork(dst)
}

// aiDockWouldDiscardWorkspace reports whether same-window docking of workspace
// src into dst would discard either tab's AI draft, attachments, edits, active
// work, or conversation.
func (state *State) aiDockWouldDiscardWorkspace(dst, src layoutcore.WorkspaceID) bool {
	if dst == 0 || src == 0 || dst == src {
		return false
	}
	return state.aiDockWouldDiscard(dst, state.aiWorkspaceSlotSnapshot(src))
}

func (state *State) aiDockBlockedStatus() string {
	return state.noteText(
		"Cannot dock tabs while both have AI drafts or conversations.",
		"两个标签页都有 AI 草稿或对话，无法合并为分屏。",
		"Нельзя объединить вкладки, пока в обеих есть черновики или диалоги ИИ.",
	)
}

// aiDetachSlotForWorkspace extracts and clears workspace id's conversation slot
// so a torn-off or cross-window-dragged tab carries its draft, attachments, and
// conversation state into the destination window (or back on rollback).
func (state *State) aiDetachSlotForWorkspace(id layoutcore.WorkspaceID) *aiConversationSlot {
	if id == 0 {
		return nil
	}
	if state.ai.activeSlot == id {
		state.settleAIHistory()
	} else if _, ok := state.ai.slots[id]; ok {
		state.withBackgroundAISlot(id, func() {
			state.settleAIHistory()
		})
	}
	var slot *aiConversationSlot
	if state.ai.activeSlot == id {
		slot = state.captureAISlot(true)
		state.restoreAISlotFields(nil)
		state.aiResetPanelForSlotSwitch()
	} else if parked, ok := state.ai.slots[id]; ok {
		delete(state.ai.slots, id)
		slot = parked
	}
	if slot == nil {
		return nil
	}
	// Window-local runtime handles cannot cross windows; drop them cleanly.
	if slot.routePending != nil && slot.routePending.reply != nil {
		slot.routePending.reply <- routeReply{}
	}
	slot.routePending = nil
	slot.routeRetry = nil
	slot.routeUnbound = nil
	slot.pendingRun = nil
	for _, approval := range slot.approvals {
		if approval.reply != nil {
			approval.reply <- aiAnswer{}
		}
	}
	slot.approvals = nil
	slot.uid = 0
	slot.run = nil
	slot.historyWrite = nil
	slot.attaching = 0
	slot.newAfterRun = false
	slot.confirm = text.Editor{}
	slot.input.OnDeleteAtEdge = nil
	if aiSlotEmpty(slot) {
		return nil
	}
	return slot
}

// aiRemapSlotForAttach returns a transfer-safe copy of src with its session
// targets remapped to this window's newly assigned session IDs.
func (state *State) aiRemapSlotForAttach(src *aiConversationSlot, renamed map[layoutcore.SessionID]layoutcore.SessionID) *aiConversationSlot {
	if src == nil {
		return nil
	}
	dst := *src
	dst.uid = 0
	dst.run = nil
	dst.historyWrite = nil
	dst.pendingRun = nil
	dst.approvals = nil
	dst.newAfterRun = false
	dst.attaching = 0
	dst.routePending = nil
	dst.routeRetry = nil
	dst.routeUnbound = nil
	dst.confirm = text.Editor{}
	dst.input.OnDeleteAtEdge = nil
	dst.items = slices.Clone(src.items)
	dst.history = slices.Clone(src.history)
	dst.historyStored = slices.Clone(src.historyStored)
	dst.attachments = slices.Clone(src.attachments)
	dst.editAttachments = slices.Clone(src.editAttachments)
	dst.noteMentions = slices.Clone(src.noteMentions)
	dst.requestNoteReferences = slices.Clone(src.requestNoteReferences)
	if src.autoUpTo != nil {
		level := *src.autoUpTo
		dst.autoUpTo = &level
	}
	dst.routeSession.Switches = slices.Clone(src.routeSession.Switches)

	remapInfo := func(info gate.SessionInfo) (gate.SessionInfo, bool) {
		if info.ID == "" {
			return gate.SessionInfo{}, false
		}
		oldID, err := strconv.ParseUint(info.ID, 10, 32)
		if err != nil {
			return gate.SessionInfo{}, false
		}
		newID, ok := renamed[layoutcore.SessionID(oldID)]
		if !ok {
			return gate.SessionInfo{}, false
		}
		session, exists := state.sessionByIDPointer(uint32(newID))
		if !exists {
			return gate.SessionInfo{}, false
		}
		return state.aiSessionInfo(session), true
	}

	if dst.targetSet {
		remappedTarget, hasTarget := remapInfo(src.target)
		var remappedExtras []gate.SessionInfo
		for _, extra := range src.extras {
			if mapped, ok := remapInfo(extra); ok {
				remappedExtras = append(remappedExtras, mapped)
			}
		}
		if hasTarget {
			dst.target = remappedTarget
			dst.extras = remappedExtras
		} else if len(remappedExtras) > 0 {
			dst.target = remappedExtras[0]
			dst.extras = remappedExtras[1:]
		} else {
			dst.target = gate.SessionInfo{}
			dst.extras = nil
		}
	} else {
		dst.target = gate.SessionInfo{}
		dst.extras = nil
	}
	return &dst
}

// aiAttachSlotForWorkspace installs a moved tab's conversation slot into
// workspace id (or adopts it into shared slot 0 when this window is in shared
// mode and slot 0 is empty). When docking into an existing workspace, an
// existing non-empty conversation on the destination is preserved.
func (state *State) aiAttachSlotForWorkspace(id layoutcore.WorkspaceID, src *aiConversationSlot, renamed map[layoutcore.SessionID]layoutcore.SessionID, docking bool) {
	if src == nil || id == 0 {
		return
	}
	moved := state.aiRemapSlotForAttach(src, renamed)
	if aiSlotEmpty(moved) {
		return
	}
	// Coordinate single-live-owner across windows sharing this AI store so
	// moving a tab with an older snapshot cannot replace a newer, busy, or
	// editing conversation owner and later truncate newer turns.
	if moved.conv != 0 {
		state.settleGroupAIHistory()
		owners := state.aiConversationOwnersInGroup(moved.conv)
		if len(owners) > 0 {
			keepExisting := false
			for _, owner := range owners {
				slot := owner.window.aiOwnerSlotSnapshot(owner.slotID)
				if aiSlotRunBusy(slot) || aiSlotEditing(slot) || !aiSlotHistoryNewer(moved, slot) {
					keepExisting = true
					break
				}
			}
			if keepExisting {
				aiDetachDuplicateConversation(moved)
			} else {
				for _, owner := range owners {
					owner.window.aiReleaseSlotConversation(owner.slotID, moved.conv)
				}
			}
		}
	}
	if aiSlotEmpty(moved) {
		return
	}
	if docking {
		if !state.ai.settings.followTab && state.ai.activeSlot == 0 {
			if aiShouldAdoptDockedSlot(state.captureAISlot(false), moved) && !aiSlotHasDraftOrWork(state.ai.slots[id]) {
				state.restoreAISlotFields(moved)
				state.aiResetPanelForSlotSwitch()
				state.aiSyncModel()
			}
			return
		}
		if state.ai.activeSlot == id {
			if aiShouldAdoptDockedSlot(state.captureAISlot(false), moved) {
				state.restoreAISlotFields(moved)
				state.aiResetPanelForSlotSwitch()
				state.aiSyncModel()
			}
			return
		}
		if aiShouldAdoptDockedSlot(state.ai.slots[id], moved) {
			if state.ai.slots == nil {
				state.ai.slots = make(map[layoutcore.WorkspaceID]*aiConversationSlot)
			}
			state.ai.slots[id] = moved
		}
		return
	}
	if !state.ai.settings.followTab && state.ai.activeSlot == 0 && aiSlotEmpty(state.captureAISlot(false)) {
		state.restoreAISlotFields(moved)
		state.aiResetPanelForSlotSwitch()
		state.aiSyncModel()
		return
	}
	if state.ai.slots == nil {
		state.ai.slots = make(map[layoutcore.WorkspaceID]*aiConversationSlot)
	}
	state.ai.slots[id] = moved
}

// aiMergeDockedWorkspace moves src's idle conversation slot onto dst when dst
// has no draft or conversation of its own during a same-window tab dock, and
// drops src's idle slot otherwise.
func (state *State) aiMergeDockedWorkspace(dst, src layoutcore.WorkspaceID) {
	if dst == 0 || src == 0 || dst == src {
		return
	}
	srcSlot, ok := state.ai.slots[src]
	if !ok {
		return
	}
	if srcSlot.run != nil || srcSlot.attaching > 0 || srcSlot.pendingRun != nil || len(srcSlot.approvals) > 0 {
		return
	}
	if !state.ai.settings.followTab && state.ai.activeSlot == 0 {
		if aiShouldAdoptDockedSlot(state.captureAISlot(false), srcSlot) && !aiSlotHasDraftOrWork(state.ai.slots[dst]) {
			delete(state.ai.slots, src)
			state.restoreAISlotFields(srcSlot)
			state.aiResetPanelForSlotSwitch()
			state.aiSyncModel()
			return
		}
	} else if state.ai.activeSlot == dst {
		if aiShouldAdoptDockedSlot(state.captureAISlot(false), srcSlot) {
			delete(state.ai.slots, src)
			state.restoreAISlotFields(srcSlot)
			state.aiResetPanelForSlotSwitch()
			state.aiSyncModel()
			return
		}
	} else if aiShouldAdoptDockedSlot(state.ai.slots[dst], srcSlot) {
		delete(state.ai.slots, src)
		state.ai.slots[dst] = srcSlot
		return
	}
	state.aiForgetClosedWorkspace(src)
}
