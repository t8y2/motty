// Package muxsession builds and reads the commands that list and manage the
// sessions of a terminal multiplexer on a remote shell: tmux, Zellij and Herdr.
// It runs nothing; the caller executes the commands over its own connection.
package muxsession

import (
	"cmp"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Kind is one multiplexer program.
type Kind uint8

const (
	Tmux Kind = iota
	Zellij
	Herdr
)

// Kinds lists the supported programs in the order a panel offers them.
var Kinds = [...]Kind{Tmux, Zellij, Herdr}

// Program is the executable's name, which is also how users call it.
func (kind Kind) Program() string {
	switch kind {
	case Zellij:
		return "zellij"
	case Herdr:
		return "herdr"
	}
	return "tmux"
}

// Label is the program's name as a product writes it.
func (kind Kind) Label() string {
	switch kind {
	case Zellij:
		return "Zellij"
	case Herdr:
		return "Herdr"
	}
	return "tmux"
}

// Session is one multiplexer session as the program reports it. Fields the
// program does not report stay zero.
type Session struct {
	Name string
	// Windows counts tmux windows or Herdr workspaces; zero when unknown.
	Windows int
	// Attached is set while a client is attached: a tmux client, or the Zellij
	// session the listing marks current.
	Attached bool
	// Exited is a session whose server is gone: Zellij keeps it to resurrect,
	// Herdr keeps a stopped one's saved layout.
	Exited bool
	// Created is when the session started, for the programs that say so.
	Created time.Time
	// Age is how long ago Zellij says the session started, as it writes it.
	Age string
	// Active names the window the session shows, for tmux.
	Active string
}

// ErrNotInstalled reports that the program is not on the remote shell's path.
var ErrNotInstalled = errors.New("muxsession: program not installed")

// MaxNameBytes bounds the name a user may give a session.
const MaxNameBytes = 128

// ValidName reports whether name is safe to give a session: not empty, short,
// printable, and not shaped like an option.
func ValidName(name string) bool {
	return name != "" && len(name) <= MaxNameBytes && utf8.ValidString(name) &&
		!strings.HasPrefix(name, "-") && strings.TrimSpace(name) == name &&
		!strings.ContainsFunc(name, unicode.IsControl)
}

// ValidNameFor additionally rejects what the program itself rewrites or uses
// as a separator: tmux reads ':' and '.' in a target as window and pane parts.
func (kind Kind) ValidNameFor(name string) bool {
	if !ValidName(name) {
		return false
	}
	if kind == Tmux && strings.ContainsAny(name, ":.") {
		return false
	}
	return true
}

// quote is a POSIX single-quoted word.
func quote(word string) string {
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}

// pathFix puts the places a user installs a multiplexer in the path of a
// non-login command, which a server's default path often leaves out.
const pathFix = `PATH="$PATH:/usr/local/bin:/opt/homebrew/bin:$HOME/.local/bin:$HOME/.cargo/bin:/snap/bin"; export PATH; `

// script wraps a POSIX script so any login shell, fish and csh included, runs
// it unchanged.
func script(body string) string {
	return "sh -c " + quote(pathFix+body)
}

// missingMarker is the first line a listing writes when the program is absent.
const missingMarker = "motty:missing"

// statusMarker starts the line a listing writes after the program's own
// output: the program's exit status. The lines after it are what the program
// wrote to its error output, each behind stderrMarker. A listing without the
// status line was cut short.
const (
	statusMarker = "motty:status "
	stderrMarker = "motty:stderr "
)

// listed runs a listing command so its exit status and error output reach
// ReadList apart from the sessions: the program's output passes through, and
// its status and error output are kept for the trailer.
func listed(command string) string {
	return "{ e=$(" + command + " 2>&1 >&3 3>&-); s=$?; } 3>&1; "
}

// trailer writes, after the program's output, the status line and the first
// lines of the error output that listed kept.
const trailer = `printf '\n` + statusMarker + `%s\n' "$s"; ` +
	`[ -z "$e" ] || printf '%s\n' "$e" | head -n 5 | sed 's/^/` + stderrMarker + `/'; exit 0`

// ListCommand is the command whose output ReadList reads. It exits 0 whatever
// the program does; ReadList tells an empty list from a failed one.
func (kind Kind) ListCommand() string {
	program := kind.Program()
	guard := "command -v " + program + " >/dev/null 2>&1 || { echo " + missingMarker + "; exit 0; }; "
	switch kind {
	case Zellij:
		// Zellij before --no-formatting refuses the flag, and then lists nothing:
		// list again without it. Only that refusal lists again; a Zellij that
		// listed its sessions and then failed has already printed them.
		return script(guard + listed("zellij list-sessions --no-formatting") +
			`case "$s:$e" in 0:*) ;; *--no-formatting*) ` + listed("zellij list-sessions") + `;; esac; ` + trailer)
	case Herdr:
		return script(guard + listed("herdr session list --json") + trailer)
	}
	// -u keeps tmux in UTF-8 mode whatever the remote locale: in a non-UTF-8
	// locale tmux replaces the tab separators and every non-ASCII character in
	// the format output with '_', which would hide sessions or garble names.
	return script(guard + listed(`tmux -u list-sessions -F '#{session_name}	#{session_windows}	#{session_attached}	#{session_created}	#{window_name}'`) + trailer)
}

// Listing is what one run of ListCommand says about a host's sessions.
type Listing struct {
	Sessions []Session
	// Complete reports that the program answered for every session it has: a
	// name the list does not hold is a session the host does not have. A list
	// that failed, or was cut short, is not complete, and decides nothing about
	// a session it does not hold.
	Complete bool
	// Problem is the first line of what the program wrote to its error output
	// when the list is not complete, if it wrote anything.
	Problem string
}

// ReadList reads the output of ListCommand. A program that exits with an error
// is not an empty list, except when its error is how it says there are no
// sessions: tmux with no server running, Zellij with no active sessions.
func ReadList(kind Kind, output []byte) (Listing, error) {
	text := string(output)
	if first, _, _ := strings.Cut(strings.TrimSpace(text), "\n"); strings.TrimSpace(first) == missingMarker {
		return Listing{}, ErrNotInstalled
	}
	body, status, stderr, ended := splitListing(text)
	if !ended {
		sessions, _ := ParseList(kind, []byte(body))
		return Listing{Sessions: sessions}, nil
	}
	if status != 0 {
		if kind.saysEmpty(body + "\n" + stderr) {
			return Listing{Complete: true}, nil
		}
		sessions, _ := ParseList(kind, []byte(body))
		problem, _, _ := strings.Cut(strings.TrimSpace(stderr), "\n")
		if problem == "" {
			problem = "exit status " + strconv.Itoa(status)
		}
		return Listing{Sessions: sessions, Problem: strings.TrimSpace(problem)}, nil
	}
	sessions, err := ParseList(kind, []byte(body))
	if err != nil {
		return Listing{}, err
	}
	return Listing{Sessions: sessions, Complete: true}, nil
}

// splitListing parts a listing into the program's output, its exit status and
// its error output. ended is false when the status line is missing.
func splitListing(text string) (body string, status int, stderr string, ended bool) {
	lines := strings.Split(text, "\n")
	at := -1
	for index := len(lines) - 1; index >= 0; index-- {
		line := strings.TrimRight(lines[index], "\r")
		if code, ok := strings.CutPrefix(line, statusMarker); ok {
			if value, err := strconv.Atoi(code); err == nil {
				at, status = index, value
				break
			}
		}
	}
	if at < 0 {
		return text, 0, "", false
	}
	var errLines []string
	for _, line := range lines[at+1:] {
		if rest, ok := strings.CutPrefix(strings.TrimRight(line, "\r"), stderrMarker); ok {
			errLines = append(errLines, rest)
		}
	}
	return strings.Join(lines[:at], "\n"), status, strings.Join(errLines, "\n"), true
}

// saysEmpty reports whether a program that exited with an error said that it
// has no sessions. tmux says it has no server, which holds no sessions: the
// socket is gone, or nothing answers on it. A socket it may not open is an
// error, not an empty list.
func (kind Kind) saysEmpty(said string) bool {
	switch kind {
	case Tmux:
		return strings.Contains(said, "no server running on") ||
			strings.Contains(said, "error connecting to") && strings.Contains(said, "(No such file or directory)")
	case Zellij:
		return strings.Contains(said, "No active zellij sessions")
	}
	return false
}

// ParseList reads the sessions in a program's own listing output. A line it
// cannot read is skipped, so a newer program's extra output does not hide the
// sessions it understood.
func ParseList(kind Kind, output []byte) ([]Session, error) {
	text := strings.TrimSpace(string(output))
	if first, _, _ := strings.Cut(text, "\n"); strings.TrimSpace(first) == missingMarker {
		return nil, ErrNotInstalled
	}
	switch kind {
	case Zellij:
		return parseZellij(text), nil
	case Herdr:
		return parseHerdr([]byte(text))
	}
	return parseTmux(text), nil
}

func parseTmux(text string) []Session {
	var sessions []Session
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimRight(line, "\r")
		fields := strings.SplitN(line, "\t", 5)
		if len(fields) < 4 || fields[0] == "" {
			continue
		}
		windows, err := strconv.Atoi(fields[1])
		if err != nil {
			continue
		}
		attached, _ := strconv.Atoi(fields[2])
		session := Session{Name: fields[0], Windows: windows, Attached: attached > 0}
		if seconds, err := strconv.ParseInt(fields[3], 10, 64); err == nil && seconds > 0 {
			session.Created = time.Unix(seconds, 0)
		}
		if len(fields) == 5 {
			session.Active = fields[4]
		}
		sessions = append(sessions, session)
	}
	return sessions
}

