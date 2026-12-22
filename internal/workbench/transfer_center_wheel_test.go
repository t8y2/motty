package workbench

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/sftpclient"
)

// wheelNotch is one precise wheel gesture of 90 pixels: about two rows of the
// transfer list, the distance a user turns to move it.
const wheelNotch = float32(90)

// queueWheelTransfers gives the transfer center count finished transfers, and
// opens the full list where a user scrolls them.
func queueWheelTransfers(state *State, count int) {
	center := &state.transfers
	host := transferHostFor(&Session{Title: "web", Address: "a:22"})
	at := time.Date(2026, 12, 15, 14, 0, 0, 0, time.Local)
	for index := range count {
		at = at.Add(time.Second)
		center.entries = append(center.entries, transferEntry{
			id: index + 1, host: host, server: "web", address: host.address,
			snapshot: sftpclient.TransferSnapshot{
				Operation: sftpclient.OperationUpload, State: sftpclient.TransferCompleted,
				Source: fmt.Sprintf("/srv/report-%02d.csv", index), Destination: fmt.Sprintf("/tmp/report-%02d.csv", index),
				StartedAt: at.Add(-time.Second), FinishedAt: at,
			},
		})
	}
	center.open, center.compact = true, false
	state.rebuildTransferCenter()
}

// transferWheelWindow is the report's window: the center opens beside the
// assistant panel, which paints its own wheel handling under the popover. It
// returns the painted rectangle of the transfer List.
func transferWheelWindow(t *testing.T, count int) (*State, *app.Driver, gfx.Rect) {
	t.Helper()
	state, _, _, shell := liveSession(t)
	scrollback := strings.Builder{}
	for range 200 {
		scrollback.WriteString("line\r\n")
	}
	shell.say(scrollback.String())
	state.Wake()
	state.toggleAIPanel()
	queueWheelTransfers(state, count)
	driver := modalEventDriverSize(t, state, 1400, 900)
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	return state, driver, paintedHit(t, driver, hitTransfersList).Bounds
}

// wheelOver moves the wheel once at (x, y) through the window's real event pass.
func wheelOver(t *testing.T, driver *app.Driver, x, y, deltaY float32) {
	t.Helper()
	if err := driver.Scroll(gfx.ScrollEvent{X: x, Y: y, DeltaY: deltaY, Precise: true}); err != nil {
		t.Fatal(err)
	}
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
}

// transferListScroll is the List the transfer center's rows are declared in.
func transferListScroll(t *testing.T, state *State) *ui.ScrollState {
	t.Helper()
	scroll := state.transfers.listBox.ScrollState()
	if scroll == nil {
		t.Fatal("the transfer list has no List to scroll")
	}
	return scroll
}

// terminalScrollback is how far the window's terminal is scrolled back, the
// pane the report says moved instead of the transfer list.
func terminalScrollback(t *testing.T, state *State) int {
	t.Helper()
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || session == nil || session.term == nil {
		t.Fatal("the window has no terminal to check")
	}
	return session.term.screen.ViewOffset()
}

// assistantOffset is the assistant's own scroll offset, when it has one to
// move: the conversation it shows is a page List of its own.
func assistantOffset(state *State) (float32, bool) {
	scroll, _ := state.aiActiveScroll()
	if scroll == nil {
		return 0, false
	}
	return scroll.Offset, true
}

// A wheel over the list where the assistant panel lies beneath the popover must
// scroll the list. The assistant's own handler ran before the page's
// popups did, so it took the wheel and the list stayed where it was.
func TestWheelOverTheTransferListStaysInTheList(t *testing.T) {
	state, driver, list := transferWheelWindow(t, 60)
	x, y := list.X+list.Width-20, list.Y+list.Height/2
	if !pointInRect(x, y, state.ai.panel.rect) {
		t.Fatalf("the probe %v,%v is clear of the assistant panel %v: the overlap this test guards is gone", x, y, state.ai.panel.rect)
	}
	scroll := transferListScroll(t, state)
	before, terminalBefore := scroll.Offset, terminalScrollback(t, state)
	assistantBefore, assistantScrolls := assistantOffset(state)
	wheelOver(t, driver, x, y, wheelNotch)
	if got := scroll.Offset; got == before {
		t.Fatalf("a wheel over the list left its offset at %v", got)
	}
	if got := terminalScrollback(t, state); got != terminalBefore {
		t.Fatalf("a wheel over the list moved the terminal's scrollback from %d to %d", terminalBefore, got)
	}
	if after, scrolls := assistantOffset(state); scrolls != assistantScrolls || scrolls && after != assistantBefore {
		t.Fatalf("a wheel over the list moved the assistant panel from %v to %v", assistantBefore, after)
	}
}

