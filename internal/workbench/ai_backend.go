package workbench

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"motty/internal/ai/gate"
	"motty/internal/ai/tools"
	"motty/internal/ai/web"
	"motty/internal/sftpclient"
	"motty/internal/shellkind"
	"motty/internal/sshconn"
)

const (
	maxListEntries  = 500
	maxReadChars    = 64 << 10
	maxScreenLines  = 500
	errSFTPNeedsSSH = "SFTP needs an SSH session; this one is local or not connected"
)

// aiBackend carries tool calls out on this window's sessions. Its methods run on
// any goroutine: they hop to the window thread for anything in the State, and
// talk to the server from the calling goroutine.
type aiBackend struct {
	state *State
	// A request owns its backend and connection lifetime. Reconnecting the same
	// tab must not resume an old request or reuse its SFTP client.
	scoped      bool
	defaultID   string
	defaultDone <-chan struct{}
	bindings    []aiSessionBinding
	uploads     map[string]aiUploadFile
	uploadRun   *aiRun

	mu   sync.Mutex
	sftp map[uint32]sftpclient.Remote // one per session, opened when first needed
}

// aiSessionBinding is a connection a request may use, as it was when the
// request began: its terminal, or for a remote desktop its picture, and the
// channel that closes when that connection ends.
type aiSessionBinding struct {
	info     gate.SessionInfo
	terminal *terminal
	desk     *desktopView
	done     <-chan struct{}
}

var _ gate.Backend = (*aiBackend)(nil)

func (b *aiBackend) WebSearch(ctx context.Context, a tools.WebSearchArgs) (string, error) {
	return web.Default().Search(ctx, a)
}

func (b *aiBackend) WebFetch(ctx context.Context, a tools.WebFetchArgs) (string, error) {
	return web.Default().Fetch(ctx, a)
}

func (b *aiBackend) Sessions(ctx context.Context) ([]gate.SessionInfo, error) {
	return aiCall(b.state, ctx, func() ([]gate.SessionInfo, error) {
		var out []gate.SessionInfo
		if b.scoped {
			for _, binding := range b.bindings {
				info := binding.info
				_, err := b.session(info.ID)
				info.Ready, info.Active = err == nil, info.ID == b.defaultID
				out = append(out, info)
			}
			return out, nil
		}
		for index := range b.state.sessions {
			session := &b.state.sessions[index]
			if session.term == nil || session.aiParentID != 0 {
				continue
			}
			info := b.state.aiSessionInfo(session)
			if info.Ready && info.Desktop == "" {
				target := session
				if b.state.ai.settings.terminalMode == aiTerminalIsolated {
					if child := b.state.aiTerminalChild(session); child != nil && child.term != nil && !child.term.ended && !child.disconnected {
						target = child
					}
				}
				if aiSessionInfo(target).Ready {
					info.TerminalReady = desktopTerminalReady(target.term)
				} else {
					info.TerminalReady = gate.TerminalBusy
				}
			}
			info.Active = session.ID == b.state.activeSessionID
			out = append(out, info)
		}
		return out, nil
	})
}

func (b *aiBackend) ReadTerminal(ctx context.Context, args tools.TerminalReadArgs) (string, error) {
	return aiCall(b.state, ctx, func() (string, error) {
		session, err := b.session(args.Session)
		if err != nil {
			return "", err
		}
		if protocol := desktopProtocol(session); protocol != "" {
			return "", gate.DesktopSessionError(sessionHandle(session.ID), protocol)
		}
		session = b.state.aiReadSession(session)
		if session.term == nil {
			return "", errNoShell
		}
		var text string
		limit := min(args.Lines, maxScreenLines)
		if args.Scope == tools.ScopeScrollback {
			text = string(session.term.screen.AppendRetainedText(nil))
			if limit <= 0 {
				limit = tools.DefaultReadLines
			}
		} else {
			text = session.term.screen.Text()
			// A full-screen app like tmux places its status bar on the bottom
			// row, so Screen.Text() spans all terminal rows. When the caller
			// asked for the visible screen without an explicit line cap
			// (Lines == 0), keep every visible row instead of truncating at 60.
			if limit <= 0 {
				limit = maxScreenLines
			}
		}
		return lastLines(text, limit), nil
	})
}

