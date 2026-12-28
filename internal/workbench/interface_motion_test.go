package workbench

import (
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
)

func TestTransferMotionTracksBurstsAndStopsImmediately(t *testing.T) {
	var c gfx.Canvas
	var m transferMotion
	var now time.Duration
	c.SetClock(func() time.Duration { return now })
	sample := func(dt time.Duration, f float32, running bool) float32 {
		now += dt
		c.BeginFrame()
		return m.value(&c, hitTransfersScope, f, running)
	}
	if sample(0, .2, true) != .2 || sample(time.Second, .6, true) != .2 {
		t.Fatal("first sample or start")
	}
	if got := sample(35*time.Millisecond, .6, true); got <= .2 || got >= .6 {
		t.Fatal(got)
	}
	if sample(time.Millisecond, .7, true) != .7 || sample(time.Second, .3, true) != .3 {
		t.Fatal("burst or retry")
	}
	sample(time.Second, .9, true)
	if sample(time.Millisecond, .9, false) != .9 || sample(time.Second, 1, false) != 1 {
		t.Fatal("pause or completion")
	}
	c.SetReduceMotion(true)
	if sample(time.Second, .2, true) != .2 || sample(time.Second, .8, true) != .8 {
		t.Fatal("reduced motion")
	}
}

func TestDockMotionKeepsComposerAndActionsInPlace(t *testing.T) {
	state, _ := panelState(t, nil)
	state.ai.panelWidth = aiPanelMin
	state.setAIPanelOpen(true)
	driver := paneDriver(t, state, panelWide)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	panel := &state.ai.panel
	composer, closeButton := panel.composer, paintedHit(t, driver, hitAIClose).Bounds
	if composer.Width <= 0 || !rectContains(panel.rect, composer) || !rectContains(panel.rect, closeButton) {
		t.Fatalf("first frame: composer %v, close %v, panel %v", composer, closeButton, panel.rect)
	}
	for _, elapsed := range []time.Duration{45 * time.Millisecond, time.Second} {
		if err := driver.Advance(elapsed); err != nil {
			t.Fatal(err)
		}
		if panel.composer != composer || paintedHit(t, driver, hitAIClose).Bounds != closeButton {
			t.Fatal("dock entrance moved the composer or close target")
		}
	}
}

