package sshconn

import (
	"bytes"
	"context"
	"errors"
	"path"
	"slices"
	"strconv"
	"strings"

	"motty/internal/shellkind"
)

const shellIntegrationProbe = `printf '\036motty-shell:%s\037\n' "$SHELL"`

// shellRZProbe asks whether rz is on the login account's path, for uploading
// files dropped on a terminal as the shell's own user.
const shellRZProbe = `command -v rz`

// shellProbe asks the login shell which family it belongs to. It is one portable
// command on purpose: Windows OpenSSH runs exec requests through cmd.exe, which
// executes only the first line of a multiline command. The integration path is
// asked for separately, only after the shell is known to be POSIX.
const shellProbe = shellkind.Probe

// ErrIntegrationUnavailable reports that the shell integration's own command
// sessions cannot be used on this connection: the host is kept to its
// interactive session, or the server's banner is not a recognized
// implementation. The caller can still reach the shell over the pty; see
// PtyDirectoryIntegration.
var ErrIntegrationUnavailable = errors.New("sshconn: shell integration needs a command session")

// ErrIntegrationUnsupported reports that the shell is reachable over the pty but
// not one whose integration the uploaded script installs (anything but Bash and
// Zsh). It is distinct from ErrIntegrationUnavailable: the server permits
// command sessions, the shell itself is what the integration does not cover.
var ErrIntegrationUnsupported = errors.New("sshconn: shell does not support integration")

// MaxUserRCSize bounds the combined user shell profile scripts uploaded
// alongside the shell integration so login injection and hot reload stay fast
// and bounded.
const MaxUserRCSize = 128 << 10

// MaxUserRCUploadSize bounds the complete uploaded user-rc batch including
// Motty's own MOTTY_HOST_* context exports and trailing newlines so a single
// MaxUserRCSize user script still uploads cleanly.
const MaxUserRCUploadSize = MaxUserRCSize + 4<<10

// ErrUserRCTooLarge reports that the combined user shell scripts exceed MaxUserRCSize.
var ErrUserRCTooLarge = errors.New("sshconn: user rc payload exceeds size limit")

// ErrUserRCInvalid reports that a user shell script contains null bytes and
// cannot be sourced as a shell script.
var ErrUserRCInvalid = errors.New("sshconn: user rc payload contains null bytes")

// ProbeShell learns the server's login shell over a command session. It must be
// called only after the interactive shell session is open: on the first session
// of a connection it would consume the login message (ADR 0025). A gateway whose
// banner does not name a full server is not asked at all, and a refusal is
// reported to the connection the way every optional probe is.
func (conn *Conn) ProbeShell(ctx context.Context) (path string, kind shellkind.Kind) {
	path, kind, _ = conn.ProbeShellResult(ctx)
	return path, kind
}

// ProbeShellResult is ProbeShell that also reports why it could not answer:
// ErrIntegrationUnavailable when the connection has no command session to ask
// on, and the probe's own error when the server refused or never answered it.
// Callers use that to tell an unreachable integration apart from an unreachable
// shell: the first can still be typed into the pty, the second cannot.
func (conn *Conn) ProbeShellResult(ctx context.Context) (path string, kind shellkind.Kind, err error) {
	if conn.commandSessionsDisabled() || !standardImplementation(conn.Status().ServerVersion) {
		return "", shellkind.Unknown, ErrIntegrationUnavailable
	}
	probes := conn.probeState()
	probes.begin()
	data, err := conn.RunCommand(ctx, shellProbe, 4096)
	conn.endProbeCommand(probeOutcome(ctx, conn.ctx, err))
	if err != nil {
		return "", shellkind.Unknown, err
	}
	kind = shellkind.ParseProbe(string(data))
	if kind != shellkind.POSIX {
		return "", kind, nil
	}
	probes.begin()
	data, err = conn.RunCommand(ctx, shellIntegrationProbe, 4096)
	conn.endProbeCommand(probeOutcome(ctx, conn.ctx, err))
	if err != nil {
		return "", kind, err
	}
	_, value, ok := strings.Cut(string(data), "\x1emotty-shell:")
	if !ok {
		return "", kind, nil
	}
	shell, _, ok := strings.Cut(value, "\x1f")
	if !ok {
		return "", kind, nil
	}
	return shell, kind, nil
}

func validUnixUsername(user string) bool {
	if user == "" || len(user) > 64 || user[0] == '-' {
		return false
	}
	for i := 0; i < len(user); i++ {
		c := user[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.') {
			return false
		}
	}
	return true
}

// ProbeUserShell learns the login shell configured for user on a standard POSIX
// server over a command session. It returns an empty string when the server is
// not a standard POSIX host, the user name is invalid, or the account database
// does not name an absolute shell path.
func (conn *Conn) ProbeUserShell(ctx context.Context, user string) string {
	if !validUnixUsername(user) || conn.commandSessionsDisabled() || !standardImplementation(conn.Status().ServerVersion) {
		return ""
	}
	cmd := `_motty_s=$(getent passwd ` + shellQuote(user) + ` 2>/dev/null | cut -d: -f7); ` +
		`[ -n "$_motty_s" ] || _motty_s=$(awk -F: -v u=` + shellQuote(user) + ` '$1==u {print $7; exit}' /etc/passwd 2>/dev/null); ` +
		`printf '\036motty-shell:%s\037\n' "$_motty_s"`
	probes := conn.probeState()
	probes.begin()
	data, err := conn.RunCommand(ctx, cmd, 4096)
	conn.endProbeCommand(probeOutcome(ctx, conn.ctx, err))
	if err != nil {
		return ""
	}
	_, value, ok := strings.Cut(string(data), "\x1emotty-shell:")
	if !ok {
		return ""
	}
	shell, _, ok := strings.Cut(value, "\x1f")
	if !ok || !validStartDirectory(shell) {
		return ""
	}
	return shell
}

// RZAvailability is the outcome of asking the login account about rz.
type RZAvailability uint8

const (
	RZNotProbed RZAvailability = iota
	RZUnknown
	RZMissing
	RZAvailable
)

// ProbeRZ reports whether rz is on the login account's path. RZUnknown means
// there was no answer, for instance when a gateway refuses command sessions.
func (conn *Conn) ProbeRZ(ctx context.Context) RZAvailability {
	if conn.commandSessionsDisabled() || !standardImplementation(conn.Status().ServerVersion) {
		return RZUnknown
	}
	probes := conn.probeState()
	probes.begin()
	_, err := conn.RunCommand(ctx, shellRZProbe, 256)
	failure, answered := probeOutcome(ctx, conn.ctx, err)
	conn.endProbeCommand(failure, answered)
	if err == nil {
		return RZAvailable
	}
	if answered {
		return RZMissing
	}
	return RZUnknown
}

// IntegrationArgs is how a shell of this machine starts with directory and
// prompt reporting: run them with sh. The result is nil for a shell that is not
// a recognized absolute Bash or Zsh path, which then starts as itself.
func IntegrationArgs(shell, token string) []string {
	script := integrationScript(shell, token)
	if script == "" {
		return nil
	}
	return []string{"-c", script, "sh", shell}
}

// IntegrationReadyMarker ends an injected integration script. It is a private
// OSC string: the terminal drops it while the script's echo is hidden, and
// nothing else interprets it.
func IntegrationReadyMarker(token string) []byte {
	return []byte("\x1b]7777;motty-ready;" + token + "\x07")
}

// IntegrationRCFailMarker is printed before the ready marker when the uploaded
// user rc files could not be read by the running shell (a different user after
// su, or a removed temporary directory), so nothing was sourced.
func IntegrationRCFailMarker(token string) []byte {
	return []byte("\x1b]7777;motty-rc-fail;" + token + "\x07")
}

