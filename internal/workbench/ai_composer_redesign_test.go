package workbench

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/text"
	"motty/internal/ai/agent"
	"motty/internal/ai/reasoning"
	"motty/internal/ai/risk"
	"motty/internal/ai/store"
	"motty/internal/i18n"
)

func TestAIComposerAutonomyRulesWrapWithoutTruncation(t *testing.T) {
	for _, language := range []i18n.Language{i18n.English, i18n.Chinese, i18n.TraditionalChinese} {
		for _, pal := range []*palette{&darkPalette, &lightPalette} {
			for _, selected := range []risk.Level{risk.Medium, risk.High} {
				t.Run(fmt.Sprintf("%v/dark=%v/selected=%v", language, pal.dark, selected), func(t *testing.T) {
					state, _ := panelState(t, quietModel{})
					withReasoningAndStandardModels(t, state)
					state.language, state.messages = language, i18n.For(language)
					state.pal, state.theme = pal, pal.theme()
					state.ai.panelWidth = aiPanelMin
					state.setAIMode(agent.ModeAgent)
					state.aiSetAutoUpTo(selected)
					state.setAIPanelOpen(true)
					view := openWorkbenchHeadless(t, state)
					clickSnapshotHit(t, view, hitAIAutoScope)

					m := state.messages.AIPanel
					rules := []struct {
						id          gfx.ID
						title, text string
					}{
						{hitAIAutoChoiceAsk, m.ModeAskOnly, m.ModeAskDesc},
						{hitAIAutoChoiceLow, m.RiskLow, m.AutoScopeLowDesc},
						{hitAIAutoChoiceMedium, m.RiskMedium, m.AutoScopeMediumDesc},
						{hitAIAutoChoiceHigh, m.RiskHigh, m.AutoScopeHighDesc},
					}
					snapshot := view.Snapshot()
					compact := func(value string) string { return strings.Join(strings.Fields(value), "") }
					for _, rule := range rules {
						row, ok := hitByIDSnapshot(snapshot.Hits, rule.id)
						if !ok || row.Offscreen || row.Bounds.Y < 0 || row.Bounds.Y+row.Bounds.Height > float32(snapshot.Height) {
							t.Fatalf("%q is not fully visible: %+v", rule.title, row)
						}
						var description strings.Builder
						for _, text := range snapshot.Texts {
							if text.Value == rule.title || !pointInRect(text.Bounds.X, text.Bounds.Y, row.Bounds) {
								continue
							}
							if text.Bounds.X+text.Bounds.Width > row.Bounds.X+row.Bounds.Width+0.5 ||
								text.Bounds.Y+text.Bounds.Height > row.Bounds.Y+row.Bounds.Height+0.5 {
								t.Fatalf("%q overflows its row: text=%+v row=%+v", rule.title, text.Bounds, row.Bounds)
							}
							description.WriteString(text.Value)
						}
						if got := compact(description.String()); got != compact(rule.text) {
							t.Fatalf("%q rule is truncated: got %q, want %q", rule.title, description.String(), rule.text)
						}
					}
				})
			}
		}
	}
}

