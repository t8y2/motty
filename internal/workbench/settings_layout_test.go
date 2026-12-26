package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"

	"motty/internal/i18n"
)

// settingsRowsUnder paints a category tall enough to hold all of it and says,
// for each row asked about, the section title painted last above it.
func settingsRowsUnder(state *State, category settingsCategory, titles, rows []string) map[string]string {
	state.selectSettingsCategory(category)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 8000})
	at := map[string]float32{}
	for _, text := range canvas.Texts() {
		if _, ok := at[text.Value]; !ok {
			at[text.Value] = text.Bounds.Y
		}
	}
	under := map[string]string{}
	for _, row := range rows {
		y, ok := at[row]
		if !ok {
			continue
		}
		best, bestY := "", float32(-1)
		for _, title := range titles {
			if ty, ok := at[title]; ok && ty < y && ty > bestY {
				best, bestY = title, ty
			}
		}
		under[row] = best
	}
	return under
}

// TestSettingsGeneralAndAppearanceAreInSections holds each row of General and
// Appearance to the section of the redesign it belongs to.
func TestSettingsGeneralAndAppearanceAreInSections(t *testing.T) {
	options := testOptions(t)
	options.SetTrayIcon = func(bool) {}
	options.StartAtLogin = &LoginStart{Enabled: func() (bool, error) { return false, nil }, Set: func(bool) error { return nil }}
	state := newTestState(t, options)
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	state.appearanceMode = appearanceCustom // the page's opacity row is the custom look's
	m := state.messages
	check := func(category settingsCategory, sections map[string][]string) {
		t.Helper()
		var titles, rows []string
		for title, of := range sections {
			titles = append(titles, title)
			rows = append(rows, of...)
		}
		under := settingsRowsUnder(state, category, titles, rows)
		for title, of := range sections {
			for _, row := range of {
				got, ok := under[row]
				if !ok {
					t.Errorf("%q is not painted", row)
					continue
				}
				if got != title {
					t.Errorf("%q is under %q, want %q", row, got, title)
				}
			}
		}
	}
	check(settingsGeneral, map[string][]string{
		m.SettingsSecLanguage:  {m.SettingsLanguage, m.SettingsInterface},
		m.SettingsSecStartExit: {m.Tools.GeneralLogin, m.Tools.GeneralTrayIcon, m.Tools.GeneralKeepWindows},
		m.SettingsSecNotify:    {m.SettingsOutputAlerts, m.SettingsToastPosition},
		m.SettingsSecWorkspace: {m.SettingsWorkspaceMaxPanes},
		m.SettingsSecToolbars:  {m.Toolbars.Window, m.SettingsToolbarPosition, m.SettingsSidebar},
	})
	check(settingsAppearance, map[string][]string{
		m.SettingsSecTheme:  {m.SettingsAppearanceFollowTerminal, m.SettingsAnimations},
		m.SettingsSecShape:  {m.SettingsCorners, m.SettingsIconColor},
		m.SettingsSecText:   {m.SettingsTextSize},
		m.SettingsSecWindow: {m.Themes.InterfaceBackgroundOpacity},
		m.SettingsSecTabs:   {m.SettingsTabOrientation, m.SettingsTabHover},
	})
}

// TestSettingsRowsThatMovedPageAreResetByTheirNewPage restores each page's
// defaults: the tab hover delay goes back with Appearance, where it now is,
// and the notice position with General.
func TestSettingsRowsThatMovedPageAreResetByTheirNewPage(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	pristineHover, pristineToast := state.tabHoverDelayMS, state.toastPlacement
	for _, delay := range settingsTabHoverDelayChoices {
		if delay != pristineHover {
			state.tabHoverDelayMS = delay
		}
	}
	changedHover := state.tabHoverDelayMS
	state.toastPlacement = settingsToastPlacementChoices[len(settingsToastPlacementChoices)-1]
	if state.toastPlacement == pristineToast {
		state.toastPlacement = settingsToastPlacementChoices[0]
	}
	state.restoreSettingsDefaults(settingsGeneral, settingsTabNone)
	if state.toastPlacement != pristineToast || state.tabHoverDelayMS != changedHover {
		t.Fatalf("General's defaults: toast %v (want %v), hover %v (want kept)", state.toastPlacement, pristineToast, state.tabHoverDelayMS)
	}
	state.restoreSettingsDefaults(settingsAppearance, settingsTabNone)
	if state.tabHoverDelayMS != pristineHover {
		t.Fatalf("Appearance's defaults left the hover delay at %v", state.tabHoverDelayMS)
	}
}

