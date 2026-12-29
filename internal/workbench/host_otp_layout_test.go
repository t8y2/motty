package workbench

import (
	"testing"

	"motty/internal/i18n"
)

func TestHostOTPActionsWrapWithoutClipping(t *testing.T) {
	for _, tc := range []struct {
		name     string
		protocol hostProtocol
	}{{"SSH", protocolSSH}, {"RDP", protocolRDP}} {
		t.Run(tc.name, func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			state.setLanguage(i18n.Russian)
			defer state.setInterfaceTextSize(state.interfaceTextSize)
			state.setInterfaceTextSize(interfaceTextSizeMax)
			driver := modalEventDriverSize(t, state, 720, 1000)
			state.openHostDialog()
			state.editor.setProtocol(tc.protocol)
			state.editor.otpSaved = true
			state.editor.otpOpen = true
			state.editor.appendTOTP = true
			for _, removing := range []bool{false, true} {
				state.editor.otpRemove = removing
				if err := driver.Paint(); err != nil {
					t.Fatal(err)
				}
				scan := paintedHit(t, driver, hitDialogOTPScan)
				paste := paintedHit(t, driver, hitDialogOTPPaste)
				remove := paintedHit(t, driver, hitDialogOTPRemove)
				checkButtonLabels(t, driver, state.editor.form.viewport, scan, paste, remove)
				if remove.Bounds.Y < scan.Bounds.Y || remove.Bounds.Y < paste.Bounds.Y {
					t.Fatalf("remove action is above earlier actions: scan=%v paste=%v remove=%v", scan.Bounds, paste.Bounds, remove.Bounds)
				}
				if scan.Bounds.Y == remove.Bounds.Y && remove.Bounds.X <= paste.Bounds.X {
					t.Fatalf("actions are not in reading order: paste=%v remove=%v", paste.Bounds, remove.Bounds)
				}
			}
		})
	}
}
