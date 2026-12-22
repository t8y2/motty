// Package gate is the one door between a model (the in-app assistant or an
// external MCP client) and the user's sessions. A tool call arrives as a name
// and raw JSON; the gate decodes it strictly, rates its risk, asks the user when
// the policy says to, and only then reaches the Backend. Nothing else in the
// assistant touches a session, so the approval rules cannot be bypassed by a new
// caller.
package gate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"unicode/utf8"

	"motty/internal/ai/risk"
	"motty/internal/ai/tools"
)

// SessionInfo describes one open session for list_sessions.
type SessionInfo struct {
	// HostID is the persistent catalog identity, never the runtime host number.
	HostID    string
	HostName  string
	HostGroup string
	ID        string // the handle a tool call passes as "session"
	TabNumber string // the displayed tab or pane number captured for this request
	Selected  bool   // part of the in-app picker selection for this request
	Title     string
	Address   string
	Active    bool
	Ready     bool // a shell is open or a desktop is on show
	// TerminalReady describes the prompt independently of the connection.
	// A busy shell is still a valid target for reads and file operations.
	TerminalReady string
	// Desktop is the protocol of a remote desktop session ("VNC", "RDP"), empty
	// for a terminal. A desktop has no shell: the desktop tools work it.
	Desktop string
}

type HostInfo struct {
	ID      string
	Title   string
	Address string
	Group   string
}

type HostLister interface {
	Hosts(context.Context) ([]HostInfo, error)
}

// PermissionsRefresher is a backend that reads the hosts open to agents from
// the saved state. A named interface makes the contract visible: a backend that
// stops matching it fails at the assertion site, not in silence.
type PermissionsRefresher interface {
	RefreshPermissions(context.Context) error
}

// ExecResult is what a command printed and how it ended.
type ExecResult struct {
	Output     string
	ExitCode   int
	Truncated  bool
	TimedOut   bool
	Retained   string
	RetainLost bool
	// SessionEnded means the terminal's shell went away before the command
	// printed its completion marker: the shell exited, or the connection
	// closed. ExitCode is then unknown, and nothing more can run in the
	// session until the user reconnects.
	SessionEnded bool
	// ShellExitCode is the status the shell itself exited with when
	// SessionEnded is set and the shell reported one, and -1 otherwise.
	ShellExitCode int
}

// FileEntry is one SFTP directory entry.
type FileEntry struct {
	Name string
	Size int64
	Dir  bool
}

// Backend carries out tool calls on real sessions. Implementations must be safe
// to call from any goroutine and must honour ctx.
type Backend interface {
	Sessions(ctx context.Context) ([]SessionInfo, error)
	ReadTerminal(ctx context.Context, args tools.TerminalReadArgs) (string, error)
	Exec(ctx context.Context, args tools.TerminalExecArgs) (ExecResult, error)
	// Send writes raw input to the session's terminal and returns how many
	// bytes it accepted. It waits for nothing: a device console or an
	// interactive program may have no prompt to wait for.
	Send(ctx context.Context, args tools.TerminalSendArgs) (int, error)
	// JobStart starts a command in the session and returns at once, giving the
	// job id later calls use. Whether it runs in a terminal or on a connection
	// of its own is the backend's. The job belongs to OutputOwner(ctx); JobPoll
	// and JobStop refuse any other.
	JobStart(ctx context.Context, args tools.TerminalStartArgs) (JobStatus, error)
	JobPoll(ctx context.Context, args tools.TerminalPollArgs) (JobStatus, error)
	JobStop(ctx context.Context, args tools.TerminalStopArgs) (JobStatus, error)
	ListDir(ctx context.Context, args tools.SFTPListArgs) ([]FileEntry, error)
	ReadFile(ctx context.Context, args tools.SFTPReadArgs) (data string, truncated bool, err error)
	WriteFile(ctx context.Context, args tools.SFTPWriteArgs) error
	Remove(ctx context.Context, args tools.SFTPRemoveArgs) error
}

// Request is what the user is asked to approve.
type Request struct {
	Tool         string
	Kind         tools.Kind
	Session      string
	SessionLabel string // immutable target name/address for the approval UI
	Summary      string // the command, or "write /path (N bytes)"
	Assessment   risk.Assessment
	// NeedsText is set for a critical action: the user must type Confirm to go on.
	NeedsText bool
	Confirm   string
}

// Approver shows the request to the user and returns their answer. It blocks
// until answered or ctx ends. confirmText is what they typed when NeedsText.
type Approver func(ctx context.Context, request Request) (approved bool, confirmText string, err error)

// Mode selects the caller's capabilities and risk-approval behavior.
type Mode uint8

const (
	// ModeAsk applies the risk policy: low-risk actions run, the rest ask.
	ModeAsk Mode = iota
	// ModeObserve allows only read tools; anything else is refused.
	ModeObserve
	// ModeAuto skips questions up to the policy's level like ModeAsk but also
	// runs medium actions; high and critical still ask.
	ModeAuto
	// ModeAllowAll skips approvals, including for a referenced connection, but
	// preserves explicit policy blocks. Callers must obtain explicit consent
	// before enabling this mode.
	ModeAllowAll
)

