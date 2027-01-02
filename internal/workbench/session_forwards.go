package workbench

import (
	"fmt"
	"slices"
	"sync"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	"motty/internal/sshconn"
)

var sessionForwardPanelHits = tree.Feature("session-forward-panel")

// Session owns these rules, so moving a live terminal to another window
// carries its listeners and its pending remote starts along with the connection.
type sessionForwards struct {
	open   bool
	nextID uint32
	rules  []forwardRecord
	aux    *auxConnection
}

func (panel *sessionForwards) rule(id uint32) *forwardRecord {
	for i := range panel.rules {
		if panel.rules[i].ID == id {
			return &panel.rules[i]
		}
	}
	return nil
}

func (state *State) toggleSessionForwardPanel(session *Session) {
	if session == nil || !state.sessionForwardable(session) {
		return
	}
	if session.forwards == nil {
		session.forwards = &sessionForwards{nextID: 1}
	}
	session.forwards.open = !session.forwards.open
	if session.forwards.open {
		state.pendingFocus = tree.ID(sessionForwardPanelScope(session), "add")
	} else {
		state.returnKeyboardToTerminal()
	}
	state.fitTerminals()
}

func sessionForwardConnected(session *Session) bool {
	return session != nil && session.hasServer() && session.conn != nil && session.phase == sshconn.PhaseConnected
}

func (state *State) openSessionForwardDialog(sessionID, ruleID uint32) {
	session, ok := state.sessionByIDPointer(sessionID)
	if !ok || !state.sessionForwardable(session) || session.forwards == nil || state.modal != modalNone {
		return
	}
	if ruleID == 0 {
		state.forwardEditor.reset(0)
	} else {
		forward := session.forwards.rule(ruleID)
		if forward == nil {
			return
		}
		state.forwardEditor.load(*forward, 0)
	}
	state.forwardEditor.sessionID = sessionID
	state.modalSession = sessionID
	state.forwardDialogError = ""
	state.modal = modalNewForward
}

func (state *State) submitSessionForwardDialog(session *Session) {
	editor, panel := &state.forwardEditor, session.forwards
	if editor.editing {
		forward := panel.rule(editor.forwardID)
		if forward == nil {
			state.forwardDialogError = state.messages.ErrForwardEditMissing
			return
		}
		forward.stop()
		*forward = editor.record(forward.ID, session.host)
		forward.sessionOnly = true
		forward.refresh(state.messages, true)
		state.status = state.messages.ForwardUpdated + forward.Label
	} else {
		forward := editor.record(panel.nextID, session.host)
		panel.nextID++
		forward.sessionOnly = true
		forward.refresh(state.messages, true)
		panel.rules = append(panel.rules, forward)
		state.status = state.messages.ForwardAdded + forward.Label
		if sessionForwardConnected(session) {
			state.startSessionForward(session, &panel.rules[len(panel.rules)-1])
		}
	}
	state.closeForwardDialog()
}

func (state *State) startSessionForward(session *Session, forward *forwardRecord) {
	if !session.usesAuxiliaryConnection() {
		state.startForward(forward, session)
		return
	}
	panel := session.forwards
	if panel.aux != nil && panel.aux.ready {
		state.startForward(forward, &panel.aux.session)
		return
	}
	forward.pending = true
	forward.lastError = ""
	forward.refresh(state.messages, true)
	if panel.aux == nil {
		aux, err := state.dialAuxConnection(session, nil)
		if err != nil {
			forward.stop()
			forward.lastError = state.auxConnErrorText(err)
			forward.refresh(state.messages, true)
			return
		}
		panel.aux = aux
		state.status = fmt.Sprintf(state.messages.ForwardConnectingFmt, session.Title)
	}
}

func (state *State) pumpSessionForwardAux(session *Session) {
	if session == nil || session.forwards == nil || session.forwards.aux == nil {
		return
	}
	panel := session.forwards
	event, err := state.pumpAuxConnection(panel.aux)
	switch event {
	case auxEventConnected:
		for i := range panel.rules {
			forward := &panel.rules[i]
			if forward.pending {
				state.startForward(forward, &panel.aux.session)
			}
		}
		state.releaseSessionForwardAux(session)
	case auxEventFailed:
		message := state.auxConnErrorText(err)
		for i := range panel.rules {
			forward := &panel.rules[i]
			if !forward.pending && !forwardRunnerActive(forward) {
				continue
			}
			forward.stop()
			forward.lastError = message
			forward.refresh(state.messages, true)
		}
		state.stopAuxConnection(&panel.aux)
		state.status = fmt.Sprintf(state.messages.ForwardStartFailedFmt, message)
	}
}

