package workbench

import (
	"strconv"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/term"
)

// A terminal pane is declared inside the workbench page: the workspace names a
// container per pane, and the pane view puts the bar or find bar above the
// terminal. The terminal is a ui.Control of that page, so its keys, pointer,
// wheel and text arrive through the page's control routing. The scrollbar is a
// part of the control; everything painted with an identity of its own (the find
// bar, the tool rail) keeps the window's dispatch.
//
// The pane containers are named by Part, not keyed: a Part name is the word the
// program gives it, so the identities the page makes can be rebuilt from the
// tree without a paint (the tests that drive a State without painting rely on
// that), while still being one stable name per session in the workbench page.
const terminalControlPart = "terminal"

// The pane's containers: the workspace part holds the visible panes, a pane
// root holds one session's pane, and the control lives under the pane and body
// parts. Parts name them, so a bar appearing or leaving does not move the
// control.
const (
	terminalWorkspacePart = "workspace"
	terminalPanePart      = "pane"
	terminalBodyPart      = "body"
)

// terminalPartScrollbar is the scrollbar's part of the terminal control, and
// terminalPartGhostHint the accept-suggestion badge beside an inline suggestion.
const (
	terminalPartScrollbar = iota
	terminalPartGhostHint
	terminalPartHorizontalScrollbar
)

// terminalPageRoot names one session's pane container in the window's identity
// tree. The session number is unique in the window, so it keeps the panes apart.
func terminalPageRoot(sessionID uint32) string {
	return "terminal-" + strconv.FormatUint(uint64(sessionID), 10)
}

// terminalWorkspaceScope is where the shell page declares the panes.
func terminalWorkspaceScope() gfx.Scope {
	return Tree().Sub(Tree().Feature(shellPageRoot), Tree().Name(terminalWorkspacePart))
}

// terminalPageRootScope is the scope of a session's pane container.
func terminalPageRootScope(sessionID uint32) gfx.Scope {
	return Tree().Sub(terminalWorkspaceScope(), Tree().Name(terminalPageRoot(sessionID)))
}

// terminalPaneScope is the pane container the session's bar and body live in.
func terminalPaneScope(sessionID uint32) gfx.Scope {
	return Tree().Sub(terminalPageRootScope(sessionID), Tree().Name(terminalPanePart))
}

// terminalBodyScope is the scope the terminal control is named in: the pane's
// body column.
func terminalBodyScope(sessionID uint32) gfx.Scope {
	return Tree().Sub(terminalPaneScope(sessionID), Tree().Name(terminalBodyPart))
}

// terminalControlHit is the identity of a pane's terminal control, as the page
// declares it with Part("terminal") in its body. A host that has not painted the
// page can still name the control with it.
func terminalControlHit(sessionID uint32) gfx.ID {
	return terminalBodyScope(sessionID).ID(Tree().Name(terminalControlPart))
}

// terminalControlParts is the scope of the control's parts, the identities its
// Draw declares for its own regions.
func terminalControlParts(sessionID uint32) gfx.Scope {
	return Tree().Sub(terminalBodyScope(sessionID), Tree().Name(terminalControlPart))
}

// pageIdentity makes the control identity and part scope once: painting and
// event routing read them, and rebuilding the name would allocate. The name is
// a pure function of the page's parts, so it is the same before and after a
// paint.
func (t *terminal) pageIdentity(sessionID uint32) {
	if !t.controlID.IsZero() {
		return
	}
	t.controlID = terminalControlHit(sessionID)
	t.parts = terminalControlParts(sessionID)
}

// installTerminalHandlers gives a newly configured terminal its control input
// and its Draw function. The functions keep the session's identity rather than
// a pointer: the session slice moves as tabs open and close.
func (state *State) installTerminalHandlers(session *Session) {
	t := session.term
	if t == nil {
		return
	}
	sessionID := session.ID
	t.screen.SetLinkDetection(!state.terminalLinkDetectionOff)
	// A session can move to another window: its handlers and identity must be
	// the new window's, naming the session's new number.
	t.controlDraw = func(d *ui.DrawContext) { state.drawTerminalControl(d, sessionID) }
	t.controlID, t.parts = gfx.ID{}, 0
	t.pageIdentity(sessionID)
	h := &t.handlers
	h.Role = gfx.RoleTerminal
	// The terminal's input is the application's own routing: a key the
	// application acts on (a shortcut, the completion list, the key that
	// activates a pane) is handled before the terminal encodes it, and the
	// terminal's encoding is the last step. Declaring the window's handlers as
	// the control's keeps that order now that the page routes the control: the
	// page offers the event to this dispatcher, which reaches the terminal at the
	// same point the workbench always did.
	h.Key = state.Key
	h.Pointer = state.Pointer
	h.Scroll = state.Scroll
	h.Text = func(context app.TextInputContext) *app.TextInput {
		current, ok := state.sessionByIDPointer(sessionID)
		if !ok || current.term == nil {
			return nil
		}
		return state.terminalControlText(current, context)
	}
}

