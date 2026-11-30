package workbench

import (
	"fmt"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	"motty/internal/charset"
)

var encodingHits = tree.Feature("terminal-encoding")

var (
	hitTerminalEncoding        = tree.ID(encodingHits, "encoding")
	hitTerminalEncodingMenu    = tree.Sub(encodingHits, tree.Name("encoding-menu-item"))
	hitTerminalEncodingPalette = tree.Sub(encodingHits, tree.Name("encoding-palette"))
)

// encodingMenu is the popover under the terminal toolbar's encoding button,
// where the user switches the live session's character encoding.
type encodingMenu struct {
	open    bool
	session uint32
	anchor  gfx.Rect
}

// sessionSupportsEncoding reports whether a terminal session can switch its
// byte-stream character encoding while running. Mosh requires UTF-8 on the wire.
func (state *State) sessionSupportsEncoding(session *Session) bool {
	return session != nil && session.term != nil && !session.host.mosh()
}

// sessionEncodingName is the display name of the encoding currently active on
// session (UTF-8 when unset).
func sessionEncodingName(session *Session) string {
	if session == nil || session.term == nil {
		return charset.UTF8
	}
	return pickerEncodingValue(session.term.encoding)
}

// encodingToolHint returns the toolbar/menu label for session's active
// encoding, cached on the terminal so steady-state paints allocate nothing.
func (state *State) encodingToolHint(session *Session) string {
	format := state.messages.Tools.EncodingTipFmt
	name := sessionEncodingName(session)
	if session == nil || session.term == nil {
		return fmt.Sprintf(format, name)
	}
	t := session.term
	if t.encodingHintText == "" || t.encodingHintFmt != format || t.encodingHintKey != name {
		t.encodingHintFmt = format
		t.encodingHintKey = name
		t.encodingHintText = fmt.Sprintf(format, name)
	}
	return t.encodingHintText
}

// setSessionEncoding switches the character encoding of a running terminal
// session immediately. Subsequent output from the shell is decoded with the new
// charset and subsequent input is encoded with it, so refreshing the screen
// (for example with Ctrl+L) redraws cleanly in the new encoding.
func (state *State) setSessionEncoding(session *Session, encoding string) bool {
	if !state.sessionSupportsEncoding(session) || !charset.Valid(encoding) {
		return false
	}
	canonical := hostEncoding(encoding)
	session.term.setEncoding(canonical)
	if index := state.hostIndex(session.HostID); index >= 0 {
		updated := state.hosts[index]
		if updated.Encoding != canonical {
			updated.Encoding = canonical
			state.replaceHost(index, state.hosts[index], updated)
			state.save()
		}
	} else {
		session.host.Encoding = canonical
	}
	session.reusePolicy = reusePolicyFor(session.host)
	state.fitTerminal(session)
	state.status = fmt.Sprintf(state.messages.Tools.StatusEncodingFmt, pickerEncodingValue(canonical))
	state.pendingFocus = state.activeTerminalFocusHit()
	return true
}

func (state *State) openEncodingMenu(session *Session) {
	if state.modal != modalNone || !state.sessionSupportsEncoding(session) {
		return
	}
	menu := &state.encodingMenu
	if menu.open && menu.session == session.ID {
		menu.open = false
		return
	}
	anchor := state.toolbarDockBounds(hitTerminalEncoding)
	if anchor.Width <= 0 || anchor.Height <= 0 {
		anchor = state.workspacePaneTools.anchor
	}
	if anchor.Width <= 0 || anchor.Height <= 0 {
		anchor = gfx.Rect{X: max(state.viewport.Width-240, 16), Y: windowBarHeight + 8, Width: 1, Height: 1}
	}
	menu.open, menu.session, menu.anchor = true, session.ID, anchor
}

func (state *State) declareEncodingMenu(c ui.C) {
	menu := &state.encodingMenu
	if !menu.open {
		return
	}
	session, ok := state.sessionByIDPointer(menu.session)
	if state.modal != modalNone || !state.terminalPage() || !ok || !state.sessionSupportsEncoding(session) {
		menu.open = false
		return
	}
	current := sessionEncodingName(session)
	var rows menuRows
	for index, enc := range charset.Encodings {
		rows.add(components.ContextMenuItem{
			ID:       hitTerminalEncodingMenu.At(index),
			Label:    state.hostEncodingLabel(enc),
			Kind:     components.ContextMenuRadio,
			Selected: enc == current,
		})
	}
	state.declareMenuAt(c, &menu.open, menu.anchor, false, &rows, func(id gfx.ID) {
		state.clickTerminalEncoding(id)
	})
}

func (state *State) declareEncodingSubmenu(c ui.C, menu *ui.MenuItems, session *Session) {
	menu.RowHeight(contextMenuRow)
	current := sessionEncodingName(session)
	sessionID := session.ID
	for _, enc := range charset.Encodings {
		name := enc
		if menu.Item(state.hostEncodingLabel(name)).Chosen(name == current).Clicked() {
			c.After(func() {
				if target, ok := state.sessionByIDPointer(sessionID); ok {
					state.setSessionEncoding(target, name)
				}
			})
		}
	}
}

func (state *State) clickTerminalEncoding(id gfx.ID) bool {
	switch {
	case id == hitTerminalEncoding:
		if session, ok := state.sessionByIDPointer(state.activeSessionID); ok {
			state.openEncodingMenu(session)
		}
		return true
	}
	if index, ok := id.In(hitTerminalEncodingMenu); ok {
		state.encodingMenu.open = false
		if index >= 0 && index < len(charset.Encodings) {
			if session, found := state.sessionByIDPointer(state.encodingMenu.session); found {
				state.setSessionEncoding(session, charset.Encodings[index])
			}
		}
		return true
	}
	if index, ok := id.In(hitTerminalEncodingPalette); ok {
		if index >= 0 && index < len(charset.Encodings) {
			if session, found := state.sessionByIDPointer(state.activeSessionID); found {
				state.setSessionEncoding(session, charset.Encodings[index])
			}
		}
		return true
	}
	return false
}
