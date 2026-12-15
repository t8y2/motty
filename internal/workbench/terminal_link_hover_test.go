package workbench

import (
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
)

// Hovering a link shows the underline and hand pointer without holding the
// shortcut modifier; Shift keeps the terminal's selection and leaves links
// unmarked.
func TestTerminalLinkHoverWithoutModifier(t *testing.T) {
	state, session, geometry := selectionState()
	session.term.write([]byte("see https://example.test/x\r\n"))
	hit := terminalTestHit(state, session)
	move := func(column int, modifiers gfx.Modifiers) gfx.EventResult {
		x, y := cellPoint(geometry, 0, column, state.cellWidth, state.cellHeight)
		return state.Pointer(gfx.PointerEvent{Kind: gfx.PointerMove, Modifiers: modifiers, Target: hit, X: x, Y: y, Viewport: state.viewport})
	}
	if result := move(6, 0); !result.Repaint {
		t.Fatalf("plain hover over a link did not repaint: %+v", result)
	}
	if _, ok := session.term.links.hoveredLink(session.term.screen); !ok {
		t.Fatal("plain hover did not mark the link")
	}
	if got := session.term.pointerCursor(); got != gfx.PointerCursorHand {
		t.Fatalf("pointer over a link = %v, want the hand", got)
	}
	if result := move(7, gfx.ModifierShift); !result.Repaint {
		t.Fatalf("Shift hover did not clear the link: %+v", result)
	}
	if _, ok := session.term.links.hoveredLink(session.term.screen); ok {
		t.Fatal("Shift hover marked a link")
	}
	if got := session.term.pointerCursor(); got != gfx.PointerCursorText {
		t.Fatalf("pointer while selecting = %v, want the I-beam", got)
	}
	if result := move(6, 0); !result.Repaint {
		t.Fatal("moving back onto the link did not repaint")
	}
	if result := move(0, 0); !result.Repaint {
		t.Fatal("moving off the link did not repaint")
	}
	if _, ok := session.term.links.hoveredLink(session.term.screen); ok {
		t.Fatal("hover off the link kept the link marked")
	}
}

// The link opens with the platform's shortcut modifier and not with a plain
// click, which keeps selecting text.
func TestTerminalLinkOpensWithModifierNotPlainClick(t *testing.T) {
	state, session, geometry := selectionState()
	opened := ""
	session.term.openLink = func(target string) { opened = target }
	session.term.write([]byte("see https://example.test/x\r\n"))
	hit := terminalTestHit(state, session)
	x, y := cellPoint(geometry, 0, 6, state.cellWidth, state.cellHeight)
	click := func(modifiers gfx.Modifiers) {
		state.Pointer(gfx.PointerEvent{Kind: gfx.PointerMove, Modifiers: modifiers, Target: hit, X: x, Y: y, Viewport: state.viewport})
		state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Modifiers: modifiers, Target: hit, X: x, Y: y, Viewport: state.viewport})
		state.Pointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, Modifiers: modifiers, Target: hit, X: x, Y: y, Captured: true, Viewport: state.viewport})
	}
	click(0)
	if opened != "" {
		t.Fatalf("plain click opened %q", opened)
	}
	click(keymap.Primary)
	if opened != "https://example.test/x" {
		t.Fatalf("modifier click opened %q", opened)
	}
}