// terminalControlPointer is the terminal control's own pointer handling, after
// the window's pointer routing has made this pane the active one: a part of the
// control, a remote desktop, or the terminal grid.
func (state *State) terminalControlPointer(session *Session, event gfx.PointerEvent) gfx.EventResult {
	if session.term == nil {
		return gfx.EventResult{}
	}
	// The command rail sits beside the text grid but is painted by the terminal
	// control. Resolve its coordinates before considering the target's part:
	// native pointer routing may name the enclosing control or body rather than
	// the child hit region, and either way this press belongs to the rail.
	if event.Kind == gfx.PointerDown && event.Button == gfx.PointerButtonPrimary {
		if block := state.commandFoldAt(session, event.X, event.Y); block != 0 {
			if state.toggleCommandBlock(session, block) {
				session.term.links.clear()
				return gfx.EventResult{Handled: true, Repaint: true}
			}
		}
	}
	if session.term.mouseButton != term.MouseButtonNone && (event.Kind == gfx.PointerMove || event.Kind == gfx.PointerUp || event.Kind == gfx.PointerExit) {
		position := state.terminalPositionAt(session, event.X, event.Y)
		linkPosition := terminalLinkPosition(session.term.screen, position)
		if result, handled := state.terminalMousePointer(session, event, position, linkPosition); handled {
			return result
		}
	}
	if block := session.term.commandFoldTarget(event.Target); block != 0 {
		middlePosition := state.terminalPositionAt(session, event.X, event.Y)
		middleLinkPosition := terminalLinkPosition(session.term.screen, middlePosition)
		if session.term.mouseButton != term.MouseButtonNone {
			if result, handled := state.terminalMousePointer(session, event, middlePosition, middleLinkPosition); handled {
				return result
			}
		}
		if event.Kind == gfx.PointerDown && event.Button == gfx.PointerButtonMiddle && event.Modifiers&gfx.ModifierShift == 0 && session.term.screen.Modes().Mouse != term.MouseOff {
			if result, handled := state.terminalMousePointer(session, event, middlePosition, middleLinkPosition); handled {
				return result
			}
		}
		switch {
		case event.Kind == gfx.PointerDown && event.Button == gfx.PointerButtonSecondary:
			state.openTerminalMenu(session)
			state.terminalMenu.block = block
			return gfx.EventResult{Handled: true, Repaint: true}
		case event.Kind == gfx.PointerDown && event.Button == gfx.PointerButtonMiddle && state.terminalMiddleClickAction() == terminalMiddleClickMenu:
			state.openTerminalMenu(session)
			state.terminalMenu.block = block
			return gfx.EventResult{Handled: true, Repaint: true}
		case event.Kind == gfx.PointerDown && event.Button == gfx.PointerButtonPrimary:
			if state.toggleCommandBlock(session, block) {
				session.term.links.clear()
				return gfx.EventResult{Handled: true, Repaint: true}
			}
		case event.Kind == gfx.PointerUp:
			return gfx.EventResult{Handled: true}
		}
		return gfx.EventResult{Handled: true}
	}
	if part, ok := event.Target.In(session.term.parts); ok {
		if part == terminalPartScrollbar || part == terminalPartHorizontalScrollbar {
			// The bar's press belongs to viva's scrollbar gesture, which runs while
			// the grid is painted; the pointer routing leaves it to that paint.
			return gfx.EventResult{}
		}
		if part == terminalPartGhostHint {
			return state.terminalGhostHintPointer(session, event)
		}
		return gfx.EventResult{}
	}
	if session.desk != nil {
		return state.desktopPointer(session, event)
	}
	return state.terminalPointer(session, event)
}

// terminalControlScroll is terminalControlPointer for the wheel.
func (state *State) terminalControlScroll(session *Session, event gfx.ScrollEvent) gfx.EventResult {
	if session.term == nil {
		return gfx.EventResult{}
	}
	if session.desk != nil {
		return state.desktopScroll(session, event)
	}
	return state.terminalScroll(session, event)
}

