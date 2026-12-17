package workbench

import (
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// containerReadOnly reports whether the view is a container opened in the
// default view-only mode, where browsing and reading text files are allowed but
// changes are refused until the user switches it to editing.
func (view *sftpView) containerReadOnly() bool {
	return view != nil && view.container && view.readOnly
}

func sftpDialogMutatesContainer(dialog sftpDialogKind) bool {
	switch dialog {
	case sftpDialogCreateDirectory, sftpDialogCreateFile, sftpDialogMove,
		sftpDialogDelete, sftpDialogDeleteForce, sftpDialogChmod, sftpDialogChown,
		sftpDialogSymlink, sftpDialogExtract, sftpDialogCompress,
		sftpDialogBrowseCreateDirectory:
		return true
	}
	return false
}

type containerReadOnlyPrompt struct {
	view *sftpView
	run  func(allowOnce bool)
}

// beginContainerWrite runs a mutating action, or asks how to proceed when the
// container is view-only: allow this operation once, switch to edit mode, or
// cancel. The action receives allowOnce=true for the first choice and must run
// assuming permission; nested guards see view.readOnlyGrant.
func (state *State) beginContainerWrite(view *sftpView, action func(allowOnce bool)) bool {
	if view == nil || !view.containerReadOnly() || view.readOnlyGrant {
		action(false)
		return true
	}
	if state.modal == modalContainerReadOnly {
		return false
	}
	state.containerPrompt = containerReadOnlyPrompt{view: view, run: action}
	state.modal = modalContainerReadOnly
	state.invalidateContainerPrompt(view)
	return false
}

func (state *State) invalidateContainerPrompt(view *sftpView) {
	if view != nil && view.detached != nil {
		view.detached.invalidate()
	}
	if state.options.Invalidate != nil {
		state.options.Invalidate()
	}
	state.invalidateWindow()
}

func (state *State) clearContainerPrompt() {
	p := state.containerPrompt
	state.containerPrompt = containerReadOnlyPrompt{}
	if state.modal == modalContainerReadOnly {
		state.modal = modalNone
	}
	state.invalidateContainerPrompt(p.view)
}

// cancelContainerReadOnlyPrompt drops a pending prompt if its view goes away.
func (state *State) cancelContainerReadOnlyPrompt(view *sftpView) {
	if state.modal == modalContainerReadOnly && (state.containerPrompt.view == view || view == nil) {
		state.clearContainerPrompt()
	}
}

func (state *State) clickContainerReadOnlyPrompt(id gfx.ID) {
	p := state.containerPrompt
	switch id {
	case hitContainerWriteAllow:
		state.containerPrompt = containerReadOnlyPrompt{}
		state.modal = modalNone
		if p.view != nil && p.run != nil {
			p.view.readOnlyGrant = true
			p.run(true)
			p.view.readOnlyGrant = false
		}
		state.invalidateContainerPrompt(p.view)
	case hitContainerWriteEdit:
		state.containerPrompt = containerReadOnlyPrompt{}
		state.modal = modalNone
		if p.view != nil {
			state.applyContainerReadOnly(p.view, false)
			if p.run != nil {
				p.run(false)
			}
		}
		state.invalidateContainerPrompt(p.view)
	case hitContainerWriteCancel, hitContainerWriteDismiss, hitContainerWriteClose:
		state.clearContainerPrompt()
	}
}

func (state *State) containerReadOnlyPromptKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if state.modal != modalContainerReadOnly || event.Release || event.Repeat {
		return gfx.EventResult{}, false
	}
	if event.Key == gfx.KeyEscape {
		state.clickContainerReadOnlyPrompt(hitContainerWriteCancel)
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	if event.Key != gfx.KeyEnter {
		return gfx.EventResult{}, false
	}
	switch event.Target {
	case hitContainerWriteAllow, hitContainerWriteEdit, hitContainerWriteCancel:
		state.clickContainerReadOnlyPrompt(event.Target)
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	return gfx.EventResult{}, false
}

func (state *State) declareContainerReadOnlyDialog() {
	messages := state.messages
	viewport := dialogViewport()
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), viewport, 440, messages.SFTPWindow.ContainerReadOnlyDescription, 0)
	dialog := ui.Dialog(ui.DialogSpec{
		Title:          messages.SFTPWindow.ContainerReadOnlyTitle,
		Description:    messages.SFTPWindow.ContainerReadOnlyDescription,
		Width:          440,
		Height:         height,
		Layer:          dialogLayer,
		Scope:          dialogScope,
		DismissID:      hitContainerWriteDismiss,
		CloseID:        hitContainerWriteClose,
		InitialFocusID: hitContainerWriteAllow,
	})
	dialog.Body(func() {})
	dialog.Footer(func() {
		state.dialogActionFooter(
			components.ButtonAction{ID: hitContainerWriteCancel, Label: messages.Cancel, Variant: components.ButtonSecondary},
			components.ButtonAction{ID: hitContainerWriteEdit, Label: messages.SFTPWindow.ContainerReadOnlySwitchEdit, Variant: components.ButtonSecondary},
			components.ButtonAction{ID: hitContainerWriteAllow, Label: messages.SFTPWindow.ContainerReadOnlyAllowOnce, Variant: components.ButtonPrimary},
		)
	})
}