// Gate decides and runs tool calls.
type Gate struct {
	// NotesEnabled makes the note tools reachable through a backend that
	// implements NotesBackend: the in-app agent and the external servers that
	// offer the library.
	NotesEnabled bool
	// WebEnabled is reserved for the in-app agent's native computer. External
	// MCP callers never receive this capability.
	WebEnabled bool
	// NotesWriteFullAccess refuses note_edit outside ModeAllowAll. The external
	// doors set it; the in-app agent leaves it false because its edits follow
	// the user's explicit request, not the MCP access level.
	NotesWriteFullAccess bool
	// HostManageEnabled makes the host catalog tools reachable through a
	// backend that implements HostManageBackend. The window-free server and the
	// in-app agent set it.
	HostManageEnabled bool
	// HostWriteFullAccess refuses both host catalog tools outside ModeAllowAll.
	// The window-free server sets it, so reading the whole catalog is no more
	// available than changing it; the in-app agent leaves it false and asks the
	// user before each edit.
	HostWriteFullAccess bool
	// ForwardManageEnabled makes the saved port forward tools reachable through
	// a backend that implements ForwardManageBackend. Only the window-free server
	// sets it.
	ForwardManageEnabled bool
	// ForwardWriteFullAccess refuses both port forward tools outside ModeAllowAll.
	// It is set wherever ForwardManageEnabled is, so reading the saved forwards
	// is no more available than changing them.
	ForwardWriteFullAccess bool
	Backend                Backend
	Policy                 risk.Policy
	// Scope, when set, is the AutoUpTo of Policy that the user can change while
	// the request runs: each decision reads it, so a change applies from the
	// next action on. An approval already asked stays asked.
	Scope    *Scope
	Mode     Mode
	Approver Approver // nil means nothing that needs approval can run
	Outputs  *OutputStore
	// Target is an in-app request's immutable primary session. References
	// contains sessions selected alongside it or explicitly mentioned in the
	// question. Nil Target retains the external MCP contract.
	Target     *SessionInfo
	References []SessionInfo
	// TabNumberRouting separates UI tab coordinates from stable session IDs in
	// the in-app assistant. External clients continue to use their raw IDs.
	TabNumberRouting bool
	// Consent remembers the remote desktops whose screen the user agreed to
	// send to the model. It outlives one call: the in-app assistant keeps one
	// per request, the window's MCP server one for as long as it runs. Nil
	// asks every time the policy asks.
	Consent *Consent
}

// ResolveSession resolves a model-facing selector to an authorized backend ID.
func (g Gate) ResolveSession(session string) (string, error) {
	if g.Target == nil {
		return session, nil
	}
	if session != "" {
		if g.TabNumberRouting {
			if number, ok := strings.CutPrefix(session, "tab:"); ok {
				if number != "" {
					if g.Target.TabNumber == number {
						return g.Target.ID, nil
					}
					for _, reference := range g.References {
						if reference.TabNumber == number {
							return reference.ID, nil
						}
					}
				}
				return "", errors.New("no exact tab or pane matches that selector in this request; use list_sessions and specify the pane if the tab is split")
			}
			if id, ok := strings.CutPrefix(session, "session:"); ok {
				if _, found := g.allowedSession(id); found {
					return id, nil
				}
			} else if info, found := g.allowedSession(session); found && session == info.TabNumber {
				return info.ID, nil // both interpretations identify the same connection
			} else {
				return "", errors.New("use tab:<visible number> or session:<exact ID> from list_sessions; a bare number can target a different connection")
			}
		} else if _, found := g.allowedSession(session); found {
			return session, nil
		}
		return "", errors.New("session is outside this request's locked target and explicit @references; mention that session in a new request")
	}
	if g.Target.ID == "" {
		return "", errors.New("no default target selected; specify a session explicitly mentioned in this question or choose a default connection")
	}
	for _, reference := range g.References {
		if reference.Selected && reference.ID != g.Target.ID {
			return "", errors.New("multiple picker sessions are selected; specify the exact session ID for each intended connection, or pass the IDs to terminal_exec_many for the same read-only command. Use list_sessions to see the selection")
		}
	}
	return g.Target.ID, nil
}

func (g Gate) targetSession(session string) (string, error) { return g.ResolveSession(session) }

func (g Gate) allowedSession(id string) (SessionInfo, bool) {
	if id != "" {
		if id == g.Target.ID {
			return *g.Target, true
		}
		for _, reference := range g.References {
			if reference.ID == id {
				return reference, true
			}
		}
	}
	return SessionInfo{}, false
}

// ConfirmWord is what a user types to approve a critical action.
const ConfirmWord = "CONFIRM"

// Result is the text sent back to the model and whether it is an error.
type Result struct {
	Text       string
	IsError    bool
	Structured json.RawMessage
	// Images go back to the model with Text: the screen of a remote desktop.
	Images []Image
	// Denied is set when the user (or the mode) refused the action.
	Denied bool
}

// ErrDenied is returned by helpers when an action was refused.
var ErrDenied = errors.New("gate: action not approved")