// IntegrationCleanupCommand returns the remote shell command that removes the
// temporary directory created for an activation line when the running shell
// could not delete it (for example after su to another user).
func IntegrationCleanupCommand(activationLine string) string {
	_, rest, ok := strings.Cut(activationLine, "\n_motty_d=")
	if !ok {
		return ""
	}
	quotedDir, _, ok := strings.Cut(rest, `; if [ -r "$_motty_d/load" ]; then `)
	if !ok || !strings.HasPrefix(quotedDir, "'/") || !strings.HasSuffix(quotedDir, "'") {
		return ""
	}
	dir := strings.ReplaceAll(quotedDir[1:len(quotedDir)-1], `'\''`, `'`)
	if !validStartDirectory(dir) || !strings.HasPrefix(path.Base(dir), "motty-shell.") || shellQuote(dir) != quotedDir {
		return ""
	}
	return "command rm -rf -- " + shellQuote(dir)
}

// integrationSuffix binds an OSC 133 report to the shell this connection
// started. The terminal parser accepts a report only with this suffix.
const integrationSuffix = ";motty="

// IntegrationCommandStartMarker reports the start of a command line, as the
// injected Bash and Zsh integration scripts print it. The token binds the
// report to the shell this connection started, so a program cannot fake it.
func IntegrationCommandStartMarker(token string) []byte {
	return []byte("\x1b]133;C" + integrationSuffix + token + "\x07")
}

// UploadIntegration writes the shell integration (and optional user rc scripts)
// to private temporary files on the server and returns the short line that
// activates them in the running shell. The files go over a command session, not
// the pty: a terminal's canonical input buffer is a few kilobytes, and a script
// typed into it would be truncated. The activation line is small enough for the
// pty and is history guarded:
//
//   - Bash turns history off before sourcing the file, restores it afterwards
//     and removes the one line Bash recorded before the guard ran.
//   - Zsh pushes an anonymous history list and pops it after the file.
//
// The file starts the shell in directory when it names an existing absolute
// path, and removes the temporary directory in the activation line.
func (conn *Conn) UploadIntegration(ctx context.Context, shellPath, token, directory string, userScripts [][]byte) (string, error) {
	name := path.Base(shellPath)
	if !validIntegrationToken(token) || (name != "bash" && name != "zsh") {
		return "", ErrIntegrationUnsupported
	}
	scripts, err := normalizeUserScripts(userScripts)
	if err != nil {
		return "", err
	}
	start := ""
	if validStartDirectory(directory) {
		start = "cd -- " + shellQuote(directory) + " 2>/dev/null\n"
	}
	var body string
	if name == "bash" {
		body = "_motty_runtime=$(mktemp -d \"${TMPDIR:-/tmp}/motty-inject.XXXXXXXX\") || _motty_runtime=\n" +
			start + bashWithoutAllexport(bashHooks(directoryReportFunction(false), false)+"\n"+firstPromptEraseBash) + "\n"
	} else {
		body = start + zshIntegration(directoryReportFunction(true)) + "\n" + firstPromptEraseZsh + "\n"
	}
	body = strings.ReplaceAll(body, "__MOTTY_INPUT_TOKEN__", token)
	body = strings.ReplaceAll(body, "__MOTTY_SUFFIX__", integrationSuffix+token)
	return conn.uploadAndActivate(ctx, name, token, body, scripts)
}

// UploadUserRC writes user rc scripts and a minimal post-reload hook fixup to a
// private temporary directory on the server and returns the short line that
// reloads them inside an already-integrated Bash or Zsh session without
// reinstalling the full shell integration hooks.
func (conn *Conn) UploadUserRC(ctx context.Context, shellPath, token string, userScripts [][]byte) (string, error) {
	name := path.Base(shellPath)
	if !validIntegrationToken(token) || (name != "bash" && name != "zsh") {
		return "", ErrIntegrationUnsupported
	}
	scripts, err := normalizeUserScripts(userScripts)
	if err != nil {
		return "", err
	}
	if len(scripts) == 0 {
		return "", nil
	}
	post := strings.ReplaceAll(userRCPostScript(name), "__MOTTY_SUFFIX__", integrationSuffix+token)
	return conn.uploadAndActivate(ctx, name, token, post, scripts)
}

func normalizeUserScripts(scripts [][]byte) ([][]byte, error) {
	var out [][]byte
	total := 0
	for _, raw := range scripts {
		if len(raw) == 0 {
			continue
		}
		if bytes.IndexByte(raw, 0) >= 0 {
			return nil, ErrUserRCInvalid
		}
		norm := bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
		if norm[len(norm)-1] != '\n' {
			norm = append(bytes.Clone(norm), '\n')
		}
		total += len(norm)
		if total > MaxUserRCUploadSize {
			return nil, ErrUserRCTooLarge
		}
		out = append(out, norm)
	}
	return out, nil
}

func buildMultiScriptUpload(initBody string, scripts [][]byte) (string, []byte, []string) {
	if len(scripts) == 0 {
		upload := `d=$(mktemp -d "${TMPDIR:-/tmp}/motty-shell.XXXXXXXX") || exit 1; chmod 700 "$d"; printf '%s\n' "$d"; umask 077; cat > "$d/init"`
		return upload, []byte(initBody), nil
	}
	var cmd strings.Builder
	cmd.WriteString("d=$(mktemp -d \"${TMPDIR:-/tmp}/motty-shell.XXXXXXXX\") || exit 1\n")
	cmd.WriteString("chmod 700 \"$d\"\n")
	cmd.WriteString("umask 077\n")
	delim := "MOTTY_INIT_EOF"
	for strings.Contains(initBody, delim) {
		delim += "_"
	}
	cmd.WriteString("cat > \"$d/init\" <<'")
	cmd.WriteString(delim)
	cmd.WriteString("' || { command rm -rf -- \"$d\"; exit 1; }\n")
	cmd.WriteString(strings.TrimRight(initBody, "\n"))
	cmd.WriteByte('\n')
	cmd.WriteString(delim)
	cmd.WriteByte('\n')
	files := make([]string, len(scripts))
	for i := range scripts {
		files[i] = "rc_" + strconv.Itoa(i)
	}
	var stdin []byte
	if len(scripts) == 1 {
		cmd.WriteString("cat > \"$d/rc_0\" || { command rm -rf -- \"$d\"; exit 1; }\n")
		stdin = scripts[0]
	} else {
		sep := "___MOTTY_RC_SPLIT___"
		for slices.ContainsFunc(scripts, func(s []byte) bool { return bytes.Contains(s, []byte(sep)) }) {
			sep += "_"
		}
		var buf bytes.Buffer
		for i, s := range scripts {
			if i > 0 {
				buf.WriteString(sep)
				buf.WriteByte('\n')
			}
			buf.Write(s)
		}
		stdin = buf.Bytes()
		cmd.WriteString("awk -v d=\"$d\" -v sep='")
		cmd.WriteString(sep)
		cmd.WriteString("' 'BEGIN{n=0;f=d\"/rc_0\"} $0==sep{close(f);n++;f=d\"/rc_\"n;next} {print > f}' || { command rm -rf -- \"$d\"; exit 1; }\n")
	}
	cmd.WriteString("cat > \"$d/load\" <<'MOTTY_LOAD_EOF' || { command rm -rf -- \"$d\"; exit 1; }\n")
	for _, rc := range files {
		cmd.WriteString(". \"$_motty_d/")
		cmd.WriteString(rc)
		cmd.WriteString("\"\n")
	}
	cmd.WriteString(". \"$_motty_d/init\"\n")
	cmd.WriteString("MOTTY_LOAD_EOF\n")
	cmd.WriteString("printf '%s\\n' \"$d\"")
	return cmd.String(), stdin, files
}