// terminalControlText is terminalControlPointer for the platform's text service.
func (state *State) terminalControlText(session *Session, context app.TextInputContext) *app.TextInput {
	if session.term == nil {
		return nil
	}
	if session.desk != nil {
		return state.desktopTextInput(session)
	}
	return state.terminalTextInputFor(session)
}

// terminalPageSession finds the session whose terminal control or control part
// an identity names.
func (state *State) terminalPageSession(target gfx.ID) *Session {
	if target.IsZero() {
		return nil
	}
	for index := range state.sessions {
		session := &state.sessions[index]
		if session.term == nil {
			continue
		}
		session.term.pageIdentity(session.ID)
		if target == session.term.controlID {
			return session
		}
		if tree.Within(target.Scope(), session.term.parts) {
			return session
		}
	}
	return nil
}

// terminalSessionWithoutTerm is terminalPageSession for a session whose
// terminal was dropped: the identity is still known, and the text-input gap
// reports the session it belongs to. It builds the name, so it is for the rare
// gap path, not for routing.
func (state *State) terminalSessionWithoutTerm(target gfx.ID) *Session {
	if target.IsZero() {
		return nil
	}
	for index := range state.sessions {
		session := &state.sessions[index]
		if session.term != nil {
			continue
		}
		if target == terminalControlHit(session.ID) {
			return session
		}
		if tree.Within(target.Scope(), terminalControlParts(session.ID)) {
			return session
		}
	}
	return nil
}

// terminalPageKey routes a key the terminal control owns to the terminal's own
// encoding. The window's handlers reach this point in their established order;
// the page's control routing calls the same application chain, so a key acts
// here once either way.
func (state *State) terminalPageKey(session *Session, event gfx.KeyEvent) (gfx.EventResult, bool) {
	t := session.term
	if t == nil {
		return gfx.EventResult{}, false
	}
	waitingPaste := t.pasteQueue.waitForPrompt
	result := state.terminalKey(session, event)
	if waitingPaste && !t.pasteQueue.active {
		result.Repaint = true // The program may read the key without echoing it.
	}
	return result, true
}

// terminalPagePointer is terminalPageKey for the pointer.
func (state *State) terminalPagePointer(session *Session, event gfx.PointerEvent) (gfx.EventResult, bool) {
	if session.term == nil {
		return gfx.EventResult{}, false
	}
	return state.terminalControlPointer(session, event), true
}

// terminalPageScroll is terminalPageKey for the wheel.
func (state *State) terminalPageScroll(session *Session, event gfx.ScrollEvent) gfx.EventResult {
	if session.term == nil {
		return gfx.EventResult{}
	}
	return state.terminalControlScroll(session, event)
}

// terminalPageText is terminalPageKey for the platform's text service.
func (state *State) terminalPageText(session *Session, context app.TextInputContext) *app.TextInput {
	if session.term == nil {
		return nil
	}
	return state.terminalControlText(session, context)
}

