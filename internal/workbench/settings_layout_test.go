package workbench

import (
	"math"
	"testing"

	"github.com/vivaui/viva/components"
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
		m.SettingsSecWorkspace: {m.SettingsWorkspaceMaxPanes, m.SettingsSearchMode},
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

// A wider window gives space to the description, not to empty space on
// either side of each option. Both controls end at the same right edge.
func TestSettingsChoicesFitTheirLabels(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsAppearance)
	for _, lang := range []i18n.Language{i18n.Chinese, i18n.English, i18n.Russian} {
		state.setLanguage(lang)
		m := state.messages
		for _, width := range []float32{1040, 1600} {
			var canvas gfx.Canvas
			state.Paint(&canvas, gfx.Size{Width: width, Height: settingsTestPageHeight})
			right := float32(0)
			for _, row := range []struct {
				name   string
				labels []string
			}{
				{m.SettingsCorners, []string{m.SettingsCornersRounded, m.SettingsCornersSquare}},
				{m.SettingsLogoSize, []string{m.SettingsLogoSizeSmall, m.SettingsLogoSizeStandard, m.SettingsLogoSizeLarge}},
			} {
				var options []components.SegmentOption
				for _, label := range row.labels {
					options = append(options, components.SegmentOption{Label: label})
				}
				want := max(60, components.SegmentedControlWidth(&canvas, state.Theme().WithFontSize(metrics.FontSizeM-2), options)/float32(len(options)))
				for i, label := range row.labels {
					hit, ok := settingsChoiceInRow(&canvas, row.name, label)
					if !ok || math.Abs(float64(hit.Bounds.Width-want)) > 0.01 {
						t.Fatalf("%s at %g: %q / %q width %g, want %g", lang, width, row.name, label, hit.Bounds.Width, want)
					}
					if i == len(row.labels)-1 {
						end := hit.Bounds.X + hit.Bounds.Width
						if right != 0 && math.Abs(float64(end-right)) > 0.01 {
							t.Fatalf("%s at %g: right edges %g and %g", lang, width, right, end)
						}
						right = end
					}
				}
			}
		}
	}
}

// A translation may fit the row but not one of three equal segments. The
// narrow presentation must preserve keyboard activation and the saved value.
func TestSettingsChoiceReflowsAndKeepsSelection(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsAppearance)
	state.messages.SettingsLogoSizeStandard = "Standard logo size"
	m := state.messages
	var canvas gfx.Canvas
	size := gfx.Size{Width: 760, Height: settingsTestPageHeight}
	paint := func() {
		canvas.Reset()
		canvas.SetMeasurer(func(text string, size, weight float32) float32 { return float32(len([]rune(text))) * size / 2 })
		state.Paint(&canvas, size)
	}
	find := func(label string) gfx.Hit {
		t.Helper()
		hit, ok := settingsChoiceInRow(&canvas, m.SettingsLogoSize, label)
		if !ok {
			t.Fatalf("missing %q", label)
		}
		return hit
	}
	paint()
	standard, large := find(m.SettingsLogoSizeStandard), find(m.SettingsLogoSizeLarge)
	if !standard.Checked || standard.SkipTab || !large.SkipTab || standard.Bounds.Bottom() > large.Bounds.Y {
		t.Fatalf("expected vertical choices with Tab on Standard: %v %v", standard, large)
	}
	result := windowKeyRoutes(state, gfx.KeyEvent{Target: standard.ID, Key: gfx.KeyDown})
	if !result.Handled || result.Focus != large.ID || result.Activate != large.ID {
		t.Fatalf("Down: %+v", result)
	}
	canvas.Reset()
	canvas.BeginEventPass(result.Activate, gfx.ClickInfo{})
	state.Paint(&canvas, size)
	canvas.EndEventPass()
	size.Width = 1600
	paint()
	standard, large = find(m.SettingsLogoSizeStandard), find(m.SettingsLogoSizeLarge)
	if !large.Checked || standard.Bounds.Y != large.Bounds.Y || state.logoSize != logoSizeLarge {
		t.Fatalf("wide choices lost selection: %v %v", standard, large)
	}
}

