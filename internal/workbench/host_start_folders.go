package workbench

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/ui"
	"motty/internal/sftpclient"
)

var (
	hitStartFolders            = tree.ID(hostProtocolUiHits, "start-folders")
	hitDialogLocalStartFolder  = tree.ID(hostProtocolUiHits, "local-start-folder")
	hitDialogRemoteStartFolder = tree.ID(hostProtocolUiHits, "remote-start-folder")
	hitStartBrowse             = tree.ID(hostProtocolUiHits, "browse-local-start-folder")
)

func (editor *hostEditor) showsStartFolders() bool {
	return editor.protocol == protocolSFTP || editor.protocol == protocolSSH && !editor.bootTerminal() && editor.transfer == transferSFTP
}

func (state *State) startFoldersHeight(progress float32) float32 {
	if !state.editor.showsStartFolders() {
		return 0
	}
	return advancedHeaderHeight + progress*2*hostFormRowHeight
}

func (state *State) declareHostStartFolders() {
	editor, m := &state.editor, state.messages.Tools
	form := &editor.form
	ui.Column().Height(state.startFoldersHeight(form.sections.folders)).Children(func() {
		form.body.startHeader, form.body.startIcon = state.declareHostSectionHeader(hitStartFolders, m.StartFolders, editor.startFoldersOpen)
		state.declareHostSectionRows(editor.startFoldersOpen, form.sections.folders, func() {
			ui.Row().Height(hostFormRowHeight).Gap(8).Children(func() {
				field := ui.Slot().Grow(1)
				state.declareHostPathField(field, &form.localStartField, hitDialogLocalStartFolder, &editor.localStart, m.LocalStartFolder, "", hostFormRowHeight)
				if !browserPlatform() {
					form.body.startBrowse = ui.Button(state.messages.SFTPFolderBrowse).Secondary().MarginTop(20).Hit(hitStartBrowse, state.messages.SFTPFolderBrowse)
				}
			})
			field := ui.Slot().Height(hostFormRowHeight)
			state.declareHostPathField(field, &form.remoteStartField, hitDialogRemoteStartFolder, &editor.remoteStart, m.RemoteStartFolder, "", hostFormRowHeight)
		})
	})
}

func (state *State) chooseLocalStartFolder() {
	if state.options.OpenDirectory == nil {
		return
	}
	initial := state.editor.localStart.String()
	if initial != "" {
		initial, _ = localStartupPath(initial)
	}
	dir, err := state.options.OpenDirectory(app.OpenDirectoryOptions{Title: state.messages.Tools.LocalStartFolder, InitialDirectory: initial})
	if err != nil && !errors.Is(err, app.ErrCanceled) {
		state.dialogError = err.Error()
	}
	if err == nil && dir != "" {
		app.TextEvent{Kind: app.TextCommandEvent, Command: app.TextSelectAll}.Apply(&state.editor.localStart)
		state.editor.localStart.Insert(dir)
		state.dialogError = ""
	}
}

// hostStartupFolders returns a host's configured SFTP startup folders when
// they apply: an SSH host whose file transfer protocol is SFTP, the same hosts
// whose editor offers the setting.
func hostStartupFolders(host Host) (local, remote string) {
	if host.Transfer != transferSFTP {
		return "", ""
	}
	return host.SFTPLocalStart, host.SFTPRemoteStart
}

// localStartupFolder is the directory a host's local startup folder names on
// this computer, or "" when none is configured or it is not a usable local
// path.
func localStartupFolder(host Host) string {
	configured, _ := hostStartupFolders(host)
	if configured == "" {
		return ""
	}
	directory, err := localStartupPath(configured)
	if err != nil {
		return ""
	}
	return directory
}

func localStartupPath(directory string) (string, error) {
	if suffix, ok := sftpclient.StartupHomeSuffix(directory); ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, filepath.FromSlash(suffix)), nil
	}
	// A relative local path would resolve against the process working directory,
	// which is not something the user chose.
	if !filepath.IsAbs(directory) {
		return "", errors.New("startup folder must be an absolute path")
	}
	return filepath.Clean(directory), nil
}
