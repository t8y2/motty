package workbench

import (
	"context"
	"crypto/sha256"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/sshconn"
)

// Preserve the server's order, including that of flags and rights in entries
// the user did not edit. The first matching ACE for each right matters.
type nfsACE struct {
	kind, flags, who, rights string
}

const (
	nfsRights      = "rwaxdDtTnNcCoy"
	nfsInheritance = "fdpi"
	nfsACLMaxBytes = 128 << 10
)

func validNFSName(name string) bool {
	return name != "" && utf8.ValidString(name) && !strings.ContainsAny(name, ":,#") &&
		strings.IndexFunc(name, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) < 0
}

func (ace nfsACE) valid() bool {
	if !validNFSName(ace.who) || ace.rights == "" || (ace.kind != "A" && ace.kind != "D") {
		return false
	}
	for _, part := range [2][2]string{{ace.flags, nfsInheritance + "gI"}, {ace.rights, nfsRights}} {
		for i, c := range part[0] {
			if !strings.ContainsRune(part[1], c) || strings.ContainsRune(part[0][:i], c) {
				return false
			}
		}
	}
	return !strings.ContainsAny(ace.flags, "pi") || strings.ContainsAny(ace.flags, "fd")
}

func encodeNFSACL(entries []nfsACE) string {
	var b strings.Builder
	for _, e := range entries {
		if !e.valid() {
			return ""
		}
		b.WriteString(e.kind + ":" + e.flags + ":" + e.who + ":" + e.rights + "\n")
	}
	return b.String()
}

type nfsACLResult struct {
	entries  []nfsACE
	revision string
	problem  string
}

// A successful exit alone does not prove that nfs4_getfacl read an ACL.
// Reject the entire snapshot if even one line cannot be represented safely.
func parseNFSACL(output string) nfsACLResult {
	fail := nfsACLResult{problem: "invalid"}
	stamp, body, ok := strings.Cut(output, "\n")
	if !ok || !strings.HasPrefix(stamp, "motty-acl:") || !strings.HasSuffix(output, "\n") || len(output) > nfsACLMaxBytes {
		return fail
	}
	body = strings.TrimRight(body, "\n")
	if strings.HasPrefix(body, "# file: ") {
		_, body, _ = strings.Cut(body, "\n")
	}
	result := nfsACLResult{revision: fmt.Sprintf("%x", sha256.Sum256([]byte(output)))}
	for line := range strings.SplitSeq(body, "\n") {
		parts := strings.Split(line, ":")
		if len(parts) != 4 {
			return fail
		}
		e := nfsACE{parts[0], parts[1], parts[2], parts[3]}
		if !e.valid() {
			return fail
		}
		result.entries = append(result.entries, e)
	}
	return result
}

// The two digests protect against editing a stale snapshot and against a
// truncated SSH stdin becoming a valid but shorter replacement ACL. Recheck
// the object and its whole ACL on the server immediately before replacement.
// No recursive walk, chmod fallback, or shell interpolation of ACL text.
const nfsACLScript = `export LC_ALL=C
exec 2>&1
fail() { printf 'error:%s\n' "$1"; exit 1; }
command -v nfs4_getfacl >/dev/null && command -v nfs4_setfacl >/dev/null && command -v sha256sum >/dev/null || fail tools
target=$1
kind=$2
snapshot() {
 [ ! -L "$target" ] || return 1
 case "$kind" in
  dir) [ -d "$target" ] || return 1 ;;
  file) [ -f "$target" ] || return 1 ;;
 esac
 stamp=$(stat -c '%d:%i:%z' "$target") || return 1
 acl=$(nfs4_getfacl "$target" 2>&1) || return 1
 case "$acl" in '# file: '*|A:*|D:*) ;; *) return 1;; esac
 printf 'motty-acl:%s\n%s\n' "$stamp" "$acl"
}
if [ -n "$3" ]; then
 data=$(cat) || fail input
 check=$(printf '%s\n' "$data" | sha256sum) || fail input
 [ "${check%% *}" = "$4" ] || fail input
 before=$(snapshot) || fail stale
 check=$(printf '%s\n' "$before" | sha256sum) || fail input
 [ "${check%% *}" = "$3" ] && [ ! -L "$target" ] || fail stale
 msg=$(printf '%s\n' "$data" | nfs4_setfacl -S - "$target" 2>&1) || { printf 'error:write:%s\n' "$msg"; exit 1; }
 snapshot || fail verify
else
 snapshot || fail read
fi`