// lastLines keeps the final n lines of text.
func lastLines(text string, n int) string {
	text = strings.TrimRight(text, "\n ")
	if n <= 0 {
		return ""
	}
	lines := strings.Split(text, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// aiExecSessionTarget is the assistant terminal a shell command resolved to:
// the logical session the model named and the terminal that actually runs the
// command (the same session in current-terminal mode).
type aiExecSessionTarget struct {
	logical, target uint32
	child           bool
}

// resolveExecTarget maps a tool call's session to the terminal the command
// should run in, creating the paired assistant terminal when needed. Window
// thread.
func (b *aiBackend) resolveExecTarget(ctx context.Context, handle string) (aiExecSessionTarget, error) {
	return aiCall(b.state, ctx, func() (aiExecSessionTarget, error) {
		session, err := b.session(handle)
		if err != nil {
			return aiExecSessionTarget{}, err
		}
		if protocol := desktopProtocol(session); protocol != "" {
			return aiExecSessionTarget{}, gate.DesktopSessionError(sessionHandle(session.ID), protocol)
		}
		target, err := b.state.aiExecSession(session, b.scoped)
		if err != nil {
			return aiExecSessionTarget{}, err
		}
		return aiExecSessionTarget{logical: session.ID, target: target.ID, child: target.ID != session.ID}, nil
	})
}

// awaitExecTarget waits for a newly opened assistant terminal to have its
// shell ready before the command is typed into it.
func (b *aiBackend) awaitExecTarget(ctx context.Context, resolved aiExecSessionTarget) error {
	if !resolved.child {
		return nil
	}
	type check struct {
		ready bool
		err   error
	}
	deadline := time.NewTimer(aiTerminalStartWait)
	defer deadline.Stop()
	poll := time.NewTimer(aiTerminalPollInterval)
	defer poll.Stop()
	for {
		result, err := aiCall(b.state, ctx, func() (check, error) {
			session, ok := b.state.sessionByIDPointer(resolved.target)
			if !ok {
				return check{err: errNoShell}, nil
			}
			if failure := aiTerminalFailed(session); failure != nil {
				return check{err: failure}, nil
			}
			t := session.term
			if t == nil || t.shell == nil || !t.live || t.injection.holding() {
				return check{}, nil
			}
			return check{ready: true}, nil
		})
		if err != nil {
			return err
		}
		if result.ready {
			return nil
		}
		if result.err != nil {
			return fmt.Errorf("the assistant terminal could not start: %w", result.err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return errors.New("the assistant terminal did not become ready in time")
		case <-poll.C:
			poll.Reset(aiTerminalPollInterval)
		}
	}
}

func (b *aiBackend) Exec(ctx context.Context, args tools.TerminalExecArgs) (gate.ExecResult, error) {
	resolved, err := b.resolveExecTarget(ctx, args.Session)
	if err != nil {
		return gate.ExecResult{}, err
	}
	if err := b.awaitExecTarget(ctx, resolved); err != nil {
		return gate.ExecResult{}, err
	}
	targetHandle := sessionHandle(resolved.target)
	exec, err := aiCall(b.state, ctx, func() (*aiExec, error) {
		args.Session = targetHandle
		return b.state.beginExec(args)
	})
	if err != nil {
		return gate.ExecResult{}, err
	}
	result, err := b.state.aiExecWait(exec, execTimeout(args.TimeoutSeconds), ctx.Done())
	if err != nil {
		return gate.ExecResult{}, err
	}
	return result, nil
}

// Send writes raw input to a device console. It checks what a terminal must be
// to take keys at all — a live console that is not owned by another assistant
// action, a file transfer or a shell setup — and nothing about a prompt, which
// is the whole point of the tool. A shell takes commands through terminal_exec,
// which waits for a clean prompt, so raw keys cannot land inside a command
// still stopping after a timeout or interrupt.
func (b *aiBackend) Send(ctx context.Context, args tools.TerminalSendArgs) (int, error) {
	return aiCall(b.state, ctx, func() (int, error) {
		session, err := b.session(args.Session)
		if err != nil {
			return 0, err
		}
		if protocol := desktopProtocol(session); protocol != "" {
			return 0, gate.DesktopSessionError(sessionHandle(session.ID), protocol)
		}
		t := session.term
		if t == nil || t.shell == nil || !t.live {
			return 0, errNoShell
		}
		if t.shellKind() != shellkind.Console {
			return 0, errTerminalSendShell
		}
		if t.exec != nil {
			return 0, errExecBusy
		}
		p := args.SendBytes()
		if !t.sendRawInput(p) {
			return 0, errExecRefuse
		}
		return len(p), nil
	})
}

func (b *aiBackend) JobStart(ctx context.Context, args tools.TerminalStartArgs) (gate.JobStatus, error) {
	owner := gate.OutputOwner(ctx)
	calls, _ := ctx.Value(hubCallsKey{}).(context.Context)
	resolved, err := b.resolveExecTarget(ctx, args.Session)
	if err != nil {
		return gate.JobStatus{}, err
	}
	if err := b.awaitExecTarget(ctx, resolved); err != nil {
		return gate.JobStatus{}, err
	}
	targetHandle := sessionHandle(resolved.target)
	return aiCall(b.state, ctx, func() (gate.JobStatus, error) {
		return b.state.startJob(owner, tools.TerminalExecArgs{Session: targetHandle, Command: args.Command}, calls)
	})
}

func (b *aiBackend) JobPoll(ctx context.Context, args tools.TerminalPollArgs) (gate.JobStatus, error) {
	owner := gate.OutputOwner(ctx)
	return aiCall(b.state, ctx, func() (gate.JobStatus, error) {
		job, err := b.state.job(owner, args.JobID)
		if err != nil {
			return gate.JobStatus{}, err
		}
		return job.status(args.Offset, args.MaxBytes), nil
	})
}

// JobStop interrupts the job, then waits briefly for the shell to show its
// prompt so the result can say whether the terminal is usable again.
func (b *aiBackend) JobStop(ctx context.Context, args tools.TerminalStopArgs) (gate.JobStatus, error) {
	owner := gate.OutputOwner(ctx)
	type stopped struct {
		status gate.JobStatus
		wait   <-chan struct{}
	}
	first, err := aiCall(b.state, ctx, func() (stopped, error) {
		status, wait, err := b.state.stopJob(owner, args.JobID)
		return stopped{status, wait}, err
	})
	if err != nil || first.wait == nil {
		return first.status, err
	}
	timer := time.NewTimer(stopPromptWait)
	defer timer.Stop()
	select {
	case <-first.wait:
	case <-timer.C:
	case <-ctx.Done():
	}
	return aiCall(b.state, ctx, func() (gate.JobStatus, error) {
		job, err := b.state.job(owner, args.JobID)
		if err != nil {
			return gate.JobStatus{}, err
		}
		status := job.stopped(first.status.Interrupted)
		return status, nil
	})
}

// remote returns the session's SFTP client, opening it on first use.
func (b *aiBackend) remote(ctx context.Context, handle string) (sftpclient.Remote, uint32, error) {
	type target struct {
		id       uint32
		conn     Connection
		transfer transferMode
	}
	t, err := aiCall(b.state, ctx, func() (target, error) {
		session, err := b.session(handle)
		if err != nil {
			return target{}, err
		}
		if protocol := desktopProtocol(session); protocol != "" {
			return target{}, gate.DesktopSessionError(sessionHandle(session.ID), protocol)
		}
		if !session.hasServer() || session.conn == nil || session.phase != sshconn.PhaseConnected {
			return target{}, errors.New(errSFTPNeedsSSH)
		}
		return target{session.ID, session.conn, session.host.Transfer}, nil
	})
	if err != nil {
		return nil, 0, err
	}
	b.mu.Lock()
	remote := b.sftp[t.id]
	b.mu.Unlock()
	if remote != nil {
		return remote, t.id, nil
	}
	opened, err := openRemoteFiles(t.conn, t.transfer)
	if err != nil {
		return nil, 0, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if existing := b.sftp[t.id]; existing != nil {
		_ = opened.Close()
		return existing, t.id, nil
	}
	if b.sftp == nil {
		b.sftp = map[uint32]sftpclient.Remote{}
	}
	b.sftp[t.id] = opened
	return opened, t.id, nil
}

// drop forgets a session's client after it failed, so the next call reconnects.
func (b *aiBackend) drop(id uint32) {
	b.mu.Lock()
	remote := b.sftp[id]
	delete(b.sftp, id)
	b.mu.Unlock()
	if remote != nil {
		_ = remote.Close()
	}
}

func (b *aiBackend) closeAll() {
	b.mu.Lock()
	remotes := b.sftp
	b.sftp = nil
	b.mu.Unlock()
	for _, remote := range remotes {
		_ = remote.Close()
	}
}

func (b *aiBackend) ListDir(ctx context.Context, args tools.SFTPListArgs) ([]gate.FileEntry, error) {
	remote, id, err := b.remote(ctx, args.Session)
	if err != nil {
		return nil, err
	}
	entries, err := listRemoteDir(remote, args.Path)
	if err != nil {
		b.drop(id)
		return nil, err
	}
	return entries, nil
}

func (b *aiBackend) ReadFile(ctx context.Context, args tools.SFTPReadArgs) (string, bool, error) {
	remote, id, err := b.remote(ctx, args.Session)
	if err != nil {
		return "", false, err
	}
	text, truncated, err := readRemoteFile(remote, args.Path, args.MaxBytes)
	if err != nil {
		b.drop(id)
		return "", false, err
	}
	return text, truncated, nil
}

func (b *aiBackend) WriteFile(ctx context.Context, args tools.SFTPWriteArgs) error {
	remote, id, err := b.remote(ctx, args.Session)
	if err != nil {
		return err
	}
	if err := sftpclient.WriteFile(remote, args.Path, []byte(args.Content), args.Overwrite); err != nil {
		if !errors.Is(err, sftpclient.ErrExists) {
			b.drop(id)
		}
		return err
	}
	return nil
}

func (b *aiBackend) Remove(ctx context.Context, args tools.SFTPRemoveArgs) error {
	remote, id, err := b.remote(ctx, args.Session)
	if err != nil {
		return err
	}
	if err := sftpclient.Delete(remote, args.Path); err != nil {
		b.drop(id)
		return err
	}
	return nil
}

// listRemoteDir lists a directory for a model: sorted by name, and cut at
// maxListEntries.
func listRemoteDir(remote sftpclient.Remote, path string) ([]gate.FileEntry, error) {
	infos, err := remote.ReadDir(path)
	if err != nil {
		return nil, err
	}
	sort.Slice(infos, func(i, j int) bool { return infos[i].Name() < infos[j].Name() })
	if len(infos) > maxListEntries {
		infos = infos[:maxListEntries]
	}
	entries := make([]gate.FileEntry, len(infos))
	for index, info := range infos {
		entries[index] = gate.FileEntry{Name: info.Name(), Size: info.Size(), Dir: info.IsDir()}
	}
	return entries, nil
}

// readRemoteFile reads the start of a file as text for a model, replacing bytes
// that are not UTF-8, and says whether the file was longer than what it read.
func readRemoteFile(remote sftpclient.Remote, path string, maxBytes int) (string, bool, error) {
	data, truncated, err := sftpclient.ReadAll(remote, path, min(maxBytes, maxReadChars))
	if err != nil {
		return "", false, err
	}
	return strings.ToValidUTF8(string(data), "�"), truncated, nil
}
