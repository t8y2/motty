package workbench

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/localshell"
	"motty/internal/shellkind"
)

// File-manager copies (Finder on macOS, Explorer on Windows, file managers on
// Linux) put file URLs on the clipboard and often put only the bare file name
// as plain text. Checking ClipboardFiles first lets a terminal paste the file's
// path, Base64-encoded content, or UTF-8 text content instead of just its name.

type terminalPasteFilesPolicy uint8

const (
	terminalPasteFilesAsk terminalPasteFilesPolicy = iota
	terminalPasteFilesPath
	terminalPasteFilesBase64
	terminalPasteFilesText
)

const defaultTerminalPasteFiles = terminalPasteFilesAsk

var settingsPasteFilesChoices = [...]terminalPasteFilesPolicy{
	terminalPasteFilesAsk,
	terminalPasteFilesPath,
	terminalPasteFilesBase64,
	terminalPasteFilesText,
}

func (policy terminalPasteFilesPolicy) String() string {
	switch policy {
	case terminalPasteFilesPath:
		return "path"
	case terminalPasteFilesBase64:
		return "base64"
	case terminalPasteFilesText:
		return "text"
	default:
		return "ask"
	}
}

func terminalPasteFilesPolicyFromString(value string) terminalPasteFilesPolicy {
	switch value {
	case terminalPasteFilesAsk.String():
		return terminalPasteFilesAsk
	case terminalPasteFilesPath.String():
		return terminalPasteFilesPath
	case terminalPasteFilesBase64.String():
		return terminalPasteFilesBase64
	case terminalPasteFilesText.String():
		return terminalPasteFilesText
	default:
		return defaultTerminalPasteFiles
	}
}

func (state *State) settingsPasteFilesLabel(policy terminalPasteFilesPolicy) string {
	m := state.messages.PasteFiles
	switch policy {
	case terminalPasteFilesPath:
		return m.ModePath
	case terminalPasteFilesBase64:
		return m.ModeBase64
	case terminalPasteFilesText:
		return m.ModeText
	default:
		return m.ModeAsk
	}
}

var pasteFilesHits = tree.Feature("terminal-paste-files")

var (
	hitPasteFilesPath     = tree.ID(pasteFilesHits, "path")
	hitPasteFilesBase64   = tree.ID(pasteFilesHits, "base64")
	hitPasteFilesText     = tree.ID(pasteFilesHits, "text")
	hitPasteFilesCancel   = tree.ID(pasteFilesHits, "cancel")
	hitPasteFilesRemember = tree.ID(pasteFilesHits, "remember")
	hitPasteFilesClose    = tree.ID(pasteFilesHits, "close")
	hitPasteFilesDismiss  = tree.ID(pasteFilesHits, "dismiss")
)

const maxPasteFileContentBytes = 4 << 20 // 4 MiB

var (
	errPasteFileTooLarge   = errors.New("file is too large to paste as content")
	errPasteFileNotText    = errors.New("file is not valid UTF-8 text")
	errPasteFileEmpty      = errors.New("file is empty")
	errPasteFileUnsafePath = errors.New("file path cannot be quoted safely for this shell")
)

// pasteFilesUI holds the open file-paste choice dialog. It snapshots the
// session so a disconnect, reconnect, or closed tab never pastes into another
// shell.
type pasteFilesUI struct {
	sessionID    uint32
	owner        *terminal
	token        string
	path         string
	canPastePath bool
	remember     bool
}

// sessionSeesLocalPaths reports whether a terminal runs directly on this
// computer's file system (excluding remote SSH/Telnet/Serial sessions and
// container shells that do not share the host file system).
func sessionSeesLocalPaths(session *Session) bool {
	return session != nil && session.isLocal() && (session.containerCommand == "" || session.commandSeesHostFiles)
}

