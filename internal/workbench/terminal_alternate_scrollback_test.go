package workbench

import (
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestTerminalAlternateScrollbackWheel(t *testing.T) {
	state, session, g := selectionState()
	shell := &fakeShell{}
	live := session.term
	live.shell = shell
	screen := live.screen
	x, y := cellPoint(g, 1, 2, state.cellWidth, state.cellHeight)
	wheel := func(mod gfx.Modifiers) {
		t.Helper()
		if !state.Scroll(gfx.ScrollEvent{Modifiers: mod, X: x, Y: y, DeltaY: -state.cellHeight, Viewport: state.viewport, Target: terminalTestHit(state, session), Precise: true}).Handled {
			t.Fatal("wheel not handled")
		}
	}
	live.write([]byte(strings.Repeat("main\r\n", 10) + "\x1b[?1049h\x1b[H"))
	if live.terminalScrollbarShown() {
		t.Fatal("main scrollbar leaked into alternate screen")
	}
	wheel(0)
	if shell.typed() != "\x1b[A" {
		t.Fatalf("default wheel sent %q", shell.typed())
	}
	screen.SetAlternateScrollback(true)
	wheel(0)
	if shell.typed() != "\x1b[A" {
		t.Fatal("empty local history recalled a command")
	}
	live.write([]byte("\x1b[?1007l" + strings.Repeat("log\r\n", 10)))
	wheel(0)
	if !live.terminalScrollbarShown() || screen.ViewOffset() != 1 || shell.typed() != "\x1b[A" {
		t.Fatal("wheel did not use local history")
	}
	live.write([]byte("\x1b[?1002h\x1b[?1006h"))
	wheel(gfx.ModifierShift)
	if screen.ViewOffset() != 2 || shell.typed() != "\x1b[A" {
		t.Fatal("shift+wheel escaped to application")
	}
	wheel(0)
	if screen.ViewOffset() != 0 || shell.typed() != "\x1b[A\x1b[<64;3;2M" {
		t.Fatalf("mouse report %q view %d", shell.typed(), screen.ViewOffset())
	}
	live.holdSync(true)
	screen.ClearScrollback()
	if !live.terminalScrollbarShown() {
		t.Fatal("held snapshot lost its scrollbar")
	}
	live.holdSync(false)
	if live.terminalScrollbarShown() {
		t.Fatal("cleared view retained its scrollbar")
	}
	live.write([]byte("\x1b[?1049l"))
	if !live.terminalScrollbarShown() {
		t.Fatal("main scrollbar not restored")
	}
}

func TestTerminalAlternateScrollbackSetting(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	live := newTerminal(20, 5)
	state.sessions = append(state.sessions, Session{ID: 1, term: live})
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	state.selectSettingsTab(settingsTabTerminalBehavior)
	if state.terminalAlternateScrollback {
		t.Fatal("must be opt-in")
	}
	state.Click(hitSettingsAlternateScrollback)
	if !live.screen.AlternateScrollback() {
		t.Fatal("existing terminal not updated")
	}
	restored := newTestState(t, options)
	restored.activeSection = sectionHosts
	connect(t, restored, world)
	screen := restored.sessions[len(restored.sessions)-1].term.screen
	if !screen.AlternateScrollback() {
		t.Fatal("new session did not inherit persisted value")
	}
	restored.restoreSettingsDefaults(settingsTerminal, settingsTabTerminalBehavior)
	if restored.terminalAlternateScrollback || screen.AlternateScrollback() {
		t.Fatal("behavior reset did not disable alternate history")
	}
}
