// Package tools defines the AI assistant's tools once, for both the in-app
// agent and the MCP server: names, typed arguments, strict decoders, JSON
// Schemas and LLM-facing descriptions. It performs no I/O.
package tools

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

// Kind classifies what a tool may do; approval policy is decided from it.
type Kind uint8

const (
	// Read inspects state and changes nothing.
	Read Kind = iota
	// Exec runs a command in the user's terminal.
	Exec
	// Write changes remote files.
	Write
	// NoteWrite changes the local note library, not a remote file.
	NoteWrite
	// HostWrite changes saved application configuration such as the host catalog
	// or a port forward, not a remote file.
	HostWrite
	// Input works a remote desktop with the pointer and the keyboard.
	Input
)

func (k Kind) String() string {
	switch k {
	case Read:
		return "read"
	case Exec:
		return "exec"
	case Write:
		return "write"
	case NoteWrite:
		return "note_write"
	case HostWrite:
		return "host_write"
	case Input:
		return "input"
	}
	return "unknown"
}

// Spec describes one tool.
type Spec struct {
	Name        string
	Description string
	Schema      json.RawMessage // JSON Schema of the arguments object
	Kind        Kind
}

// RequestAgentModeArgs is what Ask mode's escalation tool takes. Command is
// optional: it lets the UI show what the model wants to run, but the Agent run
// starts from the original request and the model chooses there.
type RequestAgentModeArgs struct {
	Reason  string `json:"reason,omitempty"`
	Command string `json:"command,omitempty"`
}

// RequestAgentModeSpec is the escalation tool Ask mode alone offers. It is not
// in All: Agent mode and external MCP callers must never see it.
func RequestAgentModeSpec() Spec {
	return Spec{
		Name:        NameRequestAgentMode,
		Description: "Ask mode only. Call this when the user asks you to run, change, inspect a session, change saved connections, or otherwise use a tool that Ask mode withholds. It runs nothing; the application asks the user to switch to Agent mode and retry. Do not use it for an ordinary question that can be answered from the attached terminal text or with note_query when that tool is offered.",
		Schema: json.RawMessage(`{"type":"object","properties":{` +
			`"reason":{"type":"string","maxLength":512,"description":"One short sentence saying what needs to run or why tools are needed."},` +
			`"command":{"type":"string","maxLength":8192,"description":"Optional command you would run if switched."}` +
			`},"additionalProperties":false}`),
		Kind: Read,
	}
}

// DecodeRequestAgentMode validates the escalation arguments.
func DecodeRequestAgentMode(raw []byte) (RequestAgentModeArgs, error) {
	var args RequestAgentModeArgs
	if err := decode(raw, &args); err != nil {
		return args, err
	}
	args.Reason = strings.TrimSpace(args.Reason)
	args.Command = strings.TrimSpace(args.Command)
	if len(args.Reason) > MaxEscalationReason {
		return args, fmt.Errorf("reason is longer than %d bytes", MaxEscalationReason)
	}
	if len(args.Command) > MaxEscalationCommand {
		return args, fmt.Errorf("command is longer than %d bytes", MaxEscalationCommand)
	}
	return args, nil
}

// Tool names.
// terminalCommandHint describes the command argument of the tools that type
// into the user's terminal. The command runs in that interactive shell, not in
// a child, so its state stays for later calls and anything that ends the shell
// ends the user's session.
const terminalCommandHint = "The shell command line, typed into the user's interactive shell: cd and variables carry over to later calls, and exit or exec ends the user's session (run scripts that need them in bash -c '...'). Commands that enable set -e or set -u run in a subshell so they cannot close the session, so their cd and variable changes do not carry over."

const (
	NameListSessions      = "list_sessions"
	NameListHosts         = "list_hosts"
	NameTerminalRead      = "terminal_read"
	NameTerminalExec      = "terminal_exec"
	NameTerminalSudoExec  = "terminal_sudo_exec"
	NameTerminalShellOpen = "terminal_shell_open"
	NameTerminalShellSend = "terminal_shell_send"
	NameToolOutputRead    = "tool_output_read"
	// NameTerminalSend writes input to the terminal without waiting for a
	// prompt. A device console or an interactive program may have no prompt to
	// wait for. Desktop HTTP MCP also supports authorized SSH sessions.
	NameTerminalSend = "terminal_send"
	// The terminal job tools run a command without waiting for it: start returns
	// a job id, poll reads what it printed since an offset, stop interrupts it.
	NameTerminalStart = "terminal_start"
	NameTerminalPoll  = "terminal_poll"
	NameTerminalStop  = "terminal_stop"
	// NameTerminalExecMany runs one command on several sessions at once.
	NameTerminalExecMany = "terminal_exec_many"
	NameSFTPList         = "sftp_list"
	NameSFTPRead         = "sftp_read"
	NameSFTPWrite        = "sftp_write"
	NameSFTPRemove       = "sftp_remove"
	// ZMODEM over the visible terminal. A jump host's shell, then another ssh,
	// is not the host SFTP talks to; rz and sz ride that shell.
	NameRZSZUpload   = "rzsz_upload"
	NameRZSZDownload = "rzsz_download"
	NameRZSZStatus   = "rzsz_status"

	// NameRequestAgentMode is the one tool Ask mode offers. It runs nothing:
	// the application asks the user to switch to Agent and retry.
	NameRequestAgentMode = "request_agent_mode"
)