// pasteClipboardFiles handles a terminal paste when the system clipboard holds
// files copied from a file manager, reporting whether it took the paste over.
func (state *State) pasteClipboardFiles(session *Session) bool {
	if session == nil || session.term == nil || session.term.shell == nil || session.term.ended ||
		state.modal != modalNone || state.options.ClipboardFiles == nil {
		return false
	}
	paths, err := state.options.ClipboardFiles()
	if err != nil || len(paths) == 0 {
		return false
	}
	canPastePath := sessionSeesLocalPaths(session)
	// Multiple entries cannot be pasted as a single file's content, so paste
	// their shell-safe paths on local terminals or reject on remote/container ones.
	if len(paths) > 1 {
		if !canPastePath {
			state.status = state.messages.PasteFiles.PathLocalOnly
			return true
		}
		state.pasteFilePaths(session, paths)
		return true
	}
	path := paths[0]
	info, statErr := os.Stat(path)
	if statErr == nil && !info.Mode().IsRegular() {
		// Folders and special files have no regular content to read.
		if !canPastePath {
			state.status = state.messages.PasteFiles.PathLocalOnly
			return true
		}
		state.pasteFilePaths(session, paths)
		return true
	}
	if statErr != nil {
		switch state.terminalPasteFiles {
		case terminalPasteFilesBase64, terminalPasteFilesText:
			state.pasteFileContent(session, path, state.terminalPasteFiles)
		default:
			if !canPastePath {
				state.status = state.messages.PasteFiles.PathLocalOnly
				return true
			}
			state.pasteFilePaths(session, paths)
		}
		return true
	}
	switch state.terminalPasteFiles {
	case terminalPasteFilesPath:
		if !canPastePath {
			state.status = state.messages.PasteFiles.PathLocalOnly
			return true
		}
		state.pasteFilePaths(session, paths)
	case terminalPasteFilesBase64:
		state.pasteFileContent(session, path, terminalPasteFilesBase64)
	case terminalPasteFilesText:
		state.pasteFileContent(session, path, terminalPasteFilesText)
	default:
		state.openPasteFilesDialog(session, path, canPastePath)
	}
	return true
}

func (state *State) openPasteFilesDialog(session *Session, path string, canPastePath bool) {
	session.term.pasteFileSeq++
	state.cancelPasteQueue(session.term)
	state.pasteFilesDialog = pasteFilesUI{
		sessionID:    session.ID,
		owner:        session.term,
		token:        session.term.folderToken,
		path:         path,
		canPastePath: canPastePath,
	}
	state.modalSession = session.ID
	state.modal = modalPasteFiles
}

func (state *State) pasteFilesSession() *Session {
	dialog := &state.pasteFilesDialog
	session, ok := state.sessionByIDPointer(dialog.sessionID)
	if !ok || session.term == nil || session.term != dialog.owner ||
		session.term.folderToken != dialog.token || session.term.shell == nil || session.term.ended {
		return nil
	}
	return session
}

// sessionLocalShellKind identifies the shell language a local session speaks.
func sessionLocalShellKind(session *Session) shellkind.Kind {
	if session == nil {
		return shellkind.Unknown
	}
	if session.term != nil {
		if kind := session.term.shellKind(); kind != shellkind.Unknown {
			return kind
		}
	}
	if conn, ok := session.conn.(*localConn); ok && conn.shell != "" {
		return shellkind.FromProgram(conn.shell)
	}
	return shellkind.Unknown
}

// formatPastedFilePaths formats local file paths safely for session's shell.
func formatPastedFilePaths(paths []string, session *Session) (string, error) {
	distro := ""
	if session != nil && session.isLocal() {
		distro = session.wslDistro()
	}
	return formatPastedFilePathsFor(paths, runtime.GOOS == "windows", distro, sessionLocalShellKind(session))
}

func formatPastedFilePathsFor(paths []string, windows bool, distro string, kind shellkind.Kind) (string, error) {
	formatted := make([]string, len(paths))
	for i, p := range paths {
		switch {
		case distro != "":
			if linux, ok := localshell.WSLPath(p, distro); ok {
				p = linux
			}
			formatted[i] = shellQuote(p)
		case windows:
			var err error
			switch kind {
			case shellkind.POSIX, shellkind.Fish:
				formatted[i] = shellQuote(p)
			case shellkind.Cmd:
				formatted[i], err = quoteCmdPath(p)
			default:
				// PowerShell is the default local shell on Windows; single-quoted
				// literals disable $(), $var, and backtick expansion.
				formatted[i], err = quotePowerShellPath(p)
			}
			if err != nil {
				return "", err
			}
		case kind == shellkind.PowerShell:
			q, err := quotePowerShellPath(p)
			if err != nil {
				return "", err
			}
			formatted[i] = q
		default:
			if strings.ContainsAny(p, "\r\n") {
				formatted[i] = shellQuote(p)
			} else {
				formatted[i] = shellEscapePath(p)
			}
		}
	}
	return strings.Join(formatted, " "), nil
}

