package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestTerminalGutterFitsNarrowSplitsAndResize(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.setTerminalGutter(gutterBoth)
	state.setTerminalGutterMillis(true)
	state.setTerminalGutterDate(true)
	state.Click(hitPaneSplitHorizontal)
	state.Click(hitPaneSplitHorizontal)
	if got := len(state.Panes(nil)); got != 3 {
		t.Fatalf("split right twice opened %d panes, want 3", got)
	}

	assertGutterFitsEveryPane(t, state, gfx.Size{Width: 1040, Height: 700})
	right := state.layoutForSession(state.sessions[len(state.sessions)-1].ID)
	if right.area.X+right.area.Width != 1000 {
		t.Fatalf("right pane ends at %v, want 1000", right.area.X+right.area.Width)
	}
	if right.left >= right.area.X+right.area.Width {
		t.Fatalf("prompt origin x=%v is outside the pane ending at %v", right.left, right.area.X+right.area.Width)
	}

	assertGutterFitsEveryPane(t, state, gfx.Size{Width: 900, Height: 640})
	assertGutterFitsEveryPane(t, state, gfx.Size{Width: 1400, Height: 900})
}

func TestSettingsGutterCardsClearDateAndMillis(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	state.selectSettingsTab(settingsTabTerminalDisplay)
	state.Click(hitSettingsGutterDate)
	state.Click(hitSettingsGutterMillis)
	if !state.terminalGutterDate || !state.terminalGutterMillis || !state.terminalGutter.times() {
		t.Fatalf("before Numbers: gutter=%v date=%v millis=%v", state.terminalGutter, state.terminalGutterDate, state.terminalGutterMillis)
	}

	clickSettingsChoiceInRow(t, state, state.messages.Tools.GutterRow, state.messages.Tools.GutterNumbers)
	if state.terminalGutter != gutterNumbers || state.terminalGutterDate || state.terminalGutterMillis {
		t.Fatalf("Numbers card left gutter=%v date=%v millis=%v", state.terminalGutter, state.terminalGutterDate, state.terminalGutterMillis)
	}
	if hit := settingsToggleHit(t, state, hitSettingsGutterDate); hit.Checked {
		t.Fatal("date stayed checked after the Numbers card hid timestamps")
	}
	if hit := settingsToggleHit(t, state, hitSettingsGutterMillis); hit.Checked {
		t.Fatal("milliseconds stayed checked after the Numbers card hid timestamps")
	}

	state.Click(hitSettingsGutterDate)
	if !state.terminalGutterDate || !state.terminalGutter.times() || state.terminalGutter != gutterBoth {
		t.Fatalf("one date click: gutter=%v date=%v", state.terminalGutter, state.terminalGutterDate)
	}

	clickSettingsChoiceInRow(t, state, state.messages.Tools.GutterRow, state.messages.Tools.GutterNumbers)
	state.Click(hitSettingsGutterMillis)
	if !state.terminalGutterMillis || !state.terminalGutter.times() || state.terminalGutter != gutterBoth {
		t.Fatalf("one millisecond click: gutter=%v millis=%v", state.terminalGutter, state.terminalGutterMillis)
	}
}

func assertGutterFitsEveryPane(t *testing.T, state *State, size gfx.Size) {
	t.Helper()
	state.Resize(size)
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	for index := range state.sessions {
		session := &state.sessions[index]
		if session.term == nil {
			continue
		}
		geometry := state.layoutForSession(session.ID)
		drawn := state.paddingFor(session.term, geometry.area.Width)
		if drawn.gutter != state.gutterWidthFor(session.term, geometry.area.Width) {
			t.Fatalf("%v session %d: drawing gutter %v != helper %v", size, session.ID, drawn.gutter, state.gutterWidthFor(session.term, geometry.area.Width))
		}
		if geometry.left != geometry.area.X+drawn.x+drawn.gutter {
			t.Fatalf("%v session %d: left=%v, want area %v + pad %v + gutter %v", size, session.ID, geometry.left, geometry.area.X, drawn.x, drawn.gutter)
		}
		paneRight := geometry.area.X + geometry.area.Width
		gridRight := geometry.left + float32(geometry.cols)*state.cellWidth
		if geometry.cols < minTerminalCols {
			t.Fatalf("%v session %d: cols=%d, want at least %d", size, session.ID, geometry.cols, minTerminalCols)
		}
		if geometry.left < geometry.area.X || geometry.left >= paneRight || gridRight > paneRight+0.5 {
			t.Fatalf("%v session %d: grid left=%v right=%v outside pane [%v,%v]", size, session.ID, geometry.left, gridRight, geometry.area.X, paneRight)
		}
		cols, rows := session.term.screen.Size()
		if cols != geometry.cols || rows != geometry.rows {
			t.Fatalf("%v session %d: PTY %dx%d != layout %dx%d", size, session.ID, cols, rows, geometry.cols, geometry.rows)
		}
		if session.term.shell != nil {
			if shell, ok := session.term.shell.(*fakeShell); ok {
				if got := shell.lastSize(); got.Cols != geometry.cols || got.Rows != geometry.rows {
					t.Fatalf("%v session %d: shell %dx%d != layout %dx%d", size, session.ID, got.Cols, got.Rows, geometry.cols, geometry.rows)
				}
			}
		}
		if drawn.gutter > 0 {
			rule := geometry.left - gutterRuleGap/2
			for _, text := range canvas.Texts() {
				if text.Bounds.Y < geometry.top || text.Bounds.X < geometry.area.X || text.Bounds.X >= geometry.left {
					continue
				}
				visibleRight := text.Bounds.Right()
				if text.HasClip {
					visibleRight = min(visibleRight, text.ClipOf.Right())
				}
				if visibleRight > rule+0.5 {
					t.Fatalf("%v session %d: gutter text %q visible to %v past rule %v (clip=%v %+v)", size, session.ID, text.Value, visibleRight, rule, text.HasClip, text.ClipOf)
				}
			}
		}
	}
}

func settingsToggleHit(t *testing.T, state *State, id gfx.ID) gfx.Hit {
	t.Helper()
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: settingsTestPageHeight})
	hit, ok := hitByID(&canvas, id)
	if !ok {
		t.Fatalf("settings toggle %v was not painted", id)
	}
	return hit
}
