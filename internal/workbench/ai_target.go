package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/style"
	"motty/internal/ai/gate"
	"motty/internal/ai/llm"
	layoutcore "motty/internal/workspace"
)

func (state *State) aiWatchTarget(ctx context.Context, run *aiRun, done <-chan struct{}) {
	select {
	case <-ctx.Done():
		return
	case <-done:
		state.aiPost(func(s *State) {
			s.withAIRunSlot(run, func() {
				if s.ai.run == run {
					s.ai.notice = s.messages.AIPanel.TargetUnavailable
					s.aiCancelRun(run)
				}
			})
		})
	}
}

var (
	hitAITarget        = tree.ID(aiPanelHits, "ai-target")
	hitAITargetDismiss = tree.ID(aiPanelHits, "ai-target-dismiss")
	hitAITargets       = tree.Sub(aiPanelHits, tree.Name("ai-targets"))
	// hitAITargetTabs rows select every terminal of one split tab.
	hitAITargetTabs = tree.Sub(aiPanelHits, tree.Name("ai-target-tabs"))
)

// The target limit includes the default connection, selections and @mentions.
// Keep the old seven-connection default; cap an explicit choice at 64 so one
// question's context and tool bindings stay bounded.
const (
	defaultAITargetLimit = 7
	aiTargetsMin         = 1
	aiTargetsMax         = 64
)

func (state *State) aiTargetLimit() int {
	limit := state.ai.settings.maxTargets
	if limit < aiTargetsMin || limit > aiTargetsMax {
		return defaultAITargetLimit
	}
	return limit
}

func aiSessionInfo(session *Session) gate.SessionInfo {
	info := gate.SessionInfo{ID: sessionHandle(session.ID), Title: session.Title, Address: session.Address}
	if protocol := desktopProtocol(session); protocol != "" {
		// A remote desktop is ready while its picture is live; the desktop
		// tools work it, and it has no shell for the others.
		info.Desktop, info.Ready = protocol, session.desk != nil && !session.desk.ended
		return info
	}
	info.Ready = session.term != nil && session.term.shell != nil && session.term.live && !session.term.ended
	return info
}

// desktopProtocol names the protocol of a remote desktop session, "" for any
// other.
func desktopProtocol(session *Session) string {
	switch {
	case session.desk != nil && session.desk.session != nil:
		return session.desk.session.Info().Protocol
	case session.host.Protocol == protocolVNC:
		return "VNC"
	case session.host.Protocol == protocolRDP:
		return "RDP"
	case session.host.Protocol == protocolSPICE:
		return "SPICE"
	}
	return ""
}

// Resolve identity through the current catalog, never a session alias or address.
// The request backend captures this result so it remains fixed for that run.
func (state *State) aiSessionInfo(session *Session) gate.SessionInfo {
	info := aiSessionInfo(session)
	id := session.savedCatalogID()
	if id == "" || session.isLocal() {
		return info
	}
	for _, host := range state.hosts {
		if host.CatalogID == id {
			info.HostID, info.HostName, info.HostGroup = id, host.Label, strings.TrimSpace(host.Group)
			break
		}
	}
	return info
}

// Until the first send/explicit choice only the visible terminal is a default.
// A home/settings page never silently falls back to a background connection.
func (state *State) aiTarget() gate.SessionInfo {
	if state.ai.targetSet {
		if state.ai.target.ID != "" {
			if session, err := state.aiSession(state.ai.target.ID); err == nil {
				return state.aiSessionInfo(session)
			}
		}
		return state.ai.target
	}
	if state.ai.inBackgroundSlot {
		if id := state.workspaceActiveSessionID(state.ai.activeSlot); id != 0 {
			if session, ok := state.sessionByIDPointer(id); ok && session.term != nil {
				return state.aiSessionInfo(session)
			}
		}
		return gate.SessionInfo{}
	}
	if state.activeSection == sectionTerminal {
		if session, ok := state.sessionByIDPointer(state.activeSessionID); ok && session.term != nil {
			return state.aiSessionInfo(session)
		}
	}
	return gate.SessionInfo{}
}