// quotePowerShellPath wraps a path in PowerShell verbatim single quotes so
// $(), $var, backticks, %, and double quotes are never evaluated. All ASCII
// and Unicode single-quote delimiters recognized by PowerShell are doubled.
func quotePowerShellPath(p string) (string, error) {
	if strings.ContainsAny(p, "\r\n") {
		return "", errPasteFileUnsafePath
	}
	var out strings.Builder
	out.Grow(len(p) + 2)
	out.WriteByte('\'')
	for _, r := range p {
		switch r {
		case '\'', '\u2018', '\u2019', '\u201a', '\u201b':
			out.WriteRune(r)
			out.WriteRune(r)
		default:
			out.WriteRune(r)
		}
	}
	out.WriteByte('\'')
	return out.String(), nil
}

// quoteCmdPath wraps a path in double quotes for cmd.exe and rejects characters
// that cmd.exe can still expand or interpret inside double quotes (%, !, ", and
// line breaks).
func quoteCmdPath(p string) (string, error) {
	if strings.ContainsAny(p, `"%`+"!\r\n") {
		return "", errPasteFileUnsafePath
	}
	return `"` + p + `"`, nil
}

func (state *State) pasteFilePaths(session *Session, paths []string) {
	if !sessionSeesLocalPaths(session) {
		state.status = state.messages.PasteFiles.PathLocalOnly
		return
	}
	text, err := formatPastedFilePaths(paths, session)
	if err != nil {
		state.status = state.messages.PasteFiles.UnsafePath
		return
	}
	if text == "" {
		return
	}
	state.pasteTerminalText(session, text)
}

func (state *State) pasteFileContent(session *Session, path string, mode terminalPasteFilesPolicy) {
	if session == nil || session.term == nil || session.term.shell == nil || session.term.ended {
		return
	}
	session.term.pasteFileSeq++
	id, owner, token, seq := session.ID, session.term, session.term.folderToken, session.term.pasteFileSeq
	go func() {
		payload, err := readPastedFileContent(path, mode)
		state.aiPost(func(state *State) {
			state.finishPasteFileContent(id, owner, token, seq, payload, err)
		})
	}()
}

func readPastedFileContent(path string, mode terminalPasteFilesPolicy) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", filepath.Base(path))
	}
	if info.Size() > maxPasteFileContentBytes {
		return "", errPasteFileTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(file, maxPasteFileContentBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxPasteFileContentBytes {
		return "", errPasteFileTooLarge
	}
	if len(data) == 0 {
		return "", errPasteFileEmpty
	}
	switch mode {
	case terminalPasteFilesBase64:
		return base64.StdEncoding.EncodeToString(data), nil
	case terminalPasteFilesText:
		if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
			return "", errPasteFileNotText
		}
		return string(data), nil
	default:
		return "", nil
	}
}

func (state *State) finishPasteFileContent(sessionID uint32, owner *terminal, token string, seq uint64, payload string, err error) {
	m := state.messages.PasteFiles
	session, ok := state.sessionByIDPointer(sessionID)
	if !ok || session.term == nil || session.term != owner ||
		session.term.folderToken != token || session.term.pasteFileSeq != seq ||
		session.term.shell == nil || session.term.ended {
		return
	}
	switch {
	case errors.Is(err, errPasteFileTooLarge):
		state.status = fmt.Sprintf(m.TooLargeFmt, formatBytes(maxPasteFileContentBytes))
		return
	case errors.Is(err, errPasteFileNotText):
		state.status = m.NotText
		return
	case errors.Is(err, errPasteFileEmpty):
		state.status = m.Empty
		return
	case err != nil:
		state.status = fmt.Sprintf(m.ReadFailedFmt, err)
		return
	}
	state.pasteTerminalText(session, payload)
}

