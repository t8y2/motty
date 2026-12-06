package workbench

import (
	"context"
	"errors"

	"github.com/vivaui/viva/text"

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
				state.dialogError = state.adbError(err)
			case len(devices) == 0:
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

// adbError explains a failed device list in the dialog.
func (state *State) adbError(err error) string {
	if errors.Is(err, adb.ErrADBNotFound) {
		return state.messages.Tools.ADBNotFound
	}
	return state.messages.Tools.ADBDiscoveryFailed
}
