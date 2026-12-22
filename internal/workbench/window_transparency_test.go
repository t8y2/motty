package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

func TestTerminalTransparencyChangesInTheSameWindow(t *testing.T) {
	state, _, _, shell := liveSession(t)
	state.options.TerminalTransparency = true
	state.options.DynamicWindowTransparency = true
	workspace := state.deck.ActiveWorkspace()
	base := app.Color{Red: 0.1, Green: 0.12, Blue: 0.2, Alpha: 1}
	driver, err := app.NewDriver(state.WindowConfig(app.Config{
		Width: 1400, Height: 1600, WindowMode: app.WindowCustomTitlebar, ClearColor: base,
		Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key, OnResize: state.Resize,
	}), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer driver.Close()
	assertClear := func(want app.Color) {
		t.Helper()
		if got := driver.Snapshot().Clear; got != want {
			t.Fatalf("window clear = %+v, want %+v", got, want)
		}
	}
	paint := func() {
		t.Helper()
		if err := driver.Paint(); err != nil {
			t.Fatal(err)
		}
	}
	setSlider := func(key gfx.Key) {
		t.Helper()
		state.openSettingsCategory(settingsAppearance)
		paint()
		assertClear(base)
		hit, ok := hitByIDSnapshot(driver.Snapshot().Hits, hitTerminalTransparency)
		if !ok {
			t.Fatal("the opaque settings page does not offer the transparency slider")
		}
		if err := driver.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := driver.Key(key, 0); err != nil {
			t.Fatal(err)
		}
		if !state.activateWorkspace(workspace) {
			t.Fatal("could not return to the original terminal")
		}
		paint()
		paint() // the native report can take effect in the next paint
	}

	assertClear(base)
	setSlider(gfx.KeyEnd)
	assertClear(app.Color{})
	if !state.terminalTransparent() || state.desktopTransparency() <= 0 {
		t.Fatal("the open terminal did not receive the transparent composition")
	}
	setSlider(gfx.KeyHome)
	assertClear(base)
	if state.terminalTransparent() || state.terminalTransparency.Value != 0 || state.sessions[0].term.shell != shell {
		t.Fatal("resetting transparency did not restore the opaque window with its original shell")
	}
}

// Windows creates the alpha surface with the window. A named material would
// override Viva's choice of blur for that Windows version (issue #3694).
func TestTerminalBlurSwitchUsesPlatformBlur(t *testing.T) {
	state, _, _, shell := liveSession(t)
	state.options.TerminalTransparency = true
	state.options.WindowBlur = true
	workspace := state.deck.ActiveWorkspace()
	config := state.WindowConfig(app.Config{
		Width: 1400, Height: 1600, WindowMode: app.WindowCustomTitlebar,
		Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key, OnResize: state.Resize,
	})
	if !config.Transparent || config.WindowBlur == nil || config.WindowBackdrop != nil {
		t.Fatal("the terminal must leave blur selection to the platform")
	}
	config.OnTransparentChange(true)
	driver, err := app.NewDriver(config, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer driver.Close()
	paint := func() {
		t.Helper()
		if err := driver.Paint(); err != nil {
			t.Fatal(err)
		}
	}
	click := func(id gfx.ID) {
		t.Helper()
		hit, ok := hitByIDSnapshot(driver.Snapshot().Hits, id)
		if !ok {
			t.Fatalf("missing appearance control %v", id)
		}
		if err := driver.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		paint()
	}
	for _, enable := range []bool{true, false} {
		state.openSettingsCategory(settingsAppearance)
		paint()
		click(hitTerminalBlur)
		if enable {
			if config.WindowBlur().Radius != 0 {
				t.Fatal("blur was applied to an opaque window")
			}
			click(hitTerminalTransparency)
		}
		if !state.activateWorkspace(workspace) {
			t.Fatal("could not return to the terminal")
		}
		paint()
		if state.desktopTransparency() <= 0 || (config.WindowBlur().Radius > 0) != enable || state.sessions[0].term.shell != shell {
			t.Fatalf("blur switch %v did not preserve the transparent terminal and shell", enable)
		}
	}
}