// Run executes one tool call.
func (g Gate) Run(ctx context.Context, name string, raw []byte) Result {
	spec, ok := tools.Lookup(name)
	if !ok {
		return Result{Text: "unknown tool " + name, IsError: true}
	}
	if g.Mode == ModeObserve && spec.Kind != tools.Read {
		return Result{Text: "this connection is read-only: " + name + " is not allowed", IsError: true, Denied: true}
	}
	if name == tools.NameNoteQuery || name == tools.NameNoteEdit {
		return g.runNotesTool(ctx, name, raw)
	}
	if name == tools.NameWebSearch || name == tools.NameWebFetch {
		return g.runWebTool(ctx, name, raw)
	}
	if name == tools.NameHostQuery || name == tools.NameHostEdit {
		return g.runHostManageTool(ctx, name, raw)
	}
	if name == tools.NameForwardList || name == tools.NameForwardUpdate {
		return g.runForwardManageTool(ctx, name, raw)
	}
	// A backend whose view of the world comes from the saved state refreshes it
	// once per call, so every lookup within this call sees one consistent read.
	// Notes never touch a host, so they skip the read.
	if refresher, ok := g.Backend.(PermissionsRefresher); ok {
		if err := refresher.RefreshPermissions(ctx); err != nil {
			// Without a fresh permission set the gate cannot tell which hosts
			// are open, so it refuses rather than run on a stale one.
			return Result{Text: "the hosts open to agents could not be read: " + err.Error(), IsError: true}
		}
	}
	if result, handled := g.runHostTool(ctx, name, raw); handled {
		return result
	}
	if tools.IsDesktopTool(name) {
		return g.runDesktopTool(ctx, name, raw)
	}
	if err := g.refuseDesktop(name, raw); err != nil {
		return failure(err)
	}
	switch name {
	case tools.NameListHosts:
		args, err := tools.DecodeListHosts(raw)
		if err != nil {
			return failure(err)
		}
		if g.Target != nil {
			return Result{Text: "host listing is unavailable in a session-scoped request", IsError: true}
		}
		lister, ok := g.Backend.(HostLister)
		if !ok {
			return Result{Text: "host listing is unavailable", IsError: true}
		}
		hosts, err := lister.Hosts(ctx)
		if err != nil {
			return failure(err)
		}
		hosts = filterHosts(hosts, args.Group)
		return Result{Text: formatHosts(hosts, args.Group)}
	case tools.NameListSessions:
		if _, err := tools.DecodeListSessions(raw); err != nil {
			return failure(err)
		}
		sessions, err := g.Backend.Sessions(ctx)
		if err != nil {
			return failure(err)
		}
		if g.Target != nil {
			filtered := make([]SessionInfo, 0, 1+len(g.References))
			for _, session := range sessions {
				if _, allowed := g.allowedSession(session.ID); allowed {
					session.Active = session.ID == g.Target.ID
					filtered = append(filtered, session)
				}
			}
			sessions = filtered
		}
		return Result{Text: formatSessions(sessions, g.TabNumberRouting)}
	case tools.NameTerminalRead:
		args, err := tools.DecodeTerminalRead(raw)
		if err != nil {
			return failure(err)
		}
		if args.Session, err = g.targetSession(args.Session); err != nil {
			return failure(err)
		}
		text, err := g.Backend.ReadTerminal(ctx, args)
		if err != nil {
			return failure(err)
		}
		return Result{Text: text}
	case tools.NameToolOutputRead:
		args, err := tools.DecodeToolOutputRead(raw)
		if err != nil {
			return failure(err)
		}
		if g.Outputs == nil {
			return Result{Text: "output paging is unavailable", IsError: true}
		}
		item, data, next, err := g.Outputs.read(outputOwner(ctx), args)
		if err != nil {
			return failure(err)
		}
		sessions, err := g.Backend.Sessions(ctx)
		if err != nil {
			return failure(err)
		}
		allowed := false
		for _, session := range sessions {
			if session.ID == item.session && session.Ready {
				allowed = true
				break
			}
		}
		if !allowed {
			return Result{Text: "the original session is no longer available", IsError: true}
		}
		page := struct {
			Data       string `json:"data"`
			NextOffset int    `json:"next_offset"`
			EOF        bool   `json:"eof"`
		}{data, next, next == len(item.data)}
		structured, _ := json.Marshal(page)
		return Result{Text: string(structured), Structured: structured}
	case tools.NameSFTPList:
		args, err := tools.DecodeSFTPList(raw)
		if err != nil {
			return failure(err)
		}
		if args.Session, err = g.targetSession(args.Session); err != nil {
			return failure(err)
		}
		entries, err := g.Backend.ListDir(ctx, args)
		if err != nil {
			return failure(err)
		}
		return Result{Text: formatEntries(entries)}
	case tools.NameSFTPRead:
		args, err := tools.DecodeSFTPRead(raw)
		if err != nil {
			return failure(err)
		}
		if args.Session, err = g.targetSession(args.Session); err != nil {
			return failure(err)
		}
		// Reading a private key or shadow file is a read, but not a harmless one.
		if a := risk.Classify("cat " + shellQuote(args.Path)); a.Level > risk.Low {
			if denied := g.ask(ctx, name, tools.Read, args.Session, "read "+args.Path, a); denied != nil {
				return *denied
			}
		}
		data, truncated, err := g.Backend.ReadFile(ctx, args)
		if err != nil {
			return failure(err)
		}
		if truncated {
			data += "\n[truncated]"
		}
		return Result{Text: data}
	case tools.NameTerminalExec:
		args, err := tools.DecodeTerminalExec(raw)
		if err != nil {
			return failure(err)
		}
		owner := outputOwner(ctx)
		if g.Outputs != nil && owner != "" && args.Session == "" {
			if args.Session, err = g.readySession(ctx); err != nil {
				return failure(err)
			}
		}
		if args.Session, err = g.targetSession(args.Session); err != nil {
			return failure(err)
		}
		assessment := risk.Classify(args.Command)
		if denied := g.ask(ctx, name, tools.Exec, args.Session, args.Command, assessment); denied != nil {
			return *denied
		}
		args.RetainOutput = g.Outputs != nil && owner != ""
		result, err := g.Backend.Exec(ctx, args)
		if err != nil {
			return failure(err)
		}
		text := formatExec(result)
		var outputID string
		if args.RetainOutput && result.Truncated && ctx.Err() == nil {
			if result.RetainLost {
				text += "\n[full output unavailable: capture incomplete or retention limit exceeded]"
			} else {
				if !utf8.ValidString(result.Retained) {
					result.Retained = strings.ToValidUTF8(result.Retained, "�")
				}
				id, err := g.Outputs.save(owner, args.Session, result.Retained)
				if err == nil {
					outputID = id
					text += "\n[full output available via tool_output_read; output_id: " + id + "; total_bytes: " + fmt.Sprint(len(result.Retained)) + "]"
				} else {
					text += "\n[full output unavailable: retention failed]"
				}
			}
		}
		response := Result{Text: text, IsError: result.TimedOut || result.SessionEnded}
		if args.RetainOutput {
			fields := struct {
				Preview          string `json:"preview"`
				OutputID         string `json:"output_id,omitempty"`
				ExitCode         int    `json:"exit_code"`
				Truncated        bool   `json:"truncated"`
				TimedOut         bool   `json:"timed_out"`
				SessionEnded     bool   `json:"session_ended"`
				SourceOutputLost bool   `json:"source_output_lost"`
				TotalBytes       *int   `json:"total_bytes,omitempty"`
			}{Preview: result.Output, OutputID: outputID, ExitCode: result.ExitCode, Truncated: result.Truncated, TimedOut: result.TimedOut, SessionEnded: result.SessionEnded, SourceOutputLost: result.Truncated && outputID == ""}
			if !result.Truncated {
				total := len(result.Output)
				fields.TotalBytes = &total
			} else if outputID != "" {
				total := len(result.Retained)
				fields.TotalBytes = &total
			}
			response.Structured, _ = json.Marshal(fields)
		}
		return response
	case tools.NameTerminalSend:
		args, err := tools.DecodeTerminalSend(raw)
		if err != nil {
			return failure(err)
		}
		if args.Session, err = g.targetSession(args.Session); err != nil {
			return failure(err)
		}
		// Raw input can be a command line, a key that changes a view, or an
		// answer to a prompt the assistant cannot see. It is judged as a
		// command and never below medium risk: with no prompt to wait for, the
		// terminal cannot report what the bytes did.
		assessment := assessTerminalSend(args.Data)
		if assessment.Level < risk.Medium {
			// The bare keys carry no command to judge; the question is why the
			// key is being sent, so the low-risk reason does not apply.
			assessment = risk.Assessment{Level: risk.Medium, Reasons: []string{rawInputReason}}
		} else {
			assessment.Reasons = append(assessment.Reasons, rawInputReason)
		}
		if denied := g.ask(ctx, name, tools.Exec, args.Session, tools.TerminalSendSummary(args), assessment); denied != nil {
			return *denied
		}
		sent, err := g.Backend.Send(ctx, args)
		if err != nil {
			return failure(err)
		}
		return Result{Text: fmt.Sprintf("sent %d bytes", sent)}
	case tools.NameTerminalStart, tools.NameTerminalPoll, tools.NameTerminalStop, tools.NameTerminalShellOpen, tools.NameTerminalShellSend:
		return g.runJob(ctx, name, raw)
	case tools.NameTerminalExecMany:
		args, err := tools.DecodeTerminalExecMany(raw)
		if err != nil {
			return failure(err)
		}
		seen := make(map[string]bool, len(args.Sessions))
		for index, session := range args.Sessions {
			id, err := g.targetSession(session)
			if err != nil {
				return failure(err)
			}
			if seen[id] {
				return failure(errors.New("two selectors resolve to the same session; specify distinct target sessions"))
			}
			seen[id] = true
			args.Sessions[index] = id
		}
		return g.execMany(ctx, name, args)
	case tools.NameRZSZUpload, tools.NameRZSZDownload:
		return g.runRZSZ(ctx, name, raw)
	case tools.NameRZSZStatus:
		return g.runRZSZStatus(ctx, raw)
	case tools.NameSFTPWrite:
		args, err := tools.DecodeSFTPWrite(raw)
		if err != nil {
			return failure(err)
		}
		if args.Session, err = g.targetSession(args.Session); err != nil {
			return failure(err)
		}
		assessment := risk.Classify("tee " + shellQuote(args.Path))
		if assessment.Level < risk.Medium {
			assessment.Level = risk.Medium
		}
		if args.Overwrite && assessment.Level < risk.High {
			assessment.Level = risk.High
			assessment.Reasons = append(assessment.Reasons, "overwrites an existing file")
		}
		summary := fmt.Sprintf("write %s (%d bytes)", args.Path, len(args.Content))
		if denied := g.ask(ctx, name, tools.Write, args.Session, summary, assessment); denied != nil {
			return *denied
		}
		if err := g.Backend.WriteFile(ctx, args); err != nil {
			return failure(err)
		}
		return Result{Text: "written " + args.Path}
	case tools.NameSFTPRemove:
		args, err := tools.DecodeSFTPRemove(raw)
		if err != nil {
			return failure(err)
		}
		if args.Session, err = g.targetSession(args.Session); err != nil {
			return failure(err)
		}
		assessment := risk.Classify("rm -- " + shellQuote(args.Path))
		if assessment.Level < risk.High {
			assessment.Level = risk.High
		}
		if denied := g.ask(ctx, name, tools.Write, args.Session, "remove "+args.Path, assessment); denied != nil {
			return *denied
		}
		if err := g.Backend.Remove(ctx, args); err != nil {
			return failure(err)
		}
		return Result{Text: "removed " + args.Path}
	}
	return Result{Text: "tool not implemented: " + name, IsError: true}
}

