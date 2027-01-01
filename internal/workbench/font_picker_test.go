package workbench

import (
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
)

var testFonts = []string{"Fira Code", "Iosevka", "JetBrains Mono", "Menlo"}

func fontOptions(t testing.TB, families []string) Options {
	options := freshOptions(t)
	options.StatePath = options.KnownHostsPath[:strings.LastIndex(options.KnownHostsPath, "known_hosts")] + "state.json"
	options.Keystore = &memKeys{}
	options.MonoFamilies = func() []string { return families }
	return options
}

// waitFor drives the window's wake-ups until condition holds: the font list is
// read off the window thread and arrives through them.
func waitFor(t testing.TB, state *State, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(waitBudget())
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for the window")
		}
		state.Wake()
		time.Sleep(2 * time.Millisecond)
	}
}

// waitForPicker drives the window's paints until condition holds: the font list
// is the picker page's effect, so its result lands on a paint that takes it.
func waitForPicker(t testing.TB, state *State, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	var canvas gfx.Canvas
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for the picker")
		}
		state.Wake()
		canvas.Reset()
		state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
		time.Sleep(2 * time.Millisecond)
	}
}

// clickFontPickerRow delivers a click on a row of the open picker the way the
// runtime does: the paint it runs is the event pass of that row's click, where
// the row reads Clicked in place.
func clickFontPickerRow(t testing.TB, state *State, row int) {
	t.Helper()
	var canvas gfx.Canvas
	canvas.BeginEventPass(hitFontPickerItemList.At(row), gfx.ClickInfo{})
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	canvas.EndEventPass()
}

func fontOptionsFrom(options Options, family string) Options {
	state := New(options)
	state.useTerminalFont(fontEntry{family: family})
	state.save()
	state.Close()
	return options
}

// Startup validation only checks the saved families exist, without measuring
// every installed family as a fixed-pitch candidate.
func TestTerminalFontValidationReadsAllFamiliesWithoutMonoScan(t *testing.T) {
	monoScanned := make(chan struct{}, 1)
	options := fontOptions(t, testFonts)
	options.FontFamilies = func() []string { return testFonts }
	options.MonoFamilies = func() []string {
		monoScanned <- struct{}{}
		return testFonts
	}
	seed := New(options)
	seed.useTerminalFont(fontEntry{family: "Menlo"})
	seed.addFallbackFont("Iosevka")
	seed.addFallbackFont("Missing")
	seed.save()
	seed.Close()

	state := newTestState(t, options)
	waitFor(t, state, func() bool { return state.fonts.all.installed != nil })
	if state.fonts.family != "Menlo" {
		t.Fatalf("the saved terminal font became %q", state.fonts.family)
	}
	if len(state.fonts.usable) != 1 || state.fonts.usable[0] != "Iosevka" {
		t.Fatalf("usable fallbacks = %v, want the installed family only", state.fonts.usable)
	}
	select {
	case <-monoScanned:
		t.Fatal("startup measured the fixed-pitch families")
	default:
	}
}

// A fallback may be any installed family: the CJK fonts a terminal usually
// falls back to are proportional, so the fallback picker offers every installed
// family while the terminal's own font stays fixed-pitch. A fallback chosen there
// also stays in the face after the terminal-font picker has read its fixed-pitch
// list, which must not make a proportional fallback look uninstalled.
func TestFallbackPickerOffersEveryInstalledFamily(t *testing.T) {
	options := fontOptions(t, testFonts)
	all := []string{"Fira Code", "Iosevka", "JetBrains Mono", "Menlo", "Noto Sans CJK SC"}
	options.FontFamilies = func() []string { return all }
	state := newTestState(t, options)
	state.useTerminalFont(fontEntry{family: "Menlo"})

	// Read the fixed-pitch list first, as a user choosing the font would.
	state.openFontPicker(false)
	waitForPicker(t, state, func() bool { return !state.fonts.loading })
	state.cancelFontPicker()

	state.openFontPicker(true)
	waitForPicker(t, state, func() bool { return !state.fonts.all.loading })
	state.refreshFontPicker()
	offered := map[string]bool{}
	for _, index := range state.fonts.filtered {
		offered[state.fonts.entries[index].family] = true
	}
	if !offered["Noto Sans CJK SC"] {
		t.Fatalf("the fallback picker does not offer the proportional CJK family: %v", offered)
	}
	if offered["Menlo"] {
		t.Fatalf("the fallback picker offers the terminal's own font: %v", offered)
	}
	typeInto(state, hitFontPickerSearch, "noto")
	paintedTexts(state)
	clickFontPickerRow(t, state, 0)
	state.Click(hitFontPickerConfirm)
	if state.modal != modalNone {
		t.Fatalf("confirming the fallback left modal %d open", state.modal)
	}
	if got := state.fonts.fallbacks; len(got) != 1 || got[0] != "Noto Sans CJK SC" {
		t.Fatalf("fallbacks = %v", got)
	}
	if got := gfx.MonoFallbacks(state.terminalFace()); len(got) != 1 || got[0] != "Noto Sans CJK SC" {
		t.Fatalf("the terminal face's fallbacks = %v, want the proportional family kept", got)
	}
}

