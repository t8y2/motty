package workbench

import (
	"context"
	"errors"
	"fmt"
	"math"
	"testing"
	"time"

	"motty/internal/i18n"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/text"
)

func TestSettingsOnlyOpenAIStoreForAssistantAndMCP(t *testing.T) {
	for _, category := range []settingsCategory{settingsAssistant, settingsMCP} {
		state := newTestState(t, freshOptions(t))
		state.openSettings()
		state.selectSettingsCategory(settingsBackup)
		state.setActiveSection(sectionHosts)
		state.openSettings()
		if state.ai.storeTried {
			t.Fatal("opening general or backup settings opened the assistant database")
		}
		state.selectSettingsCategory(category)
		if state.ai.store == nil {
			t.Fatalf("category %d did not load the assistant database: %v", category, state.ai.storeErr)
		}
	}
}

func TestSettingsSSHSavePasswordDefaultPersistsAndResets(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	if state.sshSavePasswordByDefault {
		t.Fatal("existing profiles must opt in")
	}
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsConnection)
	state.Click(hitSettingsSSHSavePasswordByDefault)
	reopened := newTestState(t, options)
	if !reopened.sshSavePasswordByDefault {
		t.Fatal("the preference was not saved")
	}
	reopened.restoreSettingsDefaults(settingsConnection, settingsTabNone)
	if reopened.sshSavePasswordByDefault {
		t.Fatal("restoring connection defaults left the preference enabled")
	}
}

// settingsChoiceIn finds a page Choice's segment by its label: the rows of the
// General page are Choices now, and their identities are the page's, not the
// tree's. The choice declared last wins, which is the one painted over another.
func settingsChoiceIn(canvas *gfx.Canvas, label string) (gfx.Hit, bool) {
	return settingsChoiceInHits(canvas.Hits(), label, true)
}

// settingsChoiceFirstIn is settingsChoiceIn for the first of several choices that
// offer the same words: the MCP page's HTTP and stdio access levels both say
// "Allow all", and the HTTP one is painted first.
func settingsChoiceFirstIn(canvas *gfx.Canvas, label string) (gfx.Hit, bool) {
	return settingsChoiceInHits(canvas.Hits(), label, false)
}

// settingsChoiceInHits finds a page Choice's segment, or a tab of a Tabs strip,
// by its label in a hit list, the last one when last is set.
func settingsChoiceInHits(hits []gfx.Hit, label string, last bool) (gfx.Hit, bool) {
	offers := func(hit gfx.Hit) bool {
		return hit.Label == label && (hit.Role == gfx.RoleRadio || hit.Role == gfx.RoleTab)
	}
	if last {
		for i := len(hits) - 1; i >= 0; i-- {
			if hit := hits[i]; offers(hit) {
				return hit, true
			}
		}
		return gfx.Hit{}, false
	}
	for _, hit := range hits {
		if offers(hit) {
			return hit, true
		}
	}
	return gfx.Hit{}, false
}

// settingsChoiceHit paints the settings page and finds the segment with label.
func settingsChoiceHit(t testing.TB, state *State, label string) gfx.Hit {
	t.Helper()
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: settingsTestPageHeight})
	if hit, ok := settingsChoiceIn(&canvas, label); ok {
		return hit
	}
	// The choice may live on another category's page: look through them all,
	// stopping on the one that offers it.
	for category := settingsGeneral; category < settingsCategoryCount; category++ {
		state.selectSettingsCategory(category)
		canvas = gfx.Canvas{}
		state.Paint(&canvas, gfx.Size{Width: 1400, Height: settingsTestPageHeight})
		if hit, ok := settingsChoiceIn(&canvas, label); ok {
			return hit
		}
	}
	var offered []string
	for _, hit := range canvas.Hits() {
		if hit.Role == gfx.RoleRadio {
			offered = append(offered, hit.Label)
		}
	}
	t.Fatalf("no settings choice labeled %q (section %d, category %d); offered %q", label, state.activeSection, state.settingsCategory, offered)
	return gfx.Hit{}
}

// clickSettingsChoice delivers a click on a page Choice segment in the event
// pass, where the choice reads it.
func clickSettingsChoice(t testing.TB, state *State, label string) {
	t.Helper()
	clickSettingsChoiceHit(t, state, settingsChoiceHit(t, state, label))
}

// clickSettingsChoiceFirst is clickSettingsChoice for the first of several
// choices offering the same words.
func clickSettingsChoiceFirst(t testing.TB, state *State, label string) {
	t.Helper()
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: settingsTestPageHeight})
	hit, ok := settingsChoiceFirstIn(&canvas, label)
	if !ok {
		t.Fatalf("no settings choice labeled %q", label)
	}
	clickSettingsChoiceHit(t, state, hit)
}

func clickSettingsChoiceHit(t testing.TB, state *State, hit gfx.Hit) {
	t.Helper()
	var canvas gfx.Canvas
	canvas.BeginEventPass(hit.ID, gfx.ClickInfo{})
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: settingsTestPageHeight})
	canvas.EndEventPass()
}

// settingsChoiceInRow finds the segment labeled optionLabel in the Choice row
// whose setting name is rowLabel: several rows offer the same word (Normal is
// the padding, the line spacing and the cursor thickness), so a label alone can
// name more than one segment.
func settingsChoiceInRow(canvas *gfx.Canvas, rowLabel, optionLabel string) (gfx.Hit, bool) {
	rowY, found := float32(0), false
	for _, text := range canvas.Texts() {
		if text.Value == rowLabel {
			rowY, found = text.Bounds.Y+text.Bounds.Height/2, true
			break
		}
	}
	if !found {
		return gfx.Hit{}, false
	}
	var best gfx.Hit
	bestDistance, ok := float32(0), false
	for _, hit := range canvas.Hits() {
		if hit.Label != optionLabel || hit.Role != gfx.RoleRadio {
			continue
		}
		distance := hit.Bounds.Y + hit.Bounds.Height/2 - rowY
		if distance < 0 {
			distance = -distance
		}
		if !ok || distance < bestDistance {
			best, bestDistance, ok = hit, distance, true
		}
	}
	return best, ok
}

// settingsChoiceHitInRow paints the settings page and finds the segment with
// optionLabel in the row named rowLabel.
func settingsChoiceHitInRow(t testing.TB, state *State, rowLabel, optionLabel string) gfx.Hit {
	t.Helper()
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: settingsTestPageHeight})
	if hit, ok := settingsChoiceInRow(&canvas, rowLabel, optionLabel); ok {
		return hit
	}
	t.Fatalf("no settings choice labeled %q in the row %q", optionLabel, rowLabel)
	return gfx.Hit{}
}

// clickSettingsChoiceInRow delivers a click on the segment with optionLabel in
// the row named rowLabel.
func clickSettingsChoiceInRow(t testing.TB, state *State, rowLabel, optionLabel string) {
	t.Helper()
	hit := settingsChoiceHitInRow(t, state, rowLabel, optionLabel)
	var canvas gfx.Canvas
	canvas.BeginEventPass(hit.ID, gfx.ClickInfo{})
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: settingsTestPageHeight})
	canvas.EndEventPass()
}

// TestSettingsContentFillsTheWorkspaceSlot guards the one rectangle the shell
// computes twice: the slot its flex lays out and the bounds the settings are
// declared in. If they drift, the page paints outside the card it belongs to.
func TestSettingsContentFillsTheWorkspaceSlot(t *testing.T) {
	for _, size := range []gfx.Size{{Width: 1400, Height: 900}, {Width: 1000, Height: 700}, {Width: 900, Height: 520}} {
		state := newTestState(t, testOptions(t))
		state.Click(hitSettings)
		var canvas gfx.Canvas
		state.Paint(&canvas, size)
		want := state.chrome.workspaceSlot.Rect().Inset(gfx.All(workspaceBorder))
		if got := state.settingsWorkspaceBounds(gfx.Rect{Width: size.Width, Height: size.Height}); got != want {
			t.Fatalf("%v: settings content at %+v, workspace slot %+v", size, got, want)
		}
	}
}

// The category background follows the workspace at its outer corners but
// meets the divider squarely, even when the workspace is rounded.
func TestSettingsNavFollowsWorkspaceCorners(t *testing.T) {
	for _, tc := range []struct {
		name     string
		hideRail bool
		style    cornerStyle
		rounded  bool
	}{
		{"rounded", true, cornersRounded, true},
		{"square", true, cornersSquare, false},
		{"full-bleed", false, cornersRounded, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			state.appNavigation.hide = tc.hideRail
			state.Click(hitSettings)
			defer applyMetrics(state.interfaceTextSize.factor(), state.cornerStyle)
			state.cornerStyle = tc.style
			state.applyMetrics()

			const scale = 1.5
			view, err := headless.Open(state.WindowConfig(app.Config{
				Title: "Motty", Width: 1280, Height: 800, Tree: Tree(), Paint: state.Paint,
			}), nil, headless.Options{Scale: scale})
			if err != nil {
				t.Fatal(err)
			}
			defer view.Close()
			img, err := view.Image()
			if errors.Is(err, headless.ErrNoRenderer) {
				t.Skip("no offscreen renderer on this platform")
			}
			if err != nil {
				t.Fatal(err)
			}

			// Compare each end of the top and bottom edges with the flat
			// fill between them, just inside the workspace border.
			nav := state.settings.declared.navArea.Rect().Inset(gfx.All(workspaceBorder))
			for _, y := range []float32{nav.Y, nav.Y + nav.Height} {
				middle := img.RGBAAt(int((nav.X+nav.Width/2)*scale), int(y*scale))
				left := img.RGBAAt(int(nav.X*scale), int(y*scale))
				right := img.RGBAAt(int((nav.X+nav.Width)*scale), int(y*scale))
				if rounded := left != middle; rounded != tc.rounded || right != middle {
					t.Errorf("navigation edge at y=%g: left %v, middle %v, right %v, want rounded outer corner=%t", y, left, middle, right, tc.rounded)
				}
			}
		})
	}
}

