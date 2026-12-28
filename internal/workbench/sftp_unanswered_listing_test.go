package workbench

import (
	"sync/atomic"
	"testing"
)

// The server never answers a listing the user has asked for. Leaving it gives
// it up, and the folder opened next does not have to wait behind it.
func TestSFTPFolderOpensAfterAnUnansweredListing(t *testing.T) {
	const docs = "/home/test/docs"
	for name, listing := range map[string]struct{ ask, leave func(*State, *sftpView) }{
		"folder": {
			func(state *State, view *sftpView) { state.navigateSFTPDirectory(view, docs) },
			func(state *State, view *sftpView) { state.cancelSFTPOperation(view) },
		},
		"destination browser": {
			func(state *State, view *sftpView) {
				view.dialog = sftpDialogMove
				state.openSFTPFolderPicker(view)
			},
			func(state *State, view *sftpView) {
				state.cancelSFTPFolder(view)
				view.dialog = sftpDialogNone
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			state, session, _, remote := openTestSFTP(t)
			var silent atomic.Bool
			asked, answer := make(chan struct{}), make(chan struct{})
			t.Cleanup(func() { close(answer) })
			silent.Store(true)
			remote.mu.Lock()
			remote.onRead = func(string) {
				if silent.CompareAndSwap(true, false) {
					close(asked)
					<-answer
				}
			}
			remote.mu.Unlock()

			listing.ask(state, session.files)
			<-asked
			listing.leave(state, session.files)
			state.navigateSFTPDirectory(session.files, docs)
			waitSFTP(t, state, session, func(view *sftpView) bool {
				return !view.busy && view.path == docs && len(view.rows) == 1
			})
		})
	}
}