func nfsACLCommand(target string, directory bool, revision, data string) string {
	kind := "file"
	if directory {
		kind = "dir"
	}
	cmd := "sh -c " + shellQuote(nfsACLScript) + " sh " + shellQuote(target) + " " + kind
	if revision != "" {
		cmd += " " + shellQuote(revision) + fmt.Sprintf(" %x", sha256.Sum256([]byte(data)))
	}
	return cmd
}

// Keep local operation failures separate from verbatim server diagnostics.
type nfsACLFailure uint8

const (
	_ nfsACLFailure = iota
	nfsACLUnavailable
	nfsACLInvalid
	nfsACLTools
	nfsACLRead
	nfsACLStale
	nfsACLVerify
)

type nfsACLDialog struct {
	target            string
	directory         bool
	revision          string
	entries, original []nfsACE
	edit              *nfsACEEditor
	failure           nfsACLFailure
	problem           string // Opaque diagnostic, never looked up in the catalog.
	selectionText     string // Text the selection's byte offsets refer to.
	saved             bool
	applied           bool
	list              ui.ListState

	pending chan nfsACLResult
	cancel  context.CancelFunc
}

func (view *sftpView) resetACL() {
	if view.acl != nil && view.acl.cancel != nil {
		view.acl.cancel()
	}
	view.acl = nil
}

func (state *State) canOpenACL(view *sftpView) bool {
	if view.dialog != sftpDialogChmod || view.local || view.localOnly || view.container || view.searching() || len(view.dialogEntries) != 1 {
		return false
	}
	entry := view.dialogEntry
	if entry.IsLink() || (!entry.IsDir() && !entry.Mode.IsRegular()) || !path.IsAbs(view.path) ||
		entry.Name == "" || entry.Name == "." || entry.Name == ".." || strings.ContainsAny(entry.Name, "/\x00\r\n") || strings.ContainsAny(view.path, "\x00\r\n") {
		return false
	}
	session, ok := state.sftpSession(view)
	return ok && session.hasServer() && !session.interactiveOnly && !session.host.interactiveOnly() && session.host.System != sshconn.SystemWindows && session.host.Transfer != transferSCP &&
		view.fileConnection(session) != nil
}

func (state *State) runACL(view *sftpView, save bool) {
	a := view.acl
	if a == nil || a.pending != nil {
		return
	}
	session, ok := state.sftpSession(view)
	if !ok || !state.canOpenACL(view) || path.Join(view.path, view.dialogEntry.Name) != a.target {
		a.failure, a.problem = nfsACLUnavailable, ""
		return
	}
	var data, revision string
	if save {
		if a.edit != nil || a.revision == "" || slices.Equal(a.entries, a.original) {
			return
		}
		data, revision = encodeNFSACL(a.entries), a.revision
		if data == "" || len(data) > nfsACLMaxBytes {
			a.failure, a.problem = nfsACLInvalid, ""
			return
		}
	}
	cmd := nfsACLCommand(a.target, a.directory, revision, data)
	commands := state.sftpCommands(session, view)
	results, notify := make(chan nfsACLResult, 1), state.notifyForView(session, view)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	a.pending, a.cancel = results, cancel
	a.failure, a.problem, a.saved = 0, "", false
	go func() {
		defer cancel()
		var out []byte
		var err error
		if !save {
			out, err = commands.RunCommand(ctx, cmd, nfsACLMaxBytes)
		} else {
			out, err = commands.RunCommandInput(ctx, cmd, []byte(data), nfsACLMaxBytes)
		}
		var result nfsACLResult
		if err != nil {
			result.problem = strings.TrimSpace(string(out))
			if !strings.HasPrefix(result.problem, "error:") {
				if save {
					result.problem = "error:verify"
				} else {
					result.problem = err.Error()
				}
			}
		} else {
			result = parseNFSACL(string(out))
		}
		results <- result
		notify()
	}()
}