// TestSettingsWithAssistantAndHiddenRailKeepsOuterLeftMargin guards issue #2442:
// when the navigation rail is hidden (local-terminal-only or hidden app
// navigation) and the AI assistant is open beside a section card, the left side
// keeps only sectionCardMargin rather than mirroring chrome.shellCardRight.
func TestSettingsWithAssistantAndHiddenRailKeepsOuterLeftMargin(t *testing.T) {
	size := gfx.Size{Width: 1280, Height: 800}
	modes := []struct {
		name  string
		setup func(*State)
	}{
		{
			name: "terminal-only",
			setup: func(state *State) {
				state.setTerminalOnly(true)
			},
		},
		{
			name: "hidden-app-navigation",
			setup: func(state *State) {
				state.appNavigation.hide = true
			},
		},
	}
	edges := []struct {
		name string
		edge components.DockEdge
	}{
		{name: "right", edge: components.DockRight},
		{name: "left", edge: components.DockLeft},
		{name: "bottom", edge: components.DockBottom},
	}
	for _, mode := range modes {
		for _, dock := range edges {
			t.Run(mode.name+"/"+dock.name, func(t *testing.T) {
				state := newTestState(t, testOptions(t))
				mode.setup(state)
				state.Click(hitSettings)
				state.setPanelEdge(sidePanelAssistant, dock.edge)
				state.setAIPanelOpen(true)

				var canvas gfx.Canvas
				state.Paint(&canvas, size)
				if state.navigationRailShown() {
					t.Fatal("expected the navigation rail to be hidden")
				}
				slot := state.chrome.workspaceSlot.Rect()
				panel := state.ai.panel.rect
				if panel.Width <= 0 || panel.Height <= 0 {
					t.Fatalf("expected docked assistant card, got %+v", panel)
				}
				leftReserve := state.toolbarDockSideReserveFor(true, false)
				wantBounds := slot.Inset(gfx.All(workspaceBorder))
				if got := state.settingsWorkspaceBounds(gfx.Rect{Width: size.Width, Height: size.Height}); got != wantBounds {
					t.Fatalf("settings bounds %+v != workspace slot inset %+v", got, wantBounds)
				}
				switch dock.edge {
				case components.DockRight:
					if wantX := leftReserve + sectionCardMargin; slot.X != wantX {
						t.Fatalf("right-docked assistant pushed settings card left to X=%.1f, want %.1f (slot=%+v panel=%+v)", slot.X, wantX, slot, panel)
					}
					if gap := panel.X - (slot.X + slot.Width); gap != sectionCardMargin {
						t.Fatalf("gap between settings card and right assistant = %.1f, want %.1f", gap, sectionCardMargin)
					}
				case components.DockLeft:
					if wantPanelX := leftReserve + sectionCardMargin; panel.X != wantPanelX {
						t.Fatalf("left-docked assistant X=%.1f, want %.1f", panel.X, wantPanelX)
					}
					if wantSlotX := panel.X + panel.Width + sectionCardMargin; slot.X != wantSlotX {
						t.Fatalf("settings card beside left assistant X=%.1f, want %.1f", slot.X, wantSlotX)
					}
				case components.DockBottom:
					if wantX := leftReserve + sectionCardMargin; slot.X != wantX || panel.X != wantX || slot.Width != panel.Width {
						t.Fatalf("bottom-docked layout misaligned: slot=%+v panel=%+v wantX=%.1f", slot, panel, wantX)
					}
				}
			})
		}
	}

	// Hosts workspace size follows the same hidden-rail left margin as the slot.
	t.Run("hosts-workspace-size-hidden-rail", func(t *testing.T) {
		state := newTestState(t, testOptions(t))
		state.appNavigation.hide = true
		state.setAIPanelOpen(true)

		var canvas gfx.Canvas
		state.Paint(&canvas, size)
		want := state.chrome.workspaceSlot.Rect().Inset(gfx.All(workspaceBorder))
		gotW, gotH := state.hostsWorkspaceSize()
		if gotW != want.Width || gotH != want.Height {
			t.Fatalf("hostsWorkspaceSize() = (%.1f, %.1f), want (%.1f, %.1f)", gotW, gotH, want.Width, want.Height)
		}
	})
}

// TestSettingsChoiceAndSearchTakeInputThroughTheWorkbenchPage delivers a choice
// row's click in the event pass and types into the search: both are controls the
// workbench page declares now, not a settings page of their own.
func TestSettingsChoiceAndSearchTakeInputThroughTheWorkbenchPage(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	size := gfx.Size{Width: 1400, Height: 900}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	page := state.chrome.windowPage
	if page == nil {
		t.Fatal("the workbench page was not declared")
	}

	// Typing reaches the search editor the page's search box names.
	if editor := state.EditorFor(hitSettingsSearch); editor != &state.settings.search {
		t.Fatalf("the search box is not the settings search editor: %p", editor)
	}
	typeInto(state, hitSettingsSearch, "keepalive")
	canvas.Reset()
	state.Paint(&canvas, size)
	if !state.settingsSearching() || state.settings.count == 0 {
		t.Fatalf("typing into the search box found %d settings", state.settings.count)
	}

	// Leave the search, then deliver a choice row's click in the event pass.
	state.Click(hitSettingsCategoryList.At(int(settingsGeneral)))
	canvas.Reset()
	state.Paint(&canvas, size)
	choice, ok := settingsChoiceIn(&canvas, state.messages.SettingsLanguageChinese)
	if !ok {
		t.Fatal("the language row painted no Chinese segment")
	}
	scope := tree.Sub(tree.Feature(shellPageRoot), tree.Name(settingsWorkspacePart))
	if !windowPageOwns(choice.ID) || !tree.Within(choice.ID.Scope(), scope) {
		t.Fatalf("the choice %d is not inside the workbench page's settings container", choice.ID)
	}
	canvas.BeginEventPass(choice.ID, gfx.ClickInfo{})
	state.Paint(&canvas, size)
	canvas.EndEventPass()
	if state.language != i18n.Chinese {
		t.Fatalf("language = %v after the choice's click", state.language)
	}
}
func TestSettingsCategoriesAreChosenFromTheListAndStartAtTheTop(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	size := gfx.Size{Width: 1000, Height: 640}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	for category := settingsCategory(0); category < settingsCategoryCount; category++ {
		hit, ok := hitByID(&canvas, hitSettingsCategoryList.At(int(category)))
		if !ok {
			t.Fatalf("category %d has no entry in the list", category)
		}
		if hit.Selected != (category == settingsGeneral) {
			t.Errorf("category %d selected = %v", category, hit.Selected)
		}
	}
	if _, ok := hitByID(&canvas, hitSettingsConnectionTimeout); ok {
		t.Fatal("a connection setting is painted on the General page")
	}

	if _, ok := hitByID(&canvas, hitSettingsCategoryList.At(int(settingsShortcuts))); !ok {
		t.Fatal("the keyboard shortcuts category is not in the list")
	}
	state.Click(hitSettingsCategoryList.At(int(settingsTerminal)))
	canvas = gfx.Canvas{}
	state.Paint(&canvas, size)
	state.scrollSettings(gfx.ScrollEvent{DeltaY: 200, Precise: true})
	if state.settingsCategory != settingsTerminal || state.settingsScroll == 0 {
		t.Fatalf("category %d, scroll %v", state.settingsCategory, state.settingsScroll)
	}
	state.Click(hitSettingsCategoryList.At(int(settingsConnection)))
	if state.settingsCategory != settingsConnection || state.settingsScroll != 0 {
		t.Fatalf("category %d, scroll %v: a category opens at its top", state.settingsCategory, state.settingsScroll)
	}
	canvas = gfx.Canvas{}
	state.Paint(&canvas, size)
	if _, ok := hitByID(&canvas, hitSettingsConnectionTimeout); !ok {
		t.Fatal("the Connection page does not paint its settings")
	}
	if _, ok := settingsChoiceIn(&canvas, state.messages.SettingsLanguageEnglish); ok {
		t.Fatal("the Connection page paints a General choice")
	}
}