// readySession picks the session an exec without an explicit one runs in: the
// active session if it is ready, else the first ready one.
func (g Gate) readySession(ctx context.Context) (string, error) {
	sessions, err := g.Backend.Sessions(ctx)
	if err != nil {
		return "", err
	}
	var chosen string
	for _, session := range sessions {
		if session.Ready && (chosen == "" || session.Active) {
			chosen = session.ID
			if session.Active {
				break
			}
		}
	}
	return chosen, nil
}

// execMany runs one command on several sessions. The user is asked once, with
// every target named, and a command is never run on a host that was not in that
// list. A batch is always at least medium risk: even a harmless command is a
// bigger decision across several machines.
func (g Gate) execMany(ctx context.Context, name string, args tools.TerminalExecManyArgs) Result {
	sessions, err := g.Backend.Sessions(ctx)
	if err != nil {
		return failure(err)
	}
	labels := make(map[string]string, len(args.Sessions))
	var problems []string
	for _, id := range args.Sessions {
		label, ready := "", false
		for _, candidate := range sessions {
			if candidate.ID == id {
				label, ready = candidate.Title, candidate.Ready
			}
		}
		switch {
		case label == "" && !ready:
			problems = append(problems, id+" is not an open session")
		case !ready:
			problems = append(problems, id+" ("+label+") has no shell that can take commands")
		}
		labels[id] = label
	}
	if len(problems) > 0 {
		return Result{Text: "nothing was run: " + strings.Join(problems, "; "), IsError: true}
	}

	assessment := risk.Classify(args.Command)
	if assessment.Level < risk.Medium {
		assessment.Level = risk.Medium
	}
	assessment.Reasons = append(assessment.Reasons, fmt.Sprintf("runs on %d sessions", len(args.Sessions)))
	targets := make([]string, len(args.Sessions))
	for index, id := range args.Sessions {
		targets[index] = labels[id]
		if targets[index] == "" {
			targets[index] = id
		}
	}
	summary := fmt.Sprintf("on %d sessions (%s): %s", len(args.Sessions), strings.Join(targets, ", "), args.Command)
	if denied := g.ask(ctx, name, tools.Exec, args.Sessions[0], summary, assessment, args.Sessions[1:]...); denied != nil {
		return *denied
	}
	if g.Target != nil {
		// Approval can remain open while a tab closes or reconnects. A scoped
		// backend reports readiness for the bound lifetimes, not replacement
		// shells. Check the whole batch again before starting any command.
		current, err := g.Backend.Sessions(ctx)
		if err != nil {
			return failure(err)
		}
		for _, id := range args.Sessions {
			ready := false
			for _, session := range current {
				ready = ready || session.ID == id && session.Ready
			}
			if !ready {
				return Result{Text: "nothing was run: target " + id + " changed or disconnected while awaiting approval", IsError: true}
			}
		}
	}

	type outcome struct {
		result ExecResult
		err    error
	}
	outcomes := make([]outcome, len(args.Sessions))
	var wait sync.WaitGroup
	for index, id := range args.Sessions {
		wait.Add(1)
		go func() {
			defer wait.Done()
			result, err := g.Backend.Exec(ctx, tools.TerminalExecArgs{Session: id, Command: args.Command, TimeoutSeconds: args.TimeoutSeconds})
			outcomes[index] = outcome{result, err}
		}()
	}
	wait.Wait()

	var text strings.Builder
	failed := 0
	for index, id := range args.Sessions {
		if index > 0 {
			text.WriteString("\n\n")
		}
		fmt.Fprintf(&text, "== %s (%s) ==\n", id, targets[index])
		if outcomes[index].err != nil {
			failed++
			text.WriteString("[error: " + outcomes[index].err.Error() + "]")
			continue
		}
		if outcomes[index].result.TimedOut || outcomes[index].result.SessionEnded {
			failed++
		}
		text.WriteString(formatExec(outcomes[index].result))
	}
	return Result{Text: text.String(), IsError: failed == len(args.Sessions)}
}

