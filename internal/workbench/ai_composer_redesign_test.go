package workbench

import (
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/ai/agent"
	"motty/internal/ai/reasoning"
	"motty/internal/ai/risk"
	"motty/internal/ai/store"
)

func TestAIReasoningSliderZeroAllocBoundsAndEnergy(t *testing.T) {
	bounds := gfx.Rect{X: 12, Y: 10, Width: 224, Height: aiSliderHeight}
	id := hitAIReasoningSlider

	t.Run("pointer drag and stop snapping", func(t *testing.T) {
		var slider aiReasoningSliderState
		next, changed, handled := slider.handlePointer(bounds, 5, 0, id, gfx.PointerEvent{
			Kind:   gfx.PointerDown,
			Button: gfx.PointerButtonPrimary,
			Target: id,
			X:      bounds.X + bounds.Width*0.75,
			Y:      bounds.Y + bounds.Height/2,
		})
		if !handled || !changed || next != 3 || !slider.Dragging() {
			t.Fatalf("down returned (%d, changed=%v, handled=%v, drag=%v), want (3, true, true, true)", next, changed, handled, slider.Dragging())
		}
		next, changed, handled = slider.handlePointer(bounds, 5, next, id, gfx.PointerEvent{
			Kind:   gfx.PointerMove,
			Target: id,
			X:      bounds.X + bounds.Width,
			Y:      bounds.Y + bounds.Height/2,
		})
		if !handled || !changed || next != 4 {
			t.Fatalf("drag returned (%d, changed=%v, handled=%v), want (4, true, true)", next, changed, handled)
		}
		_, _, handled = slider.handlePointer(bounds, 5, next, id, gfx.PointerEvent{
			Kind:   gfx.PointerUp,
			Button: gfx.PointerButtonPrimary,
			Target: id,
		})
		if !handled || slider.Dragging() {
			t.Fatalf("up left drag=%v handled=%v", slider.Dragging(), handled)
		}
	})

	t.Run("reduce motion and inactive window rest without frames", func(t *testing.T) {
		var canvas gfx.Canvas
		var slider aiReasoningSliderState
		now := 100 * time.Millisecond
		canvas.SetClock(func() time.Duration { return now })
		canvas.SetReduceMotion(true)
		paintAIReasoningSlider(&canvas, &darkPalette, id, bounds, 5, 4, "Reasoning", "极高", &slider)
		if slider.visualProgress != 1 || canvas.Animating() {
			t.Fatalf("reduce motion visualProgress=%v animating=%v", slider.visualProgress, canvas.Animating())
		}

		canvas.Reset()
		canvas.SetReduceMotion(false)
		canvas.SetWindowActive(false)
		now = 120 * time.Millisecond
		paintAIReasoningSlider(&canvas, &darkPalette, id, bounds, 5, 3, "Reasoning", "高", &slider)
		if canvas.Animating() {
			t.Fatal("inactive window scheduled animation frames")
		}

		canvas.Reset()
		canvas.SetWindowActive(true)
		slider.Reset()
		now = 140 * time.Millisecond
		paintAIReasoningSlider(&canvas, &darkPalette, id, bounds, 5, 0, "Reasoning", "关闭", &slider)
		if canvas.Animating() {
			t.Fatal("settled zero level scheduled animation frames")
		}
	})

	t.Run("particles stay inside track and paint allocates nothing", func(t *testing.T) {
		var canvas gfx.Canvas
		var slider aiReasoningSliderState
		now := 100 * time.Millisecond
		canvas.SetClock(func() time.Duration { return now })
		paintAIReasoningSlider(&canvas, &darkPalette, id, bounds, 5, 4, "Reasoning", "极高", &slider)
		if !canvas.Animating() {
			t.Fatal("active filled reasoning slider did not request next frame")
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
			paintAIReasoningSlider(&canvas, &darkPalette, id, bounds, 5, 4, "Reasoning", "极高", &slider)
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

	// 2. Click far right of particle slider -> sets reasoningEffort to xhigh.
	sliderHit, ok := findHit(hitAIReasoningSlider)
	if !ok {
		t.Fatal("particle reasoning slider hit not found in popover")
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

	// 2. Reasoning popover: ArrowRight steps effort directly without focusing slider first.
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