func TestSettingsChoicesApplyDirectlyToTheWorkbenchAndTerminal(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.sessions = append(state.sessions, Session{ID: 1, term: newTerminal(80, 24)})
	state.Click(hitSettings)
	if state.networkProxy != networkProxyDirect {
		t.Fatalf("default network proxy = %v", state.networkProxy)
	}
	clickSettingsChoice(t, state, state.messages.SettingsLanguageChinese)
	clickSettingsChoice(t, state, state.messages.SettingsAppearanceLight)
	state.selectSettingsCategory(settingsConnection)
	clickSettingsChoice(t, state, state.settingsNetworkProxyLabel(networkProxySystem))
	typeConnectionTimeout(t, state, "30")
	clickSettingsChoiceInRow(t, state, state.messages.SettingsConnectionKeepAlive, state.settingsKeepAliveLabel(60*time.Second))
	clickSettingsChoice(t, state, state.settingsReconnectLabel(reconnectForever))
	state.selectSettingsCategory(settingsTerminal)
	state.selectSettingsTab(settingsTabTerminalInput)
	clickSettingsChoice(t, state, state.settingsOptionLabel(terminalOptionMeta))
	state.selectSettingsTab(settingsTabTerminalDisplay)
	for range 4 {
		state.Click(hitSettingsFontSizeUp)
	}
	state.useTerminalFont(fontEntry{face: gfx.MonoClassic})
	for range 4 {
		state.Click(hitSettingsScrollbackMinus)
	}
	state.selectSettingsTab(settingsTabTerminalInput)
	clickSettingsChoice(t, state, state.settingsClipboardLabel(terminalClipboardAllow))

	if state.language != i18n.Chinese || state.messages.SettingsTitle != "设置" {
		t.Fatalf("language=%v title=%q", state.language, state.messages.SettingsTitle)
	}
	if state.appearance != appearanceLight || state.Theme().Background != lightPalette.workspace {
		t.Fatalf("appearance=%v theme=%+v", state.appearance, state.Theme())
	}
	if state.networkProxy != networkProxySystem {
		t.Fatalf("network proxy = %v", state.networkProxy)
	}
	if state.terminalOption != terminalOptionMeta {
		t.Fatalf("terminal option=%v", state.terminalOption)
	}
	if state.terminalFontSize != 17 || state.terminalFontFace != gfx.MonoClassic || state.terminalScrollback != 1000 || state.connectionTimeout != 30*time.Second || state.connectionKeepAlive != 60*time.Second || state.connectionReconnect != reconnectForever || state.terminalClipboard != terminalClipboardAllow {
		t.Fatalf("terminal settings = size %v face %v scrollback %d timeout %v keepalive %v reconnect %v clipboard %v", state.terminalFontSize, state.terminalFontFace, state.terminalScrollback, state.connectionTimeout, state.connectionKeepAlive, state.connectionReconnect, state.terminalClipboard)
	}
	input := state.TerminalInput(app.TextInputContext{ID: hitTerminalList.At(1), Terminal: true})
	if input == nil || !input.AltSendsEscape || input.FontSize != 17 || input.MonoFace != gfx.MonoClassic {
		t.Fatalf("terminal input=%+v, want AltSendsEscape", input)
	}

	clickSettingsChoice(t, state, state.settingsOptionLabel(terminalOptionText))
	if input := state.TerminalInput(app.TextInputContext{ID: hitTerminalList.At(1), Terminal: true}); input == nil || input.AltSendsEscape {
		t.Fatalf("terminal input=%+v, want text-producing Option", input)
	}
}

// Turning the probe off is a choice, and a state file cannot record it as a
// duration of zero: that value is dropped, so it would read as never having
// chosen, which now means on.
func TestTurningKeepAliveOffSurvivesRestart(t *testing.T) {
	options := freshOptions(t)
	first := newTestState(t, options)
	first.Click(hitSettings)
	first.selectSettingsCategory(settingsConnection)
	clickSettingsChoiceInRow(t, first, first.messages.SettingsConnectionKeepAlive, first.settingsKeepAliveLabel(0))
	first.save()

	saved, report, err := loadState(first.options.StatePath)
	if err != nil || report.outcome != loadOK {
		t.Fatalf("load saved settings: outcome=%d err=%v", report.outcome, err)
	}
	if !saved.ConnectionKeepAliveOff || connectionKeepAlive(saved) != 0 {
		t.Fatalf("saved keepalive = %+v, want the off choice", saved.ConnectionKeepAliveOff)
	}
	second := newTestState(t, options)
	if second.connectionKeepAlive != 0 {
		t.Fatalf("restored keepalive = %v, want off", second.connectionKeepAlive)
	}
}

func TestSettingsChoicesAndWorkspaceSurviveRestart(t *testing.T) {
	options := freshOptions(t)
	first := newTestState(t, options)
	first.Click(hitSettings)
	clickSettingsChoice(t, first, first.messages.SettingsLanguageChinese)
	clickSettingsChoice(t, first, first.messages.SettingsAppearanceLight)
	clickSettingsChoiceInRow(t, first, first.messages.SettingsHorizontalTabWidthMode, first.messages.SettingsTabsWidthUniform)
	first.selectSettingsCategory(settingsConnection)
	clickSettingsChoice(t, first, first.settingsNetworkProxyLabel(networkProxySystem))
	typeConnectionTimeout(t, first, "5")
	clickSettingsChoiceInRow(t, first, first.messages.SettingsConnectionKeepAlive, first.settingsKeepAliveLabel(30*time.Second))
	clickSettingsChoiceInRow(t, first, first.messages.SettingsConnectionReconnect, first.settingsReconnectLabel(reconnectThree))
	first.selectSettingsCategory(settingsTerminal)
	first.selectSettingsTab(settingsTabTerminalInput)
	clickSettingsChoice(t, first, first.settingsOptionLabel(terminalOptionMeta))
	first.selectSettingsTab(settingsTabTerminalDisplay)
	first.Click(hitSettingsFontSizeUp)
	first.Click(hitSettingsFontSizeUp)
	first.useTerminalFont(fontEntry{face: gfx.MonoClassic})
	first.save()
	typeScrollback(t, first, "10000")
	first.selectSettingsTab(settingsTabTerminalInput)
	clickSettingsChoice(t, first, first.settingsClipboardLabel(terminalClipboardBlock))

	saved, report, err := loadState(first.options.StatePath)
	if err != nil || report.outcome != loadOK {
		t.Fatalf("load saved settings: outcome=%d err=%v", report.outcome, err)
	}
	if saved.NetworkProxy != "system" || saved.TerminalOption != "meta" || saved.TerminalFontSize != 15 || saved.TerminalFontFace != "classic" || saved.TerminalScrollback != 10000 || saved.ConnectionTimeoutSeconds != 5 || connectionKeepAlive(saved) != 30*time.Second || saved.ConnectionReconnect != "three" || saved.TerminalClipboard != "block" || saved.HorizontalTabWidthMode != "uniform" || saved.Workspace != "settings" {
		t.Fatalf("saved settings=%+v", saved)
	}

	second := newTestState(t, options)
	if second.activeSection != sectionSettings || second.language != i18n.Chinese ||
		second.appearance != appearanceLight || second.networkProxy != networkProxySystem || second.terminalOption != terminalOptionMeta || second.terminalFontSize != 15 || second.terminalFontFace != gfx.MonoClassic || second.terminalScrollback != 10000 || second.connectionTimeout != 5*time.Second || second.connectionKeepAlive != 30*time.Second || second.connectionReconnect != reconnectThree || second.terminalClipboard != terminalClipboardBlock || second.horizontalTabWidthMode != tabWidthUniform {
		t.Fatalf("restored section=%d language=%v appearance=%v option=%v size=%v face=%v scrollback=%d timeout=%v keepalive=%v", second.activeSection, second.language, second.appearance, second.terminalOption, second.terminalFontSize, second.terminalFontFace, second.terminalScrollback, second.connectionTimeout, second.connectionKeepAlive)
	}
}

func TestWordSeparatorsInputPersistsAcrossRestart(t *testing.T) {
	options := freshOptions(t)
	state := newTestState(t, options)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	input := state.TerminalWordInput(app.TextInputContext{ID: hitSettingsWordSeparators})
	if input == nil || state.EditorFor(hitSettingsWordSeparators) == nil {
		t.Fatal("word separators field is not editable")
	}
	if _, err := input.OnEvent(app.TextEvent{Kind: app.TextInsert, Text: "-/"}); err != nil {
		t.Fatal(err)
	}
	if state.terminalWordSeparators != "-/" {
		t.Fatalf("configured separators = %q", state.terminalWordSeparators)
	}
	reopened := newTestState(t, options)
	if reopened.terminalWordSeparators != "-/" || reopened.terminalWordEditor.String() != "-/" {
		t.Fatalf("restored separators = %q, editor = %q", reopened.terminalWordSeparators, reopened.terminalWordEditor.String())
	}
}

func TestSettingsApplyScrollbackToExistingTerminalsAndReliabilityToNewConnections(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	terminal := newTerminalWithScrollback(10, 2, 5000)
	for index := 0; index < 20; index++ {
		terminal.screen.Write([]byte("history\r\n"))
	}
	state.sessions = append(state.sessions, Session{ID: 1, term: terminal})
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	for range 4 {
		state.Click(hitSettingsScrollbackMinus)
	}
	if terminal.screen.ScrollbackLimit() != 1000 {
		t.Fatalf("existing terminal scrollback max = %d", terminal.screen.ScrollbackLimit())
	}
	typeScrollback(t, state, "100000")
	if terminal.screen.ScrollbackLimit() != 100000 || state.terminalScrollback != 100000 {
		t.Fatalf("existing terminal scrollback max = %d, setting = %d", terminal.screen.ScrollbackLimit(), state.terminalScrollback)
	}
	state.selectSettingsCategory(settingsConnection)
	typeConnectionTimeout(t, state, "30")
	clickSettingsChoiceInRow(t, state, state.messages.SettingsConnectionKeepAlive, state.settingsKeepAliveLabel(60*time.Second))
	state.activeSection = sectionHosts
	openHost(state)
	config := world.configs[len(world.configs)-1]
	if config.DialTimeout != 30*time.Second || config.KeepAlive.Interval != 60*time.Second || config.KeepAlive.CountMax == nil || *config.KeepAlive.CountMax != 3 {
		t.Fatalf("connection reliability config = %+v", config)
	}
	if opened := state.sessions[len(state.sessions)-1]; opened.term.screen.ScrollbackLimit() != 100000 {
		t.Fatalf("new terminal scrollback max = %d, want 100000", opened.term.screen.ScrollbackLimit())
	}
}

