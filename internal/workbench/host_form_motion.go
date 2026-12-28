package workbench

import (
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// Match Viva's accordion. Measure the dialog at its destination before
// animating: a long SSH form may already fill the available window.
var hostFormMotion = gfx.Motion{Duration: 200 * time.Millisecond, Easing: gfx.EaseSettle}

type hostSections struct {
	otp, details, folders, advanced float32
}

func (editor *hostEditor) sectionTargets() (target hostSections) {
	if editor.detailsOpen {
		target.details = 1
	}
	if editor.otpOpen {
		target.otp = 1
	}
	if editor.startFoldersOpen {
		target.folders = 1
	}
	if editor.advancedOpen {
		target.advanced = 1
	}
	return target
}

func (editor *hostEditor) animateSections(target hostSections) hostSections {
	c := ui.Canvas()
	target.details = c.Animate(hitDialogDetails, 0, target.details, hostFormMotion)
	if editor.protocol == protocolSSH {
		target.otp = c.Animate(hitDialogOTPSection, 0, target.otp, hostFormMotion)
	}
	if editor.showsStartFolders() {
		target.folders = c.Animate(hitStartFolders, 0, target.folders, hostFormMotion)
	}
	if idleKeepAliveProtocol(editor.protocol) || editor.protocol == protocolWSL || editor.protocol == protocolLocal {
		target.advanced = c.Animate(hitDialogAdvanced, 0, target.advanced, hostFormMotion)
	}
	return target
}

func (form *hostFormScroll) dialogHeight(viewport gfx.Rect, height float32) float32 {
	motion := hostFormMotion
	if form.dialogViewport != viewport {
		// Track a window resize directly, including a change of sidebar mode.
		motion = gfx.Motion{}
		form.dialogViewport = viewport
	}
	return ui.Canvas().Animate(hitHostFormViewport, 0, height, motion)
}

// Keep exiting rows in natural layout for Reveal, but remove them from the
// form's own tab order as soon as the section is closed.
func (state *State) declareHostSectionRows(open bool, progress float32, rows func()) ui.Box {
	if !open && progress == 0 {
		return ui.Box{}
	}
	body, flags := &state.editor.form.body, &state.chrome.flags
	fields, checks := body.fieldCount, flags.stopCount
	panel := ui.Column().FillWidth().Disabled(!open)
	if progress < 1 {
		panel = panel.Reveal(progress)
	}
	panel.Children(rows)
	if !open {
		body.fieldCount, flags.stopCount = fields, checks
	}
	return panel
}
