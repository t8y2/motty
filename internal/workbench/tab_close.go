package workbench

import (
	"fmt"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	layoutcore "motty/internal/workspace"
)

// tabsClose holds exactly the tabs covered by one close confirmation.
type tabsClose struct {
	keep   layoutcore.WorkspaceID
	ids    []layoutcore.WorkspaceID
	count  int
	locked int
	title  string
	// session is the one pane to close when a pane, not a tab, was asked for.
	session uint32
	// switchTo is the choice that replaces session in its pane instead of
	// closing the pane (see switch_connection.go).
	switchTo *connectionChoice
	// running names the sessions that are still connected; quiet is the "do not ask
	// again" box.
	running []string
	quiet   bool
}

// sessionRunning reports whether closing the session would end something live.
// A remote session is a connection to another machine, so closing it ends that
// connection even while its shell waits at a prompt; it counts as running as
// long as its shell is alive. A local shell is only something to protect while
// a command is in front of its prompt. The shell's own command reports are the
// only trustworthy evidence, and they hold on Unix, over SSH, and inside WSL.
// The local tab is idle only when a prompt is on screen, no key has been typed
// since it (a key can start a program the shell never reports, such as an editor
// opened from a readline binding), and nothing has been submitted (a command
// typed but not yet reported as started still counts as running). A Windows
// native shell reports only its prompt, never a command start, so it cannot be
// told apart from one that is running something and keeps the old, safe answer.
// A background job left at the prompt is still treated as idle: no terminal can
// tell it from a prompt without the shell saying so.
func sessionRunning(session *Session) bool {
	if session == nil || session.term == nil || session.term.shell == nil || session.term.ended {
		return false
	}
	if !session.isLocal() {
		return true
	}
	term := session.term
	if term.commandReporting {
		// A line submitted but not yet reported as started still counts as
		// running. Once the user has touched the prompt, or no prompt is showing,
		// the tab may be running something the shell never reports, so ask.
		return term.submittedLines > 0 || term.promptDirty || !term.screen.AtPrompt() || term.keyedSincePrompt
	}
	// A shell that never reports command starts may be running something, so
	// fall back to the old, always-ask answer.
	return true
}

func (state *State) runningLabel(session *Session) string {
	if session.Address == "" || session.Address == session.Title {
		return session.Title
	}
	return session.Title + ": " + session.Address
}

// runningSessions names the live sessions in the given tabs.
func (state *State) runningSessions(ids []layoutcore.WorkspaceID) []string {
	if state.closeConfirmOff {
		return nil
	}
	var names []string
	var panes []layoutcore.Pane
	for _, id := range ids {
		panes = state.deck.Panes(id, panes[:0])
		for _, pane := range panes {
			if session, ok := state.sessionByIDPointer(uint32(pane.SessionID)); ok && sessionRunning(session) {
				names = append(names, state.runningLabel(session))
			}
		}
	}
	return names
}

// requestCloseSession closes one pane's session on the user's word, asking first
// when it is still running. A locked tab's only pane keeps the lock's question.
func (state *State) requestCloseSession(id uint32) {
	session, ok := state.sessionByIDPointer(id)
	if !ok {
		return
	}
	workspace, _, found := state.deck.PaneForSession(layoutcore.SessionID(id))
	if state.closeConfirmOff || !found || !sessionRunning(session) ||
		state.deck.Locked(workspace) && len(state.deck.Panes(workspace, nil)) == 1 {
		state.closeRequestedSession(id)
		return
	}
	state.tabsClose = tabsClose{session: id, count: 1, running: []string{state.runningLabel(session)}}
	state.modal = modalCloseTabs
}

// Closing the last pane also closes its tab. A locked tab will be
// remembered by closeWorkspaceNow only after the user confirms.
func (state *State) closeRequestedSession(id uint32) {
	if tab, _, ok := state.deck.PaneForSession(layoutcore.SessionID(id)); ok && !state.deck.Locked(tab) && len(state.deck.Panes(tab, nil)) == 1 {
		state.rememberClosedLocalTab(tab)
	}
	state.closeSession(id)
	state.leaveClosedTerminalOnly()
}

// askCloseTabs confirms a batch or a protected tab; one unlocked tab closes
// immediately, just like its own close button.
func (state *State) askCloseTabs(keep layoutcore.WorkspaceID, pick func(position int) bool) {
	pending := tabsClose{keep: keep}
	for position, tab := range state.workspaceTabs {
		if pick(position) {
			pending.ids = append(pending.ids, tab.ID)
			pending.count++
			if tab.Locked {
				pending.locked++
				pending.title = state.tabLabel(tab)
			}
		}
	}
	pending.running = state.runningSessions(pending.ids)
	if pending.count < 2 && pending.locked == 0 && len(pending.running) == 0 {
		state.closeTabs(pending)
		return
	}
	state.tabsClose = pending
	state.modal = modalCloseTabs
}

func (state *State) askCloseLockedTab(id layoutcore.WorkspaceID) {
	index, ok := state.workspaceTab(id)
	if !ok {
		return
	}
	state.tabsClose = tabsClose{ids: []layoutcore.WorkspaceID{id}, count: 1, locked: 1, title: state.tabLabel(state.workspaceTabs[index])}
	state.modal = modalCloseTabs
}