// TestSettingsSearchFindsTheSectionsOfGeneralAndAppearance types each section
// title and opens it: the page rings the section.
func TestSettingsSearchFindsTheSectionsOfGeneralAndAppearance(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	m := state.messages
	size := gfx.Size{Width: 1280, Height: 800}
	for _, title := range []string{m.SettingsSecLanguage, m.SettingsSecStartExit, m.SettingsSecToolbars, m.SettingsSecShape, m.SettingsSecTabs} {
		anchor := title
		if title == m.SettingsSecTabs {
			anchor = settingsAppearanceTabsAnchor
		}
		state.clearSettingsSearch()
		var canvas gfx.Canvas
		state.Paint(&canvas, size)
		typeInto(state, hitSettingsSearch, title)
		canvas.Reset()
		state.Paint(&canvas, size)
		found := -1
		for index := range state.settings.count {
			if state.settings.results[index].anchor == anchor {
				found = index
			}
		}
		if found < 0 {
			t.Fatalf("%q is not found", title)
		}
		state.settings.selected = found
		state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitSettingsSearch})
		for range 3 {
			canvas.Reset()
			state.Paint(&canvas, size)
		}
		if !state.settings.declared.located {
			t.Fatalf("%q is not ringed", title)
		}
	}
}

func TestSettingsSearchTechnicalTerms(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	m := state.messages
	for _, tc := range []struct{ term, anchor string }{
		{"HTTP_PROXY", m.SettingsNetworkProxy},
		{"known_hosts", m.Tools.SyncScopeKnownHosts},
		{"relay", m.SettingsSixelCompatMode},
	} {
		state.clearSettingsSearch()
		var canvas gfx.Canvas
		size := gfx.Size{Width: 1280, Height: 800}
		state.Paint(&canvas, size)
		typeInto(state, hitSettingsSearch, tc.term)
		canvas.Reset()
		state.Paint(&canvas, size)
		found := false
		for i := range state.settings.count {
			if state.settings.results[i].anchor == tc.anchor {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("search %q did not find %q", tc.term, tc.anchor)
		}
	}
}

func TestSettingsCompletionNavigationKeycaps(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsShortcuts)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1050, Height: 12000})
	texts := demoTexts(&canvas)
	for _, key := range []string{"↑", "↓", "PgUp", "PgDn", "Home", "End", "Alt+→", "Ctrl+→", "Shift+Tab", "Enter", "Esc"} {
		if !contains(texts, key) {
			t.Errorf("missing completion keycap %q", key)
		}
	}
}

// TestSettingsSearchListsEachAppearanceRowOnce searches the Theme row, whose
// section shares its name, and the custom look's rows: each is found once.
func TestSettingsSearchListsEachAppearanceRowOnce(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	state.appearanceMode = appearanceCustom
	m := state.messages
	size := gfx.Size{Width: 1280, Height: 800}
	for _, name := range []string{m.SettingsAppearance, m.Themes.InterfaceColors, m.Themes.InterfaceBackgroundOpacity} {
		state.clearSettingsSearch()
		var canvas gfx.Canvas
		state.Paint(&canvas, size)
		typeInto(state, hitSettingsSearch, name)
		canvas.Reset()
		state.Paint(&canvas, size)
		count := 0
		for index := range state.settings.count {
			if entry := state.settings.results[index]; entry.anchor == name && entry.category == settingsAppearance {
				count++
			}
		}
		if count != 1 {
			t.Fatalf("%q is found %d times, want once", name, count)
		}
	}
}