// aiPersistentTarget is the assistant's target outside any temporary
// detached-window context swap. Actions invoked from a detached panel window
// (whose withDetachedContext temporarily substitutes activeSection and
// activeSessionID) resolve against this target so @mentions match what sending
// from the assistant composer will actually see once the swap unwinds.
func (state *State) aiPersistentTarget() gate.SessionInfo {
	if state.ai.targetSet {
		return state.aiTarget()
	}
	activeSection := state.activeSection
	sessionID := state.activeSessionID
	if state.moduleWindows.detachedInput {
		activeSection = state.moduleWindows.detachedMainSection
		sessionID = state.moduleWindows.detachedMainSession
	}
	if activeSection == sectionTerminal {
		if session, ok := state.sessionByIDPointer(sessionID); ok && session.term != nil {
			return state.aiSessionInfo(session)
		}
	}
	return gate.SessionInfo{}
}

func (state *State) aiTargetSession() (*Session, error) {
	target := state.aiTarget()
	if target.ID == "" {
		return nil, errNoSession
	}
	return state.aiSession(target.ID)
}

func (state *State) aiTargetLabel(target gate.SessionInfo) string {
	if target.ID == "" {
		return state.messages.AIPanel.TargetNone
	}
	if target.Address == "" {
		return target.Title
	}
	return target.Title + " · " + target.Address
}

// aiConnectionLabel uses the current tab position for display. The pane
// position distinguishes connections that share a split tab.
func (state *State) aiConnectionLabel(id uint32, title string, visualTabs []layoutcore.WorkspaceInfo) string {
	return numberedAITarget(state.aiConnectionNumber(id, visualTabs), title)
}

func (state *State) aiConnectionNumber(id uint32, visualTabs []layoutcore.WorkspaceInfo) string {
	workspace, pane, ok := state.deck.PaneForSession(layoutcore.SessionID(id))
	if !ok {
		return ""
	}
	number := state.workspaceTabNumber(workspace, visualTabs)
	if number != "" {
		var scratch [layoutcore.MaxPanes]layoutcore.Pane
		panes := state.deck.Panes(workspace, scratch[:0])
		for index, candidate := range panes {
			if candidate.ID == pane {
				number = aiPaneNumber(number, index, len(panes))
				break
			}
		}
	}
	return number
}

func (state *State) aiSessionTabNumber(info gate.SessionInfo, visualTabs []layoutcore.WorkspaceInfo) string {
	id, err := strconv.ParseUint(info.ID, 10, 32)
	if err != nil {
		return ""
	}
	return state.aiConnectionNumber(uint32(id), visualTabs)
}

func aiPaneNumber(number string, index, count int) string {
	if number != "" && count > 1 {
		return number + "." + strconv.Itoa(index+1)
	}
	return number
}

func numberedAITarget(number, title string) string {
	if number == "" {
		return title
	}
	if title == "" {
		return number
	}
	return number + ":" + title
}

// aiCallTargetLabel names the connections a tool call operates on when they are
// not just this request's default. The tool card shows the label, so a call
// that the risk policy runs without asking on another connection still says
// where it ran. An explicit default is not repeated, and a call that only
// reaches the default has no label.
func (state *State) aiCallTargetLabel(call llm.ToolCall, run *aiRun) string {
	var args struct {
		Session  string   `json:"session"`
		Sessions []string `json:"sessions"`
	}
	if json.Unmarshal([]byte(call.Arguments), &args) != nil {
		return ""
	}
	handles := args.Sessions
	if args.Session != "" {
		handles = append([]string{args.Session}, handles...)
	}
	routing := gate.Gate{Target: &run.target, References: run.references, TabNumberRouting: true}
	cross := false
	labels := make([]string, 0, len(handles))
	for _, handle := range handles {
		if handle == "" {
			continue // an omitted session is the default, which the card does not repeat
		}
		id, err := routing.ResolveSession(handle)
		if err != nil {
			return ""
		}
		cross = cross || id != run.target.ID
		label, ok := state.aiCallHandleLabel(id, run)
		if !ok {
			// The gate refuses a connection this request never named; the card
			// does not pretend it is one of them.
			return ""
		}
		labels = append(labels, label)
	}
	if !cross {
		return ""
	}
	return strings.Join(labels, "; ")
}

