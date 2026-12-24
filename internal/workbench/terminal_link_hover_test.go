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

// Turning output link detection off leaves auto-detected web addresses and
// paths as plain text: no hover underline or hand, no modifier click opens
// them, and double-click selects instead. Program-marked links still work.
func TestTerminalLinkDetectionOffLeavesAutoLinksPlainText(t *testing.T) {
	state, session, geometry := selectionState()
	opened := ""
	session.term.openLink = func(target string) { opened = target }
	session.term.screen.SetPathLink(func(raw string) (string, bool) {
		if raw == "/api/v1/xxx" {
			return raw, true
		}
		return "", false
	})
	text := "see https://example.test/x /api/v1/xxx\r\n"
	session.term.write([]byte(text))
	state.setTerminalLinkDetection(false)
	hit := terminalTestHit(state, session)
	at := func(column int) (float32, float32) {
		return cellPoint(geometry, 0, column, state.cellWidth, state.cellHeight)
	}
	move := func(column int, modifiers gfx.Modifiers) gfx.EventResult {
		x, y := at(column)
		return state.Pointer(gfx.PointerEvent{Kind: gfx.PointerMove, Modifiers: modifiers, Target: hit, X: x, Y: y, Viewport: state.viewport})
	}
	urlColumn := strings.Index(text, "https") + 4
	pathColumn := strings.Index(text, "/api") + 2
	for _, target := range []struct {
		name   string
		column int
	}{{"URL", urlColumn}, {"path", pathColumn}} {
		move(target.column, 0)
		if _, ok := session.term.links.hoveredLink(session.term.screen); ok {
			t.Fatalf("%s hovered as a link with detection off", target.name)
		}
		if got := session.term.pointerCursor(); got != gfx.PointerCursorText {
			t.Fatalf("pointer over %s with detection off = %v, want the I-beam", target.name, got)
		}
	}
	for _, column := range []int{urlColumn, pathColumn} {
		x, y := at(column)
		state.Pointer(gfx.PointerEvent{Kind: gfx.PointerMove, Target: hit, X: x, Y: y, Viewport: state.viewport})
		state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Modifiers: keymap.Primary, Target: hit, X: x, Y: y, Viewport: state.viewport})
		state.Pointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, Modifiers: keymap.Primary, Target: hit, X: x, Y: y, Captured: true, Viewport: state.viewport})
	}
	if opened != "" {
		t.Fatalf("modifier click opened %q with detection off", opened)
	}
	x, y := at(urlColumn)
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 2, Target: hit, X: x, Y: y, Viewport: state.viewport})
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, ClickCount: 2, Target: hit, X: x, Y: y, Captured: true, Viewport: state.viewport})
	if !session.term.selection.selected || opened != "" {
		t.Fatalf("double click with detection off: selected=%t opened=%q", session.term.selection.selected, opened)
	}
	if got := selectedText(session); got != "https://example.test/x" {
		t.Fatalf("double click selected %q, want the address", got)
	}
	state.setTerminalLinkDetection(true)
	if result := move(urlColumn, 0); !result.Repaint {
		t.Fatalf("moving onto the URL after enabling detection did not repaint: %+v", result)
	}
	if link, ok := session.term.links.hoveredLink(session.term.screen); !ok || link.Target != "https://example.test/x" {
		t.Fatalf("hovered link after enabling detection = %+v ok=%t", link, ok)
	}
	state.setTerminalLinkDetection(false)
	if _, ok := session.term.links.hoveredLink(session.term.screen); ok {
		t.Fatal("turning detection off left the link hovering")
	}
}

func TestTerminalLinkDetectionOffKeepsExplicitOSC8Links(t *testing.T) {
	state, session, geometry := selectionState()
	opened := ""
	session.term.openLink = func(target string) { opened = target }
	state.setTerminalLinkDetection(false)
	session.term.write([]byte("\x1b]8;;https://marked.test/y\x07marked\x1b]8;;\x07\r\n"))
	hit := terminalTestHit(state, session)
	x, y := cellPoint(geometry, 0, 2, state.cellWidth, state.cellHeight)
	if result := state.Pointer(gfx.PointerEvent{Kind: gfx.PointerMove, Target: hit, X: x, Y: y, Viewport: state.viewport}); !result.Repaint {
		t.Fatalf("hover over an explicit link did not repaint: %+v", result)
	}
	if link, ok := session.term.links.hoveredLink(session.term.screen); !ok || link.Target != "https://marked.test/y" {
		t.Fatalf("hovered explicit link = %+v ok=%t", link, ok)
	}
	if got := session.term.pointerCursor(); got != gfx.PointerCursorHand {
		t.Fatalf("pointer over explicit link = %v, want the hand", got)
	}
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Modifiers: keymap.Primary, Target: hit, X: x, Y: y, Viewport: state.viewport})
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, Modifiers: keymap.Primary, Target: hit, X: x, Y: y, Captured: true, Viewport: state.viewport})
	if opened != "https://marked.test/y" {
		t.Fatalf("modifier click on explicit link opened %q", opened)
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

func TestSettingsLinkDetectClickTogglesAndPersists(t *testing.T) {
	opts := testOptions(t)
	state := newTestState(t, opts)
	if state.terminalLinkDetectionOff {
		t.Fatal("expected terminal link detection to be enabled by default")
	}

	state.Click(hitSettingsLinkDetect)
	if !state.terminalLinkDetectionOff {
		t.Fatal("clicking hitSettingsLinkDetect did not disable terminal link detection")
	}
	reloaded := newTestState(t, opts)
	if !reloaded.terminalLinkDetectionOff {
		t.Fatal("disabling terminal link detection via settings click was not persisted")
	}

	state.Click(hitSettingsLinkDetect)
	if state.terminalLinkDetectionOff {
		t.Fatal("clicking hitSettingsLinkDetect a second time did not re-enable terminal link detection")
	}
	reloaded = newTestState(t, opts)
	if reloaded.terminalLinkDetectionOff {
		t.Fatal("re-enabling terminal link detection via settings click was not persisted")
	}
}
