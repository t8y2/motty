package workbench

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vivaui/viva/app"
	"motty/internal/sftpclient"
)

func unexpectedPicker(t *testing.T, name string) func(app.OpenDirectoryOptions) (string, error) {
	t.Helper()
	return func(app.OpenDirectoryOptions) (string, error) {
		t.Errorf("unexpected %s picker", name)
		return "", app.ErrCanceled
	}
}

func openRemoteWithLocalFolder(t *testing.T, state *State, session *Session, local string) *sftpView {
	t.Helper()
	view := openLocalPane(t, state, session, local)
	state.Click(hitSFTPPaneToggle)
	if view.local {
		t.Fatal("panel stayed on this computer's files")
	}
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && len(view.rows) == 2 })
	return view
}

// A download goes to the folder this computer's side of the panel shows, not
// the configured default folder, and asks for nothing on the way.
func TestSFTPDownloadDefaultsToTheLocalFolderOnShow(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	configured := t.TempDir()
	state.sftpDownloadDirectory = configured
	local := t.TempDir()
	view := openRemoteWithLocalFolder(t, state, session, local)
	state.options.SaveFile = func(app.SaveFileOptions) (string, error) {
		t.Error("unexpected save picker")
		return "", app.ErrCanceled
	}
	state.options.OpenDirectory = unexpectedPicker(t, "directory")
	clickSFTPRow(t, state, view, "notes.txt")
	state.Click(hitSFTPDownload)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return len(view.transfers) == 1 && view.transfers[0].State == sftpclient.TransferCompleted
	})
	if data, err := os.ReadFile(filepath.Join(local, "notes.txt")); err != nil || string(data) != "hello world" {
		t.Fatalf("local download = %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(configured, "notes.txt")); !os.IsNotExist(err) {
		t.Fatalf("download also reached the configured folder: %v", err)
	}
	if view.lfolder.path != local {
		t.Fatalf("local folder = %q, want %q", view.lfolder.path, local)
	}
}

// Ask-every-time keeps asking even while a local folder is on show.
func TestSFTPAskEveryTimeStillAsksWithALocalFolder(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	state.sftpDownloadDirectory = ""
	local := t.TempDir()
	view := openRemoteWithLocalFolder(t, state, session, local)
	target := filepath.Join(t.TempDir(), "picked.txt")
	var asked app.SaveFileOptions
	state.options.SaveFile = func(options app.SaveFileOptions) (string, error) {
		asked = options
		return target, nil
	}
	state.options.OpenDirectory = unexpectedPicker(t, "directory")
	clickSFTPRow(t, state, view, "notes.txt")
	if label, ok := menuRowsLabel(state.sftpMenuRows(session, view), hitSFTPMenuDownload); !ok || label != state.messages.SFTPDownload {
		t.Fatalf("download menu row while asking = %q, %v", label, ok)
	}
	state.Click(hitSFTPDownload)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return len(view.transfers) == 1 && view.transfers[0].State == sftpclient.TransferCompleted
	})
	if asked.SuggestedName != "notes.txt" {
		t.Fatalf("save picker name = %q", asked.SuggestedName)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "hello world" {
		t.Fatalf("picked download = %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(local, "notes.txt")); !os.IsNotExist(err) {
		t.Fatalf("download ignored the ask setting: %v", err)
	}
}

// Download to… always asks for a folder, starting from this computer's folder
// on show, and saves there without changing the download settings.
func TestSFTPDownloadToChoosesFolderDefaultingToTheLocalFolder(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	configured := t.TempDir()
	state.sftpDownloadDirectory = configured
	local := t.TempDir()
	view := openRemoteWithLocalFolder(t, state, session, local)
	clickSFTPRow(t, state, view, "notes.txt")
	rows := state.sftpMenuRows(session, view)
	if label, ok := menuRowsLabel(rows, hitSFTPMenuDownloadTo); !ok || label != state.messages.Tools.DownloadTo {
		t.Fatalf("download-to menu row = %q, %v", label, ok)
	}
	if label, ok := menuRowsLabel(rows, hitSFTPMenuDownload); !ok || label != state.messages.Tools.DownloadHere {
		t.Fatalf("download menu row = %q, %v", label, ok)
	}
	chosen := t.TempDir()
	var picker app.OpenDirectoryOptions
	state.options.OpenDirectory = func(options app.OpenDirectoryOptions) (string, error) {
		picker = options
		return chosen, nil
	}
	state.options.SaveFile = func(app.SaveFileOptions) (string, error) {
		t.Error("unexpected save picker")
		return "", app.ErrCanceled
	}
	state.chooseSFTPMenu(hitSFTPMenuDownloadTo)
	if picker.Title != state.messages.SFTPDownloadDirectoryTitle || picker.InitialDirectory != local {
		t.Fatalf("picker options = %+v, want title %q and initial %q", picker, state.messages.SFTPDownloadDirectoryTitle, local)
	}
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return len(view.transfers) == 1 && view.transfers[0].State == sftpclient.TransferCompleted
	})
	if data, err := os.ReadFile(filepath.Join(chosen, "notes.txt")); err != nil || string(data) != "hello world" {
		t.Fatalf("chosen download = %q, %v", data, err)
	}
	if state.sftpDownloadDirectory != configured || view.lfolder.path != local {
		t.Fatalf("settings changed: download folder %q, local folder %q", state.sftpDownloadDirectory, view.lfolder.path)
	}
	if _, err := os.Stat(filepath.Join(configured, "notes.txt")); !os.IsNotExist(err) {
		t.Fatalf("download also reached the configured folder: %v", err)
	}
}