// TestSettingsSearchOpensTheTabsSectionNotTheTabColor shows the custom look's
// advanced colors, whose tab color row shares the section's name, and opens
// the Tabs section from the search: the ring is on the section.
func TestSettingsSearchOpensTheTabsSectionNotTheTabColor(t *testing.T) {
	for _, language := range []i18n.Language{i18n.Chinese, i18n.TraditionalChinese, i18n.English} {
		state := newTestState(t, testOptions(t))
		state.setLanguage(language)
		state.Click(hitSettings)
		state.appearanceMode = appearanceCustom
		state.applicationThemeUI.advanced = true
		state.selectSettingsCategory(settingsAppearance)
		size := gfx.Size{Width: 960, Height: 620}
		var canvas gfx.Canvas
		state.Paint(&canvas, size)
		typeInto(state, hitSettingsSearch, state.messages.SettingsSecTabs)
		canvas.Reset()
		state.Paint(&canvas, size)
		found := -1
		for index := range state.settings.count {
			if state.settings.results[index].anchor == settingsAppearanceTabsAnchor {
				found = index
			}
		}
		if found < 0 {
			t.Fatalf("%v: the Tabs section is not found", language)
		}
		state.settings.selected = found
		state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitSettingsSearch})
		for range 3 {
			canvas.Reset()
			state.Paint(&canvas, size)
		}
		page := &state.settings.declared
		if !page.located {
			t.Fatalf("%v: the Tabs section is not ringed", language)
		}
		orientation := false
		row := page.locateBox.Rect()
		for _, text := range canvas.Texts() {
			if text.Value == state.messages.SettingsTabOrientation && text.Bounds.Y >= row.Y && text.Bounds.Y < row.Bottom() {
				orientation = true
			}
		}
		if !orientation {
			t.Fatalf("%v: the ring %v is not around the Tabs section", language, row)
		}
	}
}

func TestSettingsResetFollowsFileAndToolbarRows(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	rename, confirm, position := state.sftpRenameOnClick, state.rdpConfirmFiles, state.terminalToolbarPosition
	state.sftpRenameOnClick, state.rdpConfirmFiles = !rename, !confirm
	state.terminalToolbarPosition = terminalToolbarLeft
	if position == terminalToolbarLeft {
		state.terminalToolbarPosition = terminalToolbarRight
	}
	state.restoreSettingsDefaults(settingsAppearance, settingsTabNone)
	if state.terminalToolbarPosition == position {
		t.Fatal("Appearance reset the toolbar position")
	}
	state.restoreSettingsDefaults(settingsGeneral, settingsTabNone)
	if state.terminalToolbarPosition != position || state.sftpRenameOnClick == rename || state.rdpConfirmFiles == confirm {
		t.Fatal("General should reset the toolbar position and leave file preferences alone")
	}
	state.restoreSettingsDefaults(settingsFiles, settingsTabNone)
	if state.sftpRenameOnClick != rename || state.rdpConfirmFiles != confirm {
		t.Fatal("Files did not restore rename and RDP confirmation")
	}
}

func TestSettingsSSHUsernamePlaceholderFollowsPrompt(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.Chinese)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsConnection)
	var canvas gfx.Canvas
	for range 2 {
		demoPaint(state, &canvas, gfx.Size{Width: 1280, Height: 900})
		want, other := defaultSSHHostUser, state.messages.FieldUserAskedOnConnect
		if state.sshPromptUsername {
			want, other = other, want
		}
		texts := demoTexts(&canvas)
		if !contains(texts, want) || contains(texts, other) {
			t.Fatalf("empty username should show only %q", want)
		}
		state.Click(hitSettingsSSHPromptUsername)
	}
}