// Limits and defaults.
const (
	MaxSessionLen         = 256
	MaxHostGroupLen       = 1024
	MaxPathLen            = 4096
	MaxCommandBytes       = 8192
	MaxBatchSessions      = 8
	MaxContentBytes       = 262144
	MaxReadBytes          = 262144
	DefaultReadLines      = 60
	MaxReadLines          = 500
	DefaultTimeoutSeconds = 60
	MaxTimeoutSeconds     = 600
	MaxJobIDLen           = 128
	MaxPollBytes          = 65536
	MaxEscalationReason   = 512
	MaxEscalationCommand  = 8192
	ScopeScreen           = "screen"
	ScopeScrollback       = "scrollback"
)

const sendSessionHint = "Full session ID from list_sessions. Required for SSH. Serial and Telnet default to the active session."

// terminalSpecs are the tools of terminal and SFTP sessions.
var terminalSpecs = []Spec{
	{
		Name:        NameListSessions,
		Description: "List the open terminal sessions with their ids, titles, hosts and connection state, and say which one is active. Call this first when you need a session id. Each session includes host_id (persistent saved-host ID), host_name and host_group (catalog group path). Empty host_id means no saved host; empty group for a saved host means root. Session aliases are not host identities.",
		Schema:      json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`),
		Kind:        Read,
	},
	{
		Name:        NameListHosts,
		Description: "List authorized SSH and FTP/FTPS hosts without connecting, including those with no open session. Returns stable host IDs, names, addresses and groups. Pass a group path to include its subgroups, an empty string for ungrouped hosts, or omit group for all. Only FTP/FTPS IDs work directly as the session for sftp_* tools. FTP/FTPS hosts have no terminal.",
		Schema: json.RawMessage(`{"type":"object","properties":{` +
			`"group":{"type":"string","maxLength":1024,"description":"Optional catalog group path filter (e.g. \"prod\" or \"prod/web\"). Matches the group and its subgroups. Pass \"\" for ungrouped hosts only; omit to list all authorized hosts."}` +
			`},"additionalProperties":false}`),
		Kind: Read,
	},
	{
		Name:        NameTerminalRead,
		Description: "Read recent text from a terminal session without changing anything. Use scope \"screen\" for the visible screen or \"scrollback\" for earlier output.",
		Schema: json.RawMessage(`{"type":"object","properties":{` +
			`"session":{"type":"string","maxLength":256,"description":"Session id from list_sessions. Defaults to the active session."},` +
			`"lines":{"type":"integer","minimum":1,"maximum":500,"description":"Number of lines to return, counted from the end. Defaults to the full visible screen for scope \"screen\" and 60 for \"scrollback\"."},` +
			`"scope":{"type":"string","enum":["screen","scrollback"],"default":"screen","description":"Visible screen or scrollback history."}` +
			`},"additionalProperties":false}`),
		Kind: Read,
	},
	{
		Name:        NameTerminalExec,
		Description: "Run one command in the visible terminal and return its output and, in a shell, its exit status. The user sees it run and may refuse it. On a device console (serial, Telnet, or SSH Network device CLI) it runs as typed until the prompt returns, with no exit status. Must finish within the timeout; do not start interactive programs.",
		Schema: json.RawMessage(`{"type":"object","properties":{` +
			`"session":{"type":"string","maxLength":256,"description":"Session id from list_sessions. Defaults to the active session."},` +
			`"command":{"type":"string","minLength":1,"maxLength":8192,"description":"` + terminalCommandHint + `"},` +
			`"timeout_seconds":{"type":"integer","minimum":1,"maximum":600,"default":60,"description":"Give up waiting after this many seconds."}` +
			`},"required":["command"],"additionalProperties":false}`),
		Kind: Exec,
	},
	{
		Name:        NameTerminalSend,
		Description: "Send text or keys to an authorized SSH terminal or a serial or Telnet console. SSH requires the full session ID from list_sessions. Use terminal_read before and after each step, e.g. selecting a bastion host with enter=true. Returns immediately without confirming the result. Never send credentials or verification codes. Use terminal_exec for commands.",
		Schema: json.RawMessage(`{"type":"object","properties":{` +
			`"session":{"type":"string","maxLength":256,"description":"` + sendSessionHint + `"},` +
			`"data":{"type":"string","maxLength":8192,"description":"Bytes to write exactly as given. A control character is a JSON escape, so Ctrl-C is \"\\u0003\"; a bare Enter is enter true with no data."},` +
			`"enter":{"type":"boolean","default":false,"description":"Append Enter (CR) after data."}` +
			`},"additionalProperties":false}`),
		Kind: Exec,
	},
	{
		Name:        NameTerminalStart,
		Description: "Start one non-interactive shell command in the user's visible terminal without waiting, and return a job_id at once. For builds, installs and log watching that outlive a tool call. The user may refuse it. Read progress with terminal_poll, interrupt with terminal_stop. One job per terminal; it is never re-run automatically.",
		Schema: json.RawMessage(`{"type":"object","properties":{` +
			`"session":{"type":"string","maxLength":256,"description":"Session id from list_sessions. Defaults to the active session."},` +
			`"command":{"type":"string","minLength":1,"maxLength":8192,"description":"` + terminalCommandHint + `"}` +
			`},"required":["command"],"additionalProperties":false}`),
		Kind: Exec,
	},
	{
		Name:        NameTerminalPoll,
		Description: "Read what a terminal_start job printed since offset (pass the previous next_offset) and its state: running, completed (exit_code), cancelled, interrupted or disconnected. pending_line is a line still being written. skipped_bytes counts output dropped unread. terminal_ready: ready, busy, unconfirmed or closed. Finished jobs stay readable for ten minutes.",
		Schema: json.RawMessage(`{"type":"object","properties":{` +
			`"job_id":{"type":"string","minLength":1,"maxLength":128},` +
			`"offset":{"type":"integer","minimum":0,"default":0,"description":"UTF-8 byte offset into the job's output; 0 starts at the beginning."},` +
			`"max_bytes":{"type":"integer","minimum":4,"maximum":65536,"default":65536}` +
			`},"required":["job_id"],"additionalProperties":false}`),
		Kind: Read,
	},
	{
		Name:        NameTerminalStop,
		Description: "Interrupt a running terminal_start job with Ctrl-C, then wait briefly for the shell prompt. The job becomes cancelled once the interrupt is delivered; terminal_ready says whether the prompt returned (ready) or not (busy, unconfirmed). Sends nothing if the job already finished.",
		Schema: json.RawMessage(`{"type":"object","properties":{` +
			`"job_id":{"type":"string","minLength":1,"maxLength":128}` +
			`},"required":["job_id"],"additionalProperties":false}`),
		Kind: Exec,
	},
	{
		Name:        NameToolOutputRead,
		Description: "Read a byte range of a retained terminal_exec result without running the command again. Offsets are UTF-8 byte positions; the result expires after ten minutes.",
		Schema: json.RawMessage(`{"type":"object","properties":{` +
			`"output_id":{"type":"string","minLength":1,"maxLength":128},` +
			`"offset":{"type":"integer","minimum":0},` +
			`"max_bytes":{"type":"integer","minimum":4,"maximum":65536}` +
			`},"required":["output_id","offset"],"additionalProperties":false}`),
		Kind: Read,
	},
	{
		Name:        NameTerminalExecMany,
		Description: "Run the same command on several terminal sessions at once and return each session's output and, in a shell, exit status, labelled by session. Device consoles have none. The user approves the command once, seeing every target. Use it to check or change the same thing across hosts; use terminal_exec for one host. It must finish within the timeout on every host. Do not start interactive programs.",
		Schema: json.RawMessage(`{"type":"object","properties":{` +
			`"sessions":{"type":"array","minItems":2,"maxItems":8,"uniqueItems":true,"items":{"type":"string","minLength":1,"maxLength":256},"description":"Session ids from list_sessions, two to eight, each a host that is ready."},` +
			`"command":{"type":"string","minLength":1,"maxLength":8192,"description":"` + terminalCommandHint + `"},` +
			`"timeout_seconds":{"type":"integer","minimum":1,"maximum":600,"default":60,"description":"Give up waiting after this many seconds."}` +
			`},"required":["sessions","command"],"additionalProperties":false}`),
		Kind: Exec,
	},
	{
		Name:        NameSFTPList,
		Description: "List the entries of a remote directory over SFTP, with type, size and modification time.",
		Schema: json.RawMessage(`{"type":"object","properties":{` +
			`"session":{"type":"string","maxLength":256,"description":"Session id from list_sessions. Defaults to the active session."},` +
			`"path":{"type":"string","minLength":1,"maxLength":4096,"description":"Absolute remote directory path."}` +
			`},"required":["path"],"additionalProperties":false}`),
		Kind: Read,
	},
	{
		Name:        NameSFTPRead,
		Description: "Read the start of a remote file over SFTP as text. The result says whether the file was cut off at max_bytes.",
		Schema: json.RawMessage(`{"type":"object","properties":{` +
			`"session":{"type":"string","maxLength":256,"description":"Session id from list_sessions. Defaults to the active session."},` +
			`"path":{"type":"string","minLength":1,"maxLength":4096,"description":"Absolute remote file path."},` +
			`"max_bytes":{"type":"integer","minimum":1,"maximum":262144,"default":262144,"description":"Maximum number of bytes to read."}` +
			`},"required":["path"],"additionalProperties":false}`),
		Kind: Read,
	},
	{
		Name:        NameSFTPWrite,
		Description: "Write a text file on the remote host over SFTP. Fails if the file exists unless overwrite is true. The user must approve it.",
		Schema: json.RawMessage(`{"type":"object","properties":{` +
			`"session":{"type":"string","maxLength":256,"description":"Session id from list_sessions. Defaults to the active session."},` +
			`"path":{"type":"string","minLength":1,"maxLength":4096,"description":"Absolute remote file path."},` +
			`"content":{"type":"string","maxLength":262144,"description":"Complete new file content (UTF-8 text, at most 262144 bytes)."},` +
			`"overwrite":{"type":"boolean","default":false,"description":"Replace the file if it already exists."}` +
			`},"required":["path","content"],"additionalProperties":false}`),
		Kind: Write,
	},
	{
		Name:        NameSFTPRemove,
		Description: "Delete one remote file or empty directory over SFTP. It cannot be undone. The user must approve it.",
		Schema: json.RawMessage(`{"type":"object","properties":{` +
			`"session":{"type":"string","maxLength":256,"description":"Session id from list_sessions. Defaults to the active session."},` +
			`"path":{"type":"string","minLength":1,"maxLength":4096,"description":"Absolute remote path to delete."}` +
			`},"required":["path"],"additionalProperties":false}`),
		Kind: Write,
	},
}

// specs are the tools of a window's sessions: its terminals, then its remote
// desktops.
var specs = append(terminalSpecs[:len(terminalSpecs):len(terminalSpecs)], desktopSpecs...)

// All returns every tool in a stable order. The slice is a copy.
func All() []Spec { return append([]Spec(nil), specs...) }

// Targeted describes the in-app request's locked default rather than the
// currently visible tab. Its schemas are copied so external MCP catalogs keep
// their active-session contract.
func Targeted() []Spec {
	const activeHint = "Session id from list_sessions. Defaults to the active session."
	const targetHint = "Session id from list_sessions. If omitted, uses this request's locked primary session. Always specify the id when operating on an explicitly @referenced session."
	out := make([]Spec, 0, len(specs))
	for _, spec := range specs {
		if spec.Name == NameListHosts || spec.Name == NameToolOutputRead || isJobTool(spec.Name) {
			continue
		}
		if schema := string(spec.Schema); strings.Contains(schema, activeHint) {
			spec.Schema = json.RawMessage(strings.ReplaceAll(schema, activeHint, targetHint))
		}
		switch spec.Name {
		case NameListSessions:
			spec.Description = "List this request's locked primary connection and explicitly @referenced sessions with ids, titles, addresses and readiness. Active marks the locked primary, not the currently visible tab. Call this first when you need a session id. Each session includes host_id (persistent saved-host ID), host_name and host_group (catalog group path). Empty host_id means no saved host; empty group for a saved host means root. Session aliases are not host identities."
		case NameTerminalExec:
			spec.Description = "Run one command in the addressed terminal session and return its output and, in a shell, its exit status. On a device console (serial, Telnet, or SSH Network device CLI) it runs as typed until the prompt returns, with no exit status. If the session id is omitted, use the locked primary. Explicitly supply the id for an @referenced session; a cross-connection command follows the same approval scope and names the connection it runs on. The command remains visible in that session's tab and must finish within the timeout."
		case NameTerminalSend:
			spec.Schema = json.RawMessage(strings.ReplaceAll(string(spec.Schema), sendSessionHint, targetHint))
			spec.Description = "Send raw input to the addressed terminal session and return at once, without waiting for a prompt. Only for a device console (serial, Telnet, or SSH Network device CLI), for a bare Enter, Ctrl-C or another key an interactive prompt expects. Shell sessions refuse it: use terminal_exec to run a command, or terminal_start and terminal_stop for a background command. If the session id is omitted, use the locked primary. Explicitly supply the id for an @referenced session. The input remains visible in that session's tab."
		}
		out = append(out, spec)
	}
	return out
}

func SelectedUpload() Spec { return selectedUploadSpec }

// HeadlessOptions says what a server without a terminal window may do. It
// works on saved hosts over connections of its own, so write tools are offered
// only after the separately confirmed full access, and local transfers only
// when explicit transfer roots were granted.
type HeadlessOptions struct {
	// Opt-in, full-access tools for a dedicated stdio client.
	Sudo, Shell bool
	// Commands offers terminal_exec, terminal_start, terminal_poll,
	// terminal_stop and terminal_exec_many.
	Commands bool
	// WriteFiles offers sftp_write and sftp_remove (full access).
	WriteFiles bool
	// LocalFiles offers upload, download and cancel (full access and at least
	// one transfer root).
	LocalFiles bool
	// Notes offers note_query.
	Notes bool
	// NoteWrites offers note_edit; it requires Notes and full access.
	NoteWrites bool
	// Hosts offers host_query and host_edit. It requires full access.
	Hosts bool
	// Forwards offers forward_list, forward_update, forward_create and
	// forward_remove. It requires full access.
	Forwards bool
}

// Headless returns the catalog of a server that has no terminal windows to act
// in: it works on saved hosts over their own connections. The tools and their
// arguments are the same, so the same decoders and the same gate serve them;
// what changes is what the descriptions promise and which tools are offered.
// There is no screen to read and no terminal to type into, so terminal_read,
// terminal_send and the desktop tools are absent. A command runs through
// an SSH exec channel, with no terminal and no shell state kept between calls,
// and the user does not watch it run. The job tools put a command on a channel of
// its own, so several can run at once and a long one does not hold up the caller.
// The note tools come from ExternalNotes. The slice is a copy.
func Headless(options HeadlessOptions) []Spec {
	const (
		sessionHint = "Session id from list_sessions. Defaults to the active session."
		hostHint    = "Host id from list_sessions. May be left out when only one host is available."
		manyHint    = "Session ids from list_sessions, two to eight, each a host that is ready."
	)
	out := make([]Spec, 0, len(specs))
	for _, spec := range specs {
		switch {
		case spec.Name == NameTerminalRead, spec.Name == NameToolOutputRead, spec.Name == NameTerminalSend, IsDesktopTool(spec.Name), isJobTool(spec.Name) && !options.Commands, isRZSZ(spec.Name), spec.Kind == Write && !options.WriteFiles, spec.Kind == Exec && !options.Commands:
			continue
		}
		// A headless command runs on an exec channel of its own: nothing
		// carries over and nothing it does can end a terminal.
		schema := strings.ReplaceAll(string(spec.Schema), terminalCommandHint, "The shell command line to run.")
		schema = strings.ReplaceAll(schema, sessionHint, hostHint)
		spec.Schema = json.RawMessage(strings.ReplaceAll(schema, manyHint, "Host ids from list_sessions, two to eight."))
		switch spec.Name {
		case NameListSessions:
			spec.Description = "List the saved hosts the user allowed you to use, with their ids. A host connects when you first use it. Call this first when you need a host id."
		case NameListHosts:
			spec.Description = "List SSH and file-only FTP/FTPS hosts the user opened to agents, with stable host ids, names and addresses, without connecting. In this server list_sessions lists the same authorized hosts; those ids can be used in tool calls."
		case NameTerminalExec:
			spec.Description = "Run one shell command on a saved host over a fresh SSH exec channel and return its combined output and exit status. There is no terminal: nothing interactive works, and the working directory and environment do not carry over to the next call. The user does not watch it run. It must finish within the timeout."
		case NameTerminalStart:
			spec.Description = "Start one shell command on a saved host over its own SSH exec channel and return a job_id at once. There is no terminal and no state carries over. Use it for builds, installs and log watching that outlive a tool call: read progress with terminal_poll and end it with terminal_stop. Several jobs may run at once, and a running job keeps its host connected."
		case NameTerminalPoll:
			spec.Description = "Read what a terminal_start job printed since offset (pass the previous next_offset) and its state: running, completed (exit_code), cancelled, interrupted or disconnected. pending_line is a line still being written. skipped_bytes counts output dropped unread. terminal_ready reports the host connection: ready, or closed when it dropped. Finished jobs stay readable for ten minutes."
		case NameTerminalStop:
			spec.Description = "End a running terminal_start job by canceling its command session. The job becomes cancelled once the command ends; nothing is sent when it had already finished. Returns the job state and where its output ends."
		case NameTerminalExecMany:
			spec.Description = "Run the same shell command on several saved hosts at once and return each host's combined output and exit status, labelled by host. There is no terminal and no state carries over. Use it to check or change the same thing across hosts; use terminal_exec for one host. It must finish within the timeout on every host."
		case NameSFTPWrite:
			spec.Description = "Write UTF-8 text to a file on an authorized saved host using the configured file protocol. Full access was enabled, so this does not request approval. Set overwrite only when replacing existing content is intended."
		case NameSFTPRemove:
			spec.Description = "Delete one remote file or empty directory on an authorized saved host using the configured file protocol. Full access was enabled, so this does not request approval. Deletion cannot be undone."
		}
		out = append(out, hostSchema(spec, options.WriteFiles && options.LocalFiles))
	}
	for _, spec := range hostFileSpecs {
		if spec.Kind == Write && (!options.WriteFiles || !options.LocalFiles) {
			continue
		}
		out = append(out, spec)
	}
	out = append(out, hostStatusSpecs...)
	if options.Commands && options.WriteFiles {
		out = AppendHostTerminals(out, options.Sudo, options.Shell)
	}
	if options.Hosts {
		out = append(out, hostSpecs...)
	}
	if options.Forwards {
		out = append(out, forwardSpecs...)
	}
	if options.Notes {
		out = append(out, ExternalNotes(options.NoteWrites)...)
	}
	return out
}

// isJobTool reports whether name is one of the terminal job tools, which need
// an MCP client session to own the job. The in-app request catalog withholds
// them, since it has no such session; a headless server offers them when it may
// run commands.
func isJobTool(name string) bool {
	return name == NameTerminalStart || name == NameTerminalPoll || name == NameTerminalStop
}

// isRZSZ reports the terminal ZMODEM tools. They need the visible shell, so a
// headless server, which has no terminal, does not offer them.
func isRZSZ(name string) bool {
	return name == NameRZSZUpload || name == NameRZSZDownload || name == NameRZSZStatus
}

// Lookup finds a tool by name.
func Lookup(name string) (Spec, bool) {
	if name == NameTerminalSudoExec {
		return sudoSpec, true
	}
	for _, spec := range shellSpecs {
		if spec.Name == name {
			return spec, true
		}
	}
	for _, spec := range settingsSpecs {
		if spec.Name == name {
			return spec, true
		}
	}
	for _, spec := range noteSpecs {
		if spec.Name == name {
			return spec, true
		}
	}
	for _, spec := range webSpecs {
		if spec.Name == name {
			return spec, true
		}
	}
	if name == NameUploadSelected {
		return selectedUploadSpec, true
	}
	for _, s := range specs {
		if s.Name == name {
			return s, true
		}
	}
	for _, spec := range hostFileSpecs {
		if spec.Name == name {
			return spec, true
		}
	}
	for _, spec := range hostStatusSpecs {
		if spec.Name == name {
			return spec, true
		}
	}
	for _, spec := range hostSpecs {
		if spec.Name == name {
			return spec, true
		}
	}
	for _, spec := range forwardSpecs {
		if spec.Name == name {
			return spec, true
		}
	}
	return Spec{}, false
}

// Argument structs. Session "" selects the caller's default: the active session
// for external MCP, or the locked primary of an in-app request.

type ListSessionsArgs struct{}

type ListHostsArgs struct {
	Group *string `json:"group,omitempty"`
}

type TerminalReadArgs struct {
	Session string `json:"session,omitempty"`
	Lines   int    `json:"lines,omitempty"`
	Scope   string `json:"scope,omitempty"`
}

type TerminalExecArgs struct {
	Session        string `json:"session,omitempty"`
	Command        string `json:"command"`
	TimeoutSeconds int    `json:"timeout_seconds,omitempty"`
	RetainOutput   bool   `json:"-"`
	// Background types the command and returns without waiting; the output is
	// kept as a window for paging instead.
	Background bool `json:"-"`
}

// TerminalSendArgs is raw input for a terminal: Data is written exactly as
// given, and Enter appends the Enter key (CR) that submits a line.
type TerminalSendArgs struct {
	Session string `json:"session,omitempty"`
	Data    string `json:"data,omitempty"`
	Enter   bool   `json:"enter,omitempty"`
}

type TerminalStartArgs struct {
	Session string `json:"session,omitempty"`
	Command string `json:"command"`
}

type TerminalPollArgs struct {
	JobID    string `json:"job_id"`
	Offset   int    `json:"offset,omitempty"`
	MaxBytes int    `json:"max_bytes,omitempty"`
}

type TerminalStopArgs struct {
	JobID string `json:"job_id"`
}

func DecodeTerminalStart(raw []byte) (TerminalStartArgs, error) {
	var w struct {
		Session *string `json:"session"`
		Command *string `json:"command"`
	}
	if err := decode(raw, &w); err != nil {
		return TerminalStartArgs{}, err
	}
	var a TerminalStartArgs
	var err error
	if a.Session, err = session(w.Session); err != nil {
		return a, err
	}
	a.Command, _, err = commandAndTimeout(w.Command, nil)
	return a, err
}

func jobID(id string) error {
	if id == "" || len(id) > MaxJobIDLen {
		return fmt.Errorf("job_id is required and at most %d bytes", MaxJobIDLen)
	}
	return text("job_id", id, false)
}

func DecodeTerminalPoll(raw []byte) (TerminalPollArgs, error) {
	var a TerminalPollArgs
	if err := decode(raw, &a); err != nil {
		return a, err
	}
	if err := jobID(a.JobID); err != nil {
		return a, err
	}
	if a.Offset < 0 {
		return a, errors.New("offset must not be negative")
	}
	if a.MaxBytes == 0 {
		a.MaxBytes = MaxPollBytes
	}
	if a.MaxBytes < 4 || a.MaxBytes > MaxPollBytes {
		return a, fmt.Errorf("max_bytes must be between 4 and %d", MaxPollBytes)
	}
	return a, nil
}

func DecodeTerminalStop(raw []byte) (TerminalStopArgs, error) {
	var a TerminalStopArgs
	if err := decode(raw, &a); err != nil {
		return a, err
	}
	return a, jobID(a.JobID)
}

type ToolOutputReadArgs struct {
	OutputID string `json:"output_id"`
	Offset   int    `json:"offset"`
	MaxBytes int    `json:"max_bytes,omitempty"`
}

func DecodeToolOutputRead(raw []byte) (ToolOutputReadArgs, error) {
	var args ToolOutputReadArgs
	if err := decode(raw, &args); err != nil {
		return args, err
	}
	if len(args.OutputID) == 0 || len(args.OutputID) > 128 || args.Offset < 0 || args.MaxBytes < 0 || args.MaxBytes > 65536 {
		return args, errors.New("invalid output_id, offset or max_bytes")
	}
	if args.MaxBytes == 0 {
		args.MaxBytes = 65536
	}
	if args.MaxBytes < 4 {
		return args, errors.New("max_bytes must be at least 4")
	}
	return args, nil
}

type TerminalExecManyArgs struct {
	Sessions       []string `json:"sessions"`
	Command        string   `json:"command"`
	TimeoutSeconds int      `json:"timeout_seconds,omitempty"`
}

type SFTPListArgs struct {
	Session string `json:"session,omitempty"`
	Path    string `json:"path"`
}

type SFTPReadArgs struct {
	Session  string `json:"session,omitempty"`
	Path     string `json:"path"`
	MaxBytes int    `json:"max_bytes,omitempty"`
}

type SFTPWriteArgs struct {
	Session   string `json:"session,omitempty"`
	Path      string `json:"path"`
	Content   string `json:"content"`
	Overwrite bool   `json:"overwrite,omitempty"`
}

type SFTPRemoveArgs struct {
	Session string `json:"session,omitempty"`
	Path    string `json:"path"`
}

// Decoders. Each returns the arguments with defaults applied or a descriptive
// error suitable for sending back to the model.

func DecodeListSessions(raw []byte) (ListSessionsArgs, error) {
	var w struct{}
	return ListSessionsArgs{}, decode(raw, &w)
}

func DecodeListHosts(raw []byte) (ListHostsArgs, error) {
	var args ListHostsArgs
	if err := decode(raw, &args); err != nil {
		return args, err
	}
	if args.Group != nil {
		if len(*args.Group) > MaxHostGroupLen {
			return args, fmt.Errorf("group is longer than %d bytes", MaxHostGroupLen)
		}
		if err := text("group", *args.Group, false); err != nil {
			return args, err
		}
		if *args.Group != "" {
			normalized := normalizeHostGroup(*args.Group)
			if normalized == "" {
				return args, errors.New("group must be empty for ungrouped hosts or a valid group path")
			}
			args.Group = &normalized
		}
	}
	return args, nil
}

// normalizeHostGroup trims whitespace around "/" segments and drops empty
// segments so paths like " prod / web " match "prod/web".
func normalizeHostGroup(group string) string {
	if !strings.Contains(group, "/") {
		return strings.TrimSpace(group)
	}
	var segments []string
	for _, segment := range strings.Split(group, "/") {
		if segment = strings.TrimSpace(segment); segment != "" {
			segments = append(segments, segment)
		}
	}
	return strings.Join(segments, "/")
}

func DecodeTerminalRead(raw []byte) (TerminalReadArgs, error) {
	var w struct {
		Session *string `json:"session"`
		Lines   *int    `json:"lines"`
		Scope   *string `json:"scope"`
	}
	if err := decode(raw, &w); err != nil {
		return TerminalReadArgs{}, err
	}
	a := TerminalReadArgs{Scope: ScopeScreen}
	var err error
	if a.Session, err = session(w.Session); err != nil {
		return a, err
	}
	if w.Scope != nil {
		if *w.Scope != ScopeScreen && *w.Scope != ScopeScrollback {
			return a, fmt.Errorf("scope must be %q or %q", ScopeScreen, ScopeScrollback)
		}
		a.Scope = *w.Scope
	}
	if w.Lines != nil {
		if *w.Lines < 1 || *w.Lines > MaxReadLines {
			return a, fmt.Errorf("lines must be between 1 and %d", MaxReadLines)
		}
		a.Lines = *w.Lines
	} else if a.Scope == ScopeScrollback {
		a.Lines = DefaultReadLines
	}
	return a, nil
}

func DecodeTerminalExec(raw []byte) (TerminalExecArgs, error) {
	var w struct {
		Session        *string `json:"session"`
		Command        *string `json:"command"`
		TimeoutSeconds *int    `json:"timeout_seconds"`
	}
	if err := decode(raw, &w); err != nil {
		return TerminalExecArgs{}, err
	}
	a := TerminalExecArgs{TimeoutSeconds: DefaultTimeoutSeconds}
	var err error
	if a.Session, err = session(w.Session); err != nil {
		return a, err
	}
	a.Command, a.TimeoutSeconds, err = commandAndTimeout(w.Command, w.TimeoutSeconds)
	return a, err
}

func DecodeTerminalSend(raw []byte) (TerminalSendArgs, error) {
	var w struct {
		Session *string `json:"session"`
		Data    *string `json:"data"`
		Enter   *bool   `json:"enter"`
	}
	if err := decode(raw, &w); err != nil {
		return TerminalSendArgs{}, err
	}
	var a TerminalSendArgs
	var err error
	if a.Session, err = session(w.Session); err != nil {
		return a, err
	}
	a.Data, a.Enter, err = terminalInput(w.Data, w.Enter)
	return a, err
}

func terminalInput(data *string, enter *bool) (string, bool, error) {
	var input string
	if data != nil {
		input = *data
	}
	if len(input) > MaxCommandBytes {
		return "", false, fmt.Errorf("data is longer than %d bytes", MaxCommandBytes)
	}
	if err := text("data", input, true); err != nil {
		return "", false, err
	}
	submit := enter != nil && *enter
	if input == "" && !submit {
		return "", false, errors.New("nothing to send: set data, enter, or both")
	}
	return input, submit, nil
}

// SendBytes is what a terminal_send call writes: Data exactly as given, then a
// carriage return when Enter is set. Control characters in Data are the keys
// themselves, so "\u0003" is Ctrl-C.
func (a TerminalSendArgs) SendBytes() []byte {
	n := len(a.Data)
	if a.Enter {
		n++
	}
	p := make([]byte, 0, n)
	p = append(p, a.Data...)
	if a.Enter {
		p = append(p, '\r')
	}
	return p
}

// TerminalSendSummary writes raw input the way the approval UI shows it:
// control characters escaped, so a bare Enter or Ctrl-C is visible instead of
// invisible.
func TerminalSendSummary(a TerminalSendArgs) string {
	p := a.SendBytes()
	var b strings.Builder
	b.Grow(len(p) + 2)
	b.WriteByte('"')
	for _, r := range string(p) {
		switch {
		case r == '\\':
			b.WriteString(`\\`)
		case r == '"':
			b.WriteString(`\"`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\t':
			b.WriteString(`\t`)
		case r < 0x20 || r == 0x7f:
			b.WriteString(`\x`)
			b.WriteByte("0123456789abcdef"[r>>4])
			b.WriteByte("0123456789abcdef"[r&0xf])
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func DecodeTerminalExecMany(raw []byte) (TerminalExecManyArgs, error) {
	var w struct {
		Sessions       []string `json:"sessions"`
		Command        *string  `json:"command"`
		TimeoutSeconds *int     `json:"timeout_seconds"`
	}
	if err := decode(raw, &w); err != nil {
		return TerminalExecManyArgs{}, err
	}
	a := TerminalExecManyArgs{TimeoutSeconds: DefaultTimeoutSeconds}
	if len(w.Sessions) < 2 || len(w.Sessions) > MaxBatchSessions {
		return a, fmt.Errorf("sessions must name between 2 and %d sessions (use terminal_exec for one)", MaxBatchSessions)
	}
	seen := map[string]bool{}
	for _, id := range w.Sessions {
		if id == "" {
			return a, errors.New("a session id is empty; take them from list_sessions")
		}
		if seen[id] {
			return a, fmt.Errorf("session %q is listed twice", id)
		}
		seen[id] = true
		if _, err := session(&id); err != nil {
			return a, err
		}
	}
	command, timeout, err := commandAndTimeout(w.Command, w.TimeoutSeconds)
	if err != nil {
		return a, err
	}
	a.Sessions, a.Command, a.TimeoutSeconds = w.Sessions, command, timeout
	return a, nil
}

// commandAndTimeout validates what terminal_exec and terminal_exec_many share.
func commandAndTimeout(command *string, timeoutSeconds *int) (string, int, error) {
	timeout := DefaultTimeoutSeconds
	if command == nil || strings.TrimSpace(*command) == "" {
		return "", timeout, errors.New("command is required")
	}
	if len(*command) > MaxCommandBytes {
		return "", timeout, fmt.Errorf("command is longer than %d bytes", MaxCommandBytes)
	}
	if err := text("command", *command, true); err != nil {
		return "", timeout, err
	}
	if timeoutSeconds != nil {
		if *timeoutSeconds < 1 || *timeoutSeconds > MaxTimeoutSeconds {
			return "", timeout, fmt.Errorf("timeout_seconds must be between 1 and %d", MaxTimeoutSeconds)
		}
		timeout = *timeoutSeconds
	}
	return *command, timeout, nil
}

func DecodeSFTPList(raw []byte) (SFTPListArgs, error) {
	var w struct {
		Session *string `json:"session"`
		Path    *string `json:"path"`
	}
	if err := decode(raw, &w); err != nil {
		return SFTPListArgs{}, err
	}
	var a SFTPListArgs
	var err error
	if a.Session, err = session(w.Session); err != nil {
		return a, err
	}
	a.Path, err = path(w.Path)
	return a, err
}

func DecodeSFTPRead(raw []byte) (SFTPReadArgs, error) {
	var w struct {
		Session  *string `json:"session"`
		Path     *string `json:"path"`
		MaxBytes *int    `json:"max_bytes"`
	}
	if err := decode(raw, &w); err != nil {
		return SFTPReadArgs{}, err
	}
	a := SFTPReadArgs{MaxBytes: MaxReadBytes}
	var err error
	if a.Session, err = session(w.Session); err != nil {
		return a, err
	}
	if a.Path, err = path(w.Path); err != nil {
		return a, err
	}
	if w.MaxBytes != nil {
		if *w.MaxBytes < 1 || *w.MaxBytes > MaxReadBytes {
			return a, fmt.Errorf("max_bytes must be between 1 and %d", MaxReadBytes)
		}
		a.MaxBytes = *w.MaxBytes
	}
	return a, nil
}

func DecodeSFTPWrite(raw []byte) (SFTPWriteArgs, error) {
	// encoding/json silently replaces invalid bytes with U+FFFD. Reject them
	// while the original bytes are still available, before a file can be replaced.
	if !utf8.Valid(raw) {
		return SFTPWriteArgs{}, errors.New("sftp_write requires UTF-8 text; use a binary file transfer for binary data")
	}
	var w struct {
		Session   *string `json:"session"`
		Path      *string `json:"path"`
		Content   *string `json:"content"`
		Overwrite *bool   `json:"overwrite"`
	}
	if err := decode(raw, &w); err != nil {
		return SFTPWriteArgs{}, err
	}
	var a SFTPWriteArgs
	var err error
	if a.Session, err = session(w.Session); err != nil {
		return a, err
	}
	if a.Path, err = path(w.Path); err != nil {
		return a, err
	}
	if w.Content == nil {
		return a, errors.New("content is required (use an empty string for an empty file)")
	}
	if len(*w.Content) > MaxContentBytes {
		return a, fmt.Errorf("content is longer than %d bytes", MaxContentBytes)
	}
	a.Content = *w.Content
	a.Overwrite = w.Overwrite != nil && *w.Overwrite
	return a, nil
}

func DecodeSFTPRemove(raw []byte) (SFTPRemoveArgs, error) {
	var w struct {
		Session *string `json:"session"`
		Path    *string `json:"path"`
	}
	if err := decode(raw, &w); err != nil {
		return SFTPRemoveArgs{}, err
	}
	var a SFTPRemoveArgs
	var err error
	if a.Session, err = session(w.Session); err != nil {
		return a, err
	}
	a.Path, err = path(w.Path)
	return a, err
}

// decode strictly decodes one JSON object. Empty input and null mean {}.
func decode(raw []byte, v any) error {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		raw = []byte("{}")
	}
	if len(raw) > 2*MaxContentBytes+64<<10 {
		return errors.New("arguments are too large")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("invalid arguments: %w", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("invalid arguments: trailing data after the JSON object")
	}
	return nil
}

func session(p *string) (string, error) {
	if p == nil {
		return "", nil
	}
	if len(*p) > MaxSessionLen {
		return "", fmt.Errorf("session is longer than %d bytes", MaxSessionLen)
	}
	return *p, text("session", *p, false)
}

func path(p *string) (string, error) {
	if p == nil || *p == "" {
		return "", errors.New("path is required")
	}
	if len(*p) > MaxPathLen {
		return "", fmt.Errorf("path is longer than %d bytes", MaxPathLen)
	}
	return *p, text("path", *p, false)
}

// text rejects invalid UTF-8 and NUL; unless multiline it also rejects every
// control character.
func text(field, s string, multiline bool) error {
	if !utf8.ValidString(s) {
		return fmt.Errorf("%s must be valid UTF-8", field)
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == 0 || (!multiline && (c < 0x20 || c == 0x7f)) {
			return fmt.Errorf("%s contains a control character", field)
		}
	}
	return nil
}
