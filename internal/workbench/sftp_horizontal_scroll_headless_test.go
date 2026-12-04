//go:build darwin || linux || windows

package workbench

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/sftpclient"
)

func openSFTPPagePreview(t *testing.T, state *State) *headless.Session {
	t.Helper()
	view, err := headless.Open(state.WindowConfig(app.Config{
		Title: "Motty SFTP page", Width: 1400, Height: 900, Tree: Tree(),
		Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key, OnShortcut: state.Shortcut, OnScroll: state.Scroll, OnResize: state.Resize,
		TextInput: func(context app.TextInputContext) *app.TextInput {
			if input := state.SFTPInput(context); input != nil {
				return input
			}
			if editor := state.EditorFor(context.ID); editor != nil {
				return &app.TextInput{Editor: editor}
			}
			return nil
		},
	}), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(view.Close)
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	return view
}

func findHorizontalScrollbar(hits []gfx.Hit, list gfx.Rect) (gfx.Hit, bool) {
	for _, hit := range hits {
		if hit.Role != gfx.RoleSeparator {
			continue
		}
		if hit.Bounds.Width <= hit.Bounds.Height {
			continue
		}
		if hit.Bounds.Y+hit.Bounds.Height >= list.Y+list.Height-1 && pointInRect(hit.Bounds.X+1, hit.Bounds.Y+1, list) {
			return hit, true
		}
	}
	return gfx.Hit{}, false
}

func findVerticalScrollbar(hits []gfx.Hit, list gfx.Rect) (gfx.Hit, bool) {
	for _, hit := range hits {
		if hit.Role != gfx.RoleSeparator {
			continue
		}
		if hit.Bounds.Height <= hit.Bounds.Width {
			continue
		}
		if hit.Bounds.X+hit.Bounds.Width >= list.X+list.Width-1 && pointInRect(hit.Bounds.X+1, hit.Bounds.Y+1, list) {
			return hit, true
		}
	}
	return gfx.Hit{}, false
}

func setSFTPContextWidth(t *testing.T, state *State, width float32) {
	t.Helper()
	workspace := state.deck.ActiveWorkspace()
	context, ok := state.deck.Context(workspace)
	if !ok {
		t.Fatal("active workspace has no context panel")
	}
	context.Width = width
	if err := state.deck.SetContext(workspace, context); err != nil {
		t.Fatal(err)
	}
}

func TestSFTPSidebarEmptyFolderScrollsColumnHeaders(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	state.updateSFTPRows(session.files, nil)
	state.sftpColumns = restoreSFTPColumnPreferences("name,size,modified,owner,group,permissions")
	setSFTPContextWidth(t, state, 280)

	view := openSFTPColumnPreview(t, state)
	folder := session.files.active()
	scroll := folder.listScroll
	list := state.chrome.sftpPanel.listSlot.Rect()
	if scroll == nil || scroll.MaxX() <= 0 {
		t.Fatal("empty narrow sidebar did not overflow horizontally")
	}
	if _, ok := findHorizontalScrollbar(view.Snapshot().Hits, list); !ok {
		t.Fatal("empty narrow sidebar has no horizontal scrollbar")
	}
	if err := view.Scroll(gfx.ScrollEvent{X: list.X + 20, Y: list.Y + 20, DeltaX: 10000, Precise: true}); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if scroll.OffsetX <= 0 {
		t.Fatal("empty sidebar did not scroll")
	}
	if hit, ok := hitByIDSnapshot(view.Snapshot().Hits, hitSFTPColumnList.At(int(sftpColumnPermissions))); !ok || hit.Bounds.Width <= 0 {
		t.Fatal("last column header is not reachable in the empty sidebar")
	}

	state.updateSFTPRows(session.files, []sftpclient.Entry{{Name: "file.txt"}})
	if err := view.Driver().Resize(1400, 900); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	state.updateSFTPRows(session.files, nil)
	if err := view.Driver().Resize(1400, 900); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if folder.listScroll.MaxX() <= 0 {
		t.Fatal("sidebar lost horizontal scrolling when the last row disappeared")
	}
}

func TestSFTPWindowEmptyFolderScrollsColumnHeaders(t *testing.T) {
	state, w, _, host, dir := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	empty := filepath.Join(dir, "empty")
	if err := os.Mkdir(empty, 0o700); err != nil {
		t.Fatal(err)
	}
	state.sftpColumns = restoreSFTPColumnPreferences("name,size,modified,owner,group,permissions")
	w.ui.split.Pos = 260
	w.ui.split.Ratio = 0
	w.navigate(true, empty)
	dualWait(t, state, w, view, func() bool {
		return w.view.lfolder.path == empty && !w.view.localBusy && len(w.view.lfolder.rows) == 0
	})
	w.invalidate()
	if err := view.Driver().Pump(); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}

	scroll := w.view.lfolder.listScroll
	list := w.ui.list[0]
	if scroll == nil || scroll.MaxX() <= 0 {
		t.Fatal("empty narrow window pane did not overflow horizontally")
	}
	if _, ok := findHorizontalScrollbar(view.Snapshot().Hits, list); !ok {
		t.Fatal("empty narrow window pane has no horizontal scrollbar")
	}
	if err := view.Scroll(gfx.ScrollEvent{X: list.X + 20, Y: list.Y + 20, DeltaX: 10000, Precise: true}); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if scroll.OffsetX <= 0 {
		t.Fatal("empty window pane did not scroll")
	}
	if hit, ok := hitByIDSnapshot(view.Snapshot().Hits, sftpWindowSortHits[0].At(int(sftpColumnPermissions))); !ok || hit.Bounds.Width <= 0 {
		t.Fatal("last column header is not reachable in the empty window pane")
	}

	w.ui.split.Pos = 680
	w.ui.split.Ratio = 0
	w.invalidate()
	if err := view.Driver().Pump(); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if scroll.MaxX() != 0 || scroll.OffsetX != 0 {
		t.Fatal("widened empty window pane retained horizontal overflow")
	}
}