// declareTerminalPane is the pane view: the bar of a split, any notice and the
// terminal control, laid out in the pane's rectangle. The find bar floats over
// the terminal and is painted with the pane's details. bounds is the pane as
// the window paints it; the page is one window-sized tree now, so the view
// keeps window coordinates rather than a pane-local canvas.
func (state *State) declareTerminalPane(session *Session, bounds gfx.Rect) {
	t := session.term
	if t == nil {
		return
	}
	chrome, ok := state.terminalChromeForSession(session.ID)
	if !ok {
		chrome = terminalChrome{top: infoBarHeight}
	}
	geometry := terminalPaneGeometry(bounds, state.cellWidth, state.cellHeight, chrome, state.paddingFor(t, bounds.Width))
	forwardHeight := sessionForwardPanelHeight(bounds, chrome, state.cellHeight)
	inactive := state.paneIsInactive(session.ID)
	inSplit := state.paneInSplit(session.ID)
	barBackground, barBorder, rule := state.splitPaneHeader(!inactive)
	finding := !inactive && session.term.find.open
	showingInputNotice := !inactive && state.terminalInputNoticeVisible(session)
	status, _ := state.sessionStatus(session)
	if inactive {
		state.clearTerminalRail(session)
	}
	title := session.Title
	if title == "" {
		title = session.Address
	}

	t.paintFinding, t.paintInSplit, t.paintInactive = finding, inSplit, inactive
	t.paintCommandNoticeShown = state.workspaceCommandNoticeInWorkspace(session)
	t.paintBarBackground = barBackground
	t.paintGeometry = geometry
	t.paintSpinner, t.paintLight = ui.Box{}, ui.Box{}

	// Each notice reserves its own strip across a split, including panes that
	// do not own the notice, so changing focus does not resize the terminal.
	noticeReserved := state.terminalInputNoticeVisibleInWorkspace(session)

	ui.Part(terminalPanePart)
	ui.Column().Fill().Children(func() {
		if inSplit {
			ui.Stack().Height(infoBarHeight).Shrink(0).Background(barBackground).Children(func() {
				t.paintSpinner, t.paintLight = state.declarePaneBar(bounds.Width, title, status, session, !inactive)
				ui.Row().FillWidth().Height(rule).Self(ui.End).Background(barBorder)
			})
		}
		ui.Part(terminalBodyPart)
		ui.Column().Grow(1).FillHeight().Children(func() {
			if t.paintCommandNoticeShown {
				state.declareWorkspaceCommandNotice(session)
			}
			switch {
			case showingInputNotice:
				state.declareTerminalInputNotice(session, bounds.Width)
			case noticeReserved:
				ui.Slot().Height(inputNoticeHeight).FillWidth().Shrink(0).Background(state.terminalGround())
			}
			ui.Part(terminalControlPart)
			label := t.accessibleName(state.messages.LabelTerminalFmt, session.Address)
			// The pointer follows what the program asked for, so it is read for
			// each declaration, not once with the handlers.
			t.handlers.Cursor = t.pointerCursor()
			t.handlers.TextSelection = t.accessibleSelection(geometry, state.cellWidth, state.cellHeight, false)
			terminal := ui.Control(label, &t.handlers)
			// AutoFocus re-requests focus on every declaration; skip it while the
			// non-modal transfer center popover is open so it does not pull focus
			// back from the popover and let Escape leak into the shell.
			forwardFocused := forwardHeight > 0 && tree.Within(ui.Canvas().Focused().Scope(), sessionForwardPanelScope(session))
			if session.ID == state.activeSessionID && !t.find.open && !state.transferCenterTakesFocus() && !forwardFocused {
				terminal.AutoFocus()
			}
			// The background and vertical scrollbar span the bottom margin,
			// but only the grid takes terminal input.
			terminal.Grow(1).FillWidth().Background(state.terminalGround()).
				HitOutset(0, 0, -geometry.bottomGap, 0).Draw(t.controlDraw)
			if chrome.bottom > 0 {
				state.declareContainerBar(session, chrome.bottom)
			}
		})
		if forwardHeight > 0 {
			state.declareSessionForwardPanel(session, forwardHeight)
		}
		state.declarePasteStop(session, bounds.Width, chrome.top)
		state.declareTOTPWait(session, bounds.Width, chrome.top)
		state.declareExpectProgress(session, bounds.Width, chrome.top)
	})
	state.declareCompletionList(session, bounds, geometry)
	state.declareAutofillPick(session, bounds, geometry)
}

// drawTerminalControl paints the grid inside the control's rectangle.
func (state *State) drawTerminalControl(d *ui.DrawContext, sessionID uint32) {
	session, ok := state.sessionByIDPointer(sessionID)
	if !ok || session.term == nil {
		return
	}
	session.term.expireSync()
	gap := session.term.paintGeometry.bottomGap
	area := d.Rect.Inset(gfx.Insets{Bottom: gap})
	geometry := terminalGeometryForArea(area, state.cellWidth, state.cellHeight, state.paddingFor(session.term, area.Width))
	geometry.bottomGap = gap
	state.paintGridControl(d.Canvas, session, geometry, terminalGridFocused(d.Canvas, session, d.State.Focused))
	// A row dragged from the docked file panel types its path here instead of
	// moving a file, so the terminal offers itself as a target and says so while
	// the row is over it.
	if drag := state.sftpPanelPathDrag(); drag != nil {
		session.term.pageIdentity(session.ID)
		target := session.term.controlID
		d.DropTarget(&drag.state, target, area, drag.accept, drag.drop)
		if drag.state.Target() == target {
			state.paintSFTPDropOverlayWithIcon(d.Canvas, area, state.messages.SFTPInsertPath, iconTerminal)
		}
	}
}

// terminalGridFocused reports whether the keyboard is on the terminal control
// or on one of its parts. The scrollbar and the accept-suggestion badge are
// parts; pressing one focuses it, and the grid is still what the user is typing
// at, so the ghost suggestion and its badge keep showing.
func terminalGridFocused(canvas *gfx.Canvas, session *Session, control bool) bool {
	if control {
		return true
	}
	if session == nil || session.term == nil {
		return false
	}
	_, ok := canvas.Focused().In(session.term.parts)
	return ok
}