func (state *State) releaseSessionForwardAux(session *Session) {
	if session == nil || session.forwards == nil || session.forwards.aux == nil {
		return
	}
	for i := range session.forwards.rules {
		forward := &session.forwards.rules[i]
		if forward.pending || forwardRunnerActive(forward) {
			return
		}
	}
	state.stopAuxConnection(&session.forwards.aux)
}

func (state *State) toggleSessionForward(sessionID, ruleID uint32) {
	session, ok := state.sessionByIDPointer(sessionID)
	if !ok || session.forwards == nil {
		return
	}
	forward := session.forwards.rule(ruleID)
	if forward == nil {
		return
	}
	if forward.pending || forwardRunnerActive(forward) {
		forward.stop()
		forward.lastError = ""
		forward.refresh(state.messages, true)
		state.releaseSessionForwardAux(session)
		state.status = state.messages.ForwardStoppedStatus + forward.Label
	} else if sessionForwardConnected(session) {
		state.startSessionForward(session, forward)
	}
}

func (state *State) removeSessionForward(sessionID, ruleID uint32) {
	session, ok := state.sessionByIDPointer(sessionID)
	if !ok || session.forwards == nil {
		return
	}
	panel := session.forwards
	for i := range panel.rules {
		if panel.rules[i].ID == ruleID {
			panel.rules[i].stop()
			state.status = state.messages.ForwardRemoved + panel.rules[i].Label
			panel.rules = slices.Delete(panel.rules, i, i+1)
			state.releaseSessionForwardAux(session)
			return
		}
	}
}

func (state *State) stopSessionOnlyForwards(session *Session, disconnected bool) {
	if session.forwards == nil {
		return
	}
	for i := range session.forwards.rules {
		forward := &session.forwards.rules[i]
		if !forward.pending && !forwardRunnerActive(forward) {
			continue
		}
		forward.stop()
		forward.lastError = ""
		if disconnected {
			forward.lastError = state.messages.ForwardConnectionClosed
		}
		forward.refresh(state.messages, true)
	}
	state.stopAuxConnection(&session.forwards.aux)
	if !disconnected {
		session.forwards = nil
		if state.modal == modalNewForward && state.forwardEditor.sessionID == session.ID {
			state.closeForwardDialog()
		}
	}
}

// A remote listen request may complete after its rule or terminal is gone.
// The request owns the result until the panel consumes it or cancels it.
type sessionForwardStart struct {
	mu       sync.Mutex
	canceled bool
	result   *forwardStartResult
}

func (start *sessionForwardStart) deliver(result forwardStartResult) {
	start.mu.Lock()
	canceled := start.canceled
	if !canceled {
		start.result = &result
	}
	start.mu.Unlock()
	if canceled && result.runner != nil {
		result.runner.Close()
	}
}

func (start *sessionForwardStart) take() *forwardStartResult {
	start.mu.Lock()
	result := start.result
	start.result = nil
	start.mu.Unlock()
	return result
}

func (start *sessionForwardStart) cancel() {
	start.mu.Lock()
	start.canceled = true
	result := start.result
	start.result = nil
	start.mu.Unlock()
	if result != nil && result.runner != nil {
		result.runner.CloseAsync()
	}
}

func (state *State) pumpSessionForwards() {
	for i := range state.sessions {
		panel := state.sessions[i].forwards
		if panel == nil {
			continue
		}
		for j := range panel.rules {
			forward := &panel.rules[j]
			if start := forward.sessionStart; start != nil {
				if result := start.take(); result != nil {
					forward.sessionStart = nil
					state.applyForwardStartResult(forward, *result)
				}
			}
			state.refreshRunningForward(forward)
		}
		state.releaseSessionForwardAux(&state.sessions[i])
	}
}

func sessionForwardPanelScope(session *Session) gfx.Scope {
	return tree.Sub(sessionForwardPanelHits, gfx.Index(int(session.paneSlot)))
}

