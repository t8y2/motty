package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"motty/internal/i18n"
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

func setInterfaceTransparencyForTest(state *State, transparency int) {
	opacity := 100 - transparency
	state.applicationTheme.Opacity = &opacity
	if transparency == 0 {
		state.applicationTheme.Opacity = nil
	}
	state.applicationThemeUI.transparency.Value = float32(transparency)
	state.refreshInterfaceTransparency()
}

func TestInterfaceTransparencyAppliesToWindowsPopupsAndComponents(t *testing.T) {
	options := testOptions(t)
	options.TerminalTransparency = true
	options.DynamicWindowTransparency = true
	options.WindowBlur = true
	options.WindowBlurRadius = true
	var childConfig app.Config
	options.OpenContentWindow = func(config app.Config, _ *gfx.Canvas) (*app.ContentWindow, error) {
		childConfig = config
		return nil, nil
	}
	state := newTestState(t, options)
	if !state.chooseAppearanceMode(appearanceCustom) {
		t.Fatal("custom appearance mode was not selected")
	}
	base := app.Color{Red: 0.12, Green: 0.14, Blue: 0.2, Alpha: 1}
	mainConfig := state.WindowConfig(app.Config{
		Width: 1400, Height: 3200, WindowMode: app.WindowCustomTitlebar, ClearColor: base,
		Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key, OnResize: state.Resize,
	})
	if mainConfig.WindowTransparency == nil || mainConfig.WindowTransparency() {
		t.Fatal("opaque interface must start with window composition off")
	}
	driver, err := app.NewDriver(mainConfig, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer driver.Close()
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if got := driver.Snapshot().Clear; got.Alpha != 1 {
		t.Fatalf("opaque window clear = %+v", got)
	}

	if state.applicationTransparency() != 0 || state.applicationThemeUI.transparency.Value != 0 {
		t.Fatal("interface transparency must default to 0%")
	}
	baseSurface, baseText := state.pal.surface, state.pal.text
	setInterfaceTransparencyForTest(state, 60)
	state.rebuildTerminalLook()
	state.openSettingsCategory(settingsAppearance)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if got := driver.Snapshot().Clear; got.Alpha != 0 {
		t.Fatalf("translucent interface did not activate desktop composition: clear=%+v", got)
	}
	if got := state.pal.surface.Alpha; got < baseSurface.Alpha*0.4-0.001 || got > baseSurface.Alpha*0.4+0.001 {
		t.Fatalf("surface alpha = %v, want %v", got, baseSurface.Alpha*0.4)
	}
	if state.theme.Popover.Alpha != state.pal.surface.Alpha || state.theme.Card.Alpha != state.pal.surface.Alpha || state.theme.Background.Alpha != state.pal.workspace.Alpha {
		t.Fatalf("component theme surfaces were not scaled: %+v", state.Theme())
	}
	if state.theme.Foreground.Alpha != 1 || state.pal.text.Alpha != baseText.Alpha || state.Theme().Tooltip.Text.Alpha != 1 {
		t.Fatal("interface opacity must leave text colors opaque")
	}
	if _, ok := hitByIDSnapshot(driver.Snapshot().Hits, hitInterfaceBlur); !ok {
		t.Fatal("interface blur setting is missing from Appearance -> Window")
	}

	var canvas gfx.Canvas
	viewport := gfx.Rect{Width: 900, Height: 700}
	layout := components.BeginDialog(&canvas, state.Theme(), viewport, components.DialogOptions{
		Layer: 30, Scope: gfx.Item(777), DismissID: gfx.Item(778), CloseID: gfx.Item(779),
		ContentSize: gfx.Size{Width: 380, Height: 200},
	}).Paint("Opacity", "Translucent dialog surface")
	cx, cy := layout.Content.X+layout.Content.Width/2, layout.Content.Y+layout.Content.Height/2
	covering := 0
	for _, rectangle := range canvas.Rectangles() {
		b := rectangle.Bounds
		if cx >= b.X && cx <= b.X+b.Width && cy >= b.Y && cy <= b.Y+b.Height {
			covering++
			if rectangle.Color.Alpha >= 1 {
				t.Fatalf("dialog center is backed by an opaque rectangle: %+v", rectangle)
			}
		}
	}
	if covering == 0 {
		t.Fatal("dialog did not paint its surface")
	}

	if _, err := state.options.OpenContentWindow(app.Config{WindowMode: app.WindowCustomTitlebar, ClearColor: base}, nil); err != nil {
		t.Fatal(err)
	}
	if childConfig.WindowTransparency == nil || !childConfig.WindowTransparency() {
		t.Fatal("detached child window did not inherit interface window transparency")
	}
	state.interfaceBlur.Value = 32
	if mainConfig.WindowBlur().Radius != 32 || childConfig.WindowBlur == nil || childConfig.WindowBlur().Radius != 32 {
		t.Fatalf("interface blur radius did not reach main and child windows: main=%+v child=%+v", mainConfig.WindowBlur(), childConfig.WindowBlur())
	}
	plain := state.contentWindowAppearance(app.Config{WindowMode: app.WindowTitled})
	if plain.WindowTransparency != nil || plain.Transparent {
		t.Fatal("non-app content window mode was given interface transparency")
	}

	if i18n.For(i18n.Chinese).Themes.InterfaceBackgroundTransparency != "界面背景透明度" {
		t.Fatal("Chinese interface transparency label was not updated")
	}
	hit, ok := hitByIDSnapshot(driver.Snapshot().Hits, hitApplicationTransparency)
	if !ok {
		t.Fatal("interface transparency slider is missing")
	}
	if err := driver.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := driver.Key(gfx.KeyHome, 0); err != nil {
		t.Fatal(err)
	}
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if state.applicationTransparency() != 0 || state.applicationTheme.Opacity != nil || state.pal.surface.Alpha != baseSurface.Alpha {
		t.Fatalf("0%% transparency did not restore opaque surfaces: transparency=%d alpha=%v", state.applicationTransparency(), state.pal.surface.Alpha)
	}
	if err := driver.Key(gfx.KeyEnd, 0); err != nil {
		t.Fatal(err)
	}
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if state.applicationTransparency() != 100 || state.pal.surface.Alpha != 0 {
		t.Fatalf("100%% transparency did not clear surface alpha: transparency=%d alpha=%v", state.applicationTransparency(), state.pal.surface.Alpha)
	}

	legacyOpacity := 40
	state.applicationTheme.Opacity = &legacyOpacity
	if state.applicationTransparency() != 60 {
		t.Fatalf("saved 40%% opacity converted to %d%% transparency, want 60%%", state.applicationTransparency())
	}
}

func TestInterfaceBlurToggleAndPersistenceWithStaticTransparency(t *testing.T) {
	options := testOptions(t)
	options.TerminalTransparency = true
	options.DynamicWindowTransparency = false
	options.WindowBlur = true
	options.WindowBlurRadius = false
	state := newTestState(t, options)
	state.chooseAppearanceMode(appearanceCustom)
	setInterfaceTransparencyForTest(state, 60)
	state.rebuildTerminalLook()

	config := state.WindowConfig(app.Config{
		Width: 1400, Height: 3200, WindowMode: app.WindowCustomTitlebar,
		Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key, OnResize: state.Resize,
	})
	if !config.Transparent || config.ClearColor.Alpha != 0 {
		t.Fatalf("static-transparent host config = Transparent %v, clear %+v", config.Transparent, config.ClearColor)
	}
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
	state.openSettingsCategory(settingsAppearance)
	paint()
	click := func(id gfx.ID) {
		t.Helper()
		hit, ok := hitByIDSnapshot(driver.Snapshot().Hits, id)
		if !ok {
			t.Fatalf("missing settings control %v", id)
		}
		if err := driver.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		paint()
	}
	click(hitInterfaceBlur)
	if state.interfaceBlur.Value != defaultInterfaceBlur || config.WindowBlur().Radius != defaultInterfaceBlur {
		t.Fatalf("interface blur toggle on: value=%v radius=%d", state.interfaceBlur.Value, config.WindowBlur().Radius)
	}
	state.interfaceBlur.Value = 27
	if !state.saveResult() {
		t.Fatal("could not save interface blur")
	}
	reloaded := newTestState(t, options)
	if reloaded.interfaceBlur.Value != 27 {
		t.Fatalf("reloaded interface blur = %v, want 27", reloaded.interfaceBlur.Value)
	}
	click(hitInterfaceBlur)
	if state.interfaceBlur.Value != 0 || config.WindowBlur().Radius != 0 {
		t.Fatalf("interface blur toggle off: value=%v radius=%d", state.interfaceBlur.Value, config.WindowBlur().Radius)
	}
}

func TestTerminalTransparencyAndBlurStayInsideTerminal(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.options.TerminalTransparency = true
	state.options.DynamicWindowTransparency = true
	state.options.WindowBlur = true
	state.terminalTransparency.Value = 75
	state.terminalBlur.Value = 40
	state.windowComposited.Store(true)
	workspace := state.deck.ActiveWorkspace()
	if !state.terminalPage() {
		t.Fatal("live session must be on the terminal page")
	}
	config := state.WindowConfig(app.Config{WindowMode: app.WindowCustomTitlebar})
	if got := state.desktopTransparency(); got != 0.75 {
		t.Fatalf("terminal page desktop transparency = %v, want 0.75", got)
	}
	if got := config.WindowBlur().Radius; got != 40 {
		t.Fatalf("terminal page blur radius = %d, want 40", got)
	}
	stripGround := state.workspaceStripGround()
	state.terminalTransparency.Value = 30
	if state.workspaceStripGround() != stripGround {
		t.Fatal("command strip ground changed with terminal transparency")
	}
	state.terminalTransparency.Value = 75

	// Even if a window keeps an alpha surface on another page, terminal settings
	// must not make its chrome or blur apply there.
	state.windowComposited.Store(true)
	state.openSettingsCategory(settingsAppearance)
	if state.terminalPage() || state.desktopTransparency() != 0 {
		t.Fatalf("terminal transparency active on settings page: %v", state.desktopTransparency())
	}
	if config.WindowTransparency() || config.WindowBlur().Radius != 0 {
		t.Fatalf("terminal transparency or blur leaked to settings: transparent=%v blur=%d", config.WindowTransparency(), config.WindowBlur().Radius)
	}

	// With interface transparency also keeping the window composited, terminal blur
	// still stays off and interface transparency owns the non-terminal ground.
	state.chooseAppearanceMode(appearanceCustom)
	setInterfaceTransparencyForTest(state, 50)
	state.windowComposited.Store(true)
	if !config.WindowTransparency() {
		t.Fatal("interface opacity should keep the settings window composited")
	}
	if config.WindowBlur().Radius != 0 || state.desktopTransparency() != 0 {
		t.Fatalf("terminal blur leaked through composited settings window: blur=%d dt=%v", config.WindowBlur().Radius, state.desktopTransparency())
	}

	if !state.activateWorkspace(workspace) {
		t.Fatal("could not return to terminal workspace")
	}
	if state.desktopTransparency() != 0.75 || config.WindowBlur().Radius != 40 {
		t.Fatal("returning to terminal did not restore terminal-only transparency and blur")
	}

	// Paint the real shell repeatedly so body boxes are recorded and never read
	// after their frame generation ends.
	var canvas gfx.Canvas
	for range 4 {
		canvas.Reset()
		state.Paint(&canvas, gfx.Size{Width: 1200, Height: 800})
	}
	if !state.chrome.terminalBodiesValid || len(state.chrome.terminalBodies) == 0 {
		t.Fatal("terminal body bounds were not recorded for shell backing")
	}

	// Non-terminal ground covers the frame and holes out only terminal bodies.
	groundState := newTestState(t, testOptions(t))
	groundState.chrome.shellFullPage = true
	groundState.chrome.terminalBodies = []gfx.Rect{{X: 100, Y: 60, Width: 800, Height: 500}}
	groundState.chrome.terminalBodiesSize = gfx.Size{Width: 1000, Height: 700}
	groundState.chrome.terminalBodiesValid = true
	var groundCanvas gfx.Canvas
	if !groundState.paintOpaqueShellGround(&groundCanvas, gfx.Size{Width: 1000, Height: 700}) {
		t.Fatal("expected cached shell ground")
	}
	covered := func(x, y float32) bool {
		for _, r := range groundCanvas.Rectangles() {
			b := r.Bounds
			if x >= b.X && x <= b.X+b.Width && y >= b.Y && y <= b.Y+b.Height {
				if r.Color.Alpha != 1 {
					t.Fatalf("non-terminal backing at %v,%v is not opaque: %+v", x, y, r)
				}
				return true
			}
		}
		return false
	}
	for _, p := range [][2]float32{{20, 20}, {50, 300}, {950, 300}, {500, 680}} {
		if !covered(p[0], p[1]) {
			t.Fatalf("non-terminal point (%v,%v) has no opaque backing", p[0], p[1])
		}
	}
	if covered(500, 300) {
		t.Fatal("terminal body interior was covered by opaque shell backing")
	}
}

func TestFileTransferListsFollowInterfaceTransparency(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	state.setModuleWindowMode(moduleSFTPWorkspace, moduleModeMain)
	state.chooseAppearanceMode(appearanceCustom)

	size := gfx.Size{Width: 1400, Height: 900}
	singleAlphaAtList := func(id gfx.ID) float32 {
		t.Helper()
		var target gfx.Rect
		var canvas gfx.Canvas
		for range 4 {
			canvas.Reset()
			state.Paint(&canvas, size)
			for _, hit := range canvas.Hits() {
				if hit.ID == id {
					target = hit.Bounds
				}
			}
		}
		if target.Width <= 0 || target.Height <= 0 {
			t.Fatalf("file list %v was not painted", id)
		}
		x, y := target.X+target.Width*0.4, target.Y+target.Height*0.7
		covering := 0
		alpha := float32(0)
		for _, rectangle := range canvas.Rectangles() {
			if rectangle.Layer != 0 {
				continue
			}
			b := rectangle.Bounds
			if x >= b.X && x <= b.X+b.Width && y >= b.Y && y <= b.Y+b.Height {
				covering++
				alpha = rectangle.Color.Alpha + alpha*(1-rectangle.Color.Alpha)
			}
		}
		if covering != 1 {
			t.Fatalf("file list background stacked %d fills at (%v,%v), want exactly 1", covering, x, y)
		}
		return alpha
	}

	// Left dock "files" button opens the side file panel.
	setInterfaceTransparencyForTest(state, 60)
	if got := singleAlphaAtList(hitSFTPListBackground); got < 0.39 || got > 0.41 {
		t.Fatalf("side file list alpha at 60%% interface transparency = %.3f, want 0.40", got)
	}
	// Left dock "file-transfer" button opens the dual-pane File transfer page.
	state.openSFTPWindow(session)
	state.hideFilesPanel(session)
	if got := singleAlphaAtList(sftpWindowList[0]); got < 0.39 || got > 0.41 {
		t.Fatalf("file transfer list alpha at 60%% interface transparency = %.3f, want 0.40", got)
	}
	setInterfaceTransparencyForTest(state, 20)
	if got := singleAlphaAtList(sftpWindowList[1]); got < 0.79 || got > 0.81 {
		t.Fatalf("file transfer list alpha at 20%% interface transparency = %.3f, want 0.80", got)
	}
}