func TestUnlimitedScrollbackAppliesToOpenAndNewTerminalsAndPersists(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	terminal := newTerminalWithScrollback(20, 2, 40)
	for index := 0; index < 600; index++ {
		terminal.screen.Write([]byte(fmt.Sprintf("line-%04d\r\n", index)))
	}
	if got := terminal.screen.Scrollback(); got != 40 {
		t.Fatalf("bounded scrollback = %d, want 40", got)
	}
	state.sessions = append(state.sessions, Session{ID: 1, term: terminal})
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	state.selectSettingsTab(settingsTabTerminalDisplay)
	state.Click(hitSettingsScrollbackUnlimited)
	if !state.terminalScrollbackUnlimited || terminal.screen.ScrollbackLimit() != terminalScrollbackUnlimited {
		t.Fatalf("unlimited setting not applied: setting=%v limit=%d", state.terminalScrollbackUnlimited, terminal.screen.ScrollbackLimit())
	}
	count := state.terminalScrollback
	state.Click(hitSettingsScrollbackPlus)
	if state.terminalScrollback != count {
		t.Fatalf("stepper changed the stored count while unlimited: %d, want %d", state.terminalScrollback, count)
	}
	for index := 600; index < 700; index++ {
		terminal.screen.Write([]byte(fmt.Sprintf("line-%04d\r\n", index)))
	}
	if got := terminal.screen.Scrollback(); got != 140 {
		t.Fatalf("unlimited scrollback = %d, want 140", got)
	}
	if matches, _ := terminal.screen.Search(nil, "line-0699", 1); len(matches) != 1 {
		t.Fatalf("newest line missing from unlimited history: %+v", matches)
	}
	state.activeSection = sectionHosts
	openHost(state)
	if opened := state.sessions[len(state.sessions)-1]; opened.term.screen.ScrollbackLimit() != terminalScrollbackUnlimited {
		t.Fatalf("new terminal scrollback max = %d, want unlimited", opened.term.screen.ScrollbackLimit())
	}
	state.save()
	reopened := newTestState(t, options)
	if !reopened.terminalScrollbackUnlimited || reopened.terminalScrollback != count || reopened.effectiveTerminalScrollback() != terminalScrollbackUnlimited {
		t.Fatalf("restored scrollback = %d unlimited=%v effective=%d", reopened.terminalScrollback, reopened.terminalScrollbackUnlimited, reopened.effectiveTerminalScrollback())
	}
	resetTerminal := newTerminalWithScrollback(20, 2, terminalScrollbackUnlimited)
	reopened.sessions = append(reopened.sessions, Session{ID: 1, term: resetTerminal})
	reopened.restoreSettingsDefaults(settingsTerminal, settingsTabTerminalDisplay)
	if reopened.terminalScrollbackUnlimited || resetTerminal.screen.ScrollbackLimit() != count {
		t.Fatalf("defaults did not restore bounded scrollback: unlimited=%v limit=%d", reopened.terminalScrollbackUnlimited, resetTerminal.screen.ScrollbackLimit())
	}
}

func TestSettingsChoicesHaveRovingKeyboardFocus(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)

	// rove moves the focus from one segment to the next with the right arrow and
	// delivers the activation the key reported, as the runtime does with an event
	// pass: the choice is applied by the paint that reads it.
	rove := func(category settingsCategory, rowLabel, fromLabel, toLabel string, applied func() bool) {
		t.Helper()
		state.selectSettingsCategory(category)
		// A category of sub-pages shows the row on the one that holds it.
		for _, tab := range settingsTabsOf(category) {
			if settingsRowOnTab(state, category, tab, rowLabel) {
				state.selectSettingsTab(tab)
				break
			}
		}
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1400, Height: settingsTestPageHeight})
		from, ok := settingsChoiceInRow(&canvas, rowLabel, fromLabel)
		if !ok {
			t.Fatalf("%q: no choice labeled %q", rowLabel, fromLabel)
		}
		to, ok := settingsChoiceInRow(&canvas, rowLabel, toLabel)
		if !ok {
			t.Fatalf("%q: no choice labeled %q", rowLabel, toLabel)
		}
		result := windowKeyRoutes(state, gfx.KeyEvent{Target: from.ID, Key: gfx.KeyRight})
		if !result.Handled || result.Focus != to.ID || result.Activate != to.ID {
			t.Fatalf("%q: from=%v to=%v result=%+v", rowLabel, from.ID, to.ID, result)
		}
		canvas.Reset()
		canvas.BeginEventPass(result.Activate, gfx.ClickInfo{})
		state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
		canvas.EndEventPass()
		if !applied() {
			t.Fatalf("%q was not applied by the activated choice", rowLabel)
		}
	}
	m := state.messages

	rove(settingsTerminal, m.SettingsTerminalOption, state.settingsOptionLabel(terminalOptionText), state.settingsOptionLabel(terminalOptionMeta),
		func() bool { return state.terminalOption == terminalOptionMeta })
	rove(settingsTerminal, m.Tools.PaddingRow, m.Tools.PaddingNormal, m.Tools.PaddingRoomy,
		func() bool { return state.terminalPad == padRoomy })
	rove(settingsTerminal, m.Tools.CursorThicknessRow, m.Tools.CursorNormal, m.Tools.CursorThick,
		func() bool { return state.terminalCursorThickness == cursorThick })
	rove(settingsTerminal, m.SettingsTerminalClipboard, state.settingsClipboardLabel(terminalClipboardBlock), state.settingsClipboardLabel(terminalClipboardAsk),
		func() bool { return state.terminalClipboard == terminalClipboardAsk })
	// Completion starts on its last choice, so move it off before roving on.
	state.selectSettingsTab(settingsTabTerminalAssist)
	clickSettingsChoiceInRow(t, state, m.History.SuggestRow, state.settingsCompletionLabel(completionOff))
	rove(settingsTerminal, m.History.SuggestRow, state.settingsCompletionLabel(completionOff), state.settingsCompletionLabel(completionList),
		func() bool { return state.completionMode() == completionList })
	rove(settingsTerminal, m.Tools.TabTitleRow, state.settingsTabTitleLabel(tabTitleTerminal), state.settingsTabTitleLabel(tabTitleDirectory),
		func() bool { return state.tabTitleMode == tabTitleDirectory })
	rove(settingsTerminal, m.SettingsLocalStart, state.settingsLocalStartLabel(localStartHome), state.settingsLocalStartLabel(localStartRemember),
		func() bool { return state.localStart == localStartRemember })
	rove(settingsConnection, m.SettingsNetworkProxy, state.settingsNetworkProxyLabel(networkProxyDirect), state.settingsNetworkProxyLabel(networkProxySystem),
		func() bool { return state.networkProxy == networkProxySystem })
	rove(settingsConnection, m.SettingsConnectionKeepAlive, state.settingsKeepAliveLabel(0), state.settingsKeepAliveLabel(30*time.Second),
		func() bool { return state.connectionKeepAlive == 30*time.Second })
	rove(settingsConnection, m.SettingsConnectionReconnect, state.settingsReconnectLabel(reconnectOff), state.settingsReconnectLabel(reconnectThree),
		func() bool { return state.connectionReconnect == reconnectThree })
	rove(settingsConnection, m.SettingsRestore, state.settingsRestoreLabel(restoreConnectOff), state.settingsRestoreLabel(restoreConnectActive),
		func() bool { return state.restoreConnect == restoreConnectActive })
	rove(settingsConnection, m.SettingsSSHAgent, state.settingsAgentKindLabel(agentKindSystem), state.settingsAgentKindLabel(agentKindOnePassword),
		func() bool { return state.sshAgent.kind == agentKindOnePassword })
	rove(settingsGeneral, m.Tools.GeneralKeepWindows, state.settingsKeepWindowsLabel(keepWindowsAlways), state.settingsKeepWindowsLabel(keepWindowsNever),
		func() bool { return state.keepWindows == keepWindowsNever })
	// The language changes the row's own words, so it goes last.
	rove(settingsGeneral, m.SettingsLanguage, state.settingsLanguageLabel(i18n.English), state.settingsLanguageLabel(i18n.Chinese),
		func() bool { return state.language == i18n.Chinese })
	rove(settingsGeneral, state.messages.SettingsLanguage, state.settingsLanguageLabel(i18n.Chinese), state.settingsLanguageLabel(i18n.TraditionalChinese),
		func() bool { return state.language == i18n.TraditionalChinese })
	rove(settingsGeneral, state.messages.SettingsLanguage, state.settingsLanguageLabel(i18n.TraditionalChinese), state.settingsLanguageLabel(i18n.Russian),
		func() bool { return state.language == i18n.Russian && state.languageChosen })
}

func TestSettingsWorkspacePaintSchedulesNoIdleFrame(t *testing.T) {
	state := newTestState(t, testOptions(t))
	// Opening Terminal settings normally discovers Windows shells and starts a
	// WSL listing goroutine. Those system-specific allocations are unrelated to
	// painting and can land during another category's measurement.
	state.localShellMenu.loaded = true
	state.Click(hitSettings)
	var canvas gfx.Canvas
	size := gfx.Size{Width: 1400, Height: 900}
	for category := settingsCategory(0); category < settingsCategoryCount; category++ {
		state.selectSettingsCategory(category)
		state.Paint(&canvas, size)
		canvas.Reset()
		state.Paint(&canvas, size)
		if _, scheduled := canvas.NextFrame(); scheduled {
			t.Fatalf("idle settings category %d scheduled another frame", category)
		}
	}
}

func BenchmarkPaintSettingsWorkspace(b *testing.B) {
	state := newTestState(b, testOptions(b))
	state.Click(hitSettings)
	var canvas gfx.Canvas
	size := gfx.Size{Width: 1400, Height: 900}
	state.Paint(&canvas, size)
	b.ReportAllocs()
	for b.Loop() {
		canvas.Reset()
		state.Paint(&canvas, size)
	}
}