func TestSettingsAppearancePreviewsAndSwatches(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.uiFont.supported = true
	state.setLanguage(i18n.Chinese)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsAppearance)
	var canvas gfx.Canvas
	hit := func(id gfx.ID) gfx.Hit {
		t.Helper()
		h, ok := hitByID(&canvas, id)
		if !ok || h.Offscreen {
			t.Fatalf("missing visible control %v", id)
		}
		return h
	}
	for _, width := range []float32{1280, 760} {
		canvas.Reset()
		state.Paint(&canvas, gfx.Size{Width: width, Height: 1250})
		first := hit(hitSettingsPictureAppearance.At(0))
		for i := range settingsAppearanceChoices {
			h := hit(hitSettingsPictureAppearance.At(i))
			if h.Bounds.Width != first.Bounds.Width || h.Bounds.Width < 100 || h.Role != gfx.RoleRadio || (h.Bounds.Y == first.Bounds.Y) != (width == 1280 || i < 2) {
				t.Fatalf("at %g preview %d: %+v", width, i, h.Bounds)
			}
		}
		color := hit(hitSettingsPictureIcon.At(0))
		for i, option := range settingsIconColorChoices {
			h := hit(hitSettingsPictureIcon.At(i))
			if h.Bounds.Y != color.Bounds.Y || math.Abs(float64(h.Bounds.Width-h.Bounds.Height)) > 0.01 || h.Hint != state.iconColorLabel(option) || h.Checked != (option == state.iconColor) {
				t.Fatalf("at %g swatch %d: %+v", width, i, h)
			}
		}
		font := hit(hitInterfaceFontChoose)
		if font.Label != state.messages.SettingsInterfaceFont+" "+state.interfaceFontInEffect() {
			t.Fatalf("font name missing from picker: %q", font.Label)
		}
		animation := hit(hitSettingsAnimationsOff)
		if animation.Checked == state.animationsOff || animation.Label != state.messages.SettingsAnimations {
			t.Fatal("animation switch must reflect enabled state")
		}
		state.Click(hitSettingsAnimationsOff)
	}
}

func TestSettingsIconColorSwatchCentered(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.Chinese)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsAppearance)
	selectedID := hitSettingsPictureIcon.At(0)
	dotColor := pictureRGB(iconSwatch[iconMint])
	// Measure the painted triangles whose color matches ink inside box.
	triBounds := func(tris []gfx.Triangle, ink gfx.Color, box gfx.Rect) (gfx.Rect, bool) {
		var minX, minY, maxX, maxY float32
		found := false
		for _, tri := range tris {
			if tri.Color != ink {
				continue
			}
			for _, p := range tri.Points {
				if p.X < box.X || p.X > box.X+box.Width || p.Y < box.Y || p.Y > box.Y+box.Height {
					continue
				}
				if !found {
					minX, maxX, minY, maxY = p.X, p.X, p.Y, p.Y
					found = true
					continue
				}
				minX, maxX = min(minX, p.X), max(maxX, p.X)
				minY, maxY = min(minY, p.Y), max(maxY, p.Y)
			}
		}
		if !found {
			return gfx.Rect{}, false
		}
		return gfx.Rect{X: minX, Y: minY, Width: maxX - minX, Height: maxY - minY}, true
	}
	for _, scale := range []float32{1, 1.25, 1.5, 1.75, 2} {
		var canvas gfx.Canvas
		canvas.SetPixelScale(scale)
		canvas.SetInteraction(gfx.ID{}, gfx.ID{}, selectedID, true)
		state.Paint(&canvas, gfx.Size{Width: 1280, Height: 1250})
		h, ok := hitByID(&canvas, selectedID)
		if !ok {
			t.Fatalf("scale %g: missing selected swatch", scale)
		}
		target := h.Bounds
		if math.Abs(float64(target.Width-target.Height)) > 0.01 {
			t.Fatalf("scale %g: target %+v is not square", scale, target)
		}
		var dot gfx.Rectangle
		foundDot := false
		for _, r := range canvas.Rectangles() {
			if r.Color == dotColor && r.Bounds.X >= target.X && r.Bounds.Y >= target.Y && r.Bounds.Bottom() <= target.Bottom() && r.Bounds.X+r.Bounds.Width <= target.X+target.Width {
				dot = r
				foundDot = true
			}
		}
		if !foundDot {
			t.Fatalf("scale %g: missing dot rectangle inside %+v", scale, target)
		}
		if dot.Radius*2 != 22 {
			t.Fatalf("scale %g: dot radius %g does not match half of 22", scale, dot.Radius)
		}
		searchRing := gfx.Rect{X: target.X - 1, Y: target.Y - 1, Width: target.Width + 2, Height: target.Height + 2}
		ring, ok := triBounds(canvas.Triangles(), state.pal.accent, searchRing)
		if !ok {
			t.Fatalf("scale %g: missing selection ring triangles", scale)
		}
		// Ring draws 1 logical px outside outline; compute its inner gaps around dot in device pixels.
		bw := canvas.BorderWidth(1)
		gapL := (dot.Bounds.X - (ring.X + bw)) * scale
		gapR := ((ring.X + ring.Width - bw) - (dot.Bounds.X + dot.Bounds.Width)) * scale
		gapT := (dot.Bounds.Y - (ring.Y + bw)) * scale
		gapB := ((ring.Y + ring.Height - bw) - (dot.Bounds.Y + dot.Bounds.Height)) * scale
		if math.Abs(float64(gapL-gapR)) > 0.05 || math.Abs(float64(gapT-gapB)) > 0.05 || math.Abs(float64(gapL-gapT)) > 0.05 {
			t.Fatalf("scale %g: dot/ring gaps (L=%g R=%g T=%g B=%g) px are asymmetric (ring=%+v dot=%+v bw=%g)",
				scale, gapL, gapR, gapT, gapB, ring, dot.Bounds, bw)
		}
		if scale == 1 || scale == 2 {
			searchFocus := gfx.Rect{X: target.X - 4, Y: target.Y - 4, Width: target.Width + 8, Height: target.Height + 8}
			focus, ok := triBounds(canvas.Triangles(), state.pal.focus, searchFocus)
			if !ok {
				t.Fatalf("scale %g: missing focus ring triangles", scale)
			}
			fbw := canvas.BorderWidth(2)
			fgL := (ring.X - (focus.X + fbw)) * scale
			fgR := ((focus.X + focus.Width - fbw) - (ring.X + ring.Width)) * scale
			fgT := (ring.Y - (focus.Y + fbw)) * scale
			fgB := ((focus.Y + focus.Height - fbw) - (ring.Y + ring.Height)) * scale
			if math.Abs(float64(fgL-fgR)) > 0.05 || math.Abs(float64(fgT-fgB)) > 0.05 || math.Abs(float64(fgL-fgT)) > 0.05 {
				t.Fatalf("scale %g: ring/focus gaps (L=%g R=%g T=%g B=%g) px are asymmetric (focus=%+v ring=%+v fbw=%g)",
					scale, fgL, fgR, fgT, fgB, focus, ring, fbw)
			}
		}
		check, ok := triBounds(canvas.Triangles(), pictureLight, dot.Bounds)
		if !ok {
			t.Fatalf("scale %g: missing checkmark triangles inside %+v", scale, dot.Bounds)
		}
		chkCenterX := (check.X + check.Width/2) - (dot.Bounds.X + dot.Bounds.Width/2)
		if math.Abs(float64(chkCenterX*scale)) > 0.05 {
			t.Fatalf("scale %g: checkmark X center off by %g px (check=%+v dot=%+v)", scale, chkCenterX*scale, check, dot.Bounds)
		}
		t.Logf("scale=%g target=%+v dot=%+v gaps=(%.2f,%.2f,%.2f,%.2f)px chkDX=%.2fpx", scale, target, dot.Bounds, gapL, gapR, gapT, gapB, chkCenterX*scale)
	}
}