func (conn *Conn) uploadAndActivate(ctx context.Context, name, token, initBody string, scripts [][]byte) (string, error) {
	upload, input, rcFiles := buildMultiScriptUpload(initBody, scripts)
	probes := conn.probeState()
	probes.begin()
	output, err := conn.RunCommandInput(ctx, upload, input, 4096)
	conn.endProbeCommand(probeOutcome(ctx, conn.ctx, err))
	if err != nil {
		return "", err
	}
	dir := strings.TrimSpace(string(output))
	if !validStartDirectory(dir) {
		return "", errors.New("sshconn: integration upload returned no directory")
	}
	return integrationActivation(name, token, dir+"/init", rcFiles, dir), nil
}

func userRCPostScript(name string) string {
	switch name {
	case "bash":
		return `case $- in *a*) _motty_ae=1; set +a ;; *) _motty_ae= ;; esac
if declare -F __motty_report >/dev/null 2>&1; then
    _motty_pc_flags=$(declare -p PROMPT_COMMAND 2>/dev/null)
    _motty_pc_flags=${_motty_pc_flags#declare -}
    _motty_pc_flags=${_motty_pc_flags%% *}
    _motty_ps1_flags=$(declare -p PS1 2>/dev/null)
    _motty_ps1_flags=${_motty_ps1_flags#declare -}
    _motty_ps1_flags=${_motty_ps1_flags%% *}
    _motty_rep='${_motty_active:+__motty_report}'
    _motty_arm_pat='${_motty_active:+__motty_arm}'
    if [[ $_motty_pc_flags != *r* ]]; then
        case $(declare -p PROMPT_COMMAND 2>/dev/null) in
            'declare -a '*)
                _motty_pc_new=()
                for _motty_pc_item in "${PROMPT_COMMAND[@]}"; do
                    case $_motty_pc_item in
                        '${_motty_active:+__motty_command_finished}'|'${_motty_active:+__motty_report}') ;;
                        *) _motty_pc_new+=("$_motty_pc_item") ;;
                    esac
                done
                PROMPT_COMMAND=('${_motty_active:+__motty_command_finished}' "${_motty_pc_new[@]}" '${_motty_active:+__motty_report}')
                unset _motty_pc_new _motty_pc_item
                ;;
            *)
                case ${PROMPT_COMMAND-} in
                    *"$_motty_rep"|*"$_motty_rep"$'\n'"$_motty_arm_pat") ;;
                    *__motty_report*)
                        PROMPT_COMMAND=${PROMPT_COMMAND//"$_motty_rep"/:}
                        PROMPT_COMMAND=${PROMPT_COMMAND}$'\n'"$_motty_rep"
                        ;;
                    *)
                        PROMPT_COMMAND='${_motty_active:+__motty_command_finished}'$'\n'${PROMPT_COMMAND:+$PROMPT_COMMAND$'\n'}"$_motty_rep"
                        ;;
                esac
                ;;
        esac
    elif [[ $_motty_ps1_flags != *r* ]]; then
        case $PS1 in
            *__motty_report*) ;;
            *) PS1='\[$(__motty_command_finished; __motty_report)\]'$PS1$_motty_prompt_marker ;;
        esac
    fi
    # Put back the command-start report a profile may have dropped: PS0 on Bash
    # 4.4+, or the DEBUG-trap arming entries in PROMPT_COMMAND before that.
    if declare -F __motty_arm >/dev/null 2>&1; then
        if [[ $_motty_pc_flags != *r* && $(declare -p PROMPT_COMMAND 2>/dev/null) != 'declare -a '* ]]; then
            case ${PROMPT_COMMAND-} in
                *"$_motty_arm_pat") ;;
                *__motty_arm*)
                    PROMPT_COMMAND=${PROMPT_COMMAND//"$_motty_arm_pat"/:}
                    PROMPT_COMMAND=${PROMPT_COMMAND}$'\n'"$_motty_arm_pat"
                    ;;
                *)
                    PROMPT_COMMAND='${_motty_active:+__motty_disarm}'$'\n'${PROMPT_COMMAND:+$PROMPT_COMMAND$'\n'}"$_motty_arm_pat"
                    ;;
            esac
        fi
    elif (( BASH_VERSINFO[0] > 4 || (BASH_VERSINFO[0] == 4 && BASH_VERSINFO[1] >= 4) )); then
        case ${PS0-} in
            *$'\e]133;C__MOTTY_SUFFIX__\a'*) ;;
            *) PS0=$'\e]133;C__MOTTY_SUFFIX__\a'${PS0-} ;;
        esac
    fi
    unset _motty_pc_flags _motty_ps1_flags _motty_rep _motty_arm_pat
fi
if [[ -n ${_motty_first_prompt_erase-} ]]; then
    PS1=${PS1/"$_motty_first_prompt_erase"/}
fi
` + firstPromptEraseBash + `
[[ -z $_motty_ae ]] || set -a
unset _motty_ae
`
	case "zsh":
		return `case $- in *a*) _motty_ae=1; set +a ;; *) _motty_ae= ;; esac
typeset -ga precmd_functions preexec_functions
# A profile that redefines precmd drops the command-finished report: wrap the
# new one the way the full integration does, but never wrap our own wrapper.
if (( $+functions[__motty_command_finished] )); then
    if (( ! $+functions[precmd] )); then
        precmd() { __motty_command_finished; return 0; }
    elif [[ ${functions[precmd]} != *__motty_command_finished* ]]; then
        functions -c precmd __motty_user_precmd
        precmd() { __motty_command_finished; __motty_user_precmd; }
    fi
fi
for _motty_hook in __motty_report __motty_zsh_suggestion_color __motty_prompt_sp; do
    if (( $+functions[$_motty_hook] )); then
        precmd_functions=(${precmd_functions:#$_motty_hook} $_motty_hook)
    fi
done
unset _motty_hook
if (( $+functions[__motty_command_start] )); then
    preexec_functions=(__motty_command_start ${preexec_functions:#__motty_command_start})
fi
if [[ -n ${_motty_first_prompt_erase-} ]]; then
    PS1=${PS1/"$_motty_first_prompt_erase"/}
fi
if [[ -n ${_motty_prompt_sp_restore-} ]]; then
    unset _motty_prompt_sp_restore
    [[ -n ${_motty_prompt_sp_was-} ]] && setopt PROMPT_SP
    unset _motty_prompt_sp_was
fi
` + firstPromptEraseZsh + `
[[ -z $_motty_ae ]] || set -a
unset _motty_ae
`
	}
	return ""
}

// integrationEchoTag starts the activation line, after its leading space. The
// terminal matches it when the line's echo arrives only after its hidden window
// has closed (a link that delivered the line past the window's deadline), so
// the echo is still recognized as ours and not shown.
const integrationEchoTag = ": motty-"

// IntegrationEchoTag identifies the activation line's echo: the same token
// binds it to this shell, as the ready marker does. A shell echoes the tag as
// ordinary text, so it survives whatever the line editor draws around it.
func IntegrationEchoTag(token string) []byte { return []byte(integrationEchoTag + token) }