func TestSettingsPageScrollsWhenTheWindowIsShort(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsAssistant)
	state.selectSettingsTab(settingsTabAIBehavior)
	size := gfx.Size{Width: 1000, Height: 520}
	paint := func() *gfx.Canvas {
		var canvas gfx.Canvas
		state.Paint(&canvas, size)
		return &canvas
	}
	canvas := paint()
	last, ok := hitByID(canvas, hitAISetClearHistory)
	if ok && last.Bounds.Y+last.Bounds.Height <= size.Height {
		t.Fatalf("the last row already fits a short window: %+v", last.Bounds)
	}
	if state.settingsContent <= size.Height {
		t.Fatalf("page height %v does not exceed the window", state.settingsContent)
	}

	// A positive delta reveals content below; far enough reveals the last row and then stops.
	for range 120 {
		state.Scroll(gfx.ScrollEvent{DeltaY: 60, Precise: true, Viewport: size})
	}
	canvas = paint()
	last, ok = hitByID(canvas, hitAISetClearHistory) // the assistant's category ends the page
	if !ok || last.Bounds.Y+last.Bounds.Height > size.Height {
		t.Fatalf("after scrolling the last row is %+v, %v", last.Bounds, ok)
	}
	bottom := state.settingsScroll
	state.Scroll(gfx.ScrollEvent{DeltaY: 60, Precise: true, Viewport: size})
	if state.settingsScroll != bottom {
		t.Fatalf("scrolled past the end: %v then %v", bottom, state.settingsScroll)
	}

	// And back to the top, without going above it.
	for range 80 {
		state.Scroll(gfx.ScrollEvent{DeltaY: -60, Precise: true, Viewport: size})
	}
	if state.settingsScroll != 0 {
		t.Fatalf("scroll = %v, want the top", state.settingsScroll)
	}
}

func TestSettingsScrollDoesNotOverlapWorkspaceBorder(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	size := gfx.Size{Width: 1000, Height: 640}
	state.selectSettingsCategory(settingsTerminal)
	// Paint once so the page knows how tall it is and how much room it has, then
	// take the wheel to the end: a later paint must not pull the page back.
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	state.scrollSettings(gfx.ScrollEvent{DeltaY: 10000, Precise: true})
	scrolled := state.settingsScroll
	if scrolled <= 0 {
		t.Fatal("the wheel did not scroll the settings page")
	}
	// The wheel must reach the end the paint allows: the page's content box, not
	// the window's own height.
	if want := max(state.settingsContent-state.settings.pageView, 0); scrolled != want {
		t.Fatalf("the wheel stopped at %v, but the page ends at %v", scrolled, want)
	}
	var again gfx.Canvas
	state.Paint(&again, size)
	if state.settingsScroll != scrolled {
		t.Fatalf("paint moved the page from %v to %v: the wheel and the paint clamp disagree", scrolled, state.settingsScroll)
	}

	// Every settings rectangle is clipped to the workspace content box, so none
	// can draw over the slot's own border.
	foundSettingsRect := false
	for _, r := range again.Rectangles() {
		if r.Color != state.pal.surface {
			continue
		}
		foundSettingsRect = true
		if !r.HasClip {
			t.Fatalf("settings surface rectangle has no clip: %+v", r)
		}
		if r.ClipOf.Y < windowBarHeight+workspaceBorder {
			t.Fatalf("settings surface rectangle ClipOf.Y = %v, expected at least %v", r.ClipOf.Y, windowBarHeight+workspaceBorder)
		}
	}
	if !foundSettingsRect {
		t.Fatal("did not find any settings surface rectangles")
	}
}

// The system's "one screen at a time" wheel setting moves the page by a page of
// the room it shows, not of the window: the page under the window bar is
// shorter than the window, and a notch that moved the window's screen would
// skip content.
func TestSettingsWheelPageMovesOneScreenOfThePage(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsGeneral)
	size := gfx.Size{Width: 1000, Height: 380}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	page := state.settings.pageView
	if page <= 0 || page >= float32(size.Height) {
		t.Fatalf("the page shows %v of a %v window, so a page notch cannot tell them apart", page, size.Height)
	}
	if state.settingsContent <= page*2 {
		t.Fatalf("page content %v is too short to scroll a page of %v", state.settingsContent, page)
	}
	state.Scroll(gfx.ScrollEvent{DeltaY: float32(size.Height), Pages: 1, Viewport: size})
	if want := gfx.ScrollPage(page); math.Abs(float64(state.settingsScroll-want)) > 1 {
		t.Fatalf("one page notch moved the page to %v, want a page %v of its own screen %v", state.settingsScroll, want, page)
	}
	if state.settingsScroll >= float32(size.Height) {
		t.Fatalf("the notch moved the window's screen %v", state.settingsScroll)
	}
	state.Scroll(gfx.ScrollEvent{DeltaY: -float32(size.Height), Pages: -1, Viewport: size})
	if state.settingsScroll != 0 {
		t.Fatalf("a page notch up left the page at %v, want the top", state.settingsScroll)
	}
}

// The page's title and its page-wide actions stay at the top while the groups
// scroll beneath them: a quick wheel to either end no longer carries the header
// away with the content, and the header takes none of the scroll's room.
func TestSettingsHeaderStaysAboveTheScrollingGroups(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	size := gfx.Size{Width: 1000, Height: 520}
	paint := func() *gfx.Canvas {
		var canvas gfx.Canvas
		state.Paint(&canvas, size)
		return &canvas
	}
	before, ok := hitByID(paint(), hitSettingsRestoreDefaults)
	if !ok {
		t.Fatal("the terminal page has no restore-defaults button")
	}
	state.scrollSettings(gfx.ScrollEvent{DeltaY: 10000, Precise: true})
	if state.settingsScroll <= 0 {
		t.Fatal("the wheel did not scroll the settings page")
	}
	after, ok := hitByID(paint(), hitSettingsRestoreDefaults)
	if !ok {
		t.Fatal("scrolling to the end took the restore-defaults button off the page")
	}
	if after.Bounds != before.Bounds {
		t.Fatalf("the header moved with the page: %+v then %+v", before.Bounds, after.Bounds)
	}
	view := state.settings.pageView
	if bounds := state.settingsWorkspaceBounds(gfx.Rect{Width: size.Width, Height: size.Height}); view >= bounds.Height {
		t.Fatalf("the scroll shows %v of the %v the workspace has: the header is still inside it", view, bounds.Height)
	}
	if view <= 0 {
		t.Fatalf("the scroll has no room: %v", view)
	}
}

// A row scrolled under the fixed header keeps none of its hit there: the
// header's buttons take their own press at every scroll offset.
func TestSettingsRowsScrolledUnderTheHeaderTakeNoPress(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	size := gfx.Size{Width: 1280, Height: 800}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	header := state.settings.declared.headerRow.Rect()
	if header.Height <= 0 {
		t.Fatal("the page has no header row")
	}
	inside := func(b gfx.Rect) bool {
		return b.X >= header.X-1 && b.X+b.Width <= header.X+header.Width+1 &&
			b.Y < header.Y+header.Height-1 && b.Y+b.Height > header.Y+1
	}
	for offset := float32(0); offset < 2400; offset += 37 {
		state.settingsScroll = offset
		state.settings.pageMotion = gfx.Motion{}
		canvas = gfx.Canvas{}
		state.Paint(&canvas, size)
		for _, hit := range canvas.Hits() {
			switch hit.ID {
			case hitSettingsRestoreDefaults, hitSettingsViewport, hitSettingsPageBar:
				continue
			}
			if settingsTabStripHit(state, hit) {
				continue // the strip of sub-pages is the header's own
			}
			if inside(hit.Bounds) {
				t.Fatalf("at offset %v the hit %v %q (%+v) lies over the header %+v", offset, hit.ID, hit.Label, hit.Bounds, header)
			}
		}
		if hit, ok := hitByID(&canvas, hitSettingsRestoreDefaults); !ok || !inside(hit.Bounds) {
			t.Fatalf("at offset %v the restore-defaults button is %+v, %v", offset, hit.Bounds, ok)
		}
	}
}

// Previewing a result in another category from deep in a long page lands the
// row inside the scroll, below the fixed header, even though the page kept an
// offset the new category does not have.
func TestSettingsSearchPreviewFromADeepPageShowsTheRow(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	size := gfx.Size{Width: 1280, Height: 800}
	paint := func() *gfx.Canvas {
		var canvas gfx.Canvas
		state.Paint(&canvas, size)
		return &canvas
	}
	paint()
	state.scrollSettings(gfx.ScrollEvent{DeltaY: 100000, Precise: true})
	paint()
	if state.settingsScroll < 1000 {
		t.Fatalf("the terminal page only scrolled to %v", state.settingsScroll)
	}
	typeInto(state, hitSettingsSearch, state.messages.SettingsConnectionTimeout)
	paint()
	index := -1
	for i := 0; i < state.settings.count; i++ {
		if state.settings.results[i].anchor == state.messages.SettingsConnectionTimeout {
			index = i
			break
		}
	}
	if index < 0 {
		t.Fatal("the search found no connection timeout row")
	}
	state.previewSettingsResult(index)
	for range 3 {
		paint()
	}
	if state.settingsCategory != settingsConnection {
		t.Fatalf("the preview opened category %d", state.settingsCategory)
	}
	canvas := paint()
	row, ok := hitByID(canvas, hitSettingsConnectionTimeout)
	if !ok {
		t.Fatal("the connection timeout field is not painted")
	}
	view := state.settings.declared.scroll.Rect()
	if row.Bounds.Y < view.Y || row.Bounds.Y+row.Bounds.Height > view.Y+view.Height {
		t.Fatalf("the previewed row %+v is not inside the scroll %+v", row.Bounds, view)
	}
}