// The terminal's picker chooses its font's two weights as well: the weight its
// regular text is drawn at and the weight its bold runs are, both applied with the
// font and kept in the state file.
func TestTheTerminalFontWeightsAreChosenAppliedAndKept(t *testing.T) {
	options := fontOptions(t, testFonts)
	options.FontWeights = func(family string) []int {
		if family == "Menlo" {
			return []int{300, 400, 700}
		}
		return nil
	}
	type pair struct{ main, bold int }
	applied := &[]pair{}
	options.SetTerminalFontWeights = func(main, bold int) bool {
		*applied = append(*applied, pair{main, bold})
		return true
	}
	state := newTestState(t, options)
	state.openFontPicker(false)
	waitForPicker(t, state, func() bool { return !state.fonts.loading })
	typeInto(state, hitFontPickerSearch, "menlo")
	paintedTexts(state)
	clickFontPickerRow(t, state, 0)
	waitForPicker(t, state, func() bool { return len(state.fonts.weights["Menlo"]) > 0 })
	_, labels := paintedTexts(state)
	for _, want := range []string{state.messages.Tools.FontWeightMain, state.messages.Tools.FontWeightBold} {
		if !contains(labels, want) {
			t.Fatalf("the picker does not offer %q: %v", want, labels)
		}
	}
	if got := state.familyWeights("Menlo"); len(got) != 3 || got[0] != 300 || got[2] != 700 {
		t.Fatalf("Menlo's weights are %v", got)
	}
	state.fonts.weightMain, state.fonts.weightBold = 300, 700
	if _, texts := paintedTexts(state); !contains(texts, "Light") || !contains(texts, "Bold") {
		t.Fatalf("the weight drop-downs do not show their choice: %v", texts)
	}
	state.Click(hitFontPickerConfirm)
	last := (*applied)[len(*applied)-1]
	if state.fonts.family != "Menlo" || state.fonts.main != 300 || state.fonts.bold != 700 {
		t.Fatalf("the terminal draws in %q %d/%d", state.fonts.family, state.fonts.main, state.fonts.bold)
	}
	if last != (pair{300, 700}) {
		t.Fatalf("the engine was told %+v", last)
	}
	state.save()
	saved, _, err := loadState(state.options.StatePath)
	if err != nil || saved.TerminalFontMain != 300 || saved.TerminalFontBold != 700 {
		t.Fatalf("the saved weights are %d/%d, %v", saved.TerminalFontMain, saved.TerminalFontBold, err)
	}
	state.Close()
	second := fontOptions(t, testFonts)
	second.StatePath = state.options.StatePath
	reloaded := newTestState(t, second)
	if reloaded.fonts.main != 300 || reloaded.fonts.bold != 700 {
		t.Fatalf("the weights came back as %d/%d", reloaded.fonts.main, reloaded.fonts.bold)
	}
	reloaded.Close()
}

