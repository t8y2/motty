package workbench

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"motty/internal/sftpclient"
)

// The double click on a local file has three settings, and only one of them
// transfers: opening in Motty previews the file, opening in the system's
// application hands it to the system, and only "upload to the server" queues a
// transfer. A video, an archive or a file over the preview limit is a preview
// that cannot succeed, not a reason to upload behind the user's back (#3661).

type localDoubleClickCase struct {
	name string
	// overLimit writes a file past the preview limit instead of fixed bytes.
	overLimit bool
	data      string
}

func localDoubleClickCases(t *testing.T) []localDoubleClickCase {
	t.Helper()
	return []localDoubleClickCase{
		{name: "movie.mp4", data: "\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom"},
		{name: "bundle.zip", data: "PK\x03\x04\x00\x00\x00\x00\x00\x00"},
		{name: "huge.txt", overLimit: true},
	}
}

func writeLocalDoubleClickFile(t *testing.T, directory, name string, test localDoubleClickCase, limit int) {
	t.Helper()
	data := []byte(test.data)
	if test.overLimit {
		data = bytes.Repeat([]byte{'a'}, limit+1)
	}
	if err := os.WriteFile(filepath.Join(directory, name), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// openDoubleClickFixture shows one local file in the file transfer workspace and
// returns the settled fixture. The local folder holds the two rows a listing
// always has: the parent row and the file.
func openDoubleClickFixture(t *testing.T, test localDoubleClickCase) (*State, *sftpWindow, *sftpPaneTab, *sftpPaneTab, *workbenchSFTPRemote) {
	t.Helper()
	state, _, w, localTab, remoteTab, remote, localDir := openSFTPWorkspaceFixture(t)
	writeLocalDoubleClickFile(t, localDir, test.name, test, filePreviewBytes(state.filePreviewMB))
	w.navigateTab(localTab, localDir)
	waitSFTPWorkspace(t, state, func() bool {
		return localTab.pendingLocal == "" && localTab.folder().path == localDir && len(localTab.folder().rows) == 2
	})
	return state, w, localTab, remoteTab, remote
}

func uploadedPath(test localDoubleClickCase) string {
	return "/home/test/" + test.name
}

func uploadStarted(view *sftpView) bool {
	for _, transfer := range view.transfers {
		if transfer.Operation == sftpclient.OperationUpload {
			return true
		}
	}
	return false
}

func requireNoUpload(t *testing.T, remote *workbenchSFTPRemote, remoteTab *sftpPaneTab, test localDoubleClickCase) {
	t.Helper()
	if uploadStarted(remoteTab.view) {
		t.Fatal("a double click uploaded " + test.name + " to the server")
	}
	for _, transfer := range remoteTab.view.transfers {
		if transfer.Operation == sftpclient.OperationUpload {
			t.Fatalf("a double click uploaded %s (%s)", test.name, transfer.Destination)
		}
	}
	remote.mu.Lock()
	_, uploaded := remote.files[uploadedPath(test)]
	remote.mu.Unlock()
	if uploaded {
		t.Fatalf("a double click uploaded %s to the server", test.name)
	}
}

// The default "open in Motty" setting keeps the file in a preview here. A file
// the preview cannot show still fails here, with the closable notice of #3671,
// and never reaches the server.
func TestOpenInMottyDoubleClickDoesNotUpload(t *testing.T) {
	for _, test := range localDoubleClickCases(t) {
		t.Run(test.name, func(t *testing.T) {
			state, _, _, remoteTab, remote := openDoubleClickFixture(t, test)
			w := state.sftpWorkspace
			w.activateEntry(0, rowIndexOnSide(t, w, 0, test.name), true)
			waitSFTPWorkspace(t, state, func() bool {
				return len(w.notices.items) == 1 || uploadStarted(remoteTab.view)
			})
			if uploadStarted(remoteTab.view) {
				t.Fatalf("a double click uploaded %s instead of opening it in Motty", test.name)
			}
			if title := w.notices.items[0].title; title != state.messages.FileWindow.CannotOpen {
				t.Fatalf("preview notice = %q, want %q", title, state.messages.FileWindow.CannotOpen)
			}
			requireNoUpload(t, remote, remoteTab, test)
		})
	}
}

// Choosing to open in the system's application hands exactly that file to the
// system: no preview window and no transfer either.
func TestOpenLocallyDoubleClickDoesNotUpload(t *testing.T) {
	for _, test := range localDoubleClickCases(t) {
		t.Run(test.name, func(t *testing.T) {
			state, _, _, remoteTab, remote := openDoubleClickFixture(t, test)
			state.sftpLocalDoubleClick = localDoubleClickSystem
			var opened []string
			state.options.OpenPath = func(path string) error {
				opened = append(opened, path)
				return nil
			}
			w := state.sftpWorkspace
			w.activateEntry(0, rowIndexOnSide(t, w, 0, test.name), true)
			state.Wake()
			if len(opened) != 1 || filepath.Base(opened[0]) != test.name {
				t.Fatalf("system open calls = %v, want one call for %s", opened, test.name)
			}
			if len(state.fileWindows.documents) != 0 || len(w.notices.items) != 0 {
				t.Fatalf("system open also previewed: documents=%d notices=%+v", len(state.fileWindows.documents), w.notices.items)
			}
			requireNoUpload(t, remote, remoteTab, test)
		})
	}
}

// Only "upload to the server" turns the double click into a transfer, for the
// kinds a preview would refuse too.
func TestUploadDoubleClickTransfers(t *testing.T) {
	for _, test := range localDoubleClickCases(t) {
		t.Run(test.name, func(t *testing.T) {
			state, _, _, remoteTab, remote := openDoubleClickFixture(t, test)
			state.sftpLocalDoubleClick = localDoubleClickUpload
			w := state.sftpWorkspace
			w.activateEntry(0, rowIndexOnSide(t, w, 0, test.name), true)
			waitSFTPWorkspace(t, state, func() bool {
				return workspaceTransferCompleted(remoteTab.view, sftpclient.OperationUpload, uploadedPath(test))
			})
			remote.mu.Lock()
			_, uploaded := remote.files[uploadedPath(test)]
			remote.mu.Unlock()
			if !uploaded {
				t.Fatalf("%s was reported uploaded but is missing on the server", test.name)
			}
			if len(state.fileWindows.documents) != 0 {
				t.Fatalf("an upload double click also opened %d previews", len(state.fileWindows.documents))
			}
		})
	}
}
