package workbench

import (
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
)

// A tab's tooltip follows the pointer across the spacer between its label and
// the quiet strip before its close button, so a long, elided name stays
// readable on the way there.
func TestTabGapStillShowsTooltip(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.setHorizontalTabWidthMode(tabWidthUniform)
	workspace := state.deck.ActiveWorkspace()
	if workspace == 0 {
		t.Fatal("no workspace tab")
	}
	doc := &fileDocument{owner: state, cacheKey: "notes", name: "notes.txt"}
	state.openDocumentInMainTab(doc)
	state.openSettings()
	size := gfx.Size{Width: 1400, Height: 900}
	cases := []struct {
		name     string
		activate func() bool
		match    func(barTab) bool
	}{
		{"workspace", func() bool { return state.activateWorkspace(workspace) }, func(tab barTab) bool {
			return !tab.document && !tab.settings && tab.workspace.ID == workspace
		}},
		{"document", func() bool { return state.activateDocumentTab(doc.tabID) }, func(tab barTab) bool { return tab.document }},
		{"settings", state.activateSettingsTab, func(tab barTab) bool { return tab.settings }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !tc.activate() {
				t.Fatal("could not activate the tab")
			}
			var initial gfx.Canvas
			state.Paint(&initial, size)
			var tab barTab
			found := false
			for _, candidate := range state.chrome.bar.tabs {
				if tc.match(candidate) {
					tab, found = candidate, true
					break
				}
			}
			if !found {
				t.Fatal("tab not in window bar")
			}
			var content gfx.Rect
			switch {
			case tab.light.Valid():
				content = tab.light.Rect()
			case tab.title.Valid():
				content = tab.title.Rect()
			default:
				t.Fatal("tab has no content to place the pointer on")
			}
			closeHit, ok := hitByID(&initial, tab.closeID)
			contentRight, closeLeft := content.X+content.Width, closeHit.Bounds.X
			quietStart := closeLeft - tabCloseQuiet
			if !ok || quietStart <= contentRight+2 {
				t.Fatalf("need both a tooltip spacer and a quiet strip before close: content=%v close=%v", content, closeHit.Bounds)
			}
			spacerX, quietX := (contentRight+quietStart)/2, closeLeft-1
			var now time.Duration
			hover := func(x float32) gfx.ID {
				state.Pointer(gfx.PointerEvent{Kind: gfx.PointerMove, Device: gfx.PointerMouse, Target: tab.id, X: x, Y: content.Y + content.Height/2})
				for range 2 {
					now += time.Second
					var canvas gfx.Canvas
					canvas.SetClock(func() time.Duration { return now })
					canvas.SetInteraction(tab.id, gfx.ID{}, gfx.ID{}, false)
					state.Paint(&canvas, size)
				}
				return state.tooltip.Showing()
			}
			if got := hover(content.X); got != tab.id {
				t.Fatalf("tab content lost its tooltip: %v", got)
			}
			if got := hover(spacerX); got != tab.id {
				t.Errorf("tooltip did not follow the pointer into the spacer before close: %v", got)
			}
			if got := hover(quietX); !got.IsZero() {
				t.Errorf("tooltip stayed visible in the quiet strip before close: %v", got)
			}
			if got := hover(spacerX); got != tab.id {
				t.Error("moving back out of the quiet strip did not restore the tooltip")
			}
			// Crossing into the quiet strip repaints, a press there keeps the
			// tooltip hidden, and leaving the window clears the state.
			event := func(kind gfx.PointerEventKind, x float32) gfx.PointerEvent {
				return gfx.PointerEvent{Kind: kind, Device: gfx.PointerMouse, Target: tab.id, X: x, Y: content.Y + content.Height/2}
			}
			state.trackTabHover(event(gfx.PointerMove, quietX))
			if state.chrome.bar.tooltipQuietTab != tab.id {
				t.Fatalf("quiet state = %v, want %v", state.chrome.bar.tooltipQuietTab, tab.id)
			}
			if !state.trackTabHover(event(gfx.PointerMove, spacerX)) || state.chrome.bar.tooltipQuietTab != (gfx.ID{}) {
				t.Error("leaving the quiet strip did not request a repaint and clear the state")
			}
			if !state.trackTabHover(event(gfx.PointerMove, quietX)) || state.chrome.bar.tooltipQuietTab != tab.id {
				t.Error("entering the quiet strip did not request a repaint")
			}
			if state.trackTabHover(event(gfx.PointerMove, quietX)) {
				t.Error("staying in the quiet strip requested a repaint")
			}
			state.trackTabHover(event(gfx.PointerDown, quietX))
			if state.chrome.bar.tooltipQuietTab != tab.id {
				t.Error("a press in the quiet strip restored the tooltip")
			}
			if !state.trackTabHover(event(gfx.PointerExit, quietX)) || !state.chrome.bar.tooltipQuietTab.IsZero() {
				t.Errorf("pointer exit did not clear the quiet strip: %v", state.chrome.bar.tooltipQuietTab)
			}
		})
	}
}

