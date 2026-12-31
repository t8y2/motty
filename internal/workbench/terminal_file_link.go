package workbench

import (
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"motty/internal/term"
)

// A program may point at a file in its output rather than a web page. A coding
// agent links the files it wrote, as file:// URLs or in an editor's own scheme
// with the line to open at, and one that thinks the terminal has no hyperlinks
// underlines the name instead. The browser opens none of these, and on a server
// the file is not on this computer at all, so a click on one shows it in the
// session's file panel.

// editorLinkSchemes are editors whose links name a file as scheme://file/<path>,
// with :line or :line:column after it.
var editorLinkSchemes = map[string]bool{"vscode": true, "vscode-insiders": true, "vscodium": true, "cursor": true, "windsurf": true}

// nativeLocal is whether the session runs on this computer's own file system. A
// WSL distribution runs here too, but its paths are the distribution's POSIX
// paths, which the file panel maps.
func nativeLocal(session *Session) bool {
	return session.isLocal() && session.wslDistro() == ""
}

// fileLinkTarget is the file a terminal link names, as a path on the machine the
// session runs on: a POSIX path on a server or in a WSL distribution, a path of
// this computer for a local terminal.
func fileLinkTarget(session *Session, target string) (string, bool) {
	local := nativeLocal(session)
	name := ""
	if strings.HasPrefix(target, "/") || local && filepath.IsAbs(target) {
		name = target
	} else {
		parsed, err := url.Parse(target)
		if err != nil {
			return "", false
		}
		switch scheme := strings.ToLower(parsed.Scheme); {
		case scheme == "file":
			// file://host/path is a file on host. On a server that can only be the
			// server; a local terminal takes this computer's files alone.
			if local && !localDirectoryHost(parsed.Host) {
				return "", false
			}
			name = parsed.Path
		case editorLinkSchemes[scheme] && strings.EqualFold(parsed.Host, "file"):
			name = pathLine.ReplaceAllString(parsed.Path, "")
		default:
			return "", false
		}
	}
	return sessionFilePath(session, name)
}

// underlinedFileTarget is the file underlined text at a cell names, if it reads
// as one: an absolute path, or a file name, which is taken to be in the folder
// the shell last reported.
func underlinedFileTarget(session *Session, position term.Position) (string, bool) {
	text := session.term.screen.UnderlinedTextAt(position)
	if text == "" || strings.Contains(text, "://") || strings.ContainsAny(text, "\t\n") {
		return "", false
	}
	if strings.HasPrefix(text, "/") || nativeLocal(session) && filepath.IsAbs(text) {
		return sessionFilePath(session, text)
	}
	// A bare word is not a file name; one with an extension, as an agent links
	// what it wrote, is.
	if strings.HasPrefix(text, "~") || path.Ext(text) == "" || strings.HasSuffix(text, ".") {
		return "", false
	}
	cwd, ok := session.term.screen.WorkingDirectory()
	if !ok && session.term.reportedDirectory.Path != "" {
		cwd, ok = session.term.reportedDirectory, true
	}
	if !ok {
		return "", false
	}
	if nativeLocal(session) {
		if !localDirectoryHost(cwd.Host) {
			return "", false
		}
		return sessionFilePath(session, filepath.Join(cwd.Path, filepath.FromSlash(text)))
	}
	return sessionFilePath(session, path.Join(cwd.Path, text))
}

// maxTerminalPathLink bounds what a hover link accepts as a path; longer runs
// are prose or data, not file names.
const maxTerminalPathLink = 1024

// terminalPathLink resolves path-shaped terminal text to the file a click
// opens, when the session can show it: a file that exists on this computer for
// a local terminal, an absolute path on the session's machine for a server or
// a WSL distribution. raw keeps a :line:column suffix, which is not part of the
// name.
func terminalPathLink(session *Session, raw string) (string, bool) {
	if raw == "" || len(raw) > maxTerminalPathLink || strings.ContainsAny(raw, "*?$") {
		return "", false
	}
	name := pathLine.ReplaceAllString(raw, "")
	if name == "" || strings.Contains(name, ":") || strings.HasPrefix(name, "//") {
		return "", false
	}
	if strings.HasPrefix(name, "~/") {
		rest := strings.TrimPrefix(name, "~/")
		if nativeLocal(session) {
			home, err := os.UserHomeDir()
			if err != nil || home == "" {
				return "", false
			}
			name = filepath.Join(home, filepath.FromSlash(rest))
		} else {
			home := session.term.reportedHome
			if !strings.HasPrefix(home, "/") {
				return "", false
			}
			name = path.Join(home, rest)
		}
	} else if !strings.HasPrefix(name, "/") {
		return "", false
	}
	if nativeLocal(session) {
		if session.containerCommand != "" {
			return "", false
		}
		name, ok := sessionFilePath(session, name)
		if !ok || len(name) <= 1 {
			return "", false
		}
		if _, err := os.Lstat(name); err != nil {
			return "", false
		}
		return name, true
	}
	if session.containerCommand != "" || session.wslDistro() == "" && (session.conn == nil || !session.hasServer()) {
		return "", false
	}
	// On a server or a WSL distribution nothing can be checked without a round
	// trip, so a single segment such as /model stays plain text and a path with
	// a folder is linked.
	if strings.Count(name, "/") < 2 {
		return "", false
	}
	return sessionFilePath(session, name)
}

