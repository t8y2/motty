package workbench

import (
	"errors"
	"strings"
	"time"

	"motty/internal/shellkind"
	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"
)

// aiTerminalMode is where the assistant runs shell commands: in the user's
// visible terminal (with the shell integration filtering its wrapper lines out
// of history) or in an assistant-owned terminal with its own shell and no
// saved history.
type aiTerminalMode uint8

const (
	aiTerminalCurrent aiTerminalMode = iota
	aiTerminalIsolated
)

func (mode aiTerminalMode) String() string {
	if mode == aiTerminalIsolated {
		return "isolated"
	}
	return "current"
}

func aiTerminalModeFromString(value string) aiTerminalMode {
	if strings.TrimSpace(value) == "isolated" {
		return aiTerminalIsolated
	}
	return aiTerminalCurrent
}

var settingsAITerminalChoices = [...]aiTerminalMode{aiTerminalCurrent, aiTerminalIsolated}

func (state *State) settingsAITerminalLabel(mode aiTerminalMode) string {
	if mode == aiTerminalIsolated {
		return state.messages.AISettings.TerminalIsolated
	}
	return state.messages.AISettings.TerminalCurrent
}

// aiTerminalStartWait bounds how long one tool call waits for the assistant's
// new terminal to open its shell before reporting that it could not start.
const aiTerminalStartWait = 15 * time.Second
const aiTerminalPollInterval = 20 * time.Millisecond

// aiTerminalChild finds the assistant-owned terminal paired with parent.
func (state *State) aiTerminalChild(parent *Session) *Session {
	if parent == nil {
		return nil
	}
	var found *Session
	for index := range state.sessions {
		session := &state.sessions[index]
		if session.aiParentID != parent.ID || session.term == nil {
			continue
		}
		found = session
		if !session.term.ended && !session.disconnected {
			return session
		}
	}
	return found
}

// aiTerminalChildren lists the assistant-owned terminals paired with parent.
func (state *State) aiTerminalChildren(parentID uint32) []uint32 {
	var children []uint32
	for index := range state.sessions {
		if state.sessions[index].aiParentID == parentID {
			children = append(children, state.sessions[index].ID)
		}
	}
	return children
}

// aiTerminalSupportsIsolation reports whether a session can be given a paired
// assistant terminal. Device consoles, desktops, containers and multiplexer
// commands have no second shell to open; they run where they are.
func aiTerminalSupportsIsolation(session *Session) bool {
	if session == nil || session.term == nil || session.aiParentID != 0 {
		return false
	}
	if session.containerCommand != "" || session.muxName != "" || session.muxSource != 0 || session.muxCheckOnOpen {
		return false
	}
	if session.desk != nil || session.host.bootTerminal() || session.host.DeviceConsole {
		return false
	}
	switch session.host.Protocol {
	case protocolSerial, protocolTelnet, protocolADB:
		return false
	}
	// Private history is installed by the shell integration. A session whose
	// integration is off, failed or unsupported (fish, nushell, ksh, ...) must
	// keep using the current terminal instead of promising an isolated history.
	if !session.term.integrated || session.term.shellKind() == shellkind.Console {
		return false
	}
	return session.isLocal() || session.host.isSSH()
}

// aiExecSession returns the terminal the assistant should type into for the
// logical session. In current-terminal mode that is session itself; when
// isolated mode is on, a paired assistant terminal is created on first use.
// Window thread.
func (state *State) aiExecSession(session *Session, follow ...bool) (*Session, error) {
	if session == nil {
		return nil, errNoSession
	}
	if state.ai.settings.terminalMode != aiTerminalIsolated || !aiTerminalSupportsIsolation(session) {
		return session, nil
	}
	shouldFollow := len(follow) > 0 && follow[0]
	if child := state.aiTerminalChild(session); child != nil && !child.disconnected && child.term != nil && !child.term.ended {
		return child, nil
	}
	return state.createAITerminal(session, shouldFollow)
}