func TestSFTPSidebarHorizontalScrollbarShowsDragsPagesWheelsAndHidesOnWiden(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	state.updateSFTPRows(session.files, []sftpclient.Entry{
		{Name: "ccp", Mode: os.ModeDir | 0o755, HasOwner: true, Owner: "deploy", Group: "staff", ModTime: time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)},
		{Name: "fileserver", Mode: os.ModeDir | 0o755, HasOwner: true, Owner: "deploy", Group: "staff", ModTime: time.Date(2026, 11, 18, 9, 30, 0, 0, time.UTC)},
		{Name: "vrbt-runtime-service", Mode: os.ModeDir | 0o755, HasOwner: true, Owner: "deploy", Group: "staff", ModTime: time.Date(2026, 11, 4, 8, 15, 0, 0, time.UTC)},
	})
	state.sftpColumns = restoreSFTPColumnPreferences("name,size,modified,owner,group,permissions")
	setSFTPContextWidth(t, state, 280)

	view := openSFTPColumnPreview(t, state)
	folder := session.files.active()
	scroll := folder.listScroll
	if scroll == nil {
		t.Fatal("panel file list has no scroll state")
	}
	if scroll.MaxX() <= 0 {
		t.Fatalf("narrow panel with 6 columns should overflow horizontally, MaxX=%v", scroll.MaxX())
	}
	if scroll.Max() != 0 {
		t.Fatalf("3-row list unexpectedly has vertical overflow Max=%v", scroll.Max())
	}

	// Columns keep readable widths rather than being crushed into ellipses.
	widths := state.chrome.sftpPanel.columnWidths
	for key := sftpColumnName; key < sftpColumnCount; key++ {
		if widths[key] < sftpColumnMinimums[key] {
			t.Fatalf("column %s width %v fell below minimum %v", sftpColumnKeyName(key), widths[key], sftpColumnMinimums[key])
		}
	}

	// Permanent horizontal scrollbar appears at rest (without hovering the list).
	list := state.chrome.sftpPanel.listSlot.Rect()
	hbar, ok := findHorizontalScrollbar(view.Snapshot().Hits, list)
	if !ok {
		t.Fatalf("narrow panel has no permanent horizontal scrollbar in %v", list)
	}
	if _, hasV := findVerticalScrollbar(view.Snapshot().Hits, list); hasV {
		t.Fatal("3-row list unexpectedly painted a vertical scrollbar")
	}

	// Shift + vertical wheel scrolls horizontally and keeps header synced with rows.
	headerBefore, ok := hitByIDSnapshot(view.Snapshot().Hits, hitSFTPColumnList.At(int(sftpColumnName)))
	if !ok {
		t.Fatal("name column header hit missing")
	}
	if err := view.Scroll(gfx.ScrollEvent{
		X: list.X + 20, Y: list.Y + 20, DeltaY: 48, Precise: true, Modifiers: gfx.ModifierShift,
	}); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if scroll.OffsetX < 47 || scroll.OffsetX > 49 {
		t.Fatalf("Shift+wheel OffsetX = %v, want ~48", scroll.OffsetX)
	}
	if state.chrome.sftpPanel.scrollX != snapSFTPScroll(scroll.OffsetX) {
		t.Fatalf("header scrollX = %v, want %v", state.chrome.sftpPanel.scrollX, snapSFTPScroll(scroll.OffsetX))
	}
	headerAfter, ok := hitByIDSnapshot(view.Snapshot().Hits, hitSFTPColumnList.At(int(sftpColumnName)))
	if !ok {
		t.Fatal("name column header disappeared after small Shift+wheel")
	}
	// The header clip keeps the left edge inside the panel, so the column's right edge shifts by the exact scroll delta.
	beforeRight := headerBefore.Bounds.X + headerBefore.Bounds.Width
	afterRight := headerAfter.Bounds.X + headerAfter.Bounds.Width
	if math.Abs(float64((beforeRight-afterRight)-48)) > 1.5 {
		t.Fatalf("header did not scroll with rows: before=%v after=%v", headerBefore.Bounds, headerAfter.Bounds)
	}

	// Horizontal wheel scrolls back to start.
	if err := view.Scroll(gfx.ScrollEvent{
		X: list.X + 20, Y: list.Y + 20, DeltaX: -200, Precise: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if scroll.OffsetX != 0 {
		t.Fatalf("horizontal wheel back left OffsetX = %v, want 0", scroll.OffsetX)
	}

	// Clicking on the horizontal track to the right of the thumb pages forward.
	hbar, ok = findHorizontalScrollbar(view.Snapshot().Hits, list)
	if !ok {
		t.Fatal("horizontal scrollbar missing before track click")
	}
	trackRightX := hbar.Bounds.X + hbar.Bounds.Width - 4
	barMidY := hbar.Bounds.Y + hbar.Bounds.Height/2
	if err := view.Click(trackRightX, barMidY); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if scroll.OffsetX <= 0 {
		t.Fatalf("clicking horizontal track did not page forward: OffsetX=%v", scroll.OffsetX)
	}

	// Dragging the horizontal thumb reaches the right end and reveals the Permissions header.
	if err := view.Scroll(gfx.ScrollEvent{X: list.X + 20, Y: list.Y + 20, DeltaX: -1000, Precise: true}); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	thumbStartX := hbar.Bounds.X + 10
	if err := view.Driver().Press(thumbStartX, barMidY, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if err := view.Driver().Move(hbar.Bounds.X+hbar.Bounds.Width+20, barMidY); err != nil {
		t.Fatal(err)
	}
	if err := view.Driver().Release(hbar.Bounds.X+hbar.Bounds.Width+20, barMidY, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if scroll.OffsetX < scroll.MaxX()-1 {
		t.Fatalf("dragging horizontal thumb reached %v, want near MaxX %v", scroll.OffsetX, scroll.MaxX())
	}
	permHeader, ok := hitByIDSnapshot(view.Snapshot().Hits, hitSFTPColumnList.At(int(sftpColumnPermissions)))
	if !ok || permHeader.Bounds.Width < 50 {
		t.Fatalf("permissions header not visible after scrolling right: ok=%v bounds=%v", ok, permHeader.Bounds)
	}

	// Widening the panel hides the horizontal scrollbar automatically and resets OffsetX.
	setSFTPContextWidth(t, state, 620)
	if err := view.Driver().Resize(1400, 900); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if scroll.MaxX() != 0 || scroll.OffsetX != 0 {
		t.Fatalf("widened panel kept horizontal overflow: OffsetX=%v MaxX=%v", scroll.OffsetX, scroll.MaxX())
	}
	wideList := state.chrome.sftpPanel.listSlot.Rect()
	if bar, found := findHorizontalScrollbar(view.Snapshot().Hits, wideList); found {
		t.Fatalf("widened panel still shows horizontal scrollbar: %+v", bar)
	}
}

func TestSFTPSidebarVerticalAndHorizontalScrollbarsCoexist(t *testing.T) {
	state, session := openLargeSFTP(t, 60)
	state.sftpColumns = restoreSFTPColumnPreferences("name,size,modified,owner,group,permissions")
	setSFTPContextWidth(t, state, 280)

	view := openSFTPColumnPreview(t, state)
	folder := session.files.active()
	scroll := folder.listScroll
	if scroll == nil || scroll.Max() <= 0 || scroll.MaxX() <= 0 {
		t.Fatalf("expected both axes to overflow: scroll=%+v", scroll)
	}

	list := state.chrome.sftpPanel.listSlot.Rect()
	vbar, hasV := findVerticalScrollbar(view.Snapshot().Hits, list)
	hbar, hasH := findHorizontalScrollbar(view.Snapshot().Hits, list)
	if !hasV || !hasH {
		t.Fatalf("expected both scrollbars: hasV=%v hasH=%v", hasV, hasH)
	}
	if hbar.Bounds.X+hbar.Bounds.Width > vbar.Bounds.X+0.5 || vbar.Bounds.Y+vbar.Bounds.Height > hbar.Bounds.Y+0.5 {
		t.Fatalf("scrollbars overlap at corner: vbar=%v hbar=%v", vbar.Bounds, hbar.Bounds)
	}

	// Plain vertical wheel moves Y only.
	if err := view.Scroll(gfx.ScrollEvent{X: list.X + 20, Y: list.Y + 20, DeltaY: 90, Precise: true}); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if scroll.Offset <= 0 || scroll.OffsetX != 0 {
		t.Fatalf("vertical wheel moved wrong axis: offset=%v offsetX=%v", scroll.Offset, scroll.OffsetX)
	}
	savedY := scroll.Offset

	// Shift+wheel moves X only without disturbing Y.
	if err := view.Scroll(gfx.ScrollEvent{X: list.X + 20, Y: list.Y + 20, DeltaY: 60, Precise: true, Modifiers: gfx.ModifierShift}); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if scroll.OffsetX <= 0 || scroll.Offset != savedY {
		t.Fatalf("Shift+wheel disturbed vertical offset: offset=%v (want %v) offsetX=%v", scroll.Offset, savedY, scroll.OffsetX)
	}
}

func TestSFTPSidebarColumnResizeWorksWhileHorizontallyScrolled(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	state.updateSFTPRows(session.files, []sftpclient.Entry{
		{Name: "alpha.txt", Size: 1024, Mode: 0o644, HasOwner: true, Owner: "deploy", Group: "staff"},
	})
	state.sftpColumns = restoreSFTPColumnPreferences("name,size,modified,owner,group,permissions")
	setSFTPContextWidth(t, state, 280)

	view := openSFTPColumnPreview(t, state)
	list := state.chrome.sftpPanel.listSlot.Rect()
	header := state.chrome.sftpPanel.listHeader.Rect()

	// Scroll to the right so the divider between owner (index 3) and group (index 4) is visible.
	if err := view.Scroll(gfx.ScrollEvent{X: list.X + 20, Y: list.Y + 20, DeltaX: 500, Precise: true}); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	// Every painted divider hit stays inside the visible header bounds.
	for _, hit := range view.Snapshot().Hits {
		if _, ok := hit.ID.In(hitSFTPPanelColumnDivider); ok {
			if hit.Bounds.X+hit.Bounds.Width < header.X-1 || hit.Bounds.X > header.X+header.Width+1 {
				t.Fatalf("scrolled divider leaked outside header %v: %+v", header, hit)
			}
		}
	}
	ownerGroupDivider, ok := hitByIDSnapshot(view.Snapshot().Hits, hitSFTPPanelColumnDivider.At(3))
	if !ok {
		t.Fatal("owner/group divider not painted after scrolling right")
	}
	beforeOwner := state.chrome.sftpPanel.columnWidths[sftpColumnOwner]
	x, y := ownerGroupDivider.Bounds.X+ownerGroupDivider.Bounds.Width/2, ownerGroupDivider.Bounds.Y+ownerGroupDivider.Bounds.Height/2
	if err := view.Driver().Press(x, y, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if err := view.Driver().Move(x+12, y); err != nil {
		t.Fatal(err)
	}
	if err := view.Driver().Release(x+12, y, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	afterOwner := state.chrome.sftpPanel.columnWidths[sftpColumnOwner]
	if math.Abs(float64(afterOwner-(beforeOwner+12))) > 1.5 {
		t.Fatalf("dragging scrolled divider gave owner width %v, want ~%v", afterOwner, beforeOwner+12)
	}
}

func TestSFTPWindowHorizontalScrollbarFollowsHeaderAndHidesWhenWide(t *testing.T) {
	state, w, _, host, dir := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	for i := range 5 {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("item-%02d.txt", i)), []byte("hello"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	state.sftpColumns = restoreSFTPColumnPreferences("name,size,modified,owner,group,permissions")
	w.ui.split.Pos = 260
	w.ui.split.Ratio = 0
	w.navigate(true, dir)
	dualWait(t, state, w, view, func() bool { return len(w.view.lfolder.rows) >= 5 })
	w.invalidate()
	if err := view.Driver().Pump(); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}

	folder := &w.view.lfolder
	scroll := folder.listScroll
	if scroll == nil || scroll.MaxX() <= 0 {
		t.Fatalf("narrow window pane should overflow horizontally: scroll=%+v", scroll)
	}
	list := w.ui.list[0]
	hbar, ok := findHorizontalScrollbar(view.Snapshot().Hits, list)
	if !ok {
		t.Fatalf("narrow window pane has no horizontal scrollbar in %v", list)
	}

	// Shift+wheel scrolls horizontally in the dual-pane window.
	if err := view.Scroll(gfx.ScrollEvent{
		X: list.X + 20, Y: list.Y + 20, DeltaY: 50, Precise: true, Modifiers: gfx.ModifierShift,
	}); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if scroll.OffsetX < 49 || scroll.OffsetX > 51 {
		t.Fatalf("window Shift+wheel OffsetX = %v, want ~50", scroll.OffsetX)
	}
	if w.ui.panes[0].scrollX != snapSFTPScroll(scroll.OffsetX) {
		t.Fatalf("window header scrollX = %v, want %v", w.ui.panes[0].scrollX, snapSFTPScroll(scroll.OffsetX))
	}

	// Dragging the horizontal thumb scrolls all the way right.
	barMidY := hbar.Bounds.Y + hbar.Bounds.Height/2
	if err := view.Driver().Press(hbar.Bounds.X+15, barMidY, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if err := view.Driver().Move(hbar.Bounds.X+hbar.Bounds.Width+20, barMidY); err != nil {
		t.Fatal(err)
	}
	if err := view.Driver().Release(hbar.Bounds.X+hbar.Bounds.Width+20, barMidY, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if scroll.OffsetX < scroll.MaxX()-1 {
		t.Fatalf("window thumb drag reached %v, want near MaxX %v", scroll.OffsetX, scroll.MaxX())
	}

	// Widening the pane hides the horizontal scrollbar.
	w.ui.split.Pos = 680
	w.ui.split.Ratio = 0
	w.invalidate()
	if err := view.Driver().Pump(); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if scroll.MaxX() != 0 || scroll.OffsetX != 0 {
		t.Fatalf("widened window pane kept horizontal overflow: OffsetX=%v MaxX=%v", scroll.OffsetX, scroll.MaxX())
	}
	if bar, found := findHorizontalScrollbar(view.Snapshot().Hits, w.ui.list[0]); found {
		t.Fatalf("widened window pane still shows horizontal scrollbar: %+v", bar)
	}
}

func visibleColumnNames(prefs sftpColumnPreferences) []string {
	keys, count := prefs.visibleKeys()
	out := make([]string, count)
	for i := 0; i < count; i++ {
		out[i] = sftpColumnKeyName(keys[i])
	}
	return out
}

func TestSFTPSidebarColumnHeaderDragReordersWithoutSortingAndPersists(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	state.updateSFTPRows(session.files, []sftpclient.Entry{
		{Name: "alpha.txt", Size: 100, Mode: 0o644, HasOwner: true, Owner: "deploy", Group: "staff"},
		{Name: "beta.txt", Size: 200, Mode: 0o755, HasOwner: true, Owner: "root", Group: "wheel"},
	})
	state.sftpColumns = restoreSFTPColumnPreferences("name,size,modified,owner,permissions")
	setSFTPContextWidth(t, state, 560)

	view := openSFTPPagePreview(t, state)
	folder := session.files.active()
	sortBefore := folder.sortChosen

	permHit, ok := hitByIDSnapshot(view.Snapshot().Hits, hitSFTPColumnList.At(int(sftpColumnPermissions)))
	if !ok {
		t.Fatal("permissions header hit missing")
	}
	sizeHit, ok := hitByIDSnapshot(view.Snapshot().Hits, hitSFTPColumnList.At(int(sftpColumnSize)))
	if !ok {
		t.Fatal("size header hit missing")
	}

	startX := permHit.Bounds.X + permHit.Bounds.Width/2
	startY := permHit.Bounds.Y + permHit.Bounds.Height/2
	dropX := sizeHit.Bounds.X + 4

	if err := view.Driver().Press(startX, startY, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if err := view.Driver().Move(dropX, startY); err != nil {
		t.Fatal(err)
	}
	if !state.sftpColumnDrag.state.Dragging() {
		t.Fatal("dragging permissions header did not activate DragState")
	}
	if err := view.Driver().Release(dropX, startY, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}

	got := visibleColumnNames(state.sftpColumns)
	want := []string{"name", "permissions", "size", "modified", "owner"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("column order after drag = %v, want %v", got, want)
	}
	if folder.sortChosen != sortBefore {
		t.Fatalf("dragging a column header unexpectedly triggered sort: sortChosen=%v", folder.sortChosen)
	}

	// Reloading from disk confirms the new column order was persisted.
	reloaded := newTestState(t, state.options)
	if gotReloaded := visibleColumnNames(reloaded.sftpColumns); fmt.Sprint(gotReloaded) != fmt.Sprint(want) {
		t.Fatalf("persisted column order = %v, want %v", gotReloaded, want)
	}

	// A plain click on a column header without dragging still sorts.
	sizeHit, ok = hitByIDSnapshot(view.Snapshot().Hits, hitSFTPColumnList.At(int(sftpColumnSize)))
	if !ok {
		t.Fatal("size header hit missing after reorder")
	}
	if err := view.Click(sizeHit.Bounds.X+sizeHit.Bounds.Width/2, sizeHit.Bounds.Y+sizeHit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if !folder.sortChosen || folder.sortOrder.column != int(sftpColumnSize) {
		t.Fatalf("plain click after reorder did not sort by size: chosen=%v col=%d", folder.sortChosen, folder.sortOrder.column)
	}
}

func TestSFTPWindowColumnHeaderDragReorders(t *testing.T) {
	state, w, _, host, dir := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	if err := os.WriteFile(filepath.Join(dir, "sample.txt"), []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	state.sftpColumns = restoreSFTPColumnPreferences("name,size,modified,owner,permissions")
	w.ui.split.Pos = 560
	w.ui.split.Ratio = 0
	w.navigate(true, dir)
	dualWait(t, state, w, view, func() bool { return len(w.view.lfolder.rows) >= 1 })
	w.invalidate()
	if err := view.Driver().Pump(); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}

	ownerHit, ok := hitByIDSnapshot(view.Snapshot().Hits, sftpWindowSortHits[0].At(int(sftpColumnOwner)))
	if !ok {
		t.Fatal("window owner header hit missing")
	}
	sizeHit, ok := hitByIDSnapshot(view.Snapshot().Hits, sftpWindowSortHits[0].At(int(sftpColumnSize)))
	if !ok {
		t.Fatal("window size header hit missing")
	}

	startX := ownerHit.Bounds.X + ownerHit.Bounds.Width/2
	startY := ownerHit.Bounds.Y + ownerHit.Bounds.Height/2
	dropX := sizeHit.Bounds.X + 4

	if err := view.Driver().Press(startX, startY, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if err := view.Driver().Move(dropX, startY); err != nil {
		t.Fatal(err)
	}
	if !w.ui.columnReorder[0].state.Dragging() {
		t.Fatal("dragging window column header did not activate DragState")
	}
	if err := view.Driver().Release(dropX, startY, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}

	got := visibleColumnNames(state.sftpColumns)
	want := []string{"name", "owner", "size", "modified", "permissions"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("window column order after drag = %v, want %v", got, want)
	}
}
