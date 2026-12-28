package workbench

import (
	"errors"
	"fmt"
	"net/url"
	"path"
	"path/filepath"
	"strings"

	"motty/internal/i18n"
)

// ExternalEditor is an editor a folder can be handed to. The values are written
// to the state file, so they never change.
type ExternalEditor string

const (
	editorMotty  ExternalEditor = "motty"
	editorNone   ExternalEditor = ""
	editorVSCode ExternalEditor = "vscode"
	editorZed    ExternalEditor = "zed"
	editorCustom ExternalEditor = "custom"
)

// savedSystemEditor is written when Default editor is the system application.
// An empty saved value is the pre-Motty default and migrates to Motty so an
// upgrade does not start opening remote files outside Motty.
const savedSystemEditor = "system"

// editorInfo is how a folder is handed to one editor: the URL scheme the editor
// registers, what follows it for a folder on a server (up to the authority the
// editor's own ssh resolves), and the name settings and the menu call it.
type editorInfo struct {
	id     ExternalEditor
	scheme string
	remote string
	label  func(i18n.ToolsMessages) string
}

// editors is every editor this build can hand a folder to, in the order the
// setting lists them.
var editors = [...]editorInfo{
	{editorVSCode, "vscode", "vscode-remote/ssh-remote+", func(m i18n.ToolsMessages) string { return m.FilesEditorVSCode }},
	{editorZed, "zed", "ssh/", func(m i18n.ToolsMessages) string { return m.FilesEditorZed }},
}

// editorByID is the editor a saved value names, if this build knows it.
func editorByID(id ExternalEditor) (editorInfo, bool) {
	for _, info := range editors {
		if info.id == id {
			return info, true
		}
	}
	return editorInfo{}, false
}

// name is how the settings and the menu call this editor: "" for the system
// application, and for a value this build does not know.
func (editor ExternalEditor) name(m i18n.ToolsMessages) string {
	if editor == editorMotty {
		return m.FilesEditorMotty
	}
	if editor == editorCustom {
		return m.FilesEditorCustom
	}
	if info, ok := editorByID(editor); ok {
		return info.label(m)
	}
	return ""
}

// opensRemoteFolder reports whether the more-menu can hand a folder to this
// editor. Motty and the system application keep that action hidden.
func (editor ExternalEditor) opensRemoteFolder() bool {
	return editor == editorVSCode || editor == editorZed || editor == editorCustom
}

func persistDefaultEditor(editor ExternalEditor) string {
	if editor == editorNone {
		return savedSystemEditor
	}
	return string(editor)
}

// migrateDefaultEditor reads a saved Default editor. An omitted value becomes
// Motty, the new default. Files that already named VS Code, Zed or a custom
// executable keep that preference, and keep Motty for remote double-clicks
// until the user chooses Default editor again.
func migrateDefaultEditor(saved savedState) (ExternalEditor, bool) {
	raw := ExternalEditor(strings.TrimSpace(saved.DefaultEditor))
	switch raw {
	case editorMotty:
		return editorMotty, true
	case savedSystemEditor:
		return editorNone, true
	case editorNone:
		if saved.DefaultEditorOpensFiles {
			return editorNone, true
		}
		// The old default was the system application, and remote double-clicks
		// still opened in Motty. Motty is now the default, so an omitted value
		// becomes Motty and keeps that double-click behavior.
		return editorMotty, true
	default:
		return raw, saved.DefaultEditorOpensFiles
	}
}

func (state *State) restoreDefaultEditor(saved savedState) {
	state.defaultEditor, state.defaultEditorOpensFiles = migrateDefaultEditor(saved)
}

func (state *State) chooseDefaultEditor(editor ExternalEditor) {
	state.defaultEditor = editor
	state.defaultEditorOpensFiles = true
}

// remoteDoubleClickOpensExternally is true when a remote file double-click
// should download the file and hand it to Default editor. Web builds, Motty,
// and a migrated profile that has not chosen Default editor again stay inside
// Motty.
func (state *State) remoteDoubleClickOpensExternally() bool {
	if browserPlatform() || !state.defaultEditorOpensFiles {
		return false
	}
	return state.defaultEditor != editorMotty
}

// editorURI is the editor's own URL for a folder: its scheme, then the authority
// the editor's ssh resolves, or the path for a folder on this computer.
func editorURI(editor ExternalEditor, authority, directory string) (string, error) {
	info, ok := editorByID(editor)
	absolute := path.IsAbs
	if authority == "" {
		absolute = filepath.IsAbs
	}
	switch {
	case !ok:
		return "", fmt.Errorf("unknown editor %q", editor)
	case !absolute(directory):
		return "", errors.New("the folder must be an absolute path")
	case strings.ContainsAny(directory+authority, "\x00\n\r"):
		return "", errors.New("the folder or the authority holds control characters")
	}
	prefix := info.scheme + "://" + info.remote
	if authority == "" {
		prefix = info.scheme + "://file"
		// A file URL path starts at the root, so a Windows drive letter moves
		// behind it: C:\src becomes /C:/src.
		directory = "/" + strings.TrimPrefix(filepath.ToSlash(directory), "/")
	}
	// The folder is escaped as a URL path; the authority was made safe by
	// resolveEditorAuthority, which leaves IPv6 brackets and VS Code's + as they
	// are.
	return prefix + authority + (&url.URL{Path: directory}).EscapedPath(), nil
}

// open resolves the authority, builds the URL and hands it to open under the
// editor's scheme.
func (request editorRequest) open(open func(scheme, link string) error) error {
	info, ok := editorByID(request.editor)
	if !ok {
		return fmt.Errorf("unknown editor %q", request.editor)
	}
	authority, err := resolveEditorAuthority(request)
	if err != nil {
		return err
	}
	link, err := editorURI(request.editor, authority, request.directory)
	if err != nil {
		return err
	}
	return open(info.scheme, link)
}