// createAITerminal opens a visible tab for the assistant's own shell on the
// parent's host, starting in the parent's current directory. The user's active
// tab and page stay where they were. Window thread.
func (state *State) createAITerminal(parent *Session, follow bool) (*Session, error) {
	if !aiTerminalSupportsIsolation(parent) {
		return parent, nil
	}
	prevWorkspace := state.deck.ActiveWorkspace()
	prevPane := layoutcore.PaneID(0)
	if prevWorkspace != 0 {
		prevPane = state.deck.ActivePane(prevWorkspace)
	}
	prevSection := state.activeSection
	prevSession := state.activeSessionID
	parentWorkspace, _, _ := state.deck.PaneForSession(layoutcore.SessionID(parent.ID))
	// newHostSession may grow state.sessions, so keep everything read from
	// parent before the call.
	parentID, parentTitle, host := parent.ID, parent.Title, parent.host
	// A tab copy shares the parent's connection when sharing is on, and dials
	// its own when it is off.
	state.pendingWorkspace, state.pendingPane = 0, 0
	state.pendingSplitFrom = parentID
	state.pendingDirectory = parent.splitDirectory()
	state.pendingAIParentID = parentID
	created := state.newHostSession(host)
	state.pendingSplitFrom = 0
	state.pendingDirectory = ""
	state.pendingAIParentID = 0
	if created == nil {
		state.restoreAITerminalFocus(prevWorkspace, prevPane, prevSession, prevSection)
		return nil, errors.New("could not open the assistant terminal")
	}
	created.aiParentID = parentID
	state.renameSession(created, "AI · "+parentTitle)
	created.customTitle = true
	createdWorkspace, _, hasWorkspace := state.deck.PaneForSession(layoutcore.SessionID(created.ID))
	if hasWorkspace {
		_ = state.deck.SetNamed(createdWorkspace, true)
		// Put the assistant terminal right beside the user's terminal it works
		// for, so a later tab number shifts along instead of the pair being
		// separated by everything opened in between.
		workspaces := state.deck.Workspaces(nil)
		parentIndex := -1
		for index := range workspaces {
			if workspaces[index].ID == parentWorkspace {
				parentIndex = index
				break
			}
		}
		if parentIndex >= 0 {
			_ = state.deck.MoveWorkspace(createdWorkspace, parentIndex+1)
		}
	}
	if follow {
		// The assistant terminal popped up for a visible run: bring the user
		// to it so they can watch the commands and answer interactive prompts.
		state.ActivatePane(created.ID)
		state.syncActiveSession()
	} else {
		state.restoreAITerminalFocus(prevWorkspace, prevPane, prevSession, prevSection)
	}
	state.rebuildTabOptions()
	state.save()
	if state.options.Invalidate != nil {
		state.options.Invalidate()
	}
	return created, nil
}

func (state *State) restoreAITerminalFocus(workspace layoutcore.WorkspaceID, pane layoutcore.PaneID, session uint32, section uint8) {
	if workspace != 0 {
		state.deck.ActivateWorkspace(workspace)
		if pane != 0 {
			state.deck.ActivatePane(workspace, pane)
		}
		state.syncActiveSession()
	}
	if session != 0 && state.activeSessionID != session {
		if state.ActivatePane(session) {
			state.syncActiveSession()
		}
	}
	if section != sectionTerminal {
		state.setActiveSection(section)
	}
}

// aiReadSession is the terminal terminal_read inspects: the assistant's own
// terminal once it exists, otherwise the user's terminal it would act for.
// Window thread.
func (state *State) aiReadSession(session *Session) *Session {
	if session == nil || state.ai.settings.terminalMode != aiTerminalIsolated || !aiTerminalSupportsIsolation(session) {
		return session
	}
	if child := state.aiTerminalChild(session); child != nil && child.term != nil && !child.term.ended && !child.disconnected {
		return child
	}
	return session
}

// aiTerminalFailed reports a paired terminal whose connection or shell ended
// before it became usable.
func aiTerminalFailed(session *Session) error {
	if session == nil || session.term == nil {
		return errNoShell
	}
	if session.term.ended || session.shellFailed || session.disconnected {
		if session.err != nil {
			return session.err
		}
		return errNoShell
	}
	if session.phase == sshconn.PhaseFailed || session.phase == sshconn.PhaseClosed {
		if session.err != nil {
			return session.err
		}
		return errNoShell
	}
	return nil
}
