package workbench

import (
	"fmt"
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestSlowWheelDownReachesTheLatestWrappedLog(t *testing.T) {
	state, _, _, shell := liveSession(t)
	var output strings.Builder
	for line := 1; line <= 240; line++ {
		fmt.Fprintf(&output, "log-%03d %s\r\n", line, strings.Repeat("x", 180))
	}
	shell.say(output.String())
	state.Wake()
	term := state.sessions[0].term
	if term.screen.Scrollback() < 40 {
		t.Fatalf("scrollback = %d", term.screen.Scrollback())
	}

	if !term.screen.Scroll(term.screen.Scrollback()) {
		t.Fatal("could not scroll to the oldest history")
	}
	start := term.screen.ViewOffset()
	for step := 0; step < start+5; step++ {
		before := term.screen.ViewOffset()
		state.Scroll(gfx.ScrollEvent{DeltaY: state.cellHeight / 3, Precise: true})
		state.Scroll(gfx.ScrollEvent{DeltaY: state.cellHeight / 3, Precise: true})
		state.Scroll(gfx.ScrollEvent{DeltaY: state.cellHeight / 3, Precise: true})
		if term.screen.ViewOffset() == before && before > 0 {
			t.Fatalf("slow scroll down stuck at offset %d after %d steps", before, step)
		}
		if term.screen.ViewOffset() == 0 {
			return
		}
	}
	t.Fatalf("slow scroll down ended at offset %d, want 0", term.screen.ViewOffset())
}

func TestCommandBlockSlowWheelDownReachesTheLatestWrappedLog(t *testing.T) {
	state, _, _, shell := liveSession(t)
	state.applyTerminalCommandBlocks(true)
	var output strings.Builder
	for line := 1; line <= 240; line++ {
		fmt.Fprintf(&output, "log-%03d %s\r\n", line, strings.Repeat("x", 180))
	}
	shell.say(output.String())
	state.Wake()
	term := state.sessions[0].term
	if !term.commandBlocksActive() {
		t.Fatal("command blocks stayed off")
	}
	_, rows := term.presentedSize()
	if !term.commandScrollBy(term.commandLayout(rows).total, rows) {
		t.Fatal("could not scroll the command view to the oldest history")
	}
	start := term.presentedViewOffset()
	if start < 40 {
		t.Fatalf("presented offset = %d, want a scrolled-back view", start)
	}
	for step := 0; step < start+5; step++ {
		before := term.presentedViewOffset()
		state.Scroll(gfx.ScrollEvent{DeltaY: state.cellHeight / 3, Precise: true})
		state.Scroll(gfx.ScrollEvent{DeltaY: state.cellHeight / 3, Precise: true})
		state.Scroll(gfx.ScrollEvent{DeltaY: state.cellHeight / 3, Precise: true})
		if term.presentedViewOffset() == before && before > 0 {
			t.Fatalf("slow command-block scroll down stuck at offset %d after %d steps", before, step)
		}
		if term.presentedViewOffset() == 0 {
			return
		}
	}
	t.Fatalf("slow command-block scroll down ended at offset %d, want 0", term.presentedViewOffset())
}

func TestCommandBlockSlowScrollDownMovesPastWrappedRows(t *testing.T) {
	terminal := commandTestTerminal(t, 20, 6)
	var output strings.Builder
	for line := 1; line <= 30; line++ {
		fmt.Fprintf(&output, "frame-%02d %s\r\n", line, strings.Repeat("y", 50))
	}
	feedCommandBlock(t, terminal, "flink", output.String())
	rows := 6
	if !terminal.commandScrollBy(terminal.commandLayout(rows).total, rows) {
		t.Fatal("could not scroll the command view to the top")
	}
	start := terminal.presentedViewOffset()
	if start < 10 {
		t.Fatalf("presented offset = %d, want a scrolled-back view", start)
	}
	sawContinuation := false
	for step := 0; step < start+5; step++ {
		beforeTop := terminal.commandLayout(rows).top
		before := terminal.presentedViewOffset()
		if !terminal.scrollLines(-1) && before > 0 {
			t.Fatalf("scroll down stuck at offset %d top %d", before, beforeTop)
		}
		after := terminal.commandLayout(rows)
		if after.top <= beforeTop && before > 0 {
			t.Fatalf("scroll down did not advance: top %d -> %d, offset %d -> %d, anchor %d row %d",
				beforeTop, after.top, before, terminal.presentedViewOffset(), terminal.commandView.anchor, terminal.commandView.anchorRow)
		}
		if terminal.commandView.anchorRow > 0 {
			sawContinuation = true
			held := after.top
			if got := terminal.commandLayout(rows).top; got != held {
				t.Fatalf("relayout moved a wrapped continuation from top %d to %d", held, got)
			}
		}
		if terminal.presentedViewOffset() == 0 {
			if !sawContinuation {
				t.Fatal("scroll never landed on a wrapped continuation")
			}
			return
		}
	}
	t.Fatalf("command view ended at offset %d, want 0", terminal.presentedViewOffset())
}

func TestCommandBlockWrappedAnchorSurvivesReflowAndFold(t *testing.T) {
	terminal := commandTestTerminal(t, 20, 6)
	for line := 1; line <= 20; line++ {
		terminal.screen.Write([]byte(fmt.Sprintf("older-%02d\r\n", line)))
	}
	var output strings.Builder
	for line := 1; line <= 24; line++ {
		fmt.Fprintf(&output, "frame-%02d %s\r\n", line, strings.Repeat("y", 50))
	}
	feedCommandBlock(t, terminal, "flink", output.String())
	for line := 1; line <= 20; line++ {
		terminal.screen.Write([]byte(fmt.Sprintf("newer-%02d\r\n", line)))
	}
	rows := 6
	if !terminal.commandScrollBy(terminal.commandLayout(rows).total, rows) {
		t.Fatal("could not scroll the command view to the top")
	}
	for terminal.commandView.anchorRow == 0 && terminal.presentedViewOffset() > 0 {
		if !terminal.scrollLines(-1) {
			t.Fatal("could not scroll onto a wrapped continuation")
		}
	}
	if terminal.commandView.anchorRow == 0 {
		t.Fatal("view never stopped on a wrapped continuation")
	}
	anchor := terminal.commandView.anchor
	top := terminal.commandLayout(rows).rowAt(0)
	if got := terminal.screen.RetainedLogical(top.retained); got != anchor {
		t.Fatalf("top logical line = %d, want anchored line %d", got, anchor)
	}

	terminal.screen.Resize(28, 6)
	if terminal.commandView.follow {
		t.Fatal("reflow dropped a scrolled-back wrapped view to the live bottom")
	}
	top = terminal.commandLayout(rows).rowAt(0)
	if got := terminal.screen.RetainedLogical(top.retained); got != anchor {
		t.Fatalf("reflow moved the top from logical line %d to %d", anchor, got)
	}

	block := terminal.screen.CommandBlocks()[0].ID
	if !terminal.toggleCommandBlock(block, rows) {
		t.Fatal("command did not collapse")
	}
	if terminal.commandView.follow || terminal.presentedViewOffset() == 0 {
		t.Fatalf("folding a command returned the view to the latest output: follow=%v offset=%d",
			terminal.commandView.follow, terminal.presentedViewOffset())
	}
}

func TestUnwrappedSlowScrollDownReachesTheBottom(t *testing.T) {
	terminal := newTerminal(20, 6)
	terminal.setUnwrapped(true)
	var output strings.Builder
	for line := 1; line <= 40; line++ {
		fmt.Fprintf(&output, "wrap-%02d %s\r\n", line, strings.Repeat("z", 45))
	}
	terminal.write([]byte(output.String()))
	terminal.layoutUnwrapped(20, 6, terminal.screen.Cursor())
	if !terminal.scrollLines(terminal.screen.Scrollback()) {
		t.Fatal("could not scroll unwrapped history to the top")
	}
	start := terminal.screen.ViewOffset()
	for step := 0; step < start+8; step++ {
		before := terminal.screen.ViewOffset()
		if !terminal.scrollLines(-1) && before > 0 {
			t.Fatalf("unwrapped scroll down stuck at offset %d", before)
		}
		if terminal.screen.ViewOffset() >= before && before > 0 {
			t.Fatalf("unwrapped scroll down did not reduce offset %d -> %d", before, terminal.screen.ViewOffset())
		}
		if terminal.screen.ViewOffset() == 0 {
			return
		}
	}
	t.Fatalf("unwrapped view ended at offset %d, want 0", terminal.screen.ViewOffset())
}