// aiForgetClosedSession updates the picker only. An in-flight request keeps
// its original bindings, and a reopened connection must be selected anew.
func (state *State) aiForgetClosedSession(id uint32) {
	ai := &state.ai
	handle := sessionHandle(id)
	defer state.aiForgetClosedSessionInSlots(handle)
	ai.extras = slices.DeleteFunc(ai.extras, func(info gate.SessionInfo) bool { return info.ID == handle })
	if ai.target.ID != handle {
		return
	}
	ai.target = gate.SessionInfo{}
	if extras := state.aiExtraTargets(); len(extras) > 0 {
		ai.target, ai.extras = extras[0], extras[1:]
	}
}

// aiCallHandleLabel resolves one handle of a call in flight to the connection
// it names. The gate has limited it to the default and the references; a
// handle outside both is not a connection this request may act on.
func (state *State) aiCallHandleLabel(handle string, run *aiRun) (string, bool) {
	if handle == run.target.ID {
		return state.aiTargetLabel(run.target), true
	}
	for _, reference := range run.references {
		if reference.ID == handle {
			return state.aiTargetLabel(reference), true
		}
	}
	return "", false
}

// aiConversationTargetLabel names the connections a question was about: the
// default first, then the others the user ticked.
func (state *State) aiConversationTargetLabel(target gate.SessionInfo, extras ...gate.SessionInfo) string {
	if target.ID == "" {
		return state.messages.AIPanel.TargetNone
	}
	label := target.Title
	for _, extra := range extras {
		label += ", " + extra.Title
	}
	return label
}

// aiExtraTargets are the connections ticked besides the default that are still
// open, with their current names. A closed one drops out instead of lingering as
// a stale entry that could never be reached.
func (state *State) aiExtraTargets() []gate.SessionInfo {
	if len(state.ai.extras) == 0 {
		return nil
	}
	primary := state.aiTarget().ID
	limit := state.aiTargetLimit()
	if primary != "" {
		limit--
	}
	var live []gate.SessionInfo
	for _, extra := range state.ai.extras {
		if len(live) >= limit {
			break
		}
		if extra.ID == primary {
			continue
		}
		if session, err := state.aiSession(extra.ID); err == nil && session.term != nil {
			live = append(live, state.aiSessionInfo(session))
		}
	}
	return live
}

// aiExtraCount is len(aiExtraTargets()) without building the list, for painting.
func (state *State) aiExtraCount() int {
	count := 0
	primary := state.aiTarget().ID
	limit := state.aiTargetLimit()
	if primary != "" {
		limit--
	}
	for _, extra := range state.ai.extras {
		if count >= limit {
			break
		}
		if extra.ID == primary {
			continue
		}
		if session, err := state.aiSession(extra.ID); err == nil && session.term != nil {
			count++
		}
	}
	return count
}

// aiSelectedIDs is the ticked connections as session IDs, default first.
func (state *State) aiSelectedIDs() []uint32 {
	var ids []uint32
	add := func(info gate.SessionInfo) {
		if id, err := strconv.ParseUint(info.ID, 10, 32); err == nil {
			ids = append(ids, uint32(id))
		}
	}
	if target := state.aiTarget(); target.ID != "" {
		add(target)
	}
	for _, extra := range state.aiExtraTargets() {
		add(extra)
	}
	return ids
}

// aiSetSelected makes ids the ticked connections; the first becomes the default.
// Sessions that are gone are skipped.
func (state *State) aiSetSelected(ids []uint32) {
	state.dropEscalationApprovals()
	state.ai.target, state.ai.extras = gate.SessionInfo{}, nil
	for _, id := range ids {
		session, ok := state.sessionByIDPointer(id)
		if !ok || session.term == nil {
			continue
		}
		if state.ai.target.ID == "" {
			state.ai.target = state.aiSessionInfo(session)
		} else {
			if len(state.ai.extras)+1 >= state.aiTargetLimit() {
				break
			}
			state.ai.extras = append(state.ai.extras, state.aiSessionInfo(session))
		}
	}
	state.ai.targetSet = true
	state.ai.notice = ""
}

