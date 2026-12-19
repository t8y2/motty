package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
)

// openMainWindowForTest opens the workbench's main window, so the application
// runner has a window even when the test expects no File transfer window.
func openMainWindowForTest(t *testing.T, state *State, application *app.Application) {
	t.Helper()
	var invalidator app.Invalidator
	config := state.WindowConfig(app.Config{
		Title: "Motty", Width: 1200, Height: 800, Tree: Tree(),
		Invalidator: &invalidator,
		Paint:       state.Paint, OnWake: state.Wake, OnPointer: state.Pointer,
		OnKey: state.Key, OnShortcut: state.Shortcut, OnScroll: state.Scroll,
		OnFileDrop: state.FileDrop,
	})
	if _, err := application.OpenWindow(config, nil); err != nil {
		t.Fatalf("open main window: %v", err)
	}
	state.options.Invalidate = invalidator.Invalidate
}

// fileTransferWindowCount counts this state's standalone File transfer windows.
func fileTransferWindowCount(state *State, host *remoteWindowHost) int {
	count := 0
	for _, window := range host.windows {
		if window.config.Title == state.messages.SFTPWindow.Title {
			count++
		}
	}
	return count
}

// TestCloseLastTabDoesNotOpenFileTransferWindow is the regression for #3510:
// with "Show file transfer tab by default" on, closing the last tab used to
// pop the File transfer workspace out into its own window.
func TestCloseLastTabDoesNotOpenFileTransferWindow(t *testing.T) {
	for _, pinned := range []bool{true, false} {
		name := "setting-off"
		if pinned {
			name = "setting-on"
		}
		t.Run(name, func(t *testing.T) {
			withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
				state, _, _ := newModuleWindowTestState(t, application)
				openMainWindowForTest(t, state, application)
				state.sftpPinnedTab = pinned
				state.setModuleWindowMode(moduleSFTPWorkspace, moduleModeWindow)
				_, session := addConnectedTestSession(t, state, 910, "prod", "10.0.0.10")
				state.closeSession(session.ID)

				if state.sftpWorkspaceDetached() || fileTransferWindowCount(state, host) != 0 {
					t.Fatalf("closing the last tab opened the File transfer window: detached=%t windows=%d",
						state.sftpWorkspaceDetached(), fileTransferWindowCount(state, host))
				}
				if state.activeSection != sectionHosts {
					t.Fatalf("activeSection after closing the last tab = %v, want sectionHosts", state.activeSection)
				}
				if state.pinnedSFTPCount() != 0 {
					t.Fatalf("closing the last tab opened File transfer sub-tabs: count=%d, want 0", state.pinnedSFTPCount())
				}
				if state.pinnedSFTPTabVisible() != pinned {
					t.Fatalf("pinned tab visible = %t, want %t", state.pinnedSFTPTabVisible(), pinned)
				}
			})
		})
	}
}

// TestCloseTabWithAnotherOpenKeepsNeighbourAndWindowClosed checks that a close
// with tabs still open hands over to its neighbour and never opens the File
// transfer window.
func TestCloseTabWithAnotherOpenKeepsNeighbourAndWindowClosed(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, _ := newModuleWindowTestState(t, application)
		openMainWindowForTest(t, state, application)
		state.sftpPinnedTab = true
		state.setModuleWindowMode(moduleSFTPWorkspace, moduleModeWindow)
		neighbour, _ := addConnectedTestSession(t, state, 911, "prod-a", "10.0.0.11")
		_, closing := addConnectedTestSession(t, state, 912, "prod-b", "10.0.0.12")
		state.closeSession(closing.ID)

		if state.deck.ActiveWorkspace() != neighbour {
			t.Fatalf("active workspace after close = %v, want neighbour %v", state.deck.ActiveWorkspace(), neighbour)
		}
		if state.sftpWorkspaceDetached() || fileTransferWindowCount(state, host) != 0 {
			t.Fatalf("closing a tab with another open opened the File transfer window: detached=%t windows=%d",
				state.sftpWorkspaceDetached(), fileTransferWindowCount(state, host))
		}
		if !state.pinnedSFTPTabVisible() {
			t.Fatal("pinned File transfer tab disappeared with the setting on")
		}
	})
}

// TestPinnedFileTransferStillOpensWindowOnUserRequest keeps the explicit way
// into the File transfer window working: a user action, not a tab close.
func TestPinnedFileTransferStillOpensWindowOnUserRequest(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, _ := newModuleWindowTestState(t, application)
		openMainWindowForTest(t, state, application)
		state.sftpPinnedTab = true
		state.setModuleWindowMode(moduleSFTPWorkspace, moduleModeWindow)
		_, session := addConnectedTestSession(t, state, 913, "prod", "10.0.0.13")
		session.conn = &fakeConn{}
		state.openSFTPWindow(session)

		if !state.sftpWorkspaceDetached() || fileTransferWindowCount(state, host) != 1 {
			t.Fatalf("explicit File transfer request did not open its window: detached=%t windows=%d",
				state.sftpWorkspaceDetached(), fileTransferWindowCount(state, host))
		}
		if state.pinnedSFTPCount() < 2 {
			t.Fatalf("explicit File transfer request left count=%d, want Local + remote", state.pinnedSFTPCount())
		}
	})
}

// TestCloseLastTabInMainModeKeepsPinnedHandover keeps the earlier in-main
// handover: with the workspace hosted in the main window, the pinned File
// transfer tab still takes the front when the last regular tab closes, without
// any standalone window.
func TestCloseLastTabInMainModeKeepsPinnedHandover(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, _ := newModuleWindowTestState(t, application)
		openMainWindowForTest(t, state, application)
		state.sftpPinnedTab = true
		_, session := addConnectedTestSession(t, state, 914, "prod", "10.0.0.14")
		state.closeSession(session.ID)

		if state.sftpWorkspaceDetached() || fileTransferWindowCount(state, host) != 0 {
			t.Fatalf("closing the last tab in main mode opened the File transfer window: detached=%t windows=%d",
				state.sftpWorkspaceDetached(), fileTransferWindowCount(state, host))
		}
		if state.activeSection != sectionSFTP {
			t.Fatalf("activeSection after closing the last tab in main mode = %v, want sectionSFTP", state.activeSection)
		}
		if state.pinnedSFTPCount() == 0 {
			t.Fatal("main-mode handover left the File transfer workspace empty")
		}
	})
}

// TestShouldOpenFileTransferWindow pins the close-versus-request policy: a tab
// close never opens the window, whatever the setting, the tabs left or an
// existing window; an explicit request still opens one when none is open.
func TestShouldOpenFileTransferWindow(t *testing.T) {
	tests := []struct {
		name      string
		pinned    bool
		remaining int
		window    bool
		cause     fileTransferCause
		want      bool
	}{
		{"close last tab, setting on", true, 0, false, fileTransferAfterTabClose, false},
		{"close last tab, setting on, window already open", true, 0, true, fileTransferAfterTabClose, false},
		{"close last tab, setting off", false, 0, false, fileTransferAfterTabClose, false},
		{"close with other tabs left", true, 1, false, fileTransferAfterTabClose, false},
		{"user request with no window open", true, 0, false, fileTransferByUser, true},
		{"user request with window already open", true, 0, true, fileTransferByUser, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := shouldOpenFileTransferWindow(test.pinned, test.remaining, test.window, test.cause)
			if got != test.want {
				t.Fatalf("shouldOpenFileTransferWindow(pinned=%t, remaining=%d, window=%t, cause=%v) = %t, want %t",
					test.pinned, test.remaining, test.window, test.cause, got, test.want)
			}
		})
	}
}