// ask applies the policy and, when needed, the user's answer. It returns nil
// when the action may proceed and the result to send back otherwise. The
// request's locked target set decides which sessions a call may reach; the
// risk policy alone decides whether it runs without asking, on the default and
// on a referenced connection alike. An approval always names the target it is
// about.
func (g Gate) ask(ctx context.Context, tool string, kind tools.Kind, session, summary string, assessment risk.Assessment, otherSessions ...string) *Result {
	return g.askAs(ctx, false, tool, kind, session, summary, assessment, otherSessions...)
}

// askAs is ask that, when always is set, asks whatever the scope allows to
// run unasked; only full access and a policy block still decide alone.
func (g Gate) askAs(ctx context.Context, always bool, tool string, kind tools.Kind, session, summary string, assessment risk.Assessment, otherSessions ...string) *Result {
	return g.authorize(ctx, Request{Tool: tool, Kind: kind, Session: session, Summary: summary, Assessment: assessment}, always, otherSessions...)
}

// AuthorizeAction applies the gate's mode and risk policy to an action that
// the caller dispatches itself. Target authorization remains the caller's job.
func (g Gate) AuthorizeAction(ctx context.Context, request Request) *Result {
	if g.Mode == ModeObserve && request.Kind != tools.Read {
		return &Result{Text: "this connection is read-only", IsError: true, Denied: true}
	}
	return g.authorize(ctx, request, false)
}

func (g Gate) authorize(ctx context.Context, request Request, always bool, otherSessions ...string) *Result {
	policy := g.Policy
	if g.Scope != nil {
		policy.AutoUpTo = g.Scope.Level()
	}
	if g.Mode == ModeAuto && policy.AutoUpTo < risk.Medium {
		policy.AutoUpTo = risk.Medium
	}
	decision := policy.Decide(request.Assessment)
	if always && decision == risk.DecisionAuto {
		decision = risk.DecisionAsk
	}
	// Full access explicitly authorizes all reachable connections without an
	// approval, including references; it never overrides a hard policy block.
	if g.Mode == ModeAllowAll && decision != risk.DecisionBlock {
		return nil
	}
	switch decision {
	case risk.DecisionAuto:
		return nil
	case risk.DecisionBlock:
		return &Result{Text: "blocked by policy: " + joinReasons(request.Assessment), IsError: true, Denied: true}
	}
	if g.Approver == nil {
		return &Result{Text: "needs the user's approval, which cannot be asked here", IsError: true, Denied: true}
	}
	if g.Target != nil {
		labels := []string{g.sessionLabel(request.Session)}
		for _, id := range otherSessions {
			labels = append(labels, g.sessionLabel(id))
		}
		request.SessionLabel = strings.Join(labels, "; ")
	}
	if decision == risk.DecisionConfirmText {
		request.NeedsText, request.Confirm = true, ConfirmWord
	}
	approved, typed, err := g.Approver(ctx, request)
	switch {
	case err != nil:
		return &Result{Text: "approval failed: " + err.Error(), IsError: true, Denied: true}
	case !approved:
		return &Result{Text: "the user declined this action", IsError: true, Denied: true}
	case request.NeedsText && strings.TrimSpace(typed) != ConfirmWord:
		return &Result{Text: "the confirmation text did not match; action not run", IsError: true, Denied: true}
	}
	return nil
}