func (state *State) declareSessionForwardPanel(session *Session, height float32) {
	panel := session.forwards
	m, pal := state.messages, state.pal
	scope := sessionForwardPanelScope(session)
	sessionID := session.ID
	ui.Part("session-forwards")
	ui.Column().Height(height).FillWidth().Shrink(0).Clip().Background(pal.surface).Children(func() {
		ui.Divider().Background(pal.line)
		ui.Row().Height(36).Shrink(0).FillWidth().Items(ui.Center).Gap(4).PadX(8).Children(func() {
			ui.Text(m.ForwardSessionTitle).FontSize(metrics.FontSizeM).Weight(gfx.WeightSemibold).Ellipsis().Grow(1).MinWidth(0)
			add := ui.Button(m.ForwardAdd).Icon(lucideIcons[iconPlus]).Small().Shrink(0).
				Hit(tree.ID(scope, "add"), m.ForwardAdd)
			if add.Clicked() {
				ui.After(func() { state.openSessionForwardDialog(sessionID, 0) })
			}
			if ui.Button(m.ForwardSessionClose).Icon(lucideIcons[iconClose]).Ghost().IconOnly().Size(26, 26).Shrink(0).
				Hit(tree.ID(scope, "close"), m.ForwardSessionClose).Tooltip(m.ForwardSessionClose).Clicked() {
				ui.After(func() {
					if current, ok := state.sessionByIDPointer(sessionID); ok {
						state.toggleSessionForwardPanel(current)
					}
				})
			}
		})
		if len(panel.rules) == 0 {
			ui.Text(m.ForwardEmpty).Color(pal.muted).Ellipsis().FillWidth().PadX(10).MarginTop(7)
			return
		}
		ui.Scroll().Grow(1).Basis(0).MinHeight(0).FillWidth().Scrollbars().Children(func() {
			for i := range panel.rules {
				rule := &panel.rules[i]
				ui.KeyInt(int(rule.ID))
				state.declareSessionForwardRow(session, scope, rule)
			}
		})
	})
}

func (state *State) declareSessionForwardRow(session *Session, scope gfx.Scope, rule *forwardRecord) {
	m, pal := state.messages, state.pal
	sessionID, ruleID := session.ID, rule.ID
	active := rule.pending || forwardRunnerActive(rule)
	toggleLabel, toggleIcon := m.ForwardStart, uint8(iconPlay)
	if active {
		toggleLabel, toggleIcon = m.ForwardStop, iconStop
	}
	ui.Row().Height(42).Shrink(0).FillWidth().Items(ui.Center).Gap(4).PadX(8).Children(func() {
		ui.Column().Grow(1).MinWidth(0).Children(func() {
			ui.Text(rule.Label).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Ellipsis()
			detail, color := state.forwardMenuDetail(rule), pal.muted
			if rule.lastError != "" {
				detail, color = rule.detail, pal.danger
			}
			ui.Text(detail).FontSize(metrics.FontSizeS).Color(color).Ellipsis()
		})
		if sessionForwardButton(scope, "toggle", ruleID, toggleLabel, toggleIcon).
			Disabled(!active && !sessionForwardConnected(session)).Clicked() {
			ui.After(func() { state.toggleSessionForward(sessionID, ruleID) })
		}
		if sessionForwardButton(scope, "edit", ruleID, m.ForwardEdit, iconPencil).Clicked() {
			ui.After(func() { state.openSessionForwardDialog(sessionID, ruleID) })
		}
		if sessionForwardButton(scope, "remove", ruleID, m.ForwardRemove, iconTrash).Clicked() {
			ui.After(func() { state.removeSessionForward(sessionID, ruleID) })
		}
	})
}

func sessionForwardButton(scope gfx.Scope, action string, id uint32, label string, icon uint8) ui.Box {
	hit := tree.Sub(scope, tree.Name(action)).At(int(id))
	return ui.Button(label).Icon(lucideIcons[icon]).Ghost().IconOnly().Size(26, 26).
		Shrink(0).Hit(hit, label).Tooltip(label)
}

func sessionForwardPanelHeight(bounds gfx.Rect, chrome terminalChrome, cellHeight float32) float32 {
	if !chrome.forwardPanel {
		return 0
	}
	available := bounds.Height - chrome.top - chrome.bottom - minTerminalRows*cellHeight
	if available < 56 {
		return 0
	}
	return min(available, 164)
}
