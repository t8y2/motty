package workbench

import (
	"context"
	"errors"
	"fmt"

	"motty/internal/adb"
)

// scanADBDevices refreshes the host form's device list off the window thread.
// A result for a dialog that has since closed or loaded another host is ignored.
func (state *State) scanADBDevices() {
	editor := &state.editor
	if editor.adbScanning {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	editor.adbScanCancel = cancel
	editor.adbScanning = true
	editor.adbScanGeneration++
	generation := editor.adbScanGeneration
	state.dialogError = ""
	scan := state.options.ADBDevices
	go func() {
		devices, err := scan(ctx)
		state.aiPost(func(state *State) {
			editor := &state.editor
			if generation != editor.adbScanGeneration || state.modal != modalNewHost {
				return
			}
			editor.adbScanning = false
			editor.adbScanCancel = nil
			switch {
			case err != nil:
				state.dialogError = state.adbError(err, false)
			case len(devices) == 0:
				state.dialogError = state.messages.Tools.ADBNoDevices
			default:
				editor.adbDevices = devices
			}
		})
	}()
}

// launchADBHost opens an independent scrcpy window. It intentionally creates no
// Session: an external window has no terminal, pane, reconnect loop or tab to
// restore. Failures are reported on the window thread and leave the deck alone.
func (state *State) launchADBHost(host Host) {
	key := host.CatalogID
	if key == "" {
		key = host.Address
	}
	if state.adbLaunching == nil {
		state.adbLaunching = make(map[string]bool)
	}
	if state.adbLaunching[key] {
		return
	}
	state.adbLaunching[key] = true
	state.status = fmt.Sprintf(state.messages.Tools.ADBLaunchingFmt, host.Label)
	launch := state.options.LaunchADB
	go func() {
		err := launch(host.Address)
		state.aiPost(func(state *State) {
			delete(state.adbLaunching, key)
			if err != nil {
				state.showActionFailure(state.messages.Connect, err, state.adbError(err, true))
				return
			}
			state.showActionInfo(state.messages.Connect, fmt.Sprintf(state.messages.Tools.ADBLaunchedFmt, host.Label))
		})
	}()
}

func (state *State) adbError(err error, launching bool) string {
	switch {
	case errors.Is(err, adb.ErrADBNotFound):
		return state.messages.Tools.ADBNotFound
	case errors.Is(err, adb.ErrScrcpyNotFound):
		return state.messages.Tools.ADBScrcpyNotFound
	case launching:
		return state.messages.Tools.ADBLaunchFailed
	default:
		return state.messages.Tools.ADBDiscoveryFailed
	}
}