// integrationActivation is the short, history-guarded line written into the
// running shell. The ready marker is on the last line that is still under the
// history guard, so restoring history can never record it. The cleanup names
// rm through command: the line runs in the user's shell, where an alias or a
// function named rm would otherwise stand in for deleting the private
// directory (issue #1814). Each rcFile is sourced before init so a return inside
// one profile never skips later profiles or Motty's integration, and any user
// PROMPT_COMMAND/precmd/PS1 changes are wrapped cleanly.
func integrationActivation(name, token, initFile string, rcFiles []string, dir string) string {
	ready := "printf '\\033]7777;motty-ready;" + token + "\\007'"
	// One line, read while history is off: sourcing, cleanup, dropping the one
	// guard line the shell recorded, restoring the user's history, and the ready
	// marker. Bash may prompt between physical lines, so keeping the install on
	// one line leaves at most one prompt before the marker.
	install := ". " + shellQuote(initFile) + "; command rm -rf -- " + shellQuote(dir)
	if len(rcFiles) > 0 {
		// A shell that cannot read the files (another user after su, or a
		// removed directory) sources nothing; say so before the ready marker
		// instead of letting the reload look successful. Keep the activation line
		// constant-length by delegating the per-file source list to $d/load so
		// macOS's 1024-byte PTY canonical buffer never truncates it.
		quotedDir := shellQuote(dir)
		install = "_motty_d=" + quotedDir +
			`; if [ -r "$_motty_d/load" ]; then . "$_motty_d/load"; else _motty_rc_fail=1; fi; command rm -rf -- ` + quotedDir +
			` 2>/dev/null; if [ -n "${_motty_rc_fail-}" ]; then printf '\033]7777;motty-rc-fail;` + token + `\007'; fi; unset _motty_rc_fail _motty_d`
	}
	// The tag is a no-op command whose only purpose is the echo above; it runs
	// before the history guard, under the same first line.
	tag := integrationEchoTag + token + "; "
	switch name {
	case "bash":
		// The first line turns history off; the shell records it before it
		// runs. The last entry is deleted only when it is that line, so a shell
		// that never recorded it (HISTCONTROL=ignorespace) keeps its history.
		prune := `_motty_hist=$(HISTTIMEFORMAT= history 1); case $_motty_hist in *"_motty_hist_on="*) history -d "$(printf '%s\n' "$_motty_hist" | awk '{print $1}')" 2>/dev/null ;; esac; set -o history; unset _motty_hist`
		return " " + tag + "_motty_hist_on=; if [[ -o history ]]; then _motty_hist_on=1; set +o history; fi\n" +
			install + "; if [[ -n ${_motty_hist_on-} ]]; then " + prune + "; fi; unset _motty_hist_on; " + ready + "\n"
	case "zsh":
		// The leading space lets a shell with HIST_IGNORE_SPACE keep the one
		// line it records out of its history; Zsh offers no entry deletion.
		return " " + tag + "fc -p 2>/dev/null\n" + install + "; [[ -n ${ZSH_VERSION-} ]] && " + ready + "; fc -P 2>/dev/null\n"
	}
	return ""
}

// ptyDirectoryInstall is the reporting hook the pty-only integration installs.
// It is written to be parsed by both Bash and Zsh without naming either in
// advance: the shell test in its last line picks the hook that shell has, and
// the branch the other shell would take is never run. It reports the folder with
// OSC 7 on every prompt, percent-encoding the path the way the uploaded script
// does, and clears the hidden injection line's leftover from the first prompt.
// It does not report the command/prompt markers, which the uploaded file adds;
// a pty-only shell follows the folder but does not get their extra behaviour.
const ptyDirectoryInstall = `__motty_encode_path() { local LC_ALL=C _motty_char _motty_hex _motty_i; _motty_path=; for ((_motty_i=0; _motty_i<${#1}; _motty_i++)); do _motty_char=${1:_motty_i:1}; case $_motty_char in [a-zA-Z0-9/._~-]) _motty_path=$_motty_path$_motty_char ;; *) printf -v _motty_hex '%%%02X' "'$_motty_char"; _motty_path=$_motty_path%${_motty_hex: -2} ;; esac; done; }
__motty_oscdir() { local _motty_status=$?; local _motty_path=; __motty_encode_path "$PWD"; printf '\033]__MOTTY_DIRECTORY__file://%s%s\007' "${HOSTNAME:-${HOST:-}}" "$_motty_path"; if [ -n "${_motty_first_prompt-}" ]; then PS1=$_motty_first_prompt_erase$PS1; unset _motty_first_prompt; __motty_theme_separator_hide; elif [ -n "${_motty_first_prompt_erase-}" ]; then PS1=${PS1/"$_motty_first_prompt_erase"/}; __motty_theme_separator_restore; fi; return "$_motty_status"; }
if [ -n "${BASH_VERSION-}" ]; then __motty_theme_separator_hide() { :; }; __motty_theme_separator_restore() { :; }; _motty_first_prompt_erase='\[\e]7777;motty-first-prompt\a\r\e[2K\]'; case ${PROMPT_COMMAND-} in *__motty_oscdir*) ;; *) PROMPT_COMMAND="__motty_oscdir${PROMPT_COMMAND:+;$PROMPT_COMMAND}" ;; esac; elif [ -n "${ZSH_VERSION-}" ]; then ` + promptThemeSeparator + `_motty_first_prompt_erase=$'%{\e]7777;motty-first-prompt\a\r\033[2K%}'; typeset -ga precmd_functions; case " ${precmd_functions[*]} " in *"__motty_oscdir"*) ;; *) precmd_functions+=(__motty_oscdir) ;; esac; fi; _motty_first_prompt=1`

// PtyDirectoryIntegration returns the line that installs folder reporting by
// typing it into the running shell, for a server that will not open the command
// session the uploaded integration needs (a bastion that permits only the
// interactive shell). It is the same history-guarded, output-hidden form the
// upload uses: the line disables history, installs the hook, drops the one line
// the shell recorded, restores history and ends with the private ready marker.
// The shell family is not probed first, so the hook itself branches on
// BASH_VERSION/ZSH_VERSION. A directory that names an existing absolute path is
// entered first, as the uploaded file does. It returns "" for a token that is
// not accepted.
func PtyDirectoryIntegration(token, directory string) string {
	return ptyDirectoryIntegration(token, directory, "7;")
}

// SubshellDirectoryIntegration reports only this child shell's directory.
// Never source a file owned by the SSH login account after switching users.
// Unlike an ordinary OSC 7 this report is bound to the owning session.
func SubshellDirectoryIntegration(token string) string {
	if token == "" {
		return ""
	}
	return ptyDirectoryIntegration(token, "", "777;motty-cwd;"+token+";su;")
}

func ptyDirectoryIntegration(token, directory, report string) string {
	if !validIntegrationToken(token) {
		return ""
	}
	start := ""
	if validStartDirectory(directory) {
		start = "cd -- " + shellQuote(directory) + " 2>/dev/null; "
	}
	ready := "printf '\\033]7777;motty-ready;" + token + "\\007'"
	prune := `_motty_hist=$(HISTTIMEFORMAT= history 1); case $_motty_hist in *"_motty_hist_on="*) history -d "$(printf '%s\n' "$_motty_hist" | awk '{print $1}')" 2>/dev/null ;; esac; set -o history; unset _motty_hist`
	guard := " " + integrationEchoTag + token + "; _motty_hist_on=; " +
		`if [ -n "${BASH_VERSION-}" ]; then if [[ -o history ]]; then _motty_hist_on=1; set +o history; fi; ` +
		`elif [ -n "${ZSH_VERSION-}" ]; then fc -p 2>/dev/null; _motty_hist_on=z; fi; `
	restore := `; if [ "${_motty_hist_on-}" = 1 ]; then ` + prune +
		`; elif [ "${_motty_hist_on-}" = z ]; then fc -P 2>/dev/null; fi; unset _motty_hist_on; ` + ready + "\n"
	// One physical line, terminated once at the end. An interactive line editor
	// that changes history state cannot reorder the rest of a line it has already
	// buffered as typeahead, as it could reorder later lines of a multi-line
	// paste; the hook's own semicolons keep the statements separate.
	install := strings.ReplaceAll(ptyDirectoryInstall, "\n", "; ")
	return guard + start + strings.Replace(install, "__MOTTY_DIRECTORY__", report, 1) + restore
}