func (g Gate) sessionLabel(id string) string {
	var info SessionInfo
	if g.Target != nil && id == g.Target.ID {
		info = *g.Target
	} else {
		for _, reference := range g.References {
			if reference.ID == id {
				info = reference
				break
			}
		}
	}
	if info.Title == "" {
		return id
	}
	if info.Address == "" {
		return info.Title
	}
	return info.Title + " · " + info.Address
}

func failure(err error) Result { return Result{Text: err.Error(), IsError: true} }

func joinReasons(a risk.Assessment) string {
	if len(a.Reasons) == 0 {
		return a.Level.String()
	}
	return strings.Join(a.Reasons, "; ")
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// rawInputReason says why a tool that types into the terminal always asks.
const rawInputReason = "sends raw input instead of a command line"

const maxAppliedRunes = 16 << 10

// assessTerminalSend classifies raw PTY input without losing command boundaries
// or letting terminal line-editing keys and ANSI escape sequences disguise a
// command. Bare control keys such as Ctrl-C, Enter, or arrow keys reduce to
// whitespace so they stay at the medium floor rather than looking like malformed
// shell syntax, while multi-line input and line-editing sequences (Ctrl-A/E/B/F,
// Ctrl-K/U/W/T/Y, Backspace/DEL, ANSI cursor keys, or bracketed paste) are
// judged at the highest risk of either the control-separated lines or the
// edited line text. Unmodelled control bytes combined with printable text are
// never downgraded below High.
func assessTerminalSend(data string) risk.Assessment {
	split := sendSplitLines(data)
	assessment := risk.Classify(split)
	applied, unmodelled := sendAppliedLines(data)
	if applied != split {
		other := risk.Classify(applied)
		if other.Level > assessment.Level || (other.Level == assessment.Level && assessment.Safer == "" && other.Safer != "") {
			assessment = other
		}
	}
	if unmodelled && hasPrintableNonSpace(split) && assessment.Level < risk.High {
		assessment.Level = risk.High
		assessment.Reasons = append(assessment.Reasons, "raw input contains unmodelled terminal control sequences")
	}
	return assessment
}

func hasPrintableNonSpace(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] > ' ' && s[i] != 0x7f {
			return true
		}
	}
	return false
}

// sendSplitLines keeps tabs and printable text, turns CRLF, CR, LF, ANSI
// CSI/SS3 sequences, and other control bytes into line breaks so every command
// separated by Enter or a line-interrupting control key is classified on its own.
func sendSplitLines(data string) string {
	var b strings.Builder
	b.Grow(len(data))
	for i := 0; i < len(data); {
		c := data[i]
		switch {
		case c == '\r':
			b.WriteByte('\n')
			if i+1 < len(data) && data[i+1] == '\n' {
				i += 2
			} else {
				i++
			}
		case c == '\n' || c == '\t':
			b.WriteByte(c)
			i++
		case c == 0x1b:
			b.WriteByte('\n')
			i = skipTerminalEscape(data, i)
		case c < 0x20 || c == 0x7f:
			b.WriteByte('\n')
			i++
		default:
			b.WriteByte(c)
			i++
		}
	}
	return b.String()
}

