package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/i18n"
)

// pictureRows are the settings whose options are cards: the row, the option to
// pick and what picking it must have changed.
func pictureRows(state *State) []struct {
	category settingsCategory
	row      string
	from, to string
	applied  func() bool
} {
	m := state.messages
	return []struct {
		category settingsCategory
		row      string
		from, to string
		applied  func() bool
	}{
		{settingsAppearance, m.SettingsAppearance, m.SettingsAppearanceDark, m.SettingsAppearanceLight,
			func() bool { return state.appearanceMode == appearancePinnedLight }},
		{settingsAppearance, m.SettingsTabOrientation, m.SettingsTabsHorizontal, m.SettingsTabsVertical,
			func() bool { return state.tabOrientation == tabsVertical }},
		{settingsAppearance, m.SettingsToolbarPosition, m.SettingsToolbarPositionRight, m.SettingsToolbarPositionLeft,
			func() bool { return state.terminalToolbarPosition == terminalToolbarLeft }},
		{settingsAppearance, m.SettingsIconColor, state.iconColorLabel(iconMint), state.iconColorLabel(iconBlue),
			func() bool { return state.iconColor == iconBlue }},
		{settingsTerminal, m.Tools.GutterRow, m.Tools.GutterOff, m.Tools.GutterNumbers,
			func() bool { return state.terminalGutter == gutterNumbers }},
		{settingsTerminal, m.Tools.CursorShapeRow, m.Tools.CursorShapeBlock, m.Tools.CursorShapeBar,
			func() bool { return state.terminalCursorStyle == cursorBar }},
		{settingsTerminal, m.Tools.IntenseRow, m.Tools.IntenseBoth, m.Tools.IntenseBright,
			func() bool { return state.terminalIntense == intenseBright && state.termPal.intense == intenseBright }},
		{settingsFiles, m.Tools.FilesPathStyle, state.settingsPathLabel(false), state.settingsPathLabel(true),
			func() bool { return state.sftpPathInput }},
	}
}

func TestSettingsPictureRowsChooseByClick(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	for _, row := range pictureRows(state) {
		state.selectSettingsCategory(row.category)
		if hit := settingsChoiceHitInRow(t, state, row.row, row.from); !hit.Checked {
			t.Fatalf("%q: %q is not the chosen card at the start", row.row, row.from)
		}
		clickSettingsChoiceInRow(t, state, row.row, row.to)
		if !row.applied() {
			t.Fatalf("%q: clicking %q did not apply it", row.row, row.to)
		}
		if hit := settingsChoiceHitInRow(t, state, row.row, row.to); !hit.Checked {
			t.Fatalf("%q: %q is not shown chosen after the click", row.row, row.to)
		}
	}
}

func TestSettingsPictureRowsChooseByArrowKeys(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	size := gfx.Size{Width: 1400, Height: settingsTestPageHeight}
	for _, row := range pictureRows(state) {
		state.selectSettingsCategory(row.category)
		var canvas gfx.Canvas
		state.Paint(&canvas, size)
		from, ok := settingsChoiceInRow(&canvas, row.row, row.from)
		if !ok {
			t.Fatalf("%q: no card %q", row.row, row.from)
		}
		to, ok := settingsChoiceInRow(&canvas, row.row, row.to)
		if !ok {
			t.Fatalf("%q: no card %q", row.row, row.to)
		}
		// The group is one stop of Tab, on the chosen card.
		if from.SkipTab || !to.SkipTab {
			t.Fatalf("%q: Tab stops on the chosen card %v and on the next %v", row.row, !from.SkipTab, !to.SkipTab)
		}
		// The arrow moves the focus to the next card and chooses it, as a radio
		// group does.
		result := windowKeyRoutes(state, gfx.KeyEvent{Target: from.ID, Key: gfx.KeyRight})
		if !result.Handled || result.Focus != to.ID || result.Activate != to.ID {
			t.Fatalf("%q: Right from %q gave %+v, want the focus and the choice on %v", row.row, row.from, result, to.ID)
		}
		canvas.Reset()
		canvas.BeginEventPass(result.Activate, gfx.ClickInfo{})
		state.Paint(&canvas, size)
		canvas.EndEventPass()
		if !row.applied() {
			t.Fatalf("%q: moving the focus to %q did not choose it", row.row, row.to)
		}
	}
}

// A search result for a picture row opens its page with the row's cards in
// view.
func TestSettingsSearchShowsThePictureRows(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	size := gfx.Size{Width: 1280, Height: 800}
	paint := func() *gfx.Canvas {
		var canvas gfx.Canvas
		state.Paint(&canvas, size)
		return &canvas
	}
	for _, row := range pictureRows(state) {
		state.selectSettingsCategory(settingsGeneral)
		paint()
		typeInto(state, hitSettingsSearch, row.row)
		paint()
		index := -1
		for i := 0; i < state.settings.count; i++ {
			if state.settings.results[i].anchor == row.row {
				index = i
				break
			}
		}
		if index < 0 {
			t.Fatalf("searching %q found no row", row.row)
		}
		state.previewSettingsResult(index)
		for range 3 {
			paint()
		}
		if state.settingsCategory != row.category {
			t.Fatalf("%q opened category %d", row.row, state.settingsCategory)
		}
		card, ok := settingsChoiceInRow(paint(), row.row, row.from)
		view := state.settings.declared.scroll.Rect()
		if !ok || card.Bounds.Y < view.Y || card.Bounds.Y+card.Bounds.Height > view.Y+view.Height {
			t.Fatalf("%q: the card %q at %+v is not in view %+v", row.row, row.from, card.Bounds, view)
		}
		state.clearSettingsSearch()
	}
}

func TestSettingsPictureRowsKeys(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: settingsTestPageHeight})
	first := hitSettingsPictureGutter.At(0)
	if result := windowKeyRoutes(state, gfx.KeyEvent{Target: first, Key: gfx.KeyRight, Modifiers: gfx.ModifierShift}); result.Activate == hitSettingsPictureGutter.At(1) {
		t.Fatal("Shift+Right chose the next card")
	}
	result := windowKeyRoutes(state, gfx.KeyEvent{Target: first, Key: gfx.KeyEnd})
	if !result.Handled || result.Activate != hitSettingsPictureGutter.At(len(settingsGutterChoices)-1) {
		t.Fatalf("End gave %+v, want the last card", result)
	}
	result = windowKeyRoutes(state, gfx.KeyEvent{Target: result.Activate, Key: gfx.KeyHome})
	if !result.Handled || result.Activate != first {
		t.Fatalf("Home gave %+v, want the first card", result)
	}
}

// settingsTestPageHeight is tall enough for the longest settings page with
// every platform's rows: the Terminal page on Linux.
const settingsTestPageHeight = 10000

// In a window of ordinary height the chosen card of a row below the view is
// still a stop of the keyboard, which brings it into view when Tab reaches it.
func TestSettingsPictureCardBelowTheViewIsATabStop(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1280, Height: 800})
	card, ok := hitByID(&canvas, hitSettingsPictureGutter.At(0))
	if !ok || card.SkipTab {
		t.Fatalf("the chosen gutter card below the view is no Tab stop: found %v, %+v", ok, card)
	}
}