func (state *State) containerReadOnlyButton(view *sftpView) (label, tip string) {
	m := state.messages.SFTPWindow
	if view.containerReadOnly() {
		return m.ContainerViewOnly, m.ContainerViewOnlyTip
	}
	return m.ContainerEdit, m.ContainerEditTip
}

// containerModeIcon returns the glyph and hover hint of the mode toggle: an
// eye while the container is view-only, a pencil while editing. The hint names
// the mode a click switches to.
func (state *State) containerModeIcon(view *sftpView) (uint8, string) {
	m := state.messages.SFTPWindow
	if view.containerReadOnly() {
		return iconEye, m.ContainerViewOnlyTip
	}
	return iconPencil, m.ContainerEditTip
}

// declareContainerModeIcon declares the compact eye/pencil mode toggle placed
// directly after the container name.
func (state *State) declareContainerModeIcon(view *sftpView, id gfx.ID, size float32) ui.Box {
	glyph, tip := state.containerModeIcon(view)
	style := iconButtonQuiet
	if !view.containerReadOnly() {
		style = iconButtonActive
	}
	return state.declareIconButtonWithOptions(id, glyph, tip, false, style, max(size-8, 12), gfx.HitOptions{}).Size(size, size)
}

func (state *State) containerHasDirtyEditors(view *sftpView) bool {
	if sftpEditorDirty(view) {
		return true
	}
	for _, doc := range state.fileWindows.documents {
		if doc != nil && doc.view == view && doc.dirty() {
			return true
		}
	}
	return false
}

// toggleSFTPContainerReadOnly switches a container view between view-only and
// editing. Open documents of the view follow the switch so a file opened for
// reading becomes editable in place and vice versa.
func (state *State) toggleSFTPContainerReadOnly(view *sftpView) bool {
	if state == nil || view == nil || !view.container {
		return false
	}
	targetReadOnly := !view.readOnly
	if targetReadOnly && state.containerHasDirtyEditors(view) {
		m := state.messages.SFTPWindow
		state.showActionError(m.ContainerFiles, m.ContainerReadOnlyDirty)
		return false
	}
	state.applyContainerReadOnly(view, targetReadOnly)
	return true
}

func (state *State) applyContainerReadOnly(view *sftpView, readOnly bool) {
	if state == nil || view == nil || !view.container || view.readOnly == readOnly {
		return
	}
	view.readOnly = readOnly
	if view.readOnly {
		view.rename = nil
		if sftpDialogMutatesContainer(view.dialog) {
			state.closeSFTPDialog(view)
		}
	}
	for _, doc := range state.fileWindows.documents {
		if doc != nil && !doc.local && doc.view == view {
			doc.setReadOnly(view.containerReadOnly())
		}
	}
	if view.readOnly {
		view.status = state.messages.FileWindow.ViewOnly
	} else {
		view.status = state.messages.FileWindow.Ready
	}
	view.errorText = ""
	if view.detached != nil {
		view.detached.invalidate()
	}
	if state.options.Invalidate != nil {
		state.options.Invalidate()
	}
}