// A separator belongs to the first question sent to a target, not
// to every bubble or to temporary choices made before sending. User-message
// metadata reconstructs these boundaries when history is opened again.
func (state *State) aiAppendQuestion(question, key, label string) {
	changed := key != ""
	for index := len(state.ai.items) - 1; index >= 0; index-- {
		previous := &state.ai.items[index]
		if previous.kind != aiUser {
			continue
		}
		changed = previous.targetKey != key || previous.targetLabel != label
		break
	}
	if changed && label != "" {
		state.ai.appendItem(aiItem{kind: aiTargetChange, text: label})
	}
	state.ai.appendItem(aiItem{kind: aiUser, text: question, targetKey: key, targetLabel: label})
}

// aiRequestReferences are the connections besides the default that a question
// brings along: the ones ticked in the selector, then those it @mentions.
func (state *State) aiRequestReferences(question string) []gate.SessionInfo {
	var scratch [8]mentionName
	references := state.aiExtraTargets()
	primary := state.aiTarget().ID
	limit := state.aiTargetLimit()
	if primary != "" {
		limit--
	}
	for _, id := range findMentions(question, state.mentionNames(scratch[:0])) {
		if len(references) >= limit {
			break
		}
		session, ok := state.sessionByIDPointer(id)
		if !ok || session.term == nil {
			continue
		}
		info := state.aiSessionInfo(session)
		if info.ID != primary && !slices.ContainsFunc(references, func(have gate.SessionInfo) bool { return have.ID == info.ID }) {
			references = append(references, info)
		}
	}
	return references
}

func (state *State) aiTargetBackend(target gate.SessionInfo, references ...gate.SessionInfo) (*aiBackend, error) {
	backend := &aiBackend{state: state, scoped: true, defaultID: target.ID}
	bind := func(info gate.SessionInfo) error {
		session, err := state.aiSession(info.ID)
		if err != nil {
			return err
		}
		if !aiSessionInfo(session).Ready {
			return errNoShell
		}
		binding := aiSessionBinding{info: info, terminal: session.term}
		if session.desk != nil {
			binding.terminal, binding.desk, binding.done = nil, session.desk, session.desk.session.Done()
		} else {
			binding.done = session.term.shell.Done()
		}
		select {
		case <-binding.done:
			return errNoShell
		default:
		}
		backend.bindings = append(backend.bindings, binding)
		if info.ID == target.ID {
			backend.defaultDone = binding.done
		}
		_, err = backend.session(info.ID)
		return err
	}
	var defaultErr error
	if target.ID != "" {
		defaultErr = bind(target)
	}
	for _, reference := range references {
		if reference.ID == "" || reference.ID == target.ID {
			continue
		}
		// A disconnected reference can still supply its text snapshot, but a
		// later reconnect must never add a fresh transport to this request.
		_ = bind(reference)
	}
	if defaultErr != nil && len(backend.bindings) == 0 {
		return nil, defaultErr
	}
	return backend, nil
}

// Runs on the window thread immediately before resolving a real operation.
func (backend *aiBackend) session(handle string) (*Session, error) {
	if !backend.scoped {
		return backend.state.aiSession(handle)
	}
	if handle == "" {
		handle = backend.defaultID
	}
	for _, binding := range backend.bindings {
		if binding.info.ID != handle {
			continue
		}
		session, err := backend.state.aiSession(handle)
		if err != nil {
			return nil, err
		}
		changed := !aiSessionInfo(session).Ready
		if binding.desk != nil {
			changed = changed || session.desk != binding.desk
		} else {
			changed = changed || session.term != binding.terminal || session.term.shell.Done() != binding.done
		}
		if changed {
			return nil, errors.New("target connection changed or disconnected; send a new request after reconnecting")
		}
		select {
		case <-binding.done:
			return nil, errors.New("target connection ended; send a new request after reconnecting")
		default:
			return session, nil
		}
	}
	return nil, errNoSession
}