// sendAppliedLines simulates readline/zsh cursor motion and line-editing keys
// (Ctrl-A/B/C/D/E/F/H/K/T/U/W/Y, DEL, ANSI arrows/Home/End/Delete, bracketed
// paste) so edits anywhere in a line (such as "m -rf /\x01r\r" or
// "rmx\x7f -rf /") are classified as the resulting command line. It reports
// unmodelled=true when an unmodelled control byte or escape sequence is seen
// or the line buffer exceeds maxAppliedRunes.
func sendAppliedLines(data string) (string, bool) {
	var lines []string
	var line []rune
	var killRing []rune
	cursor := 0
	unmodelled := false

	insertRunes := func(rs ...rune) {
		if len(line)+len(rs) > maxAppliedRunes {
			unmodelled = true
			return
		}
		line = append(line, rs...)
		copy(line[cursor+len(rs):], line[cursor:])
		copy(line[cursor:], rs)
		cursor += len(rs)
	}
	flush := func() {
		lines = append(lines, string(line))
		line = line[:0]
		cursor = 0
	}

	for i := 0; i < len(data); {
		c := data[i]
		switch {
		case c == '\r':
			flush()
			if i+1 < len(data) && data[i+1] == '\n' {
				i += 2
			} else {
				i++
			}
		case c == '\n':
			flush()
			i++
		case c == '\t':
			insertRunes('\t')
			i++
		case c == 0x01: // Ctrl-A: beginning of line
			cursor = 0
			i++
		case c == 0x02: // Ctrl-B: backward char
			if cursor > 0 {
				cursor--
			}
			i++
		case c == 0x03: // Ctrl-C: cancel current line
			line = line[:0]
			cursor = 0
			i++
		case c == 0x04: // Ctrl-D: delete char at cursor
			if cursor < len(line) {
				line = append(line[:cursor], line[cursor+1:]...)
			}
			i++
		case c == 0x05: // Ctrl-E: end of line
			cursor = len(line)
			i++
		case c == 0x06: // Ctrl-F: forward char
			if cursor < len(line) {
				cursor++
			}
			i++
		case c == 0x07: // Ctrl-G / BEL: ignored inside token
			i++
		case c == 0x08 || c == 0x7f: // Backspace / DEL
			if cursor > 0 {
				line = append(line[:cursor-1], line[cursor:]...)
				cursor--
			}
			i++
		case c == 0x0b: // Ctrl-K: kill to end of line
			killRing = append(killRing[:0], line[cursor:]...)
			line = line[:cursor]
			i++
		case c == 0x14: // Ctrl-T: transpose chars
			if len(line) >= 2 && cursor > 0 {
				if cursor == len(line) {
					line[cursor-2], line[cursor-1] = line[cursor-1], line[cursor-2]
				} else {
					line[cursor-1], line[cursor] = line[cursor], line[cursor-1]
					cursor++
				}
			}
			i++
		case c == 0x15: // Ctrl-U: kill from start of line to cursor
			killRing = append(killRing[:0], line[:cursor]...)
			line = append(line[:0], line[cursor:]...)
			cursor = 0
			i++
		case c == 0x17: // Ctrl-W: kill previous word before cursor
			s := cursor
			for s > 0 && (line[s-1] == ' ' || line[s-1] == '\t') {
				s--
			}
			for s > 0 && line[s-1] != ' ' && line[s-1] != '\t' {
				s--
			}
			killRing = append(killRing[:0], line[s:cursor]...)
			line = append(line[:s], line[cursor:]...)
			cursor = s
			i++
		case c == 0x19: // Ctrl-Y: yank kill ring at cursor
			if len(killRing) > 0 {
				insertRunes(killRing...)
			}
			i++
		case c == 0x1b:
			next, ok := applyTerminalEscape(data, i, &line, &cursor)
			if !ok {
				unmodelled = true
			}
			i = next
		case c < 0x20:
			unmodelled = true
			i++
		default:
			r, size := utf8.DecodeRuneInString(data[i:])
			insertRunes(r)
			i += size
		}
	}
	if len(line) > 0 || len(lines) == 0 {
		lines = append(lines, string(line))
	}
	return strings.Join(lines, "\n"), unmodelled
}

// applyTerminalEscape applies modelled ANSI cursor/edit sequences at data[i]
// and returns the next index and whether the sequence was modelled.
func applyTerminalEscape(data string, i int, line *[]rune, cursor *int) (int, bool) {
	if i+1 >= len(data) {
		return i + 1, true // bare Escape
	}
	switch data[i+1] {
	case '[':
		j := i + 2
		for j < len(data) && data[j] >= 0x20 && data[j] <= 0x3f {
			j++
		}
		if j >= len(data) || data[j] < 0x40 || data[j] > 0x7e {
			return j, false
		}
		params := data[i+2 : j]
		final := data[j]
		next := j + 1
		switch final {
		case 'A', 'B': // Up/Down arrows
			return next, params == ""
		case 'C': // Right arrow
			n, ok := parseCSIRepeat(params)
			if !ok {
				return next, false
			}
			*cursor = min(len(*line), *cursor+n)
			return next, true
		case 'D': // Left arrow
			n, ok := parseCSIRepeat(params)
			if !ok {
				return next, false
			}
			*cursor = max(0, *cursor-n)
			return next, true
		case 'H': // Home
			if params != "" && params != "1" {
				return next, false
			}
			*cursor = 0
			return next, true
		case 'F': // End
			if params != "" && params != "1" {
				return next, false
			}
			*cursor = len(*line)
			return next, true
		case '~':
			switch params {
			case "1", "7": // Home
				*cursor = 0
				return next, true
			case "4", "8": // End
				*cursor = len(*line)
				return next, true
			case "3": // Delete
				if *cursor < len(*line) {
					*line = append((*line)[:*cursor], (*line)[*cursor+1:]...)
				}
				return next, true
			case "200", "201": // Bracketed paste markers
				return next, true
			}
			return next, false
		case 'K': // Erase in line (CSI 0K/1K/2K)
			switch params {
			case "", "0":
				*line = (*line)[:*cursor]
				return next, true
			case "1":
				*line = append((*line)[:0], (*line)[*cursor:]...)
				*cursor = 0
				return next, true
			case "2":
				*line = (*line)[:0]
				*cursor = 0
				return next, true
			}
			return next, false
		}
		return next, false
	case 'O':
		if i+2 >= len(data) || data[i+2] < 0x40 || data[i+2] > 0x7e {
			return i + 1, false
		}
		switch data[i+2] {
		case 'A', 'B':
			return i + 3, true
		case 'C':
			if *cursor < len(*line) {
				*cursor++
			}
			return i + 3, true
		case 'D':
			if *cursor > 0 {
				*cursor--
			}
			return i + 3, true
		case 'H':
			*cursor = 0
			return i + 3, true
		case 'F':
			*cursor = len(*line)
			return i + 3, true
		}
		return i + 3, false
	case 'b', 'f', 'd', 't', 'u', 'l', 'c', 'y', '.', '_', '<', '>', 0x08, 0x7f:
		// Readline Meta/Alt editing chords (backward-word, kill-word, etc.).
		return i + 2, false
	}
	// Plain Escape followed by non-CSI/SS3/Alt-edit input (e.g. Vim "\x1b:q!\r").
	return i + 1, true
}

func parseCSIRepeat(params string) (int, bool) {
	if params == "" {
		return 1, true
	}
	n := 0
	for i := 0; i < len(params); i++ {
		if params[i] < '0' || params[i] > '9' {
			return 0, false
		}
		n = n*10 + int(params[i]-'0')
		if n > maxAppliedRunes {
			return maxAppliedRunes, true
		}
	}
	if n == 0 {
		return 1, true
	}
	return n, true
}

