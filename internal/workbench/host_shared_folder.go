package workbench

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/ui"
	"motty/internal/desktop"
)

var (
	hitDialogSharedFolder = tree.ID(hostProtocolUiHits, "shared-folder")
	hitSharedFolderBrowse = tree.ID(hostProtocolUiHits, "browse-shared-folder")
)

// sharedFolderRowHeight is the room the shared folder row takes in an RDP
// host's form: its gap above, then the field with its label.
const sharedFolderRowHeight = 12 + hostFormRowHeight

// declareSharedFolderRow lays out an RDP host's shared folder: the path field
// and the button that picks it.
func (state *State) declareSharedFolderRow() {
	editor, m := &state.editor, state.messages.Desktop
	form := &editor.form
	ui.Slot().Height(12)
	ui.Row().Height(hostFormRowHeight).Gap(8).Children(func() {
		field := ui.Slot().Grow(1)
		state.declareHostTextField(field, &form.sharedFolderField, hitDialogSharedFolder, &editor.sharedFolder, m.SharedFolder, m.SharedFolderPlaceholder, false, hostFormRowHeight)
		form.vncBody.sharedBrowse = ui.Button(state.messages.SFTPFolderBrowse).Secondary().MarginTop(20).Hit(hitSharedFolderBrowse, state.messages.SFTPFolderBrowse)
	})
}

// chooseSharedFolder puts the directory the user picks in the shared folder
// field.
func (state *State) chooseSharedFolder() {
	if state.options.OpenDirectory == nil {
		return
	}
	initial := strings.TrimSpace(state.editor.sharedFolder.String())
	dir, err := state.options.OpenDirectory(app.OpenDirectoryOptions{Title: state.messages.Desktop.SharedFolder, InitialDirectory: initial})
	if err != nil && !errors.Is(err, app.ErrCanceled) {
		state.dialogError = err.Error()
	}
	if err == nil && dir != "" {
		app.TextEvent{Kind: app.TextCommandEvent, Command: app.TextSelectAll}.Apply(&state.editor.sharedFolder)
		state.editor.sharedFolder.Insert(dir)
		state.dialogError = ""
	}
}

// sharedFolderOf is the drive an RDP host shares: its folder, named after the
// folder's own name. A host with none, or whose folder is not a directory on
// this computer, shares nothing. A leading "~" is the home directory.
func sharedFolderOf(host Host) (desktop.SharedFolder, bool) {
	dir := strings.TrimSpace(host.SharedFolder)
	if host.Protocol != protocolRDP || dir == "" {
		return desktop.SharedFolder{}, false
	}
	if dir == "~" || strings.HasPrefix(dir, "~/") || strings.HasPrefix(dir, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return desktop.SharedFolder{}, false
		}
		dir = filepath.Join(home, dir[1:])
	}
	if !filepath.IsAbs(dir) {
		// A relative path would resolve against the process working
		// directory, which is not something the user chose.
		return desktop.SharedFolder{}, false
	}
	dir = filepath.Clean(dir)
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return desktop.SharedFolder{}, false
	}
	return desktop.SharedFolder{Name: driveName(dir), Path: dir}, true
}

// driveName is the name the remote system shows for a shared directory: the
// directory's own name when it is plain ASCII, which is all the protocol
// carries, and "motty" otherwise.
func driveName(dir string) string {
	name := filepath.Base(dir)
	if name == "" || name == "." || name == string(filepath.Separator) || strings.HasSuffix(name, ":\\") {
		return "motty"
	}
	// A Windows server takes the name for a share: printable ASCII without
	// the characters Windows forbids in names, and no trailing dot or space.
	for _, r := range name {
		if r < 0x20 || r > 0x7E || strings.ContainsRune(`:*?"<>|\/`, r) {
			return "motty"
		}
	}
	if strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
		return "motty"
	}
	return name
}