func (state *State) pumpACL(view *sftpView) {
	a := view.acl
	if a == nil || a.pending == nil {
		return
	}
	select {
	case r := <-a.pending:
		a.pending, a.cancel = nil, nil
		switch r.problem {
		case "":
			a.saved = a.revision != ""
			a.applied = a.applied || a.saved
			a.list.Select(0)
			a.list.ScrollTo(0, ui.ListStart)
			a.revision, a.entries, a.original = r.revision, r.entries, slices.Clone(r.entries)
			if a.saved && view.worker != nil {
				view.forgetListings()
				state.refreshSFTPDirectory(view, view.path)
			}
		case "error:tools":
			a.failure = nfsACLTools
		case "error:read":
			a.failure = nfsACLRead
		case "error:stale":
			a.failure = nfsACLStale
		case "invalid":
			a.failure = nfsACLInvalid
			if a.revision != "" {
				a.failure = nfsACLVerify
			}
		case "error:verify", "error:input", "error:write:":
			a.failure = nfsACLVerify
		default:
			a.problem = strings.TrimPrefix(r.problem, "error:write:")
		}
	default:
	}
}

// Keep the last validation result with the draft, not its translation.
type nfsACEWarning uint8

const (
	_ nfsACEWarning = iota
	nfsACEBadName
	nfsACEBadRights
	nfsACEBadFlags
)

type nfsACEEditor struct {
	index     int
	who, kind string
	inherited bool
	flags     [len(nfsInheritance)]bool
	rights    [len(nfsRights)]bool
	warning   nfsACEWarning
}

// Reopening a rule and pressing Done must not rewrite the server's flag
// order. A permutation of the same rights represents the same rule.
func (ace nfsACE) equivalent(other nfsACE) bool {
	if ace.kind != other.kind || ace.who != other.who {
		return false
	}
	for _, pair := range [2][2]string{{ace.flags, other.flags}, {ace.rights, other.rights}} {
		if len(pair[0]) != len(pair[1]) {
			return false
		}
		for _, c := range pair[0] {
			if !strings.ContainsRune(pair[1], c) {
				return false
			}
		}
	}
	return true
}

const (
	nfsUser  = "user"
	nfsGroup = "group"
)

func (view *sftpView) editACE(index int) {
	a := view.acl
	e := nfsACE{kind: "A"}
	if index < len(a.entries) {
		e = a.entries[index]
	}
	edit := &nfsACEEditor{index: index, kind: e.kind, who: nfsUser, inherited: strings.Contains(e.flags, "I")}
	view.dialogEditor2 = text.Editor{}
	switch e.who {
	case "OWNER@", "GROUP@", "EVERYONE@":
		edit.who = e.who
	default:
		if strings.Contains(e.flags, "g") {
			edit.who = nfsGroup
		}
		view.dialogEditor2.Insert(e.who)
	}
	for i, c := range nfsInheritance {
		edit.flags[i] = strings.ContainsRune(e.flags, c)
	}
	for i, c := range nfsRights {
		edit.rights[i] = strings.ContainsRune(e.rights, c)
	}
	a.edit = edit
	a.failure, a.problem, a.saved = 0, "", false
}

func (edit *nfsACEEditor) entry(name string) nfsACE {
	e := nfsACE{kind: edit.kind, who: edit.who}
	if edit.who == nfsUser || edit.who == nfsGroup {
		if name == "OWNER@" || name == "GROUP@" || name == "EVERYONE@" {
			return nfsACE{}
		}
		e.who = name
		if edit.who == nfsGroup {
			e.flags = "g"
		}
	}
	if edit.inherited {
		e.flags += "I"
	}
	for i, c := range nfsInheritance {
		if edit.flags[i] {
			e.flags += string(c)
		}
	}
	for i, c := range nfsRights {
		if edit.rights[i] {
			e.rights += string(c)
		}
	}
	return e
}