func (state *State) tabMiddlePointer(event gfx.PointerEvent) (gfx.EventResult, bool) {
	if event.Kind != gfx.PointerDown || event.Button != gfx.PointerButtonMiddle || state.modal != modalNone || state.tabMenu.open {
		return gfx.EventResult{}, false
	}
	switch event.Target.Scope() {
	case hitTabList, hitTabCloseList:
		state.closeWorkspace(layoutcore.WorkspaceID(item(event.Target)))
	case docTabList, docTabCloseList:
		state.requestCloseDocumentTab(state.documentTabByID(uint32(item(event.Target))))
	default:
		if !settingsTabHit(event.Target) {
			return gfx.EventResult{}, false
		}
		state.closeSettingsTab()
	}
	return gfx.EventResult{Handled: true, Repaint: true}, true
}

func (state *State) clickCloseTabsDialog(id gfx.ID) {
	switch id {
	case hitTabsCloseDismiss, hitTabsCloseClose, hitTabsCloseCancel:
		state.modal = modalNone
		state.tabsClose = tabsClose{}
	case hitTabsCloseQuiet:
		state.tabsClose.quiet = !state.tabsClose.quiet
	case hitTabsCloseConfirm:
		pending := state.tabsClose
		state.modal = modalNone
		state.tabsClose = tabsClose{}
		if pending.quiet && pending.locked == 0 {
			state.closeConfirmOff = true
			state.save()
		}
		if pending.session != 0 && pending.switchTo != nil {
			state.switchConnection(pending.session, *pending.switchTo)
			return
		}
		if pending.session != 0 {
			state.closeRequestedSession(pending.session)
			return
		}
		state.closeTabs(pending)
	}
}

// closeTabsKey makes Enter on the confirm button confirm.
func (state *State) closeTabsKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if state.modal != modalCloseTabs {
		return gfx.EventResult{}, false
	}
	if event.Key != gfx.KeyEnter || event.Target != hitTabsCloseConfirm || event.Repeat {
		return gfx.EventResult{}, false
	}
	state.clickCloseTabsDialog(hitTabsCloseConfirm)
	return gfx.EventResult{Handled: true, Repaint: true}, true
}

// declareCloseTabsDialog declares the close-tab confirmation as a dialog of the
// workbench page.
func (state *State) declareCloseTabsDialog() {
	messages := state.messages
	// A tab that asks because of its lock keeps that question; the running one
	// lists what would stop and offers to stop asking.
	asking := state.tabsClose.locked == 0 && len(state.tabsClose.running) > 0
	title := fmt.Sprintf(messages.CloseTabsTitleFmt, state.tabsClose.count)
	description := messages.CloseTabsDescription
	if state.tabsClose.locked > 0 {
		description = fmt.Sprintf(messages.CloseLockedTabsDescriptionFmt, state.tabsClose.locked)
		if state.tabsClose.count == 1 {
			title = messages.CloseLockedTabTitle
			description = fmt.Sprintf(messages.CloseLockedTabDescriptionFmt, state.tabsClose.title)
		}
	}
	if asking {
		title, description = messages.CloseRunningTitle, messages.CloseRunningDescription
	}
	confirm := messages.CloseTabsConfirm
	if state.tabsClose.switchTo != nil {
		title, description, confirm = messages.SwitchConnectionTitle, messages.SwitchConnectionDescription, messages.SwitchConnection
	}
	bodyHeight := float32(0)
	if asking {
		bodyHeight = float32(20*min(len(state.tabsClose.running), 6)) + 44
	}
	viewport := dialogViewport()
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), viewport, 520, description, bodyHeight)
	dialog := ui.Dialog(ui.DialogSpec{
		Title: title, Description: description, Width: 520, Height: height, Layer: dialogLayer,
		Scope: dialogScope, DismissID: hitTabsCloseDismiss, CloseID: hitTabsCloseClose, InitialFocusID: hitTabsCloseCancel,
	})
	dialog.Body(func() {
		if !asking {
			return
		}
		ui.Column().Fill().Children(func() {
			state.declareCloseTabsBody()
		})
	})
	dialog.Footer(func() {
		state.dialogActionFooter(components.ButtonAction{ID: hitTabsCloseCancel, Label: messages.Cancel, Variant: components.ButtonSecondary},
			components.ButtonAction{ID: hitTabsCloseConfirm, Label: confirm, Variant: components.ButtonDanger},
		)
	})
}

// declareCloseTabsBody lays out the running sessions, at most six, and the box
// that stops asking.
func (state *State) declareCloseTabsBody() {
	pending, messages := &state.tabsClose, state.messages
	for index, name := range pending.running {
		if index == 6 {
			ui.Textf("+%d", len(pending.running)-index).FontSize(metrics.FontSizeM).Color(state.pal.muted).LineHeight(20)
			break
		}
		ui.Text(name).FontSize(metrics.FontSizeM).Color(state.pal.text).LineHeight(20)
	}
	ui.Spacer().Grow(1)
	state.declareDialogCheck(hitTabsCloseQuiet, messages.CloseRunningAsk, pending.quiet, 0, 0)
}