var ansiEscape = regexp.MustCompile("\x1b\\[[0-9;?]*[ -/]*[@-~]")

func parseZellij(text string) []Session {
	var sessions []Session
	for _, line := range strings.Split(ansiEscape.ReplaceAllString(text, ""), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "No active") {
			continue
		}
		session := Session{Name: line}
		if name, rest, ok := strings.Cut(line, " [Created "); ok {
			session.Name = name
			age, tail, _ := strings.Cut(rest, "]")
			session.Age = strings.TrimSuffix(strings.TrimSpace(age), " ago")
			session.Exited = strings.Contains(tail, "EXITED")
			session.Attached = strings.Contains(tail, "(current)")
		}
		if session.Name != "" {
			sessions = append(sessions, session)
		}
	}
	return sessions
}

// herdrEntry is the part of a Herdr listing entry this package reads.
type herdrEntry struct {
	Name       string `json:"name"`
	Session    string `json:"session"`
	ID         string `json:"id"`
	State      string `json:"state"`
	Status     string `json:"status"`
	Running    *bool  `json:"running"`
	Workspaces *int   `json:"workspaces"`
}

// parseHerdr reads `herdr session list --json`, either a bare array or an
// object that wraps one under "sessions". The default session is the user's
// own workspace and is listed like any other.
func parseHerdr(data []byte) ([]Session, error) {
	if len(data) == 0 {
		return nil, nil
	}
	var entries []herdrEntry
	if err := json.Unmarshal(data, &entries); err != nil {
		var wrapped struct {
			Sessions []herdrEntry `json:"sessions"`
			Result   struct {
				Sessions []herdrEntry `json:"sessions"`
			} `json:"result"`
		}
		if err := json.Unmarshal(data, &wrapped); err != nil {
			return nil, err
		}
		entries = wrapped.Sessions
		if entries == nil {
			entries = wrapped.Result.Sessions
		}
	}
	sessions := make([]Session, 0, len(entries))
	for _, entry := range entries {
		name := cmp.Or(entry.Name, entry.Session, entry.ID)
		if name == "" {
			continue
		}
		session := Session{Name: name}
		switch state := strings.ToLower(entry.State + entry.Status); {
		case entry.Running != nil:
			session.Exited = !*entry.Running
		case state != "":
			session.Exited = strings.Contains(state, "stop") || strings.Contains(state, "exit")
		}
		if entry.Workspaces != nil {
			session.Windows = *entry.Workspaces
		}
		sessions = append(sessions, session)
	}
	return sessions, nil
}