// aiTabTerminals are the open terminals of a workspace tab.
func (state *State) aiTabTerminals(workspace layoutcore.WorkspaceID) []uint32 {
	var panes [8]layoutcore.Pane
	var ids []uint32
	for _, pane := range state.deck.Panes(workspace, panes[:0]) {
		if session, ok := state.sessionByIDPointer(uint32(pane.SessionID)); ok && session.term != nil && desktopProtocol(session) == "" && aiSessionInfo(session).Ready {
			ids = append(ids, session.ID)
		}
	}
	return ids
}

func (state *State) aiTargetOptions() []components.SelectItem {
	m := state.messages.AIPanel
	selected := state.aiSelectedIDs()
	visualTabs := state.visualWorkspaceTabs()
	options := []components.SelectItem{{ID: hitAITargets.At(0), Label: m.TargetNone, Selected: len(selected) == 0, Icon: lucideIcons[iconTerminal]}}
	appendConnection := func(session *Session, number string) {
		if session.term == nil {
			return
		}
		info := aiSessionInfo(session)
		status := m.TargetConnected
		if !info.Ready {
			status = m.TargetDisconnected
		}
		options = append(options, components.SelectItem{ID: hitAITargets.At(int(session.ID)),
			Label: numberedAITarget(number, info.Title), Hint: state.aiTargetLabel(info) + " · " + status, Disabled: !info.Ready,
			Selected: slices.Contains(selected, session.ID),
			Icon:     state.hostIconArt(session.host.Icon, session.host.System, session.host.Protocol)})
	}
	var scratch [layoutcore.MaxPanes]layoutcore.Pane
	for _, tab := range visualTabs {
		number := state.workspaceTabNumber(tab.ID, visualTabs)
		if ids := state.aiTabTerminals(tab.ID); len(ids) > 1 {
			all := true
			for _, id := range ids {
				all = all && slices.Contains(selected, id)
			}
			label := fmt.Sprintf(m.TargetGroupFmt, state.tabLabel(tab), len(ids))
			options = append(options, components.SelectItem{ID: hitAITargetTabs.At(int(tab.ID)),
				Label: numberedAITarget(number, label), Selected: all, Icon: lucideIcons[iconTerminal]})
		}
		panes := state.deck.Panes(tab.ID, scratch[:0])
		for index, pane := range panes {
			if session, ok := state.sessionByIDPointer(uint32(pane.SessionID)); ok {
				appendConnection(session, aiPaneNumber(number, index, len(panes)))
			}
		}
	}
	// A session without a tab can still be selected after the numbered tabs.
	for index := range state.sessions {
		session := &state.sessions[index]
		if _, _, ok := state.deck.PaneForSession(layoutcore.SessionID(session.ID)); !ok {
			appendConnection(session, "")
		}
	}
	return options
}

// aiChooseTarget handles a click in the open target list: a connection or a
// whole tab is ticked or unticked and the list stays open for the next one. The
// first ticked connection is the default; unticking it promotes the next.
func (state *State) aiChooseTarget(id gfx.ID) bool {
	if state.ai.run != nil {
		return false
	}
	if _, ok := id.In(hitAITargets); ok {
		if index, _ := id.In(hitAITargets); index == 0 {
			state.aiSetSelected(nil)
			state.ai.panel.targetOpen = false
			return true
		}
	}
	ids, ok := state.aiTargetRowSessions(id)
	if !ok {
		return false
	}
	selected := state.aiSelectedIDs()
	all := true
	for _, id := range ids {
		all = all && slices.Contains(selected, id)
	}
	if all {
		selected = slices.DeleteFunc(selected, func(have uint32) bool { return slices.Contains(ids, have) })
		state.aiSetSelected(selected)
		return true
	}
	for _, id := range ids {
		if slices.Contains(selected, id) {
			continue
		}
		if len(selected) >= state.aiTargetLimit() {
			state.aiSetSelected(selected)
			state.ai.notice = fmt.Sprintf(state.messages.AIPanel.TargetLimitFmt, state.aiTargetLimit())
			return true
		}
		selected = append(selected, id)
	}
	state.aiSetSelected(selected)
	return true
}