func TestTerminalFindMotionRetainsInputAndGrid(t *testing.T) {
	state, _, _, _ := liveSession(t)
	driver := modalEventDriverSize(t, state, 1200, 800)
	session := &state.sessions[0]
	screen := session.term.screen
	cols, rows := screen.Size()
	show := func() float32 {
		openFindForTest(t, state)
		if err := driver.Paint(); err != nil {
			t.Fatal(err)
		}
		return paintedHit(t, driver, hitTerminalFindField).Bounds.Y
	}
	start := show()
	typeTerminalFind(t, state, "日志")
	if err := driver.Advance(32 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	during := paintedHit(t, driver, hitTerminalFindField).Bounds.Y
	if err := driver.Advance(time.Second); err != nil {
		t.Fatal(err)
	}
	end := paintedHit(t, driver, hitTerminalFindField).Bounds.Y
	if !(start < during && during < end) || session.term.find.editor.String() != "日志" {
		t.Fatalf("find at %g/%g/%g query %q", start, during, end, session.term.find.editor.String())
	}
	if x, y := screen.Size(); x != cols || y != rows {
		t.Fatalf("PTY size %dx%d -> %dx%d", cols, rows, x, y)
	}
	if r := state.closeTerminalFind(session); r.Focus != session.term.controlID {
		t.Fatal("lost terminal focus")
	}
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if snapshotHitCount(driver, hitTerminalFindField) != 0 {
		t.Fatal("query still visible")
	}
	if y := show(); y != start {
		t.Fatalf("did not replay entrance %g vs %g", y, start)
	}
	state.animationsOff = true
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if y := paintedHit(t, driver, hitTerminalFindField).Bounds.Y; y != end {
		t.Fatalf("did not stop immediately %g vs %g", y, end)
	}
}

func TestTerminalPreciseScrollSharesPaintAndSelectionOrigin(t *testing.T) {
	state, session, g := historyState()
	terminal := session.term
	screen := terminal.screen
	screen.Write([]byte("https://example.org"))
	base := screen.LineNumber(4)
	h := state.cellHeight
	scroll := func(delta float32) {
		t.Helper()
		if r := state.terminalScroll(session, gfx.ScrollEvent{Precise: true, DeltaY: delta * h}); !r.Repaint {
			t.Fatal("no repaint", r)
		}
	}
	scroll(-.25)
	if screen.ViewOffset() != 1 || screen.ViewClip() != .75 || screen.ViewRows() != 6 {
		t.Fatal("partial first row")
	}
	bottom := g.top + 5*h
	pos := state.terminalPositionAt(session, g.left+1, bottom-1)
	if pos.Row != 5 || screen.PointAt(pos).Line != base || screen.RowText(pos.Row) != "https://example.org" {
		t.Fatal("wrong bottom row", pos, screen.RowText(pos.Row))
	}
	if len(screen.SearchView(nil, "example.org")) != 1 {
		t.Fatal("bottom row missing from matches")
	}
	terminal.links.hover(screen, terminalLinkPosition(screen, pos))
	if !terminal.links.hasHover {
		t.Fatal("link missing in final partial row")
	}
	if !terminal.presentedContainsRetained(screen.ViewLine(5)) {
		t.Fatal("find would scroll away from a visible result")
	}
	terminal.selection.begin(screen.PointAt(pos))
	pos.Column = 5
	terminal.selection.extend(screen.PointAt(pos))
	snapshot := terminal.accessibleSelection(g, state.cellWidth, h, false)
	if snapshot == nil || len(snapshot.Bounds) != 1 || snapshot.Bounds[0].Height != h*.75 || snapshot.Bounds[0].Y != bottom-h*.75 {
		t.Fatalf("clipped bounds %+v grid %+v visible %+v", snapshot, g, terminal.viewGeometry(g, h))
	}
	terminal.holdSync(true)
	screen.ScrollToBottom()
	if terminal.presentedClip() != .75 || terminal.presentedRow(5).ID == 0 {
		t.Fatal("held frame lost its edge")
	}
	terminal.holdSync(false)
	if !screen.ScrollPrecise(.25) || !screen.ScrollPrecise(-.25) || screen.ViewClip() != 0 || screen.ViewOffset() != 0 {
		t.Fatal("reverse")
	}
	scroll(-.25)
	screen.Write([]byte("\r\nnew"))
	if screen.ViewClip() != .75 || screen.LineNumber(5) != base {
		t.Fatal("output moved history")
	}
	screen.Write([]byte("\x1b[?1000h"))
	if screen.ViewClip() != 0 || screen.ScrollPrecise(.25) {
		t.Fatal("mouse reporting must own the grid")
	}
}

func TestFileListSmoothWheelAndPreciseInterruption(t *testing.T) {
	s, session, _, _ := openTestSFTP(t)
	view := openLocalPane(t, s, session, localManyFiles(t, 180))
	waitLocalRows(t, s, view, 180)
	d := modalEventDriverSize(t, s, 1300, 800)
	advance := func(dt time.Duration) float32 {
		t.Helper()
		if err := d.Advance(dt); err != nil {
			t.Fatal(err)
		}
		return view.lfolder.scrollOffset
	}
	advance(time.Second)
	area := s.chrome.sftpPanel.listRows
	wheel := func(dy float32, precise bool) {
		t.Helper()
		if err := d.Scroll(gfx.ScrollEvent{X: area.X + 60, Y: area.Y + 100, DeltaY: dy, Precise: precise}); err != nil {
			t.Fatal(err)
		}
	}
	wheel(96, false)
	a := advance(0)
	b := advance(54 * time.Millisecond)
	c := advance(200 * time.Millisecond)
	if !(a < b && b < c && c == 96) {
		t.Fatalf("wheel in %v: %g/%g/%g", area, a, b, c)
	}
	wheel(-48, false)
	before := advance(39 * time.Millisecond)
	wheel(3, true)
	if after := advance(time.Second); after != before+3 {
		t.Fatalf("precise input at %g ended at %g", before, after)
	}
	s.animationsOff = true
	if err := d.Paint(); err != nil {
		t.Fatal(err)
	}
	before = advance(time.Second)
	wheel(50, false)
	if after := advance(0); after != before+50 {
		t.Fatalf("disabled motion from %g to %g", before, after)
	}
}