func TestSettingsSidebarRespectsCustomOrder(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	for _, custom := range []bool{false, true} {
		if custom {
			state.setNavOrder([]string{"notes", "hosts", "keychain"})
		}
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1280, Height: 900})
		var top, previous float32
		for i, item := range state.navPages() {
			h, ok := hitByID(&canvas, item.id)
			if !ok {
				t.Fatalf("page %d is missing", i)
			}
			if i == 0 {
				top = h.Bounds.Y
			} else {
				expected := navigationItemHeight + navigationItemGap
				if h.Bounds.Y-previous != expected {
					t.Fatalf("custom %v, row %d: step %g, want %g", custom, i, h.Bounds.Y-previous, expected)
				}
			}
			previous = h.Bounds.Y
		}
		if previous-top+navigationItemHeight+navigationItemGap+verticalTabsHeader != state.navigationLead() {
			t.Fatal("keyboard scroll offset does not match page rows")
		}
	}
}

func TestTitlebarDividerSpansNavigationOnlyInSettings(t *testing.T) {
	state := newTestState(t, testOptions(t))
	for _, width := range []float32{940, 1280} {
		for _, page := range []gfx.ID{hitHosts, hitWorkspaces, hitSettings, hitHosts} {
			state.Click(page)
			var canvas gfx.Canvas
			state.Paint(&canvas, gfx.Size{Width: width, Height: 800})
			found := false
			for _, r := range canvas.Rectangles() {
				if r.Bounds.Y == windowBarHeight && r.Bounds.Height == 1 && r.Bounds.X == 0 && r.Color == state.pal.line {
					found = true
					if r.Bounds.Width != width {
						t.Errorf("page %v: partial titlebar divider at %+v", page, r.Bounds)
					}
				}
			}
			if found != (page == hitSettings) {
				t.Errorf("page %v at width %g: titlebar divider over navigation = %v", page, width, found)
			}
			if got := state.chrome.workspaceSlot.Rect().Y; got != windowBarHeight {
				t.Errorf("page %v: divider moved workspace to %v", page, got)
			}
		}
	}
}
