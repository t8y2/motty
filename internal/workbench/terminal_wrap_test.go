package workbench

import (
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/term"
)

func TestTerminalWordWrapSettingPersistsAndResets(t *testing.T) {
	options := freshOptions(t)
	s := newTestState(t, options)
	name := s.messages.Tools.MenuWordWrap
	searchSettings(t, s, name)
	found := -1
	for i, result := range s.settings.results[:s.settings.count] {
		if result.label == name {
			found = i
			break
		}
	}
	if found < 0 {
		t.Fatal("word wrap missing from settings search")
	}
	s.Click(hitSettingsResultList.At(found))
	var canvas gfx.Canvas
	for range 2 {
		canvas = gfx.Canvas{}
		s.Paint(&canvas, gfx.Size{Width: 1200, Height: 840})
	}
	hit, ok := hitByID(&canvas, hitSettingsWordWrap)
	if !ok || hit.Label != name || s.terminalWordWrapOff {
		t.Fatal("expected a visible, enabled-by-default word wrap setting")
	}
	s.Click(hit.ID)
	s.save()
	reopened := newTestState(t, options)
	if !reopened.terminalWordWrapOff {
		t.Fatal("word wrap choice did not survive reopening")
	}
	reopened.restoreSettingsDefaults(settingsTerminal)
	if reopened.terminalWordWrapOff {
		t.Fatal("restoring terminal defaults left word wrap off")
	}
}

func TestTerminalWordWrapMenuAndSettingAgree(t *testing.T) {
	s, _, _, _ := liveSession(t)
	session, _ := s.sessionByIDPointer(s.activeSessionID)
	s.openTerminalMenu(session)
	s.chooseTerminalMenu(hitTerminalMenuWordWrap)
	if !s.snapshot().TerminalWordWrapOff || !session.term.unwrapActive() {
		t.Fatal("menu did not update the saved preference and live terminal")
	}
	s.Click(hitSettingsWordWrap)
	if s.terminalWordWrapOff || session.term.unwrapActive() {
		t.Fatal("settings did not restore wrapping in the live terminal")
	}
}

func TestTerminalWordWrapDragAndCopy(t *testing.T) {
	s, session, g := selectionState()
	live := session.term
	live.write([]byte(strings.Repeat("x", 19) + "中文-end\r\nnext"))
	s.openTerminalMenu(session)
	s.chooseTerminalMenu(hitTerminalMenuWordWrap)
	var canvas gfx.Canvas
	s.paintGrid(&canvas, session, g)
	id := live.parts.At(terminalPartHorizontalScrollbar)
	bar, ok := hitByID(&canvas, id)
	if !ok || live.unwrapped.limit != 7 {
		t.Fatalf("bar=%v, excess columns=%d", ok, live.unwrapped.limit)
	}
	drag := func(kind gfx.PointerEventKind, x float32) {
		e := gfx.PointerEvent{Target: id, Kind: kind, Button: gfx.PointerButtonPrimary, Captured: kind != gfx.PointerDown, X: x, Y: bar.Bounds.Y + bar.Bounds.Height/2, Viewport: s.viewport}
		canvas.DeliverPointer(e, s.viewport, func(c *gfx.Canvas, _ gfx.Size) {
			c.SetInteraction(gfx.ID{}, id, gfx.ID{}, false)
			s.paintGrid(c, session, g)
		})
	}
	drag(gfx.PointerDown, bar.Bounds.X+10)
	drag(gfx.PointerMove, bar.Bounds.X+bar.Bounds.Width)
	drag(gfx.PointerUp, bar.Bounds.X+bar.Bounds.Width)
	if live.unwrapped.offset != 7 {
		t.Fatalf("offset after drag = %d", live.unwrapped.offset)
	}
	hit := terminalTestHit(s, session)
	for _, kind := range []gfx.PointerEventKind{gfx.PointerDown, gfx.PointerMove, gfx.PointerUp} {
		col := 19
		if kind == gfx.PointerDown {
			col = 11
		}
		x, y := cellPoint(g, 0, col, s.cellWidth, s.cellHeight)
		s.Pointer(gfx.PointerEvent{Target: hit, Kind: kind, Button: gfx.PointerButtonPrimary, Captured: kind != gfx.PointerDown, X: x, Y: y, Viewport: s.viewport})
	}
	if got := live.selection.text(live.screen); got != "x中文-end" {
		t.Fatalf("copy across soft break = %q", got)
	}
	if p := live.unwrapped.position(0, 1); p.Row != 2 {
		t.Fatalf("hard newline maps to %+v", p)
	}
	x, y := cellPoint(g, 0, 4, s.cellWidth, s.cellHeight)
	s.Scroll(gfx.ScrollEvent{X: x, Y: y, Target: hit, Viewport: s.viewport, Modifiers: gfx.ModifierShift, DeltaY: -1})
	if live.unwrapped.offset != 6 || live.screen.ViewOffset() != 0 {
		t.Fatalf("shift-wheel moved to %d,%d", live.unwrapped.offset, live.screen.ViewOffset())
	}
	s.openTerminalMenu(session)
	s.chooseTerminalMenu(hitTerminalMenuWordWrap)
	var wrapped gfx.Canvas
	s.paintGrid(&wrapped, session, g)
	if _, ok := hitByID(&wrapped, id); ok || live.screen.RowText(1) != "中文-end" {
		t.Fatal("switching back failed to restore original grid")
	}
}

func TestTerminalWordWrapHistorySearchAndAlternateScreen(t *testing.T) {
	s, session, g := selectionState()
	live := session.term
	live.unwrapped.enabled = true
	live.write([]byte("start\r\n" + strings.Repeat("a", 150) + "needle\r\n$ "))
	paint := func() {
		var c gfx.Canvas
		s.paintGrid(&c, session, g)
	}
	paint()
	v := &live.unwrapped
	if v.limit != 136 || live.screen.Row(v.position(0, 0).Row).ID == 0 || live.screen.RowText(v.position(0, 0).Row) != "start" {
		t.Fatalf("history layout = %+v", v.fragments)
	}
	live.find.open = true
	live.find.matches, _ = live.screen.Search(nil, "needle", 10)
	live.find.active = 0
	paint()
	if v.offset < 131 {
		t.Fatalf("search result is offscreen at offset %d", v.offset)
	}
	live.find.open = false
	live.write([]byte("\x1b[?1049h"))
	paint()
	if live.unwrapActive() || v.limit != 0 {
		t.Fatal("alternate screen was unwrapped")
	}
	live.write([]byte("\x1b[?1049l"))
	paint()
	if !live.unwrapActive() || v.limit != 136 {
		t.Fatal("normal screen lost its wrap preference")
	}
	live.screen.Resize(180, 5)
	live.layoutUnwrapped(180, 5, live.screen.Cursor())
	if v.limit != 0 || v.offset != 0 {
		t.Fatal("widened window retained a horizontal offset")
	}
}

func TestTerminalWordWrapScrollLogicalLines(t *testing.T) {
	live := newTerminal(5, 3)
	live.unwrapped.enabled = true
	live.write([]byte("one\r\ntwo\r\nabcdefghijk\r\nend"))
	for i, want := range []string{"two", "one", "two"} {
		if i == 1 {
			live.scrollLines(1)
		} else if i == 2 {
			live.scrollLines(-1)
		}
		live.layoutUnwrapped(5, 3, term.Cursor{})
		if got := live.screen.RowText(live.unwrapped.position(0, 0).Row); got != want {
			t.Fatalf("step %d top=%q want %q", i, got, want)
		}
	}
}
