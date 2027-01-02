package workbench

import (
	"context"
	"errors"
	"strings"

	"motty/internal/ai/gate"
	"motty/internal/ai/tools"
	"motty/internal/cmdhistory"
	"motty/internal/shellkind"
	"motty/internal/sshconn"
)

// Keep the terminal identity, not a pointer into the resizable sessions slice.
// Input can change without echo, and a menu can redraw above the cursor.
type desktopSendTarget struct {
	id            uint32
	title, hostID string
	term          *terminal
	done          <-chan struct{}
	conn          Connection
	input, screen uint64
}

// Check the authorized host against the live SSH transport, including the
// user chosen at connection time. A saved host edit can change the next dial.
func (state *State) desktopLiveSSH(s *Session, host Host) error {
	if !s.hasServer() || s.dialedProtocol != protocolSSH || s.dialedTerminal != terminalSSH || s.containerCommand != "" {
		return errors.New("this action requires a plain SSH terminal")
	}
	if s.disconnected || s.conn == nil || s.phase != sshconn.PhaseConnected || s.conn.Status().Phase != sshconn.PhaseConnected ||
		s.term == nil || s.term.shell == nil || s.term.ended {
		return errNoShell
	}
	host = state.withAskedUser(s.host, host)
	dst := sshconn.Endpoint{Host: host.Address, Port: port22(host.Port), User: state.login(host)}
	if !sameEndpoint(s.host, host) || s.role != sshconn.EndpointTarget || s.endpoint != s.dialedTarget || dst != s.dialedTarget {
		return errors.New("the saved SSH destination changed")
	}
	select {
	case <-s.term.shell.Done():
		return errNoShell
	default:
		return nil
	}
}

var (
	errDesktopUserTakeover    = errors.New("the user took over the terminal")
	errDesktopTerminalChanged = errors.New("the terminal changed during this request")
)

type desktopSendPendingOwner struct {
	term        *terminal
	inputSeq    uint64
	pendingText bool
	autofill    bool
}

func (state *State) desktopSendTarget(local string) (desktopSendTarget, error) {
	return state.desktopSendTargetFor(local, nil)
}

func (state *State) desktopSendTargetFor(local string, own *desktopSendPendingOwner) (desktopSendTarget, error) {
	var target desktopSendTarget
	s, err := state.aiSession(local)
	if err != nil {
		return target, err
	}
	if protocol := desktopProtocol(s); protocol != "" {
		return target, gate.DesktopSessionError(sessionHandle(s.ID), protocol)
	}
	t := s.term
	if t == nil || t.shell == nil || !t.live || t.ended {
		return target, errNoShell
	}
	if t.exec != nil {
		return target, errExecBusy
	}
	target = desktopSendTarget{id: s.ID, title: s.Title, term: t, done: t.shell.Done(), input: t.execInputSeq}
	if s.host.Protocol == protocolSerial || s.host.Protocol == protocolTelnet {
		if t.shellKind() != shellkind.Console {
			return target, errTerminalSendShell
		}
		if own != nil {
			if t != own.term {
				return target, errDesktopTerminalChanged
			}
			if t.execInputSeq != own.inputSeq || t.preedit.Composing || state.inputConfirmation.owner == t || t.pasteQueue.active {
				return target, errDesktopUserTakeover
			}
		}
		return target, nil
	}
	if local == "" {
		return target, errors.New("terminal_send on SSH requires a full session ID from list_sessions")
	}
	host, err := state.desktopMCPHost(s.savedCatalogID())
	if err != nil {
		return target, err
	}
	if err := state.desktopLiveSSH(s, host); err != nil {
		return target, err
	}
	if own != nil {
		if t != own.term {
			return target, errDesktopTerminalChanged
		}
		if t.execInputSeq != own.inputSeq || t.preedit.Composing || state.inputConfirmation.owner == t || t.pasteQueue.active ||
			(t.autofill.HasInput() && !own.autofill) || (t.execPendingText && !t.lastInputRaw && !own.pendingText) {
			return target, errDesktopUserTakeover
		}
	} else {
		if t.preedit.Composing || state.inputConfirmation.owner == t || t.pasteQueue.active {
			return target, errors.New("the user is editing input in this terminal")
		}
		// An unmarked prompt can look empty while keys are still in flight.
		// Even Ctrl-U can leave text to the right of the cursor. Only a
		// terminal_send line can be continued without settling that input.
		if t.autofill.HasInput() || (t.execPendingText && !t.lastInputRaw) {
			return target, errors.New("the terminal input state is unknown. Ask the user to check the terminal and finish or cancel any pending input before retrying")
		}
	}
	if t.screen == nil || t.sync != nil || len(t.rx) != 0 || t.scrolledBack() {
		return target, errors.New("read the live terminal screen before sending input")
	}
	if t.initializing() || t.totpWait != nil || t.injection.holding() || t.transferHoldsInput || s.transferBusy() ||
		t.execUnsettled && !t.execPromptReady() {
		return target, errors.New("the terminal is busy")
	}
	raw, _, ok := t.screen.LiveLineText(4096)
	line := strings.TrimSpace(raw)
	if !ok {
		return target, errors.New("cannot verify the current input line")
	}
	if cmdhistory.PasswordPrompt(line) || codePrompt.MatchString(line) || classifyOTPPrompt(line) != noOTPPrompt {
		return target, errors.New("leave authentication prompts to the user")
	}
	target.hostID, target.conn, target.screen = host.CatalogID, s.conn, t.screen.BufferVersion()
	return target, nil
}

// PrepareSend is specific to desktop HTTP MCP. The in-app assistant keeps its
// console-only backend. Both checks and the final write run on the UI thread.
func (b hubBackend) PrepareSend(ctx context.Context, args tools.TerminalSendArgs) (string, func() (int, error), error) {
	window, local, err := b.hub.resolve(ctx, args.Session)
	if err != nil || args.Session != "" && local == "" {
		return "", nil, errNoSession
	}
	state := window.state
	target, err := aiCall(state, ctx, func() (desktopSendTarget, error) {
		return state.desktopSendTarget(local)
	})
	if err != nil {
		return "", nil, b.wrapEndedShellErr(ctx, args.Session, err)
	}
	id := sessionHandle(target.id)
	write := func() (int, error) {
		return aiCall(state, ctx, func() (int, error) {
			if b.hub.commandBlocklist().Enabled() {
				return 0, gate.ErrRawTerminalInputBlocked
			}
			// Include output queued during approval in the screen check.
			if target.hostID != "" && target.term.takeOutput != nil {
				target.term.takeOutput()
			}
			current, err := state.desktopSendTarget(id)
			if err != nil {
				return 0, err
			}
			if current != target {
				return 0, errors.New("the terminal changed during approval. Read it again before sending input")
			}
			return target.send(args)
		})
	}
	return target.title + " (" + hubHandle(window.id, id) + ")", write, nil
}

func (target desktopSendTarget) send(args tools.TerminalSendArgs) (int, error) {
	t := target.term
	p := args.SendBytes()
	// Keep the console write intact. Some SSH menus consume text and Enter
	// as separate key events, as in the desktop login steps.
	split := target.hostID != "" && args.Enter && args.Data != ""
	first := p
	if split {
		first = p[:len(args.Data)]
	}
	if !t.sendRawInput(first) {
		return 0, errExecRefuse
	}
	if target.hostID != "" {
		// An interrupted command had to prove its prompt before this write.
		t.execUnsettled = false
	}
	if split && !t.sendRawInput(p[len(args.Data):]) {
		return 0, errors.New("text was accepted but Enter failed. Read the terminal before retrying")
	}
	return len(p), nil
}
