package workbench

import (
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/ai/agent"
	"motty/internal/ai/reasoning"
	"motty/internal/ai/risk"
	"motty/internal/ai/store"
)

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
			Paint: state.Paint, OnKey: state.Key, OnPointer: state.Pointer, OnScroll: state.Scroll, OnResize: state.Resize,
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

		// Press End + Enter in the main window: must not touch the detached assistant's risk level.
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

		// Keys in the detached assistant window itself still work normally.
		for _, key := range []gfx.Key{gfx.KeyDown, gfx.KeyEnter} {
			if err := detachedView.Driver().Key(key, 0); err != nil {
				t.Fatal(err)
			}
			if err := detachedView.Frame(); err != nil {
				t.Fatal(err)
			}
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
	// Tab from search -> row 0 (deepseek-v4.1-flash) -> row 1 (gpt-4o-mini).
	for range 2 {
		if err := view.Driver().Key(gfx.KeyTab, 0); err != nil {
			t.Fatal(err)
		}
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
	}
	if got := view.Snapshot().Focused; got != hitAIModelPickerRow.At(1) {
		t.Fatalf("focused after two Tabs from search = %v, want row 1 (%v)", got, hitAIModelPickerRow.At(1))
	}
	if err := view.Driver().Key(gfx.KeyEnter, 0); err != nil {
		t.Fatal(err)
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	if state.ai.modelName != "gpt-4o-mini" || state.ai.panel.modelMenu {
		t.Fatalf("Enter on focused row 1 gave model=%q open=%v, want gpt-4o-mini + closed",
			state.ai.modelName, state.ai.panel.modelMenu)
	}

	// 3. Re-open picker (standard model opens directly in picker) -> Tab to Manage models -> Enter opens settings.
	openModelPicker()
	// Tab from search -> row 0 -> row 1 -> Manage models.
	for range 3 {
		if err := view.Driver().Key(gfx.KeyTab, 0); err != nil {
			t.Fatal(err)
		}
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
	}
	if got := view.Snapshot().Focused; got != hitAIModelPickerSettings {
		t.Fatalf("focused after three Tabs = %v, want Manage models (%v)", got, hitAIModelPickerSettings)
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