// A built-in terminal face offers its own primary font's weights where the
// platform reports them, and Confirm applies them to it like a family's.
func TestTheBuiltInTerminalFaceOffersItsWeights(t *testing.T) {
	options := fontOptions(t, testFonts)
	options.MonoFaceWeights = func(face gfx.MonoFace) []int {
		switch face {
		case gfx.MonoSystem:
			return []int{300, 400, 700}
		case gfx.MonoClassic:
			return []int{400, 700}
		}
		return nil
	}
	type pair struct{ main, bold int }
	applied := &[]pair{}
	options.SetTerminalFontWeights = func(main, bold int) bool {
		*applied = append(*applied, pair{main, bold})
		return true
	}
	state := newTestState(t, options)
	state.openFontPicker(false)
	waitForPicker(t, state, func() bool { return !state.fonts.loading })
	system := fontEntry{label: state.messages.SettingsTerminalFontSystem, face: gfx.MonoSystem}
	waitForPicker(t, state, func() bool { return len(state.entryWeights(system)) > 0 })
	_, labels := paintedTexts(state)
	for _, want := range []string{state.messages.Tools.FontWeightMain, state.messages.Tools.FontWeightBold} {
		if !contains(labels, want) {
			t.Fatalf("the picker does not offer %q for the built-in face: %v", want, labels)
		}
	}
	state.fonts.weightMain, state.fonts.weightBold = 400, 700
	state.Click(hitFontPickerConfirm)
	if state.fonts.family != "" || state.fonts.classic || state.fonts.main != 400 || state.fonts.bold != 700 {
		t.Fatalf("the terminal draws in built-in %v %d/%d", state.fonts.classic, state.fonts.main, state.fonts.bold)
	}
	last := (*applied)[len(*applied)-1]
	if last != (pair{400, 700}) {
		t.Fatalf("the engine was told %+v for the built-in face", last)
	}
	state.save()
	state.Close()
	second := fontOptions(t, testFonts)
	second.StatePath = state.options.StatePath
	reloaded := newTestState(t, second)
	if reloaded.fonts.family != "" || reloaded.fonts.main != 400 || reloaded.fonts.bold != 700 {
		t.Fatalf("the built-in weights came back as %q %d/%d", reloaded.fonts.family, reloaded.fonts.main, reloaded.fonts.bold)
	}
	reloaded.Close()
}

// Where the platform reports no weights for a built-in face, selecting one
// applies the platform's own weights, never a pair chosen for another font.
func TestABuiltInFaceWithoutReportedWeightsTakesThePlatformsOwn(t *testing.T) {
	options := fontOptions(t, testFonts)
	options.MonoFaceWeights = func(gfx.MonoFace) []int { return nil }
	state := newTestState(t, options)
	state.fonts.weightMain, state.fonts.weightBold = 300, 700
	if main, bold := state.pendingWeights(fontEntry{face: gfx.MonoClassic}); main != 0 || bold != 0 {
		t.Fatalf("a built-in face without reported weights was given %d/%d", main, bold)
	}
	state.Close()
}

// The interface font's picker chooses its family's two weights as well.
func TestTheInterfaceFontWeightsAreChosenAndApplied(t *testing.T) {
	options := fontOptions(t, testFonts)
	options.FontFamilies = func() []string { return testFonts }
	options.FontWeights = func(family string) []int {
		if family == "Menlo" {
			return []int{400, 700}
		}
		return nil
	}
	type choice struct {
		family     string
		main, bold int
	}
	applied := &[]choice{}
	options.SetInterfaceFont = func(family string, main, bold int) bool {
		*applied = append(*applied, choice{family, main, bold})
		return true
	}
	state := newTestState(t, options)
	state.openInterfaceFontPicker()
	waitForPicker(t, state, func() bool { return !state.fonts.loading })
	typeInto(state, hitFontPickerSearch, "menlo")
	paintedTexts(state)
	clickFontPickerRow(t, state, 0)
	waitForPicker(t, state, func() bool { return len(state.fonts.weights["Menlo"]) > 0 })
	state.fonts.weightMain, state.fonts.weightBold = 400, 700
	state.Click(hitFontPickerConfirm)
	if state.uiFont.family != "Menlo" || state.uiFont.main != 400 || state.uiFont.bold != 700 {
		t.Fatalf("the interface draws in %q %d/%d", state.uiFont.family, state.uiFont.main, state.uiFont.bold)
	}
	last := (*applied)[len(*applied)-1]
	if last != (choice{"Menlo", 400, 700}) {
		t.Fatalf("the engine was told %+v", last)
	}
	state.Close()
}
