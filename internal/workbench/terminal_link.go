package workbench

import (
	"fmt"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"motty/internal/term"
)

func (state *State) openTerminalLink(target string) {
	if err := state.options.OpenURL(target); err != nil {
		state.status = fmt.Sprintf(state.messages.StatusOpenURLFailedFmt, err)
	}
}

// terminalLinkOpens reports whether a pointer with these modifiers works on
// links: a click opens one only with the platform's shortcut modifier held
// (Command on macOS, Control elsewhere), unless the user chose plain clicks.
// Shift is the terminal's own selection and never works on links. Other
// modifiers stay free for what they may mean to a pointer later.
func (state *State) terminalLinkOpens(modifiers gfx.Modifiers) bool {
	if modifiers&gfx.ModifierShift != 0 {
		return false
	}
	return state.terminalLinkPlainClick || terminalLinkShortcut(modifiers)
}

// terminalLinkShortcut reports whether modifiers are exactly the platform's
// link shortcut and nothing else. A program that tracks the mouse owns every
// click on the grid; this chord stays the terminal's link gesture, the way
// Shift stays its selection gesture, so a multiplexer passes the shortcut
// through to the link rather than consuming the click.
func terminalLinkShortcut(modifiers gfx.Modifiers) bool {
	return modifiers == keymap.Primary
}

// setTerminalLinkDetection toggles automatic detection of web addresses and
// file paths in terminal output. Every live terminal drops the link it showed,
// and existing and future terminals read the new value.
func (state *State) setTerminalLinkDetection(on bool) bool {
	off := !on
	if state.terminalLinkDetectionOff == off {
		return false
	}
	state.terminalLinkDetectionOff = off
	for index := range state.sessions {
		session := &state.sessions[index]
		if session.term == nil || session.term.screen == nil {
			continue
		}
		session.term.screen.SetLinkDetection(on)
		session.term.links.clear()
	}
	return true
}

// terminalLinks tracks the link under the pointer. Detection stays dormant
// until pointer interaction asks for it, and then looks at the soft-wrapped
// group under the pointer, not the whole scrollback: a hover over a busy
// terminal must not rescan thousands of lines per pointer event.
type terminalLinks struct {
	hovered  term.Link
	hasHover bool
	version  uint64 // the screen version the hover was found at
	// emptyLine remembers the line whose group had no link at version, so
	// moving the pointer along a linkless line does not scan it again.
	emptyLine int
	empty     bool
	pressed   term.Link
	pressing  bool
}

func (links *terminalLinks) hover(screen *term.Terminal, position term.BufferPosition) bool {
	version := screen.Version()
	if links.version == version {
		if links.hasHover && links.hovered.Contains(position) {
			return false
		}
		if links.empty && links.emptyLine == position.Line {
			return false
		}
	}
	link, ok, groupHasLinks := screen.LinksAt(position)
	changed := ok != links.hasHover || link != links.hovered
	links.hovered, links.hasHover, links.version = link, ok, version
	links.empty, links.emptyLine = !ok && !groupHasLinks, position.Line
	if changed {
		links.pressing = false
	}
	return changed
}

func (links *terminalLinks) press(screen *term.Terminal, position term.BufferPosition) bool {
	changed := links.hover(screen, position)
	links.pressing = links.hasHover
	if links.pressing {
		links.pressed = links.hovered
	} else {
		links.pressed = term.Link{}
	}
	return changed
}

func (links *terminalLinks) release(screen *term.Terminal, position term.BufferPosition) (string, bool, bool) {
	changed := links.hover(screen, position)
	pressed, pressing := links.pressed, links.pressing
	links.pressed = term.Link{}
	links.pressing = false
	if !pressing || !links.hasHover || links.hovered != pressed {
		return "", false, changed
	}
	return pressed.Target, true, changed
}

func (links *terminalLinks) clear() bool {
	changed := links.hasHover
	links.hovered, links.hasHover = term.Link{}, false
	links.empty, links.emptyLine = false, 0
	links.pressed = term.Link{}
	links.pressing = false
	return changed
}

func (links *terminalLinks) hoveredLink(screen *term.Terminal) (term.Link, bool) {
	if !links.hasHover || links.version != screen.Version() {
		return term.Link{}, false
	}
	return links.hovered, true
}

func terminalLinkPosition(screen *term.Terminal, position term.Position) term.BufferPosition {
	return term.BufferPosition{Line: screen.ViewLine(0) + position.Row, Column: position.Column}
}