// At either end of the list the wheel has nowhere to go in it: it stays in the
// popover instead of scrolling the panel painted beneath it.
func TestWheelAtTheEndsOfTheTransferListStaysInTheList(t *testing.T) {
	state, driver, list := transferWheelWindow(t, 60)
	x, y := list.X+list.Width-20, list.Y+list.Height/2
	scroll := transferListScroll(t, state)
	atEnds := func(what string, wantOffset float32, deltaY float32) {
		t.Helper()
		scroll.ScrollTo(wantOffset)
		if err := driver.Pump(); err != nil {
			t.Fatal(err)
		}
		terminalBefore := terminalScrollback(t, state)
		assistantBefore, assistantScrolls := assistantOffset(state)
		wheelOver(t, driver, x, y, deltaY)
		if got := scroll.Offset; got != wantOffset {
			t.Fatalf("%s: the wheel moved the list from %v to %v", what, wantOffset, got)
		}
		if got := terminalScrollback(t, state); got != terminalBefore {
			t.Fatalf("%s: the wheel moved the terminal's scrollback from %d to %d", what, terminalBefore, got)
		}
		if after, scrolls := assistantOffset(state); scrolls != assistantScrolls || scrolls && after != assistantBefore {
			t.Fatalf("%s: the wheel moved the assistant panel from %v to %v", what, assistantBefore, after)
		}
	}
	atEnds("at the top", 0, -wheelNotch)
	atEnds("at the bottom", scroll.Max(), wheelNotch)
}

// The scrollbar a paint draws and the offset the List keeps are the same
// position: a wheel moves the thumb, the application remembers the offset it
// moved to, and the next paint does not put the List back.
func TestTransferListScrollbarFollowsItsOffset(t *testing.T) {
	state, driver, list := transferWheelWindow(t, 60)
	scroll := transferListScroll(t, state)
	x, y := list.X+list.Width-20, list.Y+list.Height/2
	wheelOver(t, driver, x, y, wheelNotch)
	offset := scroll.Offset
	if offset == 0 {
		t.Fatal("the wheel did not move the list")
	}
	if got := state.transfers.scroll; got != offset {
		t.Fatalf("the application remembered offset %v while the List sits at %v: the next paint restores the wrong place", got, offset)
	}
	geometry := scroll.BarGeometry(state.transfers.list, 10)
	if geometry.OffsetY != offset || geometry.MaxOffsetY <= 0 {
		t.Fatalf("scrollbar geometry offset=%v max=%v, want offset=%v", geometry.OffsetY, geometry.MaxOffsetY, offset)
	}
	if got := geometry.VerticalOffsetForThumb(geometry.VerticalThumb.Y); math.Abs(float64(got-geometry.OffsetY)) > 1.5 {
		t.Fatalf("the thumb at %v reports offset %v while the List sits at %v", geometry.VerticalThumb.Y, got, geometry.OffsetY)
	}
	first := geometry.VerticalThumb.Y
	wheelOver(t, driver, x, y, wheelNotch)
	moved := scroll.BarGeometry(state.transfers.list, 10)
	if moved.OffsetY <= offset || moved.VerticalThumb.Y <= first {
		t.Fatalf("a further wheel left the thumb at %v while the offset went from %v to %v", moved.VerticalThumb.Y, offset, moved.OffsetY)
	}
}

// A wheel outside the open center still takes the normal route to the pane or
// hand-painted panel under the pointer; only its own panel claims the wheel.
func TestWheelOutsideTheTransferListKeepsNormalScroll(t *testing.T) {
	state, driver, list := transferWheelWindow(t, 60)
	scroll := transferListScroll(t, state)
	surface := state.transfers.surface
	x, y := list.X-list.Width/2, list.Y+list.Height/2
	if pointInRect(x, y, surface) {
		t.Fatalf("the probe %v,%v is inside the transfer center %v, want outside it", x, y, surface)
	}
	before, terminalBefore := scroll.Offset, terminalScrollback(t, state)
	wheelOver(t, driver, x, y, -wheelNotch)
	if got := scroll.Offset; got != before {
		t.Fatalf("a wheel outside the transfer center moved its list from %v to %v", before, got)
	}
	if got := terminalScrollback(t, state); got == terminalBefore {
		t.Fatalf("a wheel outside the transfer center did not scroll the terminal (stayed at %d)", terminalBefore)
	}
}

// With a file-manager tab open, the transfer center opens over it, and the
// tab's own wheel handler runs before the page's popups: the list must keep the
// wheel and the files beneath it must stay still.
func TestWheelOverTheTransferListStaysInTheListOverTheFileManager(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	state.showSFTPListing(view, "/srv", sftpTestEntries(50))
	state.openPinnedSFTPTab()
	queueWheelTransfers(state, 60)
	driver := modalEventDriverSize(t, state, 1400, 900)
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	list := paintedHit(t, driver, hitTransfersList).Bounds
	x, y := list.X+list.Width/2, list.Y+list.Height/2
	if !pointInRect(x, y, state.fileManagerRect) {
		t.Fatalf("the probe %v,%v is clear of the file manager %v: the overlap this test guards is gone", x, y, state.fileManagerRect)
	}
	scroll := transferListScroll(t, state)
	before, filesBefore := scroll.Offset, view.scrollOffset
	firstsBefore := view.first
	wheelOver(t, driver, x, y, wheelNotch)
	if got := scroll.Offset; got == before {
		t.Fatalf("a wheel over the list left its offset at %v", got)
	}
	if view.scrollOffset != filesBefore || view.first != firstsBefore {
		t.Fatalf("a wheel over the list moved the files behind it from %v to %v", filesBefore, view.scrollOffset)
	}
}