// skipTerminalEscape advances past an ANSI CSI (\x1b[...final) or SS3 (\x1bO.)
// sequence starting at i, or just the ESC byte for a plain Escape press.
func skipTerminalEscape(data string, i int) int {
	if i+1 >= len(data) {
		return i + 1
	}
	switch data[i+1] {
	case '[':
		j := i + 2
		for j < len(data) && data[j] >= 0x20 && data[j] <= 0x3f {
			j++
		}
		if j < len(data) && data[j] >= 0x40 && data[j] <= 0x7e {
			return j + 1
		}
		return j
	case 'O':
		if i+2 < len(data) && data[i+2] >= 0x40 && data[i+2] <= 0x7e {
			return i + 3
		}
	}
	return i + 1
}

func formatSessions(sessions []SessionInfo, tabNumberRouting bool) string {
	if len(sessions) == 0 {
		return "no sessions are open"
	}
	var b strings.Builder
	for _, s := range sessions {
		state := "not connected"
		if s.Ready {
			state = "ready"
		}
		active := ""
		if s.Active {
			active = " (active)"
		}
		selection := ""
		if s.Selected {
			selection = " [selected_in_picker=true]"
		}
		if tabNumberRouting {
			selection += fmt.Sprintf(" [tool_session=%q]", "session:"+s.ID)
		}
		kind := ""
		if s.Desktop != "" {
			kind = " [" + s.Desktop + " remote desktop: use desktop_screenshot and desktop_act]"
		} else if s.TerminalReady != "" {
			kind = " [terminal_ready=" + s.TerminalReady + "]"
		}
		fmt.Fprintf(&b, "%s: %s %s [%s]%s%s%s%s %s\n", s.ID, s.Title, s.Address, state, active, kind, s.TabNumberMetadata(), selection, SessionHostMetadata(s))
	}
	return strings.TrimRight(b.String(), "\n")
}

// TabNumberMetadata keeps the display number distinct from the tool handle.
func (s SessionInfo) TabNumberMetadata() string {
	if s.TabNumber == "" {
		return ""
	}
	return fmt.Sprintf(" [visible_tab_number=%q session_id=%q]", s.TabNumber, s.ID)
}

func filterHosts(hosts []HostInfo, group *string) []HostInfo {
	if group == nil {
		return hosts
	}
	filtered := make([]HostInfo, 0, len(hosts))
	for _, host := range hosts {
		if hostGroupMatches(host.Group, *group) {
			filtered = append(filtered, host)
		}
	}
	return filtered
}

func hostGroupMatches(hostGroup, filter string) bool {
	if filter == "" {
		return strings.TrimSpace(hostGroup) == ""
	}
	normalized := hostGroup
	if strings.Contains(normalized, "/") {
		var segments []string
		for _, segment := range strings.Split(normalized, "/") {
			if segment = strings.TrimSpace(segment); segment != "" {
				segments = append(segments, segment)
			}
		}
		normalized = strings.Join(segments, "/")
	} else {
		normalized = strings.TrimSpace(normalized)
	}
	return normalized == filter || strings.HasPrefix(normalized, filter+"/")
}

func formatHosts(hosts []HostInfo, group *string) string {
	if len(hosts) == 0 {
		if group != nil {
			if *group == "" {
				return "no ungrouped hosts are open to agents"
			}
			return fmt.Sprintf("no hosts in group %q are open to agents", *group)
		}
		return "no hosts are open to agents"
	}
	var output strings.Builder
	for _, host := range hosts {
		fmt.Fprintf(&output, "%s: %s %s group=%q\n", host.ID, host.Title, host.Address, host.Group)
	}
	return strings.TrimRight(output.String(), "\n")
}

func formatEntries(entries []FileEntry) string {
	if len(entries) == 0 {
		return "(empty)"
	}
	var b strings.Builder
	for _, e := range entries {
		if e.Dir {
			fmt.Fprintf(&b, "%s/\n", e.Name)
		} else {
			fmt.Fprintf(&b, "%s\t%d\n", e.Name, e.Size)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func formatExec(r ExecResult) string {
	var b strings.Builder
	b.WriteString(r.Output)
	if r.Output != "" && !strings.HasSuffix(r.Output, "\n") {
		b.WriteByte('\n')
	}
	switch {
	case r.TimedOut:
		b.WriteString("[timed out; the command may still be running on the host]")
	case r.SessionEnded && r.ShellExitCode >= 0:
		fmt.Fprintf(&b, "[the user's shell exited with status %d before the command finished, and the terminal session has ended. The command runs in that interactive shell, so exit, exec or set -e in it ends the session. Nothing more can run there until the user reconnects]", r.ShellExitCode)
	case r.SessionEnded:
		b.WriteString("[the terminal session ended before the command finished: the connection closed or the shell exited. Nothing more can run there until the user reconnects]")
	case r.ExitCode < 0 && r.Truncated:
		b.WriteString("[output truncated] [exit status unknown: the command returned to the prompt]")
	case r.ExitCode < 0:
		b.WriteString("[exit status unknown: the command returned to the prompt]")
	case r.Truncated:
		fmt.Fprintf(&b, "[output truncated] [exit status %d]", r.ExitCode)
	default:
		fmt.Fprintf(&b, "[exit status %d]", r.ExitCode)
	}
	return b.String()
}

// SessionHostMetadata is shared by tool output and attached terminal context.
// An empty group with a nonempty host ID means the catalog root.
func SessionHostMetadata(s SessionInfo) string {
	return fmt.Sprintf("host_id=%q host_name=%q host_group=%q saved_host=%t", s.HostID, s.HostName, s.HostGroup, s.HostID != "")
}