// While a program tracks the mouse (tmux, vim), the link hover still marks a
// link and shows the hand: the shortcut click on it remains the terminal's.
// Mouse motion without a button is reported only in any-motion mode, and Shift
// still clears the link for the terminal's own selection.
func TestTerminalLinkHoverStaysWithMouseReporting(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mode   string
		motion bool
	}{
		{"click reports", "\x1b[?1000h\x1b[?1006h", false},
		{"button motion", "\x1b[?1002h\x1b[?1006h", false},
		{"any motion", "\x1b[?1003h\x1b[?1006h", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, session, geometry := selectionState()
			shell := &fakeShell{}
			session.term.shell = shell
			session.term.write([]byte("see https://example.test/x\r\n"))
			session.term.screen.Write([]byte(tc.mode))
			hit := terminalTestHit(state, session)
			move := func(column int, modifiers gfx.Modifiers) gfx.EventResult {
				x, y := cellPoint(geometry, 0, column, state.cellWidth, state.cellHeight)
				return state.Pointer(gfx.PointerEvent{Kind: gfx.PointerMove, Modifiers: modifiers, Target: hit, X: x, Y: y, Viewport: state.viewport})
			}
			if result := move(6, 0); !result.Repaint {
				t.Fatalf("hover over a link did not repaint: %+v", result)
			}
			if _, ok := session.term.links.hoveredLink(session.term.screen); !ok {
				t.Fatal("hover over a link with mouse reporting did not mark it")
			}
			if got := session.term.pointerCursor(); got != gfx.PointerCursorHand {
				t.Fatalf("pointer over a link = %v, want the hand", got)
			}
			if tc.motion {
				if !strings.Contains(shell.typed(), "\x1b[<") {
					t.Fatalf("any-motion hover did not report to the program: %q", shell.typed())
				}
			} else if shell.typed() != "" {
				t.Fatalf("hover without a button reported to the program: %q", shell.typed())
			}
			if result := move(0, 0); !result.Repaint {
				t.Fatalf("moving off the link did not repaint: %+v", result)
			}
			if _, ok := session.term.links.hoveredLink(session.term.screen); ok {
				t.Fatal("hover off the link kept it marked")
			}
			if got := session.term.pointerCursor(); got != gfx.PointerCursorDefault {
				t.Fatalf("pointer off a link with mouse reporting = %v, want the arrow", got)
			}
			move(6, 0)
			if result := move(6, gfx.ModifierShift); !result.Repaint {
				t.Fatalf("Shift hover did not clear the link: %+v", result)
			}
			if _, ok := session.term.links.hoveredLink(session.term.screen); ok {
				t.Fatal("Shift hover marked a link with mouse reporting on")
			}
		})
	}
}

// A program that tracks the mouse receives its plain clicks and its other
// modifier clicks; only a shortcut click on a link is taken by the terminal to
// open it, and it is not also reported to the program.
func TestTerminalLinkClickWithMouseReporting(t *testing.T) {
	state, session, geometry := selectionState()
	shell := &fakeShell{}
	session.term.shell = shell
	opened := ""
	session.term.openLink = func(target string) { opened = target }
	session.term.write([]byte("see https://example.test/x\r\n"))
	session.term.screen.Write([]byte("\x1b[?1002h\x1b[?1006h"))
	hit := terminalTestHit(state, session)
	click := func(column int, modifiers gfx.Modifiers) {
		x, y := cellPoint(geometry, 0, column, state.cellWidth, state.cellHeight)
		state.Pointer(gfx.PointerEvent{Kind: gfx.PointerMove, Modifiers: modifiers, Target: hit, X: x, Y: y, Viewport: state.viewport})
		state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Modifiers: modifiers, Target: hit, X: x, Y: y, Viewport: state.viewport})
		state.Pointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, Modifiers: modifiers, Target: hit, X: x, Y: y, Captured: true, Viewport: state.viewport})
	}

	click(6, 0)
	if opened != "" || !strings.Contains(shell.typed(), "\x1b[<") {
		t.Fatalf("plain click on a link with mouse reporting: opened=%q input=%q", opened, shell.typed())
	}

	shell.input = shell.input[:0]
	click(6, keymap.Primary)
	if opened != "https://example.test/x" {
		t.Fatalf("shortcut click opened %q", opened)
	}
	if got := shell.typed(); got != "" {
		t.Fatalf("shortcut click on a link was reported to the program: %q", got)
	}

	opened = ""
	shell.input = shell.input[:0]
	click(0, keymap.Primary)
	if opened != "" || !strings.Contains(shell.typed(), "\x1b[<") {
		t.Fatalf("shortcut click off a link: opened=%q input=%q", opened, shell.typed())
	}

	// "Open links with a plain click" is for a terminal that owns the mouse;
	// a program tracking it keeps its plain clicks.
	state.terminalLinkPlainClick = true
	opened = ""
	shell.input = shell.input[:0]
	click(6, 0)
	if opened != "" || !strings.Contains(shell.typed(), "\x1b[<") {
		t.Fatalf("plain click setting stole the program's click: opened=%q input=%q", opened, shell.typed())
	}
}