// PtyShellIntegration returns PtyDirectoryIntegration for this connection and
// whether it is safe to type into the pty at all. Standard server
// implementations and recognized direct-session bastion proxies (such as OsmSSH)
// qualify: their pty is the target login shell, so a script typed into it runs.
// Unrecognized gateway banners, interactive-only hosts, and device consoles are
// not typed to, because their pty may be a menu or command line rather than a
// shell.
//
// The hook is Bash and Zsh syntax, and branches on those shells at run time so
// no family probe is needed. That is what a bastion whose pty is a Unix login
// shell needs, and it is only safe there: a Windows host's pty runs Windows
// PowerShell or cmd.exe, which cannot parse the line, so typing it would print
// the raw script and a parse error and leave the prompt broken (issue #2882).
// A Windows host is therefore never offered the hook and runs unintegrated when
// its probe could not answer; a host whose probe answered PowerShell or cmd.exe
// is integrated by the caller's own line, not this one.
func (conn *Conn) PtyShellIntegration(token, directory string) (string, bool) {
	status := conn.Status()
	if conn.commandSessionsDisabled() ||
		!ptyShellImplementation(status.ServerVersion) || status.System == SystemWindows {
		return "", false
	}
	line := PtyDirectoryIntegration(token, directory)
	return line, line != ""
}

// Only recognized Unix shells opt into the startup shim. The probe and shim
// never write commands to an already running interactive program.
func integrationCommand(shell string, tokens ...string) string {
	return integrationCommandIn(shell, "", tokens...)
}

// integrationCommandIn is integrationCommand for a shell that starts in
// directory. The path is the script's second argument, quoted like the shell's,
// never part of the script: it cannot be taken for code. A directory that is not
// absolute or holds control characters, or one the server no longer has, leaves
// the shell where it starts anyway.
func integrationCommandIn(shell, directory string, tokens ...string) string {
	script := integrationScript(shell, tokens...)
	if script == "" {
		return ""
	}
	command := "sh -c " + shellQuote(script) + " sh " + shellQuote(shell)
	if validStartDirectory(directory) {
		command += " " + shellQuote(directory)
	}
	return command
}

func shellQuote(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'" }

func validStartDirectory(directory string) bool {
	return strings.HasPrefix(directory, "/") && len(directory) <= 4096 &&
		strings.IndexFunc(directory, func(r rune) bool { return r < 0x20 || r == 0x7f }) < 0
}

// integrationScript is the sh program that starts shell, taken as its first
// argument, with reporting; empty when the shell or token is not accepted.
func integrationScript(shell string, tokens ...string) string {
	return integrationScriptWith(shell, false, tokens...)
}

// integrationScriptWith is integrationScript, optionally taking the DEBUG-trap
// path for command-start reports that only Bash before 4.4 needs, so that it can
// be tested on a current Bash.
func integrationScriptWith(shell string, forceTrap bool, tokens ...string) string {
	suffix := ""
	if len(tokens) > 0 && tokens[0] != "" {
		if !validIntegrationToken(tokens[0]) {
			return ""
		}
		suffix = integrationSuffix + tokens[0]
	}
	if !strings.HasPrefix(shell, "/") || strings.IndexFunc(shell, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
		return ""
	}
	name := path.Base(shell)
	if name != "bash" && name != "zsh" {
		return ""
	}
	return startScript(name, directoryReportFunction(name == "zsh"), suffix, forceTrap)
}

func validIntegrationToken(token string) bool {
	return len(token) <= 128 && strings.IndexFunc(token, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_')
	}) < 0
}

// startScript starts the shell in $1 ("bash" or "zsh") with a private startup
// that sources the user's own files and then reports through report. It ends
// with exec so the interactive shell replaces sh as the PTY session leader:
// otherwise sh stays as the session leader waiting on its child, defers the
// trapped SIGHUP when the PTY closes, and leaves foreground jobs orphaned
// (issue #2742). Both shells remove $_motty_dir themselves once initialized.
func startScript(name, report, suffix string, forceTrap bool) string {
	script := `if [ -n "${2-}" ]; then cd -- "$2" 2>/dev/null; fi
_motty_umask=$(umask)
umask 077
_motty_dir=$(mktemp -d "${TMPDIR:-/tmp}/motty-shell.XXXXXXXX") || { umask "$_motty_umask"; exec "$1" -l; }
# command: this shell inherits the user's exported rm function, if any.
trap 'command rm -rf -- "$_motty_dir"' 0
trap 'exit 129' HUP
trap 'exit 143' TERM
`
	if name == "bash" {
		script += "cat > \"$_motty_dir/bashrc\" <<'MOTTY_BASH'\n" + bashIntegration(report, forceTrap) + "\nMOTTY_BASH\n" +
			`umask "$_motty_umask"
MOTTY_SHELL_DIR=$_motty_dir
export MOTTY_SHELL_DIR
exec "$1" --rcfile "$_motty_dir/bashrc" -i
`
	} else {
		script += `cat > "$_motty_dir/.zshenv" <<'MOTTY_ENV'
_motty_runtime=$ZDOTDIR
_motty_user_zdotdir=$MOTTY_USER_ZDOTDIR
_motty_user_zdotdir_set=$MOTTY_USER_ZDOTDIR_SET
unset MOTTY_USER_ZDOTDIR MOTTY_USER_ZDOTDIR_SET
ZDOTDIR=$_motty_user_zdotdir
[[ -r "$ZDOTDIR/.zshenv" ]] && source "$ZDOTDIR/.zshenv"
_motty_user_zdotdir=${ZDOTDIR-$HOME}
ZDOTDIR=$_motty_runtime
MOTTY_ENV
for _motty_file in .zprofile .zshrc .zlogin; do
cat > "$_motty_dir/$_motty_file" <<'MOTTY_START'
ZDOTDIR=$_motty_user_zdotdir
# /etc/zshrc can derive HISTFILE from the private ZDOTDIR. Repair that default
# before the user's startup files choose their own history path.
if [[ ${HISTFILE-} == "$_motty_runtime/.zsh_history" ]]; then
    HISTFILE=$ZDOTDIR/.zsh_history
fi
MOTTY_START
printf '[[ -r "$ZDOTDIR/%s" ]] && source "$ZDOTDIR/%s"\n' "$_motty_file" "$_motty_file" >> "$_motty_dir/$_motty_file"
if [ "$_motty_file" != .zlogin ]; then
cat >> "$_motty_dir/$_motty_file" <<'MOTTY_NEXT'
_motty_user_zdotdir=${ZDOTDIR-$HOME}
ZDOTDIR=$_motty_runtime
MOTTY_NEXT
fi
done
cat >> "$_motty_dir/.zlogin" <<'MOTTY_ZSH'
` + zshIntegration(report) + `
` + firstPromptSPOffZsh + `
if [[ -z $_motty_user_zdotdir_set && $ZDOTDIR == $HOME ]]; then unset ZDOTDIR; fi
# command: the user's .zshrc may define an rm alias or function.
command rm -rf -- "$_motty_runtime"
unset _motty_runtime _motty_user_zdotdir _motty_user_zdotdir_set
MOTTY_ZSH
umask "$_motty_umask"
MOTTY_USER_ZDOTDIR=${ZDOTDIR-$HOME}
MOTTY_USER_ZDOTDIR_SET=${ZDOTDIR+x}
ZDOTDIR=$_motty_dir
export MOTTY_USER_ZDOTDIR MOTTY_USER_ZDOTDIR_SET ZDOTDIR
exec "$1" -l
`
	}
	script = strings.ReplaceAll(script, "__MOTTY_INPUT_TOKEN__", strings.TrimPrefix(suffix, integrationSuffix))
	return strings.ReplaceAll(script, "__MOTTY_SUFFIX__", suffix)
}

