package workbench

import (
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