func TestAIComposerAutonomyNativeTypeahead(t *testing.T) {
	state, _ := panelState(t, quietModel{})
	withReasoningAndStandardModels(t, state)
	state.language, state.messages = i18n.English, i18n.For(i18n.English)
	state.setAIMode(agent.ModeAgent)
	state.aiSetAutoUpTo(risk.Low)
	state.setAIPanelOpen(true)
	now := time.Second
	state.options.Now = func() time.Duration { return now }
	var invalidator app.Invalidator
	view, err := headless.Open(state.WindowConfig(app.Config{
		Title: "Motty", Width: 1400, Height: 900, Tree: Tree(),
		Paint: state.Paint, OnKey: state.Key, OnShortcut: state.Shortcut,
		OnPointer: state.Pointer, OnScroll: state.Scroll, OnResize: state.Resize,
		Invalidator: &invalidator,
	}), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	key := func(key gfx.Key) {
		t.Helper()
		if err := view.Driver().Key(key, 0); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
	}
	typed := func(letter rune, modifiers gfx.Modifiers, want gfx.ID) {
		t.Helper()
		before := view.Snapshot().Focused
		// Printable keys reach native windows through OnShortcut, not OnKey.
		handled, err := view.Driver().ShortcutChord(modifiers, letter)
		if err != nil {
			t.Fatal(err)
		}
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
		if got := view.Snapshot().Focused; got != want {
			t.Fatalf("typing %q focused %v, want %v (before=%v handled=%v open=%v)", letter, got, want, before, handled, state.ai.panel.autoMenu)
		}
		if state.aiAutoUpTo() != risk.Low || !state.ai.panel.autoMenu {
			t.Fatalf("typeahead committed a permission: scope=%v open=%v", state.aiAutoUpTo(), state.ai.panel.autoMenu)
		}
	}
	clickSnapshotHit(t, view, hitAIAutoScope)
	typed('m', 0, hitAIAutoChoiceMedium)
	typed('e', 0, hitAIAutoChoiceMedium) // a multi-letter prefix
	now += time.Second
	typed('h', 0, hitAIAutoChoiceHigh) // a pause starts a new prefix
	key(gfx.KeyEscape)
	if state.ai.panel.autoMenu {
		t.Fatal("Escape did not dismiss the autonomy popover")
	}
	clickSnapshotHit(t, view, hitAIAutoScope)
	typed('h', 0, hitAIAutoChoiceHigh) // reopening resets the previous prefix
	typed('h', 0, hitAIAutoChoiceHigh) // repeated initials keep matching
	key(gfx.KeyEscape)
	clickSnapshotHit(t, view, hitAIAutoScope)
	typed('M', gfx.ModifierShift, hitAIAutoChoiceMedium)
	key(gfx.KeySpace) // Space during a prefix must not activate the permission.
	if !state.ai.panel.autoMenu || state.aiAutoUpTo() != risk.Low {
		t.Fatal("Space in a search prefix activated a permission")
	}
	key(gfx.KeyEnter)
	if state.aiAutoUpTo() != risk.Medium || state.ai.panel.autoMenu {
		t.Fatalf("Enter after typeahead: scope=%v open=%v", state.aiAutoUpTo(), state.ai.panel.autoMenu)
	}
	if got := view.Snapshot().Focused; got != hitAIAutoScope {
		t.Fatalf("activation returned focus to %v, want trigger", got)
	}
}

func TestAIComposerPopoversDismissAndReopen(t *testing.T) {
	for _, picker := range []string{"autonomy", "reasoning", "models"} {
		for _, dismiss := range []string{"escape", "outside"} {
			t.Run(picker+"/"+dismiss, func(t *testing.T) {
				state, _ := panelState(t, quietModel{})
				withReasoningAndStandardModels(t, state)
				state.setAIPanelOpen(true)
				view := openWorkbenchHeadless(t, state)
				trigger := hitAIModelChip
				if picker == "autonomy" {
					trigger = hitAIAutoScope
				}
				open := func() {
					t.Helper()
					clickSnapshotHit(t, view, trigger)
					if picker == "models" {
						clickSnapshotHit(t, view, hitAIModelPickerOpen)
					}
					if !state.aiMenuOpen() {
						t.Fatal("popover did not open")
					}
				}
				open()
				if dismiss == "escape" {
					if err := view.Driver().Key(gfx.KeyEscape, 0); err != nil {
						t.Fatal(err)
					}
				} else if err := view.Click(8, 400); err != nil {
					t.Fatal(err)
				}
				if err := view.Rest(); err != nil {
					t.Fatal(err)
				}
				if state.aiMenuOpen() || state.ai.panel.modelPickerView {
					t.Fatal("dismissal left the popover open")
				}
				if dismiss == "escape" && view.Snapshot().Focused != trigger {
					t.Fatalf("Escape restored focus to %v, want %v", view.Snapshot().Focused, trigger)
				}
				open()
			})
		}
	}
}

func TestAIReasoningSliderZeroAllocBoundsAndIdleRest(t *testing.T) {
	bounds := gfx.Rect{X: 12, Y: 10, Width: 224, Height: aiSliderHeight}
	focusID := gfx.Item(901)

	t.Run("non-zero level rests without scheduling frames after transition settles", func(t *testing.T) {
		var canvas gfx.Canvas
		var slider aiReasoningSliderState
		now := 100 * time.Millisecond
		canvas.SetClock(func() time.Duration { return now })
		paintFrame := func(idx int, dragging bool) {
			canvas.Reset()
			canvas.BeginFrame()
			paintAIReasoningSlider(&canvas, &darkPalette, focusID, bounds, 5, idx, dragging, &slider)
			canvas.EndFrame()
		}

		// Initial settled paint on non-zero level should not continuously redraw.
		paintFrame(2, false)
		if canvas.Animating() {
			t.Fatal("initial settled non-zero level scheduled animation frames")
		}

		// Stepping to a higher non-zero level animates during the transition/burst.
		now += 16 * time.Millisecond
		paintFrame(4, false)
		if !canvas.Animating() {
			t.Fatal("step transition did not request animation frame")
		}

		// Advance frames until both progress interpolation and particle burst settle.
		for i := 0; i < 60; i++ {
			now += 32 * time.Millisecond
			paintFrame(4, false)
		}
		if canvas.Animating() {
			t.Fatalf("non-zero level kept requesting frames after settling (visualProgress=%v burst=%v)", slider.visualProgress, slider.burstEnergy)
		}
		if slider.visualProgress != 1 {
			t.Fatalf("settled visualProgress=%v, want 1", slider.visualProgress)
		}
	})

	t.Run("reduce motion and inactive window rest without frames", func(t *testing.T) {
		var canvas gfx.Canvas
		var slider aiReasoningSliderState
		now := 100 * time.Millisecond
		canvas.SetClock(func() time.Duration { return now })
		canvas.SetReduceMotion(true)
		canvas.BeginFrame()
		paintAIReasoningSlider(&canvas, &darkPalette, focusID, bounds, 5, 4, false, &slider)
		canvas.EndFrame()
		if slider.visualProgress != 1 || canvas.Animating() {
			t.Fatalf("reduce motion visualProgress=%v animating=%v", slider.visualProgress, canvas.Animating())
		}

		canvas.Reset()
		canvas.SetReduceMotion(false)
		canvas.SetWindowActive(false)
		now = 120 * time.Millisecond
		canvas.BeginFrame()
		paintAIReasoningSlider(&canvas, &darkPalette, focusID, bounds, 5, 3, true, &slider)
		canvas.EndFrame()
		if canvas.Animating() {
			t.Fatal("inactive window scheduled animation frames")
		}

		canvas.Reset()
		canvas.SetWindowActive(true)
		slider.Reset()
		now = 140 * time.Millisecond
		canvas.BeginFrame()
		paintAIReasoningSlider(&canvas, &darkPalette, focusID, bounds, 5, 0, false, &slider)
		canvas.EndFrame()
		if canvas.Animating() {
			t.Fatal("settled zero level scheduled animation frames")
		}
	})

	t.Run("particles stay inside track and paint allocates nothing", func(t *testing.T) {
		var canvas gfx.Canvas
		var slider aiReasoningSliderState
		now := 100 * time.Millisecond
		canvas.SetClock(func() time.Duration { return now })
		canvas.BeginFrame()
		paintAIReasoningSlider(&canvas, &darkPalette, focusID, bounds, 5, 4, true, &slider)
		canvas.EndFrame()
		if !canvas.Animating() {
			t.Fatal("actively dragged reasoning slider did not request next frame")
		}
		track := aiSliderTrackBounds(bounds)
		rects := canvas.Rectangles()
		if len(rects) < 8 {
			t.Fatalf("expected track, fill, particles, and thumb; got %d rectangles", len(rects))
		}
		// Last 2 rectangles belong to the elevated circular thumb.
		for i := 0; i < len(rects)-2; i++ {
			r := rects[i].Bounds
			if r.Y < track.Y-0.5 || r.Y+r.Height > track.Y+track.Height+0.5 {
				t.Fatalf("rectangle %d (%+v) overflowed track Y [%v, %v]", i, r, track.Y, track.Y+track.Height)
			}
		}

		paint := func() {
			canvas.Reset()
			now += 16 * time.Millisecond
			paintAIReasoningSlider(&canvas, &darkPalette, focusID, bounds, 5, 4, true, &slider)
		}
		paint()
		if allocs := testing.AllocsPerRun(50, paint); allocs != 0 {
			t.Fatalf("paintAIReasoningSlider allocated %v times per frame, want 0", allocs)
		}
	})
}

func withReasoningAndStandardModels(t testing.TB, state *State) {
	t.Helper()
	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SaveProvider(store.Provider{ID: "wb", Name: "workbuddy", Kind: store.KindOpenAI, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveModels("wb", []store.Model{
		{
			Name:    "deepseek-v4.1-flash",
			Enabled: true,
			Reasoning: &store.ReasoningConfig{
				Levels:  []string{reasoning.LevelNone, reasoning.LevelLow, reasoning.LevelMedium, reasoning.LevelHigh, reasoning.LevelXHigh},
				Default: reasoning.LevelMedium,
			},
		},
		{
			Name:              "gpt-4o-mini",
			Enabled:           true,
			ReasoningDisabled: true,
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.SetDefaultModel("wb", "deepseek-v4.1-flash"); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
}

// withManyProviderModels sets up three providers of five models each, the
// first one current, for the picker's folding.
func withManyProviderModels(t testing.TB, state *State) {
	t.Helper()
	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []struct{ id, name, prefix string }{{"pa", "Alpha", "alpha"}, {"pb", "Beta", "beta"}, {"pc", "Gamma", "gamma"}} {
		if err := db.SaveProvider(store.Provider{ID: p.id, Name: p.name, Kind: store.KindOpenAI, Enabled: true}); err != nil {
			t.Fatal(err)
		}
		var models []store.Model
		for i := range 5 {
			models = append(models, store.Model{Name: fmt.Sprintf("%s-%d", p.prefix, i), Enabled: true, ReasoningDisabled: true})
		}
		if err := db.SaveModels(p.id, models); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.SetDefaultModel("pa", "alpha-0"); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
}

// pickerRows names the model picker's rows: "#Provider" for a header, with
// a "+" when it is folded, and the model's name for a model.
func pickerRows(state *State) []string {
	providers := state.aiMenuProviders()
	var rows []string
	for _, ref := range state.ai.panel.modelPickerRows {
		p := providers[ref.providerIndex]
		if ref.header() {
			name := "#" + p.name
			if ref.collapsed {
				name += "+"
			}
			rows = append(rows, name)
			continue
		}
		rows = append(rows, p.models[ref.modelIndex].name)
	}
	return rows
}

func TestAIModelPickerFoldsProvidersUnderTheirHeaders(t *testing.T) {
	state, _ := panelState(t, quietModel{})
	withManyProviderModels(t, state)
	state.setAIPanelOpen(true)
	view := openWorkbenchHeadless(t, state)
	frame := func() {
		t.Helper()
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
	}
	key := func(k gfx.Key) {
		t.Helper()
		if err := view.Driver().Key(k, 0); err != nil {
			t.Fatal(err)
		}
		frame()
	}
	click := func(id gfx.ID) {
		t.Helper()
		for _, hit := range view.Snapshot().Hits {
			if hit.ID == id && hit.Bounds.Width > 0 {
				if err := view.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
					t.Fatal(err)
				}
				frame()
				return
			}
		}
		t.Fatalf("no hit %v", id)
	}
	row := func(name string) int {
		t.Helper()
		if i := slices.Index(pickerRows(state), name); i >= 0 {
			return i
		}
		t.Fatalf("no row %q in %q", name, pickerRows(state))
		return -1
	}
	open := func() {
		t.Helper()
		click(hitAIModelChip)
		if !state.ai.panel.modelPickerView {
			t.Fatal("a model without reasoning did not open the picker")
		}
	}
	open()
	if got := pickerRows(state); len(got) != 18 || got[0] != "#Alpha" || got[6] != "#Beta" || got[12] != "#Gamma" {
		t.Fatalf("rows = %q, want every provider open with its header", got)
	}

	// Clicking a header folds its provider: the next provider's header comes
	// right after it, and the folded state lasts until the picker reopens.
	click(hitAIModelPickerRow.At(row("#Alpha")))
	if got := pickerRows(state); got[0] != "#Alpha+" || got[1] != "#Beta" {
		t.Fatalf("after folding Alpha rows start %q", got[:2])
	}
	if state.ai.modelName != "alpha-0" || !state.ai.panel.modelMenu {
		t.Fatalf("clicking a header chose model %q, open %v: it must only fold", state.ai.modelName, state.ai.panel.modelMenu)
	}
	click(hitAIModelChip)
	open()
	if got := pickerRows(state); got[0] != "#Alpha+" || len(got) != 13 {
		t.Fatalf("reopened rows = %q, want Alpha still folded", got)
	}

	// From the search box Down walks headers and models, and passes over a
	// folded provider's models.
	state.ai.panel.modelPickerIndex = row("#Alpha+")
	key(gfx.KeyDown)
	if got := pickerRows(state)[state.ai.panel.modelPickerIndex]; got != "#Beta" {
		t.Fatalf("Down from folded Alpha highlighted %q, want Beta's header", got)
	}
	// Enter on a header folds it, and again opens it; the search box keeps
	// Left and Right for its caret.
	key(gfx.KeyEnter)
	if got := pickerRows(state); got[1] != "#Beta+" || got[2] != "#Gamma" {
		t.Fatalf("Enter on Beta's header left rows %q", got[:3])
	}
	key(gfx.KeyEnter)
	if got := pickerRows(state); got[1] != "#Beta" || got[2] != "beta-0" {
		t.Fatalf("Enter again on Beta's header left rows %q", got[:3])
	}

	// On a focused model row Left moves to its provider's header, Left there
	// folds it and Right opens it. Tab from the search box reaches the rows
	// in order.
	beta2 := row("beta-2")
	for range beta2 + 1 {
		key(gfx.KeyTab)
	}
	if got := view.Snapshot().Focused; got != hitAIModelPickerRow.At(beta2) {
		t.Fatalf("Tab focused %v, want beta-2's row %v", got, hitAIModelPickerRow.At(beta2))
	}
	key(gfx.KeyLeft)
	if got := view.Snapshot().Focused; got != hitAIModelPickerRow.At(row("#Beta")) {
		t.Fatalf("Left on beta-2 focused %v, want Beta's header", got)
	}
	key(gfx.KeyLeft)
	if got := pickerRows(state); got[1] != "#Beta+" {
		t.Fatalf("Left on Beta's header left rows %q", got[:3])
	}
	if got := view.Snapshot().Focused; got != hitAIModelPickerRow.At(1) {
		t.Fatalf("folding moved focus to %v, want Beta's header", got)
	}
	key(gfx.KeyRight)
	if got := pickerRows(state); got[1] != "#Beta" || got[2] != "beta-0" {
		t.Fatalf("Right on Beta's header left rows %q", got[:3])
	}
}

// A window delivers each key's release too, to the window route the search
// box's keys take. The release must not move the highlight again, nor fold a
// header back open in the same press.
func TestAIModelPickerSearchIgnoresKeyReleases(t *testing.T) {
	state, _ := panelState(t, quietModel{})
	withManyProviderModels(t, state)
	panel := &state.ai.panel
	state.aiBuildModelPickerRows(state.aiMenuProviders(), "")
	panel.modelPickerIndex = 0
	press := func(k gfx.Key) {
		t.Helper()
		for _, release := range []bool{false, true} {
			state.aiModelPickerKey(gfx.KeyEvent{Key: k, Release: release, Target: hitAIModelPickerSearch})
		}
	}
	press(gfx.KeyDown)
	if panel.modelPickerIndex != 1 {
		t.Fatalf("a press and release of Down moved the highlight to %d, want 1", panel.modelPickerIndex)
	}
	press(gfx.KeyUp)
	press(gfx.KeyEnter)
	if got := pickerRows(state); got[0] != "#Alpha+" {
		t.Fatalf("a press and release of Enter on Alpha's header left rows %q, want it folded", got[:2])
	}
	// Holding Enter repeats it: the header stays as the first press left it.
	for range 3 {
		state.aiModelPickerKey(gfx.KeyEvent{Key: gfx.KeyEnter, Repeat: true, Target: hitAIModelPickerSearch})
	}
	if got := pickerRows(state); got[0] != "#Alpha+" {
		t.Fatalf("holding Enter on Alpha's header left rows %q, want it still folded", got[:2])
	}
}

func TestAIModelPickerSearchOpensFoldedProvidersWithAMatch(t *testing.T) {
	state, _ := panelState(t, quietModel{})
	withManyProviderModels(t, state)
	state.setAIPanelOpen(true)
	view := openWorkbenchHeadless(t, state)
	frame := func() {
		t.Helper()
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
	}
	panel := &state.ai.panel
	panel.modelPickerCollapsed = map[string]bool{"pb": true, "pc": true}
	for _, hit := range view.Snapshot().Hits {
		if hit.ID == hitAIModelChip && hit.Bounds.Width > 0 {
			if err := view.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
				t.Fatal(err)
			}
			frame()
		}
	}
	if got := pickerRows(state); len(got) != 8 || got[6] != "#Beta+" || got[7] != "#Gamma+" {
		t.Fatalf("rows = %q, want Beta and Gamma folded", got)
	}
	search := func(q string) {
		t.Helper()
		panel.modelSearch = *text.NewEditor(q)
		frame()
	}

	// A search opens the folded provider it matches, and highlights the match.
	search("beta-3")
	if got := pickerRows(state); len(got) != 2 || got[0] != "#Beta" || got[1] != "beta-3" {
		t.Fatalf("searching beta-3 gave rows %q, want Beta opened with its match", got)
	}
	if panel.modelPickerIndex != 1 {
		t.Fatalf("highlighted row %d, want the match, not its header", panel.modelPickerIndex)
	}

	// Folding it during the search keeps it folded while the search changes.
	state.aiToggleModelPickerGroup(0)
	frame()
	search("beta")
	if got := pickerRows(state); len(got) != 1 || got[0] != "#Beta+" {
		t.Fatalf("after folding Beta in the search rows = %q, want it folded", got)
	}

	// After the search: Beta was folded by the user and stays folded; Gamma
	// was never matched and stays folded too. A new search may open Beta.
	search("")
	if got := pickerRows(state); got[6] != "#Beta+" || got[7] != "#Gamma+" {
		t.Fatalf("after the search rows = %q", got)
	}
	search("gamma-1")
	search("")
	if got := pickerRows(state); got[6] != "#Beta+" || got[7] != "#Gamma" || got[8] != "gamma-0" {
		t.Fatalf("a search that opened Gamma left rows %q, want Gamma open after it", got)
	}
}

func TestAIComposerUnifiedAutonomyMenuSwitchesModeAndRisk(t *testing.T) {
	state, _ := panelState(t, quietModel{})
	withReasoningAndStandardModels(t, state)
	state.setAIMode(agent.ModeAsk)
	state.setAIPanelOpen(true)

	view := openWorkbenchHeadless(t, state)

	clickHit := func(id gfx.ID) {
		t.Helper()
		for _, hit := range view.Snapshot().Hits {
			if hit.ID == id && hit.Bounds.Width > 0 {
				if err := view.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
					t.Fatal(err)
				}
				if err := view.Frame(); err != nil {
					t.Fatal(err)
				}
				return
			}
		}
		t.Fatalf("hit %v not found", id)
	}

	// Open unified autonomy menu from Ask mode and pick Medium risk -> switches to Agent + Medium.
	clickHit(hitAIAutoScope)
	if !state.ai.panel.autoMenu {
		t.Fatal("clicking unified autonomy trigger in Ask mode did not open menu")
	}
	row, ok := snapshotMenuHit(view, state.aiScopeName(risk.Medium))
	if !ok {
		t.Fatal("autonomy menu missing medium risk row")
	}
	if err := view.Click(row.Bounds.X+row.Bounds.Width/2, row.Bounds.Y+row.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	if state.ai.mode != agent.ModeAgent || state.aiAutoUpTo() != risk.Medium {
		t.Fatalf("mode=%v scope=%v, want Agent + Medium", state.ai.mode, state.aiAutoUpTo())
	}

	// Open again and switch back to Ask only.
	clickHit(hitAIAutoScope)
	askRow, ok := snapshotMenuHit(view, state.messages.AIPanel.ModeAskOnly)
	if !ok {
		t.Fatal("autonomy menu missing Ask-only row")
	}
	if err := view.Click(askRow.Bounds.X+askRow.Bounds.Width/2, askRow.Bounds.Y+askRow.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	if state.ai.mode != agent.ModeAsk {
		t.Fatalf("mode=%v after selecting Ask only, want Ask", state.ai.mode)
	}
}

func TestAIComposerUnifiedModelPopoverSliderAndModelPicker(t *testing.T) {
	state, _ := panelState(t, quietModel{})
	withReasoningAndStandardModels(t, state)
	state.setAIPanelOpen(true)

	view := openWorkbenchHeadless(t, state)

	findHit := func(id gfx.ID) (gfx.Hit, bool) {
		for _, hit := range view.Snapshot().Hits {
			if hit.ID == id && hit.Bounds.Width > 0 {
				return hit, true
			}
		}
		return gfx.Hit{}, false
	}

	findSliderHit := func() (gfx.Hit, bool) {
		wantID := state.ai.panel.reasoningSliderState.ID
		for _, hit := range view.Snapshot().Hits {
			if hit.Role == gfx.RoleSlider && hit.ID == wantID && hit.Bounds.Width > 0 {
				return hit, true
			}
		}
		return gfx.Hit{}, false
	}

	// 1. Click unified model pill -> opens popover in slider view.
	chip, ok := findHit(hitAIModelChip)
	if !ok {
		t.Fatal("unified model chip not painted")
	}
	if err := view.Click(chip.Bounds.X+chip.Bounds.Width/2, chip.Bounds.Y+chip.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	if !state.ai.panel.modelMenu || state.ai.panel.modelPickerView {
		t.Fatalf("modelMenu=%v modelPickerView=%v, want (true, false)", state.ai.panel.modelMenu, state.ai.panel.modelPickerView)
	}

	// 2. Click far right of ui.SliderBase -> sets reasoningEffort to xhigh.
	sliderHit, ok := findSliderHit()
	if !ok {
		t.Fatal("ui.SliderBase reasoning slider hit not found in popover")
	}
	// Popover must sit directly above and right-aligned with the model chip,
	// not shifted left of the chip's left edge.
	chipRight := chip.Bounds.X + chip.Bounds.Width
	sliderRight := sliderHit.Bounds.X + sliderHit.Bounds.Width
	if sliderRight < chip.Bounds.X+chip.Bounds.Width*0.5 || sliderRight > chipRight+20 {
		t.Fatalf("popover slider right=%v is not aligned above model chip [%v, %v]", sliderRight, chip.Bounds.X, chipRight)
	}
	if sliderHit.Bounds.Y+sliderHit.Bounds.Height > chip.Bounds.Y {
		t.Fatalf("popover slider bottom=%v overlaps model chip top=%v", sliderHit.Bounds.Y+sliderHit.Bounds.Height, chip.Bounds.Y)
	}
	if err := view.Click(sliderHit.Bounds.X+sliderHit.Bounds.Width-6, sliderHit.Bounds.Y+sliderHit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	if got := state.aiEffectiveReasoningEffort(); got != reasoning.LevelXHigh {
		t.Fatalf("effort after clicking right edge = %q, want %q", got, reasoning.LevelXHigh)
	}

	// 3. Click reset -> reverts to model default (medium).
	resetHit, ok := findHit(hitAIReasoningReset)
	if !ok {
		t.Fatal("reset effort button not found in popover")
	}
	if err := view.Click(resetHit.Bounds.X+resetHit.Bounds.Width/2, resetHit.Bounds.Y+resetHit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	if got := state.aiEffectiveReasoningEffort(); got != reasoning.LevelMedium {
		t.Fatalf("effort after reset = %q, want default %q", got, reasoning.LevelMedium)
	}

	// 4. Click model name trigger -> switches in-place to model picker view.
	openPickerHit, ok := findHit(hitAIModelPickerOpen)
	if !ok {
		t.Fatal("model picker trigger not found in popover")
	}
	if err := view.Click(openPickerHit.Bounds.X+openPickerHit.Bounds.Width/2, openPickerHit.Bounds.Y+openPickerHit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	if !state.ai.panel.modelPickerView {
		t.Fatal("clicking model trigger did not switch popover to model picker view")
	}

	// 5. Select non-reasoning model -> switches model and closes popover.
	var standardRow gfx.Hit
	foundStandard := false
	for _, hit := range view.Snapshot().Hits {
		if hit.ID.Scope() == hitAIModelPickerRow && hit.Label == "gpt-4o-mini" {
			standardRow, foundStandard = hit, true
			break
		}
	}
	if !foundStandard {
		t.Fatal("gpt-4o-mini row not found in model picker")
	}
	if err := view.Click(standardRow.Bounds.X+standardRow.Bounds.Width/2, standardRow.Bounds.Y+standardRow.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	if state.ai.modelName != "gpt-4o-mini" {
		t.Fatalf("selected model = %q, want gpt-4o-mini", state.ai.modelName)
	}
	if state.ai.panel.modelMenu {
		t.Fatal("selecting a non-reasoning model left popover open")
	}

	// 6. Re-open popover on standard model (opens directly in model picker)
	// and click "Manage models" -> must open assistant providers settings without panicking.
	chip, ok = findHit(hitAIModelChip)
	if !ok {
		t.Fatal("unified model chip not painted after model switch")
	}
	if err := view.Click(chip.Bounds.X+chip.Bounds.Width/2, chip.Bounds.Y+chip.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	settingsHit, ok := findHit(hitAIModelPickerSettings)
	if !ok {
		t.Fatal("manage models button not found in model picker popover")
	}
	if err := view.Click(settingsHit.Bounds.X+settingsHit.Bounds.Width/2, settingsHit.Bounds.Y+settingsHit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	if state.ai.panel.modelMenu {
		t.Fatal("manage models click left popover open")
	}
	if state.activeSection != sectionSettings || state.settingsCategory != settingsAssistant || state.settingsSubTab() != settingsTabAIProviders {
		t.Fatalf("manage models opened section=%v category=%v subtab=%v", state.activeSection, state.settingsCategory, state.settingsSubTab())
	}
}

func TestAIComposerAddMenuInsertsMentionAndDisablesUploadInAskMode(t *testing.T) {
	state, _ := panelState(t, quietModel{})
	withReasoningAndStandardModels(t, state)
	state.setAIMode(agent.ModeAsk)
	state.setAIPanelOpen(true)

	view := openWorkbenchHeadless(t, state)

	var addHit gfx.Hit
	found := false
	for _, hit := range view.Snapshot().Hits {
		if hit.ID == hitAIComposerAdd && hit.Bounds.Width > 0 {
			addHit, found = hit, true
			break
		}
	}
	if !found {
		t.Fatal("+ quick action button not found")
	}
	if err := view.Click(addHit.Bounds.X+addHit.Bounds.Width/2, addHit.Bounds.Y+addHit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	if !state.ai.panel.addMenu {
		t.Fatal("clicking + did not open quick action menu")
	}

	uploadRow, ok := snapshotMenuHit(view, state.messages.AIPanel.Upload)
	if !ok {
		t.Fatal("upload action missing from + menu")
	}
	if !uploadRow.Disabled {
		t.Fatal("upload action should be disabled in Ask mode")
	}

	mentionRow, ok := snapshotMenuHit(view, state.messages.AIPanel.ComposerMention)
	if !ok {
		t.Fatal("mention action missing from + menu")
	}
	if err := view.Click(mentionRow.Bounds.X+mentionRow.Bounds.Width/2, mentionRow.Bounds.Y+mentionRow.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	if got := state.ai.input.String(); got != "@" {
		t.Fatalf("composer input after mention click = %q, want \"@\"", got)
	}
}

func TestAIComposerPopoverKeyboardArrowNavigation(t *testing.T) {
	state, _ := panelState(t, quietModel{})
	withReasoningAndStandardModels(t, state)
	state.setAIMode(agent.ModeAsk)
	state.setAIPanelOpen(true)

	view := openWorkbenchHeadless(t, state)
	findHit := func(id gfx.ID) (gfx.Hit, bool) {
		for _, hit := range view.Snapshot().Hits {
			if hit.ID == id && hit.Bounds.Width > 0 {
				return hit, true
			}
		}
		return gfx.Hit{}, false
	}

	// 1. Autonomy popover: Down twice from Ask (0 -> 1 Low -> 2 Medium) + Enter.
	scopeChip, ok := findHit(hitAIAutoScope)
	if !ok {
		t.Fatal("autonomy trigger not found")
	}
	if err := view.Click(scopeChip.Bounds.X+scopeChip.Bounds.Width/2, scopeChip.Bounds.Y+scopeChip.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	for _, key := range []gfx.Key{gfx.KeyDown, gfx.KeyDown, gfx.KeyEnter} {
		if err := view.Driver().Key(key, 0); err != nil {
			t.Fatal(err)
		}
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
	}
	if state.ai.mode != agent.ModeAgent || state.aiAutoUpTo() != risk.Medium || state.ai.panel.autoMenu {
		t.Fatalf("after arrow+Enter autonomy: mode=%v scope=%v open=%v", state.ai.mode, state.aiAutoUpTo(), state.ai.panel.autoMenu)
	}

	// 2. Reasoning popover: opening focuses ui.SliderBase so ArrowRight steps effort natively.
	modelChip, ok := findHit(hitAIModelChip)
	if !ok {
		t.Fatal("model chip not found")
	}
	if err := view.Click(modelChip.Bounds.X+modelChip.Bounds.Width/2, modelChip.Bounds.Y+modelChip.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	if err := view.Driver().Key(gfx.KeyRight, 0); err != nil {
		t.Fatal(err)
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	if got := state.aiEffectiveReasoningEffort(); got != reasoning.LevelHigh {
		t.Fatalf("after ArrowRight in reasoning popover: effort=%q, want %q", got, reasoning.LevelHigh)
	}

	// 3. Model picker popover: ArrowDown + Enter switches from deepseek-v4.1-flash to gpt-4o-mini.
	openPicker, ok := findHit(hitAIModelPickerOpen)
	if !ok {
		t.Fatal("model picker trigger not found")
	}
	if err := view.Click(openPicker.Bounds.X+openPicker.Bounds.Width/2, openPicker.Bounds.Y+openPicker.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	for _, key := range []gfx.Key{gfx.KeyDown, gfx.KeyEnter} {
		if err := view.Driver().Key(key, 0); err != nil {
			t.Fatal(err)
		}
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
	}
	if state.ai.modelName != "gpt-4o-mini" {
		t.Fatalf("after ArrowDown+Enter in model picker: model=%q, want gpt-4o-mini", state.ai.modelName)
	}
}

// When the assistant is detached into its own window with the autonomy popover
// open, unconsumed keys (such as End and Enter) pressed in the main window must
// never leak into the detached assistant's popover and elevate execution risk.
func TestDetachedAssistantAutonomyPopoverIgnoresMainWindowKeys(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, _ *remoteWindowHost) {
		state, _, _ := newModuleWindowTestState(t, application)
		withReasoningAndStandardModels(t, state)
		state.language, state.messages = i18n.English, i18n.For(i18n.English)
		state.setAIMode(agent.ModeAgent)
		state.aiSetAutoUpTo(risk.Low)
		state.setAIPanelOpen(true)
		if !state.detachSidePanelAt(sidePanelAssistant, nil) {
			t.Fatal("the assistant panel did not detach")
		}
		win := state.moduleWindows.panels[sidePanelAssistant]
		if win == nil || win.closed {
			t.Fatal("the detached assistant window was not recorded")
		}

		var mainInvalidator app.Invalidator
		mainView, err := headless.Open(state.WindowConfig(app.Config{
			Title: "Motty", Width: 1200, Height: 800, Tree: Tree(),
			Paint: state.Paint, OnKey: state.Key, OnShortcut: state.Shortcut, OnPointer: state.Pointer, OnScroll: state.Scroll, OnResize: state.Resize,
			Invalidator: &mainInvalidator,
		}), nil, headless.Options{Scale: 1})
		if err != nil {
			t.Fatalf("headless.Open main window: %v", err)
		}
		defer mainView.Close()
		if err := mainView.Frame(); err != nil {
			t.Fatal(err)
		}

		detachedView, err := headless.Open(win.config(480, 760, nil), nil, headless.Options{Scale: 1})
		if err != nil {
			t.Fatalf("headless.Open detached assistant: %v", err)
		}
		defer detachedView.Close()
		if err := detachedView.Frame(); err != nil {
			t.Fatal(err)
		}

		// Open the autonomy popover inside the detached assistant window.
		var chip gfx.Hit
		found := false
		for _, hit := range detachedView.Snapshot().Hits {
			if hit.ID == hitAIAutoScope && hit.Bounds.Width > 0 {
				chip, found = hit, true
				break
			}
		}
		if !found {
			t.Fatal("detached assistant has no autonomy chip")
		}
		if err := detachedView.Click(chip.Bounds.X+chip.Bounds.Width/2, chip.Bounds.Y+chip.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := detachedView.Frame(); err != nil {
			t.Fatal(err)
		}
		if !state.ai.panel.autoMenu {
			t.Fatal("autonomy popover did not open in detached assistant")
		}
		if state.aiMenuShown() {
			t.Fatal("main window reports the detached assistant's menu as its own")
		}
		win.withDetachedContext(false, func() {
			if !state.aiMenuShown() {
				t.Fatal("detached assistant does not report its open menu")
			}
		})

		// Neither printable menu shortcuts nor End/Enter in the main window may
		// touch the detached assistant's permission or typeahead state.
		if _, err := mainView.Driver().ShortcutChord(0, 'm'); err != nil {
			t.Fatal(err)
		}
		for _, key := range []gfx.Key{gfx.KeyEnd, gfx.KeyEnter} {
			if err := mainView.Driver().Key(key, 0); err != nil {
				t.Fatal(err)
			}
			if err := mainView.Frame(); err != nil {
				t.Fatal(err)
			}
		}
		if state.ai.mode != agent.ModeAgent || state.aiAutoUpTo() != risk.Low {
			t.Fatalf("main window keys altered detached assistant permission: mode=%v scope=%v, want Agent + Low", state.ai.mode, state.aiAutoUpTo())
		}
		if !state.ai.panel.autoMenu {
			t.Fatal("main window keys closed detached assistant autonomy popover")
		}

		// The native printable-key route in the detached window still works.
		if _, err := detachedView.Driver().ShortcutChord(0, 'm'); err != nil {
			t.Fatal(err)
		}
		if err := detachedView.Frame(); err != nil {
			t.Fatal(err)
		}
		if got := detachedView.Snapshot().Focused; got != hitAIAutoChoiceMedium || state.aiAutoUpTo() != risk.Low {
			t.Fatalf("detached typeahead: focus=%v scope=%v, want Medium focus + Low permission", got, state.aiAutoUpTo())
		}
		if err := detachedView.Driver().Key(gfx.KeyEnter, 0); err != nil {
			t.Fatal(err)
		}
		if err := detachedView.Frame(); err != nil {
			t.Fatal(err)
		}
		if state.aiAutoUpTo() != risk.Medium || state.ai.panel.autoMenu {
			t.Fatalf("detached window keys did not select Medium: scope=%v open=%v", state.aiAutoUpTo(), state.ai.panel.autoMenu)
		}
	})
}

func TestAIComposerAutonomyTabAndShiftTabActivatesFocusedRow(t *testing.T) {
	state, _ := panelState(t, quietModel{})
	withReasoningAndStandardModels(t, state)
	state.setAIMode(agent.ModeAgent)
	state.aiSetAutoUpTo(risk.High)
	state.setAIPanelOpen(true)

	view := openWorkbenchHeadless(t, state)
	openAutonomy := func() {
		t.Helper()
		for _, hit := range view.Snapshot().Hits {
			if hit.ID == hitAIAutoScope && hit.Bounds.Width > 0 {
				if err := view.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
					t.Fatal(err)
				}
				if err := view.Frame(); err != nil {
					t.Fatal(err)
				}
				return
			}
		}
		t.Fatal("autonomy trigger not found")
	}

	// Open at High risk -> Shift+Tab moves focus to Medium -> Enter must activate Medium, not High.
	openAutonomy()
	if got := view.Snapshot().Focused; got != hitAIAutoChoiceHigh {
		t.Fatalf("initial focused autonomy row = %v, want High (%v)", got, hitAIAutoChoiceHigh)
	}
	if err := view.Driver().Key(gfx.KeyTab, gfx.ModifierShift); err != nil {
		t.Fatal(err)
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	if got := view.Snapshot().Focused; got != hitAIAutoChoiceMedium {
		t.Fatalf("focused row after Shift+Tab = %v, want Medium (%v)", got, hitAIAutoChoiceMedium)
	}
	if err := view.Driver().Key(gfx.KeyEnter, 0); err != nil {
		t.Fatal(err)
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	if state.ai.mode != agent.ModeAgent || state.aiAutoUpTo() != risk.Medium || state.ai.panel.autoMenu {
		t.Fatalf("after Shift+Tab+Enter: mode=%v scope=%v open=%v, want Agent + Medium + closed",
			state.ai.mode, state.aiAutoUpTo(), state.ai.panel.autoMenu)
	}

	// Re-open at Medium risk -> Tab moves focus to High -> Space must activate High.
	openAutonomy()
	if got := view.Snapshot().Focused; got != hitAIAutoChoiceMedium {
		t.Fatalf("reopened focused autonomy row = %v, want Medium (%v)", got, hitAIAutoChoiceMedium)
	}
	if err := view.Driver().Key(gfx.KeyTab, 0); err != nil {
		t.Fatal(err)
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	if got := view.Snapshot().Focused; got != hitAIAutoChoiceHigh {
		t.Fatalf("focused row after Tab = %v, want High (%v)", got, hitAIAutoChoiceHigh)
	}
	if err := view.Driver().Key(gfx.KeySpace, 0); err != nil {
		t.Fatal(err)
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	if state.ai.mode != agent.ModeAgent || state.aiAutoUpTo() != risk.High || state.ai.panel.autoMenu {
		t.Fatalf("after Tab+Space: mode=%v scope=%v open=%v, want Agent + High + closed",
			state.ai.mode, state.aiAutoUpTo(), state.ai.panel.autoMenu)
	}
}

func TestAIComposerModelPickerEnterActivatesFocusedControl(t *testing.T) {
	state, _ := panelState(t, quietModel{})
	withReasoningAndStandardModels(t, state)
	state.setAIPanelOpen(true)

	view := openWorkbenchHeadless(t, state)
	findHit := func(id gfx.ID) (gfx.Hit, bool) {
		for _, hit := range view.Snapshot().Hits {
			if hit.ID == id && hit.Bounds.Width > 0 {
				return hit, true
			}
		}
		return gfx.Hit{}, false
	}
	openModelPicker := func() {
		t.Helper()
		chip, ok := findHit(hitAIModelChip)
		if !ok {
			t.Fatal("model chip not found")
		}
		if err := view.Click(chip.Bounds.X+chip.Bounds.Width/2, chip.Bounds.Y+chip.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
		if !state.ai.panel.modelPickerView {
			openPicker, ok := findHit(hitAIModelPickerOpen)
			if !ok {
				t.Fatal("model picker trigger not found")
			}
			if err := view.Click(openPicker.Bounds.X+openPicker.Bounds.Width/2, openPicker.Bounds.Y+openPicker.Bounds.Height/2); err != nil {
				t.Fatal(err)
			}
			if err := view.Frame(); err != nil {
				t.Fatal(err)
			}
		}
	}

	// 1. Shift+Tab from search box focuses Back -> Enter returns to reasoning slider view.
	openModelPicker()
	if err := view.Driver().Key(gfx.KeyTab, gfx.ModifierShift); err != nil {
		t.Fatal(err)
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	if got := view.Snapshot().Focused; got != hitAIModelPickerBack {
		t.Fatalf("focused after Shift+Tab from search = %v, want Back (%v)", got, hitAIModelPickerBack)
	}
	if err := view.Driver().Key(gfx.KeyEnter, 0); err != nil {
		t.Fatal(err)
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	if !state.ai.panel.modelMenu || state.ai.panel.modelPickerView {
		t.Fatalf("Enter on Back left modelMenu=%v modelPickerView=%v, want (true, false)",
			state.ai.panel.modelMenu, state.ai.panel.modelPickerView)
	}

	// 2. Tab to the second model row (gpt-4o-mini) while search index stays 0 -> Enter selects gpt-4o-mini.
	openPicker, ok := findHit(hitAIModelPickerOpen)
	if !ok {
		t.Fatal("model picker trigger not found")
	}
	if err := view.Click(openPicker.Bounds.X+openPicker.Bounds.Width/2, openPicker.Bounds.Y+openPicker.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	// Tab from search -> row 0 (workbuddy's header) -> row 1
	// (deepseek-v4.1-flash) -> row 2 (gpt-4o-mini).
	for range 3 {
		if err := view.Driver().Key(gfx.KeyTab, 0); err != nil {
			t.Fatal(err)
		}
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
	}
	if got := view.Snapshot().Focused; got != hitAIModelPickerRow.At(2) {
		t.Fatalf("focused after three Tabs from search = %v, want row 2 (%v)", got, hitAIModelPickerRow.At(2))
	}
	if err := view.Driver().Key(gfx.KeyEnter, 0); err != nil {
		t.Fatal(err)
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	if state.ai.modelName != "gpt-4o-mini" || state.ai.panel.modelMenu {
		t.Fatalf("Enter on focused row 2 gave model=%q open=%v, want gpt-4o-mini + closed",
			state.ai.modelName, state.ai.panel.modelMenu)
	}

	// 3. Re-open picker (standard model opens directly in picker) -> Tab to Manage models -> Enter opens settings.
	openModelPicker()
	// Tab from search -> header -> row 1 -> row 2 -> Manage models.
	for range 4 {
		if err := view.Driver().Key(gfx.KeyTab, 0); err != nil {
			t.Fatal(err)
		}
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
	}
	if got := view.Snapshot().Focused; got != hitAIModelPickerSettings {
		t.Fatalf("focused after four Tabs = %v, want Manage models (%v)", got, hitAIModelPickerSettings)
	}
	if err := view.Driver().Key(gfx.KeyEnter, 0); err != nil {
		t.Fatal(err)
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	if state.ai.panel.modelMenu {
		t.Fatal("Enter on Manage models left popover open")
	}
	if state.activeSection != sectionSettings || state.settingsCategory != settingsAssistant || state.settingsSubTab() != settingsTabAIProviders {
		t.Fatalf("Enter on Manage models opened section=%v category=%v subtab=%v",
			state.activeSection, state.settingsCategory, state.settingsSubTab())
	}
}