func (state *State) declarePasteFilesDialog() {
	dialogState := &state.pasteFilesDialog
	m := state.messages.PasteFiles
	name := filepath.Base(dialogState.path)
	if name == "" || name == "." || name == string(filepath.Separator) {
		name = dialogState.path
	}
	description := fmt.Sprintf(m.PromptFmt, name)
	viewport := dialogViewport()
	width := min(float32(560), max(float32(340), viewport.Width-24))
	bodyHeight := float32(38) + dialogCheckHeight + 10
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), viewport, width, description, bodyHeight)
	initialFocus := hitPasteFilesPath
	if !dialogState.canPastePath {
		initialFocus = hitPasteFilesBase64
	}
	dialog := ui.Dialog(ui.DialogSpec{
		Title: m.Title, Description: description, Width: width, Height: height, Layer: dialogLayer,
		Scope: dialogScope, DismissID: hitPasteFilesDismiss, CloseID: hitPasteFilesClose, InitialFocusID: initialFocus,
	})
	dialog.Body(func() {
		ui.Column().Fill().Gap(10).Children(func() {
			ui.Row().Height(38).PadX(10).Items(ui.Center).Background(state.pal.surface).Border(1, state.pal.line).Radius(radius.control).Children(func() {
				ui.Text(dialogState.path).FontSize(metrics.FontSizeS).Color(state.pal.text).Ellipsis().Grow(1)
			})
			state.declareDialogCheck(hitPasteFilesRemember, m.Remember, dialogState.remember, 0, 0)
		})
	})
	dialog.Footer(func() {
		if dialogState.canPastePath {
			state.dialogActionFooter(
				components.ButtonAction{ID: hitPasteFilesCancel, Label: state.messages.Cancel, Variant: components.ButtonSecondary},
				components.ButtonAction{ID: hitPasteFilesText, Label: m.PasteText, Variant: components.ButtonDefault},
				components.ButtonAction{ID: hitPasteFilesBase64, Label: m.PasteBase64, Variant: components.ButtonDefault},
				components.ButtonAction{ID: hitPasteFilesPath, Label: m.PastePath, Variant: components.ButtonPrimary},
			)
			return
		}
		state.dialogActionFooter(
			components.ButtonAction{ID: hitPasteFilesCancel, Label: state.messages.Cancel, Variant: components.ButtonSecondary},
			components.ButtonAction{ID: hitPasteFilesText, Label: m.PasteText, Variant: components.ButtonDefault},
			components.ButtonAction{ID: hitPasteFilesBase64, Label: m.PasteBase64, Variant: components.ButtonPrimary},
		)
	})
}

func (state *State) clickPasteFiles(id gfx.ID) {
	switch id {
	case hitPasteFilesCancel, hitPasteFilesClose, hitPasteFilesDismiss:
		state.closeModal()
	case hitPasteFilesRemember:
		state.pasteFilesDialog.remember = !state.pasteFilesDialog.remember
	case hitPasteFilesPath:
		state.confirmPasteFiles(terminalPasteFilesPath)
	case hitPasteFilesBase64:
		state.confirmPasteFiles(terminalPasteFilesBase64)
	case hitPasteFilesText:
		state.confirmPasteFiles(terminalPasteFilesText)
	}
}

func (state *State) confirmPasteFiles(choice terminalPasteFilesPolicy) {
	session := state.pasteFilesSession()
	if session == nil {
		state.closeModal()
		state.status = state.messages.PasteReview.Stale
		return
	}
	if choice == terminalPasteFilesPath && !sessionSeesLocalPaths(session) {
		state.closeModal()
		state.status = state.messages.PasteFiles.PathLocalOnly
		return
	}
	path := state.pasteFilesDialog.path
	remember := state.pasteFilesDialog.remember
	state.closeModal()
	if remember && state.terminalPasteFiles != choice {
		state.terminalPasteFiles = choice
		state.save()
	}
	switch choice {
	case terminalPasteFilesPath:
		state.pasteFilePaths(session, []string{path})
	case terminalPasteFilesBase64, terminalPasteFilesText:
		state.pasteFileContent(session, path, choice)
	}
}

func (state *State) pasteFilesKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if state.modal != modalPasteFiles {
		return gfx.EventResult{}, false
	}
	if !event.Release && event.Modifiers == 0 {
		footer := (state.pasteFilesDialog.canPastePath && event.Target == hitPasteFilesPath) ||
			event.Target == hitPasteFilesBase64 ||
			event.Target == hitPasteFilesText || event.Target == hitPasteFilesCancel
		switch event.Key {
		case gfx.KeyLeft, gfx.KeyRight, gfx.KeyHome, gfx.KeyEnd:
			if footer {
				return gfx.EventResult{}, true
			}
		case gfx.KeyEscape:
			if !event.Repeat {
				state.clickPasteFiles(hitPasteFilesCancel)
			}
		case gfx.KeyEnter, gfx.KeySpace:
			if (footer || event.Target == hitPasteFilesRemember) && !event.Repeat {
				state.clickPasteFiles(event.Target)
			}
		}
	}
	return gfx.EventResult{Handled: event.Key != gfx.KeyTab, Repaint: true}, true
}
