package workbench

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/desktop"
)

var (
	desktopTypingHits       = tree.Feature("desktop-typing")
	hitDesktopTypingDismiss = tree.ID(desktopTypingHits, "dismiss")
	hitDesktopTypingClose   = tree.ID(desktopTypingHits, "close")
	hitDesktopTypingCancel  = tree.ID(desktopTypingHits, "cancel")
	hitDesktopTypingConfirm = tree.ID(desktopTypingHits, "confirm")
)

// Keep the recipient and a fingerprint while asking. The clipboard may contain
// a password, so neither the dialog nor the pending state should hold its text.
type desktopTypingConfirmation struct {
	sessionID uint32
	view      *desktopView
	address   string
	digest    [sha256.Size]byte
}

func (state *State) canTypeDesktopClipboard(sessionID uint32, view *desktopView) bool {
	return sessionID == state.activeSessionID && view.isRDP() &&
		state.clipboardTarget(view) && state.desktopHoldsTheKeyboard()
}

// typeDesktopClipboard is an explicit alternative to RDP clipboard sharing.
// It is never called as a fallback from a failed paste.
func (state *State) typeDesktopClipboard(session *Session) {
	request := desktopTypingConfirmation{sessionID: session.ID, view: session.desk, address: session.Address}
	state.runDesktopTyping(request, false)
}

func (state *State) runDesktopTyping(request desktopTypingConfirmation, confirmed bool) {
	m := state.messages.Desktop
	view := request.view
	if !state.canTypeDesktopClipboard(request.sessionID, view) {
		state.showActionWarning(m.TypeClipboardText, m.TypeClipboardUnavailable)
		return
	}
	view.cancelClipboardPaste()
	// Some file managers also supply file names as text.
	if paths, _ := state.options.ClipboardFiles(); len(paths) != 0 {
		state.showActionWarning(m.TypeClipboardText, m.TypeClipboardEmpty)
		return
	}
	text, err := state.options.ClipboardText()
	if err != nil {
		state.showActionError(m.TypeClipboardText, m.TypeClipboardReadFailed)
		return
	}
	if text == "" {
		state.showActionWarning(m.TypeClipboardText, m.TypeClipboardEmpty)
		return
	}
	if utf8.RuneCountInString(text) > desktop.MaxRDPTypedRunes {
		state.showActionWarning(m.TypeClipboardText, fmt.Sprintf(m.TypeClipboardTooLongFmt, desktop.MaxRDPTypedRunes))
		return
	}
	// Reading a system clipboard can run the window's message loop. Recheck
	// the exact desktop, including a reconnect within the same tab.
	if !state.canTypeDesktopClipboard(request.sessionID, view) {
		state.showActionWarning(m.TypeClipboardText, m.TypeClipboardUnavailable)
		return
	}
	if confirmed && sha256.Sum256([]byte(text)) != request.digest {
		state.showActionWarning(m.TypeClipboardText, m.TypeClipboardChanged)
		return
	}
	// While the dialog owns the keyboard, physical releases won't reach the
	// desktop. Release held keys now even if the user later cancels.
	view.desktopUserInput()
	view.releaseMetaBeforeTyping()
	view.releaseInput()
	if !confirmed && strings.ContainsAny(text, "\r\n\t") {
		request.digest = sha256.Sum256([]byte(text))
		state.desktopTyping = request
		state.modal = modalDesktopTyping
		return
	}
	if err := view.session.SendText(text); err != nil {
		state.showActionError(m.TypeClipboardText, m.TypeClipboardFailed)
	}
}

func (state *State) clickDesktopTyping(id gfx.ID) {
	switch id {
	case hitDesktopTypingDismiss, hitDesktopTypingClose, hitDesktopTypingCancel:
		state.closeModal()
	case hitDesktopTypingConfirm:
		request := state.desktopTyping
		state.closeModal()
		state.runDesktopTyping(request, true)
	}
}

func (state *State) desktopTypingKey(event gfx.KeyEvent) gfx.EventResult {
	if !event.Release && !event.Repeat && event.Modifiers == 0 {
		switch event.Key {
		case gfx.KeyEscape:
			state.clickDesktopTyping(hitDesktopTypingCancel)
		case gfx.KeyEnter, gfx.KeySpace:
			state.clickDesktopTyping(event.Target)
		}
	}
	return gfx.EventResult{Handled: event.Key != gfx.KeyTab, Repaint: true}
}

func (state *State) declareDesktopTypingDialog() {
	m := state.messages.Desktop
	description := fmt.Sprintf(m.TypeClipboardConfirmFmt, state.desktopTyping.address)
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), dialogViewport(), 520, description, 0)
	dialog := ui.Dialog(ui.DialogSpec{
		Title: m.TypeClipboardText, Description: description, Width: 520, Height: height, Layer: dialogLayer,
		Scope: dialogScope, DismissID: hitDesktopTypingDismiss, CloseID: hitDesktopTypingClose, InitialFocusID: hitDesktopTypingCancel,
	})
	dialog.Footer(func() {
		state.dialogActionFooter(
			components.ButtonAction{ID: hitDesktopTypingCancel, Label: state.messages.Cancel, Variant: components.ButtonSecondary},
			components.ButtonAction{ID: hitDesktopTypingConfirm, Label: m.TypeClipboardConfirm, Variant: components.ButtonPrimary},
		)
	})
}