// aiChooseOnlyTarget is what typing a name on the closed selector does: that
// connection or tab becomes the whole selection.
func (state *State) aiChooseOnlyTarget(id gfx.ID) bool {
	if state.ai.run != nil {
		return false
	}
	if index, ok := id.In(hitAITargets); ok && index == 0 {
		return state.aiChooseTarget(id)
	}
	ids, ok := state.aiTargetRowSessions(id)
	if !ok {
		return false
	}
	state.aiSetSelected(ids[:min(len(ids), state.aiTargetLimit())])
	state.ai.panel.targetOpen = false
	return true
}

// aiTargetRowSessions are the ready sessions a list row stands for.
func (state *State) aiTargetRowSessions(id gfx.ID) ([]uint32, bool) {
	if index, ok := id.In(hitAITargets); ok {
		session, exists := state.sessionByIDPointer(uint32(index))
		if !exists || !aiSessionInfo(session).Ready {
			return nil, false
		}
		return []uint32{session.ID}, true
	}
	if index, ok := id.In(hitAITargetTabs); ok {
		ids := state.aiTabTerminals(layoutcore.WorkspaceID(index))
		return ids, len(ids) > 0
	}
	return nil, false
}

// Keep the numeric disambiguator visible even when a long tab title is elided.
func (panel *aiPanel) targetCaption(canvas *gfx.Canvas, title string, size, width float32) string {
	if panel.targetTitle == title && panel.targetWidth == width && panel.targetFontSize == size {
		return panel.targetValue
	}
	original, value := title, title
	if canvas.TextWidthWeight(title, size, gfx.WeightRegular) > width {
		suffix := ""
		if at := strings.LastIndexByte(title, '-'); at >= 0 {
			if number, err := strconv.Atoi(title[at+1:]); err == nil && number >= 2 {
				suffix, title = title[at:], title[:at]
			}
		}
		value = elide(canvas, title, size, gfx.WeightRegular, max(width-canvas.TextWidthWeight(suffix, size, gfx.WeightRegular), 0)) + suffix
	}
	panel.targetTitle, panel.targetWidth, panel.targetFontSize, panel.targetValue = original, width, size, value
	return value
}

// aiTargetListWidth is the open list's width: as wide as its longest row needs
// (item inset, icon, label and the tick), never beyond 320 or below the select's
// own minimum.
func aiTargetListWidth(canvas *gfx.Canvas, options []components.SelectItem, size float32) float32 {
	const chrome, minimum, maximum = 8 + 24 + 40 + 8, 176, 320 // inset, icon and gap, tick column, popup padding
	widest := float32(0)
	for _, option := range options {
		widest = max(widest, canvas.TextWidthWeight(option.Label, size, gfx.WeightRegular))
	}
	return min(max(widest+chrome, minimum), maximum)
}

// aiTargetSelectFrame is the window whose canvas paints the target selector.
// window is the full window rect for popup placement and dismissal, area is
// where an open list may be placed, and drawer says the assistant is a modal
// drawer in the main window whose popup sits above the drawer layer in the
// dialog focus scope.
type aiTargetSelectFrame struct {
	window gfx.Rect
	area   gfx.Rect
	drawer bool
}