// WSLIntegrationScript is the sh program a WSL distribution runs to start its
// user's login shell with folder and prompt reporting. The folder it reports
// is the Windows path of the shell's folder, which wslpath makes of the Linux
// one, so a Windows program can open it: Windows Terminal's OSC 9;9, with the
// prompt markers bound to token. Before starting the shell it changes into the
// folder named by the environment variable startDirectory, a Linux path or a
// Windows one, when there is one and it exists. The result is empty for a
// token or variable name that is not accepted.
func WSLIntegrationScript(token, startDirectory string) string {
	if token == "" || !validIntegrationToken(token) || !validVariableName(startDirectory) {
		return ""
	}
	suffix := integrationSuffix + token
	return `_motty_cd=${` + startDirectory + `-}
unset ` + startDirectory + `
if [ -n "$_motty_cd" ]; then
    case $_motty_cd in
        /*) ;;
        *) _motty_cd=$(wslpath -u "$_motty_cd" 2>/dev/null) ;;
    esac
    if [ -n "$_motty_cd" ]; then cd -- "$_motty_cd" 2>/dev/null; fi
fi
unset _motty_cd
_motty_shell=$(getent passwd "$(id -u)" 2>/dev/null | cut -d: -f7)
[ -x "$_motty_shell" ] || _motty_shell=${SHELL-}
[ -x "$_motty_shell" ] || _motty_shell=/bin/sh
set -- "$_motty_shell"
case ${_motty_shell##*/} in
bash)
` + startScript("bash", wslReportFunction, suffix, false) + `;;
zsh)
` + startScript("zsh", wslReportFunction, suffix, false) + `;;
*)
    exec "$_motty_shell" -l
    ;;
esac
`
}