// Through the real pointer event pass, the hit a window tab paints keeps its
// tooltip hint on the spacer before the close button, and drops it in the
// quiet strip next to Close.
func TestTabGapStillShowsTooltipHint(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.setHorizontalTabWidthMode(tabWidthUniform)
	state.setHorizontalTabWidth(horizontalTabWidthMax)
	workspace := state.deck.ActiveWorkspace()
	if workspace == 0 {
		t.Fatal("no workspace tab")
	}
	session := state.tabSession(state.workspaceTabs[0])
	if session == nil {
		t.Fatal("no session in the workspace tab")
	}
	long := "a very long production database connection name"
	if err := state.deck.Rename(workspace, long); err != nil {
		t.Fatal(err)
	}
	state.applyTabRename(workspace, long)
	state.refreshWorkspaceViews()
	driver := modalEventDriverSize(t, state, 1400, 900)
	id := hitTabList.At(int(workspace))
	tab := paintedHit(t, driver, id)
	var tabState barTab
	for _, candidate := range state.chrome.bar.tabs {
		if candidate.id == id {
			tabState = candidate
			break
		}
	}
	if !tabState.spacer.Valid() || !tabState.title.Valid() {
		t.Fatal("the workspace tab has no spacer or title")
	}
	title := tabState.title.Rect()
	spacer := tabState.spacer.Rect()
	closeBox := paintedHit(t, driver, tabState.closeID).Bounds
	quietStart := closeBox.X - tabCloseQuiet
	if !strings.Contains(tab.Label, long) || quietStart <= spacer.X {
		t.Fatalf("need a spacer point before the quiet strip: label=%q spacer=%v close=%v", tab.Label, spacer, closeBox)
	}
	spacerX := (spacer.X + quietStart) / 2
	want := sessionHandle(session.ID) + ":" + long
	if detail := state.tabHoverDetail(session, ""); detail != "" {
		want += "\n" + detail
	}
	hint := func(x float32) string {
		t.Helper()
		if err := driver.Move(x, tab.Bounds.Y+tab.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := driver.Paint(); err != nil {
			t.Fatal(err)
		}
		for _, hit := range driver.Snapshot().Hits {
			if hit.ID == id && !hit.IsLabel {
				return hit.Hint
			}
		}
		t.Fatal("the tab is not painted")
		return ""
	}
	if got := hint(spacerX); got != want {
		t.Errorf("hint in the spacer before close = %q, want %q", got, want)
	}
	if got := hint(closeBox.X - 1); got != "" {
		t.Errorf("hint in the quiet strip before close = %q, want none", got)
	}
	if got := hint(title.X + 1); got != want {
		t.Errorf("hint on the label = %q, want %q", got, want)
	}
}

func TestNarrowDocumentTabKeepsTooltipOverTitle(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.setHorizontalTabWidth(horizontalTabWidthMin)
	doc := &fileDocument{owner: state, cacheKey: "notes", name: "a very long deployment checklist filename.txt"}
	state.openDocumentInMainTab(doc)
	driver := modalEventDriverSize(t, state, 1400, 900)
	id := documentTabID(doc.tabID)
	closeHit := paintedHit(t, driver, documentTabCloseID(doc.tabID))
	var title gfx.Rect
	for _, tab := range state.chrome.bar.tabs {
		if tab.id == id {
			title = tab.title.Rect()
			break
		}
	}
	x := title.X + title.Width - 1
	if title.Width <= 1 || x < closeHit.Bounds.X-tabCloseQuiet || x >= closeHit.Bounds.X {
		t.Fatalf("need a narrow tab whose title reaches the close area: title=%v close=%v", title, closeHit.Bounds)
	}
	if err := driver.Move(x, title.Y+title.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := driver.Advance(time.Second); err != nil {
		t.Fatal(err)
	}
	if got := state.tooltip.Showing(); got != id {
		t.Errorf("hovering the end of the title shows tooltip %v, want %v", got, id)
	}
}
