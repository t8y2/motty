package workbench

import (
	"context"
	"errors"
	"fmt"

	"github.com/vivaui/viva/text"

	"motty/internal/adb"
)

// The device tab's screen-mirroring button, in the pane's tools.
var (
	adbHits      = tree.Feature("adb")
	hitADBMirror = tree.ID(adbHits, "mirror")
)

// clickADBMirror opens the active device tab's screen in scrcpy.
func (state *State) clickADBMirror() {
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || session.host.Protocol != protocolADB {
		return
	}
	state.launchADBMirror(session.host)
}

// scanADBDevices refreshes the host form's device list off the window thread.
// A wireless selector typed in the device field is connected first, since adb
// lists a wireless device only once it is connected. A result for a dialog
// that has since closed or loaded another host is ignored.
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
	scan, selector := state.options.ADBDevices, editor.value(fieldAddress)
	go func() {
		devices, err := scan(ctx, selector)
		state.aiPost(func(state *State) {
			editor := &state.editor
			if generation != editor.adbScanGeneration || state.modal != modalNewHost {
				return
			}
			editor.adbScanning = false
			editor.adbScanCancel = nil
			switch {
			case err != nil:
				editor.adbDevices = devices
				state.dialogError = state.adbError(err, selector)
			case len(devices) == 0:
				editor.adbDevices = devices
				state.dialogError = state.messages.Tools.ADBNoDevices
			default:
				editor.adbDevices = devices
				// One connected device needs no choice: fill it in, unless the
				// user already typed a selector of their own.
				if len(devices) == 1 && devices[0].State == "device" && editor.value(fieldAddress) == "" {
					editor.address = text.Editor{}
					editor.address.Insert(devices[0].Serial)
					state.dialogError = ""
				}
			}
		})
	}()
}

// adbError explains a failed detection in the dialog.
func (state *State) adbError(err error, selector string) string {
	switch {
	case errors.Is(err, adb.ErrADBNotFound):
		return state.messages.Tools.ADBNotFound
	case errors.Is(err, adb.ErrConnectFailed):
		return fmt.Sprintf(state.messages.Tools.ADBConnectFailedFmt, selector)
	}
	return state.messages.Tools.ADBDiscoveryFailed
}

// launchADBMirror opens scrcpy for one host. The action is explicit, so the
// window is never spawned by connecting; a second request for the same host
// while the first is starting is ignored. The result is a notice on the window
// thread, since the launch runs off it.
func (state *State) launchADBMirror(host Host) {
	key := host.CatalogID
	if key == "" {
		key = host.Address
	}
	if state.adbMirroring == nil {
		state.adbMirroring = make(map[string]bool)
	}
	if state.adbMirroring[key] {
		return
	}
	state.adbMirroring[key] = true
	launch, selector := state.options.LaunchADBMirror, host.Address
	go func() {
		err := launch(selector)
		state.aiPost(func(state *State) {
			delete(state.adbMirroring, key)
			if err != nil {
				state.showActionFailure(state.messages.Tools.ADBMirror, err, state.adbMirrorError(err))
				return
			}
			state.showActionInfo(state.messages.Tools.ADBMirror, fmt.Sprintf(state.messages.Tools.ADBMirrorLaunchedFmt, host.Label))
		})
	}()
}

// adbMirrorError explains a launch that failed.
func (state *State) adbMirrorError(err error) string {
	switch {
	case errors.Is(err, adb.ErrScrcpyNotFound):
		return state.messages.Tools.ADBScrcpyNotFound
	case errors.Is(err, adb.ErrADBNotFound):
		return state.messages.Tools.ADBNotFound
	default:
		return state.messages.Tools.ADBMirrorFailed
	}
}