// CanRename reports whether the program can rename the session. Zellij renames
// only through a running server, and Herdr has no rename.
func (kind Kind) CanRename(session Session) bool {
	switch kind {
	case Tmux:
		return true
	case Zellij:
		return !session.Exited
	}
	return false
}

// tmuxTarget sets shell variable t to the tmux -t target for session name.
// tmux 2.1 added the '=' prefix for exact session matching; older versions
// (such as tmux 1.8 on RHEL/CentOS 7) treat '=' literally and fail with
// "session not found: =<name>".
func tmuxTarget(name string) string {
	return `case "$(tmux -V 2>/dev/null)" in ` +
		`"tmux 0."*|"tmux 1."*|"tmux 2.0"|"tmux 2.0"[!0-9]*) t=` + quote(name) + ` ;; ` +
		`*) t=` + quote("="+name) + ` ;; esac; `
}

// RenameCommand renames session old to name. Callers check CanRename first.
func (kind Kind) RenameCommand(old, name string) string {
	switch kind {
	case Zellij:
		return script("zellij --session " + quote(old) + " action rename-session " + quote(name) + " 2>&1")
	case Herdr:
		return ""
	}
	return script(tmuxTarget(old) + `tmux rename-session -t "$t" ` + quote(name) + ` 2>&1`)
}

// EndCommand ends the session: the running one is stopped, and one that has
// already ended is deleted so it no longer lists.
func (kind Kind) EndCommand(session Session) string {
	name := quote(session.Name)
	switch kind {
	case Zellij:
		if session.Exited {
			return script("zellij delete-session " + name + " 2>&1")
		}
		return script("zellij kill-session " + name + " 2>&1 && { zellij delete-session " + name + " >/dev/null 2>&1; true; }")
	case Herdr:
		if session.Exited {
			return script("herdr session delete " + name + " 2>&1")
		}
		return script("herdr session stop " + name + " 2>&1")
	}
	return script(tmuxTarget(session.Name) + `tmux kill-session -t "$t" 2>&1`)
}

// AttachCommand is the command a terminal runs to open the session, bringing
// back an ended Zellij or Herdr one.
func (kind Kind) AttachCommand(name string) string {
	switch kind {
	case Zellij:
		return script("exec zellij attach " + quote(name))
	case Herdr:
		return script("exec herdr session attach " + quote(name))
	}
	return script(tmuxTarget(name) + `exec tmux attach-session -t "$t"`)
}

// NewCommand is the command a terminal runs to create a session and open it.
// An empty name lets the program choose one.
func (kind Kind) NewCommand(name string) string {
	switch kind {
	case Zellij:
		if name == "" {
			return script("exec zellij")
		}
		return script("exec zellij attach --create " + quote(name))
	case Herdr:
		if name == "" {
			return script("exec herdr")
		}
		return script("exec herdr --session " + quote(name))
	}
	if name == "" {
		return script("exec tmux new-session")
	}
	return script("exec tmux new-session -A -s " + quote(name))
}
