package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestRDPPasteImmediatelyAfterClosingOverlay(t *testing.T) {
	for _, overlay := range []string{"dialog", "region"} {
		t.Run(overlay, func(t *testing.T) {
			state, session, remote := confirmingDesktopState(t, true)
			remote.status.Ready = true
			if overlay == "dialog" {
				state.modal = modalDesktopResolution
			} else {
				session.desk.picking = true
			}
			state.Wake()
			if overlay == "dialog" {
				state.closeModal()
			} else {
				session.desk.picking = false
			}
			// No wake between closing the overlay and the first paste.
			desktopClipboardChord(state, "v", true)
			remote.checkChords(t, "")
			remote.status.Accepted = true
			state.Wake()
			state.Wake()
			remote.checkChords(t, "v")
		})
	}
}

func TestRDPOverlayCancelsPendingPaste(t *testing.T) {
	for _, overlay := range []string{"dialog", "region", "confirmation during region selection"} {
		t.Run(overlay, func(t *testing.T) {
			state, session, remote := confirmingDesktopState(t, true)
			remote.status.Ready = true
			desktopClipboardChord(state, "v", true)
			// Both input events can finish before a frame or network wake.
			if overlay == "dialog" {
				state.modal = modalDesktopResolution
			} else {
				session.desk.picking = true
			}
			state.afterEvent(&gfx.EventResult{})
			remote.status.Accepted = true
			if overlay == "confirmation during region selection" {
				state.Wake()
				remote.checkChords(t, "")
			}
			if overlay == "dialog" {
				state.closeModal()
			} else {
				session.desk.picking = false
			}
			state.afterEvent(&gfx.EventResult{})
			state.Wake()
			remote.checkChords(t, "")
		})
	}
}