// Search results scrolled up under the search field leave it its own press:
// the deferred hits of the list are clipped to the list, not to the column.
func TestSettingsSearchResultsScrolledUpLeaveTheFieldItsPress(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	size := gfx.Size{Width: 1280, Height: 600}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	typeInto(state, hitSettingsSearch, "e")
	state.Paint(&canvas, size)
	if state.settings.count < 12 {
		t.Fatalf("the search found only %d settings", state.settings.count)
	}
	field, ok := hitByID(&canvas, hitSettingsSearch)
	if !ok {
		t.Fatal("the search field has no hit")
	}
	for offset := float32(0); offset < 600; offset += 18 {
		state.settings.navScroll = offset
		state.settings.navMotion = gfx.Motion{}
		canvas = gfx.Canvas{}
		state.Paint(&canvas, size)
		for _, hit := range canvas.Hits() {
			if hit.ID == hitSettingsSearch || hit.Offscreen || hit.Bounds.Y >= field.Bounds.Y && hit.Bounds.Y+hit.Bounds.Height <= field.Bounds.Y+field.Bounds.Height {
				continue
			}
			b := hit.Bounds
			if b.X < field.Bounds.X+field.Bounds.Width && b.X+b.Width > field.Bounds.X &&
				b.Y < field.Bounds.Y+field.Bounds.Height-1 && b.Y+b.Height > field.Bounds.Y+1 {
				t.Fatalf("at offset %v the hit %q (%+v) lies over the search field %+v", offset, hit.Label, b, field.Bounds)
			}
		}
	}
}

// settingsRowOnTab reports whether a category's sub-page paints a row of that
// name.
func settingsRowOnTab(state *State, category settingsCategory, tab settingsTab, label string) bool {
	previous := state.settingsSubTab()
	state.selectSettingsTab(tab)
	defer state.selectSettingsTab(previous)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 6000})
	for _, text := range canvas.Texts() {
		if text.Value == label {
			return true
		}
	}
	return false
}

// settingsTabStripHit reports whether a hit is a tab of the shown category's
// strip of sub-pages.
func settingsTabStripHit(state *State, hit gfx.Hit) bool {
	for _, tab := range settingsTabsOf(state.settingsCategory) {
		if hit.Label == state.settingsTabLabel(tab) && hit.Role == gfx.RoleTab {
			return true
		}
	}
	return false
}

func TestSettingsNavWidthFollowsLanguage(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	var canvas gfx.Canvas
	width := func(language i18n.Language, windowWidth float32) float32 {
		state.setLanguage(language)
		canvas.Reset()
		state.Paint(&canvas, gfx.Size{Width: windowWidth, Height: 760})
		return state.settings.navRect.Width
	}

	// Switch languages in the same window so a wider list cannot stick.
	const wide = 1280
	ru := width(i18n.Russian, wide)
	zh := width(i18n.Chinese, wide)
	en := width(i18n.English, wide)
	tw := width(i18n.TraditionalChinese, wide)
	if !(0 < zh && zh == tw && zh < en && en < ru) {
		t.Fatalf("settings navigation widths: zh-CN %v, zh-TW %v, en %v, ru %v", zh, tw, en, ru)
	}
	// A narrow window has no spare room for a language-specific expansion.
	const narrow = 640
	compact := width(i18n.Chinese, narrow)
	if got := width(i18n.Russian, narrow); compact <= 0 || compact >= zh || got != compact {
		t.Fatalf("narrow settings navigation: zh-CN %v (wide %v), ru %v", compact, zh, got)
	}
}

func TestSettingsNavListsTheCategoriesInGroupsWithAboutAtTheFoot(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	size := gfx.Size{Width: 1000, Height: 760}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)

	want := []settingsCategory{settingsGeneral, settingsAppearance, settingsShortcuts,
		settingsTerminal, settingsConnection, settingsFiles,
		settingsAssistant, settingsMCP, settingsSecurity, settingsBackup, settingsUpdates, settingsAbout}
	var tops []float32
	for _, category := range want {
		hit, ok := hitByID(&canvas, hitSettingsCategoryList.At(int(category)))
		if !ok {
			t.Fatalf("category %d has no entry", category)
		}
		if len(tops) > 0 && hit.Bounds.Y <= tops[len(tops)-1] {
			t.Fatalf("category %d at %v is not below the one before it at %v", category, hit.Bounds.Y, tops[len(tops)-1])
		}
		tops = append(tops, hit.Bounds.Y)
	}
	// A group ends with a wider step than an entry's: the line between them.
	step := settingsNavEntryHeight + settingsNavEntryGap
	for index := 1; index < len(want)-1; index++ {
		gap := tops[index] - tops[index-1]
		parted := index == 3 || index == 6 || index == 8
		if parted != (gap > step+1) {
			t.Errorf("step before entry %d is %v; parted %v", index, gap, parted)
		}
		if top, _ := settingsNavEntryTop(want[index]); math.Abs(float64(top-(tops[index]-tops[0]))) > 0.5 {
			t.Errorf("entry %d is laid out at %v, reveal reckons %v", index, tops[index]-tops[0], top)
		}
	}

	// About is under the scrolled list, at the column's foot, and the list's
	// scroll does not carry it.
	about, _ := hitByID(&canvas, hitSettingsCategoryList.At(int(settingsAbout)))
	list := state.settings.navRect
	if about.Bounds.Y < list.Y+list.Height-0.5 || about.Bounds.Y+about.Bounds.Height > size.Height+0.5 {
		t.Fatalf("About at %v is not under the list %v at the foot of %v", about.Bounds, list, size)
	}
	if about.Hint != "" {
		t.Fatalf("About is tagged %q with no update out", about.Hint)
	}
	state.Click(hitSettingsCategoryList.At(int(settingsAbout)))
	if state.settingsCategory != settingsAbout {
		t.Fatalf("pressing About opened category %d", state.settingsCategory)
	}
}

func TestSettingsNavAboutShowsTheIconInItsColorAndUpdatesShowTheTag(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setIconColor(iconViolet)
	state.Click(hitSettings)
	_, texts := paintedTexts(state)
	if contains(texts, state.messages.About.NewVersion) {
		t.Fatal("the new-version tag shows with no update out")
	}
	state.update.release.Version, state.update.available = "9.9.9", true
	canvas, texts := paintedTexts(state)
	if !contains(texts, state.messages.About.NewVersion) {
		t.Fatalf("no new-version tag while an update is out: %q", texts)
	}
	updates, _ := hitByID(canvas, hitSettingsCategoryList.At(int(settingsUpdates)))
	if updates.Hint != state.messages.About.NewVersion {
		t.Fatalf("Updates's hint = %q, want the tag", updates.Hint)
	}
	about, _ := hitByID(canvas, hitSettingsCategoryList.At(int(settingsAbout)))
	if about.Hint != "" {
		t.Fatalf("About's hint = %q, want none; updates are on their own page", about.Hint)
	}
	icon := iconViolet.previewBitmap().ID
	drawn := false
	for _, image := range canvas.Images() {
		if image.Bitmap.ID == icon && image.Bounds.Y >= about.Bounds.Y && image.Bounds.Y < about.Bounds.Y+about.Bounds.Height {
			drawn = true
		}
	}
	if !drawn {
		t.Fatal("About does not show the icon in the chosen color")
	}
	// Skipping the version takes the tag away.
	state.update.skipped = "9.9.9"
	if _, texts = paintedTexts(state); contains(texts, state.messages.About.NewVersion) {
		t.Fatal("the tag stays for a skipped version")
	}
}

// settingsNavEntryWhole reports whether a category's entry is painted whole
// inside the list: a hit the list has clipped is shorter than an entry.
func settingsNavEntryWhole(t *testing.T, state *State, canvas *gfx.Canvas, category settingsCategory) {
	t.Helper()
	hit, ok := hitByID(canvas, hitSettingsCategoryList.At(int(category)))
	if !ok || hit.Offscreen || math.Abs(float64(hit.Bounds.Height-settingsNavEntryHeight)) > 0.5 {
		t.Fatalf("category %d is not whole in the list: ok %v, offscreen %v, bounds %v, list %v", category, ok, hit.Offscreen, hit.Bounds, state.settings.navRect)
	}
}

func TestSettingsNavRevealsAnEntryPastTheDividers(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	size := gfx.Size{Width: 1000, Height: 320}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	if hit, _ := hitByID(&canvas, hitSettingsCategoryList.At(int(settingsBackup))); !hit.Offscreen {
		t.Fatalf("Backup %v is already in view; the window is too tall for the test", hit.Bounds)
	}
	state.selectSettingsCategory(settingsBackup)
	canvas.Reset()
	state.Paint(&canvas, size)
	settingsNavEntryWhole(t, state, &canvas, settingsBackup)
}

func TestSettingsNavLeavingASearchRevealsTheCategoryItOpened(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	size := gfx.Size{Width: 1000, Height: 420}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	typeInto(state, hitSettingsSearch, state.messages.Tools.BackupExportRow)
	canvas.Reset()
	state.Paint(&canvas, size)
	if state.settings.count != 1 {
		t.Fatalf("the search found %d settings, want the one", state.settings.count)
	}
	// A single match leaves the results no room to scroll; opening it must
	// still bring the category's entry into view.
	state.openSettingsResult()
	canvas.Reset()
	state.Paint(&canvas, size)
	if state.settingsCategory != settingsBackup || state.settingsSearching() {
		t.Fatalf("category %d, searching %v", state.settingsCategory, state.settingsSearching())
	}
	settingsNavEntryWhole(t, state, &canvas, settingsBackup)
}