func validVariableName(name string) bool {
	if name == "" || len(name) > 64 {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if !(c >= 'A' && c <= 'Z' || c == '_' || i > 0 && c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

// wslReportFunction reports where the prompt is as a Windows path. wslpath is a
// process, so it runs only when the folder has changed. A path with a control
// character is not reported at all: it could end the report early and have the
// rest read as terminal output.
const wslReportFunction = `__motty_report() {
    local _motty_status=$?
    ` + reportAllexportOff + `
    __motty_input_report
    if [[ $PWD != "${_motty_wsl_pwd-}" ]]; then
        _motty_wsl_pwd=$PWD
        _motty_wsl_dir=$(wslpath -w "$PWD" 2>/dev/null)
        case $_motty_wsl_dir in
            *[[:cntrl:]]*) _motty_wsl_dir= ;;
        esac
    fi
    if [[ ${_motty_wsl_home_source-} != "$HOME" ]]; then
        _motty_wsl_home_source=$HOME
        _motty_wsl_home=$(wslpath -w "$HOME" 2>/dev/null)
    fi
    printf '\033]133;A__MOTTY_SUFFIX__\007'
    __motty_home_report "${_motty_wsl_home-}"
    if [[ -n ${_motty_wsl_dir-} ]]; then
        printf '\033]9;9;%s\007' "$_motty_wsl_dir"
    fi
    case $PS1 in
        *"$_motty_prompt_marker") ;;
        *) PS1=$PS1$_motty_prompt_marker ;;
    esac
    ` + reportAllexportRestore + `
    return "$_motty_status"
}`

// Share the byte encoder between cwd and token-bound home metadata, including
// Windows paths produced by wslpath. Neither value is evaluated as shell code.
const homeReportFunction = `__motty_encode_path() {
    local LC_ALL=C _motty_char _motty_hex _motty_i
    for ((_motty_i=0; _motty_i<${#1}; _motty_i++)); do
        _motty_char=${1:_motty_i:1}
        case $_motty_char in
            [a-zA-Z0-9/._~-]) _motty_path=$_motty_path$_motty_char ;;
            *) printf -v _motty_hex '%%%02X' "'$_motty_char"; _motty_path=$_motty_path%${_motty_hex: -2} ;;
        esac
    done
}
__motty_home_report() {
    [[ -n '__MOTTY_INPUT_TOKEN__' ]] || return 0
    local _motty_path=
    __motty_encode_path "$1"
    printf '\033]777;motty-home;__MOTTY_INPUT_TOKEN__;%s\007' "$_motty_path"
}
`

// firstPromptEraseBash and firstPromptEraseZsh arm the one-shot prefix the
// report function puts in front of the first prompt after injection. The
// terminal hides the activation line's echo, so the screen never saw the
// newline that ended that command line: without the prefix the redrawn prompt
// would land after the first one, and a terminal that erases the line itself
// would paint a frame with it empty (issue #960). The value is PS1 syntax, so
// it differs per shell; the report function applies it in the prompt's own
// write, which makes the replacement atomic, and drops it again before the
// next prompt.
//
// That drop cannot assume the prefix is still first in PS1: an activation
// (conda, virtualenv) between the two prompts prepends the environment name
// in front of it, and a front-only removal would never match, so the clear
// would stay in PS1 and wipe the environment name off every later prompt
// (issue #1121). The report function therefore removes the first occurrence
// anywhere in PS1.
//
// A virtualenv does more than move the clear: it snapshots PS1 and restores
// that snapshot on deactivate, so a copy of the clear can come back long after
// the first prompt. The injected clear is therefore tagged with an inert OSC
// sequence and dropped on every prompt, not just the one after injection. The
// tag keeps a sequence the user had of their own from being mistaken for the
// injected one.
//
// Zsh additionally has to keep PROMPT_SP off for that prompt. With it on, zsh
// marks the partial line the hidden activation line left by writing a row of
// spaces from the cursor; the cursor is still after the first prompt, so the
// spaces wrap and the redrawn prompt lands on the next row, leaving the old
// one behind. The option is put back before the prompt after it.
const (
	firstPromptEraseBash = `_motty_first_prompt_erase='\[\e]7777;motty-first-prompt\a\r\e[2K\]'; _motty_first_prompt=1`
	firstPromptEraseZsh  = `_motty_first_prompt_erase=$'%{\e]7777;motty-first-prompt\a\r\033[2K%}'; _motty_first_prompt=1; ` + firstPromptSPOffZsh
)

// promptThemeSeparator holds the helpers that keep a prompt theme from taking
// the row Motty has to replace. Powerlevel10k prints the blank line that
// separates the command output from the prompt while PS1 expands, before the
// prompt text is written. Motty's erase is part of the prompt text, so that
// line arrives first: it erases the right half of the first prompt, moves the
// cursor to the next row, and the erase that follows clears that empty row
// instead. Half of the first prompt is left on screen and a second one appears
// below it (issue #3533).
//
// The theme prints that line from the index of its separator, and only when
// the separator has content, so pointing the index at an empty element of the
// theme's own array skips the line for the prompt that replaces the first one.
// The index is put back with the prompt after it, which is the first one the
// user sees with the theme's blank line again.
//
// This is Zsh-only: Powerlevel10k is a Zsh theme, and the helpers use Zsh
// parameter syntax (${+name}) that Bash rejects with "bad substitution"
// (issue #3552). Bash integration must not define or call them.
const promptThemeSeparator = `__motty_theme_separator_hide() { if (( ${+_p9k_empty_line_idx} )) && [[ -z ${_p9k_t[3]-} ]]; then _motty_theme_separator_index=$_p9k_empty_line_idx
        typeset -gi _p9k_empty_line_idx=3
        _motty_theme_separator_hidden=1
    fi; }
__motty_theme_separator_restore() { if [[ -n ${_motty_theme_separator_hidden-} ]]; then unset _motty_theme_separator_hidden
        typeset -gi _p9k_empty_line_idx=$_motty_theme_separator_index
        unset _motty_theme_separator_index
    fi; }
`

// firstPromptSPOffZsh keeps PROMPT_SP off for the next prompt only; the
// __motty_prompt_sp precmd hook puts the user's setting back after it. A shell
// the integration starts itself prints that prompt on a fresh line, so the mark
// has nothing to protect, and it is not safe to print: it is a row of spaces
// sized by the width the shell started with, and a terminal that is narrower by
// the time they arrive (the pane is still being laid out) wraps them and leaves
// a stray reverse-video % above the prompt.
const firstPromptSPOffZsh = `_motty_prompt_sp_was=; [[ -o prompt_sp ]] && _motty_prompt_sp_was=1; unsetopt prompt_sp; _motty_prompt_sp_hold=1`

// Encode bytes, not characters: file URI reserved characters and non-ASCII
// paths must round-trip through the terminal parser without shell evaluation.
// Only Zsh defines the prompt-theme helpers, so only its report calls them.
// bashIntegration does not define promptThemeSeparator precisely so that this
// hook can never reach a Bash prompt (issue #3552).
func directoryReportFunction(zsh bool) string {
	themeHide, themeRestore := "", ""
	if zsh {
		themeHide = "\n        __motty_theme_separator_hide"
		themeRestore = "\n        __motty_theme_separator_restore"
	}
	return `__motty_report() {
    local _motty_status=$?
    ` + reportAllexportOff + `
    __motty_input_report
    local _motty_path=
    __motty_encode_path "$PWD"
    printf '\033]133;A__MOTTY_SUFFIX__\007'
    __motty_home_report "$HOME"
    printf '\033]7;file://%s%s\007' "${HOSTNAME:-${HOST:-}}" "$_motty_path"
    if [[ -n ${_motty_first_prompt-} ]]; then
        PS1=$_motty_first_prompt_erase$PS1
        unset _motty_first_prompt` + themeHide + `
    elif [[ -n ${_motty_first_prompt_erase-} ]]; then
        PS1=${PS1/"$_motty_first_prompt_erase"/}` + themeRestore + `
    fi
    case $PS1 in
        *"$_motty_prompt_marker") ;;
        *) PS1=$PS1$_motty_prompt_marker ;;
    esac
    ` + reportAllexportRestore + `
    return "$_motty_status"
}`
}

func bashIntegration(report string, forceTrap bool) string {
	return bashIntegrationHead + bashWithoutAllexport(bashHooks(report, forceTrap))
}

// bashWithoutAllexport runs script with set -a (allexport) off and puts the
// user's setting back after it. A profile that turns allexport on and leaves it
// on would otherwise export everything the integration defines or changes:
// its functions and token-bearing variables, and PS0 and PS1 with the markers
// in them. A child shell (bash, su, sudo -s) then inherits prompts that call
// functions it does not have, such as the __systemd_osc_context_ps0 that
// systemd 258's /etc/profile.d hook puts in PS0, and prints "command not
// found" before every command; or it prints this shell's markers, bound to
// this shell's token, for commands this shell never ran.
func bashWithoutAllexport(script string) string {
	return "case $- in *a*) _motty_allexport=1; set +a ;; *) _motty_allexport= ;; esac\n" + script +
		"\n[[ -z $_motty_allexport ]] || set -a\nunset _motty_allexport"
}

// reportAllexportOff and reportAllexportRestore keep a prompt's own edits of
// PS1 from exporting it under set -a, for the same reason as
// bashWithoutAllexport. The report function runs on every prompt, so the switch
// is a test of $-, not a subshell.
const (
	reportAllexportOff     = `local _motty_allexport=; [[ $- != *a* ]] || { _motty_allexport=1; set +a; }`
	reportAllexportRestore = `[[ -z $_motty_allexport ]] || set -a`
)

// bashHooks is the part of the integration that installs the reporting into the
// current shell, without starting or sourcing anything. The startup wrapper
// puts it in a private rcfile; an SSH shell receives it by injection after it
// is already running (ADR 0025).
func bashHooks(report string, forceTrap bool) string {
	force := "0"
	if forceTrap {
		force = "1"
	}
	return inputEnvironmentFunction + homeReportFunction + commandFinishedFunction + report + strings.ReplaceAll(bashIntegrationTail, "__MOTTY_FORCE__", force)
}

const bashIntegrationHead = `_motty_runtime=$MOTTY_SHELL_DIR
unset MOTTY_SHELL_DIR
# A login shell reads /etc/profile and the first of these login profiles, and
# ~/.bashrc only when that profile sources it. Sourcing ~/.bashrc here as well
# would run the user's interactive startup twice.
[[ -r /etc/profile ]] && source /etc/profile
for _motty_profile in "$HOME/.bash_profile" "$HOME/.bash_login" "$HOME/.profile"; do
    if [[ -r $_motty_profile ]]; then source "$_motty_profile"; break; fi
done
`

// Run before user prompt hooks, which may replace the command's exit status.
// Return that status unchanged so the user's first hook still sees it.
const commandFinishedFunction = `__motty_command_finished() {
    local _motty_status=$?
    printf '\033]133;D;%s__MOTTY_SUFFIX__\007' "$_motty_status"
    return "$_motty_status"
}
`

const bashIntegrationTail = `
_motty_prompt_marker='\[\e]133;B__MOTTY_SUFFIX__\a\]'
# An exported PROMPT_COMMAND survives su/sudo into a shell that has none of
# these functions. Gate each injected entry on a non-exported flag so an
# inherited value expands to nothing there (no "command not found", $? and the
# user's own entries untouched) while this shell expands it to the real hook.
_motty_active=1
# With the flag exported, su's shell would inherit the gate switched on and the
# wrapped entries would run again. allexport is already off here, but a flag
# that came in through the environment would stay exported, so keep it local
# whatever the profile or the parent asked for.
export -n _motty_active
# A site audit hook can make PROMPT_COMMAND readonly, and assigning to it then
# fails whatever the profile asked for. The reports move into PS1's own command
# substitution, which Bash expands for every prompt: it runs in a subshell, so it
# can print the reports but keep no state between prompts. Command-start reports
# need that state on Bash before 4.4, so only the prompt and folder are reported
# there; PS0 still reports command starts where it exists.
_motty_pc_flags=$(declare -p PROMPT_COMMAND 2>/dev/null)
_motty_pc_flags=${_motty_pc_flags#declare -}
_motty_pc_flags=${_motty_pc_flags%% *}
_motty_ps1_flags=$(declare -p PS1 2>/dev/null)
_motty_ps1_flags=${_motty_ps1_flags#declare -}
_motty_ps1_flags=${_motty_ps1_flags%% *}
if [[ $_motty_pc_flags == *r* ]]; then
    if [[ $_motty_ps1_flags != *r* ]]; then
        shopt -s promptvars
        case $PS1 in
            *__motty_report*) ;;
            *) PS1='\[$(__motty_command_finished; __motty_report)\]'$PS1$_motty_prompt_marker ;;
        esac
    fi
else
    case $(declare -p PROMPT_COMMAND 2>/dev/null) in
        'declare -a '*)
            case " ${PROMPT_COMMAND[*]} " in
                *__motty_report*) ;;
                *) PROMPT_COMMAND=('${_motty_active:+__motty_command_finished}' "${PROMPT_COMMAND[@]}" '${_motty_active:+__motty_report}') ;;
            esac
            ;;
        *)
            case ${PROMPT_COMMAND-} in
                *__motty_report*) ;;
                *) PROMPT_COMMAND='${_motty_active:+__motty_command_finished}'$'\n'${PROMPT_COMMAND:+$PROMPT_COMMAND$'\n'}'${_motty_active:+__motty_report}' ;;
            esac
            ;;
    esac
fi
if (( __MOTTY_FORCE__ == 0 && (BASH_VERSINFO[0] > 4 || (BASH_VERSINFO[0] == 4 && BASH_VERSINFO[1] >= 4)) )); then
    case ${PS0-} in
        *$'\e]133;C__MOTTY_SUFFIX__\a'*) ;;
        *) PS0=$'\e]133;C__MOTTY_SUFFIX__\a'${PS0-} ;;
    esac
    printf '\033]133;C__MOTTY_SUFFIX__\007'
elif [[ $_motty_pc_flags != *r* ]]; then
    # No PS0 before Bash 4.4: report the start of a command line from a DEBUG
    # trap, which runs before every simple command. PROMPT_COMMAND ends by
    # arming it, and the first command after that reports once and disarms.
    # An empty Enter reruns PROMPT_COMMAND, whose first entry disarms again so
    # that its own commands never count. An array PROMPT_COMMAND (Bash 5.1+) is
    # not taken here; those versions have PS0.
    case $(declare -p PROMPT_COMMAND 2>/dev/null) in
        'declare -a '*) ;;
        *)
            __motty_disarm() { local _motty_status=$?; _motty_armed=0; return "$_motty_status"; }
            __motty_arm() { _motty_armed=1; }
            __motty_debug() {
                [[ ${_motty_armed-} == 1 && $BASH_COMMAND != *__motty_disarm* && -z ${COMP_POINT-} ]] || return 0
                _motty_armed=0
                printf '\033]133;C__MOTTY_SUFFIX__\007'
            }
            _motty_armed=0
            case ${PROMPT_COMMAND-} in
                *__motty_arm*) ;;
                *) PROMPT_COMMAND='${_motty_active:+__motty_disarm}'$'\n'${PROMPT_COMMAND:+$PROMPT_COMMAND$'\n'}'${_motty_active:+__motty_arm}' ;;
            esac
            # Keep the user's own DEBUG trap and run it first, so that it sees
            # the same $?, $_ and BASH_COMMAND as without us. trap -p is read
            # through a file because a command substitution is a subshell.
            trap -p DEBUG > "$_motty_runtime/debug-trap"
            _motty_trap=$(<"$_motty_runtime/debug-trap")
            __motty_unquote() { eval "set -- ${1#trap -- }"; _motty_trap=$1; }
            if [[ -n $_motty_trap ]]; then
                __motty_unquote "$_motty_trap"
                trap -- "$_motty_trap"$'\n''__motty_debug' DEBUG
            else
                trap -- '__motty_debug' DEBUG
            fi
            unset -f __motty_unquote
            unset _motty_trap
            printf '\033]133;C__MOTTY_SUFFIX__\007'
            ;;
    esac
fi
# command: the user's startup files may define an rm alias or function.
command rm -rf -- "$_motty_runtime"
unset _motty_runtime _motty_profile _motty_pc_flags _motty_ps1_flags`

func zshIntegration(report string) string {
	return inputEnvironmentFunction + homeReportFunction + commandFinishedFunction + promptThemeSeparator + report + zshIntegrationTail
}

const zshIntegrationTail = `
_motty_prompt_marker=$'%{\e]133;B__MOTTY_SUFFIX__\a%}'
typeset -ga precmd_functions
if (( $+functions[precmd] )); then
    # Copy the hook with its function flags, under a name the wrapper can call:
    # assigning the body alone loses flags and changes the $0 a hook sees.
    functions -c precmd __motty_user_precmd
    precmd() { __motty_command_finished; __motty_user_precmd; }
else
    precmd() { __motty_command_finished; return 0; }
fi
precmd_functions+=(__motty_report)
__motty_zsh_suggestion_color() {
    [[ -n '__MOTTY_INPUT_TOKEN__' ]] || return 0
    local style=${ZSH_AUTOSUGGEST_HIGHLIGHT_STYLE-} color= field
    local -a fields
    fields=(${(s:,:)style})
    for field in $fields; do
        case $field in
            fg=\#[[:xdigit:]][[:xdigit:]][[:xdigit:]][[:xdigit:]][[:xdigit:]][[:xdigit:]])
                color=${field#fg=} ;;
            fg=black) color=0 ;;
            fg=red) color=1 ;;
            fg=green) color=2 ;;
            fg=yellow) color=3 ;;
            fg=blue) color=4 ;;
            fg=magenta) color=5 ;;
            fg=cyan) color=6 ;;
            fg=white) color=7 ;;
            fg=[0-9]|fg=[0-9][0-9]|fg=[0-9][0-9][0-9])
                color=${field#fg=}
                (( 10#$color <= 255 )) || color= ;;
            fg=default) color= ;;
        esac
    done
    builtin printf '\033]777;motty-suggestion;__MOTTY_INPUT_TOKEN__;%s\007' "$color"
}
precmd_functions+=(__motty_zsh_suggestion_color)
# The injection hides the activation line, so the first prompt is drawn with
# the cursor still after the first one. PROMPT_SP would mark that partial line
# with a full row of spaces, which wraps from there and leaves the old prompt
# on its own row, so it stays off for that one prompt and the user's setting
# comes back before the prompt after it.
__motty_prompt_sp() {
    if [[ -n ${_motty_prompt_sp_hold-} ]]; then
        unset _motty_prompt_sp_hold
        _motty_prompt_sp_restore=1
    elif [[ -n ${_motty_prompt_sp_restore-} ]]; then
        unset _motty_prompt_sp_restore
        [[ -n ${_motty_prompt_sp_was-} ]] && setopt PROMPT_SP
        unset _motty_prompt_sp_was
    fi
}
precmd_functions+=(__motty_prompt_sp)
# Themes that reorder precmd_functions and rebuild PROMPT from scratch (such as
# Powerlevel10k) wipe _motty_prompt_marker from PS1 from the second prompt
# onward (issue #1445). Emit 133;B once from zle-line-init when PS1 no longer
# ends with our marker, restricted to primary prompts (CONTEXT=start) so PS2
# continuations and vared never claim shell prompt ownership.
__motty_emit_prompt_ready() {
    emulate -L zsh
    if [[ ${CONTEXT-} == start && ${PS1-} != *"$_motty_prompt_marker" ]]; then
        builtin printf '\033]133;B__MOTTY_SUFFIX__\007'
    fi
}
() {
    emulate -L zsh
    builtin zmodload zsh/zleparameter 2>/dev/null || return 0
    if [[ ${widgets[zle-line-init]-} == user:azhw:* && $+functions[add-zle-hook-widget] -eq 1 ]]; then
        __motty_zle_line_init() { __motty_emit_prompt_ready; }
        add-zle-hook-widget line-init __motty_zle_line_init
    elif [[ ${widgets[zle-line-init]-} != user:__motty_zle_line_init ]]; then
        if (( $+widgets[zle-line-init] )); then
            # Leading dot avoids zsh-syntax-highlighting re-wrapping the saved widget.
            builtin zle -A zle-line-init ._motty_orig_zle-line-init
            if [[ ${widgets[zle-line-init]-} == user:* ]]; then
                __motty_zle_line_init() {
                    __motty_emit_prompt_ready
                    builtin zle ._motty_orig_zle-line-init -N -- "$@"
                }
            else
                __motty_zle_line_init() {
                    __motty_emit_prompt_ready
                    builtin zle ._motty_orig_zle-line-init -Nw -- "$@"
                }
            fi
        else
            __motty_zle_line_init() { __motty_emit_prompt_ready; }
        fi
        builtin zle -N zle-line-init __motty_zle_line_init
    fi
}
__motty_command_start() { printf '\033]133;C__MOTTY_SUFFIX__\007'; }
typeset -ga preexec_functions
preexec_functions=(__motty_command_start "${preexec_functions[@]}")
__motty_command_start`
