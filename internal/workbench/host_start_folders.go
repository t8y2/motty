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
	return editor.protocol == protocolSSH && !editor.bootTerminal() && editor.transfer == transferSFTP
}

func (state *State) startFoldersHeight() float32 {
	if !state.editor.showsStartFolders() {
		return 0
	}
	if state.editor.startFoldersOpen {
		return advancedHeaderHeight + 2*hostFormRowHeight
	}
	return advancedHeaderHeight
}

func (state *State) declareHostStartFolders(c ui.C) {
	editor, m := &state.editor, state.messages.Tools
	form := &editor.form
	ui.Column(c).Height(state.startFoldersHeight()).Children(func() {
		form.body.startHeader, form.body.startIcon = state.declareHostSectionHeader(c, hitStartFolders, m.StartFolders, editor.startFoldersOpen)
		if !editor.startFoldersOpen {
			return
		}
		ui.Row(c).Height(hostFormRowHeight).Gap(8).Children(func() {
			field := ui.Slot(c).Grow(1)
			state.declareHostTextField(c, field, &form.localStartField, hitDialogLocalStartFolder, &editor.localStart, m.LocalStartFolder, "", false, hostFormRowHeight)
			form.body.startBrowse = ui.Button(c, state.messages.SFTPFolderBrowse).Secondary().MarginTop(20).Hit(hitStartBrowse, state.messages.SFTPFolderBrowse)
		})
		field := ui.Slot(c).Height(hostFormRowHeight)
		state.declareHostTextField(c, field, &form.remoteStartField, hitDialogRemoteStartFolder, &editor.remoteStart, m.RemoteStartFolder, "", false, hostFormRowHeight)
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