// sessionFilePath cleans a path for the machine the session runs on, and
// refuses one that is not absolute there.
func sessionFilePath(session *Session, name string) (string, bool) {
	if name == "" || strings.IndexFunc(name, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
		return "", false
	}
	if !nativeLocal(session) {
		return path.Clean(name), path.IsAbs(name)
	}
	if runtime.GOOS == "windows" && len(name) > 2 && name[0] == '/' && name[2] == ':' {
		name = name[1:] // file:///C:/Users/... names C:/Users/...
	}
	name = filepath.Clean(filepath.FromSlash(name))
	return name, filepath.IsAbs(name)
}

// openSessionLink opens a link clicked in a session's terminal: a file is shown
// in the session's file panel, or in this computer's file manager for a local
// terminal; anything else goes to the system's opener.
func (state *State) openSessionLink(sessionID uint32, target string) {
	if session, ok := state.sessionByIDPointer(sessionID); ok {
		if name, ok := fileLinkTarget(session, target); ok && state.showFile(session, name, sftpReveal{shellStays: true}) {
			return
		}
	}
	state.openTerminalLink(target)
}

// openUnderlinedFile shows the file that underlined text at a cell names, and
// reports whether there was one.
func (state *State) openUnderlinedFile(session *Session, position term.Position) bool {
	name, ok := underlinedFileTarget(session, position)
	return ok && state.showFile(session, name, sftpReveal{search: true, shellStays: true})
}

// showFile shows a file a link named where the session's files are: in the file
// panel for a server or a WSL distribution, with the system's default
// application for a local terminal. It reports whether it could.
func (state *State) showFile(session *Session, name string, how sftpReveal) bool {
	switch {
	case state.filesReachable(session):
		state.showInFiles(session, name, how)
	case nativeLocal(session) && session.containerCommand == "":
		state.openLocalFile(name)
	default:
		return false
	}
	return true
}

// openLocalFile opens a local file a link names the way a double click in the
// file manager does: a regular file in the application the system chose for
// its type, a folder in the file manager. A file the system would run, or a
// symbolic link, is only shown in the file manager, as OpenPath refuses it.
func (state *State) openLocalFile(name string) {
	info, err := os.Lstat(name)
	if err == nil && info.IsDir() {
		state.openLocalFolder(name)
		return
	}
	if err == nil && info.Mode().IsRegular() && state.options.OpenPath != nil {
		if state.options.OpenPath(name) == nil {
			return
		}
	}
	m := state.messages.Tools
	state.revealLocalPath(name, m.ActionReveal, m.ActionRevealFailed, m.ActionRevealMissing)
}

// filesReachable is whether the session's file panel can show its files now: a
// server's, or a WSL distribution's, which the panel maps. A local terminal's
// own paths are this computer's, shown by its file manager instead.
func (state *State) filesReachable(session *Session) bool {
	return session.containerCommand == "" && (session.wslDistro() != "" || session.conn != nil && session.hasServer())
}

// linkActions is what the terminal menu offers for a link: a file is shown or
// downloaded, a web address opened.
func (state *State) linkActions(session *Session, target string) []detected {
	if name, ok := fileLinkTarget(session, target); ok {
		return state.fileActions(name, false)
	}
	lower := strings.ToLower(target)
	if strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "mailto:") {
		return []detected{{kind: actionBrowser, target: target, label: target}, {kind: actionCopy, target: target, label: target}}
	}
	return []detected{{kind: actionCopy, target: target, label: target}}
}

// fileActions is the menu for a file a link or underlined text named. What
// cannot be taken from the session is dropped when the menu is filled.
func (state *State) fileActions(name string, search bool) []detected {
	base := path.Base(filepath.ToSlash(name))
	return []detected{
		{kind: actionFiles, target: name, label: base, search: search, link: true},
		{kind: actionDownload, target: name, label: base, link: true},
		{kind: actionReveal, target: name, label: base},
		{kind: actionCopy, target: name, label: name},
	}
}
