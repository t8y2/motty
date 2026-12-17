package workbench

import (
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/i18n"
)

func TestSettingsSheetsOpenOverThePageAndGoBack(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsGeneral)
	size := gfx.Size{Width: 1280, Height: 800}
	paint := func() *gfx.Canvas {
		var canvas gfx.Canvas
		state.Paint(&canvas, size)
		return &canvas
	}
	paint()
	state.scrollSettings(gfx.ScrollEvent{DeltaY: 300, Precise: true})
	paint()
	scrolled := state.settingsScroll
	if scrolled <= 0 {
		t.Fatal("the General page did not scroll")
	}
	for _, open := range []struct {
		name   string
		hit    gfx.ID
		toggle gfx.ID
		back   func()
	}{
		{"toolbar", hitToolbarSettingsOpen[toolbarWindow], gfx.ID{}, func() { state.Click(hitSettingsSheetBack) }},
		{"sidebar", hitSidebarSettingsOpen, hitSettingsHideAppNavigation, func() {
			windowKeyRoutes(state, gfx.KeyEvent{Key: gfx.KeyEscape})
		}},
	} {
		state.Click(open.hit)
		if state.modal != modalNone || !state.settingsSheetShown() {
			t.Fatalf("%s: opened modal %v, sheet %v", open.name, state.modal, state.settings.sheet)
		}
		canvas := paint()
		if _, ok := hitByID(canvas, hitSettingsSheetBack); !ok {
			t.Fatalf("%s: the sheet has no Back", open.name)
		}
		// The category list stays beside the sheet.
		if _, ok := hitByID(canvas, hitSettingsCategoryList.At(int(settingsAppearance))); !ok {
			t.Fatalf("%s: the category list is not beside the sheet", open.name)
		}
		if !open.toggle.IsZero() {
			before := state.appNavigation.hide
			state.Click(open.toggle)
			if state.appNavigation.hide == before {
				t.Fatalf("%s: the switch in the sheet did nothing", open.name)
			}
			state.Click(open.toggle)
		}
		open.back()
		paint()
		if state.settingsSheetShown() {
			t.Fatalf("%s: going back left the sheet up", open.name)
		}
		if state.settingsScroll != scrolled {
			t.Fatalf("%s: the page came back at %v, was %v", open.name, state.settingsScroll, scrolled)
		}
	}
	// Another category closes the sheet.
	state.Click(hitToolbarSettingsOpen[toolbarTerminal])
	state.Click(hitSettingsCategoryList.At(int(settingsAppearance)))
	if state.settingsSheetShown() {
		t.Fatal("choosing another category left the sheet up")
	}
}

// A toolbar's own Customize menu opens the editor in settings.
func TestToolbarCustomizeFromTheDockOpensTheSheetInSettings(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openToolbarSettings(toolbarTerminal)
	if state.activeSection != sectionSettings || state.settings.sheet != settingsSheetToolbar || state.toolbarEditor.group != toolbarTerminal {
		t.Fatalf("section %v sheet %v group %v", state.activeSection, state.settings.sheet, state.toolbarEditor.group)
	}
}

func TestSettingsSheetGoesAwayWithItsPage(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsGeneral)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1280, Height: 800})
	// Leaving settings leaves the sheet.
	state.Click(hitSidebarSettingsOpen)
	state.setActiveSection(sectionHosts)
	state.setActiveSection(sectionSettings)
	if state.settings.sheet != settingsSheetNone {
		t.Fatal("the sheet came back with settings")
	}
	// A search result on the same page is shown, not left under the sheet.
	state.Click(hitToolbarSettingsOpen[toolbarWindow])
	state.settings.results[0] = settingsEntry{category: settingsGeneral, anchor: state.messages.SettingsLanguage}
	state.settings.count = 1
	state.previewSettingsResult(0)
	if state.settings.sheet != settingsSheetNone {
		t.Fatal("a search result was left under the sheet")
	}
	// From a toolbar's menu in another category, the sheet opens over General.
	state.selectSettingsCategory(settingsAppearance)
	state.openToolbarSettings(toolbarWindow)
	if state.settingsCategory != settingsGeneral || !state.settingsSheetShown() {
		t.Fatalf("Customize opened category %d with sheet %v", state.settingsCategory, state.settings.sheet)
	}
}

// Escape goes back even from a dock zone's closed list, which keeps Escape for
// itself, and the focus returns to the button that opened the sheet.
func TestSettingsSheetEscapeFromAZoneListAndFocusReturns(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsGeneral)
	var invalidator app.Invalidator
	view, err := headless.Open(state.WindowConfig(app.Config{
		Title: "Motty", Width: 1280, Height: 800, Tree: Tree(),
		Paint: state.Paint, OnKey: state.Key, OnPointer: state.Pointer, OnScroll: state.Scroll, OnResize: state.Resize,
		Invalidator: &invalidator,
	}), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { view.Close() })
	settle := func() {
		if err := view.Settle(50*time.Millisecond, time.Second); err != nil {
			t.Fatal(err)
		}
	}
	settle()
	opener := hitToolbarSettingsOpen[toolbarTerminal]
	for range 20 {
		if hit, ok := hitByIDSnapshot(view.Snapshot().Hits, opener); ok && !hit.Offscreen {
			break
		}
		if err := view.Driver().Scroll(gfx.ScrollEvent{X: 900, Y: 500, DeltaY: 300, Precise: true}); err != nil {
			t.Fatal(err)
		}
		settle()
	}
	hit, ok := hitByIDSnapshot(view.Snapshot().Hits, opener)
	if !ok {
		t.Fatal("no terminal toolbar row")
	}
	if err := view.Driver().Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	settle()
	if !state.settingsSheetShown() {
		t.Fatal("the row did not open the sheet")
	}
	if focused := view.Snapshot().Focused; focused != hitSettingsSheetBack {
		t.Fatalf("the sheet opened with the focus on %v, want Back", focused)
	}
	// Focus a dock zone's list, closed, then Escape.
	var zone gfx.ID
	for _, h := range view.Snapshot().Hits {
		if h.Role == gfx.RoleCombobox && !h.Offscreen {
			zone = h.ID
			break
		}
	}
	if zone.IsZero() {
		t.Fatal("no dock zone list in the sheet")
	}
	for range 30 {
		if view.Snapshot().Focused == zone {
			break
		}
		if err := view.Driver().Key(gfx.KeyTab, 0); err != nil {
			t.Fatal(err)
		}
		settle()
	}
	if view.Snapshot().Focused != zone {
		t.Fatal("Tab did not reach the zone list")
	}
	if err := view.Driver().Key(gfx.KeyEscape, 0); err != nil {
		t.Fatal(err)
	}
	settle()
	if state.settingsSheetShown() {
		t.Fatal("Escape on a zone list left the sheet up")
	}
	if focused := view.Snapshot().Focused; focused != opener {
		t.Fatalf("back on the page the focus is on %v, want the row's button", focused)
	}
}