func TestSettingsNavKeyboardFocusBringsTheEntryIntoView(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	var invalidator app.Invalidator
	view, err := headless.Open(state.WindowConfig(app.Config{
		Title: "Motty", Width: 1000, Height: 320, Tree: Tree(),
		Paint: state.Paint, OnKey: state.Key, OnPointer: state.Pointer, OnScroll: state.Scroll, OnResize: state.Resize,
		Invalidator: &invalidator,
	}), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	driver := view.Driver()
	id := hitSettingsCategoryList.At(int(settingsBackup))
	if _, ok := hitByIDSnapshot(view.Snapshot().Hits, id); ok {
		t.Fatal("Backup is already in view; the window is too tall for the test")
	}
	search, _ := hitByIDSnapshot(view.Snapshot().Hits, hitSettingsSearch)
	if err := driver.Click(search.Bounds.X+search.Bounds.Width/2, search.Bounds.Y+search.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	reached := false
	for range 30 {
		if err := driver.Key(gfx.KeyTab, 0); err != nil {
			t.Fatal(err)
		}
		if view.Snapshot().Focused == id {
			reached = true
			break
		}
	}
	if !reached {
		t.Fatalf("Tab never reached Backup (last focus %v)", view.Snapshot().Focused)
	}
	if err := view.Settle(50*time.Millisecond, time.Second); err != nil {
		t.Fatal(err)
	}
	hit, ok := hitByIDSnapshot(view.Snapshot().Hits, id)
	list := state.settings.navRect
	defer func() {
		// The focus stays on the entry; the wheel still moves the list.
		before := state.settings.navScroll
		if err := driver.Scroll(gfx.ScrollEvent{X: list.X + 20, Y: list.Y + 20, DeltaY: -60, Precise: true}); err != nil {
			t.Fatal(err)
		}
		if err := view.Settle(50*time.Millisecond, time.Second); err != nil {
			t.Fatal(err)
		}
		if state.settings.navScroll >= before {
			t.Fatalf("the wheel did not move the list off the focused entry: %v then %v", before, state.settings.navScroll)
		}
	}()
	if !ok || math.Abs(float64(hit.Bounds.Height-settingsNavEntryHeight)) > 0.5 {
		t.Fatalf("focused Backup is not whole in the list: ok %v, offscreen %v, bounds %v, list %v", ok, hit.Offscreen, hit.Bounds, list)
	}
}

func TestSettingsNavEntriesScrolledUnderTheFootTakeNoPress(t *testing.T) {
	for _, query := range []string{"", "e"} {
		height := float32(320)
		if query != "" {
			height = 340 // the results are taller rows; cut the third one
		}
		state := newTestState(t, testOptions(t))
		state.setLanguage(i18n.English)
		state.Click(hitSettings)
		size := gfx.Size{Width: 1000, Height: height}
		var canvas gfx.Canvas
		state.Paint(&canvas, size)
		if query != "" {
			typeInto(state, hitSettingsSearch, query)
			canvas.Reset()
			state.Paint(&canvas, size)
		}
		about, ok := hitByID(&canvas, hitSettingsCategoryList.At(int(settingsAbout)))
		if !ok {
			t.Fatalf("query %q: About has no entry", query)
		}
		list := state.settings.navRect
		crossing := false
		for _, hit := range canvas.Hits() {
			inList := hit.ID.Scope() == hitSettingsCategoryList || hit.ID.Scope() == hitSettingsResultList
			if !inList || hit.ID == about.ID || hit.Offscreen {
				continue
			}
			b := hit.Bounds
			if b.Y+b.Height > list.Y+list.Height+0.5 {
				t.Fatalf("query %q: %v reaches under the list's end %v", query, b, list.Y+list.Height)
			}
			whole := settingsNavEntryHeight
			if hit.ID.Scope() == hitSettingsResultList {
				whole = settingsNavResultHeight()
			}
			if b.Y+b.Height > list.Y+list.Height-0.5 && b.Height < whole-0.5 {
				crossing = true // a row the list's end cut short
			}
		}
		if !crossing {
			t.Fatalf("query %q: no row was cut at the list's end; the window is too tall for the test", query)
		}
		if about.Bounds.Y < list.Y+list.Height-0.5 {
			t.Fatalf("query %q: About %v starts inside the list %v", query, about.Bounds, list)
		}
	}
}

func TestSettingsNavKeepsRoomForUpdatesNameBesideTheTag(t *testing.T) {
	// In a real window wide enough for the column's full width, at either
	// scale, the tag's words show beside Updates's name in every language.
	for _, language := range []i18n.Language{i18n.English, i18n.Chinese, i18n.TraditionalChinese} {
		for _, scale := range []float64{1, 2} {
			for _, width := range []int{1100, 1280, 1600, 2400} {
				state := newTestState(t, testOptions(t))
				state.setLanguage(language)
				state.update.release.Version, state.update.available = "9.9.9", true
				state.Click(hitSettings)
				var invalidator app.Invalidator
				view, err := headless.Open(state.WindowConfig(app.Config{
					Title: "Motty", Width: width, Height: 700, Tree: Tree(),
					Paint: state.Paint, OnKey: state.Key, OnPointer: state.Pointer, OnScroll: state.Scroll, OnResize: state.Resize,
					Invalidator: &invalidator,
				}), nil, headless.Options{Scale: scale})
				if err != nil {
					t.Fatal(err)
				}
				if err := view.Settle(50*time.Millisecond, time.Second); err != nil {
					t.Fatal(err)
				}
				// What is drawn, after clipping: a tag pushed out of the entry
				// would still be among the painted texts.
				labels := view.Snapshot().Labels
				view.Close()
				name, tag := false, false
				for _, label := range labels {
					name = name || label.Value == state.messages.Tools.CatUpdates
					tag = tag || label.Value == state.messages.About.NewVersion
				}
				if !name || !tag {
					t.Errorf("%v, %dpx at %vx: Updates's name shown %v, the tag's words shown %v", language, width, scale, name, tag)
				}
			}
		}
	}

	// A column too narrow for the words shows a dot instead. Under the pointer
	// it is Updates, whose hint names the tag in the window's tooltip, and a
	// press on it opens Updates; Updates's name stays whole.
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.update.release.Version, state.update.available = "9.9.9", true
	state.Click(hitSettings)
	var invalidator app.Invalidator
	view, err := headless.Open(state.WindowConfig(app.Config{
		Title: "Motty", Width: 900, Height: 700, Tree: Tree(),
		Paint: state.Paint, OnKey: state.Key, OnPointer: state.Pointer, OnScroll: state.Scroll, OnResize: state.Resize,
		Invalidator: &invalidator,
	}), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	if err := view.Settle(50*time.Millisecond, time.Second); err != nil {
		t.Fatal(err)
	}
	labels := func() []string {
		var values []string
		for _, label := range view.Snapshot().Labels {
			values = append(values, label.Value)
		}
		return values
	}
	if words := labels(); contains(words, state.messages.About.NewVersion) || !contains(words, state.messages.Tools.CatUpdates) {
		t.Fatalf("the narrow column draws %q", words)
	}
	updates, ok := hitByIDSnapshot(view.Snapshot().Hits, hitSettingsCategoryList.At(int(settingsUpdates)))
	if !ok || updates.Hint != state.messages.About.NewVersion {
		t.Fatalf("Updates (found %v) has the hint %q", ok, updates.Hint)
	}
	var dot app.Primitive
	for _, fill := range view.Snapshot().Primitives {
		if fill.Color == state.pal.success && math.Abs(float64(fill.Bounds.Width-8)) < 0.5 && math.Abs(float64(fill.Bounds.Height-8)) < 0.5 {
			dot = fill
		}
	}
	if dot.Bounds.Width == 0 {
		t.Fatal("the narrow column draws no dot")
	}
	x, y := dot.Bounds.X+dot.Bounds.Width/2, dot.Bounds.Y+dot.Bounds.Height/2
	if err := view.Driver().Move(x, y); err != nil {
		t.Fatal(err)
	}
	if err := view.Wait(components.HoverTooltipDelay + 100*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if !contains(labels(), state.messages.About.NewVersion) {
		t.Fatalf("resting on the dot shows no %q tooltip: %q", state.messages.About.NewVersion, labels())
	}
	if err := view.Driver().Click(x, y); err != nil {
		t.Fatal(err)
	}
	if state.settingsCategory != settingsUpdates {
		t.Fatalf("a press on the dot opened category %d", state.settingsCategory)
	}
}

func TestSettingsSearchListsTheCategoriesInTheOrderTheListShowsThem(t *testing.T) {
	state := newTestState(t, testOptions(t))
	rank := map[settingsCategory]int{}
	for _, entries := range settingsNavGroups {
		for _, category := range entries {
			rank[category] = len(rank)
		}
	}
	rank[settingsAbout] = len(rank)
	last := -1
	state.eachSettingsEntry(func(entry settingsEntry) {
		if rank[entry.category] < last {
			t.Fatalf("%q of category %d is listed after a later category", entry.label, entry.category)
		}
		last = rank[entry.category]
	})
}

func textsOf(canvas *gfx.Canvas) []string {
	var texts []string
	for _, text := range canvas.Texts() {
		texts = append(texts, text.Value)
	}
	return texts
}

func TestSettingsNavEmptyingTheSearchRevealsTheCategoryItLeftOn(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	size := gfx.Size{Width: 1000, Height: 320}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	typeInto(state, hitSettingsSearch, state.messages.Tools.BackupExportRow)
	canvas.Reset()
	state.Paint(&canvas, size)
	state.moveSettingsResult(1)
	canvas.Reset()
	state.Paint(&canvas, size)
	if state.settingsCategory != settingsBackup {
		t.Fatalf("previewing the match opened category %d", state.settingsCategory)
	}
	// Select all and delete: the box empties without its clear button.
	box := &state.settings.search
	box.ReplaceRange(text.Range{Start: 0, End: box.RuneCount()}, "")
	for range 2 {
		canvas.Reset()
		state.Paint(&canvas, size)
	}
	if state.settingsSearching() || state.settings.locateSticky {
		t.Fatalf("searching %v, ring kept %v after the box was emptied", state.settingsSearching(), state.settings.locateSticky)
	}
	settingsNavEntryWhole(t, state, &canvas, settingsBackup)
}

func TestSettingsNavRevealInAListShorterThanAnEntrySettles(t *testing.T) {
	state := newTestState(t, testOptions(t))
	view := &state.settings
	view.navView = 20
	view.navScroll = 5
	if !state.revealSettingsNavEntry(0) || view.navScroll != 0 {
		t.Fatalf("scroll %v; an entry taller than the list shows its top", view.navScroll)
	}
	if state.revealSettingsNavEntry(0) {
		t.Fatal("revealing the same entry again moved the list")
	}
}

// openSettingsNavSession opens settings in a headless window of the given
// height, with the keyboard in the search box.
func openSettingsNavSession(t *testing.T, height int) (*State, *headless.Session) {
	t.Helper()
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	var invalidator app.Invalidator
	view, err := headless.Open(state.WindowConfig(app.Config{
		Title: "Motty", Width: 1000, Height: height, Tree: Tree(),
		Paint: state.Paint, OnKey: state.Key, OnPointer: state.Pointer, OnScroll: state.Scroll, OnResize: state.Resize,
		Invalidator: &invalidator,
	}), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { view.Close() })
	search, _ := hitByIDSnapshot(view.Snapshot().Hits, hitSettingsSearch)
	if err := view.Driver().Click(search.Bounds.X+search.Bounds.Width/2, search.Bounds.Y+search.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	return state, view
}

func settingsNavTabTo(t *testing.T, view *headless.Session, id gfx.ID, modifiers gfx.Modifiers) {
	t.Helper()
	for range 30 {
		if err := view.Driver().Key(gfx.KeyTab, modifiers); err != nil {
			t.Fatal(err)
		}
		if view.Snapshot().Focused == id {
			if err := view.Settle(50*time.Millisecond, time.Second); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatalf("Tab never reached %v (last focus %v)", id, view.Snapshot().Focused)
}

func settingsNavFocusedWhole(t *testing.T, state *State, view *headless.Session, id gfx.ID) {
	t.Helper()
	hit, ok := hitByIDSnapshot(view.Snapshot().Hits, id)
	if !ok || math.Abs(float64(hit.Bounds.Height-settingsNavEntryHeight)) > 0.5 {
		t.Fatalf("focused entry is not whole in the list: ok %v, bounds %v, list %v", ok, hit.Bounds, state.settings.navRect)
	}
}

func TestSettingsNavFocusComingBackFromAboutBringsTheEntryIntoView(t *testing.T) {
	state, view := openSettingsNavSession(t, 320)
	backup, about := hitSettingsCategoryList.At(int(settingsBackup)), hitSettingsCategoryList.At(int(settingsAbout))
	settingsNavTabTo(t, view, backup, 0)
	settingsNavTabTo(t, view, about, 0)
	list := state.settings.navRect
	if err := view.Driver().Scroll(gfx.ScrollEvent{X: list.X + 20, Y: list.Y + 20, DeltaY: -2000, Precise: true}); err != nil {
		t.Fatal(err)
	}
	if err := view.Settle(50*time.Millisecond, time.Second); err != nil {
		t.Fatal(err)
	}
	if state.settings.navScroll != 0 {
		t.Fatalf("the list did not scroll to its top: %v", state.settings.navScroll)
	}
	settingsNavTabTo(t, view, backup, gfx.ModifierShift)
	settingsNavFocusedWhole(t, state, view, backup)
}

func TestSettingsNavShorterListKeepsTheFocusedEntryInView(t *testing.T) {
	state, view := openSettingsNavSession(t, 420)
	backup := hitSettingsCategoryList.At(int(settingsBackup))
	settingsNavTabTo(t, view, backup, 0)
	settingsNavFocusedWhole(t, state, view, backup)
	if err := view.Resize(1000, 320); err != nil {
		t.Fatal(err)
	}
	if err := view.Settle(50*time.Millisecond, time.Second); err != nil {
		t.Fatal(err)
	}
	settingsNavFocusedWhole(t, state, view, backup)
}

func TestSettingsNavShorterListKeepsAPressedEntryInView(t *testing.T) {
	state, view := openSettingsNavSession(t, 640)
	backup := hitSettingsCategoryList.At(int(settingsBackup))
	hit, ok := hitByIDSnapshot(view.Snapshot().Hits, backup)
	if !ok {
		t.Fatal("Backup is not in view at 640")
	}
	if err := view.Driver().Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	// Shorter in two steps, the second leaving the list little room.
	for _, height := range []int{420, 320} {
		if err := view.Resize(1000, height); err != nil {
			t.Fatal(err)
		}
		if err := view.Settle(50*time.Millisecond, time.Second); err != nil {
			t.Fatal(err)
		}
	}
	if view.Snapshot().Focused != backup {
		t.Fatalf("the press left the focus on %v", view.Snapshot().Focused)
	}
	settingsNavFocusedWhole(t, state, view, backup)
}

func TestSettingsLongDescriptionGrowsWithInterfaceText(t *testing.T) {
	state := newTestState(t, testOptions(t))
	defer state.setInterfaceTextSize(state.interfaceTextSize)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	state.selectSettingsTab(settingsTabTerminalDisplay)
	const words = "Multiline setting description"
	state.messages.SettingsTerminalCommandBlocksDescription = words + "\n" + words + "\n" + words
	var previous float32
	for _, size := range []interfaceTextSize{interfaceTextSizeDefault, interfaceTextSizeMax} {
		state.setInterfaceTextSize(size)
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1400, Height: 5000})
		var lines []gfx.Rect
		var next gfx.Rect
		for _, text := range canvas.Texts() {
			if text.Value == words {
				lines = append(lines, text.Bounds)
			}
			if text.Value == state.messages.Tools.IntenseRow {
				next = text.Bounds
			}
		}
		if len(lines) != 3 {
			t.Fatalf("size %d: description lines %v", size, lines)
		}
		step := lines[1].Y - lines[0].Y
		if step <= previous || lines[0].Bottom() > lines[1].Y+0.01 || lines[1].Bottom() > lines[2].Y+0.01 || lines[2].Bottom() > next.Y {
			t.Fatalf("size %d: description %v, next setting %v", size, lines, next)
		}
		previous = step
	}
}

func TestZoomResetReturnsToConfiguredTerminalFontSize(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	state.selectSettingsTab(settingsTabTerminalDisplay)
	for range 7 {
		state.Click(hitSettingsFontSizeUp)
	}
	if state.terminalFontSize != 20 {
		t.Fatalf("configured terminal font size = %v, want 20", state.terminalFontSize)
	}
	state.zoomTerminal(2, false)
	if state.terminalFontSize != 22 {
		t.Fatalf("zoomed terminal font size = %v, want 22", state.terminalFontSize)
	}
	state.zoomTerminal(0, true)
	if state.terminalFontSize != 20 || state.fontSizeLabel() != "20 pt" {
		t.Fatalf("reset terminal font size = %v (%q), want the configured 20 pt", state.terminalFontSize, state.fontSizeLabel())
	}
	state.zoomTerminal(2, false)
	state.save()
	restarted := newTestState(t, options)
	restarted.zoomTerminal(0, true)
	if restarted.terminalFontSize != 20 {
		t.Fatalf("reset after restart = %v, want the configured 20", restarted.terminalFontSize)
	}
}

func TestTerminalFontSizeBaseStaysInSyncAcrossSettingsPaths(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	state.selectSettingsTab(settingsTabTerminalDisplay)
	for range 7 {
		state.Click(hitSettingsFontSizeUp)
	}
	if state.terminalFontSizeBase != 20 || state.terminalFontSize != 20 {
		t.Fatalf("configured size = %v / %v, want 20 / 20", state.terminalFontSizeBase, state.terminalFontSize)
	}
	// A zoom changes the running size only; the settings row keeps showing the
	// configured size that Ctrl+0 returns to.
	state.zoomTerminal(2, false)
	if state.terminalFontSize != 22 || state.fontSizeLabel() != "20 pt" {
		t.Fatalf("zoomed size = %v (%q), want 22 with the row still at 20 pt", state.terminalFontSize, state.fontSizeLabel())
	}
	// The stepper edits the configured size, not the temporary zoom.
	state.Click(hitSettingsFontSizeDown)
	if state.terminalFontSizeBase != 19 || state.terminalFontSize != 19 || state.fontSizeLabel() != "19 pt" {
		t.Fatalf("after stepper: base=%v current=%v label=%q, want 19 / 19 / 19 pt", state.terminalFontSizeBase, state.terminalFontSize, state.fontSizeLabel())
	}
	// Restoring the page's defaults drops the configured size too, so Ctrl+0
	// returns to the built-in default instead of the old configured size.
	state.restoreSettingsDefaults(settingsTerminal, settingsTabTerminalDisplay)
	if state.terminalFontSizeBase != terminalFontSizeDefault || state.terminalFontSize != terminalFontSizeDefault {
		t.Fatalf("after restore defaults: base=%v current=%v, want %v", state.terminalFontSizeBase, state.terminalFontSize, terminalFontSizeDefault)
	}
	state.zoomTerminal(2, false)
	state.zoomTerminal(0, true)
	if state.terminalFontSize != terminalFontSizeDefault {
		t.Fatalf("Ctrl+0 after restore defaults = %v, want %v", state.terminalFontSize, terminalFontSizeDefault)
	}
	// A write through the AI settings tool sets the configured size as well.
	var row aiPreference
	for _, item := range publicPreferences(state, &state.pristine, false, state.ai.settings) {
		if item.id == "terminal_font_size" {
			row = item
			break
		}
	}
	if row.id == "" {
		t.Fatal("missing terminal_font_size preference")
	}
	apply, err := preparePreference(state, row, float64(18), context.Background())
	if err != nil || apply == nil {
		t.Fatalf("prepare terminal_font_size: apply=%t err=%v", apply != nil, err)
	}
	apply()
	if state.terminalFontSizeBase != 18 || state.terminalFontSize != 18 {
		t.Fatalf("after AI write: base=%v current=%v, want 18 / 18", state.terminalFontSizeBase, state.terminalFontSize)
	}
	state.zoomTerminal(2, false)
	state.zoomTerminal(0, true)
	if state.terminalFontSize != 18 {
		t.Fatalf("Ctrl+0 after AI write = %v, want 18", state.terminalFontSize)
	}
}