func TestSFTPWorkspaceDownloadDefaultsToTheLocalPane(t *testing.T) {
	state, w, _, host, local := dualSFTPFixture(t, 1)
	ui := host.windows[0].view
	view := w.testRemoteView()
	configured := t.TempDir()
	state.sftpDownloadDirectory = configured
	state.options.SaveFile = func(app.SaveFileOptions) (string, error) {
		t.Error("unexpected save picker")
		return "", app.ErrCanceled
	}
	state.options.OpenDirectory = unexpectedPicker(t, "directory")
	row := dualHit(t, ui, dualRow(t, w, false, "notes.txt"))
	if err := ui.RightClick(row.X+row.Width/2, row.Y+row.Height/2); err != nil {
		t.Fatal(err)
	}
	dualClickMenuLabel(t, ui, state.messages.SFTPDownload)
	dualWait(t, state, w, ui, func() bool {
		return workspaceTransferCompleted(view, sftpclient.OperationDownload, filepath.Join(local, "notes.txt"))
	})
	if data, err := os.ReadFile(filepath.Join(local, "notes.txt")); err != nil || string(data) != "hello world" {
		t.Fatalf("local pane download = %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(configured, "notes.txt")); !os.IsNotExist(err) {
		t.Fatalf("download also reached the configured folder: %v", err)
	}
}

func TestSFTPWorkspaceDownloadToChoosesFolder(t *testing.T) {
	state, w, _, host, local := dualSFTPFixture(t, 1)
	ui := host.windows[0].view
	view := w.testRemoteView()
	state.sftpDownloadDirectory = t.TempDir()
	chosen := t.TempDir()
	var picker app.OpenDirectoryOptions
	state.options.OpenDirectory = func(options app.OpenDirectoryOptions) (string, error) {
		picker = options
		return chosen, nil
	}
	row := dualHit(t, ui, dualRow(t, w, false, "notes.txt"))
	if err := ui.RightClick(row.X+row.Width/2, row.Y+row.Height/2); err != nil {
		t.Fatal(err)
	}
	dualClickMenuLabel(t, ui, state.messages.Tools.DownloadTo)
	if picker.Title != state.messages.SFTPDownloadDirectoryTitle || picker.InitialDirectory != local {
		t.Fatalf("picker options = %+v, want title %q and initial %q", picker, state.messages.SFTPDownloadDirectoryTitle, local)
	}
	dualWait(t, state, w, ui, func() bool {
		return workspaceTransferCompleted(view, sftpclient.OperationDownload, filepath.Join(chosen, "notes.txt"))
	})
	if data, err := os.ReadFile(filepath.Join(chosen, "notes.txt")); err != nil || string(data) != "hello world" {
		t.Fatalf("chosen download = %q, %v", data, err)
	}
}