func (state *State) paintAITargetSelect(canvas *gfx.Canvas, frame aiTargetSelectFrame, popups *popupMenus) {
	panel, m := &state.ai.panel, state.messages.AIPanel
	bounds := panel.targetBounds
	if !state.aiPanelVisible() || bounds.Width <= 0 || state.modalBlocksPanel() {
		panel.targetOpen = false
		return
	}
	if state.ai.run != nil {
		panel.targetOpen = false
	}
	target := state.aiTarget()
	value, hint := m.TargetChoose, m.TargetHint
	var suffix string // how many more connections are ticked, such as " +2"
	var moreWidth float32
	icon := lucideIcons[iconTerminal]
	if target.ID != "" {
		status := m.TargetConnected
		session, err := state.aiTargetSession()
		value = target.Title
		if err == nil {
			icon = state.hostIconArt(session.host.Icon, session.host.System, session.host.Protocol)
			value = state.aiConnectionLabel(session.ID, target.Title, state.visualWorkspaceTabs())
		}
		if err != nil || !aiSessionInfo(session).Ready {
			status = m.TargetDisconnected
		} else if state.ai.run != nil {
			status = m.TargetLocked
		}
		hint = state.aiTargetLabel(target) + " · " + status
		if more := state.aiExtraCount(); more > 0 {
			more := " +" + strconv.Itoa(more)
			moreWidth = canvas.TextWidthWeight(more, metrics.FontSizeS, gfx.WeightRegular)
			suffix = more
			hint = state.aiConversationTargetLabel(target, state.aiExtraTargets()...) + " · " + status
		}
		hint += "\n" + m.TargetHint
	}
	left, right := style.SelectContentInsets(metrics)
	targetChromeWidth := left + right + components.SelectIconSpan
	// The selector sits in the composer among pills that are one type step below
	// the message text, so it is the select's chip step rather than a field.
	size := metrics.FontSizeS
	needed := canvas.TextWidthWeight(value, size, gfx.WeightRegular) + moreWidth + targetChromeWidth
	if needed > bounds.Width {
		value = panel.targetCaption(canvas, value, size, bounds.Width-targetChromeWidth-moreWidth)
	}
	bounds.Width = min(bounds.Width, max(108, needed))
	value += suffix
	panel.targetBounds = bounds
	var options []components.SelectItem
	if panel.targetOpen {
		options = state.aiTargetOptions()
	}
	// The list opens below the selector, or above it with more room there, and
	// is shortened to that room: the theme's popup rule, inside the window under
	// its title bar.
	content, _ := components.PlaceOverlay(bounds, gfx.Size{
		Width: aiTargetListWidth(canvas, options, state.Theme().Metrics.FontSizeM), Height: float32(8 + len(options)*32),
	}, frame.area, components.OverlayPlacement{Side: components.OverlayBottom, Align: components.OverlayAlignStart, SideOffset: 4, Margin: 8, Fit: true})
	// A narrow panel is a modal drawer. Its trigger must remain in that focus
	// scope even though the menu is painted outside the body's clip. The trigger
	// belongs to the drawer's layer, below dialogs and overlay menus, so an open
	// menu above it does not have the trigger's text show through.
	//
	// Its own list still has to cover the drawer, which paints before the modal
	// pass: the list stays on dialogLayer+1, between the drawer's text and a
	// dialog. Lowering it to drawerLayer to fix the bleed would move the problem
	// to the list instead of solving it.
	layer := popupLayer
	if frame.drawer {
		layer = dialogLayer + 1
		canvas.PushFocusScope(dialogScope)
		defer canvas.PopFocusScope()
		canvas.PushLayer(drawerLayer)
		defer canvas.PopLayer()
	}
	theme := state.Theme()
	theme.Input = withAlpha(state.pal.muted, 0.5)
	control := components.BeginSelect(canvas, theme, bounds, components.SelectOptions{
		TriggerID: hitAITarget, Label: m.Target, Value: value, Hint: hint, Open: panel.targetOpen,
		Size: components.SelectSizeXSmall, Icon: icon,
		Disabled: state.ai.run != nil, Content: content, Layer: layer,
		DismissID: hitAITargetDismiss, Scope: hitAITarget, Viewport: frame.window, Scroll: popups.selectScroll(panel.targetOpen, hitAITargetDismiss),
	})
	defer control.End()
	if panel.targetOpen {
		popups.placed(control.ContentBounds())
	}
	for _, option := range options {
		control.AddItem(option)
	}
}
